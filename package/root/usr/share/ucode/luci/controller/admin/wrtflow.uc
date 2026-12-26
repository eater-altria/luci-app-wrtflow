'use strict';

import { readfile, popen } from 'fs';

function headers() {
	http.header('Cache-Control', 'private, no-store');
	http.header('X-Content-Type-Options', 'nosniff');
	http.header('Referrer-Policy', 'no-referrer');
	http.header('X-Frame-Options', 'SAMEORIGIN');
}

function valid(v, pattern, maxlen) {
	return type(v) == 'string' && length(v) <= maxlen && match(v, pattern)?.[0] == v;
}

return {
	dashboard: function() {
		headers();
		http.header('Content-Security-Policy', "default-src 'none'; script-src 'sha256-__SCRIPT_HASH__'; style-src 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'self'; base-uri 'none'; form-action 'none'");
		http.prepare_content('text/html; charset=UTF-8');
		http.write(readfile('/usr/share/wrtflow/index.html'));
	},

	data: function() {
		headers();
		http.prepare_content('application/json; charset=UTF-8');
		let from = http.formvalue('from') ?? '-600';
		let to = http.formvalue('to') ?? '0';
		let target = http.formvalue('target') ?? 'wan';

		if (http.getenv('REQUEST_METHOD') != 'GET' ||
		    !valid(from, /^-?[0-9]+$/, 11) || !valid(to, /^[0-9]+$/, 10) ||
		    !valid(target, /^(wan|devices|[id]:[a-zA-Z0-9_.:-]+)$/, 64)) {
			http.status(400, 'Bad Request');
			http.write_json({ error: 'invalid_query' });
			return;
		}

		// Every argument is restricted to a non-shell alphabet above.
		let p = popen('/usr/sbin/wrtflow query ' + from + ' ' + to + ' ' + target, 'r');
		let result = p?.read('all');
		p?.close();
		if (!length(result)) {
			http.status(503, 'Service Unavailable');
			http.write_json({ error: 'unavailable' });
			return;
		}
		http.write(result);
	}
};
