#!/usr/bin/env python3
"""Measure synthetic history over the installed guest RPC stack, offline."""
import argparse
import hashlib
import http.client
import json
import os
from pathlib import Path
import runpy
import shlex
import subprocess
import tarfile
import tempfile
import time

life = runpy.run_path(str(Path(__file__).with_name('router-lifecycle.py')))
ROOT, CACHE = life['ROOT'], life['CACHE']


def emit(**fields):
    print(json.dumps(fields, separators=(',', ':')), flush=True)


def compact(obj):
    return json.dumps(obj, separators=(',', ':'))


def build():
    binary = CACHE / 'preview'
    env = dict(os.environ, GOOS='linux', GOARCH='arm64', CGO_ENABLED='0',
               GOPROXY='off', GOTOOLCHAIN='local')
    subprocess.run(['go', 'build', '-ldflags=-s -w', '-o', str(CACHE / 'sizer'),
                    'tests/router-transport-size.go'], cwd=ROOT, check=True, env=env)
    subprocess.run(['go', 'test', '-c', '-tags', 'wrtflow_preview', '-ldflags=-s -w',
                    '-o', str(binary)], cwd=ROOT / 'daemon', check=True,
                   env=env)
    return binary


def prepare(g, binary):
    with tarfile.open(g.tmp / 'inputs.tar', 'a') as tar:
        tar.add(binary, arcname='preview')
        tar.add(CACHE / 'sizer', arcname='sizer')
    g.boot()
    g.install()
    g.shell('/etc/init.d/wrtflow stop && rm /tmp/new.apk')
    g.stopped()
    g.shell('mv /tmp/preview /tmp/sizer /root/ && chmod 700 /root/preview /root/sizer && mkdir -p /var/run/wrtflow')
    g.shell('ubus -v list wrtflow | grep read && ! apk info -e ucode-mod-socket')
    g.authorize()


def start(g, count, budget):
    folder = '/tmp/wf-preview-' + str(count)
    g.shell(f'mkdir -m700 {folder} && cd {folder} && '
            'ln -s "$PWD/read.sock" /var/run/wrtflow/data.sock && '
            'ln -s "$PWD/write.sock" /var/run/wrtflow/manage.sock')
    # The fixture stops on stdin EOF. Keep a private pipe open without reading the console.
    g.shell(f"cd {folder} || exit 1; sh -c 'echo $$ > writer; exec sleep 900' </dev/null | "
            f'GOMEMLIMIT={budget}MiB WRTFLOW_PREVIEW_COUNT={count} WRTFLOW_PREVIEW_DIR=$PWD /root/preview '
            '-test.run "^TestBrowserFixture$" -test.v >output 2>&1 & echo $! > pid')
    g.shell(f'cd {folder}; for i in $(seq 1 90); do grep -q WRTFLOW_PREVIEW_READY output && '
            'test -S /var/run/wrtflow/data.sock && test -S /var/run/wrtflow/manage.sock && exit 0; '
            'kill -0 $(cat pid) || break; sleep 1; done; tail output; exit 1', timeout=100)
    return folder


def finish(g, folder):
    g.shell(f'cd {folder} && kill $(cat writer) || exit 1; '
            'for i in $(seq 1 15); do grep -q "^PASS" output && ! kill -0 $(cat pid) 2>/dev/null && '
            'exit 0; sleep 1; done; tail output; exit 1')
    g.shell('cd /var/run/wrtflow && test -L data.sock && test -L manage.sock && rm data.sock manage.sock')


def memory(g):
    lines = g.shell("for n in preview rpcd ubusd uhttpd; do for p in $(pidof $n); do "
                    "awk -v n=$n '/VmHWM/{print n,$2}' /proc/$p/status; done; done; "
                    "awk '/MemAvailable/{print $1,$2}' /proc/meminfo")
    return {n: int(kb) for n, kb in (line.split() for line in lines.splitlines())}


def validate(data, method, count):
    rows = data['rows' if method == 'history.dashboard' else 'devices']
    keys = [r['key'] for r in rows if r['key'].startswith('d:')]
    expected = {f'd:02:20:26:00:{i//256:02x}:{i%256:02x}' for i in range(count)}
    if len(keys) != count or set(keys) != expected:
        raise ValueError(f'keys={len(keys)} expected={count}')
    return len(keys)


def receive(g, path, fields, row):
    if path == '/ubus/':
        result = g.rpc('wrtflow', 'read', fields)
        row['ubus'] = result[0]
        if result[0] or len(result) < 2:
            raise ValueError('ubus read failed')
        body = result[1]['response'].encode()
    else:
        code, _, body = (g.request('/api', fields) if path == '/api'
                         else g.request('/data?from=-3600&to=0&target=wan'))
        row['http'] = code
    row['bytes'] = len(body)
    return body


def measure(g, ram, count, method, args, case):
    request = compact(dict(version=1, method=method, args=args))
    fields = {'request': request}
    raw = g.shell('echo ' + shlex.quote(request) + ' | wrtflow api >/tmp/raw && '
                  'wc -c </tmp/raw && head -c 90 /tmp/raw')
    size, prefix = raw.split('\n', 1)
    if not prefix.startswith('{"version":1,"data":'):
        raise ValueError(prefix)
    ok = True
    for path in ['/ubus/', '/api'] + (['/data'] if method == 'history.dashboard' else []):
        row = dict(ram=ram, count=count, case=case, method=method, path=path, rawBytes=int(size)-1)
        start_time = time.monotonic()
        try:
            body = receive(g, path, fields, row)
            row['ms'] = round(1000*(time.monotonic()-start_time), 1)
            doc = json.loads(body)
            if 'error' in doc:
                raise ValueError(doc['error'])
            if path != '/data':
                assert doc['version'] == 1
                doc = doc['data']
            row['verified'] = validate(doc, method, count)
            assert row.get('http', 200) == 200 and row.get('ubus', 0) == 0
        except (OSError, http.client.HTTPException, AssertionError, ValueError, TypeError,
                KeyError, IndexError) as exc:
            row['failure'] = type(exc).__name__ + ' ' + str(exc)[:110]
            ok = False
        emit(**row)
    return ok


def control(g, ram):
    # This independent control runs only after the real API fixture has stopped.
    g.shell('mkdir -m700 /tmp/wf-transport && cd /tmp/wf-transport || exit 1; '
            '/root/sizer </dev/null >output 2>&1 & echo $! >pid; '
            'sleep 1; test -S size.sock && ln -s "$PWD/size.sock" /var/run/wrtflow/data.sock')

    def probe(path, size):
        req = compact(dict(version=1, method='fixture.size', args={'size': size}))
        fields = {'request': req}
        row = dict(ram=ram, control=size, path=path)
        try:
            body = receive(g, path, fields, row)
            blank = compact(dict(version=1, data=''))
            assert body == compact(dict(version=1, data='x' * (size-len(blank)))).encode()
            assert row.get('http', 200) == 200 and row.get('ubus', 0) == 0
            row['exact'] = True
        except (OSError, http.client.HTTPException, AssertionError, ValueError, TypeError,
                KeyError, IndexError) as exc:
            row['failure'] = type(exc).__name__ + ' ' + str(exc)[:110]
        emit(**row)
        return row.get('exact', False)

    for kib in (16, 256, 512, 768, 1000, 1023, 1024):
        size = kib*1024
        req = compact(dict(version=1, method='fixture.size', args={'size': size}))
        direct = g.shell('echo ' + shlex.quote(req) + ' | wrtflow api | wc -c')
        assert int(direct) == size+1, direct
        for path in ('/api', '/ubus/'):
            if not probe(path, size):
                emit(ram=ram, stoppedKiB=kib, directBytes=int(direct)-1,
                     services=g.shell('pidof rpcd; ubus -t 2 list wrtflow; free', check=False))
                return False
    g.shell('kill $(cat /tmp/wf-transport/pid)')
    return True


def exercise(g, ram, binary, budget, counts, workload_only):
    prepare(g, binary)
    ok = True
    for n in counts:
        emit(ram=ram, count=n, budgetMiB=budget)
        folder = start(g, n, budget)
        now = int(g.shell('date +%s'))
        period = {'from': now-3600, 'to': now, 'zone': 'UTC'}
        for method, args, case in [
            ('history.dashboard', {'from': -3600, 'to': 0, 'target': 'wan'}, 'hour'),
            ('devices.list', {}, 'list'),
            ('analytics.report', dict(period, keys=[]), 'hour'),
            ('analytics.report', dict(period, keys=[f'd:02:20:26:00:00:{i:02x}' for i in range(6)]), 'six')
        ]:
            ok &= measure(g, ram, n, method, args, case)
        emit(ram=ram, count=n, kib=memory(g))
        finish(g, folder)
    if not workload_only:
        ok &= control(g, ram)
    return ok


def main():
    if not __debug__:
        raise SystemExit('Assertions required')
    parser = argparse.ArgumentParser()
    parser.add_argument('--current', type=Path, default=CACHE / 'upgrade4.apk')
    parser.add_argument('--ram', type=int, choices=(128, 256))
    parser.add_argument('--budget', type=int, choices=(24, 52))
    parser.add_argument('--count', type=int, choices=(10, 80, 200, 500))
    parser.add_argument('--workload-only', action='store_true',
                        help='Run the business requests without the independent size control')
    args = parser.parse_args()
    life['firmware'](False)
    binary = build()
    emit(apk=hashlib.sha256(args.current.read_bytes()).hexdigest(),
         preview=hashlib.sha256(binary.read_bytes()).hexdigest())
    ok = True
    for ram in ([args.ram] if args.ram else [128, 256]):
        with tempfile.TemporaryDirectory(dir=CACHE) as tmp:
            g = life['Guest'](Path(tmp), ram, args.current, None)
            try:
                budget = args.budget or (24 if ram == 128 else 52)
                counts = [args.count] if args.count else [10, 80, 200, 500]
                ok &= exercise(g, ram, binary, budget, counts, args.workload_only)
            except Exception:
                if g.qemu and g.qemu.poll() is None:
                    emit(ram=ram, diagnostics=g.shell('dmesg | grep -Ei "oom|killed process" | tail -6; free', check=False))
                raise
            finally:
                g.stop()
    if not ok:
        raise SystemExit('Transport verification failed')


if __name__ == '__main__':
    main()
