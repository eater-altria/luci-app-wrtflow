"""Offline controls for the minor upgrade. No guest or firmware required."""
from pathlib import Path
import runpy
import unittest
from unittest.mock import Mock, patch

minor = runpy.run_path(str(Path(__file__).with_name('router-minor.py')))


class Minor(unittest.TestCase):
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

    def test_online_chain(self):
        g = Mock()
        g.install.return_value = 10
        g.json.return_value = dict(first=10, last=20, covered=10, total={'down': 1, 'up': 0})
        g.effective.return_value = '/usr/lib/wrtflow/.wrtflow-v2/wrtflow'
        g.shell.return_value = 'h-original'
        g.running.side_effect = [11, 12, 13]
        windows = []

        def query(start, end):
            if end == 20 + len(windows)*10 + 10:
                windows.append((start, end))
            return dict(covered=end-start, total={'down': start//10, 'up': 0})

        def api(method, *args):
            if method == 'devices.list':
                return {'devices': [{'key': 'd:'+minor['MAC'], 'profile': minor['PROFILE']}]}
            if method == 'system.status':
                return dict(last=30+10*len(windows), profile='lite')
            if method == 'traffic.diagnostics':
                wan = dict(seconds=10, down=2+len(windows), up=0)
                data = dict(difference=dict(seconds=10), meters={'wan': wan})
                if len(windows) == 1:
                    data['commonWAN'] = wan
                return data

        g.api.side_effect = api
        g.query.side_effect = query
        g.shell.side_effect = lambda cmd: str(20+10*len(windows)) if cmd == 'date +%s' else 'h-original'
        swap = Mock(side_effect=[11, 12, 13])
        with patch.dict(minor['exercise'].__globals__, replace=swap):
            minor['exercise'](g)
        self.assertEqual([c.args[1:] for c in swap.call_args_list],
                         [('2.0.0-r1', 10), ('2.0.0-r2', 11), ('2.0.0-r1', 12)])
        self.assertEqual([c.args for c in g.query.call_args_list],
                         [(20, 30), (10, 20), (30, 40), (10, 20), (20, 30),
                          (40, 50), (10, 20), (20, 30), (30, 40)])
        g.uninstall.assert_not_called()

    def test_replacement(self):
        for version in ('2.0.0-r1', '2.0.0-r2'):
            for arch in ('aarch64_generic', 'x86_64'):
                g = Mock(arch=arch)
                g.running.side_effect = [11, 12]
                g.shell.side_effect = ['', f'luci-app-wrtflow-{version} {arch}', '']
                self.assertEqual(minor['replace'](g, version, 11), 12)
                self.assertIn('--no-network', g.shell.call_args_list[0].args[0])
                g.shell.assert_called_with('test ! -e /proc/11')
        for package, pid in [('2.0.0-r1 x86_64', 12), ('2.0.0-r2 aarch64_generic', 12),
                             ('2.0.0-r2 x86_64', 11)]:
            g = Mock(arch='x86_64')
            g.running.side_effect = [11, pid]
            g.shell.side_effect = ['', 'luci-app-wrtflow-' + package, '']
            with self.assertRaises(AssertionError):
                minor['replace'](g, '2.0.0-r2', 11)


if __name__ == '__main__':
    unittest.main()
