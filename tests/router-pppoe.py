#!/usr/bin/env python3
"""J46. Offline ARM64 PPPoE on two private QEMU Unix links.

Use --check to validate firmware, offline builds and assertion controls only.
Use --run only with guest authorization. Three guests share no host networking.
"""
import argparse
import gzip
import hashlib
import json
import os
from pathlib import Path
import re
import runpy
import secrets
import shlex
import shutil
import struct
import subprocess
import sys
import tarfile
import tempfile
import time

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent
J04 = runpy.run_path(str(HERE / 'router-network.py'))
# Keep the J04 MAC assignment. Link 2 goes directly to the AC, no backend.
J04['nodes'].clear()
J04['nodes'].update(router=[1, 2], client=[1], upstream=[2])
PPP = 'pppoe-wan'
PHY = 'eth1'
BURSTS = 12
PACKETS = 64 * BURSTS
MINIMUM = (540 * PACKETS, 156 * PACKETS)
api = J04['api']
history = J04['history']


def require(ok, evidence):
    if not ok:
        raise RuntimeError(evidence)


def validate_elf(data, name):
    # ELF64 little-endian ARM64. Both stripped executables and PIE may be used.
    error = name + ': expected a complete ARM64 executable'
    require(len(data) >= 64 and data[:7] == b'\x7fELF\x02\x01\x01', error)
    kind, machine, version, entry, phoff, shoff, _, size, stride, count, shsize, shnum, _ = (
        struct.unpack_from('<HHIQQQIHHHHHH', data, 16))
    require(kind in (2, 3) and machine == 183 and version == 1 and size == 64 and
            entry > 0 and entry % 4 == 0 and stride == 56 and 0 < count <= 1024 and
            64 <= phoff <= len(data) - stride * count, error)
    if shoff or shnum:
        require(shsize == 64 and shnum > 0 and 64 <= shoff <= len(data) - shsize * shnum, error)
    executable = False
    for i in range(count):
        typ, flags, offset, addr, _, filesz, memsz, align = struct.unpack_from(
            '<IIQQQQQQ', data, phoff + i * stride)
        if typ == 0:
            continue
        require(offset + filesz <= len(data), error)
        if typ == 1:  # PT_LOAD
            require(filesz <= memsz and addr + memsz <= 1 << 64 and
                    (align <= 1 or (align & (align-1) == 0 and (addr-offset) % align == 0)), error)
            if flags & 1 and addr <= entry and entry + 4 <= addr + filesz:
                executable = True
    require(executable, error)


def prepare(work, images, daemon):
    subprocess.run([sys.executable, '-B', HERE / 'router-pppoe-checks.py'], check=True, timeout=30)
    subprocess.run(['sh', '-n', HERE / 'router-pppoe.sh'], check=True, timeout=10)
    hashes = runpy.run_path(str(HERE / 'router-lifecycle.py'))['IMAGES']
    for name, expected in hashes.items():
        require(hashlib.sha256((images / name).read_bytes()).hexdigest() == expected, name)
    kernel = (images / (J04['prefix'] + 'kernel.bin')).resolve()
    with gzip.open(images / (J04['prefix'] + 'ext4-rootfs.img.gz')) as src, (work / 'root.img').open('wb') as dst:
        shutil.copyfileobj(src, dst)
    env = dict(os.environ, GOOS='linux', GOARCH='arm64', GOMAXPROCS='2', GOWORK='off',
               CGO_ENABLED='0', GOENV='off', GOFLAGS='', GOPROXY='off', GOSUMDB='off',
               GOTOOLCHAIN='local', GOCACHE=str(work.parent / 'j46-cache'))
    subprocess.run(['go', 'test', '-mod=readonly', './tests/router-pppoe-discovery.go',
                    './tests/router-pppoe-discovery_test.go'], cwd=ROOT, check=True, timeout=180,
                   env={k: v for k, v in env.items() if k not in ('GOOS', 'GOARCH')})
    token = secrets.token_hex(12)
    (work / 'token').write_text(token)
    with tarfile.open(work / 'data.tar', 'w', format=tarfile.USTAR_FORMAT) as disk:
        disk.add(work / 'token', arcname='token')
        disk.add(HERE / 'router-pppoe.sh', arcname='setup')
        for name, source in [('ac', './tests/router-pppoe.go'), ('peer', './tests/router-network.go'),
                             ('wrtflow', './daemon')]:
            path = work / name
            external = name == 'wrtflow' and daemon is not None
            if external:
                require(daemon.is_file() and daemon.stat().st_size <= 64 << 20, 'invalid daemon file')
                shutil.copyfile(daemon, path)
            else:
                subprocess.run(['go', 'build', '-mod=readonly', '-buildvcs=false', '-trimpath',
                                '-ldflags=-s -w', '-o', path, source] +
                               (['./tests/router-pppoe-discovery.go'] if name == 'ac' else []),
                               cwd=ROOT, env=env,
                               check=True, timeout=240)
            data = path.read_bytes()
            validate_elf(data, name)
            print(name, 'external' if external else 'built', hashlib.sha256(data).hexdigest(), flush=True)
            disk.add(path, arcname=name)
    return kernel, token


def pair(row):
    values = row['down'], row['up']
    require(all(type(v) is int and v >= 0 for v in values), values)
    return values


def mapping(diag, software, source):
    tel = diag['telemetry']
    issues = [i['code'] for i in diag['issues']]
    require(tel['softwareOffload'] is software and not diag['hardwareOffload'] and
            ('offload' in issues) == software and 'offload_unknown' not in issues and
            (not software or tel['partial']) and tel['rules'], ('offload', tel, issues))
    wan, = tel['wans']
    row, = diag['pppoe']
    require(wan['known'] and wan['up'] and wan['protocol'] == 'pppoe' and
            wan['name'] == row['name'] == 'wan' and wan['device'] == row['logical'] == PPP and
            wan['carrier'] == row['carrier'] == PHY and row['source'] == source, (wan, row))
    if source == 'unavailable':
        require('counterDevice' not in wan and 'pppoe_conflict' in issues, (wan, issues))
    else:
        require(wan['counterDevice'] == (PHY if source == 'carrier' else PPP) and
                'pppoe_conflict' not in issues, (wan, issues))
    return row


def verify(report, diag, software, source, hits):
    row = mapping(diag, software, source)
    seconds = report['to'] - report['from']
    conflict = source == 'unavailable'
    covered = 0 if conflict else seconds
    require(seconds >= 5 and report['covered'] == covered and
            row['session']['seconds'] == row['underlay']['seconds'] == seconds,
            ('missing common observations or wrong WAN coverage', seconds, report['covered'], row))
    logical, physical = pair(row['session']), pair(row['underlay'])
    raw = {r['key']: pair(r) for r in report['rows']}
    require(raw.get('i:' + PPP) == logical and raw.get('i:' + PHY) == physical,
            ('interface mismatch', raw, row))
    if not conflict:
        require(logical != physical, ('identical layer bytes cannot verify WAN selection', source, logical))
    expected = {'unavailable': (0, 0), 'carrier': physical, 'logical': logical}[source]
    require(pair(report['total']) == expected, ('wrong WAN source or double counting', report['total'], row))
    # No WAN sample means the diagnostics map may omit the key entirely.
    meters = diag['meters']
    if not conflict or 'wan' in meters:
        meter = meters.get('wan')
        require(meter is not None and meter['seconds'] == covered and pair(meter) == expected,
                ('WAN diagnostics disagree with history', meter, report['total'], covered))
    require(all(v < lo + PACKETS * 64 for v, lo in zip(logical, MINIMUM)),
            ('session exceeds delivered byte bounds', logical))
    require(all(lo <= v < lo + PACKETS * 128 for v, lo in zip(physical, MINIMUM)),
            ('carrier outside delivered byte bounds', physical))
    if software:
        require(0 < hits < PACKETS, ('forward bypass not observed', hits, PACKETS))
    else:
        require(hits == PACKETS and all(lo <= v < lo + PACKETS * 64 for v, lo in zip(logical, MINIMUM)),
                ('control did not traverse PPP and forwarding hooks', hits, logical))
    gap = any(abs(a-b) >= 128*1024 and 100*abs(a-b) >= 15*max(a,b) for a,b in zip(logical, physical))
    require(sum(i['code'] == 'pppoe_gap' for i in diag['issues']) == int(gap), ('incorrect gap warning', row))
    return dict(source=source, software=software, replies=PACKETS, forwarded=hits,
                seconds=seconds, session=logical, underlay=physical, gap=gap, wan=pair(report['total']))


def configure(router, device):
    editor = api(router, 'config.get', module='traffic')
    cfg = editor['config']
    cfg['revision'] = cfg.get('revision', 0) + 1
    cfg['pppoeCarriers'] = {'wan': device} if device else {}
    request = dict(version=1, method='config.set', args=dict(module='traffic',
                   revision=editor['revision'], config=cfg))
    cmd = 'echo ' + shlex.quote(json.dumps(request, separators=(',', ':'))) + ' | ./wrtflow manage'
    result = next(J04['documents'](router.command(cmd)))
    saved = result['data']
    require(saved['config'].get('pppoeCarriers', {}) == cfg['pppoeCarriers'], result)
    current = api(router, 'config.get', module='traffic')
    require(current == saved and current['revision'] != editor['revision'] and
            current['config']['revision'] == cfg['revision'], 'traffic write not reflected on readback')
    if device is None:
        require('pppoeCarriers' not in current['config'], 'empty carrier binding not omitted')


def ready(router, software, source):
    for _ in range(24):
        time.sleep(5)
        now = J04['number'](router, 'date +%s')
        diag = api(router, 'traffic.diagnostics', **{'from': now-30, 'to': now})
        require('pppoe' in diag, 'daemon lacks r3 traffic.diagnostics.pppoe')
        if (diag['telemetry']['softwareOffload'] == software and diag['pppoe'] and
                diag['pppoe'][0]['source'] == source):
            mapping(diag, software, source)
            # Exclude the first counter sample after every topology/config change.
            time.sleep(6)
            return
    raise RuntimeError(('no fresh mapping', software, source, diag))


def measure(router, client, software, source, index):
    ready(router, software, source)
    fw = router.command('nft list table inet fw4')
    require(('flowtable' in fw) == software and bool(re.search(r'flow (?:add|offload) @', fw)) == software,
            'fw4 flow table mismatch')
    table = 'j46_' + str(index)
    router.command("nft 'add table inet " + table + "; add chain inet " + table +
                   " audit { type filter hook forward priority -10; policy accept; }; add rule inet " +
                   table + " audit iifname eth0 oifname pppoe-wan udp dport 9000 counter'")
    start = history(router)['last']
    output = client.command('for i in $(seq 1 %d); do ./peer burst 192.0.2.2:9000 || break; done' % BURSTS, 35)
    require(len(re.findall(r'(?m)^64 replies ', output)) == BURSTS, ('incomplete UDP transfer', output[-300:]))
    audit = router.command('nft list chain inet ' + table + ' audit')
    hits = int(re.search(r'counter packets (\d+)', audit)[1])
    router.command('nft delete table inet ' + table)
    time.sleep(7)
    report = history(router, start)
    require(report['from'] == start and report['to'] == report['last'], 'history range mismatch')
    diag = api(router, 'traffic.diagnostics', **{'from': start, 'to': report['to']})
    print(json.dumps(verify(report, diag, software, source, hits)), flush=True)
    return report


def run(work, sockets, kernel, token, guests):
    for role in J04['nodes']:
        if role != 'router':
            for _ in range(100):
                if (sockets / 'link2').is_socket():
                    break
                time.sleep(.05)
            else:
                raise RuntimeError('private Unix links not ready')
        guests[role] = J04['Guest'](role, work, kernel, sockets, token)
    for guest in guests.values():
        guest.wait('Please press Enter|Please press ENTER')
        guest.send('')
    time.sleep(6)
    router, client, ac = (guests[k] for k in ('router', 'client', 'upstream'))
    for guest in (client, ac, router):
        guest.wait('root@.*[#]')
        try:
            guest.command('cd /tmp && tar xf /dev/vdb && sh setup ' + guest.role, 55)
        except RuntimeError:
            if guest is router:
                print(ac.command('tail -25 ac.log'), flush=True)
            raise
    ac.command(r"grep 'J46 accepted session 46' ac.log && grep -i '^00002e00[[:space:]]\+02:04:00:00:02:01[[:space:]]\+eth0$' /proc/net/pppoe")
    ac.command('ip -4 addr show | grep "inet 192.0.2.2 peer 192.0.2.1"')
    ac.command('./peer serve 192.0.2.2:9000 </dev/null >peer.log 2>&1 & echo $! >peer.pid')
    time.sleep(3)
    ac.command('kill -0 $(cat peer.pid)')
    router.command('ip -4 route show | grep "192.0.2.2.*dev pppoe-wan"')
    # Check netifd's mapping independently of WRTFlow's derived fields.
    router.command("ubus call network.interface.wan status >status.json && "
                   "test \"$(jsonfilter -i status.json -e '@.proto')\" = pppoe && "
                   "test \"$(jsonfilter -i status.json -e '@.device')\" = eth1 && "
                   "test \"$(jsonfilter -i status.json -e '@.l3_device')\" = pppoe-wan")
    measure(router, client, False, 'logical', 0)
    router.command("uci set firewall.@defaults[0].flow_offloading=1 && uci commit firewall && /etc/init.d/firewall restart", 20)
    prior = measure(router, client, True, 'logical', 1)
    configure(router, PHY)
    bound = measure(router, client, True, 'carrier', 2)
    old = history(router, prior['from'], prior['to'])
    require(old['total'] == prior['total'] and old['covered'] == prior['covered'], 'historical WAN changed')
    configure(router, 'eth0')  # valid device name but not this session's carrier
    conflict = measure(router, client, True, 'unavailable', 3)
    configure(router, None)
    measure(router, client, True, 'logical', 4)
    for window in (bound, conflict):
        old = history(router, window['from'], window['to'])
        require(old['total'] == window['total'] and old['covered'] == window['covered'],
                'clearing binding changed earlier WAN accounting')
    print('PASS J46 PPPoE control, software forwarding bypass, WAN selection and conflict', flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    mode = parser.add_mutually_exclusive_group(required=True)
    mode.add_argument('--check', action='store_true', help='only verify images and cross-build, no VM')
    mode.add_argument('--run', action='store_true', help='start isolated HVF guests')
    parser.add_argument('--images', '--vm-dir', type=Path, required=True)
    parser.add_argument('--daemon', type=Path, help='optional prebuilt Linux ARM64 daemon with r3 support')
    args = parser.parse_args()
    cache = ROOT / '.work'
    cache.mkdir(exist_ok=True)
    with tempfile.TemporaryDirectory(dir=cache) as tmp:
        work = Path(tmp)
        kernel, token = prepare(work, args.images, args.daemon)
        if args.check:
            print('PASS offline controls, firmware hashes, ARM64 helpers and',
                  'external daemon ELF structure.' if args.daemon else 'offline daemon build.',
                  'No guests started.')
            return
        with tempfile.TemporaryDirectory(dir='/tmp') as sockets:
            guests = {}
            try:
                run(work, Path(sockets), kernel, token, guests)
            finally:
                for guest in guests.values():
                    guest.close()


if __name__ == '__main__':
    main()
