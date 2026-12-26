#!/usr/bin/env python3
"""Offline macOS control for QEMU hostfwd queue size. No system files change."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import signal
import subprocess
import sys
import tempfile
import time

ROOT = Path(__file__).resolve().parents[1]
SOURCE_SHA = '3970542143b7c11e6a09a4d2b50f30a133473c41f15ed0bdcc3b7a1c450d9a5c'


def run_group(cmd, env, timeout, grace=15):
    proc = subprocess.Popen(cmd, cwd=ROOT, env=env, start_new_session=True,
                            stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
    try:
        output, _ = proc.communicate(timeout=timeout)
        return subprocess.CompletedProcess(cmd, proc.returncode, output)
    finally:
        # Give the Python harness a chance to run Guest.stop() and remove its
        # private image. Also reap a guest orphaned by a terminated harness.
        if proc.poll() is None:
            proc.send_signal(signal.SIGINT)
            try:
                proc.communicate(timeout=grace)
            except subprocess.TimeoutExpired:
                pass
        for sig in (signal.SIGTERM, signal.SIGKILL):
            try:
                os.killpg(proc.pid, sig)
                deadline = time.monotonic() + 2
                while time.monotonic() < deadline:
                    proc.poll()
                    try:
                        os.killpg(proc.pid, 0)
                    except PermissionError:
                        # Darwin briefly reports EPERM for exiting members.
                        # Only ESRCH below confirms that the group is gone.
                        pass
                    time.sleep(.02)
            except ProcessLookupError:
                break
        else:
            raise RuntimeError('QEMU process group did not exit')
        proc.wait(timeout=2)
        proc.stdout.close()


def experiment(work, archive, backlog):
    target = work / f'q{backlog}'
    target.mkdir()
    subprocess.run(['tar', '-xzf', archive, '--strip-components', '1'], cwd=target, check=True)
    source = target / 'src/socket.c'
    body = source.read_text()
    if body.count('(listen(s, 1) < 0)') != 1:
        raise RuntimeError('Unexpected host listener call')
    source.write_text(body.replace('(listen(s, 1) < 0)', f'(listen(s, {backlog}) < 0)'))
    subprocess.run(['meson', 'setup', 'out', '--buildtype=release', '--wrap-mode=nodownload'],
                   check=True, cwd=target, timeout=90, stdout=subprocess.DEVNULL)
    subprocess.run(['meson', 'compile', '-C', 'out'], cwd=target, check=True,
                   timeout=120, stdout=subprocess.DEVNULL)
    lib = target / 'out/libslirp.0.dylib'
    if not lib.is_file():
        raise RuntimeError('Missing local QEMU network library')
    # Scope the alternative library to the disposable guest process alone.
    name = 'qemu-system-aarch64'
    qemu = shutil.which(name)
    if not qemu:
        raise RuntimeError('Missing QEMU')
    wrapper = target / 'bin'
    wrapper.mkdir()
    script = wrapper / name
    script.write_text('#!/bin/sh\nDYLD_LIBRARY_PATH="$WF_TEST_LIB" exec "$WF_TEST_QEMU" "$@"\n')
    script.chmod(0o700)
    result = run_group([sys.executable, '-B', 'tests/router-transport-http.py',
                        '--ram', '256', '--single-forward'],
                       dict(os.environ, PATH=str(wrapper) + os.pathsep + os.environ['PATH'],
                            WF_TEST_QEMU=qemu, WF_TEST_LIB=str(lib.parent)), timeout=360)
    return validate(result, backlog)


def validate(result, backlog):
    items = [json.loads(line) for line in result.stdout.splitlines() if line.startswith('{')]
    apk, = (row['apk'] for row in items if 'apk' in row)
    if (not re.fullmatch('[0-9a-f]{64}', apk) or
            [row['ram'] for row in items if 'apk' in row] != [256] or
            [row['injected'] is False for row in items if 'apk' in row] != [True] or
            [row['strictSingle'] is True for row in items if 'strictSingle' in row] != [True] or
            any(row.get('mode') != 'single-forward' for row in items
                if any(k in row for k in ('methods', 'hostForwards', 'errors', 'serialResults'))) or
            [int(row['queue'].split('/')[-1]) for row in items if 'queue' in row] != [backlog] or
            [row['hostForwards'] for row in items if 'hostForwards' in row] != [1] or
            [row['serialResults'] for row in items if 'serialResults' in row] != [['ok'] * 3] or
            [row['serial'] for row in items if 'serial' in row] != [True] or
            [row['samePID'] for row in items if 'samePID' in row] != [True]):
        raise RuntimeError(f'Incomplete QEMU control with backlog {backlog}')
    pairs = [row for row in items if 'methods' in row]
    expected = [(i, pair) for i in range(4) for pair in (['dashboard', 'status'], ['static', 'static'])]
    if ([(row['iteration'], row['methods']) for row in pairs] != expected or
            any(len(row['results']) != 2 for row in pairs)):
        raise RuntimeError('Missing simultaneous requests')
    if any(v not in ('ok', 'OSError') for row in pairs for v in row['results']):
        raise RuntimeError('Unexpected failure unrelated to the simultaneous connection control')
    errors = sum(value != 'ok' for row in pairs for value in row['results'])
    if any([row[k] for row in items if k in row] != [errors] for k in ('concurrentErrors', 'errors')):
        raise RuntimeError('Inconsistent error counts')
    if (result.returncode != int(bool(errors)) or
            (errors and not result.stdout.rstrip().endswith('RuntimeError: concurrent HTTP control failed'))):
        raise RuntimeError('Unexpected guest exit')
    print(json.dumps(dict(backlog=backlog, apk=apk, failed=errors, requests=16,
                          serial=3, strictExit=result.returncode)), flush=True)
    return apk, errors


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('archive', type=Path, help='Pinned libslirp-v4.9.1.tar.gz')
    args = parser.parse_args()
    if sys.platform != 'darwin' or not __debug__:
        raise SystemExit('Requires macOS with Python assertions enabled')
    data = args.archive.read_bytes()
    if hashlib.sha256(data).hexdigest() != SOURCE_SHA:
        raise SystemExit('Unexpected libslirp source digest')
    (ROOT / '.work').mkdir(exist_ok=True)
    with tempfile.TemporaryDirectory(dir=ROOT / '.work') as tmp:
        work = Path(tmp)
        archive = work / 'input.tar.gz'
        archive.write_bytes(data)
        control, initial = experiment(work, archive, 1)
        actual, errors = experiment(work, archive, 16)
        if actual != control or errors:
            raise SystemExit('Changed package or unsuccessful second run')
        if not initial:
            print('No resets reproduced with the smaller listen queue')


if __name__ == '__main__':
    main()
