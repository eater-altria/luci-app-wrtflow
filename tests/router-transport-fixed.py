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
            _, count, epoch, request, response = line.split(' ', 4)
            n, anchor = int(count), int(epoch)
            req, doc = json.loads(request), json.loads(response)
            self.assertEqual(doc['version'], 1)
            method, args, data = req['method'], req['args'], doc['data']
            seen.append((n, method, len(args.get('keys', []))))

            def check():
                return transport['validate'](data, method, n, args, references.setdefault(n, {}),
                                             epoch=anchor)

            with self.subTest(count=n, method=method, keys=args.get('keys')):
                self.assertEqual(check(), n)
                if method == 'devices.list':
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
        self.assertEqual(seen, [(n, method, keys) for n in (10, 80, 200, 500)
                                for method, keys in [('history.dashboard', 0), ('devices.list', 0),
                                                     ('analytics.report', 0), ('analytics.report', 6)]])


if __name__ == '__main__':
    unittest.main()
