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
import time
import urllib.parse

ROOT = Path(__file__).resolve().parents[1]
CACHE = ROOT / '.work' / 'vm'
BASE = 'https://downloads.immortalwrt.org/releases/25.12.2/targets/armsr/armv8/'
PREFIX = 'immortalwrt-25.12.2-armsr-armv8-generic-'
IMAGES = {
    PREFIX + 'kernel.bin': 'ac821b8f23495f788fbc0f54e8fedd034ec214c41d2e34525147e004dc7648db',
    PREFIX + 'ext4-rootfs.img.gz': '5b531f01262b36bb4f69ef431c63857772ae2059dd26fd55f36a3107cc629e8a',
}
LUCI = '/cgi-bin/luci/admin/status/wrtflow'


def firmware(download):
    CACHE.mkdir(parents=True, exist_ok=True)
    fetch = runpy.run_path(str(ROOT / 'tools/package-fetch.py'))['fetch']
    for name, digest in IMAGES.items():
        if download:
            fetch(CACHE, BASE + name, digest)
        path = CACHE / name
        if not path.is_file() or hashlib.sha256(path.read_bytes()).hexdigest() != digest:
            raise SystemExit('Missing or invalid ' + name + ', use --fetch for pinned images')


class Guest:
    def __init__(self, tmp, ram, current, previous):
        with gzip.open(CACHE / (PREFIX + 'ext4-rootfs.img.gz')) as src, (tmp / 'root.img').open('wb') as dst:
            shutil.copyfileobj(src, dst)
        with tarfile.open(tmp / 'inputs.tar', 'w', format=tarfile.USTAR_FORMAT) as dest:
            dest.add(current, arcname='new.apk')
            if previous:
                dest.add(previous, arcname='old.apk')
        with socket.socket() as s:
            s.bind(('127.0.0.1', 0))
            self.port = s.getsockname()[1]
        fast = platform.system() == 'Darwin' and platform.machine() == 'arm64'
        self.cmd = [
            'qemu-system-aarch64', '-machine', 'virt,accel=' + ('hvf' if fast else 'tcg'),
            '-cpu', 'host' if fast else 'cortex-a72', '-smp', '2', '-m', str(ram),
            '-nographic', '-nodefaults', '-monitor', 'none', '-serial', 'stdio', '-no-reboot',
            '-kernel', str(CACHE / (PREFIX + 'kernel.bin')),
            '-append', 'console=ttyAMA0 root=/dev/vda rootwait rw',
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
        self.shell('tar -xf /dev/vdb -C /tmp')
        self.shell('for i in $(seq 1 50); do ip link show br-lan >/dev/null 2>&1 && break; sleep 1; done; ip addr add 10.81.0.15/24 dev br-lan', 75)
        print('Guest Linux', self.shell('uname -r; uname -m'), flush=True)
        self.cookie = self.token = ''

    def stop(self, reboot=False):
        if not self.qemu or self.qemu.poll() is not None:
            return
        try:
            self.send(('sync; reboot -f' if reboot else 'sync; poweroff -f'))
            self.qemu.wait(timeout=12)
        except (subprocess.TimeoutExpired, BrokenPipeError):
            self.qemu.terminate()
            self.qemu.wait(timeout=10)
            if reboot:
                raise

    def request(self, suffix='', fields=None, auth=True):
        conn = http.client.HTTPConnection('127.0.0.1', self.port, timeout=22)
        try:
            headers = {'Accept':'*/*'}
            if self.cookie and auth:
                headers['Cookie'] = self.cookie
            data = None
            if fields is not None:
                headers['Content-Type'] = 'application/x-www-form-urlencoded'
                data = urllib.parse.urlencode(fields)
            conn.request('GET' if fields is None else 'POST', LUCI+suffix, data, headers)
            resp = conn.getresponse()
            body = resp.read(4 << 20)
            return resp.status, dict((k.lower(),v) for k,v in resp.getheaders()), body
        finally:
            conn.close()

    def login(self):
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
        code, headers, _ = self.request(fields={'luci_username':'root','luci_password':''},auth=False)
        assert code in (302,303) and 'set-cookie' in headers, ('login',code)
        self.cookie = headers['set-cookie'].split(';',1)[0]

    def install(self, name='new'):
        self.shell('apk --no-network add --allow-untrusted /tmp/'+name+'.apk')
        self.running()
        print('Installed', self.shell('apk list -I luci-app-wrtflow 2>/dev/null'), flush=True)

    def running(self):
        self.shell('for i in $(seq 1 25); do [ -S /var/run/wrtflow/data.sock ] && pidof wrtflow >/dev/null && exit 0; sleep 1; done; logread -e wrtflow | tail -12; exit 1')
        self.shell('/etc/init.d/wrtflow enabled; test "$(pidof wrtflow | wc -w)" -eq 1')

    def json(self, suffix, fields=None):
        code, headers, body = self.request(suffix, fields)
        if code != 200 or 'application/json' not in headers.get('content-type',''):
            raise RuntimeError('LuCI HTTP %s on %s, %s' % (code,suffix,body[:400]))
        doc = json.loads(body)
        if doc.get('error'):
            raise RuntimeError('LuCI request failed ' + str(doc['error']))
        return doc

    def api(self, method, args=None, write=False):
        fields = {'request': json.dumps({'version':1,'method':method,'args':args or {}},separators=(',',':'))}
        if write:
            fields['token'] = self.token
        return self.json('/manage' if write else '/api',fields)['data']

    def authorize(self):
        self.login()
        for suffix in ('/session','/api?method=system.status','/metrics','/events','/data','/manage'):
            assert self.request(suffix,auth=False)[0] in (401,403,302), suffix
        session = self.json('/session')['data']
        assert session['writable'] and session.get('token'), 'missing LuCI write ACL'
        self.token = session['token']

    def check(self):
        self.shell('wrtflow rpcd list | grep -q manage; ubus -v list wrtflow | grep -q manage')
        self.shell("""ubus call wrtflow read '{"method":"system.status","args":{}}' | grep -q clockStable""")
        self.authorize()
        code,headers,body = self.request()
        assert code==200 and len(body)>50000 and 'sha256-' in headers['content-security-policy']
        status = self.api('system.status')
        assert status['clockStable'] and 'alerts' in status['modules']
        assert self.json('/api?method=system.status')['data']['profile']=='standard'
        self.shell('wrtflow query -300 0 wan | grep -q covered')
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
        assert key not in self.shell('logread -e wrtflow | tail -10')
        code,_,body=self.request('/metrics')
        assert code==200 and b'wrtflow_' in body, ('metrics',code,body[:50])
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
        assert st['lastResult']=='ok' and st['backups'] and st['bytes']>0, st
        print('ACL, CSRF, LuCI, ubus, metrics, SSE, backup passed. Coverage',result['covered'],
              self.shell('grep VmRSS /proc/$(pidof wrtflow)/status'), flush=True)
        self.shell('/etc/init.d/wrtflow stop; sleep 2; ! pidof wrtflow && ! nft list table netdev wrtflow 2>/dev/null')
        self.shell('/etc/init.d/wrtflow start')
        self.running()
        assert self.api('system.status')['profile']=='lite'
        assert self.api('storage.status')['lastSave']>=st['lastSave']
        assert self.json('/data?target=wan&from=-1800&to=0')['covered']>=result['covered']
        return st['lastSave']


def exercise(g, upgrade, reboot):
    g.boot()
    if upgrade:
        g.install('old')
        g.shell("uci set wrtflow.main.days=75; uci commit wrtflow")
        g.login()
        for _ in range(24):
            old=g.json('/data?target=wan&from=-1800&to=0')
            if old.get('covered',0)>0:
                break
            time.sleep(1)
        assert old.get('covered',0)>0, 'empty previous version'
        g.shell('/etc/init.d/wrtflow stop; sleep 2; test -f "$(ls /usr/lib/wrtflow/h-*.wfg | head -1)"')
        print('Previous version coverage',old['covered'],flush=True)
    g.install()
    if upgrade:
        g.shell('test "$(uci get wrtflow.main.days)" = 75')
        assert json.loads(g.shell('wrtflow query -1800 0 wan'))['covered']>=old['covered']
    saved=g.check()
    if reboot:
        g.stop(True)
        g.boot()
        g.running()
        g.authorize()
        assert g.api('system.status')['profile']=='lite'
        assert g.api('storage.status')['lastSave']>=saved
        print('Boot persistence passed',flush=True)
    g.shell('apk --no-network del luci-app-wrtflow; sleep 2; test ! -e /usr/sbin/wrtflow && ! pidof wrtflow && test -d /etc/wrtflow.d && ! ubus list | grep -qx wrtflow')
    print('Uninstall and registration cleanup passed',flush=True)
    if upgrade:
        g.install('old')
        g.shell('wrtflow query -1800 0 wan | grep -q covered')
        print('Previous binary reinstalled',flush=True)


def main():
    p=argparse.ArgumentParser()
    p.add_argument('--fetch',action='store_true')
    p.add_argument('--ram',type=int,choices=(128,256,512),default=256)
    p.add_argument('--upgrade',action='store_true')
    p.add_argument('--reboot',action='store_true')
    p.add_argument('--current',type=Path,default=ROOT/'dist/luci-app-wrtflow-2.0.0-r1.aarch64_generic.apk')
    p.add_argument('--previous',type=Path,default=ROOT/'dist/luci-app-wrtflow-1.1.0-r3.aarch64_generic.apk')
    args=p.parse_args()
    firmware(args.fetch)
    with tempfile.TemporaryDirectory(dir=CACHE) as work:
        g=Guest(Path(work),args.ram,args.current,args.previous if args.upgrade else None)
        try:
            exercise(g,args.upgrade,args.reboot)
        except Exception:
            if g.qemu and g.qemu.poll() is None:
                print(g.shell("logread -e wrtflow | tail -10; ubus list | grep -w wrtflow; ls -l /var/run/wrtflow",check=False))
            raise
        finally:
            g.stop()


if __name__=='__main__':
    main()
