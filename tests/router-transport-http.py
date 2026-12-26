"""Isolate concurrent HTTP failures against a static file in the same disposable guest."""
from concurrent.futures import ThreadPoolExecutor
import http.client
from pathlib import Path
import runpy
import tempfile
import threading
import time

t = runpy.run_path(str(Path(__file__).with_name('router-transport.py')))
emit = t['emit']


def probe(g):
    g.shell('/etc/init.d/wrtflow start && echo j14 >/www/j14-probe.txt')
    pid = g.running()
    now = int(g.shell('date +%s'))

    def static():
        conn = http.client.HTTPConnection('127.0.0.1', g.port, timeout=5)
        try:
            conn.request('GET', '/j14-probe.txt')
            response = conn.getresponse()
            assert response.status == 200 and response.read(32) == b'j14\n'
        finally:
            conn.close()

    def status():
        assert 'last' in g.api('system.status')

    def dashboard():
        assert 'covered' in g.api('history.dashboard', {'from': now-300, 'to': now, 'target': 'wan'})

    def read(gate, method):
        gate.wait(5)
        try:
            method()
        except (OSError, http.client.HTTPException, KeyError, AssertionError, ValueError, RuntimeError) as exc:
            return type(exc).__name__
        return 'ok'

    failures = 0
    with ThreadPoolExecutor(2) as pool:
        for iteration in range(4):
            for pair in [(dashboard, status), (static, static)]:
                gate = threading.Barrier(2)
                jobs = [pool.submit(read, gate, method) for method in pair]
                results = [job.result() for job in jobs]
                failures += sum(result != 'ok' for result in results)
                emit(iteration=iteration, methods=[m.__name__ for m in pair], results=results)
            time.sleep(1)
    for method in (static, dashboard, status):
        method()
    emit(serial=True, samePID=g.running() == pid, errors=failures,
         diagnostics=g.shell('dmesg | grep -Ei "oom|killed process" | tail -6; free'))
    if failures or g.running() != pid:
        raise RuntimeError('concurrent HTTP control failed')


if __name__ == '__main__':
    if not __debug__:
        raise SystemExit('Assertions required')
    t['life']['firmware'](False)
    binary = t['build'](True)
    with tempfile.TemporaryDirectory(dir=t['CACHE']) as tmp:
        guest = t['life']['Guest'](Path(tmp), 128, t['CACHE'] / 'upgrade4.apk', None)
        try:
            t['prepare'](guest, binary, True)
            probe(guest)
        finally:
            guest.stop()
