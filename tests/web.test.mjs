import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import {
  csv,
  deviceIcon,
  esc,
  datesFor,
  quickDates,
  slicesFor,
  quantity,
  format,
  percent,
  sortRows,
  stamp
} from '../web/lib.js'
import { plotModel, smooth } from '../web/chart.js'
import { fixture } from '../tools/preview.mjs'
import { relaySummary } from '../web/panels.js'

test('sessions created before the upgrade can open settings without acquiring write access', () => {
  const config = (file) =>
    JSON.parse(readFileSync(new URL('../package/root/usr/share/' + file, import.meta.url), 'utf8'))
  const menu = config('luci/menu.d/luci-app-wrtflow.json')
  const acl = config('rpcd/acl.d/luci-app-wrtflow.json')
  const dashboard = 'admin/status/wrtflow'
  assert.deepEqual(menu[dashboard + '/settings'].depends.acl, menu[dashboard].depends.acl)
  assert.deepEqual(menu[dashboard].depends.acl, ['luci-app-wrtflow'])
  assert.deepEqual(acl['luci-app-wrtflow'].read.uci, ['wrtflow'])
  assert.equal(acl['luci-app-wrtflow'].write, undefined)
  assert.deepEqual(acl['luci-app-wrtflow-config'].write, { uci: ['wrtflow'] })
})

test('dashboard icons prefer the current profile and restrict references to local glyphs', () => {
  const v = { name: 'Phone', role: 'device', icon: 'lightbulb' }
  assert.equal(deviceIcon(v), 'lightbulb')
  assert.equal(deviceIcon({ ...v, role: 'wan' }), 'globe')
  for (const icon of ['unknown', 'constructor', '#other', '" onload="x', ['tv'], null])
    assert.equal(deviceIcon({ ...v, icon }), 'smartphone')
})

test('relay summary links settings and separates active and skipped entries', () => {
  const empty = relaySummary({})
  assert.match(empty, /默认不统计/)
  assert.match(empty, /href="\/cgi-bin\/luci\/admin\/status\/wrtflow\/settings"/)
  const active = relaySummary({ relays: ['TCP 192.168.3.2:443', '<bad>'], ignoredRelays: 2 })
  assert.match(active, /TCP 192.168.3.2:443/)
  assert.match(active, /2 条规则未生效/)
  assert.ok(!active.includes('<bad>'))
})

test('units distinguish bits, bytes, rates and zero', () => {
  assert.equal(format(1234000), '1.23 MB')
  assert.equal(format(125000, true, true), '1 Mbit/s')
  assert.equal(format(0, true), '0 B/s')
  assert.deepEqual(quantity(999999), ['1', 'MB'])
  assert.equal(percent(0.0002), '<0.1%')
  assert.equal(percent(0), '0%')
})
test('local time boundaries and date selection', () => {
  const now = +new Date('2026-11-20T14:31:06') / 1000
  assert.equal(stamp(datesFor('today', now)[0], 'input'), '2026-11-20T00:00')
  assert.deepEqual(datesFor('live', now), [-600, 0])
  assert.deepEqual(datesFor('custom', now, [1, 2]), [1, 2])
  assert.deepEqual(
    quickDates('yesterday', now).map((t) => stamp(t, 'input')),
    ['2026-11-19T00:00', '2026-11-20T00:00']
  )
  assert.equal(stamp(quickDates('month', now)[0], 'input'), '2026-11-01T00:00')
})
test('donut includes tail, has a correct denominator for each direction, and handles zero', () => {
  const rows = fixture(new URLSearchParams('from=-3600')).rows.filter((r) => r.role === 'device')
  for (const mode of ['all', 'down', 'up']) {
    const { sum, top } = slicesFor(rows, mode)
    assert.equal(top.length, 5)
    assert.equal(
      sum,
      rows.reduce((a, r) => a + (mode === 'all' ? r.down + r.up : r[mode]), 0)
    )
    assert.equal(
      sum,
      top.reduce((a, r) => a + r.amount, 0)
    )
    assert.equal(top[0].key, sortRows(rows, mode)[0].key)
  }
  assert.deepEqual(slicesFor([{ up: 0, down: 0 }], 'all'), { sum: 0, top: [] })
})
test('escape untrusted host names and quote CSV fields', () => {
  assert.equal(esc('<b>&"'), '&lt;b&gt;&amp;&quot;')
  assert.equal(csv([['=1+1', '  +job', 'a"b', 3]]), '\uFEFF"\'=1+1","\'  +job","a""b","3"\r\n')
})
test('chart uses observed seconds, with gaps and hideable series', () => {
  const raw = [
    [0, 5, 120, 80, 2],
    [5, 10, 0, 0, 0],
    [10, 15, 0, 10000, 5]
  ]
  const m = plotModel(raw, 'speed', false, { down: true, up: false })
  assert.equal(m.values[0].d, 60)
  assert.equal(m.max, 60)
  assert.equal(m.values[1].n, 0)
  assert.equal(plotModel(raw, 'speed', true, { down: true, up: true }).unit, 'Kbit/s')
  assert.equal(plotModel(raw, 'bytes', true, { down: true, up: true }).max, 10000)
  assert.equal(smooth([[1, 2]]), 'M1,2')
  assert.ok(
    !smooth([
      [0, 1],
      [1, 3],
      [2, 0]
    ]).includes('NaN')
  )
})

test('relay defaults do not infer whether any traffic was measured', () => {
  for (const data of [null, {}, { relays: [] }, { relays: null, deviceError: 'starting' }]) {
    const html = relaySummary(data)
    assert.match(html, /默认不统计/)
    assert.match(html, /设置转发计量/)
    assert.doesNotMatch(html, /已计入|未生效|采集失败|没有流量/)
  }
})

for (const deviceError of ['starting', 'capacity', '']) {
  test('relay rules alone cannot establish traffic coverage · ' + (deviceError || 'normal'), () => {
    const html = relaySummary({ relays: ['TCP fixture:443'], deviceError })
    assert.doesNotMatch(html, /已计入|也会计入|未生效|采集失败|没有流量/)
    assert.match(html, /TCP fixture:443/)
    assert.match(html, /LAN/)
    assert.match(html, /规则.*不能确认.*流量/)
    assert.match(html, /路由器.*主动访问.*可能/)
    assert.match(html, /设置转发计量/)
  })
}

test('private relay summary suppresses rules, skipped counts and settings link', () => {
  const html = relaySummary({ private: true, relays: ['TCP fixture:443'], ignoredRelays: 2 })
  assert.match(html, /隐私模式已隐藏转发计量规则/)
  assert.doesNotMatch(html, /fixture|未生效|href=/)
})
