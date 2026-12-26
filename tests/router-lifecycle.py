#!/usr/bin/env python3
"""Test a disposable ImmortalWrt guest. No bridges, TAP devices or router addresses."""
import argparse
import gzip
import hashlib
import http.client
import json
import os
from pathlib import Path
import platform
import re
import runpy
import secrets
import select
import shutil
import socket
import subprocess
import tarfile
import tempfile
import threading
import time
import urllib.parse

ROOT = Path(__file__).resolve().parents[1]
CURRENT = (ROOT / 'package/VERSION').read_text().strip()
CACHE = ROOT / '.work' / 'vm'
BASE = 'https://downloads.immortalwrt.org/releases/25.12.2/targets/armsr/armv8/'
PREFIX = 'immortalwrt-25.12.2-armsr-armv8-generic-'
IMAGES = {
    PREFIX + 'kernel.bin': 'ac821b8f23495f788fbc0f54e8fedd034ec214c41d2e34525147e004dc7648db',
    PREFIX + 'ext4-rootfs.img.gz': '5b531f01262b36bb4f69ef431c63857772ae2059dd26fd55f36a3107cc629e8a',
}
X86_PREFIX = 'immortalwrt-25.12.2-x86-64-generic-'
X86_IMAGES = {
    X86_PREFIX + 'kernel.bin': '980c16f57a5178abf0ac8fadbac2fcad965d92fbacf70c5334704b4aba420113',
    X86_PREFIX + 'ext4-rootfs.img.gz': '73436986a4198e11aff90dd0bed1749b59ae417562236bcf8fd5415e1d4f97e0',
}
LUCI = '/cgi-bin/luci/admin/status/wrtflow'


def firmware(download, arch='aarch64_generic'):
    images, base = IMAGES, BASE
    if arch == 'x86_64':
        images = X86_IMAGES
        base = 'https://downloads.immortalwrt.org/releases/25.12.2/targets/x86/64/'
    CACHE.mkdir(parents=True, exist_ok=True)
    fetch = runpy.run_path(str(ROOT / 'tools/package-fetch.py'))['fetch']
    for name, digest in images.items():
        if download:
            fetch(CACHE, base + name, digest)
        path = CACHE / name
        if not path.is_file() or hashlib.sha256(path.read_bytes()).hexdigest() != digest:
            raise SystemExit('Missing or invalid ' + name + ', use --fetch for pinned images')


def http_exchange(port, timeout, limit, method, path, *args):
    """One deadline for connect, send, headers and the complete bounded body."""
    deadline = time.monotonic() + timeout
    conn = http.client.HTTPConnection('127.0.0.1', port, timeout=timeout)
    timer = None

    def interrupt():
        # With Connection: close, getresponse detaches conn.sock while the
        # response file still owns the socket. Keep it until the read ends.
        try:
            sock.shutdown(socket.SHUT_RDWR)
        except OSError:
            pass

    try:
        conn.connect()
        sock = conn.sock
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            raise TimeoutError
        timer = threading.Timer(remaining, interrupt)
        timer.start()
        conn.request(method, path, *args)
        resp = conn.getresponse()
        try:
            body = resp.read(limit + 1)
            if time.monotonic() >= deadline:
                raise TimeoutError
            if len(body) > limit or resp.length not in (0, None):
                raise RuntimeError('HTTP response size invalid')
            headers = resp.getheaders()
            if sum(k.lower() == 'content-type' for k, _ in headers) > 1:
                raise RuntimeError('duplicate HTTP media type')
            return resp.status, {k.lower(): v for k, v in headers}, body
        finally:
            resp.close()
    except TimeoutError:
        raise TimeoutError('HTTP request deadline exceeded') from None
    except (OSError, http.client.HTTPException, ValueError):
        raise OSError('HTTP transport failed') from None
    finally:
        if timer is not None:
            timer.cancel()
            timer.join()
        conn.close()


# HTTP token or quoted-string parameters, including charset="UTF-8".
_TOKEN = r"[!#$%&'*+.^_`|~0-9a-zA-Z-]+"
_QUOTED = r'"(?:[\t !#-\[\]-~\x80-\xff]|\\[\t -~\x80-\xff])*"'
_PARAM = re.compile(rf'[ \t]*;[ \t]*({_TOKEN})[ \t]*=[ \t]*(?:{_TOKEN}|{_QUOTED})')


def json_media_type(value):
    value = value.strip(' \t')
    media = value.partition(';')[0]
    if media.strip(' \t').lower() != 'application/json':
        return False
    pos = len(media)
    names = set()
    while pos < len(value):
        param = _PARAM.match(value, pos)
        if not param or param[1].lower() in names:
            return False
        names.add(param[1].lower())
        pos = param.end()
    return True


class Guest:
    def __init__(self, tmp, ram, current, previous, arch='aarch64_generic'):
        self.arch = arch
        x86 = arch == 'x86_64'
        prefix = X86_PREFIX if x86 else PREFIX
        with gzip.open(CACHE / (prefix + 'ext4-rootfs.img.gz')) as src, (tmp / 'root.img').open('wb') as dst:
            shutil.copyfileobj(src, dst)
        with tarfile.open(tmp / 'inputs.tar', 'w', format=tarfile.USTAR_FORMAT) as dest:
            dest.add(current.resolve(strict=True), arcname='new.apk', recursive=False)
            if previous:
                dest.add(previous.resolve(strict=True), arcname='old.apk', recursive=False)
        with socket.socket() as s:
            s.bind(('127.0.0.1', 0))
            self.port = s.getsockname()[1]
        fast = platform.system() == 'Darwin' and platform.machine() == 'arm64'
        machine = (['qemu-system-x86_64', '-machine', 'pc,accel=tcg', '-cpu', 'max'] if x86 else
                   ['qemu-system-aarch64', '-machine', 'virt,accel=' + ('hvf' if fast else 'tcg'),
                    '-cpu', 'host' if fast else 'cortex-a72'])
        console = 'ttyS0,115200' if x86 else 'ttyAMA0'
        self.cmd = machine + [
            '-smp', '2', '-m', str(ram),
            '-nographic', '-nodefaults', '-monitor', 'none', '-serial', 'stdio', '-no-reboot',
            '-kernel', str(CACHE / (prefix + 'kernel.bin')),
            '-append', f'console={console} root=/dev/vda rootwait rw',
            '-drive', 'if=virtio,format=raw,file=root.img',
            '-drive', 'if=virtio,format=raw,readonly=on,file=inputs.tar',
            '-netdev', 'user,id=lan,restrict=on,net=10.81.0.0/24,hostfwd=tcp:127.0.0.1:%d-10.81.0.15:80' % self.port,
            '-device', 'virtio-net-pci,netdev=lan',
            '-netdev', 'user,id=wan,restrict=on', '-device', 'virtio-net-pci,netdev=wan']
        self.tmp = tmp
        self.qemu = None
        self.cookie = ''
        self.token = ''

    def until(self, pattern, timeout=50):
        end = time.monotonic() + timeout
        buf = b''
        while time.monotonic() < end:
            if not select.select([self.qemu.stdout], [], [], min(1, end-time.monotonic()))[0]:
                continue
            part = os.read(self.qemu.stdout.fileno(), 65536)
            if not part:
                break
            buf = (buf + part.replace(b'\r', b''))[-1024*1024:]
            if re.search(pattern, buf):
                return buf.decode(errors='replace')
        raise RuntimeError('Console timed out or stopped ' + buf[-900:].decode(errors='replace'))

    def send(self, text):
        raw=(text+'\r').encode()
        # BusyBox ash truncates long console lines, including the return-code marker.
        if len(raw) >= 512:
            raise ValueError('Split the guest command into shorter console lines')
        for offset in range(0,len(raw),8):
            self.qemu.stdin.write(raw[offset:offset+8])
            self.qemu.stdin.flush()
            time.sleep(.008)

    def shell(self, command, timeout=50, check=True):
        marker = secrets.token_hex(6)
        self.send("printf '\\n%s%s+\\n' " + marker[:6]+' '+marker[6:]+"; ( " + command + " ); printf '\\n%s%s=%s\\n' " + marker[:6]+' '+marker[6:]+' "$?"')
        result = self.until((marker+r'=\d+\n').encode(), timeout)
        output, rc = result.rsplit(marker+'=', 1)
        output = output.rsplit(marker+'+\n',1)[-1].strip()
        if check and int(rc.splitlines()[0]) != 0:
            raise RuntimeError('Guest command failed: ' + output[-1200:])
        return output

    def boot(self):
        self.qemu = subprocess.Popen(self.cmd, cwd=self.tmp, stdin=subprocess.PIPE,
                                     stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        self.until(b'Please press (Enter|ENTER)', 80)
        print('Guest booted',flush=True)
        time.sleep(3)
        self.send('')
        self.until(b'root@.*#', 30)
        # Preserve the kernel ring buffer (including OOM evidence). Keep link
        # notifications out of the serial protocol during asynchronous boot.
        self.shell('dmesg -n 1 && tar -xf /dev/vdb -C /tmp')
        self.shell('for i in $(seq 1 50); do ip link show br-lan >/dev/null 2>&1 && break; sleep 1; done; ip addr add 10.81.0.15/24 dev br-lan', 75)
        kernel = self.shell('uname -r && uname -m')
        assert kernel.split() == ['6.12.103', 'x86_64' if self.arch == 'x86_64' else 'aarch64'], kernel
        print('Guest Linux', kernel, flush=True)
        self.cookie = self.token = ''

    def stop(self, reboot=False):
        if not self.qemu or self.qemu.poll() is not None:
            return
        try:
            self.send('sync && reboot -f' if reboot else 'sync && poweroff -f')
            rc = self.qemu.wait(timeout=12)
            if reboot and rc:
                raise RuntimeError('Guest reboot failed')
        except (subprocess.TimeoutExpired, BrokenPipeError):
            self.qemu.terminate()
            self.qemu.wait(timeout=10)
            if reboot:
                raise

    def request(self, suffix='', fields=None, auth=True):
        headers = {'Accept': '*/*'}
        if self.cookie and auth:
            headers['Cookie'] = self.cookie
        data = None
        if fields is not None:
            headers['Content-Type'] = 'application/x-www-form-urlencoded'
            data = urllib.parse.urlencode(fields)
        return http_exchange(self.port, 22, 4 << 20, 'GET' if fields is None else 'POST',
                             LUCI + suffix, data, headers)

    def login(self, user='root'):
        self.cookie = self.token = ''
        for _ in range(30):
            try:
                code, _, _ = self.request(auth=False)
                if code in (401, 403):
                    break
            except (OSError, http.client.HTTPException):
                pass
            time.sleep(0.5)
        else:
            raise RuntimeError('Guest LuCI login not reachable')
        code, headers, _ = self.request(fields={'luci_username':user,'luci_password':''},auth=False)
        assert code in (302,303) and 'set-cookie' in headers, ('login',user,code)
        self.cookie = headers['set-cookie'].split(';',1)[0]

    def install(self, name='new'):
        self.new = name == 'new'
        version = CURRENT if self.new else '1.1.0-r3'
        self.shell('apk --no-network add --allow-untrusted /tmp/'+name+'.apk')
        installed = self.shell('apk list -I luci-app-wrtflow 2>/dev/null')
        assert installed.split()[:2] == ['luci-app-wrtflow-' + version, self.arch], installed
        print('Installed', installed, flush=True)
        return self.running()

    def running(self):
        sockets = '[ -S /var/run/wrtflow/data.sock ]'
        if self.new:
            sockets += ' && [ -S /var/run/wrtflow/manage.sock ]'
        self.shell('for i in $(seq 1 25); do ' + sockets +
                   ' && pidof wrtflow >/dev/null && exit 0; sleep 1; done; exit 1')
        self.shell('/etc/init.d/wrtflow enabled')
        pid = int(self.shell('pidof wrtflow'))
        info = json.loads(self.shell("""ubus call service list '{"name":"wrtflow"}'"""))
        instance, = info['wrtflow']['instances'].values()
        assert instance['running'] and instance['pid'] == pid
        assert instance['command'][:2] == ['/usr/sbin/wrtflow', 'serve']
        self.argv = instance['command']
        return pid

    def stopped(self):
        for _ in range(25):
            status = self.shell('if pidof wrtflow >/dev/null; then echo busy; else echo stopped; fi')
            if status == 'stopped':
                break
            time.sleep(1)
        assert status == 'stopped', 'daemon still running'
        self.shell('test ! -e /var/run/wrtflow/data.sock && test ! -e /var/run/wrtflow/manage.sock')
        tables = json.loads(self.shell('nft -j list tables'))['nftables']
        assert not any(t.get('table', {}).get('name') == 'wrtflow' for t in tables), tables

    def uninstall(self):
        self.shell('apk --no-network del luci-app-wrtflow')
        self.stopped()
        assert not self.shell('apk list -I luci-app-wrtflow 2>/dev/null')
        self.shell('test ! -e /usr/sbin/wrtflow && test ! -e /etc/init.d/wrtflow && '
                   'test ! -e /usr/libexec/rpcd/wrtflow && test -d /etc/wrtflow.d && '
                   'test -s /etc/wrtflow.d/system.json && test -s /etc/wrtflow.d/integrations.json')
        objects = self.shell('ubus list').splitlines()
        assert 'service' in objects and 'wrtflow' not in objects, 'ubus registration cleanup'
        print('Uninstall and registration cleanup passed', flush=True)

    def query(self, start=-1800, end=0):
        report = json.loads(self.shell(f'wrtflow query {start} {end} wan'))
        assert 'covered' in report and not report.get('error'), 'invalid query response'
        return report

    def uci_fixture(self):
        lan = json.loads(self.shell('ubus call network.interface.lan status'))
        addr = lan['ipv4-address'][0]['address'].rsplit('.', 1)[0] + '.77'
        self.relay = 'udp,' + addr + ',9101'
        self.shell('uci set wrtflow.main.days=75 && uci set wrtflow.main.limit=17 && '
                   'uci set wrtflow.j06=relay && uci set wrtflow.j06.enabled=1 && '
                   'uci set wrtflow.j06.proto=udp && uci set wrtflow.j06.ip=' + addr +
                   ' && uci set wrtflow.j06.port=9101 && uci commit wrtflow')

    def effective(self, days=75, limit=17, path='/usr/lib/wrtflow', mount=None):
        self.running()
        flags = dict(zip(self.argv[2::2], self.argv[3::2]))
        assert flags.get('-days') == '75' and flags.get('-limit') == '17', flags
        assert flags.get('-lan') == 'lan' and flags.get('-wan') == 'wan', flags
        assert flags.get('-history') == path and flags.get('-mount') == mount, flags
        assert flags.get('-relay') == (None if mount else self.relay), flags
        self.shell('test "$(uci get wrtflow.main.days)" = 75 && test "$(uci get wrtflow.main.limit)" = 17')
        cfg = self.api('config.get', {'module':'storage'})['config']
        assert (cfg['days'], cfg['limitMiB']) == (days, limit), cfg
        assert self.query()['days'] == days
        return self.api('storage.status')['path']

    def mounted_history(self):
        self.shell('mkdir -p /mnt/j06 && mount -t tmpfs -o size=32m tmpfs /mnt/j06 && '
                   'mkdir -p /mnt/j06/history && uci set wrtflow.main.history=/mnt/j06/history/wrtflow && '
                   'uci set wrtflow.main.mount=/mnt/j06 && uci set wrtflow.j06.enabled=0 && '
                   'uci commit wrtflow && /etc/init.d/wrtflow restart')
        path = '/mnt/j06/history/wrtflow'
        assert self.effective(path=path, mount='/mnt/j06') == path
        self.shell('test -d /mnt/j06/history/wrtflow')
        self.api('config.set', {'module':'storage', 'config':{'days':74,'limitMiB':18}}, True)
        self.shell('uci delete wrtflow.main.mount && uci set wrtflow.main.history=/usr/lib/wrtflow && '
                   'uci set wrtflow.j06.enabled=1 && uci commit wrtflow && /etc/init.d/wrtflow restart')
        self.effective(74, 18)
        self.shell('umount /mnt/j06')
        print('PASS mount, relay toggle and persisted storage policy over UCI defaults', flush=True)

    def json(self, suffix, fields=None):
        code, headers, body = self.request(suffix, fields)
        media = headers.get('content-type', '')
        if code != 200 or not json_media_type(media) or len(body) > 4 << 20:
            raise RuntimeError(f'LuCI HTTP response invalid ({code})')
        try:
            doc = json.loads(body.decode('utf-8'))
        except (ValueError, RecursionError):
            raise RuntimeError('LuCI JSON invalid') from None
        if not isinstance(doc, dict) or 'error' in doc:
            raise RuntimeError('LuCI application response invalid')
        # Legacy /data is the unwrapped dashboard, also exercised on downgrade.
        if suffix.partition('?')[0] != '/data':
            if type(doc.get('version')) is not int or doc['version'] != 1 or 'data' not in doc:
                raise RuntimeError('LuCI envelope invalid')
        return doc

    def api(self, method, args=None, write=False):
        fields = {'request': json.dumps({'version':1,'method':method,'args':args or {}},separators=(',',':'))}
        if write:
            fields['token'] = self.token
        data = self.json('/manage' if write else '/api', fields)['data']
        key = {'system.status': 'last', 'history.dashboard': 'covered'}.get(method)
        if key and (not isinstance(data, dict) or type(data.get(key)) is not int
                    or not 0 <= data[key] < 1 << 63):
            raise RuntimeError('LuCI invalid ' + key)
        return data

    def rpc(self, obj, method, args):
        """Use the current LuCI session over the guest's authenticated HTTP bridge."""
        sid = self.cookie.split('=', 1)[1]
        data = json.dumps({'jsonrpc': '2.0', 'id': 1, 'method': 'call',
                           'params': [sid, obj, method, args]})
        conn = http.client.HTTPConnection('127.0.0.1', self.port, timeout=15)
        try:
            conn.request('POST', '/ubus/', data, {'Content-Type': 'application/json'})
            response = conn.getresponse()
            assert response.status == 200, (obj, method, response.status)
            doc = json.loads(response.read())
        finally:
            conn.close()
        if 'error' in doc:
            assert doc['error']['code'] == -32002, (obj, method, doc['error']['code'])
            return [6]
        return doc['result']

    def roles(self):
        groups = {'reader': [], 'editor': ['luci-base', 'luci-app-wrtflow-config'],
                  'manager': ['luci-app-wrtflow-manage']}
        for user, writes in groups.items():
            section = 'rpcd.j06' + user
            commands = [f'uci set {section}=login', f'uci set {section}.username={user}',
                        f"uci set {section}.password='$p$root'"]
            for group in dict.fromkeys(['luci-base', 'luci-app-wrtflow'] + writes):
                commands.append(f'uci add_list {section}.read={group}')
            for group in writes:
                commands.append(f'uci add_list {section}.write={group}')
            for i in range(0, len(commands), 3):
                self.shell(' && '.join(commands[i:i+3]))
        self.shell('uci commit rpcd && /etc/init.d/rpcd reload')
        time.sleep(1)
        for user in groups:
            self.login(user)
            session = self.json('/session')['data']
            manage = user == 'manager'
            assert session['writable'] == manage and bool(session.get('token')) == manage, user
            assert self.api('system.status')['profile'] == 'standard'
            field = {'config': 'wrtflow', 'section': 'main'}
            current = self.rpc('uci', 'get', field)
            assert current[0] == 0, (user, 'uci get', current[0])
            assert current[1]['values']['limit'] == '17', user
            change = self.rpc('uci', 'set', dict(field, values={'limit': '19'}))
            assert change[0] == (0 if user == 'editor' else 6), (user, 'uci set', change[0])
            updated = self.rpc('uci', 'get', field)[1]['values']
            assert updated['limit'] == ('19' if user == 'editor' else current[1]['values']['limit'])
            # Changes via rpcd stay in the session's private staging directory.
            args = {'module': 'system', 'config': {'profile': 'standard', 'saveMinutes': 11}}
            request = json.dumps({'version': 1, 'method': 'config.set', 'args': args})
            grant = self.rpc('wrtflow', 'manage', {'request': request})
            if manage:
                assert grant[0] == 0 and json.loads(grant[1]['response'])['data']['config']['saveMinutes'] == 11
                args['config']['saveMinutes'] = 12
                self.token = session['token']
                assert self.api('config.set', args, True)['config']['saveMinutes'] == 12
            else:
                assert grant[0] == 6
                code, _, _ = self.request('/manage', {'request': request, 'token': 'invalid'})
                assert code in (400, 403, 404), (user, code)
            print('PASS LuCI and rpcd role', user, flush=True)

    def authorize(self):
        self.login()
        for suffix in ('/session','/api?method=system.status','/metrics','/events','/data','/manage'):
            assert self.request(suffix,auth=False)[0] in (401,403,302), suffix
        session = self.json('/session')['data']
        assert session['writable'] and session.get('token'), 'missing LuCI write ACL'
        self.token = session['token']

    def check(self):
        assert 'manage' in json.loads(self.shell('wrtflow rpcd list'))
        assert 'manage' in self.shell('ubus -v list wrtflow')
        status = json.loads(self.shell("""ubus call wrtflow read '{"method":"system.status","args":{}}'"""))
        assert status['data']['clockStable']
        self.authorize()
        code,headers,body = self.request()
        assert code==200 and len(body)>50000 and 'sha256-' in headers['content-security-policy']
        status = self.api('system.status')
        assert status['clockStable'] and 'alerts' in status['modules']
        assert self.json('/api?method=system.status')['data']['profile']=='standard'
        self.query(-300)
        bad={'request':'{"version":1,"method":"storage.backup","args":{}}','token':'invalid'}
        assert self.request('/manage',bad)[0] in (400,403), 'missing CSRF protection'
        readonly = self.request('/api',bad)
        assert readonly[0]==200 and json.loads(readonly[2]).get('error')
        saved = self.api('config.set',{'module':'system','config':{'interval':2,'profile':'lite','saveMinutes':10}},True)
        assert saved['config']['profile']=='lite'
        key=secrets.token_hex(16)
        secret={'enabled':False,'url':'https://example.invalid/'+key,'token':key}
        self.api('config.set',{'module':'integrations','config':{'prometheus':True,'webhook':secret}},True)
        safe = self.api('config.get',{'module':'integrations'})
        assert key not in json.dumps(safe) and safe['config']['webhook']['token']=='********'
        assert key not in self.shell('logread -e wrtflow')
        code,_,body=self.request('/metrics')
        assert code==200 and b'wrtflow_' in body, ('metrics',code)
        code,_,body=self.request('/events')
        assert code==200 and b'data:' in body, ('events',code)
        for _ in range(20):
            result = self.json('/data?target=wan&from=-1800&to=0')
            if result.get('covered',0)>0:
                break
            time.sleep(1)
        assert result.get('covered',0)>0, 'no WAN coverage'
        self.shell('nft list table netdev wrtflow >/dev/null && nft list table inet wrtflow >/dev/null')
        self.api('storage.backup',write=True)
        for _ in range(25):
            st=self.api('storage.status')
            if not st['busy']:
                break
            time.sleep(.5)
        assert not st['busy'] and st['lastOp']=='backup' and st['lastResult']=='ok' and st['backups'] and st['bytes']>0, st
        print('ACL, CSRF, LuCI, ubus, metrics, SSE, backup passed. Coverage',result['covered'],
              self.shell('grep VmRSS /proc/$(pidof wrtflow)/status'), flush=True)
        self.shell('/etc/init.d/wrtflow stop')
        self.stopped()
        self.shell('/etc/init.d/wrtflow start')
        self.running()
        assert self.api('system.status')['profile']=='lite'
        assert self.api('storage.status')['lastSave']>=st['lastSave']
        assert self.json('/data?target=wan&from=-1800&to=0')['covered']>=result['covered']
        return st['lastSave']


def v1_hashes(g):
    result = g.shell('for f in /usr/lib/wrtflow/[hd]-*.wfg; do '
                     'if [ -f "$f" ]; then sha256sum "$f" || exit 1; fi; done')
    assert result and 'h-' in result, 'missing v1 checkpoint'
    return result


def verify_range(g, old):
    data = g.query(old['first'], old['last'])
    assert data['covered'] == old['covered'] > 0, 'v1 time range lost'
    assert data['total'] == old['total'], 'v1 bytes changed'


def exercise(g, upgrade, reboot):
    g.boot()
    if upgrade:
        pid = g.install('old')
        g.uci_fixture()
        g.login()
        for _ in range(24):
            old = g.json('/data?target=wan&from=-1800&to=0')
            if old.get('covered', 0) > 0:
                break
            time.sleep(1)
        assert old.get('covered', 0) > 0 and old['first'] < old['last'], 'empty previous version'
        assert g.running() == pid
        print('Online upgrade from PID', pid, 'coverage', old['covered'], flush=True)
    newpid = g.install()
    if upgrade:
        assert newpid != pid
        g.shell(f'test ! -e /proc/{pid}')
        print('PASS online replacement, PID', pid, '->', newpid, flush=True)
        original = v1_hashes(g)
        verify_range(g, old)
    else:
        g.uci_fixture()
        g.shell('/etc/init.d/wrtflow restart')
        g.running()
    g.roles()
    g.authorize()
    active = g.effective()
    print('Active storage', active, flush=True)
    saved = g.check()
    # A service restart in check() must not be reported as a kernel reboot.
    initial_events = g.api('events.list')['events']
    assert any(e['kind'] == 'system.start' for e in initial_events)
    assert not any(e['kind'] == 'system.reboot' for e in initial_events)
    assert g.api('system.status')['timeSync'] in ('synchronized', 'unsynchronized')
    assert g.effective() == active
    if reboot:
        g.stop(True)
        g.boot()
        g.running()
        g.authorize()
        assert g.api('system.status')['profile']=='lite'
        assert g.api('storage.status')['lastSave']>=saved
        events = g.api('events.list')['events']
        assert sum(e['kind'] == 'system.reboot' for e in events) == 1
        print('PASS separate kernel reboot, daemon restart and clock evidence', flush=True)
        assert g.effective() == active
        print('Boot persistence passed',flush=True)
    g.mounted_history()
    assert g.effective(74, 18) == active
    if upgrade:
        assert active == '/usr/lib/wrtflow/.wrtflow-v2/wrtflow', active
        g.shell('cd /usr/lib/wrtflow/.wrtflow-v2/wrtflow && set -- [phd]-*.wfg && test -s "$1"')
        assert v1_hashes(g) == original
        verify_range(g, old)
    g.uninstall()
    if upgrade:
        assert v1_hashes(g) == original
        g.shell('test -d /usr/lib/wrtflow/.wrtflow-v2/wrtflow && test "$(uci get wrtflow.main.days)" = 75')
        g.install('old')
        verify_range(g, old)
        start = int(g.shell('date +%s'))
        for _ in range(20):
            current = g.query(start, start+60)
            if current['covered'] > 0:
                break
            time.sleep(1)
        assert current['covered'] > 0 and current['days'] == 75
        print('PASS rollback preserved previous data and resumed sampling',flush=True)


def main():
    if not __debug__:
        raise SystemExit('Lifecycle verification requires Python assertions')
    p=argparse.ArgumentParser()
    p.add_argument('--fetch',action='store_true')
    p.add_argument('--ram',type=int,choices=(128,256,512),default=256)
    p.add_argument('--upgrade',action='store_true')
    p.add_argument('--reboot',action='store_true')
    p.add_argument('--arch',choices=('aarch64_generic','x86_64'),default='aarch64_generic')
    p.add_argument('--current',type=Path)
    p.add_argument('--previous',type=Path)
    args=p.parse_args()
    args.current = args.current or ROOT / f'dist/luci-app-wrtflow-{CURRENT}.{args.arch}.apk'
    args.previous = args.previous or ROOT / f'dist/luci-app-wrtflow-1.1.0-r3.{args.arch}.apk'
    for path in [args.current] + ([args.previous] if args.upgrade else []):
        if not path.is_file():
            p.error(f'Missing APK: {path}')
        print(path.name, hashlib.sha256(path.read_bytes()).hexdigest(), flush=True)
    firmware(args.fetch,args.arch)
    with tempfile.TemporaryDirectory(dir=CACHE) as work:
        g=Guest(Path(work),args.ram,args.current,args.previous if args.upgrade else None,args.arch)
        try:
            exercise(g,args.upgrade,args.reboot)
        except Exception:
            if g.qemu and g.qemu.poll() is None:
                try:
                    print(g.shell("logread -e wrtflow | tail -10; ubus list | grep -w wrtflow; ls -l /var/run/wrtflow",timeout=5,check=False))
                except (RuntimeError, OSError):
                    pass
            raise
        finally:
            g.stop()


if __name__=='__main__':
    main()
