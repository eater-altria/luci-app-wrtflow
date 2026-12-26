"""Reject syntactically valid but incorrect network observations."""
from pathlib import Path
import runpy
import unittest
from unittest.mock import Mock, patch

n = runpy.run_path(str(Path(__file__).with_name('router-network.py')))


def report(last, wan, client, coverage):
    values = {'i:eth2': (0, 0), 'i:eth3.44': (3480, 3480) if last else (0, 0)}
    if client:
        values[n['CLIENT']] = client
    return {'from': 1, 'last': last, 'clientSeconds': 5, 'covered': coverage,
            'total': dict(down=wan, up=wan),
            'rows': [dict(key=k, down=d, up=u) for k, (d, u) in values.items()]}


class Controls(unittest.TestCase):
    def test_both_wans_need_delivered_bytes(self):
        for coverage in (1, 5):
            with self.assertRaises(RuntimeError):
                n['check_wan'](dict(covered=coverage, clientSeconds=coverage),
                               {'i:eth2': (1, 1), 'i:eth3.44': (1, 1)}, (2, 2))

    def test_rebuild_and_recovery(self):
        base = report(0, 0, None, 0)
        expected = {n['CLIENT']: (2770, 780)}
        base['clientSeconds'] = 0
        for wan, client, coverage in [(0, (2770, 780), 5), (3480, None, 5), (3480, (2770, 780), 0)]:
            with self.assertRaises((KeyError, RuntimeError)):
                n['verify_delta'](base, report(5, wan, client, coverage), expected, (3480, 3480))

    def test_short_pause(self):
        fn = n['check_pause']
        base = report(0, 0, (1, 1), 0)
        with patch.dict(fn.__globals__, history=Mock(side_effect=[base, dict(base, clientSeconds=0)]),
                        number=Mock(side_effect=[100, 120]), time=Mock()):
            with self.assertRaisesRegex(RuntimeError, 'unexpected coverage'):
                fn({'router': Mock(), 'client': Mock()})

    def test_carrier_requires_one_transition_and_one_open_alarm(self):
        fn = n['check_redial']
        transitions = [dict(name='wan2', kind='wan.' + kind) for kind in ('down', 'up', 'redial')]
        event = dict(id='redial', kind='open', key='wan')
        for changes, count, events in [(transitions[1:], 2, [event]),
                                       (transitions + transitions[-1:], 3, [event]),
                                       (transitions, 2, [event, event]),
                                       (transitions, 2, [])]:
            api = Mock(side_effect=[dict(changes=changes),
                                    dict(active=1, states={'redial': dict(active=True)}),
                                    dict(alerts=events), dict(signals={'quality.redials': count})])
            with patch.dict(fn.__globals__, api=api), self.assertRaises(RuntimeError):
                fn(Mock(), [], 2)

    def test_tcp_edge(self):
        fn = n['check_tcp']
        def snap(router, packets):
            packets.update(d3=0, u3=0)
            if not router.called:
                router()
                return {}
            packets.update(d3=8, u3=7)
            suffix = '/02:04:00:00:02:02/10.22.0.2'
            return {'d3': 552, 'u3': 8564, 'up4'+suffix: 8564, 'down4'+suffix: 99999999}
        sender = Mock()
        sender.command.return_value = 'TCP reply 8192'
        with patch.dict(fn.__globals__, history=Mock(), snapshot=snap, time=Mock()):
            with self.assertRaisesRegex(RuntimeError, 'packet count'):
                fn({'router': Mock(), 'upstream': sender})


if __name__ == '__main__':
    unittest.main()
