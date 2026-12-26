"""Negative controls for the transport assertions, no guest required."""
from copy import deepcopy
from pathlib import Path
import runpy
import unittest
from unittest.mock import Mock

t = runpy.run_path(str(Path(__file__).with_name('router-transport.py')))


class Controls(unittest.TestCase):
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
            data['lines'].append(dict(key=key, points=[[100, 3700, down, 7200, 3600]]))
            if i:
                data['devices'].append(dict(key=key, name=names[i-1], covered=3600,
                                            sharePct=100*(down+7200)/62700,
                                            bytes=dict(down=down, up=7200)))
        self.assertEqual(t['validate'](data, 'analytics.report', 6, args), 6)
        for swap in (False, True):
            wrong = deepcopy(data)
            first, second = wrong['devices'][:2]
            if swap:
                first['sharePct'], second['sharePct'] = second['sharePct'], first['sharePct']
            else:
                first['sharePct'] = 100
            with self.subTest(swap=swap), self.assertRaisesRegex(ValueError, 'share'):
                t['validate'](wrong, 'analytics.report', 6, args)
        removed = data['lines'].pop()
        with self.assertRaisesRegex(ValueError, 'selected lines'):
            t['validate'](data, 'analytics.report', 6, args)
        removed['points'] = data['lines'][-1]['points']
        data['lines'].append(removed)
        with self.assertRaisesRegex(ValueError, 'curve'):
            t['validate'](data, 'analytics.report', 6, args)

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
        rows = 'rpcd 3 7000\nrpcd 4 4000\nubusd 5 600\nuhttpd 6 1500\nMemAvailable: 9000'
        guest.shell.return_value = rows
        with self.assertRaises(RuntimeError):
            t['memory'](guest)
        all_rows = 'preview 7 24000\n' + rows
        guest.shell.return_value = all_rows
        initial = t['memory'](guest)
        self.assertEqual(initial[0]['rpcd'], {3: 7000, 4: 4000})
        for after, samples, oom in [(all_rows, '7 20', ''), (all_rows, '7 8000', 'oom-kill'),
                                    (all_rows.replace('preview 7', 'preview 8'), '7 8000', '')]:
            guest.shell.side_effect = [after, samples, oom]
            with self.assertRaises(RuntimeError):
                t['check_memory'](guest, 'unused', 128, 500, 24, initial)


if __name__ == '__main__':
    unittest.main()
