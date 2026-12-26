"""Hermetic ARM64 ImmortalWrt data-plane regression. See contracts/router-network.md."""
import argparse
from concurrent.futures import ThreadPoolExecutor
import gzip
import hashlib
import json
import os
from pathlib import Path
import re
import secrets
import shlex
import shutil
import socket
import subprocess
import tarfile
import tempfile
import time

HERE = Path(__file__).resolve().parent
prefix = 'immortalwrt-25.12.2-armsr-armv8-generic-'
config = dict(version=1, data=dict(wans=['wan', 'wan2'], lans=['lan', 'guest'], lanTotal=True, autoServices=True,
    services=[dict(name='echo', proto='udp', ip='10.22.0.2', port=9000, external=19000)]))
nodes = {'router': [1, 2, 3, 4], 'client': [1], 'backend': [2], 'upstream': [3, 4]}


class Guest:
    def __init__(self, role, work, kernel, sockets, token):
        self.role = role
        self.log = work / (role + '.log')
        args = ['qemu-system-aarch64', '-machine', 'virt,accel=hvf', '-cpu', 'host',
                '-m', '384', '-nographic', '-nodefaults', '-serial', 'stdio', '-monitor', 'none',
                '-kernel', str(kernel), '-append', 'console=ttyAMA0 root=/dev/vda rootwait rw j04=' + token,
                '-drive', 'file=root.img,format=raw,snapshot=on,if=virtio',
                '-drive', 'file=data.tar,format=raw,readonly=on,if=virtio']
        if role == 'router':
            self.qmp = str(sockets / 'monitor')
            args += ['-qmp', f'unix:{self.qmp},server=on,wait=off']
        for link in nodes[role]:
            server = role == 'router'
            addr = f'addr.type=unix,addr.path={sockets}/link{link}'
            args += ['-netdev', f'stream,id=n{link},server={"on" if server else "off"},{addr}',
                     '-device', f'virtio-net-pci,netdev=n{link},mac=02:04:00:00:0{link}:0{1 if server else 2}']
        with self.log.open('wb') as log:
            self.proc = subprocess.Popen(args, cwd=work, stdin=subprocess.PIPE, stdout=log, stderr=log)

    def wait(self, pattern, offset=0, timeout=60):
        deadline = time.monotonic() + timeout
        while True:
            data = self.log.read_bytes()[offset:].decode(errors='replace').replace('\r', '')
            match = re.search(pattern, data)
            if match:
                return data[:match.start()], match
            if time.monotonic() > deadline or self.proc.poll() is not None:
                raise RuntimeError(f'{self.role}: waiting for {pattern}\n{data[-1500:]}')
            time.sleep(.1)

    def send(self, cmd):
        data = ("    " + cmd + '\r').encode()
        for i in range(0, len(data), 8):
            self.proc.stdin.write(data[i:i+8])
            self.proc.stdin.flush()
            time.sleep(.01)

    def command(self, cmd, timeout=10):
        offset = self.log.stat().st_size
        self.send(cmd + "; printf '\\nJ04RC=%d\\n' $?")
        output, match = self.wait(r'\nJ04RC=(\d+)\n', offset, timeout)
        if match[1] != '0':
            raise RuntimeError(f'{self.role}: {cmd}\n{output[-2000:]}')
        return output

    def carrier(self, up):
        # QEMU's private monitor only controls this guest's fourth virtio NIC.
        with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as conn:
            conn.settimeout(4)
            conn.connect(self.qmp)
            with conn.makefile('rb') as stream:
                if 'QMP' not in json.loads(stream.readline()):
                    raise RuntimeError('unexpected QMP greeting')
                for request in [{'execute': 'qmp_capabilities'},
                                {'execute': 'set_link', 'arguments': {'name': 'n4', 'up': up}}]:
                    conn.sendall(json.dumps(request).encode()+b'\n')
                    for _ in range(12):
                        reply = json.loads(stream.readline())
                        if 'event' not in reply:
                            if 'return' not in reply:
                                raise RuntimeError(reply)
                            break
                    else:
                        raise RuntimeError('missing QMP response')

    def close(self):
        self.proc.terminate()
        try:
            self.proc.wait(timeout=3)
        except subprocess.TimeoutExpired:
            self.proc.kill()
            self.proc.wait()


def run(args, work, sockets, guests):
    if not args.daemon.is_file():
        raise ValueError('expected a regular ARM64 daemon file')
    binary = args.daemon.read_bytes()
    if binary[:6] != b'\x7fELF\x02\x01' or binary[18:20] != b'\xb7\x00':
        raise ValueError('expected an ARM64 Linux ELF file')
    print('daemon SHA-256', hashlib.sha256(binary).hexdigest(), flush=True)
    token = secrets.token_hex(12)
    kernel = (args.images / (prefix + 'kernel.bin')).resolve()
    with gzip.open(args.images / (prefix + 'ext4-rootfs.img.gz')) as src, (work / 'root.img').open('wb') as dst:
        shutil.copyfileobj(src, dst)
    (work / 'token').write_text(token)
    fixture = json.loads(args.config.read_text()) if args.config else config
    data = fixture['data']
    if (fixture['version'] != 1 or data.get('autoServices') is not True or
            len(data['services']) != 1 or data['services'][0]['proto'] != 'udp'):
        raise ValueError('requires one UDP service and automatic TCP discovery')
    if args.exclude_guest:
        data['excludeInterfaces'] = ['eth1']
    (work / 'traffic.json').write_text(json.dumps(fixture))
    subprocess.run(['go', 'build', '-trimpath', '-o', work / 'peer', HERE / 'router-network.go'],
                   env=dict(os.environ, GOOS='linux', GOARCH='arm64', CGO_ENABLED='0', GOPROXY='off', GOTOOLCHAIN='local',
                            GOCACHE=str(work.parent / 'gocache')), check=True, timeout=180)
    inputs = {
        'token': work / 'token',
        'traffic.json': work / 'traffic.json',
        'peer': work / 'peer',
        'wrtflow': args.daemon.resolve(),
        'firewall.j04': HERE / 'router-network.firewall',
        'setup': HERE / 'router-network.sh',
    }
    if args.software_offload:
        rules = inputs['firewall.j04'].read_text()
        inputs['firewall.j04'] = work / 'software'
        inputs['firewall.j04'].write_text(rules.replace("flow_offloading '0'", "flow_offloading '1'"))
    with tarfile.open(work / 'data.tar', 'w', format=tarfile.USTAR_FORMAT) as tar:
        for name, source in inputs.items():
            tar.add(source, arcname=name, recursive=False)
    for role in nodes:
        if role != 'router':
            for _ in range(100):
                if (sockets / 'link4').is_socket():
                    break
                time.sleep(.05)
            else:
                raise RuntimeError(guests['router'].log.read_text()[-1500:])
        guests[role] = Guest(role, work, kernel, sockets, token)
    for node in guests.values():
        node.wait('Please press Enter|Please press ENTER')
        node.send('')
    # Wait for boot-time netifd setup before replacing the isolated guest config.
    time.sleep(6)

    def setup(node):
        node.wait('root@.*[#]')
        node.command('cd /tmp && tar xf /dev/vdb && sh setup ' + node.role, 30)
        return node.role

    with ThreadPoolExecutor(4) as pool:
        for role in pool.map(setup, guests.values()):
            print('ready', role, flush=True)
    router = guests['router']
    time.sleep(7)
    rules = router.command('cat daemon.log; nft list table inet wrtflow && nft list table netdev wrtflow')
    if rules.count('comment "wrtflow-v1"') != 2:
        raise RuntimeError(rules)
    print('PASS daemon-owned inet and netdev tables', flush=True)
    if args.software_offload:
        check_offload(guests)
    else:
        diagnostics(router, False)
        if args.exclude_guest:
            check_excluded(guests)
        else:
            check_paths(guests)


def documents(output):
    for line in output.splitlines():
        if line.startswith('{') and line.endswith('}'):
            yield json.loads(line)


def snapshot(router, packets=None):
    cmd = ('nft -j list counters inet; for s in up4 down4 up6 down6; do '
           'nft -j list set netdev wrtflow $s || break; done')
    docs = list(documents(router.command(cmd)))
    if len(docs) != 5:
        raise RuntimeError('incomplete nft snapshot')
    result = {}
    for doc in docs:
        for item in doc['nftables']:
            if 'counter' in item and item['counter']['table'] == 'wrtflow':
                c = item['counter']
                result[c['name']] = c['bytes']
                if packets is not None:
                    packets[c['name']] = c['packets']
            if 'set' in item:
                for entry in item['set'].get('elem', []):
                    elem = entry['elem']
                    mac, ip = elem['val']['concat']
                    result[item['set']['name'] + '/' + mac + '/' + ip] = elem['counter']['bytes']
    if not all(f'{d}{i}' in result for i in range(6) for d in 'du'):
        raise RuntimeError(f'expected two services and lanTotal, got {result}')
    return result


def check_wan(report, rows, wan):
    if min(report['covered'], report['clientSeconds']) < 5:
        raise RuntimeError('no coverage')
    wan_rows = [rows['i:eth2'], rows['i:eth3.44']]
    if wan != tuple(map(sum, zip(*wan_rows))) or any(min(pair) <= 0 for pair in wan_rows):
        raise RuntimeError('incorrect dual WAN sum')
    # IP lengths only. Interface totals may also contain L2 and neighbour traffic.
    for actual, minimum in zip(wan_rows, [(7060, 7060), (6180, 4260)]):
        if any(v < floor for v, floor in zip(actual, minimum)):
            raise RuntimeError(('WAN below delivered bytes', actual, minimum))


def check_paths(guests):
    router = guests['router']
    failures = []
    previous = snapshot(router)
    client = '02:04:00:00:01:02/10.11.0.2'
    client6 = '02:04:00:00:01:02/fd11::2'
    backend = '02:04:00:00:02:02/10.22.0.2'
    # Five UDP requests with 128 bytes each and five replies with 512 bytes.
    # The netdev egress hook includes the 14-byte Ethernet header.
    outbound = {'up4/' + client: 780, 'down4/' + client: 2770}
    inbound = {'down4/' + backend: 850, 'up4/' + backend: 2700}
    service = dict(inbound, d1=780, u1=2700)
    cases = [
        ('wan', 'client', '192.0.2.2:9000', outbound),
        ('wan2', 'client', '198.51.100.2:9000', outbound),
        ('ipv6', 'client', '[fd33::2]:9000', {'up6/' + client6: 880, 'down6/' + client6: 2870}),
        ('local', 'router', '198.51.100.2:9000', {'d0':2700,'u0':780}),
        ('lan', 'client', '10.22.0.2:9000', {'d5': 780, 'u5': 2700}),
        ('lan6', 'client', '[fd22::2]:9000', {'d5': 880, 'u5': 2800}),
        ('dnat', 'upstream', '192.0.2.1:19000', service),
        ('dnat2', 'upstream', '198.51.100.1:19000', service),
        ('other-port', 'upstream', '192.0.2.1:19001', inbound),
        ('hairpin', 'client', '192.0.2.1:19000', {'d2':780,'u2':2700}),
    ]
    for name, role, dest, expected in cases:
        try:
            response = guests[role].command('./peer send ' + dest)
            if '5 replies' not in response:
                raise RuntimeError(response)
        except RuntimeError as exc:
            failures.append((name, str(exc)))
        current = snapshot(router)
        delta = {k: current.get(k, 0)-previous.get(k, 0) for k in current.keys() | previous.keys()
                 if current.get(k, 0) != previous.get(k, 0)}
        previous = current
        print(name, dict(sorted(delta.items())), flush=True)
        # Background IPv6 neighbour discovery may also reach local counters.
        for k in ('d0', 'u0'):
            observed = delta.pop(k, 0)
            extra = observed - expected.get(k, 0)
            if not 0 <= extra < 780:
                failures.append((name, k, observed))
        if delta != {k: v for k, v in expected.items() if k not in ('d0', 'u0')}:
            failures.append((name, delta, expected))
    time.sleep(6)
    report = history(router)
    rows = totals(report)
    wan = report['total']['down'], report['total']['up']
    print('history (down, up)', rows, 'wan', wan, flush=True)
    try:
        check_wan(report, rows, wan)
    except RuntimeError as exc:
        failures.append(str(exc))
    client4 = (5540, 1560)
    client_v6 = (2870, 880)
    server = (2550, 8100)
    correct = {
        's:udp:19000:9000:10.22.0.2': (1560, 5400),
        'hairpin:udp:19000:9000:10.22.0.2': (780, 2700),
        'lan': (1660, 5500),
        'ipv6': client_v6,
        'ipv4': tuple(map(sum, zip(client4, server))),
        'd:02:04:00:00:01:02': tuple(map(sum, zip(client4, client_v6))),
        'd:02:04:00:00:02:02': server,
    }
    for key, expected in correct.items():
        if rows.get(key) != expected:
            failures.append((key, rows.get(key), expected))
    if rows['router'][0] < 2700 or rows['router'][1] < 780:
        failures.append('missing local traffic')
    if failures:
        print('UDP failures', failures, flush=True)
    else:
        print(f'PASS {len(cases)} paths, dual WAN sum, direction and history', flush=True)
    for check in (check_isolation, check_tcp, check_rebuild, check_pause, check_extra, check_carrier):
        try:
            check(guests)
        except (RuntimeError, KeyError, ValueError, StopIteration, AttributeError) as exc:
            print('FAIL', check.__name__, repr(exc), flush=True)
            failures.append((check.__name__, repr(exc)))
    if failures:
        raise RuntimeError(failures)


def history(router, start=-300, end=0):
    return next(documents(router.command(f'./wrtflow query {start} {end} wan')))


def totals(report):
    return {row['key']: (row['down'], row['up']) for row in report['rows']}


def number(router, command):
    output = router.command(command)
    return int(re.search(r'(?m)^([0-9]+)$', output)[1])


def check_isolation(guests):
    router = guests['router']

    def drops():
        output = router.command('nft list chain inet fw4 forward_guest')
        return int(re.search(r'counter packets (\d+) bytes \d+ jump drop_to_lan .*j04-isolate', output)[1])
    # A local probe first proves the LAN listener really is accepting packets.
    router.command('./peer send 10.11.0.2:9000')
    before = drops()
    guests['backend'].command('./peer blocked 10.11.0.2:9000')
    if drops() != before + 1:
        raise RuntimeError('guest packet did not hit the fw4 drop rule')
    print('PASS guest to LAN blocked by fw4', flush=True)


CLIENT = 'd:02:04:00:00:01:02'
BACKEND = 'd:02:04:00:00:02:02'
UDP = 's:udp:19000:9000:10.22.0.2'
HAIRPIN = 'hairpin:' + UDP[2:]


def api(router, method, **args):
    payload = json.dumps(dict(version=1, method=method, args=args), separators=(',', ':'))
    response = next(documents(router.command("echo " + shlex.quote(payload) + " | ./wrtflow api")))
    if response.get('version') != 1 or 'data' not in response:
        raise RuntimeError((method, response))
    return response['data']


def diagnostics(router, software, index=None):
    now = number(router, 'date +%s')
    status = api(router, 'traffic.diagnostics', **{'from': now-60, 'to': now})
    tel = status['telemetry']
    issues = {row['code'] for row in status['issues']}
    print('telemetry', tel, issues, flush=True)
    if (not tel['rules'] or status['hardwareOffload'] or tel['softwareOffload'] != software or
            (software and not tel['partial']) or ('offload' in issues) != software or
            'offload_unknown' in issues):
        raise RuntimeError('meter or offload state not reflected in diagnostics')
    if index is not None:
        link = next(w for w in tel['wans'] if w['name'] == 'wan2')
        if not link['known'] or not link['up'] or link['device'] != 'eth3.44' or link['index'] != str(index):
            raise RuntimeError(('stale WAN2 topology', link))


def change(before, after):
    return tuple(a-b for a, b in zip(after, before))


def verify_delta(base, report, expected, minimum=(0, 0), *, require_clients=True):
    coverage = ('covered', 'clientSeconds') if require_clients else ('covered',)
    before, after = totals(base), totals(report)
    if report['from'] != base['from'] or report['last'] <= base['last'] or any(
            report[k]-base[k] < 5 for k in coverage):
        raise RuntimeError(('missing fresh coverage', [(k, base[k], report[k]) for k in
                            ('from', 'last', *coverage)]))
    for key, pair in expected.items():
        delta = change(before.get(key, (0, 0)), after[key])
        if pair != delta:
            raise RuntimeError((key, delta, 'expected', pair))
    links = [change(before[k], after[k]) for k in ('i:eth2', 'i:eth3.44')]
    wan = tuple(report['total'][k]-base['total'][k] for k in ('down', 'up'))
    print('history delta', expected, links, wan, flush=True)
    if wan != tuple(map(sum, zip(*links))) or min(*links[0], *links[1]) < 0 or any(
            not lower <= value < 65536 for value, lower in zip(wan, minimum)):
        raise RuntimeError(('unexpected WAN change', wan, links))
    return links


def next_report(router, base):
    return history(router, base['from'])


def check_tcp(guests):
    router = guests['router']
    baseline = history(router)
    p0, p1 = {}, {}
    before = snapshot(router, p0)
    if 'TCP reply 8192' not in guests['upstream'].command('./peer tcp 192.0.2.1:19080'):
        raise RuntimeError('missing TCP response')
    time.sleep(1)
    after = snapshot(router, p1)
    delta = {k: after[k] - before.get(k, 0) for k in after if after[k] != before.get(k, 0)}
    print('fw4 TCP', delta, flush=True)
    backend = '/02:04:00:00:02:02/10.22.0.2'
    down, up = delta['d3'], delta['u3']
    if not 128 < down < up or up <= 8192 or delta['up4' + backend] != up or delta['down4' + backend] <= down:
        raise RuntimeError('wrong TCP direction or packet accounting')
    requests, replies = (p1[k]-p0[k] for k in ('d3','u3'))
    edge = delta['down4' + backend]
    if not (1 <= requests <= 32 and 1 <= replies <= 32 and
            128+40*requests <= down <= 128+120*requests and
            8192+40*replies <= up <= 8192+120*replies and edge == down+14*requests):
        raise RuntimeError(('TCP headers or packet count mismatch', requests, replies, delta))
    if set(delta) - {'d0', 'u0', 'd3', 'u3', 'up4' + backend, 'down4' + backend}:
        raise RuntimeError('TCP leaked into unrelated counters')
    time.sleep(6)
    report = next_report(router, baseline)
    key = 's:tcp:19080:9080:10.22.0.2'
    if totals(report).get(key) != (down, up) or not any(
            row['key'] == key and row['name'] == 'j04-auto' for row in report['rows']):
        raise RuntimeError('missing UCI-discovered TCP service history')
    verify_delta(baseline, report, {key: (down, up), BACKEND: (edge, up), 'ipv4': (edge, up),
                                    CLIENT: (0, 0)}, (down, up))
    print('PASS TCP DNAT and automatic UCI discovery', flush=True)


def check_rebuild(guests):
    router = guests['router']
    index = 'cat /sys/class/net/eth3.44/ifindex'
    old = number(router, index)
    if api(router, 'alerts.status')['active'] != 0:
        raise RuntimeError('unexpected initial alarm')
    prior = api(router, 'quality.summary')['changes']
    router.command('ifdown wan2 && sleep 7 && test ! -e /sys/class/net/eth3.44', timeout=20)
    # Losing the ifindex can produce an unknown sample before netifd confirms
    # down. Do not synthesize a down transition across that unknown interval.
    try:
        for _ in range(10):
            link = wan2_state(router)
            if link['known'] and not link['up']:
                break
            time.sleep(2)
        else:
            raise RuntimeError('WAN2 was never observed down')
    except Exception:
        router.command('ifup wan2')
        raise
    guests['client'].command('./peer send 192.0.2.2:9000')
    router.command('ifup wan2 && sleep 4')
    new = number(router, index)
    if old == new:
        raise RuntimeError('VLAN was not recreated')
    # Wait for netifd refresh, meter reinstall and at least one valid baseline.
    for _ in range(20):
        rules = router.command('nft list table inet wrtflow')
        if 'eth3.44' in rules and '19080' in rules:
            break
        time.sleep(2)
    else:
        raise RuntimeError('WAN2 missing from restored nft rules')
    time.sleep(11)
    baseline = history(router)
    before = totals(baseline)
    guests['client'].command('./peer send 198.51.100.2:9000')
    guests['upstream'].command('./peer send 198.51.100.1:19000')
    time.sleep(6)
    report = next_report(router, baseline)
    after = totals(report)
    key = 's:udp:19000:9000:10.22.0.2'
    diff = tuple(a - b for a, b in zip(after[key], before[key]))
    if diff != (780, 2700):
        raise RuntimeError(f'WAN2 DNAT did not recover: {diff}')
    changes = tuple(a - b for a, b in zip(after['i:eth3.44'], before['i:eth3.44']))
    if not all(3480 <= v < 65536 for v in changes):
        raise RuntimeError(f'WAN2 invalid post-rebuild deltas {changes}')
    if max(report['total'].values()) > 1048576:
        raise RuntimeError('WAN2 reset inflated WAN history')
    verify_delta(baseline, report, {CLIENT: (2770,780), BACKEND: (850,2700), 'ipv4': (3620,3480),
                                    UDP: (780,2700), HAIRPIN: (0,0)}, (3480,3480))
    diagnostics(router, False, new)
    check_redial(router, prior, 1)
    print('PASS WAN2 VLAN recreated', old, '->', new, changes, flush=True)


def wan2_state(router):
    now = number(router, 'date +%s')
    data = api(router, 'traffic.diagnostics', **{'from': now-30, 'to': now})
    state = next(w for w in data['telemetry']['wans'] if w['name']=='wan2')
    print('WAN2', state, flush=True)
    return state


def check_carrier(guests):
    router = guests['router']
    prior = api(router, 'quality.summary')['changes']
    router.carrier(False)
    try:
        for _ in range(12):
            link = wan2_state(router)
            if link['known'] and not link['up']:
                break
            time.sleep(.5)
        else:
            raise RuntimeError('missed WAN2 carrier loss')
    finally:
        router.carrier(True)
    # Check again beyond the 30-second netifd refresh, when stale uptime
    # could cause a second, fictitious redial.
    time.sleep(37)
    guests['client'].command('./peer send 198.51.100.2:9000')
    diagnostics(router, False, number(router, 'cat /sys/class/net/eth3.44/ifindex'))
    check_redial(router, prior, 2)
    print('PASS fast carrier recovery without duplicate redial', flush=True)


def check_redial(router, prior, count):
    changes = api(router, 'quality.summary')['changes']
    transitions = [(c['name'], c['kind']) for c in changes[len(prior):] if c['kind'] != 'wan.ip']
    alerts = api(router, 'alerts.status')
    events = api(router, 'alerts.history')['alerts']
    print('redial', transitions, alerts, events, flush=True)
    signals = api(router, 'system.status')['signals']
    expected = [('wan2', k) for k in ('wan.down', 'wan.up', 'wan.redial')]
    # Only removing the interface altogether can introduce an unknown gap.
    allowed = [expected, expected[1:]] if count == 1 else [expected]
    if changes[:len(prior)] != prior or transitions not in allowed or signals['quality.redials'] != count:
        raise RuntimeError(('incorrect WAN2 redial sequence', transitions, signals))
    if (alerts['active'] != 1 or not alerts['states']['redial']['active'] or
            [(e['id'],e['kind'],e['key']) for e in events] != [('redial','open','wan')]):
        raise RuntimeError('missing or duplicate active redial alarm')


def check_extra(guests):
    router, client = guests['router'], guests['client']
    base = history(router)
    replies = client.command('./peer send 192.0.2.2:9000 & p=$!; ./peer send 198.51.100.2:9000 && wait $p')
    if replies.count('5 replies') != 2:
        raise RuntimeError(replies)
    # The upstream has one route to fd11::/64 via WAN1, even for a WAN2 source.
    client.command('./peer send [fd44::2]:9000')
    time.sleep(6)
    report = next_report(router, base)
    links = verify_delta(base, report, {CLIENT: (8410,2440), 'ipv4': (5540,1560),
                                       'ipv6': (2870,880)}, (8200,2440))
    if any(not lo <= v < lo + 780 for link, floors in zip(links, [(5500,780),(2700,1660)])
           for v, lo in zip(link, floors)):
        raise RuntimeError(('WAN direction or asymmetric routing', links))
    print('PASS simultaneous dual WAN and asymmetric IPv6 reply', flush=True)
    before = snapshot(router)
    client.command('./peer tcp 192.0.2.1:19080')
    time.sleep(1)  # Let the FIN exchange reach the counters.
    after = snapshot(router)
    changed = {k: after[k]-before.get(k,0) for k in after if after[k]!=before.get(k,0)}
    pair = changed['d4'], changed['u4']
    if set(changed)-{'d4','u4','d0','u0'} or not (128 < pair[0] < 4096 and 8192 < pair[1] < 12288):
        raise RuntimeError(('TCP hairpin attribution', changed))
    time.sleep(6)
    verify_delta(report, next_report(router,report), {'hairpin:tcp:19080:9080:10.22.0.2': pair,
                 's:tcp:19080:9080:10.22.0.2': (0,0), CLIENT: (0,0), BACKEND: (0,0), 'ipv4': (0,0)})
    print('PASS TCP hairpin', pair, flush=True)


def check_excluded(guests):
    router, client = guests['router'], guests['client']
    rules = router.command('nft list table netdev wrtflow')
    if ('device "eth1"' in rules or '10.22.0.0/24' not in rules or 'fd22::/64' not in rules):
        raise RuntimeError('excluded guest still attached or missing local prefixes')
    base = history(router)
    for target in ('192.0.2.2:9000', '[fd33::2]:9000'):
        client.command('./peer send ' + target)
    time.sleep(6)
    report = next_report(router, base)
    verify_delta(base, report, {CLIENT: (5640, 1660), 'ipv4': (2770, 780),
                               'ipv6': (2870, 880)}, (5500, 1660))
    for target in ('10.22.0.2:9000', '[fd22::2]:9000'):
        client.command('./peer send ' + target)
    check_isolation(guests)
    time.sleep(6)
    after = next_report(router, report)
    verify_delta(report, after, {CLIENT: (0, 0), 'ipv4': (0, 0), 'ipv6': (0, 0)})
    if totals(after).get(BACKEND, (0, 0)) != (0, 0):
        raise RuntimeError('excluded guest counted as internet traffic')
    print('PASS excluded guest, dual-stack LAN replies and reverse drop', flush=True)


def check_offload(guests):
    router = guests['router']
    rules = router.command('nft list table inet fw4')
    if 'flowtable' not in rules or not re.search(r'flow (?:add|offload) @', rules):
        raise RuntimeError('fw4 did not install a flowtable and forwarding rule')
    diagnostics(router, True)
    router.command("nft 'add table inet j14; add chain inet j14 audit { type filter hook forward priority -10; policy accept; }; add rule inet j14 audit iifname eth0 oifname eth2 udp dport 9000 counter'")
    base = history(router)
    if '64 replies' not in guests['client'].command('./peer burst 192.0.2.2:9000'):
        raise RuntimeError('burst failed')
    rules = router.command('nft list chain inet j14 audit')
    hits = int(re.search(r'counter packets (\d+)', rules)[1])
    time.sleep(6)
    report = next_report(router, base)
    # Offload may bypass client counters. WAN history must still advance.
    wan = verify_delta(base, report, {}, require_clients=False)[0]
    print('software offload: delivered 64, forward packets', hits, 'WAN', wan, flush=True)
    if not 0 < hits < 64 or wan[0] < 64*540 or wan[1] < 64*156:
        raise RuntimeError('software offload bypass not observed or incomplete WAN accounting')
    print('PASS software flow bypass and accounting warning',flush=True)


def check_pause(guests):
    router = guests['router']
    peer = guests['client']
    key = 'd:02:04:00:00:01:02'
    baseline = history(router)
    before = totals(baseline)[key]
    started = number(router, 'kill -STOP $(cat daemon.pid) && date +%s')
    try:
        peer.command('./peer send 192.0.2.2:9000')
        router.command('sleep 21', timeout=45)
    finally:
        ended = number(router, 'kill -CONT $(cat daemon.pid) && date +%s')
    time.sleep(11)
    gap = history(router, started + 5, ended - 5)
    if ended - started < 21 or gap['covered'] or gap['clientSeconds']:
        raise RuntimeError(f'unexpected coverage across pause {gap}')
    resumed = next_report(router, baseline)
    if totals(resumed)[key] != before:
        raise RuntimeError('paused traffic incorrectly attributed after resume')
    missed = tuple(resumed['total'][k]-baseline['total'][k] for k in ('down','up'))
    if not (0 <= missed[0] < 2700 and 0 <= missed[1] < 780) or any(gap['total'].values()):
        raise RuntimeError(('pause traffic credited to WAN', missed))
    peer.command('./peer send 192.0.2.2:9000')
    time.sleep(6)
    report = next_report(router, resumed)
    links = verify_delta(resumed, report, {CLIENT: (2770, 780), 'ipv4': (2770, 780)}, (2700, 780))
    if not (2700 <= links[0][0] < 5400 and 780 <= links[0][1] < 1560):
        raise RuntimeError(('unexpected recovery WAN1 bytes', links))
    after = totals(report)[key]
    if (after[0] - before[0], after[1] - before[1]) != (2770, 780) or report['last'] <= ended:
        raise RuntimeError(f'capture did not recover: {before} -> {after}')
    print('PASS pause', ended - started, 'seconds, gap and resume', flush=True)


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('--images', required=True, type=Path)
    p.add_argument('--daemon', default=HERE.parent / 'build/wrtflow', type=Path)
    p.add_argument('--config', type=Path)
    scenario = p.add_mutually_exclusive_group()
    scenario.add_argument('--software-offload', action='store_true')
    scenario.add_argument('--exclude-guest', action='store_true')
    args = p.parse_args()
    cache = HERE.parent / '.work'
    cache.mkdir(exist_ok=True)
    guests = {}
    with tempfile.TemporaryDirectory(dir=cache) as tmp, tempfile.TemporaryDirectory(dir='/tmp') as sockets:
        try:
            run(args, Path(tmp), Path(sockets), guests)
        finally:
            for node in guests.values():
                node.close()


if __name__ == '__main__':
    main()
