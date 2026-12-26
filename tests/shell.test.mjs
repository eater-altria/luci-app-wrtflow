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
