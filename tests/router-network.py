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
import shutil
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
    (work / 'traffic.json').write_text(json.dumps(fixture))
    subprocess.run(['go', 'build', '-trimpath', '-o', work / 'peer', HERE / 'router-network.go'],
                   env=dict(os.environ, GOOS='linux', GOARCH='arm64', CGO_ENABLED='0', GOPROXY='off', GOTOOLCHAIN='local',
                            GOCACHE=str(work.parent / 'gocache')), check=True)
    inputs = {
        'token': work / 'token',
        'traffic.json': work / 'traffic.json',
        'peer': work / 'peer',
        'wrtflow': args.daemon.resolve(),
        'firewall.j04': HERE / 'router-network.firewall',
        'setup': HERE / 'router-network.sh',
    }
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
    check_paths(guests)


def documents(output):
    for line in output.splitlines():
        if line.startswith('{'):
            yield json.loads(line)


def snapshot(router):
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
            if 'set' in item:
                for entry in item['set'].get('elem', []):
                    elem = entry['elem']
                    mac, ip = elem['val']['concat']
                    result[item['set']['name'] + '/' + mac + '/' + ip] = elem['counter']['bytes']
    if not all(f'{d}{i}' in result for i in range(6) for d in 'du'):
        raise RuntimeError(f'expected two services and lanTotal, got {result}')
    return result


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
    if report['covered'] <= 0 or report['clientSeconds'] <= 0:
        failures.append('no coverage')
    wan_rows = [rows['i:eth2'], rows['i:eth3.44']]
    if wan != tuple(map(sum, zip(*wan_rows))) or any(min(pair) <= 0 for pair in wan_rows):
        failures.append('incorrect dual WAN sum')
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
    for check in (check_isolation, check_tcp, check_rebuild, check_pause):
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


def check_tcp(guests):
    router = guests['router']
    before = snapshot(router)
    guests['upstream'].command('./peer tcp 192.0.2.1:19080')
    time.sleep(1)
    after = snapshot(router)
    delta = {k: after[k] - before.get(k, 0) for k in after if after[k] != before.get(k, 0)}
    print('fw4 TCP', delta, flush=True)
    backend = '/02:04:00:00:02:02/10.22.0.2'
    down, up = delta['d3'], delta['u3']
    if not 128 < down < up or up <= 8192 or delta['up4' + backend] != up or delta['down4' + backend] <= down:
        raise RuntimeError('wrong TCP direction or packet accounting')
    if set(delta) - {'d0', 'u0', 'd3', 'u3', 'up4' + backend, 'down4' + backend}:
        raise RuntimeError('TCP leaked into unrelated counters')
    time.sleep(6)
    report = history(router)
    key = 's:tcp:19080:9080:10.22.0.2'
    if totals(report).get(key) != (down, up) or not any(
            row['key'] == key and row['name'] == 'j04-auto' for row in report['rows']):
        raise RuntimeError('missing UCI-discovered TCP service history')
    print('PASS TCP DNAT and automatic UCI discovery', flush=True)


def check_rebuild(guests):
    router = guests['router']
    index = 'cat /sys/class/net/eth3.44/ifindex'
    old = number(router, index)
    router.command('ifdown wan2 && sleep 7 && test ! -e /sys/class/net/eth3.44', timeout=20)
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
    report = history(router)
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
    print('PASS WAN2 VLAN recreated', old, '->', new, changes, flush=True)


def check_pause(guests):
    router = guests['router']
    peer = guests['client']
    key = 'd:02:04:00:00:01:02'
    before = totals(history(router))[key]
    started = number(router, 'kill -STOP $(cat daemon.pid) && date +%s')
    try:
        peer.command('./peer send 192.0.2.2:9000')
        router.command('sleep 21', timeout=45)
    finally:
        ended = number(router, 'kill -CONT $(cat daemon.pid) && date +%s')
    time.sleep(11)
    gap = history(router, started + 5, ended - 5)
    if ended - started < 20 or gap['covered'] or gap['clientSeconds']:
        raise RuntimeError(f'unexpected coverage across pause {gap}')
    if totals(history(router))[key] != before:
        raise RuntimeError('paused traffic incorrectly attributed after resume')
    peer.command('./peer send 192.0.2.2:9000')
    time.sleep(6)
    report = history(router)
    after = totals(report)[key]
    if (after[0] - before[0], after[1] - before[1]) != (2770, 780) or report['last'] <= ended:
        raise RuntimeError(f'capture did not recover: {before} -> {after}')
    print('PASS pause', ended - started, 'seconds, gap and resume', flush=True)


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('--images', required=True, type=Path)
    p.add_argument('--daemon', default=HERE.parent / 'build/wrtflow', type=Path)
    p.add_argument('--config', type=Path)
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
