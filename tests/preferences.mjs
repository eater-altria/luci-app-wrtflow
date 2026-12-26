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
async function open(t, route = 'overview', scheme = 'light', width = 1440) {
  const p = await browser.newPage({
    viewport: { width, height: 720 },
    colorScheme: scheme,
    timezoneId: 'America/New_York',
    locale: 'zh-CN',
    reducedMotion: 'reduce'
  })
  t.after(() => p.close())
  p.setDefaultTimeout(3000)
  let fail = true
  const errors = []
  p.on('pageerror', (e) => errors.push(e.message))
  t.after(() => assert.deepEqual(errors, []))
  await p.route('**/*', async (r) => {
    const u = new URL(r.request().url())
    if (u.origin !== 'http://localhost') return r.abort()
    if (u.pathname === '/') return r.fulfill({ contentType: 'text/html', body: html })
    if (u.pathname === '/data') return r.fulfill({ json: fixture(u.searchParams, now) })
    if (u.pathname === '/session') return r.fulfill({ json: { version: 1, data: { writable: false } } })
    if (u.pathname === '/api') {
      const { method } = JSON.parse(new URLSearchParams(r.request().postData()).get('request'))
      if (method === 'system.status')
        return r.fulfill({
          json: {
            version: 1,
            data: { interval: 7, saveMinutes: 19, status: { relays: ['private-backend'] } }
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
            events: [],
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
