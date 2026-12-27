"""Host-only controls for J50. No QEMU, sockets or firmware required."""
from copy import deepcopy
from io import BytesIO
from pathlib import Path
import json
import runpy
from unittest.mock import Mock, patch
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
        rep = {'from': 10, 'to': 20, 'total': wan, 'covered': 10, 'clientSeconds': 10,
               'rows': [dict(row, key=name) for name, row in rows.items()]}
        audit = dict(fromwan=(384, 210432), towan=(384, 68352), tolan=(320, 177280),
                     fromlan=(320, 49920), overlapdn=(192, 103680), overlapup=(192, 29952),
                     lanout=(192, 103680), lanin=(192, 29952), wanin=(256, 138240),
                     wanout=(256, 39936), auditforward=(2, 312))
        check = suite['verify']
        check(rep, diag, audit, True, 'logical', 128, 192, 64)
        for coverage in (0, 9, 11, None):
            with self.subTest(coverage=coverage), self.assertRaises(RuntimeError):
                check(dict(rep, clientSeconds=coverage), diag, audit, True, 'logical', 128, 192, 64)
        for key, (packets, volume) in audit.items():
            for value in [(packets+1, volume), (packets, volume+1)]:
                with self.subTest(key=key, value=value), self.assertRaises(RuntimeError):
                    check(rep, diag, {**audit, key: value}, True, 'logical', 128, 192, 64)

    def test_padding_link(self):
        # Checksummed echo reply. Only the outer stream record size changes.
        frame = bytes.fromhex('020400000201 020400000202 8864 1100 002e 0024 0021 '
                              '45000022000140004001b6d6c0000202c0000201 '
                              '0000c39d12340001616263646566')
        pad = suite['Padding']()
        self.assertEqual(pad.reply(frame), frame)
        pad.armed = True
        for index in (0, 6, 13, 17, 19, 21, 22, 25, 31, 37, 41, 42):
            bad = bytearray(frame)
            bad[index] ^= 1
            self.assertEqual(pad.reply(bytes(bad)), bad)
        for other in (frame[:-1], frame+b'x', frame+bytes(12)):
            self.assertEqual(pad.reply(other), other)
        self.assertEqual(pad.changed, 0)

        def record(data):
            return len(data).to_bytes(4, 'big') + data

        def transmit(data, transform):
            source, sink = Mock(), Mock()
            source.makefile.return_value = BytesIO(data)
            suite['pump'](source, sink, transform)
            return b''.join(call.args[0] for call in sink.sendall.call_args_list)

        raw = record(frame)
        self.assertEqual(transmit(raw, None), raw)
        self.assertEqual(transmit(raw*2, pad.reply), record(frame+bytes(12))+raw)
        self.assertEqual(pad.changed, 1)
        pad = suite['Padding']()
        pad.armed = True
        self.assertEqual(pad.reply(frame+bytes(4)), frame+bytes(12))
        for invalid in (raw[:3], raw[:-1], bytes(4), b'\xff'*4):
            with self.assertRaises(RuntimeError):
                transmit(invalid, None)

    @patch('builtins.print')
    def test_padded_echo(self, _print):
        def meter(down, up):
            return dict(down=down, up=up, seconds=5)

        wan, edge, zero, carrier = meter(34, 34), meter(48, 34), meter(0, 0), meter(68, 56)
        diff = dict(meter(-14, 0), **{'from': 10, 'to': 15})
        ip = dict(diff, down=0)
        link = dict(name='wan', device='pppoe-wan', protocol='pppoe', known=True, up=True,
                    carrier='eth1', counterDevice='pppoe-wan')
        diag = dict(telemetry=dict(softwareOffload=False, rules=True, wans=[link]),
                    issues=[], hardwareOffload=False,
                    pppoe=[dict(name='wan', logical='pppoe-wan', carrier='eth1', source='logical',
                                session=wan, underlay=carrier)],
                    commonWAN=wan, difference=diff, history=[diff],
                    meters=dict(wan=wan, devices=edge, ipv4=edge, router=zero),
                    reconciliation=dict(seconds=5, rawWAN=wan, rawDevices=edge, router=zero,
                                        reference=wan, clients=wan, local=zero,
                                        rawDifference=diff, difference=ip, history=[ip]))
        rows = {'i:pppoe-wan': wan, 'i:eth1': carrier, 'router': zero, 'd:02:04:00:00:01:02': edge}
        rep = {'from': 10, 'to': 15, 'last': 15, 'covered': 5, 'clientSeconds': 5,
               'total': wan, 'rows': [dict(row, key=name) for name, row in rows.items()]}

        def run(rx=54, tx=56, packets=1, changed=1, data=diag):
            pad = suite['Padding']()
            client, router = Mock(), Mock()

            def ping(cmd):
                self.assertTrue(pad.armed)
                self.assertEqual(cmd, 'ping -c 1 -W 2 -s 6 192.0.2.2')
                pad.changed = changed

            client.command.side_effect = ping
            router.command.side_effect = [f'packets {packets} bytes {rx}', f'packets 1 bytes {tx}']
            short = suite['short_frames']
            with patch.dict(short.__globals__, J46={'ready': Mock(), 'mapping': suite['J46']['mapping']},
                            history=Mock(side_effect=[{'last': 10}, rep]), api=Mock(return_value=data),
                            time=Mock()):
                short(router, client, pad)
            self.assertFalse(pad.armed)
            client.command.assert_called_once()
            self.assertEqual([c.args[0].split()[-1] for c in router.command.call_args_list],
                             ['psd34', 'psu34'])

        run()
        run(tx=60)
        for change in (dict(rx=42), dict(rx=46), dict(rx=53), dict(rx=55),
                       dict(tx=55), dict(tx=61), dict(packets=2), dict(changed=0),
                       dict(changed=2), dict(data=dict(diag, reconciliation=None))):
            with self.subTest(change=change), self.assertRaises(RuntimeError):
                run(**change)
        for key, wrong in [('reference', 46), ('clients', 48), ('rawDevices', 34), ('rawWAN', 46)]:
            bad = deepcopy(diag)
            bad['reconciliation'][key] = meter(wrong, 34)
            with self.subTest(key=key), self.assertRaises(RuntimeError):
                run(data=bad)

    @patch('builtins.print')
    def test_short_frames(self, _print):
        def meter(down, up):
            return dict(down=down, up=up, seconds=10)

        wan, edge, zero = meter(104, 104), meter(146, 104), meter(0, 0)
        carrier = meter(170, 170)
        diff = dict(meter(-42, 0), **{'from': 10, 'to': 20})
        ip = dict(diff, down=0)
        link = dict(name='wan', device='pppoe-wan', protocol='pppoe', known=True, up=True,
                    carrier='eth1', counterDevice='pppoe-wan')
        diag = dict(telemetry=dict(softwareOffload=False, rules=True, wans=[link]),
                    issues=[], hardwareOffload=False,
                    pppoe=[dict(name='wan', logical='pppoe-wan', carrier='eth1', source='logical',
                                session=wan, underlay=carrier)],
                    commonWAN=wan, difference=diff, history=[diff],
                    meters=dict(wan=wan, devices=edge, ipv4=edge, router=zero),
                    reconciliation=dict(seconds=10, rawWAN=wan, rawDevices=edge, router=zero,
                                        reference=wan, clients=wan, local=zero,
                                        rawDifference=diff, difference=ip, history=[ip]))
        rows = {'i:pppoe-wan': wan, 'i:eth1': carrier, 'router': zero, 'd:02:04:00:00:01:02': edge}
        rep = {'from': 10, 'to': 20, 'last': 20, 'covered': 10, 'clientSeconds': 10,
               'total': wan, 'rows': [dict(row, key=name) for name, row in rows.items()]}
        low = {'psd29': 37, 'psd37': 45, 'psu29': 51, 'psu37': 59}
        high = {'psd29': 46, 'psd37': 46, 'psu29': 60, 'psu37': 60}

        def run(report=rep, data=diag, counts=low):
            router = Mock()
            router.command.side_effect = lambda cmd: 'packets 1 bytes ' + str(counts[cmd.split()[-1]])
            short = suite['short_frames']
            with patch.dict(short.__globals__, J46={'ready': Mock(), 'mapping': suite['J46']['mapping']},
                            history=Mock(side_effect=[{'last': 10}, report]), api=Mock(return_value=data),
                            time=Mock()):
                short(router, Mock())
            self.assertCountEqual([c.args[0].split()[-1] for c in router.command.call_args_list], low.keys())

        run()
        run(counts=high)
        for key in ('meters', 'difference', 'commonWAN'):
            with self.subTest(missing=key), self.assertRaises(RuntimeError):
                run(data={k: v for k, v in diag.items() if k != key})
        for key in ('from', 'last', 'covered', 'clientSeconds'):
            with self.subTest(window=key), self.assertRaises(RuntimeError):
                run(report={**rep, key: rep[key]+1})
        for row in rep['rows']:
            bad_rows = [dict(item, down=item['down']+1) if item is row else item for item in rep['rows']]
            with self.subTest(row=row['key']), self.assertRaises(RuntimeError):
                run(report=dict(rep, rows=bad_rows))
        with self.assertRaises(RuntimeError):
            run(report=dict(rep, rows=[row for row in rep['rows'] if row['key'] != 'i:eth1']))
        for value in [zero, dict(carrier, seconds=0), dict(carrier, up=169)]:
            with self.subTest(underlay=value), self.assertRaises(RuntimeError):
                run(data=dict(diag, pppoe=[dict(diag['pppoe'][0], underlay=value)]))
        with self.assertRaises(RuntimeError):
            run(data=dict(diag, telemetry=dict(diag['telemetry'], softwareOffload=True)))
        for key in low:
            for volume in (0, low[key]-1, high[key]+1):
                with self.subTest(counter=key, volume=volume), self.assertRaises(RuntimeError):
                    run(counts={**low, key: volume})
        for key, value in diag['meters'].items():
            for field in ('down', 'up', 'seconds'):
                bad = dict(diag['meters'])
                bad[key] = {**value, field: value[field]+1}
                with self.subTest(meter=key, field=field), self.assertRaises(RuntimeError):
                    run(data=dict(diag, meters=bad))
        for key in ('difference', 'commonWAN'):
            for field, value in diag[key].items():
                with self.subTest(key=key, field=field), self.assertRaises(RuntimeError):
                    run(data={**diag, key: {**diag[key], field: value+1}})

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

    def test_impossible_buckets(self):
        for ip in (False, True):
            for side in ('down', 'up'):
                for delta in (999999999, -999999999):
                    diag, values = sample()
                    bins = (diag['reconciliation'] if ip else diag)['history']
                    bins[0][side] += delta
                    bins[1][side] -= delta
                    with self.subTest(ip=ip, side=side, delta=delta), self.assertRaises(RuntimeError):
                        verify(diag, 10, 20, values)

    def test_bucket_limits(self):
        # Exact upper bound followed by the exact lower bound is feasible.
        for ip, positive, negative in [(False, 139320, -315520), (True, 311040, -311040)]:
            diag, values = sample()
            bins = (diag['reconciliation'] if ip else diag)['history']
            bins[0]['down'], bins[1]['down'] = positive, negative
            verify(diag, 10, 20, values)
            bins[0]['down'] += 1
            bins[1]['down'] -= 1
            with self.assertRaisesRegex(RuntimeError, 'impossible bucket'):
                verify(diag, 10, 20, values)

    @patch("builtins.print")
    def test_shutdown(self, _print):
        def tables(*families):
            rows = [dict(table=dict(family='inet', name='fw4'))]
            rows.extend(dict(table=dict(family=f, name='wrtflow_ip')) for f in families)
            return json.dumps(dict(nftables=rows))

        fw = ('table inet fw4 {\n'
              ' chain input { type filter hook input priority filter; policy accept; }\n'
              ' chain forward { type filter hook forward priority filter; counter packets 1 bytes 60 }\n'
              ' chain output { type filter hook output priority filter; policy accept; }\n}')
        running = tables('netdev', 'inet')
        router = Mock()
        router.command.side_effect = [running, fw, '', '', tables(), fw.replace('1 bytes 60', '2 bytes 120')]
        suite['check_shutdown'](router)
        self.assertIn('kill -TERM', router.command.call_args_list[2].args[0])
        for before, after, rules in [
                (tables('inet'), tables(), fw), (tables('netdev'), tables(), fw),
                (running, tables('inet'), fw), (running, tables('netdev'), fw),
                (running, running, fw), (running, '', fw),
                (running, '{"nftables":[]}', fw), (running, tables(), ''),
                (running, tables(), fw.replace('accept', 'drop'))]:
            router = Mock()
            router.command.side_effect = [before, fw, '', '', after, rules]
            with self.subTest(before=before, after=after, fw=rules), self.assertRaises(RuntimeError):
                suite['check_shutdown'](router)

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
