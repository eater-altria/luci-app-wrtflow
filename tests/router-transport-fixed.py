"""Exercise the guest validator against fixed-time Go preview data on the host."""
import json
import os
from pathlib import Path
import runpy
import subprocess
import unittest

transport = runpy.run_path(str(Path(__file__).with_name('router-transport.py')))


class FixedTime(unittest.TestCase):
    def test_real_fixture(self):
        result = subprocess.run(
            ['go', 'test', '-v', '-count=1', '-tags', 'wrtflow_preview',
             '-run', '^TestTransportFixed$', './daemon'],
            cwd=transport['ROOT'], timeout=180,
            env=dict(os.environ, GOPROXY='off', GOTOOLCHAIN='local',
                     WRTFLOW_TRANSPORT_FIXED='1', GOMEMLIMIT='52MiB'),
            stdout=subprocess.PIPE, text=True)
        output = result.stdout
        if result.returncode:
            self.fail('\n'.join(line for line in output.splitlines() if not line.startswith('FIXED ')))
        seen = []
        references = {}
        for line in output.splitlines():
            if not line.startswith('FIXED '):
                continue
            _, mode, phase, count, epoch, request, response = line.split(' ', 6)
            n, anchor = int(count), int(epoch)
            req, doc = json.loads(request), json.loads(response)
            self.assertEqual(doc['version'], 1)
            method, args, data = req['method'], req['args'], doc['data']
            seen.append((n, mode, phase, method, len(args.get('keys', []))))

            advanced = mode == 'live' and phase == 'after'
            ref = references.setdefault((n, mode, advanced), {})

            def check():
                return transport['validate'](data, method, n, args, ref,
                                             epoch=anchor)

            with self.subTest(count=n, mode=mode, phase=phase, method=method, keys=args.get('keys')):
                if n == 500 and advanced and method != 'devices.list':
                    # Same query endpoints, different compacted right edge.
                    error = ('dashboard paths disagree' if method == 'history.dashboard'
                             else 'dashboard device mismatch')
                    with self.assertRaisesRegex(ValueError, error):
                        transport['validate'](data, method, n, args, references[n, mode, False],
                                              epoch=anchor)
                if method != 'devices.list':
                    self.assertEqual((args['from'], args['to']), (anchor-3600, anchor))
                self.assertEqual(check(), n)
                if method == 'devices.list':
                    self.assertEqual({d['last'] for d in data['devices']},
                                     {anchor + (5 if advanced else 0)})
                    row = data['devices'][0]
                    self.assertIs(row['fresh'], False)
                    row['fresh'] = True
                    with self.assertRaisesRegex(ValueError, 'fresh'):
                        check()
                    row['first'] = anchor - 3600
                    with self.assertRaisesRegex(ValueError, 'first'):
                        check()
                elif args.get('keys'):
                    a, b = [line for line in data['lines'] if line['key'] != 'wan'][:2]
                    a['name'], b['name'] = b['name'], a['name']
                    with self.assertRaisesRegex(ValueError, 'curve name'):
                        check()
        self.assertEqual(seen, [(n, mode, phase, method, keys) for n in (10, 80, 200, 500)
                                for mode in ('frozen', 'live') for phase in ('before', 'after')
                                for method, keys in [('history.dashboard', 0), ('devices.list', 0),
                                                     ('analytics.report', 0), ('analytics.report', 6)]])


if __name__ == '__main__':
    unittest.main()
