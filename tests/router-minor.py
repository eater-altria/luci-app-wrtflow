"""Offline guest only. Migrate v1, hot-upgrade r1 to r2, then restore r1."""
import argparse
import hashlib
from pathlib import Path
import runpy
import tarfile
import tempfile
import time

life = runpy.run_path(str(Path(__file__).with_name('router-lifecycle.py')))
inputs = runpy.run_path(str(life['ROOT'] / 'tools/router-inputs.py'))
V1, R1, R2 = '1.1.0-r3', '2.0.0-r1', '2.0.0-r2'
MAC = '02:34:00:00:00:01'
PROFILE = {'name': 'J34', 'note': 'r1 retained', 'pinned': True}


def packages(args):
    for version, path in [(V1, args.legacy), (R1, args.previous), (R2, args.current)]:
        data = inputs['read_input'](path)
        if not inputs['package_identity'](data, args.arch, version):
            raise SystemExit(f'Expected luci-app-wrtflow {version} {args.arch}: {path}')
        print(version, args.arch, hashlib.sha256(data).hexdigest(), flush=True)


def replace(g, version, pid):
    # Do not use Guest.install() for v2: its current version follows the main tree.
    assert g.running() == pid, 'service changed before APK replacement'
    name = {R1: 'r1', R2: 'new'}[version]
    g.shell(f'apk --no-network add --allow-untrusted /tmp/{name}.apk')
    installed = g.shell('apk list -I luci-app-wrtflow 2>/dev/null')
    assert installed.split()[:2] == ['luci-app-wrtflow-' + version, g.arch], installed
    g.new = True
    new = g.running()
    assert new != pid, 'old process still serving'
    g.shell(f'test ! -e /proc/{pid}')
    print('Replaced', pid, '->', new, version, flush=True)
    return new


def diagnostics(data, current):
    if not current:
        assert 'commonWAN' not in data, 'expected r1 diagnostics'
        return
    common = data.get('commonWAN')
    assert isinstance(common, dict), 'r2 missing commonWAN'
    for key in ('down', 'up', 'seconds'):
        assert type(common.get(key)) is int and common[key] >= 0, key
    assert common['seconds'] == data['difference']['seconds'] == 10, common
    # This particular window has full joint coverage.
    assert all(common[k] == data['meters']['wan'][k] for k in ('down', 'up', 'seconds')), common


def sample(g, current):
    start = int(g.shell('date +%s'))
    for _ in range(45):
        end = g.api('system.status')['last']
        if end >= start + 10:
            data = g.api('traffic.diagnostics', {'from': end-10, 'to': end})
            if data['difference']['seconds'] == 10:
                diagnostics(data, current)
                result = g.query(end-10, end)
                assert result['covered'] == 10
                return dict(first=end-10, last=end, covered=10, total=result['total'])
        time.sleep(1)
    raise AssertionError('no fresh ten seconds of joint coverage')


def profile(g):
    return next((d for d in g.api('devices.list')['devices'] if d['key'] == 'd:' + MAC), None)


def exercise(g):
    g.boot()
    pid = g.install('old')
    g.uci_fixture()
    g.login()
    for _ in range(30):
        old = g.json('/data?target=wan&from=-1800&to=0')
        if old.get('covered', 0) > 0 and old['first'] < old['last']:
            break
        time.sleep(1)
    else:
        raise AssertionError('empty legacy history')

    # Seed a passive device inside the disposable guest, without network traffic.
    g.shell(f"echo '0 {MAC} 192.0.2.34 minor-test *' >> /tmp/dhcp.leases")
    windows = [old]
    for index, version in enumerate((R1, R2, R1)):
        pid = replace(g, version, pid)
        g.authorize()
        if index == 0:
            original = life['v1_hashes'](g)
            uci = g.shell('uci export wrtflow | sha256sum')
            for _ in range(45):
                device = profile(g)
                if device:
                    break
                time.sleep(1)
            assert device, 'lease not discovered'
            g.api('devices.update', {'keys': [device['key']], 'profile': PROFILE}, True)
            g.shell(f"sed -i '/ {MAC} /d' /tmp/dhcp.leases")
            g.api('config.set', {'module': 'system', 'config': {'profile': 'lite', 'interval': 2,
                                                               'saveMinutes': 10}}, True)
        assert g.effective() == '/usr/lib/wrtflow/.wrtflow-v2/wrtflow'
        fresh = sample(g, version == R2)
        assert g.api('system.status')['profile'] == 'lite'
        device = profile(g)
        assert device and PROFILE.items() <= device['profile'].items(), 'profile lost'
        assert g.shell('uci export wrtflow | sha256sum') == uci, 'UCI changed'
        assert life['v1_hashes'](g) == original
        for window in windows:
            life['verify_range'](g, window)
        windows.append(fresh)
        assert g.running() == pid
        print('PASS', version, 'history windows', len(windows), 'new sample', fresh, flush=True)


def main():
    if not __debug__:
        raise SystemExit('Python assertions required')
    parser = argparse.ArgumentParser()
    parser.add_argument('--arch', choices=('aarch64_generic', 'x86_64'), default='aarch64_generic')
    parser.add_argument('--ram', type=int, choices=(256,), default=256)
    parser.add_argument('--previous', type=Path, required=True, help='Released 2.0.0-r1 APK')
    parser.add_argument('--current', type=Path, required=True, help='Candidate 2.0.0-r2 APK')
    parser.add_argument('--legacy', type=Path, help='1.1.0-r3 APK, defaults to .work/legacy')
    args = parser.parse_args()
    args.legacy = args.legacy or life['ROOT'] / f'.work/legacy/luci-app-wrtflow-{V1}.{args.arch}.apk'
    packages(args)
    life['firmware'](False, args.arch)
    with tempfile.TemporaryDirectory(dir=life['CACHE']) as work:
        g = life['Guest'](Path(work), args.ram, args.current, args.legacy, args.arch)
        with tarfile.open(g.tmp / 'inputs.tar', 'a') as tar:
            tar.add(args.previous, arcname='r1.apk', recursive=False)
        try:
            exercise(g)
        finally:
            g.stop()


if __name__ == '__main__':
    main()
