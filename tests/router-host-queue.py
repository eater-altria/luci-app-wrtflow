#!/usr/bin/env python3
"""Offline macOS control for QEMU hostfwd queue size. No system files change."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile

ROOT = Path(__file__).resolve().parents[1]
SOURCE_SHA = '3970542143b7c11e6a09a4d2b50f30a133473c41f15ed0bdcc3b7a1c450d9a5c'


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
    result = subprocess.run([sys.executable, '-B', 'tests/router-transport-http.py',
                             '--ram', '256', '--single-forward'], cwd=ROOT, timeout=360,
                            env=dict(os.environ, PATH=str(wrapper) + os.pathsep + os.environ['PATH'],
                                     WF_TEST_QEMU=qemu, WF_TEST_LIB=str(lib.parent)),
                            stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
    items = [json.loads(line) for line in result.stdout.splitlines() if line.startswith('{')]
    if ([int(row['queue'].split('/')[-1]) for row in items if 'queue' in row] != [backlog] or
            [row['hostForwards'] for row in items if 'hostForwards' in row] != [1] or
            [row['serialResults'] for row in items if 'serialResults' in row] != [['ok'] * 3] or
            [row['samePID'] for row in items if 'samePID' in row] != [True]):
        raise RuntimeError(f'Incomplete QEMU control with backlog {backlog}')
    pairs = [row for row in items if 'methods' in row]
    if len(pairs) != 8 or any(len(row['results']) != 2 for row in pairs):
        raise RuntimeError('Missing simultaneous requests')
    errors = sum(value != 'ok' for row in pairs for value in row['results'])
    if [row['concurrentErrors'] for row in items if 'concurrentErrors' in row] != [errors]:
        raise RuntimeError('Inconsistent error counts')
    if (result.returncode != 0) != bool(errors):
        raise RuntimeError('Unexpected guest exit')
    apk, = (row['apk'] for row in items if 'apk' in row)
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
