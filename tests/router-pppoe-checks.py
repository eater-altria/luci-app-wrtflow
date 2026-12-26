"""Host controls for J46. No packet I/O or guest processes."""
from pathlib import Path
import json
import runpy
import unittest
from unittest.mock import MagicMock, Mock, patch, call
import struct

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
    if source == 'unavailable':
        report.update(covered=0, total=dict(down=0, up=0))
    diag['meters'] = {'wan': dict(seconds=report['covered'], **report['total'])}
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

    def test_indistinguishable(self):
        for source in ['logical', 'carrier']:
            with self.subTest(source=source):
                r, d = sample(source=source, delta=0)
                v = r['rows'][1]['up']
                d['pppoe'][0]['session']['up'] = r['rows'][0]['up'] = v
                d['meters']['wan']['up'] = r['total']['up'] = v
                with self.assertRaises(RuntimeError):
                    verify(r, d, True, source, 12)

    def test_implausible_session(self):
        for key in ('up', 'down'):
            r, d = sample(source='carrier')
            d['pppoe'][0]['session'][key] = r['rows'][0][key] = 10**12
            with self.assertRaises(RuntimeError):
                verify(r, d, True, 'carrier', 12)

    def test_wan_meter(self):
        for key in ('up', 'down', 'seconds'):
            with self.subTest(key=key):
                r, d = sample()
                d['meters']['wan'][key] = 0
                with self.assertRaises(RuntimeError):
                    verify(r, d, True, 'logical', 12)

    def test_conflict_has_traffic(self):
        r, d = sample(source='unavailable')
        d['issues'].append(dict(code='pppoe_conflict'))
        del d['telemetry']['wans'][0]['counterDevice']
        verify(r, d, True, 'unavailable', 12)
        d['meters'] = {}
        verify(r, d, True, 'unavailable', 12)
        d['meters']['wan'] = dict(down=0, up=0, seconds=10)
        with self.assertRaises(RuntimeError):
            verify(r, d, True, 'unavailable', 12)
        d['meters'] = {}
        r['rows'] = []
        with self.assertRaises(RuntimeError):
            verify(r, d, True, 'unavailable', 12)

    def test_transfers_after_selection_changes(self):
        # Replace Guest before exercising orchestration. No QEMU or socket calls.
        run = j['run']
        nodes = {role: Mock(role=role) for role in j['J04']['nodes']}
        router, client = nodes['router'], nodes['client']
        sockets = MagicMock()
        report = dict(total=dict(down=0, up=0), covered=0, last=100, **{'from': 100, 'to': 110})
        measure = Mock(return_value=report)
        configure = Mock()
        trace = Mock()
        trace.attach_mock(measure, 'measure')
        trace.attach_mock(configure, 'configure')
        with patch.dict(j['J04'], Guest=lambda role, *_: nodes[role]), patch.dict(
                run.__globals__, time=Mock(), measure=measure, configure=configure, ready=Mock(),
                history=Mock(return_value=report)), patch('builtins.print'):
            run(None, sockets, None, None, {})
        self.assertEqual(trace.mock_calls, [
            call.measure(router, client, False, 'logical', 0),
            call.measure(router, client, True, 'logical', 1),
            call.configure(router, j['PHY']),
            call.measure(router, client, True, 'carrier', 2),
            call.configure(router, 'eth0'),
            call.measure(router, client, True, 'unavailable', 3),
            call.configure(router, None),
            call.measure(router, client, True, 'logical', 4),
        ])

    def test_binding_readback(self):
        configure = j['configure']
        for dev in (j['PHY'], 'eth0', None):
            wanted = {'revision': 2}
            if dev:
                wanted['pppoeCarriers'] = {'wan': dev}
            saved = dict(config=wanted, revision='new')
            router = Mock()
            router.command.return_value = json.dumps(dict(version=1, data=saved))
            for stale in (False, True):
                old = dict(config=dict(revision=1), revision='old')
                api = Mock(side_effect=[old, old if stale else saved])
                with patch.dict(configure.__globals__, api=api):
                    if stale:
                        with self.assertRaises(RuntimeError):
                            configure(router, dev)
                    else:
                        configure(router, dev)
                        self.assertEqual(api.call_count, 2)

    def test_arm64_elf(self):
        check = j['validate_elf']
        data = bytearray(124)
        data[:7] = b'\x7fELF\x02\x01\x01'
        struct.pack_into('<HHIQQQIHHHHHH', data, 16, 2, 183, 1, 0x10078, 64, 0, 0, 64, 56, 1, 0, 0, 0)
        struct.pack_into('<IIQQQQQQ', data, 64, 1, 5, 0, 0x10000, 0, 124, 124, 4096)
        check(data, 'fixture')
        for n in (20, 63, 119, 123):
            with self.subTest(length=n), self.assertRaises(RuntimeError):
                check(data[:n], 'truncated')
        for field, offset, value in [('type', 16, 1), ('machine', 18, 62), ('entry', 24, 128),
                                     ('phoff', 32, 128), ('phnum', 56, 0), ('load', 64, 4),
                                     ('execute', 68, 4), ('filesz', 96, 125), ('memsz', 104, 12)]:
            bad = data.copy()
            bad[offset] = value
            with self.subTest(field=field), self.assertRaises(RuntimeError):
                check(bad, field)

    def test_transfer_evidence(self):
        measure = j['measure']
        for source in ('logical', 'carrier', 'unavailable'):
            r, d = sample(source=source)
            if source == 'unavailable':
                del d['telemetry']['wans'][0]['counterDevice']
                d['issues'].append(dict(code='pppoe_conflict'))
            r['last'] = r['to']
            router = Mock()
            router.command.side_effect = lambda cmd: (
                'flowtable f { } flow add @f' if 'list table' in cmd else 'counter packets 12')
            client = Mock()
            client.command.return_value = '64 replies fixture\n' * j['BURSTS']
            query = Mock(side_effect=[{'last': r['from']}, r])
            api = Mock(return_value=d)
            with patch.dict(measure.__globals__, time=Mock(), history=query, api=api, ready=Mock()), patch('builtins.print'):
                self.assertEqual(measure(router, client, True, source, 3), r)
                self.assertEqual(query.call_args_list, [call(router), call(router, r['from'])])
                api.assert_called_once_with(router, 'traffic.diagnostics', **{'from': r['from'], 'to': r['to']})
                client.command.assert_called_once()
                self.assertIn('./peer burst', client.command.call_args.args[0])
                client.command.return_value = '64 replies fixture\n' * (j['BURSTS']-1)
                query.side_effect = [{'last': r['from']}]
                with self.assertRaisesRegex(RuntimeError, 'incomplete UDP transfer'):
                    measure(router, client, True, source, 3)

    def test_isolation(self):
        n = j['J04']
        self.assertEqual(n['Guest'].__init__.__globals__['nodes'],
                         dict(router=[1, 2], client=[1], upstream=[2]))


if __name__ == '__main__':
    unittest.main()
