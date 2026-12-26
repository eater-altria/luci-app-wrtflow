import test from 'node:test'
import assert from 'node:assert/strict'
import { connect } from '../web/api.js'

test('login redirects fail closed without following or reissuing management requests', async (t) => {
  globalThis.location = { pathname: '/cgi-bin/luci/admin/status/wrtflow' }
  const requests = []
  t.mock.method(globalThis, 'fetch', async (url, options) => {
    requests.push({ url, options })
    if (requests.length === 1)
      return Response.json({ version: 1, data: { writable: true, token: 'example' } })
    return { type: 'opaqueredirect', status: 0, headers: new Headers() }
  })
  const client = await connect()
  await assert.rejects(client.write('storage.backup'), /^Error: session$/)
  assert.equal(requests.length, 2)
  assert.equal(requests[1].options.redirect, 'manual')
  assert.equal(requests[1].url, location.pathname + '/manage')
  delete globalThis.location
})
