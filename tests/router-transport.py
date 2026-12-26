#!/usr/bin/env python3
"""Measure synthetic history over the installed guest RPC stack, offline."""
import argparse
from concurrent.futures import ThreadPoolExecutor
import hashlib
import http.client
import json
import math
import os
from pathlib import Path
import re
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


def build(inject, fixtures):
    env = dict(os.environ, GOOS='linux', GOARCH='arm64', CGO_ENABLED='0',
               GOPROXY='off', GOTOOLCHAIN='local')
    if inject:
        subprocess.run(['go', 'build', '-ldflags=-s -w', '-o', str(CACHE / 'wrtflow'),
                        './daemon'], cwd=ROOT, check=True, env=env, timeout=180)
    if 'sizer' in fixtures:
        subprocess.run(['go', 'build', '-ldflags=-s -w', '-o', str(CACHE / 'sizer'),
                        'tests/router-transport-size.go'], cwd=ROOT, check=True, env=env, timeout=180)
    if 'preview' in fixtures:
        subprocess.run(['go', 'test', '-c', '-tags', 'wrtflow_preview', '-ldflags=-s -w',
                        '-o', str(CACHE / 'preview')], cwd=ROOT / 'daemon', check=True,
                       env=env, timeout=180)


def prepare(g, fixtures, inject):
    controller = 'usr/share/ucode/luci/controller/admin/wrtflow.uc'
    with tarfile.open(g.tmp / 'inputs.tar', 'a') as tar:
        if inject:
            tar.add(CACHE / 'wrtflow', arcname='wrtflow.test')
            tar.add(ROOT / 'package/root' / controller, arcname='wrtflow.uc')
        if 'preview' in fixtures:
            tar.add(ROOT / 'tests/router-transport-memory.sh', arcname='watch.sh')
        for name in fixtures:
            tar.add(CACHE / name, arcname=name)
    g.boot()
    g.install()
    g.shell('/etc/init.d/wrtflow stop && rm /tmp/new.apk')
    g.stopped()
    if inject:
        g.shell('mv /tmp/wrtflow.test /usr/sbin/wrtflow && chmod 755 /usr/sbin/wrtflow && '
                f'mv /tmp/wrtflow.uc /{controller} && /etc/init.d/rpcd restart && /etc/init.d/uhttpd restart')
        time.sleep(2)
    g.shell('ubus -v list wrtflow | grep cursor')
    for name in fixtures:
        g.shell(f'mv /tmp/{name} /root/ && chmod 700 /root/{name}')
    g.shell('mkdir -p /var/run/wrtflow')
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
            '-test.run "^TestTransportSnapshot$" -test.v >output 2>&1 & echo $! > pid')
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
    # Bracket status with stat reads. Strip the entire parenthesized comm
    # (possibly containing spaces and ')') so field 22 becomes field 20.
    lines = g.shell(
        "for n in preview rpcd ubusd uhttpd;do for p in $(pidof $n);do d=/proc/$p; "
        "awk -v n=$n -v p=$p 'FILENAME~/stat$/{if(!sub(/^.*[)] /,\"\")||NF<20)exit 1;a[++i]=$20;next}"
        "/^VmHWM:/{h=$2}/^VmRSS:/{r=$2}/^Threads:/{t=$2}"
        "END{print n,p,h,r,t,a[1],a[2]}' $d/stat $d/status $d/stat||exit 1;done;done; "
        "awk '/^MemAvailable:/{print $1,$2}' /proc/meminfo")
    processes = {name: {} for name in ('preview', 'rpcd', 'ubusd', 'uhttpd')}
    available = None
    try:
        for line in lines.splitlines():
            name, *fields = line.split()
            if name == 'MemAvailable:':
                if available is not None or len(fields) != 1:
                    raise ValueError
                available = int(fields[0])
                continue
            pid, peak, rss, threads, start, end = map(int, fields)
            if pid in processes[name] or min(pid, peak, rss, threads) <= 0 or min(start, end) < 0:
                raise ValueError
            if start != end:
                raise RuntimeError(('process identity changed during sampling', name, pid, start, end))
            processes[name][pid] = dict(starttime=start, threads=threads, vmRSSKiB=rss, vmHWMKiB=peak)
        if not available or available < 0 or not all(processes.values()):
            raise ValueError
    except (KeyError, ValueError) as exc:
        raise RuntimeError(('missing process or memory evidence', lines)) from exc
    peaks = {name: {pid: row['vmHWMKiB'] for pid, row in group.items()}
             for name, group in processes.items()}
    return peaks, available, processes


def check_memory(g, folder, ram, count, budget, initial):
    before, start_free, first = initial
    after, end_free, last = memory(g)
    changed, regressed = {}, {}
    for name, peaks in before.items():
        for pid in sorted(peaks.keys() | after[name].keys()):
            old = first[name].get(pid, {}).get('starttime')
            new = last[name].get(pid, {}).get('starttime')
            if old != new:
                changed.setdefault(name, {})[pid] = [old, new]
            elif after[name][pid] < peaks[pid]:
                regressed.setdefault(name, {})[pid] = peaks[pid] - after[name][pid]
    report = dict(ram=ram, count=count, budgetMiB=budget, freeKiB=[start_free, end_free],
                  peakKiB=after, processBefore=first, processAfter=last,
                  identityChanged=changed, hwmRegression=regressed)
    if regressed:
        # Record the original failure before any further guest I/O.
        emit(**report, phase="beforeDiagnostic")
        try:
            _, free, processes = memory(g)
            report['diagnostic'] = dict(freeKiB=free, processes=processes)
        except (RuntimeError, OSError, ValueError) as exc:
            report['diagnostic'] = dict(error=str(exc))
    stats = g.shell(f"cd {folder} && kill -0 $(cat watch.pid) && touch stop-watch && "
                    "test ! -s watch.err && "
                    "awk 'NR==1||$1<low{low=$1} END{print NR,low}' mem.log")
    samples, minimum = map(int, stats.split())
    minimum = min(start_free, minimum, end_free)
    oom = g.shell("dmesg | grep -Ei 'oom-kill|out of memory|killed process' | tail -4")
    emit(**report, samples=samples, minimumKiB=minimum, oom=oom)
    if samples < 6 or minimum < 1024 or oom:
        raise RuntimeError(('insufficient sampling, memory or OOM', samples, minimum, oom))
    if changed or regressed:
        failures = []
        if changed:
            failures.append(('process identity changed', changed))
        if regressed:
            failures.append(('VmHWM regression (KiB)', regressed))
        raise RuntimeError(failures)


def volume(row):
    values = row['down'], row['up']
    if not all(type(v) is int and v > 0 for v in values) or row.get('total', sum(values)) != sum(values):
        raise ValueError(('invalid byte totals', values))
    return values


def curve(points, start, end, size, covered):
    cursor = start
    sums = [0, 0, 0]
    for a, b, down, up, seconds in points:
        if not (a == cursor < b <= end and 0 <= seconds <= b-a and min(down, up) >= 0):
            raise ValueError(('invalid point', a, b, seconds))
        cursor = b
        for i, value in enumerate((down, up, seconds)):
            sums[i] += value
    if cursor != end or sums != [*size, covered] or not 3500 <= covered <= end-start:
        raise ValueError(('curve disagrees with totals', start, end, cursor, sums, size, covered))


def fixture_name(index):
    labels = ('家庭存储', '书房电脑', '客厅电视', '游戏主机', '平板电脑', '影音服务器',
              '智能音箱', '楼上接入点', '工作手机', '打印机')
    if index < len(labels):
        return labels[index]
    if index == 10:
        return '书房的超长设备名称－' + 'LongDevice' * 6
    return f'家庭终端 {index+1:03d}'


def validate(data, method, count, args, history=None, *, epoch=None):
    rows = data['rows' if method == 'history.dashboard' else 'devices']
    devices = {r['key']: r for r in rows if r['key'].startswith('d:')}
    expected = [f'd:02:20:26:00:{i//256:02x}:{i%256:02x}' for i in range(count)]
    if (set(devices) != set(expected) or len({r['key'] for r in rows}) != len(rows)
            or (method != 'history.dashboard' and len(rows) != count)):
        raise ValueError(f'keys={len(devices)} expected={count}')
    amounts = {}
    for i, key in enumerate(expected):
        row = devices[key]
        if row['name'] != fixture_name(i):
            raise ValueError('wrong device name ' + key)
        if method == 'devices.list':
            # Every fixture device is observed on every tick. First evidence
            # is the end of the first three-hour frame, not its start.
            first, last = row['first'], row['last']
            if epoch is not None and (first != epoch - 35*86400 + 3*3600 or last < epoch):
                raise ValueError('wrong first or last observation ' + key)
            if row['fresh'] is not (0 <= last - first < 86400):
                raise ValueError('wrong fresh flag ' + key)
            ips = {a['ip'] for a in row['addresses'] if a['key'] == key}
            if (row['members'] != [key] or row['state'] != 'online' or
                    not 0 < row['first'] <= row['last'] or not 0 < row['online'] <= row['known'] or
                    ips != {f'192.0.{2+i//240}.{2+i%240}', f'2001:db8::{i+1:x}'}):
                raise ValueError('bad device ' + key)
        elif method == 'history.dashboard':
            if row['role'] != 'device' or row['mac'] != key[2:]:
                raise ValueError('bad ranking ' + key)
            volume(row)
        elif not 3500 <= row['covered'] <= 3600 or not 0 < row['sharePct'] <= 100:
            raise ValueError('bad analysis ' + key)
        else:
            amounts[key] = sum(volume(row['bytes']))
    if method == 'devices.list':
        if not devices[expected[0]]['profile']['pinned'] or devices[expected[0]]['group'] != '影音':
            raise ValueError('fixture profile missing')
        return count

    start, end = args['from'], args['to']
    if method == 'history.dashboard':
        by_key = {r['key']: r for r in rows}
        if (data['from'], data['to'], data['target']) != (start, end, 'wan'):
            raise ValueError('wrong dashboard window')
        if volume(data['total']) != volume(by_key['i:ppp-demo']) or not 3500 <= data['clientSeconds'] <= 3600:
            raise ValueError('WAN interface or client coverage missing')
        curve(data['series'], start, min(end, data['last']), volume(data['total']), data['covered'])
        for direction in ('down', 'up'):
            # Edge frames are prorated independently for each key.
            family = sum(by_key[k][direction] for k in ('ipv4', 'ipv6'))
            ranked = sum(row[direction] for row in devices.values())
            if abs(family-ranked) > 2*(count+2):
                raise ValueError(('device/family mismatch', direction, family, ranked))
        if history is not None:
            reference = {key: (start, end, *volume(row)) for key, row in devices.items()}
            if history and history != reference:
                raise ValueError('dashboard paths disagree')
            history.update(reference)
    else:
        # Shares use all measured devices, not WAN bytes or only selected lines.
        denominator = sum(amounts.values())
        for key, amount in amounts.items():
            share = devices[key]['sharePct']
            if type(share) not in (int, float) or not math.isclose(
                    share, 100*amount/denominator, rel_tol=1e-10, abs_tol=1e-12):
                raise ValueError('wrong device share ' + key)
        # Check attribution independently of the report's own summaries and lines.
        if not history or history.keys() != devices.keys():
            raise ValueError('missing dashboard device reference')
        for key, row in devices.items():
            if history[key] != (start, end, *volume(row['bytes'])):
                raise ValueError('dashboard device mismatch ' + key)
        current = data['current']
        if (current['from'], current['to'], data['zone']) != (start, end, args['zone']):
            raise ValueError('wrong analytics window')
        lines = {line['key']: line for line in data['lines']}
        if len(lines) != len(data['lines']) or set(lines) != {'wan', *args['keys']}:
            raise ValueError('missing or duplicate selected lines')
        for key, line in lines.items():
            if key != 'wan' and line.get('name') != devices[key]['name']:
                raise ValueError('wrong curve name ' + key)
            summary = current if key == 'wan' else devices[key]
            curve(line['points'], start, end, volume(summary['bytes']), summary['covered'])
        for direction in ('down','up'):
            if abs(current['average'][direction]*current['covered']-current['bytes'][direction]) > 1:
                raise ValueError('wrong analytics average')
    return count


def receive(g, path, fields, row):
    if path == '/ubus/':
        parts = []
        total = 0
        while True:
            result = g.rpc('wrtflow', 'read', fields)
            row['ubus'] = result[0]
            if result[0] or len(result) < 2:
                raise ValueError('ubus read failed')
            part = result[1]
            if not isinstance(part.get('response'), str):
                raise ValueError('invalid ubus chunk')
            raw = part['response'].encode()
            total += len(raw)
            if not 0 < len(raw) <= 320*1024 or total > 2*1024*1024 or len(parts) >= 7:
                raise ValueError('ubus response exceeds chunk limits')
            # Approximate the JSON envelope separately from the raw UTF-8 bytes.
            if len(json.dumps(part, ensure_ascii=False, separators=(',', ':')).encode()) >= 800*1024:
                raise ValueError('oversized ubus envelope')
            parts.append(raw)
            cursor = part.get('next')
            if cursor is None or cursor == '':
                break
            if len(parts) == 7 or not isinstance(cursor, str) or not re.fullmatch('[a-f0-9]{48}', cursor):
                raise ValueError('invalid ubus continuation')
            fields = {'cursor': cursor}
        row['parts'] = len(parts)
        body = b''.join(parts)
    else:
        code, _, body = (g.request('/api', fields) if path == '/api'
                         else g.request('/data?from={from}&to={to}&target=wan'.format(
                             **json.loads(fields['request'])['args'])))
        row['http'] = code
    row['bytes'] = len(body)
    return body


def verify_snapshot(g, epoch):
    status = compact(dict(version=1, method='system.status', args={}))
    last = int(g.shell('echo ' + shlex.quote(status) + " | wrtflow api | jsonfilter -e '@.data.last'"))
    if last != epoch:
        raise ValueError(('transport snapshot moved', epoch, last))


def measure(g, ram, count, method, args, case, history, epoch):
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
            if method == 'devices.list' and any(device['last'] != epoch for device in doc['devices']):
                raise ValueError('device observation moved outside snapshot')
            row['verified'] = validate(doc, method, count, args, history, epoch=epoch)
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

    def probe(path, size, unicode=False):
        req = compact(dict(version=1, method='fixture.size', args={'size': size, 'unicode': unicode}))
        fields = {'request': req}
        row = dict(ram=ram, control=size, path=path, unicode=unicode)
        try:
            body = receive(g, path, fields, row)
            blank = compact(dict(version=1, data=''))
            if unicode:
                unit = '流量🌐'.encode()
                copies, extra = divmod(size-len(blank), len(unit))
                assert body == blank[:-2].encode() + unit * copies + b'x' * extra + b'"}'
            else:
                assert body == compact(dict(version=1, data='x' * (size-len(blank)))).encode()
            assert row.get('http', 200) == 200 and row.get('ubus', 0) == 0
            row['exact'] = True
        except (OSError, http.client.HTTPException, AssertionError, ValueError, TypeError,
                KeyError, IndexError) as exc:
            row['failure'] = type(exc).__name__ + ' ' + str(exc)[:110]
        emit(**row)
        return row.get('exact', False)

    sizes = (16, 256, 512, 768, 1000, 1023, 1024, 1536, 2048, 16)
    for kib in sizes:
        size = kib*1024
        req = compact(dict(version=1, method='fixture.size', args={'size': size}))
        direct = g.shell('echo ' + shlex.quote(req) + ' | wrtflow api | wc -c')
        assert int(direct) == size+1, direct
        for path in ('/api', '/ubus/'):
            if not probe(path, size):
                emit(ram=ram, stoppedKiB=kib, directBytes=int(direct)-1,
                     services=g.shell('pidof rpcd; ubus -t 2 list wrtflow; free', check=False))
                return False
    for path in ('/api', '/ubus/'):
        assert probe(path, 1024*1024, unicode=True)
    # Native replies have no continuation contract. A large write is never retried.
    native = g.rpc('wrtflow', 'read', {'method': 'fixture.size', 'args': {'size': 1048576}})
    assert native == [0, {'version': 1, 'error': 'response_limit'}], native[0]
    g.shell('ln -s /tmp/wf-transport/size.sock /var/run/wrtflow/manage.sock')
    request = compact(dict(version=1, method='fixture.size', args={'size': 1048576}))
    code, _, body = g.request('/manage', {'request': request, 'token': g.token})
    assert code == 200 and json.loads(body) == {'version': 1, 'error': 'response_limit'}
    for path in ('/api', '/ubus/'):
        assert probe(path, 16*1024)
    calls = int(g.shell('wc -l </tmp/wf-transport/output'))
    assert calls == 3 * len(sizes) + 6, calls
    g.shell('test -z "$(find /var/run/wrtflow -name \'.rpc-*\')"')
    emit(ram=ram, fixtureCalls=calls, nativeLimit=True, manageLimit=True)
    g.shell('kill $(cat /tmp/wf-transport/pid)')
    return True


def live_service(g, ram):
    """Sample and persist traffic in the real service before installing any synthetic sockets."""
    g.shell('/etc/init.d/wrtflow start')
    original = g.running()
    first = g.api('system.status')['last']
    deadline = time.monotonic()+40
    with ThreadPoolExecutor(2) as pool:
        while time.monotonic() < deadline:
            a = pool.submit(g.query, -300)
            b = pool.submit(g.api, 'system.status')
            report, status = a.result(), b.result()
            emit(ram=ram, liveLast=status['last'], covered=report['covered'])
            if (report['covered'] >= 10 and status['last'] >= first+10 and
                    report['last'] >= first+10):
                break
            time.sleep(2)
        else:
            raise RuntimeError('no sustained live WAN coverage')
    assert g.running() == original
    end = report['to']
    window = {'from': end-300, 'to': end, 'target': 'wan'}
    saved = g.api('history.dashboard', window)
    job = g.api('storage.backup', write=True)
    assert job['accepted'] and job['jobId']
    for _ in range(30):
        state = g.api('storage.status')
        match = next((item for item in state['jobs'] or [] if item['jobId'] == job['jobId']), None)
        if match and match['result'] != 'running':
            break
        time.sleep(.5)
    assert (match and match['op'] == 'backup' and match['result'] == 'ok' and
            state['bytes'] > 0 and state['lastSave'] >= end and state['backups']), 'backup did not persist'
    assert g.running() == original
    g.shell('/etc/init.d/wrtflow stop')
    g.stopped()
    g.shell('/etc/init.d/wrtflow start')
    restarted = g.running()
    assert restarted != original
    for _ in range(20):
        loaded = g.api('history.dashboard', window)
        if loaded['covered'] >= saved['covered']:
            break
        time.sleep(.5)
    assert (loaded['covered'] == saved['covered'] >= 10 and loaded['total'] == saved['total'] and
            g.api('storage.status')['lastSave'] >= state['lastSave']), 'history changed on restart'
    emit(ram=ram, live=True, pids=[original, restarted], covered=saved['covered'], saved=state['bytes'],
         total=saved['total'])
    g.shell('/etc/init.d/wrtflow stop')
    g.stopped()


def exercise(g, ram, budget, counts, workload_only):
    live_service(g, ram)
    ok = True
    for n in counts:
        emit(ram=ram, count=n, budgetMiB=budget)
        folder = start(g, n, budget)
        epoch = int(g.shell(f"awk '/^WRTFLOW_PREVIEW_EPOCH /{{print $2}}' {folder}/output"))
        initial = memory(g)
        g.shell(f'cd {folder} || exit 1; sh /tmp/watch.sh </dev/null >>mem.log 2>watch.err & echo $! >watch.pid')
        verify_snapshot(g, epoch)
        now = epoch
        history = {}
        period = {'from': now-3600, 'to': now, 'zone': 'UTC'}
        for method, args, case in [
            ('history.dashboard', {'from': now-3600, 'to': now, 'target': 'wan'}, 'hour'),
            ('devices.list', {}, 'list'),
            ('analytics.report', dict(period, keys=[]), 'hour'),
            ('analytics.report', dict(period, keys=[f'd:02:20:26:00:00:{i:02x}' for i in range(6)]), 'six')
        ]:
            ok &= measure(g, ram, n, method, args, case, history, epoch)
            g.shell(f"awk '/MemAvailable/{{print $2}}' /proc/meminfo >>{folder}/mem.log")
        if n == 500:
            args = {'from': now-3600, 'to': now, 'target': 'wan'}
            # Start both reads in the guest, independently of host forwarding.
            queries = [compact(dict(version=1, method=method, args=params))
                       for method, params in [('history.dashboard', args), ('devices.list', {})]]
            cmd = 'echo ' + shlex.quote(queries[0]) + ' | wrtflow api >a.json & p=$!; '
            cmd += 'echo ' + shlex.quote(queries[1]) + ' | wrtflow api >b.json && wait $p'
            g.shell(f'cd {folder} || exit 1; ' + cmd)
            for name, field in [('a','rows'), ('b','devices')]:
                entries = g.shell(f"jsonfilter -i {folder}/{name}.json -e '@.data.{field}[*].key' | grep -c '^d:'")
                assert int(entries) == n, (field, entries)
            emit(ram=ram, count=n, concurrent=2)
        verify_snapshot(g, epoch)
        check_memory(g, folder, ram, n, budget, initial)
        finish(g, folder)
    if not workload_only:
        ok &= control(g, ram)
    return ok


DEFAULT_APK = ROOT / f'dist/luci-app-wrtflow-{life["CURRENT"]}.aarch64_generic.apk'


def options(workload, argv=None):
    parser = argparse.ArgumentParser()
    parser.add_argument('--current', type=Path, default=DEFAULT_APK, help=f'ARM64 APK (default: {DEFAULT_APK})')
    parser.add_argument('--ram', type=int, choices=(128, 256), default=256, help='Guest MiB (default: 256)')
    parser.add_argument('--inject', action='store_true',
                        help='Replace only the guest CLI/plugin and controller from this checkout')
    if workload:
        parser.add_argument('--budget', type=int, choices=(24, 52))
        parser.add_argument('--count', type=int, choices=(10, 80, 200, 500))
        parser.add_argument('--workload-only', action='store_true',
                            help='Run the business requests without the independent size control')
    return parser.parse_args(argv)


def main(probe=None, fixtures=('preview', 'sizer')):
    if not __debug__:
        raise SystemExit('Assertions required')
    args = options(probe is None)
    if not args.current.is_file():
        raise SystemExit(f'Missing ARM64 APK: {args.current} (use --current FILE)')
    life['firmware'](False)
    build(args.inject, fixtures)
    ram = args.ram
    emit(ram=ram, apk=hashlib.sha256(args.current.read_bytes()).hexdigest(), injected=args.inject,
         **{name: hashlib.sha256((CACHE / name).read_bytes()).hexdigest() for name in fixtures})
    with tempfile.TemporaryDirectory(dir=CACHE) as tmp:
        g = life['Guest'](Path(tmp), ram, args.current, None)
        try:
            prepare(g, fixtures, args.inject)
            if probe is not None:
                probe(g)
                return
            budget = args.budget or (24 if ram == 128 else 52)
            counts = [args.count] if args.count else [10, 80, 200, 500]
            if not exercise(g, ram, budget, counts, args.workload_only):
                raise SystemExit('Transport verification failed')
        except Exception:
            if g.qemu and g.qemu.poll() is None:
                emit(ram=ram, services=g.shell('pidof uhttpd rpcd wrtflow; logread -e wrtflow | tail -5; logread -e uhttpd | tail -4', check=False))
                emit(ram=ram, diagnostics=g.shell('dmesg | grep -Ei "oom|killed process" | tail -6; free', check=False))
            raise
        finally:
            g.stop()


if __name__ == '__main__':
    main()
