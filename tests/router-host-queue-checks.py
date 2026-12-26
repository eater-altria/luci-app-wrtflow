"""Negative controls for the host-only backlog experiment."""
import copy
import json
import os
from pathlib import Path
import runpy
import subprocess
import sys
import tempfile
import time
import unittest

checks = runpy.run_path(str(Path(__file__).with_name('router-host-queue.py')))


def fixture():
    rows = [dict(ram=256, apk='a' * 64, injected=False),
            dict(mode='single-forward', hostForwards=1, strictSingle=True),
            dict(queue='0/0/1')]
    for i in range(4):
        for pair in (['dashboard', 'status'], ['static', 'static']):
            rows.append(dict(mode='single-forward', iteration=i, methods=pair, results=['ok', 'OSError']))
    rows += [dict(mode='single-forward', concurrentErrors=8, serialResults=['ok'] * 3),
             dict(mode='single-forward', serial=True, samePID=True, errors=8)]
    return rows


class QueueChecks(unittest.TestCase):
    def test_control(self):
        def validate(rows, code=1):
            data = '\n'.join(map(json.dumps, rows)) + '\nRuntimeError: concurrent HTTP control failed\n'
            return checks['validate'](subprocess.CompletedProcess([], code, data), 1)
        rows = fixture()
        self.assertEqual(validate(rows), ('a' * 64, 8))
        for code in (-9, 2, 0):
            with self.assertRaises(RuntimeError):
                validate(rows, code)
        for index, field, value in [
            (0, 'injected', True), (0, 'ram', 128), (1, 'strictSingle', False),
            (3, 'mode', 'dual-forward'), (3, 'iteration', 2), (3, 'methods', ['static'] * 2),
            (4, 'results', ['ok', 'AssertionError']), (-1, 'errors', 7), (-1, 'samePID', False),
        ]:
            broken = copy.deepcopy(rows)
            broken[index][field] = value
            with self.subTest(field=field), self.assertRaises(RuntimeError):
                validate(broken)

    def test_timeout_owns_group(self):
        with tempfile.TemporaryDirectory() as tmp:
            flag = Path(tmp) / 'unexpected'
            pid = Path(tmp) / 'group'
            child = 'import pathlib,time,sys;time.sleep(1);pathlib.Path(sys.argv[1]).touch()'
            parent = ('import subprocess,sys,time,signal,os,pathlib;'
                      'signal.signal(signal.SIGINT,signal.SIG_IGN);'
                      'subprocess.Popen([sys.executable,"-c",sys.argv[1],sys.argv[2]]);'
                      'pathlib.Path(sys.argv[3]).write_text(str(os.getpid()));time.sleep(5)')
            with self.assertRaises(subprocess.TimeoutExpired):
                checks['run_group']([sys.executable, '-c', parent, child, str(flag), str(pid)],
                                    dict(os.environ), 0.45, grace=0.15)
            with self.assertRaises(ProcessLookupError):
                os.killpg(int(pid.read_text()), 0)
            time.sleep(1)
            self.assertFalse(flag.exists())


if __name__ == '__main__':
    unittest.main()
