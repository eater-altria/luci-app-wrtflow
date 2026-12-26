"""Negative controls for the transport assertions, no guest required."""
from copy import deepcopy
from pathlib import Path
import runpy
import subprocess
import tempfile
import unittest
from unittest.mock import Mock, patch

t = runpy.run_path(str(Path(__file__).with_name('router-transport.py')))


class Controls(unittest.TestCase):
    def test_transport_snapshot(self):
        guest = Mock()
        t['start'](guest, 500, 52)
        commands = [call.args[0] for call in guest.shell.call_args_list]
        self.assertTrue(any('^TestTransportSnapshot$' in cmd for cmd in commands))
        self.assertFalse(any('TestBrowserFixture' in cmd for cmd in commands))
        guest.shell.side_effect = ['1788481234', '1788481239']
        t['verify_snapshot'](guest, 1788481234)
        with self.assertRaisesRegex(ValueError, 'snapshot moved'):
            t['verify_snapshot'](guest, 1788481234)

    def test_package_options(self):
        revision = (t['ROOT'] / 'package/VERSION').read_text().strip()
        for workload in (False, True):
            defaults = t['options'](workload, [])
            self.assertEqual(defaults.current, t['ROOT'] / f'dist/luci-app-wrtflow-{revision}.aarch64_generic.apk')
            self.assertEqual(defaults.ram, 256)
            self.assertFalse(defaults.inject)
            explicit = t['options'](workload, ['--current', 'local.apk', '--ram', '256', '--inject'])
            self.assertEqual(explicit.current, Path('local.apk'))
            self.assertEqual(explicit.ram, 256)
            self.assertTrue(explicit.inject)

    def test_keys_alone_are_not_a_report(self):
        rows = [{'key': f'd:02:20:26:00:{i//256:02x}:{i%256:02x}'} for i in range(500)]
        for method in ('history.dashboard', 'devices.list', 'analytics.report'):
            field = 'rows' if method == 'history.dashboard' else 'devices'
            with self.subTest(method=method), self.assertRaises((KeyError, ValueError)):
                t['validate']({field: rows}, method, 500, {})

    def test_curve_totals_and_coverage(self):
        for points in ([], [[0, 3600, 1, 2, 0]], [[0, 3600, 1, 3, 3600]],
                       [[0, 1800, 1, 1, 1800], [1700, 3600, 0, 1, 1800]]):
            with self.assertRaises(ValueError):
                t['curve'](points, 0, 3600, (1, 2), 3600)

    def test_selected_devices_require_independent_curves(self):
        args = {'from': 100, 'to': 3700, 'zone': 'UTC',
                'keys': [f'd:02:20:26:00:00:{i:02x}' for i in range(6)]}
        data = {'zone': 'UTC', 'devices': [], 'lines': [],
                'current': dict(args, bytes=dict(down=3600, up=7200), covered=3600,
                                average=dict(down=1, up=2))}
        names = ['家庭存储', '书房电脑', '客厅电视', '游戏主机', '平板电脑', '影音服务器']
        for i, key in enumerate(['wan', *args['keys']]):
            down = 3600 - i * 100
            data['lines'].append(dict(key=key, name=names[i-1] if i else 'WAN', points=[[100, 3700, down, 7200, 3600]]))
            if i:
                data['devices'].append(dict(key=key, name=names[i-1], covered=3600,
                                            sharePct=100*(down+7200)/62700,
                                            bytes=dict(down=down, up=7200)))
        history = {key: (100, 3700, 3500-100*i, 7200) for i, key in enumerate(args['keys'])}
        self.assertEqual(t['validate'](data, 'analytics.report', 6, args, history), 6)
        renamed = deepcopy(data)
        a, b = renamed['lines'][1:3]
        a['name'], b['name'] = b['name'], a['name']
        with self.assertRaisesRegex(ValueError, 'curve name'):
            t['validate'](renamed, 'analytics.report', 6, args, history)
        swapped = deepcopy(data)
        a, b = swapped['devices'][:2]
        for field in ('bytes', 'covered', 'sharePct'):
            a[field], b[field] = b[field], a[field]
        a, b = swapped['lines'][1:3]
        a['points'], b['points'] = b['points'], a['points']
        with self.assertRaisesRegex(ValueError, 'dashboard device mismatch'):
            t['validate'](swapped, 'analytics.report', 6, args, history)
        with self.assertRaisesRegex(ValueError, 'missing dashboard'):
            t['validate'](data, 'analytics.report', 6, args)

        # The seventh measured device has bytes but no selected curve.
        partial = deepcopy(data)
        extra = 'd:02:20:26:00:00:06'
        partial['devices'].append(dict(key=extra, name='智能音箱', covered=3600,
                                       bytes=dict(down=2900, up=7200)))
        reference = {**history, extra: (100, 3700, 2900, 7200)}
        for i, row in enumerate(partial['devices']):
            row['sharePct'] = 100*(10700-100*i)/72800
        self.assertEqual(t['validate'](partial, 'analytics.report', 7, args, reference), 7)
        empty = dict(partial, lines=partial['lines'][:1])
        self.assertEqual(t['validate'](empty, 'analytics.report', 7, dict(args, keys=[]), reference), 7)
        partial['devices'][0]['sharePct'] = 100*10700/62700
        with self.assertRaisesRegex(ValueError, 'share'):
            t['validate'](partial, 'analytics.report', 7, args, reference)
        for swap in (False, True):
            wrong = deepcopy(data)
            first, second = wrong['devices'][:2]
            if swap:
                first['sharePct'], second['sharePct'] = second['sharePct'], first['sharePct']
            else:
                first['sharePct'] = 100
            with self.subTest(swap=swap), self.assertRaisesRegex(ValueError, 'share'):
                t['validate'](wrong, 'analytics.report', 6, args, history)
        removed = data['lines'].pop()
        with self.assertRaisesRegex(ValueError, 'selected lines'):
            t['validate'](data, 'analytics.report', 6, args, history)
        removed['points'] = data['lines'][-1]['points']
        data['lines'].append(removed)
        with self.assertRaisesRegex(ValueError, 'curve'):
            t['validate'](data, 'analytics.report', 6, args, history)

    def test_ubus_cursor(self):
        for cursor in (False, 0, [], {}, 'z'*48, 'A'*48, 'a'*47, 'a'*49, 'a'*47+'\n'):
            guest = Mock()
            guest.rpc.side_effect = [[0, dict(response='1', next=cursor)], [0, dict(response='2')]]
            with self.subTest(cursor=cursor):
                with self.assertRaises(ValueError):
                    t['receive'](guest, '/ubus/', {}, {})
                guest.rpc.assert_called_once()
        for last in ({}, {'next': None}, {'next': ''}):
            guest = Mock()
            cursor = '0a9f'*12
            guest.rpc.side_effect = [[0, dict(response='1', next=cursor)], [0, dict(response='2', **last)]]
            self.assertEqual(t['receive'](guest, '/ubus/', {}, {}), b'12')
            guest.rpc.assert_called_with('wrtflow', 'read', {'cursor': cursor})

    def test_device_names(self):
        names = ['家庭存储', '书房电脑', '客厅电视', '游戏主机', '平板电脑', '影音服务器',
                 '智能音箱', '楼上接入点', '工作手机', '打印机', '书房的超长设备名称－' + 'LongDevice'*6,
                 '家庭终端 012']
        rows = []
        for i, name in enumerate(names):
            key = f'd:02:20:26:00:00:{i:02x}'
            rows.append(dict(name=name, key=key, members=[key], fresh=True, state='online',
                             first=1, last=6, online=5, known=5, profile=dict(pinned=i == 0),
                             group='影音', addresses=[dict(key=key, ip=ip) for ip in
                                                   (f'192.0.2.{2+i}', f'2001:db8::{1+i:x}')]))
        self.assertEqual(t['validate']({'devices': rows[::-1]}, 'devices.list', 12, {}), 12)
        for index, name in [(0, '?'), (10, names[10][:-1]), (11, '家庭终端 013'), (1, names[0])]:
            wrong = deepcopy(rows)
            wrong[index]['name'] = name
            if index == 1:
                wrong[0]['name'] = names[1]
            with self.subTest(index=index), self.assertRaisesRegex(ValueError, 'name'):
                t['validate']({'devices': wrong}, 'devices.list', 12, {})

    def test_first_and_fresh(self):
        key = 'd:02:20:26:00:00:00'
        epoch = 1788481234
        row = dict(key=key, name='家庭存储', members=[key], state='online',
                   last=epoch, online=5, known=5, profile=dict(pinned=True), group='影音',
                   addresses=[dict(key=key, ip=ip) for ip in ('192.0.2.2', '2001:db8::1')])

        def check(anchor=None):
            return t['validate']({'devices': [row]}, 'devices.list', 1, {}, epoch=anchor)

        for age, fresh in [(86399, True), (86400, False), (3013200, False)]:
            with self.subTest(age=age):
                row.update(first=epoch-age, fresh=fresh)
                self.assertEqual(check(), 1)
                row['fresh'] = not fresh
                with self.assertRaisesRegex(ValueError, 'fresh'):
                    check()
        row.update(first=epoch-3013200, last=epoch+5, fresh=False)
        self.assertEqual(check(epoch), 1)
        for age in (3600, 3013201, 35*86400):
            row.update(first=epoch-age, fresh=age < 86400)
            with self.assertRaisesRegex(ValueError, 'first'):
                check(epoch)

    def test_ubus_byte_limits(self):
        def read(blocks):
            guest = Mock()
            guest.rpc.side_effect = [[0, dict(response=block, next='a'*48 if i+1 < len(blocks) else '')]
                                     for i, block in enumerate(blocks)]
            return t['receive'](guest, '/ubus/', {}, {})

        full = '🌐' * (320*1024//4)
        tail = 'x' * (128*1024)
        self.assertEqual(read([full]), full.encode())
        self.assertEqual(read([full]*6 + [tail]), (full*6 + tail).encode())
        for blocks in ([full+'x'], ['x', full+'x'], [full]*6 + [tail+'x'], ['x']*8, ['']):
            with self.subTest(lengths=[len(b.encode()) for b in blocks]), self.assertRaises(ValueError):
                read(blocks)

    def test_memory_evidence(self):
        guest = Mock()
        rows = ('rpcd 3 7000 5000 2 121 121\nrpcd 4 4000 3900 1 122 122\n'
                'ubusd 5 600 500 1 130 130\nuhttpd 6 1500 1200 2 133 133\nMemAvailable: 9000')
        guest.shell.return_value = rows
        with self.assertRaises(RuntimeError):
            t['memory'](guest)
        all_rows = 'preview 7 24000 23000 6 145 145\n' + rows
        guest.shell.return_value = all_rows
        initial = t['memory'](guest)
        self.assertEqual(initial[0]['rpcd'], {3: 7000, 4: 4000})
        for after, samples, oom in [(all_rows, '7 20', ''), (all_rows, '7 8000', 'oom-kill'),
                                    (all_rows.replace('preview 7', 'preview 8'), '7 8000', '')]:
            guest.shell.side_effect = [after, samples, oom]
            with self.assertRaises(RuntimeError):
                t['check_memory'](guest, 'unused', 128, 500, 24, initial)

    def test_peak_diagnostics(self):
        guest = Mock()
        preview = 'preview 7 24000 23000 6 145 145'
        rows = (preview + '\nrpcd 3 7000 5000 1 10 10\nubusd 5 600 500 1 11 11\n'
                'uhttpd 6 1500 1200 1 12 12\nMemAvailable: 9000')
        guest.shell.return_value = rows
        initial = t['memory'](guest)
        with patch.dict(t['check_memory'].__globals__, emit=Mock()) as scope:
            guest.shell.side_effect = [rows.replace('23000 6', '22222 5'), '7 8000', '']
            t['check_memory'](guest, 'unused', 256, 500, 52, initial)
            for changed in ('preview 8 24000 23000 6 145 145',
                            'preview 7 23972 23000 6 146 146'):
                guest.shell.side_effect = [rows.replace(preview, changed), '7 8000', '']
                with self.assertRaisesRegex(RuntimeError, 'identity'):
                    t['check_memory'](guest, 'unused', 256, 500, 52, initial)
                self.assertFalse(scope['emit'].call_args.kwargs['hwmRegression'])
            guest.shell.side_effect = [rows.replace('24000', '23999'), rows, '7 8000', '']
            with self.assertRaisesRegex(RuntimeError, 'VmHWM'):
                t['check_memory'](guest, 'unused', 256, 500, 52, initial)
            self.assertEqual(scope['emit'].call_args.kwargs['hwmRegression']['preview'][7], 1)
            for diagnostic in (rows, RuntimeError('unavailable'), ''):
                guest.shell.side_effect = [rows.replace('24000 23000 6', '23972 22000 5'),
                                           diagnostic, '7 8000', '']
                with self.assertRaisesRegex(RuntimeError, 'VmHWM'):
                    t['check_memory'](guest, 'unused', 256, 500, 52, initial)
                report = scope['emit'].call_args.kwargs
                original = scope['emit'].call_args_list[-2].kwargs
                self.assertEqual(original['phase'], 'beforeDiagnostic')
                self.assertEqual(original['processAfter'], report['processAfter'])
                self.assertFalse(report['identityChanged'])
                self.assertEqual(report['hwmRegression']['preview'][7], 28)
                self.assertEqual(report['processBefore']['preview'][7]['vmHWMKiB'], 24000)
                self.assertEqual(report['processAfter']['preview'][7], dict(
                    starttime=145, threads=5, vmRSSKiB=22000, vmHWMKiB=23972))
                if diagnostic == rows:
                    self.assertEqual(report['diagnostic']['processes']['preview'][7]['vmHWMKiB'], 24000)
                else:
                    self.assertIn('error', report['diagnostic'])
        for missing in range(6):
            fields = preview.split()
            del fields[missing + 1]
            guest.shell.side_effect = [rows.replace(preview, ' '.join(fields))]
            with self.subTest(missing=missing), self.assertRaises(RuntimeError):
                t['memory'](guest)
        for bad in ('24000 23000 6 145', '24000 23000 6 145 146', '0 23000 6 145 145',
                    '24000 0 6 145 145', '24000 23000 0 145 145', '24000 ? 6 145 145'):
            guest.shell.side_effect = [rows.replace(preview, 'preview 7 ' + bad)]
            with self.subTest(bad=bad), self.assertRaises(RuntimeError):
                t['memory'](guest)

    def test_memory_command(self):
        guest = Mock()
        def shell(command):
            console = Mock()
            console.until.return_value = 'abcdef123456+\nabcdef123456=0\n'
            with patch('secrets.token_hex', return_value='abcdef123456'):
                t['life']['Guest'].shell(console, command)
            self.assertLess(len(console.send.call_args.args[0].encode()) + 1, 512)
            with tempfile.TemporaryDirectory() as root:
                proc = Path(root, '7')
                proc.mkdir()
                (proc / 'stat').write_text('7 (worker ) name) S ' + '0 '*18 + '123456789 42 0\n')
                (proc / 'status').write_text('VmHWM: 24000 kB\nVmRSS: 22000 kB\nThreads: 6\n')
                Path(root, 'meminfo').write_text('MemAvailable: 9000 kB\n')
                return subprocess.check_output(['sh', '-c', 'pidof() { echo 7; }; ' +
                                                command.replace('/proc/', root + '/')], text=True)
        guest.shell.side_effect = shell
        peaks, free, processes = t['memory'](guest)
        self.assertEqual((peaks['preview'][7], free), (24000, 9000))
        self.assertEqual(processes['preview'][7], dict(starttime=123456789, threads=6,
                                                      vmRSSKiB=22000, vmHWMKiB=24000))


if __name__ == '__main__':
    unittest.main()
