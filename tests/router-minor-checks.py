"""Offline controls for the minor upgrade. No guest or firmware required."""
import gzip
import hashlib
import json
from pathlib import Path
from types import SimpleNamespace
import subprocess
import tarfile
import tempfile
import runpy
import unittest
import zlib
from unittest.mock import Mock, patch

minor = runpy.run_path(str(Path(__file__).with_name('router-minor.py')))
CURRENT = (Path(__file__).resolve().parents[1] / 'package/VERSION').read_text().strip()
WITH_SINCE = ('2.0.0-r2', '2.0.1-r1', '2.0.1-r2', '2.0.1-r3', '2.0.2-r1', '2.0.3-r1', '2.1.0-r1')
PREVIOUS = [v for v in ('2.0.0-r1', *WITH_SINCE) if v != CURRENT]


def snapshots(fault, since=22):
    key = 'd:' + minor['MAC']
    addr = dict(key=key, ip=minor['IP'], at=42)
    entry = dict(i=2, s=since)
    if since < 22:
        entry['p'] = [22]
    if fault == 'disk owner':
        addr['key'] = 'd:02:34:00:00:00:02'
    if fault == 'disk time':
        addr['at'] = 43
    if fault == 'disk index':
        entry['i'] = 1
    if fault == 'disk since':
        entry['s'] = 21
    if fault == 'valid samples':
        entry['p'] = [23, 27, 30, 41]
    if fault == 'sample at end':
        entry['p'] = [42]
    base = {key: dict(Addresses=[dict(addr, ip='192.0.2.33'), addr], Host='A&B')}

    def encode(data):
        return json.dumps(data, separators=(',', ':')).replace('&', r'\u0026').encode()

    def pack(raw):
        return gzip.compress(b'{"version":1,"data":' + raw + b'}\n', mtime=0)

    raw = encode(base)
    digest = '0'*64 if fault == 'binding' else hashlib.sha256(raw).hexdigest()
    evidence = {key: dict(a=[entry])} if fault != 'disk key' else {}
    if fault == 'orphan evidence':
        evidence['d:02:34:00:00:00:02'] = dict(o=30)
    extra = pack(encode(dict(base=digest, evidence=evidence)))
    if fault == 'gzip':
        extra = b'not gzip'
    if fault == 'truncated':
        extra = extra[:-1]
    return pack(raw), extra


class Minor(unittest.TestCase):
    def test_patch1_only(self):
        self.check_dispatch({'PATCH1_DIR': 'patch1'}, {'2.0.1-r1': 'patch1'})

    def test_patch2_only(self):
        self.check_dispatch({'PATCH2_DIR': 'patch2'}, {'2.0.1-r2': 'patch2'})

    def test_patch3_only(self):
        self.check_dispatch({'PATCH3_DIR': 'patch3'}, {'2.0.1-r3': 'patch3'})

    def test_v210_only(self):
        self.check_dispatch({'V210_DIR': 'v210'}, {'2.1.0-r1': 'v210'})
        self.check_patch_rollback('2.1.0-r1', 'v210.apk')

    def test_v203_only(self):
        self.check_dispatch({'V203_DIR': 'v203'}, {'2.0.3-r1': 'v203'})

    def test_v203_rollback(self):
        self.check_patch_rollback('2.0.3-r1', 'v203.apk')

    def test_v202_only(self):
        self.check_dispatch({'V202_DIR': 'v202'}, {'2.0.2-r1': 'v202'})

    def test_all_revisions(self):
        self.check_dispatch({'R1_DIR': 'r1', 'R2_DIR': 'r2', 'PATCH1_DIR': 'patch1',
                             'PATCH2_DIR': 'patch2', 'PATCH3_DIR': 'patch3'},
                            {'2.0.0-r1': 'r1', '2.0.0-r2': 'r2', '2.0.1-r1': 'patch1',
                             '2.0.1-r2': 'patch2', '2.0.1-r3': 'patch3'})

    def check_dispatch(self, env, versions):
        root = Path(__file__).resolve().parents[1]
        script = (root / 'tools/verify.sh').read_text()
        # Exercise the real dispatch and minor_pair, without running guest tools.
        prefix, case, dispatch = script.partition('case "${1:-host}" in')
        self.assertTrue(case)
        stubs = """
backend() { :; }
browser() { :; }
packages() { :; }
routers() { :; }
benchmarks() { :; }
python3() { echo "$@"; }
"""
        with tempfile.TemporaryDirectory() as tmp:
            work = Path(tmp)
            (work / 'tools').mkdir()
            (work / 'package').mkdir()
            (work / 'package/VERSION').write_text(CURRENT)
            for entry in ('all', 'minor'):
                with self.subTest(entry=entry):
                    out = subprocess.check_output(
                        ['/bin/sh', '-c', prefix + stubs + case + dispatch,
                         str(work / 'tools/verify.sh'), entry],
                        env={'PATH': '/usr/bin:/bin', **env}, text=True)
                    for version, folder in versions.items():
                        lines = [line for line in out.splitlines() if f'--previous-version {version} ' in line]
                        self.assertEqual(len(lines), 2, version)
                        for arch in ('aarch64_generic', 'x86_64'):
                            self.assertTrue(any(f'--arch {arch} ' in line and
                                                f'--previous {folder}/luci-app-wrtflow-{version}.{arch}.apk ' in line and
                                                line.endswith(f'--current dist/luci-app-wrtflow-{CURRENT}.{arch}.apk')
                                                for line in lines), lines)

    def test_patch2_rollback(self):
        self.check_patch_rollback('2.0.1-r2', 'patch2.apk')

    def test_patch3_rollback(self):
        self.check_patch_rollback('2.0.1-r3', 'patch3.apk')

    def test_v202_rollback(self):
        self.check_patch_rollback('2.0.2-r1', 'v202.apk')

    def check_patch_rollback(self, previous, media):
        self.assertIn(previous, minor['RELEASES'])
        self.assertNotEqual(previous, CURRENT)
        self.assertEqual(minor['MEDIA'][previous], media)
        self.online_chain(previous, initial_since=20)
        for fault, message in [('rollback since', 'since'), ('initial common', 'commonWAN'),
                               ('rollback common', 'commonWAN'), ('reset on rollback', 'since')]:
            with self.subTest(fault=fault), self.assertRaisesRegex(AssertionError, message):
                self.online_chain(previous, fault, initial_since=20)

    def test_diagnostics(self):
        wan = dict(down=37, up=0, seconds=10)
        data = dict(meters={'wan': wan}, difference=dict(seconds=10))
        check = minor['diagnostics']
        check(data, False)
        for bad in (None, dict(wan, seconds=9), dict(wan, down=38), dict(wan, up=False)):
            with self.subTest(bad=bad), self.assertRaises(AssertionError):
                check(data if bad is None else dict(data, commonWAN=bad), True)
        data['commonWAN'] = wan.copy()
        check(data, True)
        with self.assertRaises(AssertionError):
            check(data, False)

    def test_valid_sample_history(self):
        files = snapshots('valid samples')
        g = Mock()
        g.shell.side_effect = [blob.hex() for blob in files]
        minor['verify_snapshot'](g, [hashlib.sha256(b).hexdigest() for b in files], 22, 42)

    def test_unrestorable_snapshot(self):
        for fault in ('sample at end', 'orphan evidence'):
            files = snapshots(fault)
            g = Mock()
            g.shell.side_effect = [blob.hex() for blob in files]
            with self.subTest(fault=fault), self.assertRaisesRegex(AssertionError, 'snapshot'):
                minor['verify_snapshot'](g, [hashlib.sha256(b).hexdigest() for b in files], 22, 42)

    def test_online_chain(self):
        self.assertEqual(minor['CURRENT'], CURRENT)
        for previous in PREVIOUS:
            with self.subTest(previous=previous):
                self.online_chain(previous)

    def test_r2_rollback(self):
        with self.assertRaisesRegex(SystemExit, 'distinct pinned'):
            minor['packages'](SimpleNamespace(previous_version=CURRENT))
        if CURRENT == '2.0.0-r2':
            return
        for fault, message in [('rollback since', 'since'), ('initial common', 'commonWAN'),
                               ('rollback common', 'commonWAN')]:
            with self.subTest(fault=fault), self.assertRaisesRegex(AssertionError, message):
                self.online_chain('2.0.0-r2', fault)

    def test_existing_r2_since(self):
        if '2.0.0-r2' not in PREVIOUS:
            return
        for since in (20, 21):
            with self.subTest(since=since), patch('time.sleep'):
                self.online_chain('2.0.0-r2', initial_since=since)
        for since in (19, 22, 23, True, 20.0):
            with self.subTest(invalid=since), patch('time.sleep'), self.assertRaisesRegex(AssertionError, 'initial since'):
                self.online_chain('2.0.0-r2', initial_since=since)
        for fault, message in [('lost on upgrade', 'since'), ('reset on repeat', 'continuous'),
                               ('reset on disk', 'snapshot'), ('reset on restart', 'since'),
                               ('reset on rollback', 'since')]:
            with self.subTest(fault=fault), patch('time.sleep'), self.assertRaisesRegex(AssertionError, message):
                self.online_chain('2.0.0-r2', fault, initial_since=20)

    def test_rollback_controls(self):
        for fault, message in [('no repeat', 'continuous'), ('stale', 'continuous'),
                               ('no save', 'snapshot'), ('stale extra', 'snapshot'), ('damaged', 'damaged'),
                               ('warning', 'system.storage'), ('missing profile', 'profile lost'),
                               ('owner', 'address'), ('future', 'address'),
                               ('gzip', 'snapshot'), ('truncated', 'snapshot'), ('binding', 'snapshot'),
                               ('disk owner', 'snapshot'), ('disk index', 'snapshot'), ('disk time', 'snapshot'),
                               ('disk key', 'snapshot'), ('disk since', 'snapshot'),
                               ('missing since', 'since'), ('changed since', 'since'),
                               ('restart at', 'address time'), ('restart pid', 'process not replaced'),
                               ('restart profile', 'profile lost'), ('restart damaged', 'damaged'),
                               ('restart warning', 'system.storage'), ('restart policy', 'interval'),
                               ('restart uci', 'UCI changed'), ('restart history', 'bytes changed'),
                               ('old address', 'address'), ('policy', 'interval'),
                               ('uci', 'UCI changed'), ('history', 'bytes changed')]:
            for previous in PREVIOUS:
                with self.subTest(fault=fault, previous=previous), patch('time.sleep'), self.assertRaisesRegex(AssertionError, message):
                    self.online_chain(previous, fault)

    def online_chain(self, previous, fault=None, initial_since=None):
        g = Mock()
        g.install.return_value = 10
        g.json.return_value = dict(first=10, last=20, covered=10, total={'down': 1, 'up': 0})
        g.effective.return_value = '/usr/lib/wrtflow/.wrtflow-v2/wrtflow'
        g.expected = {minor['V1']: 'a'*64}
        g.running.side_effect = [11, 12, 12 if fault == 'restart pid' else 14, 14, 13]
        restarted = False
        windows = []
        lease = False
        first = 22 if initial_since is None else 20
        repeated_since = 22 if initial_since is None or fault == 'reset on repeat' else initial_since
        base, extra = snapshots(fault, 22 if fault == 'reset on disk' else repeated_since)

        def query(start, end):
            if end == (30, 40, 53, None)[len(windows)]:
                windows.append((start, end))
            lost = fault == 'history' and len(windows) == 3 and end == 40
            if restarted and len(windows) == 2 and fault == 'restart history' and end == 40:
                lost = True
            return dict(covered=end-start, total={'down': 0 if lost else start//10, 'up': 0})

        def api(method, *args):
            restoring = restarted and len(windows) == 2
            if method == 'devices.list':
                if fault == 'missing profile' and len(windows) == 3:
                    return {'devices': []}
                addr = dict(key='d:'+minor['MAC'], ip='192.0.2.34', at=22)
                if initial_since is not None and not restoring and len(windows) <= 2:
                    if len(windows) < 2 or fault != 'lost on upgrade':
                        addr['since'] = initial_since
                if len(windows) == 2 and lease and fault != 'no repeat':
                    addr.update(since=repeated_since, at=28 if fault == 'stale' else 42)
                if restoring:
                    if fault == 'restart profile':
                        return {'devices': []}
                    addr['at'] = 41 if fault == 'restart at' else 42
                    if fault != 'missing since':
                        addr['since'] = 23 if fault == 'changed since' else repeated_since
                    if fault == 'reset on restart':
                        addr['since'] = 22
                if len(windows) == 3 and fault != 'old address':
                    addr['at'] = 42
                    if previous in WITH_SINCE and fault != 'rollback since':
                        addr['since'] = 22 if fault == 'reset on rollback' else repeated_since
                    if fault == 'owner':
                        addr['key'] = 'd:02:34:00:00:00:02'
                if fault == 'future' and (len(windows) == 3 or len(windows) == 2 and lease):
                    addr['at'] = 500
                return {'devices': [{'key': 'd:'+minor['MAC'], 'profile': minor['PROFILE'],
                                    'first': first, 'addresses': [addr]}]}
            if method == 'events.list':
                events = [dict(kind='system.storage', level='info', key='save')]
                if (fault == 'warning' and len(windows) == 3) or (restoring and fault == 'restart warning'):
                    events.append(dict(kind='system.storage', level='warning', key='devices'))
                return {'events': events}
            if method == 'system.status':
                interval = 5 if fault == 'policy' and len(windows) == 3 else 2
                if restoring and fault == 'restart policy':
                    interval = 5
                end = 53 if g.authorize.call_count == 4 else 40 if restarted else 30 + 10*len(windows)
                return dict(last=end, profile='lite', interval=interval, saveMinutes=10)
            if method == 'traffic.diagnostics':
                wan = dict(seconds=10, down=2+len(windows), up=0)
                data = dict(difference=dict(seconds=10), meters={'wan': wan})
                if len(windows) == 1 or previous in WITH_SINCE:
                    data['commonWAN'] = wan
                if (fault, len(windows)) in [('initial common', 0), ('rollback common', 2)]:
                    del data['commonWAN']
                return data

        g.api.side_effect = api
        g.query.side_effect = query
        def shell(cmd):
            nonlocal lease, restarted
            self.assertLess(len(cmd.encode()) + 90, 512)
            if cmd == '/etc/init.d/wrtflow restart':
                self.assertFalse(lease)
                self.assertFalse(restarted)
                self.assertEqual(len(windows), 2)
                self.assertEqual(sum(c.args[0] == 'devices.update' for c in g.api.call_args_list), 2)
                restarted = True
            if restarted and len(windows) == 2:
                if fault == 'restart damaged' and '.damaged' in cmd:
                    return 'damaged'
                if fault == 'restart uci' and cmd.endswith('uci export wrtflow | sha256sum'):
                    return 'c'*64 + '  -'
            if cmd == minor['LEASE']:
                lease = True
            if cmd == minor['REMOVE_LEASE']:
                lease = False
            if 'sha256sum /tmp/old.apk' in cmd:
                return 'a'*64 + '  /tmp/old.apk'
            if cmd.endswith('uci export wrtflow | sha256sum'):
                return ('c' if fault == 'uci' and len(windows) == 3 else 'b')*64 + '  -'
            if '.damaged' in cmd:
                return 'devices.state.gz.damaged' if fault == 'damaged' and len(windows) == 3 else ''
            if 'hexdump' in cmd:
                return (extra if 'devices-extra.state.gz' in cmd else base).hex()
            if 'devices-extra.state.gz' in cmd:
                saved = sum(c.args[0] == 'devices.update' for c in g.api.call_args_list) == 2
                b = hashlib.sha256(base).hexdigest() if saved else 'c'*64
                e = 'e'*64 if fault == 'stale extra' or not saved else hashlib.sha256(extra).hexdigest()
                return b + '\n' + ('missing' if fault == 'no save' else e)
            self.assertNotIn('.apk-new', cmd)
            if cmd == 'date +%s':
                if restarted:
                    return '43' if len(windows) == 2 else '53'
                return '42' if lease and len(windows) == 2 else str(20+10*len(windows))
            return 'h-original'

        g.shell.side_effect = shell
        swap = Mock(side_effect=[11, 12, 13])
        with patch.dict(minor['exercise'].__globals__, replace=swap):
            minor['exercise'](g, previous)
        self.assertEqual([c.args[1:] for c in swap.call_args_list],
                         [(previous, 10), (CURRENT, 11), (previous, 14)])
        self.assertTrue(restarted)
        g.shell.assert_any_call('test ! -e /proc/12')
        self.assertEqual(g.authorize.call_count, 4)
        self.assertEqual(g.effective.call_count, 4)
        self.assertEqual([c.args for c in g.query.call_args_list],
                         [(20, 30), (10, 20), (30, 40), (10, 20), (20, 30),
                          (10, 20), (20, 30), (30, 40),
                          (43, 53), (10, 20), (20, 30), (30, 40)])
        g.uninstall.assert_not_called()
        self.assertFalse(lease)
        updates = [c.args for c in g.api.call_args_list if c.args[0] == 'devices.update']
        self.assertEqual(updates, [('devices.update', {'keys': ['d:'+minor['MAC']],
                                                      'profile': minor['PROFILE']}, True)] * 2)
        self.assertEqual(sum(call.args[0].endswith('uci export wrtflow | sha256sum')
                             for call in g.shell.call_args_list), 5)

    def test_snapshot_shell(self):
        # Exercise the exact shell quoting and the console framing budget.
        with tempfile.TemporaryDirectory() as root:
            files = snapshots(None)
            for name, blob in zip(('devices', 'devices-extra'), files):
                (Path(root) / (name + '.state.gz')).write_bytes(blob)

            def shell(cmd):
                self.assertLess(len(cmd.encode()) + 90, 512)
                self.assertNotIn('\n', cmd)
                cmd = cmd.replace('cd ' + minor['STATE'], 'cd .')
                return subprocess.check_output(['/bin/sh', '-c', cmd], cwd=root, text=True)

            g = Mock(shell=shell)
            minor['verify_snapshot'](g, [hashlib.sha256(b).hexdigest() for b in files], 22, 42)
            raw = b'{"version":1,"data":"' + b'x'*65536 + b'"}\n'
            blob = gzip.compress(raw, compresslevel=0)
            (Path(root) / 'devices.state.gz').write_bytes(blob)
            value, _ = minor['read_snapshot'](g, 'devices', hashlib.sha256(blob).hexdigest())
            self.assertEqual(len(value), 65536)

    def test_snapshot_limits(self):
        base, extra = snapshots(None)
        for bad in (extra + b'!', extra + extra, gzip.compress(bytes((1 << 20) + 129))):
            g = Mock()
            g.shell.side_effect = [base.hex(), bad.hex()]
            with self.assertRaisesRegex(AssertionError, 'snapshot'):
                minor['verify_snapshot'](g, [hashlib.sha256(b).hexdigest() for b in (base, bad)], 22, 42)
        g = Mock()
        g.shell.side_effect = RuntimeError('private console output')
        with self.assertRaisesRegex(AssertionError, '^invalid current device snapshot$') as error:
            minor['verify_snapshot'](g, ['a', 'b'], 22, 42)
        self.assertTrue(error.exception.__suppress_context__)

    def test_effective_options(self):
        good = dict(profile='lite', interval=2, saveMinutes=10)
        minor['verify_system'](good)
        for key, value in [('interval', 5), ('saveMinutes', 15), ('profile', 'standard'),
                           ('interval', 2.0), ('saveMinutes', None)]:
            with self.subTest(key=key, value=value), self.assertRaises(AssertionError):
                minor['verify_system']({**good, key: value})

    def test_live_bytes(self):
        for current in (False, True):
            for down, up in [(0, 0), (40, 5), (39, 6), (6, 40), (40.0, 6)]:
                g = Mock()
                g.shell.return_value = '10'
                wan = dict(down=40, up=6, seconds=10)
                report = dict(meters={'wan': wan}, difference=dict(seconds=10))
                if current:
                    report['commonWAN'] = wan
                g.api.side_effect = [dict(last=20), report]
                g.query.return_value = dict(covered=10, total=dict(down=down, up=up))
                with self.subTest(current=current, down=down, up=up), self.assertRaises(AssertionError):
                    minor['sample'](g, current)

    def test_no_traffic(self):
        g = Mock()
        g.shell.return_value = '10'
        zero = dict(down=0, up=0, seconds=10)
        report = dict(meters={'wan': zero}, difference=dict(seconds=10), commonWAN=zero)
        g.api.side_effect = [dict(last=20), report]*45
        g.query.return_value = dict(covered=10, total=dict(down=0, up=0))
        with patch('time.sleep'), self.assertRaisesRegex(AssertionError, 'nonzero'):
            minor['sample'](g, True)

    def test_idle_then_measured(self):
        g = Mock()
        g.shell.return_value = '10'
        replies = []
        queries = []
        for end, up in [(20, 0), (22, 6)]:
            wan = dict(down=0, up=up, seconds=10)
            replies.extend([dict(last=end), dict(meters={'wan': wan}, difference=dict(seconds=10),
                                                 commonWAN=wan)])
            queries.append(dict(covered=10, total=dict(down=0, up=up)))
        g.api.side_effect = replies
        g.query.side_effect = queries
        with patch('time.sleep'):
            saved = minor['sample'](g, True)
        self.assertEqual(saved, dict(first=12, last=22, covered=10, total=dict(down=0, up=6)))
        self.assertEqual(g.shell.call_count, 2)
        self.assertIn('ping -I eth1', g.shell.call_args.args[0])

    def test_legacy_stream(self):
        # Two declared files in one directory. The second can reach the
        # decompression limit without materializing its contents in memory.
        adb = bytearray(168)

        def words(offset, *values):
            for v in values:
                adb[offset:offset+4] = v.to_bytes(4, 'little')
                offset += 4

        words(4, 0xe0000008)
        words(8, 3, 0xe0000018, 0xe0000064)
        words(24, 6)
        for field, offset, text in [(1, 52, b'luci-app-wrtflow'), (2, 76, b'1.1.0-r3'), (5, 88, b'x86_64')]:
            words(24+4*field, 0x80000000 + offset)
            adb[offset:offset+1+len(text)] = bytes([len(text)]) + text
        words(100, 2, 0xe000006c)
        words(108, 4, 0, 0, 0xe000007c)
        words(124, 3, 0xe0000088, 0xe0000098)
        header_size = 8 + 4 + len(adb) + 4 + 16

        def package(size, *, missing=False, index=2, extra=0, padding=0):
            words(136, 4, 0, 0, 0x10000004 + padding)
            first = (0x80000010 + padding).to_bytes(4, 'little') + bytes.fromhex(
                '01000000 01000000 00000000') + bytes(padding)
            words(152, 4, 0, 0, 0x10000000 + size - 12 + extra)
            header = b'ADB.pckg' + (172).to_bytes(4, 'little') + adb + bytes(4) + first
            stream = zlib.compressobj(wbits=-15)
            data = bytearray(b'ADBd' + stream.compress(header))
            if not missing:
                block = (0x80000000 + size).to_bytes(4, 'little')
                data.extend(stream.compress(block + (1).to_bytes(4, 'little') + index.to_bytes(4, 'little')))
                for start in range(12, size, 65536):
                    data.extend(stream.compress(bytes(min(65536, size - start))))
            return bytes(data) + stream.flush()

        identity = minor['inputs']['package_identity']
        valid = package(131072)
        self.assertTrue(identity(valid, 'x86_64', minor['V1']))
        # Split the second data header after its first eight bytes.
        padding = 65536 - 8 - header_size
        self.assertTrue(identity(package(131072, padding=padding), 'x86_64', minor['V1']))
        self.assertFalse(identity(package(131072, padding=padding, index=3), 'x86_64', minor['V1']))
        # Published v1 and newer builders encode array references differently.
        words(16, 0xd0000064)
        words(120, 0xd000007c)
        self.assertTrue(identity(package(131072), 'x86_64', minor['V1']))
        capacity = (32 << 20) - header_size
        self.assertTrue(identity(package(capacity), 'x86_64', minor['V1']))
        for bad in (valid[:-1], valid + b'!', valid + valid[4:], package(capacity + 8),
                    package(131072, missing=True), package(131072, index=1), package(131072, extra=1)):
            with self.subTest(length=len(bad)):
                self.assertFalse(identity(bad, 'x86_64', minor['V1']))

    def test_digests_and_media(self):
        for previous in PREVIOUS:
            for arch in ('aarch64_generic', 'x86_64'):
                with self.subTest(previous=previous, arch=arch):
                    self.digests_and_media(previous, arch)

    def digests_and_media(self, previous, arch):
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            for folder in ('dist', 'build', '.work/checks'):
                (root / folder).mkdir(parents=True)
            args = SimpleNamespace(arch=arch, previous_version=previous,
                                   previous=root/minor['MEDIA'][previous], legacy=root/'old.apk',
                                   current=root/'new.apk')
            inputs = minor['inputs']
            names = [f'dist/luci-app-wrtflow-{CURRENT}.{a}.apk' for a in inputs['RELEASE']]
            names.append('build/wrtflow')
            for name in names:
                (root/name).write_bytes(name.encode())
            manifest = root/'.work/checks/current.sha256'
            manifest.write_text(''.join(f"{inputs['digest'](root/n)}  {n}\n" for n in names))
            args.current.write_bytes((root/f'dist/luci-app-wrtflow-{CURRENT}.{arch}.apk').read_bytes())
            args.previous.write_bytes(previous.encode())
            args.legacy.write_bytes(b'legacy')
            args.legacy.with_suffix('.apk.sha256').write_text(inputs['digest'](args.legacy)+'  old.apk\n')
            args.previous.with_suffix('.apk.sha256').write_text(
                inputs['digest'](args.previous) + '  ' + args.previous.name + '\n')
            with patch.dict(inputs, ROOT=root, package_identity=lambda *_: True), self.assertRaisesRegex(
                    SystemExit, 'Unverified ' + previous):
                minor['packages'](args)
            with patch.dict(inputs, ROOT=root, package_identity=lambda *_: True), patch.dict(
                    minor['RELEASES'][previous], {args.arch: inputs['digest'](args.previous)}):
                expected = minor['packages'](args)
                for path in (args.previous, args.current, args.legacy, manifest, root/'build/wrtflow'):
                    saved = path.read_bytes()
                    path.write_bytes(saved+b'!')
                    with self.subTest(changed=path.name), self.assertRaises(SystemExit):
                        minor['packages'](args)
                    path.write_bytes(saved)
            media = root/'inputs.tar'
            for corrupt in (None, *expected):
                with tarfile.open(media, 'w') as out:
                    for version in expected:
                        name = minor['MEDIA'][version]
                        out.add(manifest if version == corrupt else root/name, arcname=name)
                if corrupt is None:
                    minor['verify_media'](media, expected)
                else:
                    with self.assertRaises(SystemExit):
                        minor['verify_media'](media, expected)
            for version in expected:
                g = Mock(expected=expected)
                g.shell.return_value = '0'*64 + '  /tmp/' + minor['MEDIA'][version]
                with self.assertRaises(AssertionError):
                    minor['verify_guest'](g, version)

    def test_replacement(self):
        for version in PREVIOUS + [CURRENT]:
            for arch in ('aarch64_generic', 'x86_64'):
                g = Mock(arch=arch)
                g.running.side_effect = [11, 12]
                g.expected = {version: 'a'*64}
                g.shell.side_effect = ['a'*64 + '  /tmp/' + minor['MEDIA'][version],
                                       '', f'luci-app-wrtflow-{version} {arch}', '']
                self.assertEqual(minor['replace'](g, version, 11), 12)
                self.assertIn('--no-network', g.shell.call_args_list[1].args[0])
                g.shell.assert_called_with('test ! -e /proc/11')
        for package, pid in [('2.0.0-r1 x86_64', 12), (CURRENT + ' aarch64_generic', 12),
                             (CURRENT + ' x86_64', 11)]:
            g = Mock(arch='x86_64')
            g.running.side_effect = [11, pid]
            g.expected = {CURRENT: 'a'*64}
            g.shell.side_effect = ['a'*64 + '  /tmp/new.apk', '', 'luci-app-wrtflow-' + package, '']
            with self.assertRaises(AssertionError):
                minor['replace'](g, CURRENT, 11)


if __name__ == '__main__':
    unittest.main()
