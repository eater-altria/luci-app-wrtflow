"""Host-only controls for J50. No QEMU, sockets or firmware required."""
from copy import deepcopy
from pathlib import Path
import runpy
import unittest

suite = runpy.run_path(str(Path(__file__).with_name('router-reconcile.py')))
verify = suite['verify_extension']


def sample():
    # J49 mixed traffic, offload on. Two of 128 direct packets hit forward.
    values = dict(rawWAN=(139320, 59904), rawDevices=(177280, 49920),
                  router=(138240, 39936), reference=(207360, 59904),
                  clients=(172800, 49920), local=(103680, 29952),
                  rawDifference=(-176200, -29952), difference=(0, 0))
    raw = [dict(**{'from': 10, 'to': 15}, seconds=5, down=-176200, up=-29952),
           dict(**{'from': 15, 'to': 20}, seconds=5, down=0, up=0)]
    ip = [dict(b, down=0, up=0) for b in raw]
    rec = {k: dict(down=d, up=u) for k, (d, u) in values.items()}
    return dict(history=raw, reconciliation=dict(rec, seconds=10, history=ip)), values


class Reconcile(unittest.TestCase):
    def test_mixed(self):
        diag, values = sample()
        verify(diag, 10, 20, values)

    def test_full_mixed_path(self):
        diag, _ = sample()

        def meter(down, up):
            return dict(down=down, up=up, seconds=10)

        wan = meter(139320, 59904)
        carrier = meter(215808, 68352)
        client = meter(177280, 49920)
        router = meter(138240, 39936)
        link = dict(name='wan', device='pppoe-wan', protocol='pppoe', known=True, up=True,
                    carrier='eth1', counterDevice='pppoe-wan')
        diag.update(telemetry=dict(softwareOffload=True, partial=True, rules=True, wans=[link]),
                    issues=[dict(code='offload')], hardwareOffload=False,
                    pppoe=[dict(name='wan', logical='pppoe-wan', carrier='eth1', source='logical',
                                session=wan, underlay=carrier)],
                    commonWAN=wan, difference=dict(meter(-176200, -29952), **{'from': 10, 'to': 20}),
                    meters=dict(devices=client, router=router, ipv4=client, wan=wan))
        rows = {'i:pppoe-wan': wan, 'i:eth1': carrier, 'router': router, 'd:02:04:00:00:01:02': client}
        rep = {'from': 10, 'to': 20, 'total': wan, 'covered': 10,
               'rows': [dict(row, key=name) for name, row in rows.items()]}
        audit = dict(fromwan=(384, 210432), towan=(384, 68352), tolan=(320, 177280),
                     fromlan=(320, 49920), overlapdn=(192, 103680), overlapup=(192, 29952),
                     lanout=(192, 103680), lanin=(192, 29952), wanin=(256, 138240),
                     wanout=(256, 39936), auditforward=(2, 312))
        check = suite['verify']
        check(rep, diag, audit, True, 'logical', 128, 192, 64)
        for key, (packets, volume) in audit.items():
            for value in [(packets+1, volume), (packets, volume+1)]:
                with self.subTest(key=key, value=value), self.assertRaises(RuntimeError):
                    check(rep, diag, {**audit, key: value}, True, 'logical', 128, 192, 64)

    def test_missing(self):
        diag, values = sample()
        del diag['reconciliation']
        with self.assertRaisesRegex(RuntimeError, 'missing reconciliation'):
            verify(diag, 10, 20, values)

    def test_directional_errors(self):
        diag, values = sample()
        for name in values:
            for side in ('down', 'up'):
                for error in (-123, 123):
                    bad = deepcopy(diag)
                    bad['reconciliation'][name][side] += error
                    with self.subTest(name=name, side=side, error=error), self.assertRaises(RuntimeError):
                        verify(bad, 10, 20, values)

    def test_cancelled_errors(self):
        diag, values = sample()
        for name in ('clients', 'local'):
            diag['reconciliation'][name]['up'] += 1
        with self.assertRaises(RuntimeError):
            verify(diag, 10, 20, values)

    def test_history(self):
        diag, values = sample()
        for key in ('from', 'to', 'seconds', 'down', 'up'):
            bad = deepcopy(diag)
            bad['reconciliation']['history'][0][key] += 1
            with self.subTest(key=key), self.assertRaises(RuntimeError):
                verify(bad, 10, 20, values)
        for key, val in [('seconds', 0), ('history', [])]:
            bad = deepcopy(diag)
            bad['reconciliation'][key] = val
            with self.assertRaises(RuntimeError):
                verify(bad, 10, 20, values)


if __name__ == '__main__':
    unittest.main()
