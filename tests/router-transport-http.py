"""Isolate concurrent HTTP failures against a static file in the same disposable guest.

Default: two independent hostfwd listeners into one guest uhttpd, then the same
pairs on guest loopback. Pass --single-forward for the original strict negative
control without the guest helper. Both modes fail on any lost request.
"""
import argparse
import copy
from concurrent.futures import ThreadPoolExecutor
import http.client
import os
from pathlib import Path
import runpy
import socket
import subprocess
import sys
import threading
import time

t = runpy.run_path(str(Path(__file__).with_name('router-transport.py')))
emit = t['emit']


class DualGuest(t['life']['Guest']):
    def __init__(self, *args):
        # Hold one port while Guest allocates the other. Keep the original LAN,
        # isolation flags, destination, session and server identical.
        with socket.socket() as listener:
            listener.bind(('127.0.0.1', 0))
            self.other_port = listener.getsockname()[1]
            super().__init__(*args)
        lan, = [i for i, arg in enumerate(self.cmd) if arg.startswith('user,id=lan,restrict=on,')]
        forward = f'hostfwd=tcp:127.0.0.1:{self.port}-10.81.0.15:80'
        assert self.cmd[lan].endswith(',' + forward) and self.port != self.other_port
        self.cmd[lan] += f',hostfwd=tcp:127.0.0.1:{self.other_port}-10.81.0.15:80'


def queue_limits(ports):
    # Darwin reports qlen/incqlen/maxqlen. Only report our listeners, and
    # keep this diagnostic independent of the HTTP pass/fail criteria.
    if sys.platform != 'darwin':
        return
    try:
        rows = subprocess.check_output(['netstat', '-Lan', '-p', 'tcp'], text=True, timeout=5)
    except (OSError, subprocess.SubprocessError):
        return
    addresses = {f'127.0.0.1.{port}' for port in ports}
    for row in rows.splitlines():
        fields = row.split()
        if len(fields) == 2 and fields[1] in addresses:
            emit(hostListener=fields[1], queue=fields[0])


def probe(g):
    g.shell('/etc/init.d/wrtflow start && echo j14 >/www/j14-probe.txt')
    pid = g.running()
    now = int(g.shell('date +%s'))

    # One synchronized connection per listener. On macOS the QEMU user
    # network can have a listen backlog of one, even for a static GET.
    peer = copy.copy(g)
    peer.port = getattr(g, 'other_port', g.port)
    dual = isinstance(g, DualGuest)
    mode = 'dual-forward' if dual else 'single-forward'
    emit(mode=mode, hostForwards=len({g.port, peer.port}), strictSingle=not dual)
    queue_limits((g.port, peer.port))

    def static(client):
        conn = http.client.HTTPConnection('127.0.0.1', client.port, timeout=5)
        try:
            conn.request('GET', '/j14-probe.txt')
            response = conn.getresponse()
            assert response.status == 200 and response.read(32) == b'j14\n'
        finally:
            conn.close()

    def status(client):
        last = client.api('system.status')['last']
        assert type(last) is int and last >= 0

    def dashboard(client):
        data = client.api('history.dashboard', {'from': now-300, 'to': now, 'target': 'wan'})
        assert type(data['covered']) is int and data['covered'] >= 0

    def read(gate, method, client):
        try:
            if gate is not None:
                gate.wait(5)
            method(client)
        except (OSError, http.client.HTTPException, KeyError, AssertionError, ValueError, RuntimeError) as exc:
            return type(exc).__name__
        return 'ok'

    failures = 0
    with ThreadPoolExecutor(2) as pool:
        for iteration in range(4):
            for pair in [(dashboard, status), (static, static)]:
                gate = threading.Barrier(2)
                jobs = [pool.submit(read, gate, method, client) for method, client in zip(pair, (g, peer))]
                results = [job.result() for job in jobs]
                failures += sum(result != 'ok' for result in results)
                emit(mode=mode, iteration=iteration, methods=[m.__name__ for m in pair], results=results)
            time.sleep(1)
    serial = [read(None, method, g) for method in (static, dashboard, status)]
    emit(mode=mode, concurrentErrors=failures, serialResults=serial)
    failures += sum(result != 'ok' for result in serial)
    if dual:
        # Login + four concurrent API/static pairs and pauses + console margin.
        timeout = 22 + 4 * (22 + 5 + 1) + 30
        try:
            result = g.shell('/root/http-client', timeout=timeout)
        except (RuntimeError, OSError, subprocess.SubprocessError):
            emit(mode='guest-loopback', passed=False)
            raise RuntimeError('guest loopback control failed') from None
        passed = result == 'guest-loopback 16/16'
        emit(mode='guest-loopback', passed=passed, guestLoopback='guest-loopback 16/16' if passed else 'failed')
        failures += int(not passed)
    emit(mode=mode, serial=all(x == 'ok' for x in serial), samePID=g.running() == pid, errors=failures,
         diagnostics=g.shell('dmesg | grep -Ei "oom|killed process" | tail -6; free'))
    if failures or g.running() != pid:
        raise RuntimeError('concurrent HTTP control failed')


if __name__ == '__main__':
    parser = argparse.ArgumentParser(add_help=False, allow_abbrev=False)
    parser.add_argument('--single-forward', action='store_true')
    opts, remaining = parser.parse_known_args()
    sys.argv[1:] = remaining
    if '-h' in remaining or '--help' in remaining:
        print(__doc__)
    if opts.single_forward:
        t['main'](probe, fixtures=())
    else:
        t['options'](False)
        t['CACHE'].mkdir(parents=True, exist_ok=True)
        env = dict(os.environ, GOOS='linux', GOARCH='arm64', CGO_ENABLED='0',
                   GOPROXY='off', GOTOOLCHAIN='local')
        subprocess.run(['go', 'build', '-ldflags=-s -w', '-o', str(t['CACHE'] / 'http-client'),
                        'tests/router-http-client.go'], cwd=t['ROOT'], check=True, env=env, timeout=180)
        t['life']['Guest'] = DualGuest
        t['main'](probe, fixtures=('http-client',))
