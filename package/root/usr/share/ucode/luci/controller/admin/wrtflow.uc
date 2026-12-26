'use strict';

import { readfile } from 'fs';

function headers() {
	http.header('Cache-Control', 'private, no-store');
	http.header('X-Content-Type-Options', 'nosniff');
	http.header('Referrer-Policy', 'no-referrer');
	http.header('X-Frame-Options', 'SAMEORIGIN');
}

function valid(v, pattern, maxlen) {
	return type(v) == 'string' && length(v) <= maxlen && match(v, pattern)?.[0] == v;
}

function writable() {
	return !!ctx.authsession && ('write' in ctx.authacl?.['access-group']?.['luci-app-wrtflow-manage']);
}

function fail(code, reason) {
	http.status(code, reason);
	http.prepare_content('application/json; charset=UTF-8');
	http.write_json({ version: 1, error: code == 403 ? 'forbidden' : code == 400 ? 'invalid_arguments' : 'unavailable' });
}

// Prefer direct, bounded Unix socket I/O. Stock images without the socket
// extension can use the rpcd bridge. Never replay a possibly executed write.
function exchange(payload, write) {
	let sock;
	try {
		let lib;
		try { lib = require('socket'); } catch (e) { lib = null; }
		if (!lib) {
			// Local ubus.call does not add the authenticated HTTP session.
			let sid = ctx.authsession;
			if (!valid(sid, /^[a-f0-9]{32}$/, 32))
				return null;
			let reply = ubus.call('wrtflow', write ? 'manage' : 'read', { request: payload, ubus_rpc_session: sid });
			let chunks = [], total = 0;
			while (type(reply?.response) == 'string' && length(reply.response)) {
				total += length(reply.response);
				if (total > 2097152 || length(chunks) >= 7)
					return null;
				push(chunks, reply.response);
				if (reply.next == null || reply.next === '')
					return join('', chunks);
				if (write || length(chunks) >= 7 || !valid(reply.next, /^[a-f0-9]{48}$/, 48))
					return null;
				reply = ubus.call('wrtflow', 'read', { cursor: reply.next, ubus_rpc_session: sid });
			}
			return null;
		}

		sock = lib.connect({ path: write ? '/var/run/wrtflow/manage.sock' : '/var/run/wrtflow/data.sock' }, null, null, 1000);
		if (!sock)
			return null;
		if (!sock.setopt(lib.SOL_SOCKET, lib.SO_SNDTIMEO, { sec: 2, usec: 0 }) ||
		    !sock.setopt(lib.SOL_SOCKET, lib.SO_RCVTIMEO, { sec: write ? 15 : 6, usec: 0 })) {
			sock.close();
			return null;
		}
		payload += '\n';
		if (sock.send(payload) != length(payload)) {
			sock.close();
			return null;
		}
		let parts = [], size = 0;
		while (size <= 2097152) {
			let part = sock.recv(16384);
			if (!length(part))
				break;
			push(parts, part);
			size += length(part);
			if (substr(part, -1) == '\n')
				break;
		}
		sock.close();
		return (size <= 2097153 && length(parts) && substr(parts[-1], -1) == '\n') ? join('', parts) : null;
	} catch (e) {
		sock?.close();
		return null;
	}
}

function query(method, args) {
	let data = exchange(sprintf('%J', { version: 1, method, args }), false);
	if (type(data) != 'string')
		return null;
	try { return json(data); } catch (e) { return null; }
}

function dispatch(write) {
	headers();
	if (write && (!writable() || http.getenv('REQUEST_METHOD') != 'POST' || !ctx.authtoken ||
	    http.formvalue('token') != ctx.authtoken))
		return fail(403, 'Forbidden');

	let req;
	if (!write && http.getenv('REQUEST_METHOD') == 'GET') {
		let name = http.formvalue('method');
		let args = http.formvalue('args') ?? '{}';
		if (!valid(name, /^[a-z]+\.[a-z][a-zA-Z0-9_]*$/, 56) || type(args) != 'string' || length(args) > 4096)
			return fail(400, 'Bad Request');
		try { req = sprintf('%J', { version: 1, method: name, args: json(args) }); }
		catch (e) { return fail(400, 'Bad Request'); }
	}
	else if (http.getenv('REQUEST_METHOD') == 'POST') {
		req = http.formvalue('request');
	}
	if (type(req) != 'string' || !length(req) || length(req) > 73728)
		return fail(400, 'Bad Request');

	let data = exchange(req, write);
	if (!length(data))
		return fail(503, 'Service Unavailable');
	http.prepare_content('application/json; charset=UTF-8');
	http.write(data);
}

return {
	dashboard: function() {
		headers();
		http.header('Content-Security-Policy', "default-src 'none'; script-src 'sha256-__SCRIPT_HASH__'; style-src 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'self'; base-uri 'none'; form-action 'none'");
		http.prepare_content('text/html; charset=UTF-8');
		http.write(readfile('/usr/share/wrtflow/index.html'));
	},

	session: function() {
		headers();
		if (http.getenv('REQUEST_METHOD') != 'GET')
			return fail(400, 'Bad Request');
		let edit = writable();
		http.prepare_content('application/json; charset=UTF-8');
		http.write_json({ version: 1, data: { writable: edit, token: edit ? ctx.authtoken : null } });
	},

	api: function() { dispatch(false); },
	manage: function() { dispatch(true); },

	metrics: function() {
		headers();
		if (http.getenv('REQUEST_METHOD') != 'GET')
			return fail(400, 'Bad Request');
		let result = query('integrations.metrics', {});
		if (type(result?.data) != 'string')
			return fail(503, 'Service Unavailable');
		http.prepare_content('text/plain; version=0.0.4; charset=utf-8');
		http.write(result.data);
	},

	events: function() {
		headers();
		let after = http.getenv('HTTP_LAST_EVENT_ID') ?? http.formvalue('after') ?? '0';
		if (http.getenv('REQUEST_METHOD') != 'GET' || !valid(after, /^[0-9]+$/, 16))
			return fail(400, 'Bad Request');
		let result = query('events.list', { after: +after, wait: 3 });
		http.prepare_content('text/event-stream; charset=UTF-8');
		http.write('retry: 1500\n\n');
		if (result?.data?.reset)
			http.write('event: reset\nid: 0\ndata: {}\n\n');
		for (let event in (result?.data?.events ?? []))
			http.write(sprintf('id: %d\ndata: %J\n\n', event.id, event));
	},

	data: function() {
		headers();
		let from = http.formvalue('from') ?? '-600';
		let to = http.formvalue('to') ?? '0';
		let target = http.formvalue('target') ?? 'wan';
		if (http.getenv('REQUEST_METHOD') != 'GET' ||
		    !valid(from, /^-?[0-9]+$/, 11) || !valid(to, /^[0-9]+$/, 10) ||
		    !valid(target, /^(wan|devices|[id]:[a-zA-Z0-9_.:-]+)$/, 64)) {
			http.status(400, 'Bad Request');
			http.prepare_content('application/json; charset=UTF-8');
			http.write_json({ error: 'invalid_query' });
			return;
		}
		let result = query('history.dashboard', { from: +from, to: +to, target });
		if (!result)
			return fail(503, 'Service Unavailable');
		http.prepare_content('application/json; charset=UTF-8');
		http.write_json(result.data ?? result);
	}
};
