"""Host controls for J46. No packet I/O or guest processes."""
from pathlib import Path
import runpy
import unittest

j = runpy.run_path(str(Path(__file__).with_name('router-pppoe.py')))
verify, mapping = j['verify'], j['mapping']
count = j['PACKETS']


def sample(software=True, source='logical', delta=131072):
    down, up = j['MINIMUM']
    ppp, phy = j['PPP'], j['PHY']
    physical = dict(down=down+20*count, up=up+20*count)
    logical = dict(down=physical['down']-delta, up=up)
    wan = dict(name='wan', protocol='pppoe', device=ppp, carrier=phy, known=True, up=True,
               counterDevice=phy if source == 'carrier' else ppp)
    report = {'from': 100, 'to': 110, 'covered': 10,
              'rows': [dict(key='i:'+ppp, **logical), dict(key='i:'+phy, **physical)],
              'total': (logical if source == 'logical' else physical).copy()}
    diag = dict(hardwareOffload=False, issues=[dict(code='offload')] if software else [],
                telemetry=dict(softwareOffload=software, partial=software, rules=True, wans=[wan]),
                pppoe=[dict(name='wan', logical=ppp, carrier=phy, source=source,
                            session=dict(seconds=10, **logical), underlay=dict(seconds=10, **physical))])
    if delta >= 131072:
        diag['issues'].append(dict(code='pppoe_gap'))
    return report, diag


class Controls(unittest.TestCase):
    def test_control(self):
        r, d = sample(False, delta=20*count)
        verify(r, d, False, 'logical', count)
        with self.assertRaises(RuntimeError):
            verify(r, d, False, 'logical', count-1)

    def test_gap(self):
        for delta in [131071, 131072]:
            r, d = sample(delta=delta)
            verify(r, d, True, 'logical', 12)
            d['issues'].append(dict(code='pppoe_gap'))
            with self.assertRaises(RuntimeError):
                verify(r, d, True, 'logical', 12)

    def test_selection(self):
        for source in ['logical', 'carrier']:
            r, d = sample(source=source)
            verify(r, d, True, source, 12)
            for hits in [0, count]:
                with self.assertRaises(RuntimeError):
                    verify(r, d, True, source, hits)
            for bad in [r['total'], r['rows'][0], r['rows'][1], d['pppoe'][0]['session']]:
                bad['up'] += 1
                with self.assertRaises(RuntimeError):
                    verify(r, d, True, source, 12)
                bad['up'] -= 1
            d['pppoe'][0]['underlay']['seconds'] = 0
            with self.assertRaises(RuntimeError):
                verify(r, d, True, source, 12)

    def test_conflict(self):
        _, d = sample(source='unavailable')
        d['issues'].append(dict(code='pppoe_conflict'))
        with self.assertRaises(RuntimeError):
            mapping(d, True, 'unavailable')
        del d['telemetry']['wans'][0]['counterDevice']
        mapping(d, True, 'unavailable')

    def test_isolation(self):
        n = j['J04']
        self.assertEqual(n['Guest'].__init__.__globals__['nodes'],
                         dict(router=[1, 2], client=[1], upstream=[2]))


if __name__ == '__main__':
    unittest.main()
