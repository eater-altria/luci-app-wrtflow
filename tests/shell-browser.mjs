import './shell-build.mjs'
import { chromium } from 'playwright-core'
import { once } from 'node:events'
import { readFile } from 'node:fs/promises'
import assert from 'node:assert/strict'
import { fixture, preview } from '../tools/preview.mjs'

process.chdir('build/shell')
const server = preview()
server.listen(0, '127.0.0.1')
await once(server, 'listening')
const origin = 'http://127.0.0.1:' + server.address().port
const browser = await chromium.launch({ channel: process.env.CHROME_CHANNEL || 'chrome' })
const errors = []
try {
  const regressions = []
  const p = await browser.newPage({
    viewport: { width: 1440, height: 900 },
    reducedMotion: 'reduce',
    timezoneId: 'Asia/Shanghai'
  })
  p.setDefaultTimeout(5000)
  p.on('pageerror', (e) => errors.push(e.message))
  await p.route('**/session', (r) => r.fulfill({ json: { version: 1, data: { writable: false } } }))
  await p.route('**/api', (r) => {
    const body = JSON.parse(new URLSearchParams(r.request().postData()).get('request'))
    assert.equal(body.method, 'system.summary')
    assert.equal(body.args.zone, 'Asia/Shanghai')
    return r.fulfill({
      json: {
        version: 1,
        data: {
          today: { covered: 20, down: 2000, up: 300 },
          month: null,
          online: 8,
          downMbps: 500,
          upMbps: 100,
          signals: { 'quality.rtt': 15 },
          events: [{ at: Math.floor(Date.now() / 1000) - 60, kind: 'wan.down', message: '<b>断网</b>' }],
          issues: [],
          activeAlerts: 0
        }
      }
    })
  })
  await p.goto(origin)
  await p.waitForSelector('#dashboard[aria-busy=false]')
  assert.equal(await p.locator('.overview-item').count(), 8)
  assert.equal(await p.innerText('[data-card=month] strong'), '—')
  assert.equal(await p.locator('#plot-area .event-marker').count(), 1)
  await p.click('[data-card=events]')
  assert.match(await p.innerText('#event-list'), /<b>/)
  assert.equal(await p.locator('#event-list b').count(), 0)
  await p.keyboard.press('Escape')
  await p.click('.sidebar [data-action=preferences]')
  if (await p.evaluate(() => document.fullscreenEnabled)) {
    await p.click('[data-action=fullscreen]')
    await p.waitForFunction(() => !!document.fullscreenElement)
    await p.evaluate(() => document.exitFullscreen())
    await p.click('.sidebar [data-action=preferences]')
  }
  await p.click('[data-id=today][data-shift="-1"]')
  await p.click('[data-show=online]')
  await p.click('#preferences .primary')
  await p.reload()
  await p.waitForSelector('#dashboard[aria-busy=false]')
  assert.equal(await p.getAttribute('.overview-item:first-child', 'data-card'), 'today')
  assert.equal(await p.locator('[data-card=online]').count(), 0)
  for (const width of [320, 375, 390, 430, 768, 899, 900, 1024, 1440, 1920]) {
    await p.setViewportSize({ width, height: 900 })
    for (const colorScheme of ['light', 'dark']) {
      await p.emulateMedia({ colorScheme })
      await p.evaluate(
        () => new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve)))
      )
      const overflow = await p.evaluate(() => document.documentElement.scrollWidth - innerWidth)
      assert.equal(overflow, 0, String(width))
      if ([390, 1440].includes(width))
        await p.screenshot({ path: 'home-' + width + '-' + colorScheme + '.png' })
    }
  }
  await p.setViewportSize({ width: 390, height: 900 })
  await p.click('#tabs [data-action=menu]')
  await p.click('#menu [data-action=preferences]')
  assert.equal(
    await p.evaluate(
      () =>
        document.querySelector('#preferences').scrollWidth -
        document.querySelector('#preferences').clientWidth
    ),
    0
  )
  await p.click('#preferences .primary')
  await p.setViewportSize({ width: 1440, height: 900 })
  const max = () => p.getAttribute('#plot-area', 'aria-valuemax').then(Number)
  const before = await max()
  await p.click('#zoom-in')
  assert.ok((await max()) < before)
  await p.dblclick('#plot-area')
  assert.equal(await max(), before)
  await p.evaluate(async () => {
    const area = document.getElementById('plot-area')
    const rect = area.getBoundingClientRect()
    const touch = (type, x) =>
      area.dispatchEvent(new PointerEvent(type, { pointerType: 'touch', clientX: rect.left + x }))
    touch('pointerdown', 100)
    await new Promise((resolve) => setTimeout(resolve, 550))
    const at = area.getAttribute('aria-valuenow')
    touch('pointermove', 300)
    if (area.getAttribute('aria-valuenow') !== at) throw Error('long press did not lock cursor')
    touch('pointerup', 300)
  })
  await p.click('#peak')
  assert.ok(await p.isVisible('#tooltip'))
  async function exported(kind) {
    await p.click('[data-action=export]')
    const [file] = await Promise.all([p.waitForEvent('download'), p.click('[data-save=' + kind + ']')])
    return readFile(await file.path(), 'utf8')
  }
  assert.match(await exported('svg'), /<svg xmlns=/)
  assert.ok(JSON.parse(await exported('json')).series.length)
  await p.evaluate(() => {
    const plot = document.getElementById('plot-area')
    const marker = plot.querySelector('.event-marker').getBoundingClientRect()
    plot.dispatchEvent(new PointerEvent('pointermove', { clientX: marker.x + 1 }))
  })
  assert.match(await p.getAttribute('#plot-area', 'aria-valuetext'), /断网/)
  await p.click('.sidebar [data-action=preferences]')
  await p.click('[data-option=privacy]')
  await p.click('#preferences .primary')
  const markerText = await p.evaluate(() =>
    ['plot-area', 'tooltip', 'event-list'].map((id) => document.getElementById(id).outerHTML).join('')
  )
  if (markerText.includes('断网')) regressions.push('M5 event text retained')
  for (const kind of ['svg', 'json'])
    assert.doesNotMatch(await exported(kind), /断网|iPhone|192\.168|02:00:00:00/)
  await p.click('.sidebar [data-action=preferences]')
  await p.click('[data-option=privacy]')
  await p.click('#preferences .primary')
  const go = (v) => p.click('#navigation [data-view=' + v + ']')
  await p.route('**/session', (r) => r.fulfill({ json: { version: 1, error: 'unavailable' } }), {
    times: 1
  })
  await go('quality')
  await p.click('#feature .banner button')
  await p.fill('#feature input', 'draft')
  await p.click('[data-range=hour]')
  await p.waitForFunction(() => document.querySelector('#feature output').textContent === '3600')
  assert.equal(await p.inputValue('#feature input'), 'draft')
  await go('analytics')
  await p.click('.multi-chart button')
  assert.ok(await p.evaluate(() => window.aborted && window.cleaned && window.selected === 'd:1'))
  assert.equal(await p.locator('.multi-chart x').count(), 0)
  assert.equal((await p.getAttribute('.multi-chart g path', 'd')).split('M').length, 3)
  await p.evaluate(() => (location.hash = 'analytics/empty'))
  await p.waitForSelector('.multi-chart:has-text("暂无记录")')
  assert.equal(await p.locator('.multi-chart svg text').count(), 0)
  await go('devices')
  await p.waitForFunction(() => !!window.updateDevices)
  await p.evaluate(() => {
    const keys = Array.from(document.querySelectorAll('#rows tr'), (e) => e.dataset.target).slice(0, 2)
    window.updateDevices({ visible: keys, pinned: [keys[1]], names: { [keys[1]]: 'Alias' } })
  })
  assert.equal(await p.locator('#rows tr').count(), 2)
  if ((await p.innerText('#count')) !== '2')
    regressions.push('L2 filtered ' + (await p.innerText('#count')))
  assert.match(await p.innerText('#rows tr:first-child'), /Alias/)
  await p.fill('#search', 'Alias')
  assert.equal(await p.locator('#rows tr').count(), 1)
  if ((await p.innerText('#count')) !== '1 / 2')
    regressions.push('L2 search ' + (await p.innerText('#count')))
  await p.click('.sidebar [data-action=preferences]')
  for (const key of ['privacy', 'bits', 'down', 'hour12']) await p.click('[data-option=' + key + ']')
  await p.click('#preferences .primary')
  await p.waitForSelector('#dashboard[aria-busy=false]')
  assert.equal(await p.inputValue('#search'), '')
  assert.equal(await p.isVisible('#rows td:nth-child(2)'), false)
  assert.match(await p.innerText('#unit'), /bit/)
  assert.match(await p.innerText('#period'), /[上下]午/)
  const sensitive = /Alias|iPhone|192\.168|02:00:00:00|客厅电视|pppoe-wan/
  assert.doesNotMatch(await p.innerText('body'), sensitive)
  for (const kind of ['json', 'devices', 'series', 'svg'])
    assert.doesNotMatch(await exported(kind), sensitive)
  await p.reload()
  await p.waitForSelector('#dashboard[aria-busy=false]')
  assert.doesNotMatch(await p.innerText('body'), sensitive)
  await p.route('**/session', (r) => r.fulfill({ contentType: 'text/html', body: 'legacy' }))
  await p.reload()
  await p.waitForSelector('#dashboard[aria-busy=false]')
  assert.ok(await p.isVisible('#rows'))
  assert.equal(await p.isVisible('#device-extension'), false)
  for (const target of ['expired', 'caught']) {
    const page = await browser.newPage()
    page.setDefaultTimeout(3000)
    page.on('pageerror', (e) => errors.push(e.message))
    let reads = 0
    await page.route('**/session', (r) =>
      r.fulfill({ json: { version: 1, data: { writable: true, token: 'fixture' } } })
    )
    await page.route('**/api', (r) => {
      reads++
      return r.fulfill({ json: { version: 1, error: 'session' } })
    })
    await page.goto(origin + '/#quality/' + target)
    await page.fill('#feature input', 'sensitive draft')
    assert.equal(await page.evaluate(() => window.qualityContext.writable), true)
    await page.click('[data-range=hour]')
    await page.waitForFunction(() => document.querySelector('#skeleton').hidden)
    if (
      !(await page.isVisible('#error [data-action=login]')) ||
      (await page.isVisible('#feature input')) ||
      !(await page.evaluate(() => window.aborted && window.cleaned && !window.qualityContext.writable))
    )
      regressions.push('M3 ' + target)
    await page.evaluate(() => window.dispatchEvent(new Event('online')))
    await page.waitForTimeout(200)
    if (reads !== 1) regressions.push('M3 retry ' + target)
    await page.close()
  }
  await rangeAndPrivacy(regressions)
  await historyChanges(regressions)
  await pausedNavigation(regressions)
  await pendingHistory(regressions)
  await lateCommit(regressions)
  await explicitPause(regressions)
  await pauseReport(regressions)
  await compactOverview(regressions)
  assert.deepEqual(regressions, [])
  assert.deepEqual(errors, [])
  console.log('feature lifecycle, device filters, chart interaction and exports passed')
} finally {
  await browser.close()
  server.close()
}

async function rangeAndPrivacy(regressions) {
  const page = await browser.newPage({ timezoneId: 'Asia/Shanghai' })
  page.setDefaultTimeout(3000)
  page.on('pageerror', (e) => errors.push(e.message))
  const ranges = []
  let blocked,
    writes = 0
  await page.route('**/session', (r) =>
    r.fulfill({ json: { version: 1, data: { writable: true, token: 'fixture' } } })
  )
  await page.route('**/manage', (r) => {
    writes++
    return r.fulfill({ json: { version: 1, data: {} } })
  })
  await page.route('**/api', async (r) => {
    const { args } = JSON.parse(new URLSearchParams(r.request().postData()).get('request'))
    ranges.push(args.to - args.from)
    if (blocked) {
      const gate = blocked
      blocked = null
      await gate
    }
    await r.fulfill({ json: { version: 1, data: { name: 'PrivatePhone', current: args } } })
  })
  const block = () => {
    let release
    blocked = new Promise((resolve) => (release = resolve))
    return release
  }
  await page.goto(origin + '/#analytics/ranges')
  await page.waitForSelector('#feature output:has-text("PrivatePhone")')
  await page.fill('#feature input', 'draft')
  const release = block()
  const started = page.waitForRequest('**/api')
  await page.click('[data-range=hour]')
  await started
  await page.click('[data-range=week]')
  await page
    .waitForSelector('#feature output:has-text("604800")', { timeout: 800 })
    .catch(() => regressions.push('blocked latest range ' + ranges))
  release()
  await page.waitForSelector('#feature output:has-text("604800")')
  assert.equal(await page.inputValue('#feature input'), 'draft')
  const releasePrivate = block()
  await page.click('.sidebar [data-action=preferences]')
  const clean = await page.evaluate(() => {
    const old = window.reportCtx
    document.querySelector('[data-option=privacy]').click()
    return (
      !document.querySelector('#feature').textContent.includes('PrivatePhone') &&
      old.signal.aborted &&
      window.unmounted
    )
  })
  if (!clean) regressions.push('old identity retained at privacy toggle')
  releasePrivate()
  await page.waitForSelector('#feature output:has-text("匿名")')
  if (!(await page.isDisabled('#feature input'))) regressions.push('private editor enabled')
  await page.evaluate(() => window.reportCtx.write('test').catch(() => {}))
  if (writes) regressions.push('private write reached API')
  await page.click('[data-option=privacy]')
  await page.click('#preferences .primary')
  await page.waitForSelector('#feature output:has-text("PrivatePhone")')
  assert.equal(await page.isDisabled('#feature input'), false)
  const custom = async (to) => {
    if (!(await page.isVisible('#dates'))) await page.click('#calendar')
    await page.fill('#from', '2024-01-01T00:00')
    await page.fill('#to', to)
    await page.click('#date-form [type=submit]')
  }
  await custom('2025-01-01T02:01')
  assert.ok(await page.isVisible('#invalid'))
  await custom('2025-01-01T02:00')
  if (await page.isVisible('#invalid')) {
    regressions.push('analytics rejected 366 days + 2 hours')
    await page.keyboard.press('Escape')
  } else {
    await page.waitForSelector('#feature output:has-text("31629600")')
    assert.equal(ranges.at(-1), 366 * 86400 + 7200)
  }
  const data = page.waitForRequest('**/data?*')
  await page.click('#navigation [data-view=devices]')
  const params = new URL((await data).url()).searchParams
  if (
    +params.get('to') - Number(params.get('from')) !== 93 * 86400 ||
    +params.get('to') !== Date.parse('2025-01-01T02:00:00+08:00') / 1000
  )
    regressions.push('long range leaked into legacy view')
  await page.waitForSelector('#device-extension:has-text("PrivatePhone")')
  const detached = await page.evaluate(() => {
    const old = window.deviceCtx
    dispatchEvent(
      new StorageEvent('storage', {
        key: 'wrtflow.display.v1',
        newValue: JSON.stringify({ privacy: true })
      })
    )
    return (
      old.signal.aborted &&
      !document.querySelector('#device-extension').textContent.includes('PrivatePhone')
    )
  })
  if (!detached) regressions.push('cross-tab privacy retained device editor')
  await custom('2024-04-10T00:00')
  assert.ok(await page.isVisible('#invalid'))
  await page.close()
}

async function historyChanges(regressions) {
  const page = await browser.newPage({ timezoneId: 'UTC' })
  page.setDefaultTimeout(3000)
  page.on('pageerror', (e) => errors.push(e.message))
  const clock = 1788481197
  let merged = false
  let reads = 0
  await page.route('**/session', (r) =>
    r.fulfill({ json: { version: 1, data: { writable: true, token: 'fixture' } } })
  )
  await page.route('**/data?*', (r) => {
    const result = fixture(new URL(r.request().url()).searchParams, clock + reads++ * 5)
    result.now += 3
    result.rows = result.rows.slice(0, merged ? 1 : 2)
    result.rows.forEach((row, i) => Object.assign(row, { down: merged ? 100 : i ? 90 : 10, up: 0 }))
    return r.fulfill({ json: result })
  })
  await page.goto(origin + '/#devices')
  await page.waitForFunction(() => !!window.deviceCtx)
  await page.click('#pause')
  const ctx = () =>
    page.evaluate(() => {
      const { from, to, now, data } = window.deviceCtx
      return [from, to, now, data.from, data.to]
    })
  const bounds = await ctx()
  if (bounds.join() !== [clock - 600, clock, clock + 3, clock - 600, clock].join())
    regressions.push('M2 ' + bounds)
  if (!(await page.evaluate(() => typeof window.deviceCtx.invalidateHistory === 'function'))) {
    regressions.push('H1 no invalidation callback')
    return page.close()
  }
  await page.evaluate(() => {
    const c = window.deviceCtx
    const keys = c.data.rows.map((row) => row.key)
    c.updateDevices({ names: Object.fromEntries(keys.map((k) => [k, 'Alias'])), visible: keys })
    const off = c.refresh(async () => {
      off()
      await c.invalidateHistory()
      window.callbackReturned = true
    })
  })
  await page.fill('#search', 'Alias')
  assert.equal(await page.locator('#rows tr').count(), 2)
  merged = true
  assert.equal(await page.evaluate(() => window.deviceCtx.invalidateHistory()), undefined)
  await page.waitForFunction(
    () => window.callbackReturned && document.querySelector('#dashboard').ariaBusy === 'false'
  )
  assert.equal(reads, 3)
  assert.equal(await page.getAttribute('#pause', 'aria-label'), '恢复刷新')
  assert.deepEqual((await ctx()).slice(0, 2), [clock - 600, clock])
  assert.equal(await page.inputValue('#search'), 'Alias')
  assert.equal(await page.locator('#rows tr').count(), 1)
  assert.match(await page.innerText('#rows'), /100 B/)
  await page.click('[data-action=export]')
  const [file] = await Promise.all([page.waitForEvent('download'), page.click('[data-save=json]')])
  assert.deepEqual(
    JSON.parse(await readFile(await file.path(), 'utf8')).rows.map((r) => r.down),
    [100]
  )
  await page.click('#calendar')
  await page.fill('#from', '2026-09-01T00:00')
  await page.fill('#to', '2026-09-02T00:00')
  await page.click('#date-form [type=submit]')
  await page.waitForFunction(() => window.deviceCtx.to - window.deviceCtx.from === 86400)
  const custom = (await ctx()).slice(0, 2)
  merged = false
  await page.evaluate(() => window.deviceCtx.invalidateHistory())
  await page.waitForFunction(() => document.querySelectorAll('#rows tr').length === 2)
  assert.equal(reads, 5)
  assert.deepEqual((await ctx()).slice(0, 2), custom)
  assert.equal(await page.inputValue('#search'), 'Alias')
  assert.ok(await page.isHidden('#pause'))
  await page.close()
}

async function compactOverview(regressions) {
  const page = await browser.newPage({
    viewport: { width: 320, height: 720 },
    isMobile: true,
    hasTouch: true,
    locale: 'zh-CN'
  })
  page.setDefaultTimeout(3500)
  page.on('pageerror', (e) => errors.push(e.message))
  const clock = 1788481197
  let tick = 0
  const events = [
    ['device.online', 'online', '设备上线'],
    ['wan.up', 'wan.up', '外网已连接'],
    ['speed.complete', 'complete', '测速完成'],
    ['speed.complete', 'incomplete', '测速未完成'],
    ['quality.change', 'down', '探测失败'],
    ['device.offline', 'offline', '设备离线'],
    ['nikki.up', 'Mihomo controller recovered', '控制器已恢复']
  ]
  await page.route('**/data?*', (r) =>
    r.fulfill({ json: fixture(new URL(r.request().url()).searchParams, clock + 5 * tick++) })
  )
  await page.route('**/api', (r) =>
    r.fulfill({
      json: {
        version: 1,
        data: {
          signals: { 'quality.rtt': 123.45678901234 },
          issues: [],
          events: events.map(([kind, message], i) => ({ kind, message, at: clock - 1 - 20 * i }))
        }
      }
    })
  )
  await page.goto(origin)
  await page.waitForSelector('#dashboard[aria-busy=false]')
  await page.click('#pause')
  await page.addScriptTag({ path: 'node_modules/axe-core/axe.min.js' })
  for (const colorScheme of ['light', 'dark']) {
    await page.emulateMedia({ colorScheme })
    await page.screenshot({ path: 'compact-' + colorScheme + '.png' })
    const violations = await page.evaluate(async () => {
      const r = await window.axe.run({
        runOnly: { type: 'tag', values: ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa'] }
      })
      return r.violations.map((v) => [v.id, v.nodes[0].target, v.nodes[0].failureSummary])
    })
    if (violations.length) regressions.push([colorScheme, violations])
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), 320)
  }
  if (await page.locator('[data-card=health] small').evaluate((e) => e.scrollWidth > e.clientWidth))
    regressions.push('RTT clipped')
  if (!/设备上线/.test(await page.innerText('[data-card=events]'))) regressions.push('raw card')
  await page.click('[data-card=events]')
  const list = await page.innerText('#event-list')
  const titles = await page.locator('.event-marker title').allTextContents()
  for (const [, , label] of events)
    if (!list.includes(label) || !titles.some((t) => t.includes(label)))
      regressions.push('raw event ' + label)
  await page.keyboard.press('Escape')
  const area = page.locator('#plot-area')
  await area.scrollIntoViewIfNeeded()
  await area.focus()
  await page.keyboard.press('Home')
  assert.equal(await area.getAttribute('aria-valuenow'), '0')
  await page.keyboard.press('ArrowRight')
  assert.equal(await area.getAttribute('aria-valuenow'), '1')
  await page.keyboard.press('End')
  if (!/设备上线/.test(await area.getAttribute('aria-valuetext'))) regressions.push('raw accessible event')
  await page.keyboard.press('Escape')
  assert.ok(await page.isHidden('#tooltip'))
  const drift = await area.evaluate(async (el) => {
    const x = el.getBoundingClientRect().left
    const dispatch = (type, offset) =>
      el.dispatchEvent(new PointerEvent(type, { clientX: x + offset, pointerType: 'touch' }))
    dispatch('pointerdown', 55)
    dispatch('pointermove', 180)
    const before = el.ariaValueNow
    await new Promise((resolve) => setTimeout(resolve, 550))
    const after = el.ariaValueNow
    dispatch('pointerup', 180)
    dispatch('pointercancel', 180)
    return before !== after
  })
  if (drift) regressions.push('drag jumped back to touch start')
  assert.ok(await page.isHidden('#tooltip'))
  const session = await page.context().newCDPSession(page)
  const box = await area.boundingBox()
  const point = { x: box.x + box.width / 2, y: box.y + box.height / 2 }
  const touch = (type, touchPoints) => session.send('Input.dispatchTouchEvent', { type, touchPoints })
  await touch('touchStart', [point])
  await page.waitForTimeout(550)
  await touch('touchEnd', [])
  assert.ok(await page.isVisible('#tooltip'))
  const selected = await area.getAttribute('aria-valuetext')
  await Promise.all([
    page.waitForResponse((r) => r.url().includes('/data?')),
    page.evaluate(() => document.querySelector('#pause').click())
  ])
  await page.waitForSelector('#dashboard[aria-busy=false]')
  if (selected !== (await area.getAttribute('aria-valuetext')))
    regressions.push('locked time moved on refresh')
  await page.touchscreen.tap(3, 5)
  assert.ok(await page.isHidden('#tooltip'))
  await page.close()
}

async function pausedNavigation(regressions) {
  const p = await browser.newPage({ timezoneId: 'UTC' })
  p.setDefaultTimeout(4000)
  p.on('pageerror', (e) => errors.push(e.message))
  const clock = 1788481197
  const original = [clock - 600, clock]
  let release
  const gate = new Promise((resolve) => {
    release = resolve
  })
  let reads = 0
  await p.route('**/session', (r) =>
    r.fulfill({ json: { version: 1, data: { writable: true, token: 'fixture' } } })
  )
  await p.route('**/api', (r) => r.fulfill({ json: { version: 1, data: { downMbps: 500, upMbps: 100 } } }))
  await p.route('**/data?*', async (r) => {
    const n = reads++
    const result = fixture(new URL(r.request().url()).searchParams, clock + n * 5)
    result.rows = result.rows.slice(0, n ? 1 : 2)
    if (n) {
      for (const item of [result, ...result.rows]) item.currentSeconds = 0
    }
    if (n === 1 || n === 2) await gate
    await r.fulfill({ json: result })
  })
  const ready = async () => p.waitForSelector('#dashboard[aria-busy=false]')
  const bounds = () => p.evaluate(() => [window.deviceCtx.from, window.deviceCtx.to])
  await p.goto(origin + '/#devices')
  await ready()
  const pending = p.waitForRequest((r) => r.url().includes('/data?'))
  await p.evaluate(() => window.deviceCtx.invalidateHistory())
  await pending
  // Independently arriving device metadata triggers render() during the history read.
  await p.evaluate(() => window.deviceCtx.updateDevices({ names: {} }))
  assert.ok(await p.isDisabled('[data-action=export]'))
  await p.click('#pause')
  assert.ok(await p.isDisabled('[data-action=export]'))
  release()
  await ready()
  if ((await p.locator('#rows tr').count()) !== 1)
    regressions.push('P1 stale ranking after immediate pause')
  const download = async () => {
    await p.click('[data-action=export]')
    const [file] = await Promise.all([p.waitForEvent('download'), p.click('[data-save=json]')])
    return JSON.parse(await readFile(await file.path(), 'utf8'))
  }
  const saved = await download()
  if (saved.rows.length !== 1) regressions.push('P1 stale export')
  assert.deepEqual([saved.from, saved.to], original)
  async function follow(selector) {
    await Promise.all([p.waitForResponse((r) => r.url().includes('/data?')), p.click(selector)])
    await ready()
  }
  await follow('#rows tr:first-child button.entry')
  if (String(await bounds()) !== String(original)) regressions.push('P2 detail drift')
  await follow('.back')
  if (String(await bounds()) !== String(original)) regressions.push('P2 list drift')
  assert.equal(await p.getAttribute('#pause', 'aria-label'), '恢复刷新')
  await follow('[data-range=hour]')
  const hour = await bounds()
  assert.equal(hour[1] - hour[0], 3600)
  assert.ok(hour[1] > clock)
  assert.equal(await p.getAttribute('#pause', 'aria-label'), '恢复刷新')
  await follow('#rows tr:first-child button.entry')
  if (String(await bounds()) !== String(hour)) regressions.push('P2 new preset drift')
  await follow('#pause')
  assert.ok((await bounds())[1] > hour[1])
  assert.equal(await p.getAttribute('#pause', 'aria-label'), '暂停刷新')
  await follow('#navigation [data-view=overview]')
  for (const id of ['live', 'usage']) {
    assert.equal(await p.innerText('[data-card=' + id + '] strong'), '↓ —')
    assert.equal(await p.innerText('[data-card=' + id + '] small'), '↑ —')
  }
  assert.match(await p.innerText('#stats .down .sub'), /^均速 /)
  assert.doesNotMatch(await p.innerText('#rows'), /\/s/)
  assert.notEqual(await p.innerText('#stats .down strong'), '—')
  await p.close()
}

function gate() {
  let release
  const wait = new Promise((resolve) => {
    release = resolve
  })
  return { wait, release }
}
function preference(value) {
  dispatchEvent(new StorageEvent('storage', { key: 'wrtflow.display.v1', newValue: JSON.stringify(value) }))
}

async function pendingHistory(regressions) {
  const p = await browser.newPage()
  p.setDefaultTimeout(4000)
  p.on('pageerror', (e) => errors.push(e.message))
  let barrier,
    writes = 0,
    reads = 0
  const write = gate()
  await p.route('**/session', (r) =>
    r.fulfill({ json: { version: 1, data: { writable: true, token: 'fixture' } } })
  )
  await p.route('**/api', (r) => r.fulfill({ json: { version: 1, data: {} } }))
  await p.route('**/manage', async (r) => {
    writes++
    await write.wait
    await r.fulfill({ json: { version: 1, data: {} } })
  })
  await p.route('**/data?*', async (r) => {
    reads++
    const result = fixture(new URL(r.request().url()).searchParams)
    result.rows = result.rows.slice(0, writes ? 1 : 2)
    if (barrier) await barrier.wait
    await r.fulfill({ json: result })
  })
  const ready = () => p.waitForSelector('#dashboard[aria-busy=false]')
  const block = async (selector) => {
    barrier = gate()
    await Promise.all([p.waitForRequest('**/data?*'), p.click(selector)])
  }
  const finish = async () => {
    barrier.release()
    barrier = null
    await ready()
  }
  const check = async (label) => {
    if (await p.isEnabled('.export')) regressions.push(label)
    await p.evaluate(() => {
      const b = document.querySelector('.export')
      b.disabled = false
      b.click()
    })
    if (await p.isVisible('#download')) {
      regressions.push(label + ' opened')
      await p.keyboard.press('Escape')
    }
  }
  await p.goto(origin + '/#overview')
  await ready()
  await block('[data-range=hour]')
  await p.click('#pause')
  await check('H1 pending period')
  await finish()
  await block('#navigation [data-view=devices]')
  await p.evaluate(preference, { bits: true })
  await check('H1 pending route')
  await finish()
  await p.click('.export')
  await Promise.all([p.waitForResponse('**/data?*'), p.goBack()])
  await ready()
  if (await p.isVisible('#download')) {
    regressions.push('M2 stale dialog after history back')
    await p.keyboard.press('Escape')
  }
  await Promise.all([p.waitForResponse('**/data?*'), p.click('#navigation [data-view=devices]')])
  await ready()
  await p.waitForFunction(() => window.deviceCtx?.writable)
  const count = reads
  const started = p.waitForRequest('**/manage')
  await p.evaluate(() => {
    window.deviceCtx
      .write('devices.merge', { keys: window.deviceCtx.data.rows.map((r) => r.key) })
      .catch(() => {})
  })
  await started
  if (await p.isEnabled('.export')) regressions.push('H2 pending write export')
  await p.evaluate(preference, { privacy: true })
  write.release()
  await p.evaluate(preference, { privacy: false })
  await p
    .waitForFunction(() => document.querySelectorAll('#rows tr').length === 1, {}, { timeout: 1500 })
    .catch(() => regressions.push('H2 stale ranking'))
  await ready()
  if (reads === count) regressions.push('H2 no reconciliation')
  assert.equal(writes, 1)
  assert.equal(await p.getAttribute('#pause', 'aria-label'), '恢复刷新')
  await p.close()
}

async function pauseReport(regressions) {
  const p = await browser.newPage()
  p.setDefaultTimeout(8000)
  p.on('pageerror', (e) => errors.push(e.message))
  const stale = gate()
  const ranges = []
  await p.route('**/session', (r) =>
    r.fulfill({ json: { version: 1, data: { writable: true, token: 'fixture' } } })
  )
  await p.route('**/api', async (r) => {
    const { args } = JSON.parse(new URLSearchParams(r.request().postData()).get('request'))
    ranges.push(args)
    const n = ranges.length
    if (n === 2) await stale.wait
    await r.fulfill({ json: { version: 1, data: { name: 'report' + n, current: args } } })
  })
  await p.goto(origin + '/#analytics/ranges')
  await p.waitForSelector('#feature output:has-text("report1")')
  await p.fill('#feature input', 'draft')
  await p.waitForRequest('**/api')
  await p.click('#pause')
  stale.release()
  await p.waitForTimeout(200)
  if (!/report1/.test(await p.innerText('#feature output'))) regressions.push('M1 late report')
  if (!(await p.evaluate(() => window.reportCtx.paused))) regressions.push('M1 paused context')
  if (ranges.length !== 2) regressions.push('M1 extra pause request')
  const updated = p.waitForResponse('**/api')
  await p.evaluate(preference, { bits: true })
  await updated
  await p.waitForFunction(() => window.reportCtx.bits)
  assert.deepEqual(ranges.at(-1), ranges[0])
  assert.equal(await p.inputValue('#feature input'), 'draft')
  const data = p.waitForRequest('**/data?*')
  await p.click('#navigation [data-view=devices]')
  const params = new URL((await data).url()).searchParams
  if (+params.get('to') !== ranges[0].to || +params.get('from') !== ranges[0].from)
    regressions.push('M1 bounds drift')
  await p.waitForSelector('#dashboard[aria-busy=false]')
  // Navigate away while a legacy request owns aria-busy.
  const legacy = gate()
  await p.route('**/data?*', async (r) => {
    await legacy.wait
    await r.abort()
  })
  await Promise.all([p.waitForRequest('**/data?*'), p.click('[data-range=hour]')])
  assert.equal(await p.getAttribute('#dashboard', 'aria-busy'), 'true')
  await p.evaluate(() => {
    location.hash = 'analytics/ranges'
  })
  legacy.release()
  await p.waitForSelector('#feature output:has-text("3600")')
  await p.waitForFunction(() => document.querySelector('#dashboard').ariaBusy === 'false')
  assert.equal(await p.evaluate(() => window.reportCtx.paused), true)
  await p.click('[data-range=week]')
  await p.waitForSelector('#feature output:has-text("604800")')
  await p.click('#pause')
  await p.waitForFunction(() => window.reportCtx.paused === false)
  await p.close()
}

async function lateCommit(regressions) {
  const p = await browser.newPage()
  p.setDefaultTimeout(4000)
  p.on('pageerror', (e) => errors.push(e.message))
  const commit = gate()
  let writes = 0,
    merged = false,
    checks = 0
  await p.route('**/session', (r) =>
    r.fulfill({ json: { version: 1, data: { writable: true, token: 'fixture' } } })
  )
  await p.route('**/api', (r) => {
    checks++
    return r.fulfill({ json: { version: 1, data: { device: { revision: checks === 1 ? 'old' : 'new' } } } })
  })
  await p.route('**/manage', async (r) => {
    writes++
    if (writes > 1) return r.abort()
    await commit.wait
    merged = true
    await r.fulfill({ json: { version: 1, data: {} } })
  })
  await p.route('**/data?*', (r) => {
    const result = fixture(new URL(r.request().url()).searchParams)
    result.rows = result.rows.slice(0, merged ? 1 : 2)
    return r.fulfill({ json: result })
  })
  await p.goto(origin + '/#devices')
  await p.waitForFunction(() => window.deviceCtx?.writable)
  await p.click('#pause')
  const started = p.waitForRequest('**/manage')
  await p.evaluate(() => {
    const old = window.deviceCtx
    window.oldDevice = old
    old.write('devices.merge', { keys: old.data.rows.map((r) => r.key) }).catch(() => {})
  })
  await started
  await p.evaluate(preference, { privacy: true })
  await p.waitForFunction(() => window.deviceCtx.privacy && window.oldDevice.signal.aborted)
  await p.waitForSelector('#dashboard[aria-busy=false]')
  assert.equal(await p.locator('#rows tr').count(), 2)
  if (await p.isEnabled('.export')) regressions.push('H2 provisional history exported')
  commit.release()
  await p
    .waitForFunction(() => document.querySelectorAll('#rows tr').length === 1, {}, { timeout: 1500 })
    .catch(() => regressions.push('H2 lost late commit'))
  await p.evaluate(preference, { privacy: false })
  await p.waitForFunction(() => window.deviceCtx.writable)
  if ((await p.locator('#rows tr').count()) !== 1 || (await p.isDisabled('.export')))
    regressions.push('H2 stale after privacy')
  assert.equal(writes, 1)
  await p.evaluate(() => {
    const key = window.deviceCtx.data.rows[0].key
    return window.deviceCtx
      .write('devices.split', { keys: [key], expected: { [key]: 'old' } })
      .catch(() => {})
  })
  await p.waitForResponse('**/api', { timeout: 1500 }).catch(() => regressions.push('H2 lost first check'))
  if (await p.isEnabled('.export')) regressions.push('H2 unknown write exported')
  await p
    .waitForFunction(() => !document.querySelector('.export').disabled, {}, { timeout: 3000 })
    .catch(() => regressions.push('H2 revision recovery'))
  if (checks !== 2) regressions.push('H2 missing revision checks')
  assert.equal(writes, 2)
  await p.evaluate(() => window.deviceCtx.write('devices.split', { keys: ['d:1'] }).catch(() => {}))
  await p.waitForSelector('#dashboard[aria-busy=false]')
  assert.equal(await p.isDisabled('.export'), true)
  assert.match(await p.getAttribute('#sync', 'title'), /未确认/)
  assert.equal(writes, 3)
  assert.equal(await p.getAttribute('#pause', 'aria-label'), '恢复刷新')
  await p.close()
}

async function explicitPause(regressions) {
  const p = await browser.newPage()
  p.setDefaultTimeout(4000)
  p.on('pageerror', (e) => errors.push(e.message))
  const pending = gate()
  let n = 0
  await p.route('**/session', (r) =>
    r.fulfill({ json: { version: 1, data: { writable: true, token: 'fixture' } } })
  )
  await p.route('**/api', async (r) => {
    const { args } = JSON.parse(new URLSearchParams(r.request().postData()).get('request'))
    if (++n === 2) await pending.wait
    await r.fulfill({ json: { version: 1, data: { name: 'report', current: args } } })
  })
  await p.goto(origin + '/#analytics/ranges')
  await p.waitForSelector('#feature output:has-text("600")')
  await p.fill('#feature input', 'draft')
  await Promise.all([p.waitForRequest('**/api'), p.click('[data-range=hour]')])
  if (!(await p.evaluate(() => window.reportCtx.explicitRange === true)))
    regressions.push('H1 missing explicit range')
  await p.click('#pause')
  pending.release()
  await p.waitForSelector('#feature output:has-text("3600")')
  assert.equal(await p.evaluate(() => window.reportCtx.paused), true)
  await Promise.all([p.waitForResponse('**/api'), p.evaluate(preference, { bits: true })])
  if (!(await p.evaluate(() => window.reportCtx.explicitRange === false)))
    regressions.push('H1 explicit preference')
  assert.equal(await p.inputValue('#feature input'), 'draft')
  assert.equal(n, 3)
  await p.close()
}
