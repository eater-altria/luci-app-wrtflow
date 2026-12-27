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

test('configuration revisions belong to one page and cannot move with a stale read', async (t) => {
  globalThis.location = { pathname: '/cgi-bin/luci/admin/status/wrtflow' }
  t.after(() => delete globalThis.location)
  const commands = []
  let release
  let index = 0
  t.mock.method(globalThis, 'fetch', async (_url, { body }) => {
    const json = (data) => Response.json({ version: 1, data })
    if (!body) return json({ writable: true, token: 'test' })
    const { method, args } = JSON.parse(body.get('request'))
    commands.push([method, args])
    if (method === 'config.get' && ++index === 2)
      await new Promise((resolve) => {
        release = resolve
      })
    return json({ config: {}, revision: 'ver' + commands.length })
  })
  const api = await connect()
  const a = await api.config('storage')
  assert.equal(api.revision('storage'), 'ver1')
  const old = api.config('storage')
  await api.config('storage')
  release()
  await assert.rejects(old, /config_changed/)
  assert.equal(api.revision('storage', a), 'ver1')
  assert.equal(api.revision('storage'), 'ver3')
  await api.write('storage.maintain', { confirm: 'maintain' })
  assert.equal(commands.at(-1)[1].revision, 'ver3')
  await api.save('storage', { days: 120 }, api.revision('storage', a))
  assert.equal(commands.at(-1)[1].revision, 'ver1')
  await api.config('integrations')
  const publicConfig = { mqtt: { url: '********' } }
  await api.save('integrations', publicConfig)
  assert.deepEqual(commands.at(-1)[1], { module: 'integrations', config: publicConfig, revision: 'ver6' })
  await api.write('integrations.confirmCleanup', { confirm: 'verified', ref: 'abc' })
  assert.equal(commands.at(-1)[1].revision, 'ver7')
  assert.equal(api.revision('storage'), 'ver5')
  await api.save('storage', a)
  assert.equal(commands.at(-1)[1].revision, 'ver1')
  const oldEditor = await api.config('integrations')
  const first = api.revision('integrations', oldEditor)
  await api.config('integrations')
  oldEditor.mqtt = { cleanup: true }
  await api.save('integrations', oldEditor)
  assert.equal(commands.at(-1)[1].revision, first)
  for (const method of [
    'quality.speedRun',
    'quality.speedInstall',
    'quality.speedServers',
    'quality.speedCancel',
    'alerts.test',
    'alerts.mute',
    'alerts.ack'
  ]) {
    const module = method.split('.')[0]
    const config = await api.config(module)
    await api.write(method)
    assert.equal(commands.at(-1)[1].revision, api.revision(module, config))
  }
  const next = await connect()
  assert.equal(next.revision('integrations'), undefined)
})
