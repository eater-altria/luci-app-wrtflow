"""Observe actual rpcd stdin in a disposable 256 MiB guest. Never log session IDs."""
import copy
import hashlib
import json
from pathlib import Path
import runpy
import shlex
import tempfile

t = runpy.run_path(str(Path(__file__).with_name('router-transport.py')))
compact, emit = t['compact'], t['emit']
size = 1048576
req = compact(dict(version=1, method='fixture.size', args={'size': size}))
blank = compact(dict(version=1, data=''))
expected = compact(dict(version=1, data='x' * (size-len(blank)))).encode()


def start(g):
    g.shell('mkdir -m700 /tmp/wf-transport && cd /tmp/wf-transport || exit 1; '
            '/root/sizer </dev/null >output 2>&1 & echo $! >pid; '
            'sleep 1; test -S size.sock && ln -s "$PWD/size.sock" /var/run/wrtflow/data.sock')
    # Pass stdin through unchanged. Only record a digest for this private probe.
    g.shell('cp /usr/libexec/rpcd/wrtflow /tmp/wf-transport/original')
    wrapper = """#!/bin/sh
if [ "$1" = call ]; then
  body=$(cat)
  sid=$(printf %s "$body" | jsonfilter -e @.ubus_rpc_session)
  printf %s "$sid" | sha256sum >>/tmp/wf-transport/seen
  printf %s "$body" | /usr/sbin/wrtflow rpcd "$@"
  exit $?
fi
exec /usr/sbin/wrtflow rpcd "$@"
"""
    g.shell("printf %b " + shlex.quote(wrapper.replace('\n', '\\n')) +
            " >/usr/libexec/rpcd/wrtflow")


def luci(g):
    g.shell(': >/tmp/wf-transport/seen')
    code, _, body = g.request('/api', {'request': req})
    assert code == 200 and body == expected, (code, len(body))
    seen = g.shell('cat /tmp/wf-transport/seen').splitlines()
    digest = hashlib.sha256(g.cookie.split('=', 1)[1].encode()).hexdigest()
    empty = hashlib.sha256(b'').hexdigest()
    return ['bound' if s.split()[0] == digest else 'missing' if s.split()[0] == empty else 'other'
            for s in seen]


def probe(g):
    start(g)
    b = copy.copy(g)
    b.login()
    assert g.cookie and b.cookie and g.cookie != b.cookie
    paths = [luci(client) for client in (g, b)]
    emit(luci=paths)
    assert paths == [['bound'] * 4] * 2, paths
    g.shell('cp /tmp/wf-transport/original /usr/libexec/rpcd/wrtflow')
    fields = {'request': req}
    status, first = g.rpc('wrtflow', 'read', fields)
    assert status == 0 and len(first['next']) == 48
    cursor = {'cursor': first['next']}
    rejected = b.rpc('wrtflow', 'read', cursor)
    assert rejected == [0, {'error': 'unavailable'}] or rejected == [6]
    local = g.shell('ubus call wrtflow read ' + shlex.quote(compact(cursor)))
    assert json.loads(local) == {'error': 'unavailable'}
    emit(crossSessionDenied=True, localDenied=True)
    row = {}
    tail = t['receive'](g, '/ubus/', cursor, row)
    assert first['response'].encode()+tail == expected and row['parts'] == 3
    emit(ownerResumed=True)

    # Unauthenticated local ubus is a separate, trusted guest-only namespace.
    directory = 'cd /tmp/wf-transport && '
    g.shell(directory + 'ubus call wrtflow read ' + shlex.quote(compact(fields)) + ' >part')
    for index in range(4):
        g.shell(directory + "jsonfilter -i part -e @.response | tr -d '\\n' >>joined")
        if index < 3:
            g.shell(directory + 'next=$(jsonfilter -i part -e @.next) && test -n "$next" && '
                    'ubus call wrtflow read "{\\"cursor\\":\\"$next\\"}" >part')
    assert g.shell(directory + 'sha256sum joined').split()[0] == hashlib.sha256(expected).hexdigest()
    emit(localExact=True)

    # A real closed stdout pipe must not kill the plugin before rollback.
    command = "echo " + shlex.quote(compact(fields)) + " | wrtflow rpcd call read | head -c 1 >/dev/null"
    g.shell('for i in 1 2 3; do ' + command + '; done')
    assert g.shell('find /var/run/wrtflow -name ".rpc-*"') == ''
    # Also break a continuation after the plugin has renamed the snapshot.
    g.shell(directory + 'ubus call wrtflow read ' + shlex.quote(compact(fields)) + ' >part')
    g.shell(directory + 'next=$(jsonfilter -i part -e @.next) && test -n "$next" && '
            'echo "{\\"cursor\\":\\"$next\\"}" | wrtflow rpcd call read | head -c 1 >/dev/null')
    assert g.shell('find /var/run/wrtflow -name ".rpc-*"') == ''
    g.shell('ln -s /tmp/wf-transport/size.sock /var/run/wrtflow/manage.sock')
    code, _, body = g.request('/manage', dict(fields, token=g.token))
    assert code == 200 and json.loads(body) == {'version': 1, 'error': 'response_limit'}
    assert int(g.shell('wc -l </tmp/wf-transport/output')) == 9
    emit(noLeaks=True, manageOnce=True)


if __name__ == '__main__':
    if not __debug__:
        raise SystemExit('Assertions required')
    t['life']['firmware'](False)
    binary = t['build'](True)
    with tempfile.TemporaryDirectory(dir=t['CACHE']) as tmp:
        guest = t['life']['Guest'](Path(tmp), 256, t['CACHE'] / 'upgrade4.apk', None)
        try:
            t['prepare'](guest, binary, True)
            probe(guest)
        finally:
            guest.stop()
