import assert from 'node:assert/strict'
import test from 'node:test'
import { resolveRoute } from '../web/views.js'
import { devices, interfaces } from '../web/panels.js'
import { featureHost } from '../web/host.js'

test('legacy routing and row types stay isolated', () => {
  assert.equal(resolveRoute('#devices/d:00:10').target, 'd:00:10')
  assert.equal(resolveRoute('#interfaces/d:00').target, 'wan')
  assert.equal(resolveRoute('#bad').view, 'overview')
  assert.equal(resolveRoute('#analytics/d%3A00').target, 'd:00')
  const rows = [
    { role: 'device', key: 'd:a' },
    { role: 'wan', key: 'i:w' },
    { role: 'service', key: 's:x' },
    { key: 'router' }
  ]
  assert.deepEqual(devices({ rows }), rows.slice(0, 1))
  assert.deepEqual(interfaces({ rows }), rows.slice(1, 2))
})
test('feature keeps edited DOM on refresh and cancels late mounts', async (t) => {
  globalThis.document = {
    createElement: () => ({
      remove() {
        this.removed = true
      }
    })
  }
  t.after(() => delete globalThis.document)
  const host = featureHost({ replaceChildren() {} }, async () => ({ writable: false }), assert.fail)
  let root,
    signal,
    observed,
    clean = 0
  function mount(el, ctx) {
    root = el
    signal = ctx.signal
    ctx.refresh(() => (observed = ctx.now))
    return () => clean++
  }
  await host.update(mount, { now: 1 })
  root.value = 'draft'
  await host.update(mount, { now: 2 })
  assert.equal(root.value, 'draft')
  assert.equal(observed, 2)
  host.dispose()
  assert.ok(signal.aborted && root.removed)
  let finish
  const pending = host.update(() => new Promise((resolve) => (finish = resolve)), {})
  await Promise.resolve()
  host.dispose()
  finish(() => clean++)
  await pending
  assert.equal(clean, 2)
})

import { cardValues } from '../web/overview.js'
test('summary distinguishes missing data from measured zero and calculates directional usage', () => {
  const data = { recent: { down: 6250000, up: 0 }, currentSeconds: 5 }
  const info = {
    online: 0,
    activeAlerts: 0,
    downMbps: 100,
    upMbps: 10,
    today: { covered: 5, down: 0, up: 0 },
    month: { covered: 0 }
  }
  const v = cardValues(data, info, false, false)
  assert.equal(v.today[0], '0 B')
  assert.equal(v.month[0], '—')
  assert.equal(v.online[0], 0)
  assert.equal(v.alerts[0], 0)
  assert.deepEqual(v.usage, ['↓ 10%', '↑ 0%'])
  assert.equal(cardValues({}, null, true, true).live[0], '↓ —')
})
