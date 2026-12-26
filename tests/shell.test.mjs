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

import { preferences, displayData, privateExport } from '../web/display.js'
import { stamp, setClock } from '../web/lib.js'
test('privacy omits identifiers, relays and future fields in JSON while keeping totals', () => {
  const d = {
    target: 'd:secret',
    rows: [
      {
        key: 'd:secret',
        role: 'device',
        name: 'secret',
        mac: 'secret',
        ip: 'secret',
        up: 3,
        down: 4,
        icon: 'server',
        meta: 'secret'
      }
    ],
    relays: ['secret'],
    router: 'secret',
    total: { up: 3, down: 4 },
    series: []
  }
  assert.equal(displayData({ privacy: true }, d).rows[0].icon, '')
  assert.equal(displayData({ privacy: false }, d).rows[0].icon, 'server')
  const result = privateExport(displayData({ privacy: true }, d))
  assert.doesNotMatch(JSON.stringify(result), /secret/)
  assert.equal(result.rows[0].down, 4)
  assert.equal(d.rows[0].name, 'secret')
  assert.equal(preferences({ order: ['today', 'today', 'bogus'], privacy: 'false' }).order.length, 8)
})
test('12 hour display does not change machine-readable dates', () => {
  const at = new Date(2026, 1, 3, 15, 30).getTime() / 1000
  setClock(true)
  assert.equal(stamp(at, 'hm'), '下午03:30')
  assert.equal(stamp(at, 'input'), '2026-02-03T15:30')
  assert.equal(stamp(at, 'export'), '2026-02-03 15:30:00')
  setClock(false)
})

test('overlapping refresh callbacks finish in order and skip superseded ranges', async (t) => {
  globalThis.document = { createElement: () => ({ remove() {} }) }
  t.after(() => delete globalThis.document)
  const host = featureHost({ replaceChildren() {} }, async () => ({}), assert.fail)
  const calls = []
  let release
  const mount = (_, ctx) => {
    ctx.refresh(async () => {
      calls.push(ctx.now)
      if (ctx.now === 1) await new Promise((resolve) => (release = resolve))
      calls.push(-ctx.now)
    })
  }
  await host.update(mount, { now: 0 })
  const first = host.update(mount, { now: 1 })
  await Promise.resolve()
  const second = host.update(mount, { now: 2 })
  const third = host.update(mount, { now: 3 })
  release()
  await Promise.all([first, second, third])
  assert.deepEqual(calls, [1, -1, 3, -3])
  host.dispose()
})

test('superseded analytics reads cannot publish a late response even if transport ignores abort', async (t) => {
  globalThis.document = { createElement: () => ({ remove() {} }) }
  t.after(() => delete globalThis.document)
  const calls = [],
    renders = []
  let release
  const old = new Promise((resolve) => (release = resolve))
  const host = featureHost(
    { replaceChildren() {} },
    async () => ({
      read: async (_, args) => {
        calls.push(args.from)
        if (args.from === 2) await old
        return args.from
      }
    }),
    assert.fail
  )
  function mount(_, ctx) {
    const refresh = async () => renders.push(await ctx.read('analytics.report', { from: ctx.from }))
    ctx.refresh(refresh)
    return refresh()
  }
  await host.update(mount, { from: 1, to: 10 })
  const second = host.update(mount, { from: 2, to: 10 })
  await Promise.resolve()
  const third = host.update(mount, { from: 3, to: 10 })
  await Promise.resolve()
  assert.deepEqual(calls, [1, 2, 3])
  release()
  await Promise.all([second, third])
  assert.deepEqual(renders, [1, 3])
  host.dispose()
})

test('critical storage advice takes precedence and never exposes text in privacy mode', async () => {
  const { healthTarget } = await import('../web/overview.js')
  const issues = [
    { level: 'warning', code: 'stale', message: '正在启动' },
    { level: 'critical', code: 'store', message: '无法保存' },
    { level: 'critical', code: 'migration.recoveryRequired', message: '需要核对迁移凭证' }
  ]
  const v = cardValues({}, { issues }, false, false)
  assert.equal(v.health[1], '需要核对迁移凭证')
  assert.equal(healthTarget(issues), 'settings')
  assert.equal(healthTarget([{ code: 'offload' }]), 'diagnostics')
  assert.equal(healthTarget([{ code: 'nikki.down' }]), 'integrations')
  assert.equal(healthTarget([{ code: 'quality.wanDown' }]), 'quality')
  assert.equal(healthTarget([]), 'quality')
  assert.deepEqual(cardValues({}, { issues }, false, true).health, ['3 项异常', '问题详情已隐藏'])
  assert.equal(
    cardValues({}, { issues: [{ level: 'info', message: '原目录已保留' }] }, false, false).health[0],
    '1 项提示'
  )
  assert.equal(issues[0].code, 'stale')
})
