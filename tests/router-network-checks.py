"""Reject syntactically valid but incorrect network observations."""
from copy import deepcopy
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

        full = dict(covered=5, clientSeconds=5)
        rows = {'i:eth2': (7060, 7060), 'i:eth3.44': (6180, 4260)}
        wan = (13240, 11320)
        n['check_wan'](full, rows, wan)
        for field in full:
            with self.subTest(field=field), self.assertRaisesRegex(RuntimeError, 'no coverage'):
                n['check_wan']({**full, field: 4}, rows, wan)
        for key in rows:
            for direction in (0, 1):
                changed = deepcopy(rows)
                values = list(rows[key])
                values[direction] -= 1
                changed[key] = tuple(values)
                total = tuple(map(sum, zip(*changed.values())))
                with self.subTest(key=key, direction=direction), self.assertRaisesRegex(
                        RuntimeError, 'below delivered bytes'):
                    n['check_wan'](full, changed, total)
                with self.subTest(total=total), self.assertRaisesRegex(RuntimeError, 'incorrect dual WAN sum'):
                    n['check_wan'](full, rows, total)

    def test_offload_requires_fresh_wan_history(self):
        fn = n['check_offload']
        base = report(0, 0, None, 0)
        base.update(last=6, covered=5, clientSeconds=0)
        good = deepcopy(base)
        good.update(last=11, covered=10, total=dict(down=35498, up=10922))
        good['rows'][0].update(good['total'])

        def check(after, hits=1):
            router, client = Mock(), Mock()
            router.command.side_effect = ['flowtable flow add @', '', f'counter packets {hits}']
            client.command.return_value = '64 replies'
            with patch.dict(fn.__globals__, time=Mock(), diagnostics=Mock(),
                            history=Mock(side_effect=[base, after])):
                fn(dict(router=router, client=client))

        check(good)  # No client coverage is guaranteed with offload.
        threshold = deepcopy(good)
        threshold['total'].update(down=34560, up=9984)
        threshold['rows'][0].update(threshold['total'])
        for hits in (1, 63):
            check(threshold, hits)
        for hits in (0, 64):
            with self.subTest(hits=hits), self.assertRaisesRegex(RuntimeError, 'bypass not observed'):
                check(threshold, hits)
        for direction in ('up', 'down'):
            missing = deepcopy(threshold)
            missing['rows'][0][direction] -= 1
            missing['rows'][1][direction] += 1
            with self.subTest(direction=direction), self.assertRaisesRegex(RuntimeError, 'incomplete WAN'):
                check(missing)
        for key, value in [('from', 2), ('last', 6), ('covered', 5), ('covered', 9),
                           ('total', base['total'])]:
            reason = 'unexpected WAN change' if key == 'total' else 'missing fresh coverage'
            with self.subTest(key=key, value=value), self.assertRaisesRegex(RuntimeError, reason):
                check({**good, key: value})
        # Enough aggregate traffic on the wrong link must still fail.
        wrong = deepcopy(good)
        wrong['rows'][0]['down'] -= 1000
        wrong['rows'][1]['down'] += 1000
        with self.assertRaisesRegex(RuntimeError, 'incomplete WAN accounting'):
            check(wrong)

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
