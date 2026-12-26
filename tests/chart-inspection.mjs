import assert from 'node:assert/strict'
import test from 'node:test'
import { readFile } from 'node:fs/promises'
import { chromium } from 'playwright-core'
import { livePreview } from '../tools/preview-live.mjs'

// Run after npm run build. Only inject the missing intervals and event fixtures.
test('production analytics inspection follows the visible chart', async (t) => {
  const server = await livePreview({ count: 10 })
  t.after(() => server.stop())
  const browser = await chromium.launch({
    channel: process.env.CHROME_CHANNEL || 'chrome',
    args: ['--disable-background-networking']
  })
  t.after(() => browser.close())
  const p = await browser.newPage({
    viewport: { width: 320, height: 850 },
    hasTouch: true,
    reducedMotion: 'reduce'
  })
  p.setDefaultTimeout(7000)
  const errors = []
  let allMissing = false
  p.on('pageerror', (e) => errors.push(e.message))
  const labels = ['检测到路由器重启', '外网已断开', '外网已连接', '外网接口重新连接', '设备上线']
  await p.route('**/*', async (route) => {
    const req = route.request(),
      url = new URL(req.url())
    if (url.origin !== server.base) return route.abort()
    if (url.pathname === '/data') {
      const response = await route.fetch()
      const json = await response.json()
      json.events = [
        { at: json.from + 1, kind: 'system.storage', message: '隔离档案 private-conflict.json' }
      ]
      return route.fulfill({ response, json })
    }
    if (
      url.pathname != '/api' ||
      JSON.parse(new URLSearchParams(req.postData()).get('request'))?.method !== 'analytics.report'
    )
      return route.continue()
    const response = await route.fetch(),
      json = await response.json()
    const { lines } = json.data
    for (const l of lines)
      for (const pt of allMissing ? l.points : l.points.slice(0, 2)) pt.splice(2, 3, 0, 0, 0)
    json.data.events = ['system.reboot', 'wan.down', 'wan.up', 'wan.redial', 'device.online'].map(
      (kind, i) => ({
        kind,
        at: lines[0].points[i][0],
        message: i === 0 ? labels[0] : i === 4 ? 'online' : kind
      })
    )
    await route.fulfill({ response, json })
  })
  await p.goto(server.base + '/#analytics')
  await p.waitForSelector('.mc-area')
  await p.click('#pause')
  await p.locator('.an-list [data-line]').first().click()
  await p.waitForSelector('.mc-series:nth-child(2)')
  const area = p.locator('.mc-area'),
    slider = p.locator('.an-scrub'),
    point = p.locator('.an-point'),
    svg = p.locator('[data-chart=svg]')
  const second = p.locator('.mc-series').nth(1),
    name = (await second.locator('label').textContent()).trim()
  const max = await area.getAttribute('aria-valuemax')
  const check = (ok, msg) => {
    if (!ok) errors.push(msg)
  }
  const [file] = await Promise.all([p.waitForEvent('download'), svg.click()])
  const content = await readFile(await file.path(), 'utf8')
  assert.deepEqual(await area.locator('.event-marker title').allTextContents(), labels)
  check(
    !labels.some((l) => content.includes(l)) &&
      !/event-marker|wan\.(up|down|redial)|>online</.test(content),
    'analysis SVG contains event details'
  )
  await slider.press('Home')
  await slider.press('ArrowRight')
  check(
    (await area.getAttribute('aria-valuenow')) === '1' && (await point.textContent()).includes(labels[1]),
    'slider to chart and translated readout'
  )
  await area.press('Home')
  check((await slider.inputValue()) === '0', 'chart to slider')
  await second.locator('input').uncheck()
  check(!(await point.textContent()).includes(name), 'hidden device in inspector')
  await area.press('Home')
  await area.press('Shift+ArrowRight')
  await area.press('Enter')
  assert.equal(await area.getAttribute('aria-valuemax'), '1')
  check((await slider.getAttribute('max')) === '1', 'zoom slider max')
  check((await area.locator('.event-marker').count()) === 2, 'missing window events')
  check((await area.locator('.mc-gap').count()) === 1, 'missing window shading')
  check((await area.locator('svg text').count()) >= 2, 'missing window axis')
  assert.ok((await svg.isDisabled()) && (await p.isDisabled('[data-chart=peak]')))
  const box = await area.boundingBox()
  await area.hover({ position: { x: Math.floor(box.width / 4), y: 50 } })
  assert.equal(await slider.inputValue(), '0')
  assert.match(await p.innerText('.mc-readout'), /检测到路由器重启/)
  assert.match(await slider.getAttribute('aria-valuetext'), /检测到路由器重启/)
  await slider.press('End')
  check(
    (await area.getAttribute('aria-valuetext'))?.includes(labels[1]) &&
      (await point.textContent()).includes('无采样'),
    'missing window readout'
  )
  await p.click('[data-chart=reset]')
  assert.equal(await slider.getAttribute('max'), max)
  await second.locator('input').check()
  await p.selectOption('.an-mode', 'traffic')
  await area.press('End')
  await area.press('Shift+ArrowLeft')
  await area.press('Enter')
  check(
    (await slider.getAttribute('max')) === '1' && (await point.textContent()).includes(name),
    'reverse selection with device'
  )
  for (const colorScheme of ['light', 'dark']) {
    await p.emulateMedia({ colorScheme })
    assert.ok(await p.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
  }
  await p.tap('[data-chart=reset]')
  for (const colorScheme of ['light', 'dark']) {
    await p.emulateMedia({ colorScheme })
    await slider.press('End')
    const last = await point.textContent()
    for (const via of ['keyboard', 'touch']) {
      if (via === 'keyboard') await area.press('+')
      else await p.tap('[data-chart=zoom]')
      const end = await slider.getAttribute('max')
      assert.equal(+end, Math.ceil((+max + 1) / 2) - 1)
      const index = await slider.inputValue()
      check(
        index === end && (await point.textContent()) === last,
        colorScheme + ' ' + via + ' zoom ' + index + '/' + end
      )
      await p.tap('[data-chart=out]')
      assert.equal(await slider.getAttribute('max'), max)
      check((await point.textContent()) === last, colorScheme + ' zoom out lost selection')
      await slider.press('End')
    }
    assert.ok(await p.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
  }
  await p.click('#tabs [data-action=menu]')
  await p.click('#menu [data-action=preferences]')
  await p.click('[data-option=privacy]')
  await p.click('#preferences .primary')
  await p.waitForSelector('[data-chart=svg][hidden]', { state: 'attached' })
  assert.equal(await area.locator('.event-marker').count(), 0)
  assert.ok(!((await point.textContent()) + (await slider.getAttribute('aria-valuetext'))).includes(name))
  const toggle = async (id, count) => {
    await p.locator('.an-list [data-line="' + id + '"]').click()
    await p.waitForFunction((n) => document.querySelectorAll('.mc-series').length === n, count)
  }
  const verify = async (ids) => {
    const expected = ids.map((i) => '设备 ' + i)
    const actual = (await p.locator('.mc-series label').allTextContents()).slice(1)
    check(JSON.stringify(expected) === JSON.stringify(actual), 'legend ' + actual + ' expected ' + expected)
    await slider.press('End')
    for (const alias of expected) {
      assert.ok((await p.innerText('.an-peaks')).includes(alias))
      check(
        (await point.textContent()).includes(alias) &&
          (await slider.getAttribute('aria-valuetext')).includes(alias),
        'inspector ' + alias
      )
    }
    if (allMissing) {
      assert.equal(await area.locator('.mc-gap').count(), ids.length + 1)
      assert.equal((await point.textContent()).match(/无采样/g)?.length, ids.length + 1)
      assert.ok(await p.isDisabled('[data-chart=peak]'))
    }
    assert.ok((await svg.isHidden()) && (await svg.isDisabled()))
    assert.equal(await area.locator('.event-marker').count(), 0)
    assert.ok(!(await p.innerHTML('.an-chart')).includes(name))
  }
  if (await p.locator('.an-list [data-line][aria-pressed=true]').count()) await toggle(0, 1)
  for (allMissing of [false, true]) {
    await toggle(2, 2)
    await toggle(0, 3)
    await verify([3, 1])
    await toggle(2, 2)
    await verify([1])
    await toggle(0, 1)
  }
  // Start in privacy mode, then verify each shared chart after leaving it.
  await p.setViewportSize({ width: 1440, height: 900 })
  await p.goto(server.base + '/#overview')
  await p.waitForSelector('#dashboard[aria-busy=false]')
  const markers = p.locator('#plot-area .event-marker title')
  for (const view of ['overview', 'devices', 'interfaces']) {
    if (view !== 'overview') {
      await Promise.all([p.waitForResponse('**/data?*'), p.click('#navigation [data-view=' + view + ']')])
      await p.waitForSelector('#dashboard[aria-busy=false]')
    }
    for (const privacy of [true, false]) {
      await p.click('.sidebar [data-action=preferences]')
      await p.setChecked('[data-option=privacy]', privacy)
      await p.click('#preferences .primary')
      await p.click('.export')
      const [download] = await Promise.all([p.waitForEvent('download'), p.click('[data-save=svg]')])
      const body = await readFile(await download.path(), 'utf8')
      assert.match(body, /流量趋势/)
      check(
        !/event-marker|private-conflict|隔离档案|system\.storage/.test(body),
        'main SVG ' + view + ' privacy=' + privacy
      )
      await p.keyboard.press('Escape')
      assert.deepEqual(await markers.allTextContents(), privacy ? [] : ['隔离档案 private-conflict.json'])
    }
  }
  assert.deepEqual(errors, [])
})
