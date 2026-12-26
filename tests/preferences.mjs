// Run after npm run build. All page requests are served in memory.
import assert from 'node:assert/strict'
import { test, before, after } from 'node:test'
import { readFile } from 'node:fs/promises'
import { chromium } from 'playwright-core'
import { fixture } from '../tools/preview.mjs'
import * as lib from '../web/lib.js'
import { preferences } from '../web/display.js'

const html = await readFile('build/root/usr/share/wrtflow/index.html', 'utf8')
const now = Date.parse('2026-03-08T18:37:42Z') / 1000
let browser
before(async () => {
  browser = await chromium.launch({ channel: process.env.CHROME_CHANNEL || 'chrome' })
})
after(() => browser?.close())
async function open(
  t,
  route = 'overview',
  scheme = 'light',
  width = 1440,
  { clock = now, events, recent, history, status = { relays: ['private-backend'] } } = {}
) {
  const context = await browser.newContext({
    viewport: { width, height: 720 },
    colorScheme: scheme,
    timezoneId: 'America/New_York',
    locale: 'zh-CN',
    reducedMotion: 'reduce'
  })
  t.after(() => context.close())
  const p = await context.newPage()
  p.setDefaultTimeout(3000)
  if (clock !== now) await p.clock.setFixedTime(new Date(clock * 1000))
  let fail = !recent
  const methods = []
  const errors = []
  p.on('pageerror', (e) => errors.push(e.message))
  t.after(() => assert.deepEqual(errors, []))
  await context.route('**/*', async (r) => {
    const u = new URL(r.request().url())
    if (u.origin !== 'http://localhost') return r.abort()
    if (u.pathname === '/') return r.fulfill({ contentType: 'text/html', body: html })
    if (u.pathname === '/data')
      return r.fulfill({ json: { ...fixture(u.searchParams, clock), ...history, events } })
    if (u.pathname === '/session') return r.fulfill({ json: { version: 1, data: { writable: false } } })
    if (u.pathname === '/api') {
      const { method } = JSON.parse(new URLSearchParams(r.request().postData()).get('request'))
      methods.push(method)
      if (method === 'system.status')
        return r.fulfill({
          json: {
            version: 1,
            data: { interval: 7, saveMinutes: 19, status }
          }
        })
      if (method === 'traffic.services') {
        const services = [
          {
            name: 'Fixture',
            proto: 'tcp',
            ip: '192.0.2.1',
            external: 1234,
            port: 1234,
            down: 1048576,
            up: 0,
            seconds: 5,
            hairpinDown: 0,
            hairpinUp: 0,
            hairpinSeconds: 0
          }
        ]
        return r.fulfill({ json: { version: 1, data: { services } } })
      }
      if (fail) return r.fulfill({ status: 503, json: { error: 'unavailable' } })
      return r.fulfill({
        json: {
          version: 1,
          data: {
            interval: 3,
            saveMinutes: 17,
            online: 12,
            events: recent || [],
            issues: [],
            today: { down: 1048576, up: 0, covered: 10 }
          }
        }
      })
    }
    return r.abort()
  })
  await p.goto('http://localhost/#' + route)
  await p.waitForSelector('#dashboard[aria-busy=false]')
  return {
    p,
    methods,
    recover() {
      fail = false
    }
  }
}

test('IEC bytes and SI bits, stable machine timestamps', () => {
  assert.equal(preferences({ binary: 'false', dateOrder: 'bad' }).binary, false)
  assert.equal(preferences({ dateOrder: 'bad' }).dateOrder, 'ymd')
  lib.setBinary(true)
  assert.equal(lib.units[1], 'KiB')
  assert.equal(lib.format(1024 ** 2), '1 MiB')
  assert.equal(lib.format(1024 ** 3), '1 GiB')
  assert.equal(lib.format(125000, true, true), '1 Mbit/s')
  lib.setBinary(false)
  assert.equal(lib.format(1e6), '1 MB')
  const at = +new Date(2026, 1, 3, 15, 4, 5) / 1000
  for (const [order, date] of [
    ['mdy', '02/03/2026'],
    ['dmy', '03/02/2026'],
    ['ymd', '2026-02-03']
  ]) {
    lib.setClock(true, order)
    assert.equal(lib.stamp(at, 'display'), date + ' 下午03:04:05')
    assert.equal(lib.stamp(at, 'input'), '2026-02-03T15:04')
    assert.equal(lib.stamp(at, 'export'), '2026-02-03 15:04:05')
  }
  lib.setClock(false)
})

test('calendar and rolling intervals remain distinct', () => {
  const at = +new Date(2026, 2, 8, 14, 37, 42) / 1000
  for (const [name, day] of [
    ['month', 1],
    ['week', 2]
  ]) {
    assert.deepEqual(lib.quickDates(name, at), [+new Date(2026, 2, day) / 1000, at])
  }
  assert.deepEqual(lib.datesFor('week', at), [-604800, 0])
  assert.deepEqual(lib.datesFor('month', at), [-2592000, 0])
})

test('skip targets main without navigating', async (t) => {
  const { p } = await open(t, 'interfaces')
  await p.focus('.skip')
  await p.keyboard.press('Enter')
  assert.equal(new URL(p.url()).hash, '#interfaces')
  assert.equal(await p.evaluate(() => document.activeElement.id), 'main')
})

test('partial failure, recovery, immediate and persisted preferences', async (t) => {
  const { p, recover } = await open(t)
  assert.ok(await p.isVisible('#plot-area svg'))
  assert.ok(await p.isVisible('#summary-error'))
  await p.click('.sidebar [data-action=about]')
  await p.waitForFunction(() => document.querySelector('#help')?.innerText.includes('采样间隔 7 秒'))
  assert.match(await p.innerText('#help'), /保存间隔 19 分钟/)
  await p.keyboard.press('Escape')
  await p.click('.sidebar [data-action=preferences]')
  await p.check('[data-option=privacy]')
  await p.click('#preferences .primary')
  assert.ok(await p.isVisible('#summary-error'))
  await p.click('.sidebar [data-action=about]')
  await p.waitForFunction(() => document.querySelector('#help')?.innerText.includes('采样间隔 7 秒'))
  assert.doesNotMatch(await p.innerText('#help'), /private-backend/)
  await p.keyboard.press('Escape')
  assert.equal(await p.locator('.event-marker').count(), 0)
  recover()
  await p.click('#summary-error button')
  await p.waitForSelector('#summary-error', { state: 'hidden' })
  assert.equal(await p.innerText('[data-card=today] strong'), '1.05 MB')
  await p.click('.sidebar [data-action=preferences]')
  await p.check('[data-option=binary]')
  await p.selectOption('[data-option=dateOrder]', 'dmy')
  await p.check('[data-option=hour12]')
  await p.click('#preferences .primary')
  assert.equal(await p.innerText('[data-card=today] strong'), '1 MiB')
  await p.click('.sidebar [data-action=about]')
  assert.match(await p.innerText('#help'), /采样间隔 3 秒/)
  assert.match(await p.innerText('#help'), /保存间隔 17 分钟/)
  assert.match(await p.innerText('#help'), /08\/03\/2026 下午/)
  await p.keyboard.press('Escape')
  await p.click('#navigation [data-view=interfaces]')
  await p.waitForSelector('#dashboard[aria-busy=false] #stats')
  assert.match(await p.innerText('#stats'), /iB/)
  await p.reload()
  await p.waitForSelector('#dashboard[aria-busy=false] #stats')
  assert.match(await p.innerText('#stats'), /iB/)
  await p.click('.sidebar [data-action=preferences]')
  assert.equal(await p.inputValue('[data-option=dateOrder]'), 'dmy')
  assert.ok(await p.isChecked('[data-option=hour12]'))
})

test('paused feature updates without navigating or losing privacy', async (t) => {
  const { p } = await open(t)
  await p.click('#navigation [data-view=services]')
  await p.waitForSelector('.wf-svc-grid')
  assert.match(await p.innerText('.wf-svc-grid'), /1.05 MB/)
  await p.click('#pause')
  await p.click('.sidebar [data-action=preferences]')
  await p.check('[data-option=privacy]')
  await p.check('[data-option=binary]')
  await p.click('#preferences .primary')
  await p.waitForFunction(() => document.querySelector('.wf-svc-grid')?.innerText.includes('1 MiB'))
  assert.doesNotMatch(await p.innerText('[data-live]'), /Fixture/)
  assert.match(await p.innerText('[data-live]'), /无覆盖/)
  assert.equal(await p.getAttribute('#pause', 'aria-label'), '恢复刷新')
  await p.click('.sidebar [data-action=preferences]')
  await p.uncheck('[data-option=binary]')
  await p.click('#preferences .primary')
  await p.waitForFunction(() => document.querySelector('.wf-svc-grid')?.innerText.includes('1.05 MB'))
  assert.equal(new URL(p.url()).hash, '#services')
})

for (const scheme of ['light', 'dark'])
  test('320px dates and preferences ' + scheme, async (t) => {
    const { p } = await open(t, 'overview', scheme, 320)
    const fits = async () =>
      assert.ok(
        await p.evaluate(
          () =>
            document.body.scrollWidth <= innerWidth &&
            document.querySelector('dialog[open]').scrollWidth <=
              document.querySelector('dialog[open]').clientWidth
        )
      )
    await p.addScriptTag({ path: 'node_modules/axe-core/axe.min.js' })
    const audit = async () =>
      assert.deepEqual(
        await p.evaluate(async () => {
          const result = await window.axe.run(document.querySelector('dialog[open]'), {
            runOnly: { type: 'tag', values: ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa'] }
          })
          return result.violations.map((v) => [v.id, v.nodes[0].target])
        }),
        []
      )
    await p.click('#calendar')
    await p.fill('#from', '2026-03-08T02:30')
    await p.fill('#to', '2026-03-08T04:00')
    await p.click('#date-form [type=submit]')
    assert.ok(await p.isVisible('#invalid'))
    await p.click('[data-quick=week]')
    assert.match(await p.inputValue('#from'), /^2026-03-02T00:00/)
    await p.click('[data-quick=month]')
    assert.match(await p.inputValue('#from'), /^2026-03-01T00:00/)
    await fits()
    await audit()
    const [req] = await Promise.all([p.waitForRequest('**/data?*'), p.click('#date-form [type=submit]')])
    const end = +new URL(req.url()).searchParams.get('to')
    assert.ok(end >= now && end < now + 10)
    await p.click('#tabs [data-action=menu]')
    await p.click('#menu [data-action=preferences]')
    await fits()
    await audit()
    await p.selectOption('[data-option=dateOrder]', 'mdy')
    await p.click('#preferences .primary')
  })

async function submitDates(p) {
  const [req] = await Promise.all([p.waitForRequest('**/data?*'), p.click('#date-form [type=submit]')])
  await p.waitForSelector('#dashboard[aria-busy=false]')
  const params = new URL(req.url()).searchParams
  return [+params.get('from'), +params.get('to')]
}

for (const month of [false, true])
  test('fall-back second occurrence, edit ' + (month ? 'month end' : 'live start'), async (t) => {
    const clock = Date.parse('2026-11-01T06:37:42Z') / 1000
    const { p } = await open(t, 'overview', 'light', 1440, { clock })
    await p.click('#calendar')
    if (month) {
      await p.click('[data-quick=month]')
      await p.fill('#to', '2026-11-01T01:37:41')
    } else await p.fill('#from', '2026-11-01T01:27:43')
    assert.deepEqual(await submitDates(p), month ? [clock - 9462, clock - 1] : [clock - 599, clock])
    await p.click('#calendar')
    await p.fill('#from', '2026-11-01T00:30')
    assert.equal((await submitDates(p))[0], clock - 7662)
  })

for (const scheme of ['light', 'dark'])
  test('custom seconds in shared and feature titles ' + scheme, async (t) => {
    const { p } = await open(t, 'overview', scheme)
    await p.click('.sidebar [data-action=preferences]')
    await p.selectOption('[data-option=dateOrder]', 'dmy')
    await p.check('[data-option=hour12]')
    await p.click('#preferences .primary')
    await p.click('#calendar')
    await p.fill('#from', '2026-03-08T04:30:41')
    await p.fill('#to', '2026-03-08T04:30:42')
    await submitDates(p)
    await p.setViewportSize({ width: 320, height: 720 })
    for (const view of ['overview', 'analytics']) {
      if (view === 'analytics') {
        const args = await analyticsQuery(p, () => p.goto('http://localhost/#analytics'))
        assert.equal(args.to - args.from, 1)
        await p.waitForSelector('#feature:not([hidden])')
      }
      assert.match(await p.textContent('#period'), /08\/03.*上午04:30:41 – 08\/03.*上午04:30:42/)
      assert.ok(
        await p
          .locator('#period')
          .evaluate((el) => el.scrollWidth <= el.clientWidth && document.body.scrollWidth <= innerWidth)
      )
    }
  })

const recent = [{ at: now - 50, message: 'recent-only' }]
const events = [{ at: now - 30, kind: 'wan.down', message: 'wan.down', detail: 'private-detail' }]
test('paused history markers across pages, separate recent list and privacy', async (t) => {
  const { p, methods } = await open(t, 'overview', 'light', 1440, { events, recent })
  await p.click('#pause')
  const markers = p.locator('#plot-area .event-marker title')
  for (const view of ['overview', 'devices', 'interfaces', 'overview']) {
    if (new URL(p.url()).hash !== '#' + view) {
      await Promise.all([p.waitForRequest('**/data?*'), p.click('#navigation [data-view=' + view + ']')])
      await p.waitForSelector('#dashboard[aria-busy=false]')
    }
    assert.deepEqual(await markers.allTextContents(), ['外网已断开'])
  }
  assert.equal(methods.filter((m) => m === 'system.summary').length, 2)
  assert.ok(!methods.includes('events.list'))
  await p.click('[data-card=events]')
  assert.match(await p.innerText('#event-list'), /recent-only/)
  assert.doesNotMatch(await p.innerText('#event-list'), /外网已断开/)
  await p.keyboard.press('Escape')
  for (const privacy of [true, false]) {
    await p.click('.sidebar [data-action=preferences]')
    await p.setChecked('[data-option=privacy]', privacy)
    await p.click('#preferences .primary')
    assert.deepEqual(await markers.allTextContents(), privacy ? [] : ['外网已断开'])
  }
})

for (const history of [undefined, []])
  test('only missing history events fall back to recent, events=' + JSON.stringify(history), async (t) => {
    const { p } = await open(t, 'overview', 'light', 1440, { events: history, recent })
    assert.deepEqual(
      await p.locator('#plot-area .event-marker title').allTextContents(),
      history ? [] : ['recent-only']
    )
  })

test('traffic JSON excludes event payloads', async (t) => {
  const { p } = await open(t, 'overview', 'light', 1440, { events, recent })
  for (const privacy of [false, true]) {
    if (privacy) {
      await p.click('.sidebar [data-action=preferences]')
      await p.check('[data-option=privacy]')
      await p.click('#preferences .primary')
    }
    await p.click('.export')
    const [file] = await Promise.all([p.waitForEvent('download'), p.click('[data-save=json]')])
    const body = await readFile(await file.path(), 'utf8')
    assert.ok(!Object.hasOwn(JSON.parse(body), 'events'))
    assert.doesNotMatch(body, /private-detail|recent-only|wan\.down/)
    await p.keyboard.press('Escape')
  }
})

async function analyticsQuery(p, action) {
  const body = (r) => JSON.parse(new URLSearchParams(r.postData()).get('request'))
  const [request] = await Promise.all([
    p.waitForRequest(
      (r) => r.url().endsWith('/api') && body(r).method === 'analytics.report' && !!body(r).args.compare
    ),
    action()
  ])
  return body(request).args
}

test('analytics sends exact edited fall-back endpoints', async (t) => {
  const clock = Date.parse('2026-11-01T06:37:42Z') / 1000
  const { p } = await open(t, 'overview', 'light', 1440, { clock })
  await analyticsQuery(p, () => p.goto('http://localhost/#analytics'))
  for (const month of [false, true]) {
    await p.click('#calendar')
    if (month) {
      await p.click('[data-quick=month]')
      await p.fill('#to', '2026-11-01T01:37:41')
    } else await p.fill('#from', '2026-11-01T01:27:43')
    const { from, to } = await analyticsQuery(p, () => p.click('#date-form [type=submit]'))
    assert.deepEqual([from, to], month ? [clock - 9462, clock - 1] : [clock - 599, clock])
  }
})

test('history markers remain available on summary failure', async (t) => {
  const { p } = await open(t, 'overview', 'light', 1440, { events })
  assert.ok(await p.isVisible('#summary-error'))
  assert.deepEqual(await p.locator('#plot-area .event-marker title').allTextContents(), ['外网已断开'])
})

test('full history and recent event windows remain independent', async (t) => {
  const { p } = await open(t, 'overview', 'dark', 1440, {
    events: Array.from({ length: 256 }, (_, i) => ({ at: now - 512 + 2 * i, message: 'history-' + i })),
    recent: Array.from({ length: 32 }, (_, i) => ({ at: now - 32 + i, message: 'recent-' + i }))
  })
  assert.equal(await p.locator('#plot-area .event-marker').count(), 256)
  await p.click('[data-card=events]')
  const rows = await p.locator('#event-list p').allTextContents()
  assert.equal(rows.length, 32)
  assert.match(rows[0], /recent-31$/)
  assert.match(rows.at(-1), /recent-0$/)
})

async function pausedTabs(t, scheme) {
  const { p } = await open(t, 'overview', scheme, 320)
  await p.click('#pause')
  const b = await p.context().newPage()
  b.setDefaultTimeout(3000)
  await b.setViewportSize({ width: 1280, height: 800 })
  await b.goto('http://localhost/#overview')
  await b.waitForSelector('#dashboard[aria-busy=false]')
  await b.click('#pause')
  await b.click('.sidebar [data-action=preferences]')
  return { p, b }
}

for (const [dialog, opener, note, focus] of [
  ['about', '.mobile-info', '#help', '#help a'],
  ['dates', '#calendar', '#date-note', '#from'],
  ['download', '.export', '#export-info', '[data-save=svg]']
])
  for (const scheme of ['light', 'dark'])
    test('paused tabs sync open ' + dialog + ' in ' + scheme, async (t) => {
      const { p, b } = await pausedTabs(t, scheme)
      const unit = await p.textContent('#unit')
      await p.click(opener)
      if (dialog === 'about')
        await p.waitForFunction(() => document.querySelector('#help').innerText.includes('采样间隔 7 秒'))
      if (dialog === 'dates') {
        await p.fill('#from', '2026-03-08T02:10:13')
        await p.click('#date-form [type=submit]')
        assert.ok(await p.isVisible('#invalid'))
      }
      await p.focus(focus)
      const requests = []
      p.on('request', (r) => requests.push(new URL(r.url()).pathname))
      await b.selectOption('[data-option=dateOrder]', 'dmy')
      await b.check('[data-option=binary]')
      await b.check('[data-option=bits]')
      await b.check('[data-option=hour12]')
      await p.waitForFunction(() => document.querySelector('#period').textContent.includes('下午'))
      assert.ok(await p.isVisible('#' + dialog))
      assert.match(
        await p.innerText(note),
        dialog === 'download'
          ? /08\/03\/2026 下午02:27:42 至 08\/03\/2026 下午02:37:42/
          : /07\/01\/2026 下午01:37:42/
      )
      assert.ok(await p.locator(focus).evaluate((el) => el === document.activeElement))
      assert.ok(
        await p
          .locator('#' + dialog)
          .evaluate((el) => el.scrollWidth <= el.clientWidth && document.body.scrollWidth <= innerWidth)
      )
      assert.deepEqual(requests, [])
      if (dialog === 'dates') {
        assert.equal(await p.inputValue('#from'), '2026-03-08T02:10:13')
        assert.equal(await p.inputValue('#to'), '2026-03-08T14:37:42')
        assert.ok(await p.isVisible('#invalid'))
      } else if (dialog === 'about') {
        assert.match(await p.innerText(note), /采样间隔 7 秒/)
        assert.match(await p.innerText(note), /保存间隔 19 分钟/)
        assert.match(await p.innerText(note), /MiB/)
      } else {
        assert.notEqual(await p.textContent('#unit'), unit)
        const [file] = await Promise.all([p.waitForEvent('download'), p.click(focus)])
        const svg = await readFile(await file.path(), 'utf8')
        assert.ok(svg.includes('流量趋势 · ' + unit))
      }
    })

test('privacy revokes open export but keeps an already masked snapshot on clock changes', async (t) => {
  const { p, b } = await pausedTabs(t, 'dark')
  await p.click('.export')
  await b.check('[data-option=privacy]')
  await p.waitForSelector('#download', { state: 'hidden' })
  assert.equal(await p.textContent('#export-info'), '')
  await p.click('.export')
  await b.check('[data-option=hour12]')
  await p.waitForFunction(() => document.querySelector('#period').textContent.includes('下午'))
  assert.ok(await p.isVisible('#download'))
  assert.match(await p.innerText('#export-info'), /下午.*身份信息已隐藏/)
  await b.uncheck('[data-option=privacy]')
  await p.waitForSelector('#download', { state: 'hidden' })
})

for (const scheme of ['light', 'dark'])
  test('paused tabs close help on both privacy transitions in ' + scheme, async (t) => {
    const { p, b } = await pausedTabs(t, scheme)
    const showHelp = async (masked) => {
      await p.click('.mobile-info')
      await p.waitForFunction(() => document.querySelector('#help').innerText.includes('采样间隔 7 秒'))
      const text = await p.innerText('#help')
      assert.equal(text.includes('隐私模式已隐藏转发计量规则'), masked)
      assert.equal(text.includes('private-backend'), !masked)
    }
    await showHelp(false)
    for (const privacy of [true, false]) {
      await b.setChecked('[data-option=privacy]', privacy)
      await p.waitForSelector('#about', { state: 'hidden' })
      assert.equal(await p.textContent('#help'), '')
      await showHelp(privacy)
    }
  })

for (const scheme of ['light', 'dark'])
  for (const [name, status, rule, skipped] of [
    ['only skipped', { ignoredRelays: 1 }, null, 1],
    ['only matched', { relays: ['new-backend'] }, 'new-backend', 0],
    ['empty snapshot', {}, null, 0],
    ['no status', null, 'old-backend', 3]
  ])
    test('relay snapshot ' + name + ' in ' + scheme, async (t) => {
      const history = { relays: ['old-backend'], ignoredRelays: 3 }
      const { p } = await open(t, 'devices', scheme, 320, { history, status })
      await p.click('#pause')
      await p.click('.mobile-info')
      await p.waitForFunction(() => document.querySelector('#help').innerText.includes('采样间隔 7 秒'))
      const text = await p.innerText('#help')
      assert.deepEqual(text.match(/(?:old|new)-backend/g) ?? [], rule ? [rule] : [])
      assert.deepEqual(text.match(/\d+ 条规则未生效/g) ?? [], skipped ? [skipped + ' 条规则未生效'] : [])
      assert.equal(
        await p.locator('#help a').getAttribute('href'),
        '/cgi-bin/luci/admin/status/wrtflow/settings'
      )
      assert.ok(await p.locator('#about').evaluate((d) => d.scrollWidth <= d.clientWidth))
    })
