"""J50. Run with --run --daemon build/wrtflow --images .work/vm.

Add --egress-only for the separate J54 outbound padding case.
Three disposable ARM64 guests on private Unix links. Transparent mode uses
IP_TRANSPARENT + policy routing, not the nft tproxy module or a full proxy.
No extra capture process, modified daemon, or host network is required.
"""
import argparse
from concurrent.futures import ThreadPoolExecutor
from contextlib import contextmanager
import json
import os
from pathlib import Path
import re
import runpy
import socket
import subprocess
import tarfile
import tempfile
import time

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent
J46 = runpy.run_path(str(HERE / 'router-pppoe.py'))
J04 = J46['J04']
require, pair = J46['require'], J46['pair']
api, history = J46['api'], J46['history']
DIRECTIONS = ('down', 'up')


def signed(row):
    values = tuple(row[k] for k in DIRECTIONS)
    require(all(type(v) is int for v in values), row)
    return values


def verify_extension(diag, start, stop, expected):
    rec = diag.get('reconciliation')
    require(isinstance(rec, dict), 'missing reconciliation on fully observed PPPoE')
    require(rec['seconds'] == stop-start, ('common seconds', rec))
    for key, total in expected.items():
        require(signed(rec[key]) == total, (key, rec[key], total))
    raw, ip = diag['history'], rec['history']
    require(len(raw) == len(ip) > 0, 'history length')
    cursor = start
    for a, b in zip(raw, ip):
        require(a['from'] == cursor < a['to'] <= stop and
                a['seconds'] == a['to'] - cursor and
                all(b[k] == a[k] for k in ('from', 'to', 'seconds')), (a, b))
        cursor = a['to']
    require(cursor == stop, 'missing final bucket')
    # Packet timing may differ between hooks. Even then the positive and
    # negative parts over disjoint buckets cannot exceed their whole-window
    # source bytes. This bounds each bucket and prevents offsetting spikes.
    for bins, key, credits, debits in [
            (raw, 'rawDifference', ('rawWAN',), ('rawDevices', 'router')),
            (ip, 'difference', ('reference', 'local'), ('clients', 'router'))]:
        for i, direction in enumerate(DIRECTIONS):
            upper = sum(expected[name][i] for name in credits)
            lower = -sum(expected[name][i] for name in debits)
            values = [signed(bucket)[i] for bucket in bins]
            require(sum(min(v, 0) for v in values) >= lower and
                    sum(max(v, 0) for v in values) <= upper,
                    ('impossible bucket bytes', key, direction, lower, upper, values))
        totals = tuple(map(sum, zip(*(signed(b) for b in bins))))
        require(totals == expected[key], (key, totals, bins))


def verify(rep, diag, counts, software, source, direct, proxy, own):
    start, stop = rep['from'], rep['to']
    seconds = stop-start
    require(type(rep.get('clientSeconds')) is int and rep['clientSeconds'] == seconds,
            ('raw client coverage', rep.get('clientSeconds'), seconds))
    n, edge, local = direct+proxy+own, direct+proxy, proxy+own
    row = J46['mapping'](diag, software, source)
    require(seconds >= 5 and rep['covered'] == diag['difference']['seconds'] == seconds and
            (diag['difference']['from'], diag['difference']['to']) == (start, stop), 'raw coverage')

    # Independent IPv4 UDP probes, untagged Ethernet. RX excludes Ethernet;
    # TX includes it. PPPoE session and protocol fields occupy eight bytes.
    def check(name, packets, size):
        require(counts[name] == (packets, packets*size), (name, counts[name], packets, size))
        return counts[name][1]

    reference = (check('fromwan', n, 548)-8*n, check('towan', n, 178)-22*n)
    devices = (check('tolan', edge, 554), check('fromlan', edge, 156))
    clients = (devices[0]-14*edge, devices[1])
    overlap = (check('overlapdn', proxy, 540), check('overlapup', proxy, 156))
    check('lanin', proxy, 156)
    check('lanout', proxy, 540)
    router = (check('wanin', local, 540), check('wanout', local, 156))
    hits = counts['auditforward'][0]
    check('auditforward', hits, 156)
    require((0 < hits < direct) if software and direct else hits == direct, ('forward', hits))
    if direct == J46['PACKETS']:
        J46['verify'](rep, diag, software, source, hits)
    logical, physical = pair(row['session']), pair(row['underlay'])
    raw = J04['totals'](rep)
    require(row['session']['seconds'] == row['underlay']['seconds'] == seconds and
            raw['i:pppoe-wan'] == logical and raw['i:eth1'] == physical and
            raw['router'] == router and raw['d:02:04:00:00:01:02'] == devices, raw)
    require(logical == ((hits+local)*540, n*156), ('PPP session', logical, hits))
    # Physical counters also include unrelated link control frames.
    require(all(0 <= p-v-22*n <= 4096 for p, v in zip(physical, reference)), physical)
    wan = logical if source == 'logical' else physical
    require(pair(rep['total']) == pair(diag['commonWAN']) == wan and
            diag['commonWAN']['seconds'] == seconds, 'WAN mismatch')
    for key, value in [('wan', wan), ('devices', devices), ('ipv4', devices), ('router', router)]:
        meter = diag['meters'][key]
        require(pair(meter) == value and meter['seconds'] == seconds, (key, meter, value))
    original = tuple(w-d-r for w, d, r in zip(wan, devices, router))
    residual = tuple(w-c+l-r for w, c, l, r in zip(reference, clients, overlap, router))
    require(signed(diag['difference']) == original and sum(original) < 0, original)
    require(residual == (0, 0), residual)
    verify_extension(diag, start, stop, dict(rawWAN=wan, rawDevices=devices, router=router,
                     reference=reference, clients=clients, local=overlap,
                     rawDifference=original, difference=residual))


def transfer(guest, port, count):
    if not count:
        return
    cmd = f'./traffic one 192.0.2.2:{port}'
    if count != 1:
        require(count % 64 == 0, count)
        cmd = f'for i in $(seq 1 {count//64}); do ./traffic burst 192.0.2.2:{port} || break; done'
    out = guest.command(cmd, 35)
    replies = re.findall(r'(?m)^(\d+) replies ', out)
    require(replies == (['1'] if count == 1 else ['64']*(count//64)), ('UDP delivery', replies))


def observe(r, c, mode, software, source='logical', single=False):
    J46['ready'](r, software, source)
    fw = r.command('nft list table inet fw4')
    require(('flowtable' in fw) == software and bool(re.search(r'flow (?:add|offload) @', fw)) == software,
            'fw4 flow table mismatch')
    direct, proxy, own = {'direct': (768, 0, 0), 'transparent': (128, 192, 64),
                          'redirect': (0, 1 if single else 768, 0)}[mode]
    r.command('nft -f audit.nft')
    start = history(r)['last']
    transfer(c, 9000, proxy)
    transfer(c, 9001, direct)
    transfer(r, 9001, own)
    audit = r.command('nft list table inet j50 && nft list table netdev extra')
    counts = {k: (int(x), int(y)) for k, x, y in
              re.findall(r'chain (\w+) \{(?:(?!chain ).)*?counter packets (\d+) bytes (\d+)', audit, re.S)}
    r.command('nft delete table inet j50 && nft delete table netdev extra')
    time.sleep(7)
    rep = history(r, start)
    require(rep['from'] == start and rep['to'] == rep['last'], 'history range')
    diag = api(r, 'traffic.diagnostics', **{'from': start, 'to': rep['to']})
    print(json.dumps(dict(mode=mode, software=software, source=source, audit=counts,
                          raw=diag['difference'], pppoe=diag['pppoe'], meters=diag['meters'],
                          reconciliation=diag.get('reconciliation'))), flush=True)
    verify(rep, diag, counts, software, source, direct, proxy, own)
    return rep


def firewall_state(router, running):
    docs = list(J04['documents'](router.command('nft -j list tables')))
    require(len(docs) == 1, 'incomplete table listing')
    tables = {(row['table']['family'], row['table']['name'])
              for row in docs[0]['nftables'] if 'table' in row}
    require(('inet', 'fw4') in tables, 'missing system firewall')
    families = {family for family, name in tables if name == 'wrtflow_ip'}
    require(families == ({'netdev', 'inet'} if running else set()),
            ('diagnostic tables', running, families))
    # Ignore shell echo and changing traffic counters, but retain every rule.
    output = router.command('nft list table inet fw4')
    match = re.search(r'(?ms)^table inet fw4 \{.*?^\}$', output)
    require(match and all('hook ' + hook + ' ' in match[0]
                          for hook in ('input', 'forward', 'output')), 'incomplete fw4')
    return re.sub(r'counter packets \d+ bytes \d+', 'counter', match[0])


def check_shutdown(router):
    before = firewall_state(router, True)
    # Only stop the isolated fixture we started. No firewall reload or flush.
    router.command('(set -- $(pidof wrtflow); test "$#" = 1 && '
                   'test "$(readlink /proc/$1/exe)" = /tmp/wrtflow && kill -TERM "$1")')
    router.command('for i in $(seq 1 20); do pidof wrtflow >/dev/null || break; sleep 1; done; '
                   '! pidof wrtflow >/dev/null', 25)
    require(firewall_state(router, False) == before, 'fw4 changed during shutdown')
    print('PASS both diagnostic tables removed and fw4 unchanged', flush=True)


class Padding:
    """J46 AC to router only. Preserve session, IPv4 and ICMP bytes."""

    def __init__(self):
        self.armed = False
        self.changed = 0
        self.mode = 'valid'
        self.lengths = (54,)

    def select(self, mode):
        require(not self.armed, 'padding window still active')
        self.mode = mode
        self.lengths = (55, 53) if mode == 'oversize' else (54,)
        self.changed = 0
        self.armed = True

    def reply(self, frame):
        # Ethernet endpoints, PPPoE v1 session 46, 36 bytes incl. IPv4 protocol.
        if (self.armed and self.changed < len(self.lengths) and 56 <= len(frame) <= 60 and
                frame.startswith(bytes.fromhex('020400000201 020400000202 8864 1100 002e 0024 0021 45')) and
                frame[24:26] == b'\x00\x22' and frame[31] == 1 and
                frame[34:44] == bytes.fromhex('c0000202 c0000201 0000') and
                not any(frame[56:])):
            # Some drivers already added the minimum Ethernet padding.
            size = self.lengths[self.changed]
            self.changed += 1
            if self.mode == 'mismatch':
                frame = frame[:18] + (48).to_bytes(2, 'big') + frame[20:]
            return frame.ljust(14+size, b'\0')
        return frame


def pump(src, dst, transform):
    # QEMU stream netdev frames have a big-endian 32-bit size, no FCS.
    with src.makefile('rb') as stream:
        while True:
            header = stream.read(4)
            if not header:
                return
            size = int.from_bytes(header, 'big')
            require(len(header) == 4 and 14 <= size <= 65536, 'invalid link frame size')
            frame = stream.read(size)
            require(len(frame) == size, 'truncated link frame')
            if transform:
                frame = transform(frame)
            dst.sendall(len(frame).to_bytes(4, 'big') + frame)


@contextmanager
def padded_link(sockets, start_upstream):
    # Only the AC uses a separate socket directory. Keep the LAN link intact.
    ac = sockets / 'ac'
    ac.mkdir(mode=0o700)
    pad = Padding()
    with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as listener, \
            socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as router:
        listener.bind(str(ac / 'link2'))
        listener.listen(1)
        listener.settimeout(10)
        router.connect(str(sockets / 'link2'))
        start_upstream(ac)
        upstream, _ = listener.accept()
        with upstream, ThreadPoolExecutor(max_workers=2) as pool:
            try:
                tasks = [pool.submit(pump, router, upstream, None),
                         pool.submit(pump, upstream, router, pad.reply)]
                yield pad
                for task in tasks:
                    if task.done():
                        task.result()
                        raise RuntimeError('private link stopped unexpectedly')
            finally:
                for endpoint in (router, upstream):
                    try:
                        endpoint.shutdown(socket.SHUT_RDWR)
                    except OSError:
                        pass


def verify_short_raw(rep, diag, start, stop, ip, edge, minimum, expected_diff):
    require(pair(rep['total']) == ip and rep['covered'] == rep.get('clientSeconds') == stop-start,
            ('short ICMP delivery and coverage', rep['total']))
    link = J46['mapping'](diag, False, 'logical')
    seconds = stop-start
    rows = {row['key']: pair(row) for row in rep['rows']}
    underlay = link.get('underlay')
    require(isinstance(underlay, dict) and underlay.get('seconds') == seconds and
            rows.get('i:eth1') == pair(underlay) and
            all(base <= amount <= base + 4096 for base, amount in zip(minimum, pair(underlay))), ('short ICMP carrier', underlay))
    require(rows.get('i:pppoe-wan') == ip and rows.get('d:02:04:00:00:01:02') == edge and
            rows.get('router') == (0, 0), ('short ICMP raw rows', rows))
    meters = diag.get('meters')
    require(isinstance(meters, dict), 'missing short ICMP meters')
    for key, meter, expected in [('session', link['session'], ip),
                                 ('commonWAN', diag.get('commonWAN'), ip),
                                 ('wan', meters.get('wan'), ip),
                                 ('devices', meters.get('devices'), edge),
                                 ('ipv4', meters.get('ipv4'), edge),
                                 ('router', meters.get('router'), (0, 0))]:
        require(isinstance(meter, dict) and meter.get('seconds') == seconds and
                pair(meter) == expected, ('short ICMP', key, meter, expected))
    diff = diag.get('difference')
    require(isinstance(diff, dict) and diff.get('from') == start and diff.get('to') == stop and
            diff.get('seconds') == seconds and signed(diff) == expected_diff,
            ('short ICMP raw difference', diff))


def next_sample(router, after):
    deadline = time.monotonic() + 12
    while time.monotonic() < deadline:
        end = history(router, -15)['last']
        if end > after:
            return end
        time.sleep(.15)
    raise RuntimeError('no new sample for padding checks')


def mismatches(router):
    text = router.command('nft list counter netdev wrtflow_ip pmismatch')
    found = re.findall(r'packets (\d+) bytes (\d+)\b', text)
    require(len(found) == 1, 'missing pmismatch')
    return tuple(map(int, found[0]))


def fault_windows(r, c, pad):
    # Do not average 55 and 53 into two valid packets. Keep each bad sample
    # and its immediate recovery separate so adjacent valid seconds cannot mask it.
    count = mismatches(r)
    start = next_sample(r, history(r, -15)['last'])
    for mode in ('mismatch', 'valid', 'oversize', 'valid'):
        pad.select(mode)
        try:
            ping = 'ping -c 1 -W 2 -s 6 192.0.2.2'
            c.command(' && '.join([ping] * len(pad.lengths)))
        finally:
            pad.armed = False
        require(pad.changed == len(pad.lengths), ('incomplete echo sequence', mode, pad.changed))
        stop = next_sample(r, start)
        after = mismatches(r)
        delta = tuple(a-b for a, b in zip(after, count))
        rep = history(r, start, stop)
        diag = api(r, 'traffic.diagnostics', **{'from': start, 'to': stop})
        verify_fault(mode, start, stop, rep, diag, delta)
        print('PASS', mode, start, stop, 'pmismatch', delta, 'WAN', pair(rep['total']),
              'IP covered', diag.get('reconciliation', {}).get('seconds', 0), flush=True)
        start, count = stop, after


def verify_fault(mode, start, stop, rep, diag, delta):
    require(rep['from'] == start and rep['to'] == stop and stop <= rep['last'] and
            stop-start == 5, ('expected one sample', start, stop, rep['last']))
    n = 2 if mode == 'oversize' else 1
    # Linux PPP accounts the PPP payload before IPv4 trims its 12 trailing
    # bytes. The LAN and the IP header still carry just 34 bytes per reply.
    raw = (46 if mode == 'mismatch' else 34*n, 34*n)
    edge = (48*n, 34*n)
    diff = (raw[0]-edge[0], 0)
    verify_short_raw(rep, diag, start, stop, raw, edge, (68*n, 56*n), diff)
    if mode == 'valid':
        require(delta == (0, 0), ('mismatch on recovery', delta))
        verify_extension(diag, start, stop, dict(
            rawWAN=raw, rawDevices=edge, router=(0, 0), reference=raw, clients=raw,
            local=(0, 0), rawDifference=diff, difference=(0, 0)))
    else:
        if mode == 'mismatch':
            require(delta == (1, 54), ('PPP length contradiction', delta))
        else:
            require(mode == 'oversize' and delta == (1, 55), ('single packet over limit', mode, delta))
        require('reconciliation' not in diag, ('unexpected IP evidence', mode))


def short_frames(r, c, pad=None):
    # Exercise both short PPPoE length buckets and the first unpadded length.
    # Each ICMPv4 echo is one IPv4 header + ICMP header + the specified bytes.
    J46['ready'](r, False, 'logical')
    start = history(r)['last']
    sizes = (1, 9, 10) if pad is None else (6,)
    if pad is not None:
        require(not pad.armed and pad.changed == 0, 'unexpected earlier padding')
        pad.armed = True
    try:
        for size in sizes:
            c.command(f'ping -c 1 -W 2 -s {size} 192.0.2.2')
    finally:
        if pad is not None:
            pad.armed = False
    if pad is not None:
        require(pad.changed == 1, 'expected exactly one padded PPPoE echo reply')
    time.sleep(7)
    rep = history(r, start)
    stop = rep['to']
    require(rep.get('from') == start and stop == rep.get('last') and stop-start >= 5,
            'short ICMP history range')
    diag = api(r, 'traffic.diagnostics', **{'from': start, 'to': stop})
    total = sum(size+28 for size in sizes)
    ip = (total, total)
    edge = (total+14*len(sizes), total)
    minimum = (68, 56) if pad is not None else (total + 22*len(sizes),)*2
    verify_short_raw(rep, diag, start, stop, ip, edge, minimum, (-14*len(sizes), 0))
    verify_extension(diag, start, stop, dict(
        rawWAN=ip, rawDevices=edge, router=(0, 0), reference=ip, clients=ip,
        local=(0, 0), rawDifference=(-14*len(sizes), 0), difference=(0, 0)))
    # RX excludes Ethernet, TX includes it. The original probes allow
    # minimum-frame padding. The separate 34-byte probe requires exactly
    # 8 + 34 + 12 bytes at the receiver, above the previous 46-byte cap.
    for direction, header in (('d', 8), ('u', 22)):
        for size in ((29, 37) if pad is None else (34,)):
            out = r.command(f'nft list counter netdev wrtflow_ip ps{direction}{size}')
            require(re.findall(r'packets (\d+) bytes', out) == ['1'], ('short bucket', out))
            volumes = re.findall(r'packets 1 bytes (\d+)\b', out)
            low, high = size+header, 38+header
            if pad is not None and direction == 'd':
                low = high = 54
            require(len(volumes) == 1 and low <= int(volumes[0]) <= high,
                    ('short bucket bytes', direction, size, out))
    if pad is not None:
        print('PASS psd34 1 packet 54 B, IP 34/34, raw devices 48/34, raw difference -14/0, IP difference 0/0', flush=True)
        return
    print('PASS short ICMP frames, 29/37/38 IP bytes in both directions', flush=True)


def experiment(r, c, ac, pad):
    def offload(enabled):
        r.command(f'uci set firewall.@defaults[0].flow_offloading={int(enabled)} && '
                  'uci commit firewall && /etc/init.d/firewall restart', 20)

    def relay(mode):
        r.command(f'./traffic {mode} 192.0.2.2:9000 </dev/null >relay.log 2>&1 & echo $! >relay.pid')
        time.sleep(.5)
        r.command('kill -0 $(cat relay.pid)')

    ac.command('./peer serve 192.0.2.2:9001 </dev/null >direct.log 2>&1 & echo $! >direct.pid')
    for g in (r, c):
        g.command('chmod +x traffic')
    short_frames(r, c)
    short_frames(r, c, pad)
    fault_windows(r, c, pad)
    observe(r, c, 'direct', False)
    offload(True)
    observe(r, c, 'direct', True)
    relay('transparent')
    r.command('ip route add local 192.0.2.2/32 dev lo table 100 && ip rule add priority 120 fwmark 0x80 lookup 100')
    r.command("""nft 'add table inet j50mark; add chain inet j50mark pre { type filter hook prerouting priority -151; policy accept; }; add rule inet j50mark pre iifname eth0 ip saddr 10.11.0.2 ip daddr 192.0.2.2 udp dport 9000 meta mark set 0x80'""")
    observe(r, c, 'transparent', True)
    offload(False)
    observe(r, c, 'transparent', False)
    r.command('nft delete table inet j50mark && ip rule del priority 120 && kill $(cat relay.pid)')
    relay('redirect')
    r.command("""nft 'add table inet j50nat; add chain inet j50nat pre { type nat hook prerouting priority -101; policy accept; }; add rule inet j50nat pre iifname eth0 ip daddr 192.0.2.2 udp dport 9000 redirect to :19000'""")
    offload(True)
    observe(r, c, 'redirect', True)
    offload(False)
    prior = observe(r, c, 'redirect', False)
    observe(r, c, 'redirect', False, single=True)
    J46['configure'](r, 'eth1')
    observe(r, c, 'redirect', False, 'carrier')
    old = history(r, prior['from'], prior['to'])
    require(old['total'] == prior['total'] and old['covered'] == prior['covered'], 'WAN history changed')
    print('PASS eight isolated reconciliation windows', flush=True)
    check_shutdown(r)


def egress_counter(guest, name, table='wrtflow_ip'):
    out = guest.command(f'nft list counter netdev {table} {name}')
    match = re.findall(r'packets (\d+) bytes (\d+)\b', out)
    require(len(match) == 1, ('missing egress evidence', table, name))
    return tuple(map(int, match[0]))


def verify_egress(start, stop, rep, diag, counts):
    # AF_PACKET bypasses the logical PPP socket and inet output. It must
    # leave all original IP meters alone, and credit only the wire reference.
    seconds = stop - start
    require(counts == dict(tx=(1, 68), rx=(1, 54), pwup=(1, 68),
                           psu40=(1, 68), pmismatch=(0, 0)), counts)
    require(seconds >= 5 and rep['from'] == start and rep['to'] == stop == rep['last'] and
            rep['covered'] == rep['clientSeconds'] == seconds and
            pair(rep['total']) == (0, 0), 'egress raw WAN')
    link = J46['mapping'](diag, False, 'logical')
    carrier = link['underlay']
    # As in verify_short_raw, allow bounded PPP control traffic per direction.
    down, up = pair(carrier)
    require(carrier['seconds'] == seconds and down <= 4096 and 68 <= up <= 68 + 4096 and
            J04['totals'](rep).get('i:eth1') == pair(carrier), ('carrier', carrier))
    # Idle rows may be absent. Check every returned row, including duplicate keys.
    for row in rep['rows']:
        key = row['key']
        if key == 'i:eth1':
            require(pair(row) == (down, up), ('carrier history', row))
        elif key in ('i:pppoe-wan', 'router', 'ipv4', 'ipv6', 'devices', 'wan') or key.startswith('d:'):
            require(pair(row) == (0, 0), ('egress raw history', key, pair(row)))
    for meter in (link['session'], diag['commonWAN'], diag['meters']['wan'],
                  diag['meters']['devices'], diag['meters']['router']):
        require(meter['seconds'] == seconds and pair(meter) == (0, 0), meter)
    diff = diag['difference']
    require((diff['from'], diff['to'], diff['seconds']) == (start, stop, seconds)
            and signed(diff) == (0, 0), diff)
    verify_extension(diag, start, stop, dict(
        rawWAN=(0, 0), rawDevices=(0, 0), router=(0, 0), reference=(0, 40),
        clients=(0, 0), local=(0, 0), rawDifference=(0, 0), difference=(0, 40)))


def egress_only(router, ac):
    J46['ready'](router, False, 'logical')
    # Match both length fields and the fixed session, addresses and probe ID
    # independently at both netdev hooks. RX has already pulled Ethernet.
    for guest, hook, dev, length in [(router, 'egress', 'eth1', 68), (ac, 'ingress', 'eth0', 54)]:
        guest.command("nft 'add table netdev j54; add counter netdev j54 probe; "
                      f"add chain netdev j54 audit {{ type filter hook {hook} device {dev} priority 505; policy accept; }}; "
                      "add rule netdev j54 audit ether saddr 02:04:00:00:02:01 ether daddr 02:04:00:00:02:02 "
                      "ether type 0x8864 @ll,112,16 0x1100 @ll,128,16 46 @ll,144,16 48 @ll,160,16 0x0021 "
                      f"@ll,176,8 0x45 @ll,192,16 40 @ll,208,16 54 meta length {length} counter name probe'")
    names = ('pwup', 'psu40', 'pmismatch')
    before = {k: egress_counter(router, k) for k in names}
    start = next_sample(router, history(router, -15)['last'])
    router.command('chmod +x traffic && ./traffic')
    stop = next_sample(router, start)
    rep = history(router, start)
    diag = api(router, 'traffic.diagnostics', **{'from': start, 'to': stop})
    counts = dict(tx=egress_counter(router, 'probe', 'j54'), rx=egress_counter(ac, 'probe', 'j54'))
    for key in names:
        counts[key] = tuple(a-b for a, b in zip(egress_counter(router, key), before[key]))
    print(json.dumps(dict(egress=counts, pppoe=diag['pppoe'], raw=diag['difference'],
                          reconciliation=diag.get('reconciliation'))), flush=True)
    verify_egress(start, stop, rep, diag, counts)
    print('PASS outbound PPPoE 48, IPv4 40, TX 68, AC RX 54, reference up 40', flush=True)


def run(work, sockets, kernel, token, guests, outbound=False):
    for role in J04['nodes']:
        if role != 'router':
            for _ in range(100):
                if (sockets / 'link2').is_socket():
                    break
                time.sleep(.05)
            else:
                raise RuntimeError('private Unix links not ready')
        if role != 'upstream':
            guests[role] = J04['Guest'](role, work, kernel, sockets, token)

    def start_upstream(directory):
        guests['upstream'] = J04['Guest']('upstream', work, kernel, directory, token)

    with padded_link(sockets, start_upstream) as pad:
        boot_and_test(guests, pad, outbound)


def boot_and_test(guests, pad, outbound=False):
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
    if outbound:
        egress_only(router, ac)
        return
    experiment(router, client, ac, pad)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--daemon', type=Path, required=True)
    parser.add_argument('--images', type=Path, required=True)
    mode = parser.add_mutually_exclusive_group(required=True)
    mode.add_argument('--run', action='store_true')
    mode.add_argument('--check', action='store_true', help='offline image and build checks only')
    parser.add_argument('--egress-only', action='store_true', help='J54 only, skip J50/J52 windows')
    args = parser.parse_args()
    cache = ROOT / '.work'
    cache.mkdir(exist_ok=True)
    with tempfile.TemporaryDirectory(dir=cache) as directory:
        work = Path(directory)
        kernel, token = J46['prepare'](work, args.images, args.daemon)
        env = dict(os.environ, GOOS='linux', GOARCH='arm64', CGO_ENABLED='0', GOWORK='off',
                   GOENV='off', GOFLAGS='', GOPROXY='off', GOTOOLCHAIN='local', GOMAXPROCS='2',
                   GOCACHE=str(cache / 'j46-cache'))
        helper = 'router-reconcile-egress.go' if args.egress_only else 'router-reconcile.go'
        subprocess.run(['go', 'build', '-trimpath', '-buildvcs=false', '-o', work/'traffic',
                        HERE/helper], cwd=ROOT, env=env, check=True, timeout=180)
        with tarfile.open(work/'data.tar', 'a') as disk:
            disk.add(work/'traffic', arcname='traffic')
            disk.add(HERE/'router-reconcile.nft', arcname='audit.nft')
        if args.check:
            print('PASS offline inputs only')
            return
        with tempfile.TemporaryDirectory(dir='/tmp') as sockets:
            guests = {}
            try:
                run(work, Path(sockets), kernel, token, guests, args.egress_only)
            finally:
                for guest in guests.values():
                    guest.close()


if __name__ == '__main__':
    main()
