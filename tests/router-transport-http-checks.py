"""HTTP controls using mock responses and local socket pairs only."""
import http.client
import json
from pathlib import Path
import runpy
import socket
import threading
import time
import unittest
from unittest.mock import Mock, patch

http_test = runpy.run_path(str(Path(__file__).with_name('router-transport-http.py')))
Guest = http_test['t']['life']['Guest']
Dual = http_test['DualGuest']
GOOD = b'{"version":1,"data":{"last":0,"covered":0}}'


class HTTPControl(unittest.TestCase):
    def setUp(self):
        self.g = Guest.__new__(Guest)
        self.g.port, self.g.cookie = 1, ''

    def test_envelope_and_legacy(self):
        self.g.request = Mock()
        for method in ('system.status', 'history.dashboard'):
            for body in (GOOD, GOOD.ljust(4 << 20)):
                self.g.request.return_value = 200, {'content-type': 'Application/JSON; charset=UTF-8'}, body
                self.assertEqual(self.g.api(method)['last'], 0)
            for value in (None, False, '0', -1, 1.5):
                body = json.dumps(dict(version=1, data=dict(last=value, covered=value))).encode()
                self.g.request.return_value = 200, {'content-type': 'application/json'}, body
                with self.assertRaises(RuntimeError):
                    self.g.api(method)
            for mime, body in [('application/jsonp', GOOD), ('application/json', GOOD.ljust(4 << 20)+b'!'),
                               ('application/json', GOOD.replace(b':1,', b':42,')),
                               ('application/json', b'{"version":1,"error":"private"}'),
                               ('text/html', b'private'), ('application/json', b'private')]:
                self.g.request.return_value = 200, {'content-type': mime}, body
                with self.assertRaises(RuntimeError) as error:
                    self.g.api(method)
                self.assertNotIn('private', str(error.exception))
        self.g.request.return_value = 200, {'content-type': 'application/json'}, b'{"covered":0}'
        self.assertEqual(self.g.json('/data?target=wan')['covered'], 0)
        self.g.request.return_value = 200, {'content-type': 'application/json'}, b'{"version":1,"data":{}}'
        self.g.token = 'fixture'
        self.assertEqual(self.g.api('config.set', {}, True), {})
        self.assertEqual(self.g.json('/session')['data'], {})

    def test_media_parameters(self):
        self.g.request = Mock()
        for media in ('application/json', 'application/json; charset=UTF-8',
                      'Application/JSON; charset="utf-8"'):
            self.g.request.return_value = 200, {'content-type': media}, GOOD
            self.assertEqual(self.g.api('system.status')['last'], 0)
        for param in ('badparam', 'charset=', 'charset="utf-8', 'charset=utf-8 bad'):
            self.g.request.return_value = 200, {'content-type': 'application/json; '+param}, GOOD
            with self.subTest(param=param), self.assertRaises(RuntimeError):
                self.g.api('system.status')

    def test_static_framing(self):
        for length, body in [(4, b'j14\n'), (5, b'j14\n'), (5, b'j14\nx')]:
            client, peer = socket.socketpair()
            connect = patch.object(http.client.HTTPConnection, 'connect', lambda conn: setattr(conn, 'sock', client))
            with client, peer, connect:
                peer.sendall(f'HTTP/1.1 200 OK\r\nContent-Length: {length}\r\n\r\n'.encode() + body)
                peer.shutdown(socket.SHUT_WR)
                exchange = http_test['t']['life']['http_exchange']
                if length == 4:
                    self.assertEqual(exchange(1, 5, 4, 'GET', '/')[2], body)
                else:
                    with self.assertRaises(RuntimeError):
                        exchange(1, 5, 4, 'GET', '/')

    def test_complete_deadline(self):
        # Each gap is shorter than the timeout. Together they exceed it.
        for method in ('GET', 'POST'):
            client, peer = socket.socketpair()
            connect = patch.object(http.client.HTTPConnection, 'connect', lambda conn: setattr(conn, 'sock', client))
            with client, peer, connect:
                client.settimeout(0.4)
                def drip():
                    try:
                        peer.recv(4096)
                        time.sleep(0.15)
                        peer.sendall(b'HTTP/1.1 200 OK\r\nConnection: close\r\nContent-Length: 4\r\n\r\n')
                        for part in (b'j', b'1', b'4', b'\n'):
                            time.sleep(0.15)
                            peer.sendall(part)
                    except OSError:
                        pass

                writer = threading.Thread(target=drip)
                writer.start()
                start = time.monotonic()
                try:
                    with self.assertRaises(TimeoutError):
                        http_test['t']['life']['http_exchange'](1, 0.4, 4, method, '/')
                    self.assertLess(time.monotonic()-start, 0.7)
                finally:
                    writer.join(2)

    def test_limits_and_headers(self):
        with patch('http.client.HTTPConnection') as conn:
            reply = conn.return_value.getresponse.return_value
            reply.length = 1
            reply.read.return_value = GOOD
            with self.assertRaises(RuntimeError):
                self.g.request('/api')
            reply.read.assert_called_once_with((4 << 20)+1)
            conn.return_value.getresponse.side_effect = http.client.BadStatusLine('private')
            with self.assertRaises(OSError) as error:
                self.g.request('/api')
            self.assertNotIn('private', str(error.exception))

    def test_forward_modes(self):
        for dual in (False, True):
            for fault in ('none', 'single', 'loss', 'serial', 'guest'):
                with self.subTest(dual=dual, fault=fault):
                    self.run_probe(dual, fault)

    def run_probe(self, dual, fault):
        g = Dual.__new__(Dual) if dual else self.g
        g.port, g.cookie = 1, ''
        if dual:
            g.other_port = 2
        g.running = lambda: 42
        guest_calls, ports = [], []

        def shell(cmd, **kwargs):
            if cmd == 'date +%s':
                return '1000'
            if cmd == '/root/http-client':
                guest_calls.append(kwargs['timeout'])
                return 'private' if fault == 'guest' else 'guest-loopback 16/16'
            return ''

        g.shell = shell
        gate = threading.Barrier(2)
        lock = threading.Lock()
        owner = self

        class Conn:
            def __init__(self, host, port, timeout):
                self.port, self.timeout = port, timeout

            def connect(self):
                self.sock = Mock()

            def request(self, verb, path, *args):
                self.api = path.endswith('/api')
                owner.assertEqual(self.timeout, 22 if self.api else 5)
                with lock:
                    i = len(ports)
                    ports.append(self.port)
                if i < 16:
                    gate.wait(2)
                if (fault == 'loss' and not i or fault == 'serial' and i == 17 or
                        fault == 'single' and i == 1 and len(set(ports[:2])) == 1):
                    raise ConnectionResetError('private')

            def getresponse(self):
                return Mock(status=200, length=0, getheaders=lambda: [('Content-Type', 'application/json')],
                            read=lambda n: GOOD if self.api else b'j14\n')

            def close(self):
                pass

        probe = http_test['probe']
        emit = Mock()
        with patch('http.client.HTTPConnection', Conn), patch.dict(
                probe.__globals__, dict(emit=emit, queue_limits=Mock(), time=Mock())):
            if fault in ('loss', 'serial') or fault == ('guest' if dual else 'single'):
                with self.assertRaises(RuntimeError) as exc:
                    probe(g)
                self.assertNotIn('private', str(exc.exception))
            else:
                probe(g)
        self.assertNotIn('private', str(emit.call_args_list))
        self.assertEqual(len(ports), 19)
        for i in range(0, 16, 2):
            self.assertEqual(set(ports[i:i+2]), {1, 2} if dual else {1})
        self.assertEqual(guest_calls, [164] if dual else [])


if __name__ == '__main__':
    unittest.main()
