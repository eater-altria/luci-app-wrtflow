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
    def test_egress_frame(self):
        # Validate the fixed guest bytes without opening a packet socket.
        import re
        import struct
        source = Path(__file__).with_name('router-reconcile-egress.go').read_text()
        literal = source.split('hex.DecodeString(', 1)[1].split(')', 1)[0]
        frame = bytes.fromhex(''.join(re.findall('"([a-f0-9]+)"', literal)))
        self.assertEqual(len(frame), 68)
        self.assertEqual(frame[:22], bytes.fromhex('020400000202 020400000201 8864 1100 002e 0030 0021'))
        self.assertEqual(frame[22:28], bytes.fromhex('4500 0028 0036'))
        self.assertEqual(frame[31], 17)
        self.assertEqual(sum(struct.unpack('!10H', frame[22:42])) % 65535, 0)
        self.assertEqual(frame[34:42], bytes.fromhex('c0000201 c0000202'))
        self.assertEqual(struct.unpack('!HH', frame[44:48]), (9000, 20))
        self.assertEqual(frame[62:], bytes(6))

    def test_egress_only(self):
        def meter(up):
            return dict(seconds=5, down=0, up=up)

        zero, carrier = meter(0), meter(68)
        raw = dict(zero, **{'from': 10, 'to': 15})
        rep = {'from': 10, 'to': 15, 'last': 15, 'covered': 5, 'clientSeconds': 5,
               'total': zero, 'rows': [dict(carrier, key='i:eth1')]}
        link = dict(name='wan', device='pppoe-wan', protocol='pppoe', known=True, up=True,
                    carrier='eth1', counterDevice='pppoe-wan')
        diag = dict(telemetry=dict(softwareOffload=False, rules=True, wans=[link]),
                    issues=[], hardwareOffload=False, commonWAN=zero, difference=raw, history=[raw],
                    pppoe=[dict(name='wan', logical='pppoe-wan', carrier='eth1', source='logical',
                                session=zero, underlay=carrier)],
                    meters=dict(wan=zero, devices=zero, router=zero),
                    reconciliation=dict(seconds=5, rawWAN=zero, rawDevices=zero, router=zero,
                                        reference=meter(40), clients=zero, local=zero,
                                        rawDifference=zero, difference=meter(40), history=[dict(raw, up=40)]))
        counts = dict(tx=(1, 68), rx=(1, 54), pwup=(1, 68), psu40=(1, 68), pmismatch=(0, 0))
        verify = suite['verify_egress']
        verify(10, 15, rep, diag, counts)
        for key in ('i:pppoe-wan', 'router', 'd:02:04:00:00:01:02', 'ipv4', 'ipv6', 'devices', 'wan'):
            idle = dict(zero, key=key)
            verify(10, 15, dict(rep, rows=rep['rows'] + [idle]), diag, counts)
            for side in ('down', 'up'):
                bad = dict(idle, **{side: 40})
                with self.subTest(key=key, side=side), self.assertRaises(RuntimeError):
                    verify(10, 15, dict(rep, rows=rep['rows'] + [bad]), diag, counts)
        for down, up in ((4096, 4164), (4097, 68), (0, 4165), (0, 67), (0, 10**9)):
            wire = dict(carrier, down=down, up=up)
            report = dict(rep, rows=[dict(wire, key='i:eth1')])
            data = dict(diag, pppoe=[dict(diag['pppoe'][0], underlay=wire)])
            with self.subTest(down=down, up=up):
                if (down, up) == (4096, 4164):
                    verify(10, 15, report, data, counts)
                else:
                    with self.assertRaises(RuntimeError):
                        verify(10, 15, report, data, counts)
        for key in counts:
            changed = (1, 68) if key == 'pmismatch' else (0, 0)
            with self.subTest(key=key), self.assertRaises(RuntimeError):
                verify(10, 15, rep, diag, {**counts, key: changed})
        for key in ('reference', 'difference', 'rawWAN', 'router', 'clients', 'local'):
            bad = deepcopy(diag)
            bad['reconciliation'][key] = meter(46)
            with self.subTest(key=key), self.assertRaises(RuntimeError):
                verify(10, 15, rep, bad, counts)
        with self.assertRaises(RuntimeError):
            verify(10, 15, rep, dict(diag, reconciliation=None), counts)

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

    def test_submit_failure_cleanup(self):
        # Check ordering without allowing a real worker to hang the suite.
        from unittest.mock import MagicMock
        link = suite['padded_link']
        listener, router, upstream, pool = (MagicMock() for _ in range(4))
        listener.accept.return_value = (upstream, None)
        pool.submit.side_effect = [Mock(), RuntimeError('second submit')]
        events = []
        router.shutdown.side_effect = lambda _: events.append('router')
        upstream.shutdown.side_effect = lambda _: events.append('upstream')
        pool.__exit__.side_effect = lambda *_: events.append('pool')
        contexts = [MagicMock(), MagicMock()]
        contexts[0].__enter__.return_value = listener
        contexts[1].__enter__.return_value = router
        executor = MagicMock()
        executor.return_value.__enter__.return_value = pool
        executor.return_value.__exit__.side_effect = pool.__exit__
        with patch('socket.socket', side_effect=contexts), patch.dict(
                link.__wrapped__.__globals__, ThreadPoolExecutor=executor):
            with self.assertRaisesRegex(RuntimeError, 'second submit'):
                with link(MagicMock(), Mock()):
                    self.fail('incomplete link exposed')
        self.assertEqual(events, ['router', 'upstream', 'pool'])

    def test_fault_sequence(self):
        # A single malformed sample must be followed by a good one immediately.
        f = suite['fault_windows']
        pad = suite['Padding']()
        client = Mock()
        frame = bytes.fromhex('020400000201 020400000202 8864 1100 002e 0024 0021 '
                              '45000022000140004001b6d6c0000202c0000201 '
                              '0000c39d12340001616263646566')
        results = []

        def ping(cmd):
            self.assertTrue(pad.armed)
            for part in cmd.split(' && '):
                self.assertEqual(part, 'ping -c 1 -W 2 -s 6 192.0.2.2')
                reply = pad.reply(frame)
                self.assertEqual(reply[:18], frame[:18])
                self.assertEqual(reply[20:56], frame[20:])
                self.assertFalse(any(reply[56:]))
                results.append((int.from_bytes(reply[18:20], 'big'), len(reply)-14))

        client.command.side_effect = ping
        check = Mock()
        with patch('builtins.print'), patch.dict(
                f.__globals__, history=Mock(return_value={'last': 5, 'total': dict(down=34, up=34)}), api=Mock(return_value={}),
                next_sample=Mock(side_effect=[10, 15, 20, 25, 30]),
                mismatches=Mock(side_effect=[(3, 150), (4, 204), (4, 204), (5, 259), (5, 259)]),
                verify_fault=check):
            f(Mock(), client, pad)
        self.assertFalse(pad.armed)
        self.assertEqual(results, [(48, 54), (36, 54), (36, 55), (36, 53), (36, 54)])
        self.assertEqual([(c.args[:3], c.args[-1]) for c in check.call_args_list], [
            (('mismatch', 10, 15), (1, 54)), (('valid', 15, 20), (0, 0)),
            (('oversize', 20, 25), (1, 55)), (('valid', 25, 30), (0, 0))])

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

        check = suite['verify_fault']
        check('valid', 10, 15, rep, diag, (0, 0))
        with self.assertRaises(RuntimeError):
            check('valid', 10, 15, rep, dict(diag, reconciliation=None), (0, 0))
        for mode, rx, tx, carrier_rx, client_rx, delta in [
                ('mismatch', 46, 34, 68, 48, (1, 54)),
                ('oversize', 68, 68, 136, 96, (1, 55))]:
            report, data = deepcopy((rep, diag))
            del data['reconciliation']
            data['commonWAN'].update(meter(rx, tx))
            data['meters']['devices'].update(meter(client_rx, tx))
            data['pppoe'][0]['underlay'].update(meter(carrier_rx, tx+22*(tx//34)))
            data['difference']['down'] = rx-client_rx
            for row in report['rows']:
                row.update({'i:pppoe-wan': data['commonWAN'], 'router': zero,
                            'd:02:04:00:00:01:02': data['meters']['devices'],
                            'i:eth1': data['pppoe'][0]['underlay']}[row['key']])
            check(mode, 10, 15, report, data, delta)
            for wrong in ((0, 0), (delta[0]+1, delta[1]), (delta[0], delta[1]+1)):
                with self.assertRaises(RuntimeError):
                    check(mode, 10, 15, report, data, wrong)
            for invalid in [dict(data, reconciliation=diag['reconciliation']),
                            dict(data, meters={}), dict(data, difference=ip)]:
                with self.assertRaises(RuntimeError):
                    check(mode, 10, 15, report, invalid, delta)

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
