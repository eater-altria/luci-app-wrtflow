"""Offline guest only. Migrate v1, upgrade a pinned release, then restore it."""
import argparse
import hashlib
import json
import zlib
from pathlib import Path
import runpy
import tarfile
import tempfile
import time

life = runpy.run_path(str(Path(__file__).with_name('router-lifecycle.py')))
inputs = runpy.run_path(str(life['ROOT'] / 'tools/router-inputs.py'))
V1, R1, R2 = '1.1.0-r3', '2.0.0-r1', '2.0.0-r2'
CURRENT = inputs['CURRENT']
MAC = '02:34:00:00:00:01'
IP = '192.0.2.34'
LEASE = f"echo '0 {MAC} {IP} minor-test *' >> /tmp/dhcp.leases"
REMOVE_LEASE = f"sed -i '/ {MAC} /d' /tmp/dhcp.leases"
STATE = '/etc/wrtflow.d/state'
PROFILE = {'name': 'J34', 'note': 'r1 retained', 'pinned': True}


R1_SHA = {
    'aarch64_generic': 'd01d3f6c0f84737ed1c8ed67066a607f159db7a4a78719e434f548a7ee80f8d5',
    'x86_64': '61cd58528ac86f2abe5c18bdb12bace6b700e5c7938a9b2a853f860c51ee67b2',
}
R2_SHA = {
    'aarch64_generic': '8598e055f3133e760a68580f082ffa723875a7b09ddb57bd3860c9e83a0e0af8',
    'x86_64': '4abd7912981eded63fc4ee426dde509fa427ad09c584703f797c34eb08fa858a',
}
PATCH1 = '2.0.1-r1'
PATCH1_SHA = {
    'aarch64_generic': '42709960d5b37321366206cec452bab700f008718d001f4d9ab2dd78084b64cc',
    'x86_64': '558d35b8102c28c0da63ee1f73524c7cf8ea3b14af9f83cec91e12c0e3b9709f',
}
PATCH2 = '2.0.1-r2'
PATCH2_SHA = {
    'aarch64_generic': '15f032805bd9d09a7f2070e3947ecc470c1fd7895b122934801573a2b7e4d857',
    'x86_64': '5d7ee172d8e65518607ddba7c95f079aa260e89fa8a21bebbe8e41eec8015062',
}
PATCH3 = '2.0.1-r3'
PATCH3_SHA = {
    'aarch64_generic': '93ff411330c92d1972de0b8b552c6436ecbb7486fb8e6a620254f9003b91df2a',
    'x86_64': '0a19b1dcd58138ccab509116713abf48a90d3a5929398bc1943882018f19e33f',
}
V202 = '2.0.2-r1'
V202_SHA = {
    'aarch64_generic': '52d8f7c683ccf0eea9ad48638f89ca9015a6f414ff69c6ae70884517243d30b3',
    'x86_64': '9b18333d18666e228f60bf23e778173afc4842a497d4ddc78f84f1b4b616cb93',
}
V203 = '2.0.3-r1'
V203_SHA = {
    'aarch64_generic': 'e4d4adcc929f263e252d7631bb9d073bdfa9aa29b5dd9eb4867754bb3d66e8fa',
    'x86_64': '280d56b76bfb3e7f647347d71870f276729b53efd1879a87ca62230dbfb67680',
}
V210 = '2.1.0-r1'
V210_SHA = {
    'aarch64_generic': '7204d5447196d709cacee030b223cddb77f3f5851356feddc1f59830e3d21048',
    'x86_64': 'f5bb75c45cfe5935bf24337ff8fbea709b6771ec8bfb434b5f700107aceaa401',
}
RELEASES = {R1: R1_SHA, R2: R2_SHA, PATCH1: PATCH1_SHA, PATCH2: PATCH2_SHA, PATCH3: PATCH3_SHA, V202: V202_SHA, V203: V203_SHA, V210: V210_SHA}
MEDIA = {R1: 'r1.apk', R2: 'r2.apk', PATCH1: 'patch1.apk', PATCH2: 'patch2.apk', PATCH3: 'patch3.apk', V202: 'v202.apk', V203: 'v203.apk', V210: 'v210.apk'}
MEDIA.update({V1: 'old.apk', CURRENT: 'new.apk'})
SYSTEM = {'profile': 'lite', 'interval': 2, 'saveMinutes': 10}


def packages(args):
    previous = args.previous_version
    if previous not in RELEASES or previous == CURRENT:
        raise SystemExit('Expected a distinct pinned previous revision')
    root = inputs['ROOT']
    manifest = root / '.work/checks/current.sha256'
    names = [f'dist/luci-app-wrtflow-{CURRENT}.{a}.apk' for a in inputs['RELEASE']] + ['build/wrtflow']
    if not manifest.is_file() or inputs['CURRENT'] != CURRENT:
        raise SystemExit('Missing current release verification, run sh tools/verify.sh package')
    verified = {name: inputs['digest'](root / name) for name in names}
    if manifest.read_text().splitlines() != [f'{v}  {k}' for k, v in verified.items()]:
        raise SystemExit('Current APKs or ARM64 daemon differ from verified build')
    expected = {V1: inputs['RELEASE'][args.arch], previous: RELEASES[previous][args.arch],
                CURRENT: verified[f'dist/luci-app-wrtflow-{CURRENT}.{args.arch}.apk']}
    for version, path in [(V1, args.legacy), (previous, args.previous), (CURRENT, args.current)]:
        data = inputs['read_input'](path)
        if not inputs['package_identity'](data, args.arch, version):
            raise SystemExit(f'Expected luci-app-wrtflow {version} {args.arch}: {path}')
        actual = hashlib.sha256(data).hexdigest()
        if version == V1 and actual != expected[V1]:
            sidecar = path.with_suffix('.apk.sha256')
            if sidecar.is_file() and sidecar.read_text().splitlines() == [f'{actual}  {path.name}']:
                expected[V1] = actual
        if actual != expected[version]:
            raise SystemExit(f'Unverified {version} APK for {args.arch}')
        print(version, args.arch, actual, flush=True)
    return expected


def verify_media(path, expected):
    if not any(set(expected) == {V1, v, CURRENT} for v in RELEASES if v != CURRENT):
        raise SystemExit('Unexpected APK versions')
    media = {v: MEDIA[v] for v in expected}
    with tarfile.open(path, 'r:') as tar:
        if sorted(tar.getnames()) != sorted(media.values()):
            raise SystemExit('Unexpected APK media contents')
        for version, name in media.items():
            member = tar.getmember(name)
            if not member.isfile() or not 0 < member.size <= 32 << 20:
                raise SystemExit(f'Invalid media member {name}')
            with tar.extractfile(member) as f:
                if hashlib.sha256(f.read()).hexdigest() != expected[version]:
                    raise SystemExit(f'Media digest mismatch for {name}')


def verify_guest(g, version):
    path = '/tmp/' + MEDIA[version]
    assert g.shell(f'test -f {path} && test ! -L {path} && sha256sum {path}').split() == [
        g.expected[version], path], f'Guest APK changed: {version}'


def replace(g, version, pid):
    # Do not use Guest.install() for v2: its current version follows the main tree.
    assert g.running() == pid, 'service changed before APK replacement'
    verify_guest(g, version)
    g.shell(f'apk --no-network add --allow-untrusted /tmp/{MEDIA[version]}')
    installed = g.shell('apk list -I luci-app-wrtflow 2>/dev/null')
    assert installed.split()[:2] == ['luci-app-wrtflow-' + version, g.arch], installed
    g.new = True
    new = g.running()
    assert new != pid, 'old process still serving'
    g.shell(f'test ! -e /proc/{pid}')
    print('Replaced', pid, '->', new, version, flush=True)
    return new


def volume(row):
    values = (row.get('down'), row.get('up'))
    assert all(type(v) is int and v >= 0 for v in values), 'invalid byte counters'
    return values


def diagnostics(data, common_required):
    wan = data['meters']['wan']
    assert wan['seconds'] == data['difference']['seconds'] == 10
    volume(wan)
    if not common_required:
        assert 'commonWAN' not in data, 'expected r1 diagnostics'
        return
    common = data.get('commonWAN')
    assert isinstance(common, dict), 'missing commonWAN'
    for key in ('down', 'up', 'seconds'):
        assert type(common.get(key)) is int and common[key] >= 0, key
    assert common['seconds'] == data['difference']['seconds'] == 10, common
    # This particular window has full joint coverage.
    assert all(common[k] == data['meters']['wan'][k] for k in ('down', 'up', 'seconds')), common


def stimulate(g):
    # Only inside Guest's restricted second slirp network. ARP for an unused
    # on-link address supplies TX even when there is no echo responder.
    g.shell("ip -4 addr show dev eth1 | grep -Fq 'inet 10.0.2.15/24 ' || exit 1; "
            "ping -I eth1 -c 1 -W 1 10.0.2.254 >/dev/null 2>&1 || test $? = 1")


def verify_system(status):
    for key, value in SYSTEM.items():
        assert type(status.get(key)) is type(value) and status[key] == value, f'wrong effective {key}'


def sample(g, common_required):
    start = int(g.shell('date +%s'))
    probes = 0
    for _ in range(45):
        end = g.api('system.status')['last']
        if end >= start + 10:
            data = g.api('traffic.diagnostics', {'from': end-10, 'to': end})
            if data['difference']['seconds'] == 10:
                diagnostics(data, common_required)
                result = g.query(end-10, end)
                assert result['covered'] == 10
                totals = volume(result['total'])
                assert totals == volume(data['meters']['wan']), 'WAN/history byte mismatch'
                if any(totals):
                    return dict(first=end-10, last=end, covered=10, total=result['total'])
                if probes < 3:
                    stimulate(g)
                    probes += 1
        time.sleep(1)
    raise AssertionError('no nonzero fresh ten seconds of joint coverage')


def profile(g):
    return next((d for d in g.api('devices.list')['devices'] if d['key'] == 'd:' + MAC), None)


def address(g, device):
    rows = [a for a in device.get('addresses') or [] if a.get('ip') == IP]
    assert len(rows) == 1 and rows[0].get('key') == 'd:' + MAC, 'wrong address owner'
    at = rows[0].get('at')
    assert type(at) is int and 0 < at <= int(g.shell('date +%s')), 'invalid address time'
    return rows[0]


def check_private_state(g):
    damaged = g.shell(f'cd {STATE} || exit 1; for f in *.damaged; do '
                      'if test -e "$f"; then echo damaged; fi; done')
    assert not damaged, 'damaged private state'
    for event in g.api('events.list')['events']:
        if event['kind'] == 'system.storage':
            assert event['level'] == 'info', 'system.storage reported a storage problem'


def snapshot_digests(g):
    # A pre-existing extension for another device is not proof of this write.
    text = g.shell(f'cd {STATE} || exit 1; for f in devices.state.gz devices-extra.state.gz; do '
                   'if test -s "$f"; then sha256sum "$f" || exit 1; else echo missing; fi; done')
    rows = text.splitlines()
    assert len(rows) == 2, 'invalid snapshot inventory'
    return tuple(row.split()[0] for row in rows)


def read_snapshot(g, name, digest):
    # Keep each serial reply below Guest.until's buffer. LuCI supplies ucode
    # even on images without the BusyBox hexdump applet.
    limit = 1 << 20
    chunk = 65536
    data = bytearray()
    for n in range((limit + 4096) // chunk + 1):
        cmd = (f'cd {STATE} && f={name}.state.gz && test -f "$f" && test ! -L "$f" && '
               f'test "$(wc -c < "$f")" -le {limit+4096} || exit 1; '
               f'if command -v hexdump >/dev/null; then dd if="$f" bs={chunk} skip={n} count=1 '
               """2>/dev/null | hexdump -v -e '1/1 "%02x"'; else """
               f"""ucode -e 'import {{ readfile }} from "fs"; print(hexenc(substr("""
               f"""readfile("{name}.state.gz"),{n*chunk},{chunk})));'; fi""")
        part = bytes.fromhex(g.shell(cmd))
        if len(part) > chunk:
            raise ValueError
        data.extend(part)
        if len(part) < chunk:
            break
    if len(data) > limit + 4096 or hashlib.sha256(data).hexdigest() != digest:
        raise ValueError
    stream = zlib.decompressobj(31)
    raw = stream.decompress(data, limit + 129)
    prefix = b'{"version":1,"data":'
    if not stream.eof or stream.unused_data or not raw.startswith(prefix) or not raw.endswith(b'}\n'):
        raise ValueError
    # Hash exactly what Go marshalled, including its original string escapes.
    payload = raw[len(prefix):-2]
    if len(payload) > limit:
        raise ValueError
    return json.loads(payload), hashlib.sha256(payload).hexdigest()


def verify_snapshot(g, digests, since, at):
    try:
        base, digest = read_snapshot(g, 'devices', digests[0])
        extra, _ = read_snapshot(g, 'devices-extra', digests[1])
        key = 'd:' + MAC
        rows = base[key]['Addresses']
        assert extra['evidence'].keys() <= base.keys()
        entries = extra['evidence'][key]['a']
        assert extra['base'] == digest and 0 < len(entries) <= len(rows) <= 8
        last = 0
        found = False
        for entry in entries:
            i = entry['i']
            assert type(i) is int and last < i <= len(rows)
            last = i
            row = rows[i-1]
            if row.get('ip') == IP and row.get('key') == key and row.get('at') == at:
                assert type(row['at']) is int and type(entry['s']) is int and entry['s'] == since
                samples = entry.get('p', [])
                assert isinstance(samples, list) and len(samples) <= 4
                prior = since
                for stamp in samples:
                    assert type(stamp) is int and prior < stamp < at
                    prior = stamp
                found = True
        assert found
    except (AssertionError, ValueError, KeyError, TypeError, AttributeError, RuntimeError, zlib.error):
        # Guest.shell errors may include console data. Never log private bytes.
        raise AssertionError('invalid current device snapshot') from None


def save_evidence(g, observed, since):
    # The passive lease must be observed twice. It proves address continuity,
    # not reachability. Remove it before downgrade so the previous daemon cannot rediscover it.
    before = snapshot_digests(g)
    start = int(g.shell('date +%s'))
    g.shell(LEASE)
    try:
        for _ in range(45):
            device = profile(g)
            assert device and PROFILE.items() <= device['profile'].items(), 'profile lost'
            row = address(g, device)
            at = row.get('at')
            if (type(at) is int and type(row.get('since')) is int and
                    row['since'] == since and at > observed and at >= start):
                break
            time.sleep(1)
        else:
            raise AssertionError('no continuous current address evidence')
    finally:
        g.shell(REMOVE_LEASE)
    # The gateway synchronously checkpoints devices after a successful write.
    g.api('devices.update', {'keys': [device['key']], 'profile': PROFILE.copy()}, True)
    after = snapshot_digests(g)
    assert all(len(new) == 64 and new != old for old, new in zip(before, after)), 'unchanged current private snapshot'
    verify_snapshot(g, after, since, at)
    print('PASS current continuous address checkpoint', flush=True)
    return at


def active_uci(g):
    # A locally edited /etc/config/wrtflow may coexist with wrtflow.apk-new.
    # Only the exported active package is authoritative.
    digest = g.shell('uci export wrtflow >/dev/null && uci export wrtflow | sha256sum')
    assert digest and digest.split()[0] != hashlib.sha256(b'').hexdigest(), 'empty UCI export'
    return digest


def verify_retained(g, pid, uci, original, windows):
    assert active_uci(g) == uci, 'UCI changed'
    assert life['v1_hashes'](g) == original
    for window in windows:
        life['verify_range'](g, window)
    assert g.running() == pid, 'unexpected service replacement'


def restart_current(g, pid, first, since, at):
    # Only the installed daemon can prove the full evidence was accepted.
    g.shell('/etc/init.d/wrtflow restart')
    new = g.running()
    assert new != pid, 'current process not replaced'
    g.shell(f'test ! -e /proc/{pid}')
    g.authorize()
    assert g.effective() == '/usr/lib/wrtflow/.wrtflow-v2/wrtflow'
    verify_system(g.api('system.status'))
    check_private_state(g)
    device = profile(g)
    assert device and PROFILE.items() <= device['profile'].items(), 'profile lost after restart'
    assert device['first'] == first, 'device discovery time changed after restart'
    row = address(g, device)
    assert row['at'] == at, 'address time lost after restart'
    assert type(row.get('since')) is int and row['since'] == since, 'address since lost after restart'
    return new


def exercise(g, previous):
    g.boot()
    verify_guest(g, V1)
    pid = g.install('old')
    g.uci_fixture()
    uci = active_uci(g)
    g.login()
    probes = 0
    for _ in range(30):
        old = g.json('/data?target=wan&from=-1800&to=0')
        if old.get('covered', 0) > 0 and old['first'] < old['last']:
            if any(volume(old['total'])):
                break
            if probes < 3:
                stimulate(g)
                probes += 1
        time.sleep(1)
    else:
        raise AssertionError('empty legacy history')

    # Seed a passive device inside the disposable guest, without network traffic.
    g.shell(LEASE)
    windows = [old]
    for index, version in enumerate((previous, CURRENT, previous)):
        pid = replace(g, version, pid)
        g.authorize()
        if index == 0:
            original = life['v1_hashes'](g)
            for _ in range(45):
                device = profile(g)
                if device:
                    break
                time.sleep(1)
            assert device, 'lease not discovered'
            g.api('devices.update', {'keys': [device['key']], 'profile': PROFILE}, True)
            g.shell(REMOVE_LEASE)
            g.api('config.set', {'module': 'system', 'config': SYSTEM.copy()}, True)
        assert g.effective() == '/usr/lib/wrtflow/.wrtflow-v2/wrtflow'
        fresh = sample(g, version != R1)
        verify_system(g.api('system.status'))
        check_private_state(g)
        device = profile(g)
        assert device and PROFILE.items() <= device['profile'].items(), 'profile lost'
        if index == 0:
            first = device['first']
            row = address(g, device)
            observed = row['at']
            assert type(first) is int and type(observed) is int and 0 < first <= observed, 'initial address missing'
            # A repeated address retains its original start. Only a first
            # observation becomes the start when the next sample arrives.
            initial_since = row.get('since', 0)
            assert (type(initial_since) is int and
                    (initial_since == 0 or first <= initial_since < observed)), 'invalid initial since'
            since = initial_since or observed
        else:
            assert device['first'] == first, 'device discovery time changed'
            row = address(g, device)
            assert row['at'] == observed, 'saved address lost'
            if index == 2 and previous in (R2, PATCH1, PATCH2, PATCH3, V202, V203, V210):
                assert type(row.get('since')) is int and row['since'] == since, 'rollback since lost'
            if version == CURRENT:
                restored = row.get('since', 0)
                assert type(restored) is int and restored == initial_since, 'upgrade since changed'
                observed = save_evidence(g, observed, since)
                check_private_state(g)
        verify_retained(g, pid, uci, original, windows)
        windows.append(fresh)
        if version == CURRENT:
            pid = restart_current(g, pid, first, since, observed)
            verify_retained(g, pid, uci, original, windows)
            print('PASS current restart and evidence restore', flush=True)
        print('PASS', version, 'history windows', len(windows), 'new sample', fresh, flush=True)


def main():
    if not __debug__:
        raise SystemExit('Python assertions required')
    parser = argparse.ArgumentParser()
    parser.add_argument('--arch', choices=('aarch64_generic', 'x86_64'), default='aarch64_generic')
    parser.add_argument('--ram', type=int, choices=(256,), default=256)
    parser.add_argument('--previous-version', choices=[v for v in RELEASES if v != CURRENT], default=R1,
                        help='Pinned release to upgrade and restore (default: %(default)s)')
    parser.add_argument('--previous', type=Path, required=True, help='APK matching the pinned release')
    parser.add_argument('--current', type=Path, required=True, help=f'Candidate {CURRENT} APK')
    parser.add_argument('--legacy', type=Path, help='1.1.0-r3 APK, defaults to .work/legacy')
    args = parser.parse_args()
    args.legacy = args.legacy or life['ROOT'] / f'.work/legacy/luci-app-wrtflow-{V1}.{args.arch}.apk'
    expected = packages(args)
    life['firmware'](False, args.arch)
    with tempfile.TemporaryDirectory(dir=life['CACHE']) as work:
        g = life['Guest'](Path(work), args.ram, args.current, args.legacy, args.arch)
        with tarfile.open(g.tmp / 'inputs.tar', 'a') as tar:
            tar.add(args.previous, arcname=MEDIA[args.previous_version], recursive=False)
        verify_media(g.tmp / 'inputs.tar', expected)
        g.expected = expected
        try:
            exercise(g, args.previous_version)
        finally:
            g.stop()


if __name__ == '__main__':
    main()
