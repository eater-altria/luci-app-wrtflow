import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import test from 'node:test'
import { build } from 'esbuild'
import { chromium } from 'playwright-core'
import { plotModel } from '../web/chart.js'
import { units } from '../web/lib.js'

test('binary byte axes and decimal bit axes', () => {
  const old = units.slice()
  try {
    units.splice(1, 2, 'KiB', 'MiB')
    const model = (n, bits = false) => plotModel([[1, 2, n, 0, 1]], 'speed', bits, { down: true })
    assert.equal(model(1023).unit, 'B/s')
    assert.equal(model(1024 ** 2).scale, 1024 ** 2)
    assert.equal(model(125000, true).unit, 'Mbit/s')
    assert.equal(model(125000, true).scale, 125000)
  } finally {
    units.splice(0, units.length, ...old)
  }
})

test('offline chart gestures', async (t) => {
  const browser = await chromium.launch({ channel: process.env.CHROME_CHANNEL || 'chrome' })
  t.after(() => browser.close())
  const p = await browser.newPage({ offline: true, hasTouch: true, viewport: { width: 320, height: 740 } })
  p.setDefaultTimeout(3000)
  const errors = []
  p.on('pageerror', (e) => errors.push(e.message))
  const { outputFiles } = await build({
    entryPoints: ['web/chart.js'],
    bundle: true,
    write: false,
    globalName: 'charts'
  })
  await p.setContent(await readFile('web/index.html', 'utf8'))
  for (const file of ['style', 'features/analytics', 'chart-interactions']) {
    await p.addStyleTag({ content: await readFile('web/' + file + '.css', 'utf8') })
  }
  await p.addScriptTag({ content: outputFiles[0].text })
  await p.evaluate(() => {
    const start = 1700000000
    const series = Array.from({ length: 20 }, (_, i) => [
      start + i * 5,
      start + i * 5 + 5,
      i * 100,
      500,
      i === 10 ? 0 : 5
    ])
    const events = [{ at: start + 56, kind: 'system.reboot', message: '重启 <&>' }]
    const lines = ['Alpha', 'Beta'].map((name, i) => ({
      key: 'd:' + i,
      name,
      points: series.map(([a, z, d, u, n]) => [a, z, d * (i + 1), u, n])
    }))
    const draw = charts.chart()
    window.main = (privacy, up = true) =>
      draw(
        { series, covered: 95, first: start, from: start, to: start + 100, step: 5 },
        { metric: 'speed', lines: { down: true, up }, events, privacy }
      )
    main(false)
    const host = document.querySelector('#feature')
    host.hidden = false
    host.innerHTML = '<section class="an"><article><div class="an-chart"></div></article></section>'
    window.render = (extra = {}) => {
      window.cleanup?.()
      window.cleanup = charts.multiChart(host.querySelector('.an-chart'), {
        lines,
        events,
        onSelect: (key) => (window.selected = key),
        ...extra
      })
    }
    render()
  })
  const drag = async (el) => {
    await el.scrollIntoViewIfNeeded()
    const { x, y, width, height } = await el.boundingBox()
    await p.mouse.move(x + width * 0.32, y + height / 2)
    await p.mouse.down()
    await p.mouse.move(x + width * 0.8, y + height / 2, { steps: 5 })
    await p.mouse.up()
  }
  const main = p.locator('#plot-area'),
    multi = p.locator('.multi-chart [role=slider]')
  const end = async (el) => Number(await el.getAttribute('aria-valuemax'))
  await t.test('main brush resets and exports only visible series', async () => {
    assert.equal(await end(main), 19)
    await drag(main)
    assert.ok((await end(main)) < 19)
    await main.dblclick()
    assert.equal(await end(main), 19)
    await main.press('Home')
    await main.press('Shift+ArrowRight')
    await main.press('Enter')
    assert.equal(await end(main), 1)
    await main.press('0')
    assert.equal(await end(main), 19)
    const exported = await p.evaluate(() => charts.exportPlot())
    assert.match(exported, /流量趋势/)
    assert.equal(await main.locator('.event-marker title').textContent(), '重启 <&>')
    const one = await p.evaluate(() => {
      document.querySelector('[data-line=up]').setAttribute('aria-pressed', 'false')
      main(false, false)
      const svg = charts.exportPlot()
      document.querySelector('[data-line=up]').setAttribute('aria-pressed', 'true')
      return svg
    })
    assert.match(one, /下载/)
    assert.doesNotMatch(one, /上传|fill-upload|curve upload/)
    await p.evaluate(() => main(true))
    assert.doesNotMatch(await p.evaluate(() => charts.exportPlot()), /重启/)
    await p.evaluate(() => main(false))
    for (const svg of [exported, one, await p.evaluate(() => charts.exportPlot())])
      assert.doesNotMatch(svg, /重启|system\.reboot|event-marker/, 'main SVG contains annotations')
  })
  await t.test('multi brush, peak, missing intervals and keyboard', async () => {
    assert.equal(await multi.count(), 1)
    await drag(multi)
    assert.ok((await end(multi)) < 19)
    await multi.dblclick()
    assert.equal(await end(multi), 19)
    await multi.press('Home')
    assert.match(await multi.getAttribute('aria-valuetext'), /Alpha/)
    for (let i = 0; i < 10; i++) await multi.press('ArrowRight')
    assert.match(await multi.getAttribute('aria-valuetext'), /无采样/)
    assert.ok((await multi.locator('.mc-gap').count()) > 0)
    assert.equal(await multi.locator('.mc-peak').count(), 2)
    await p.evaluate(() => render())
    assert.equal(await multi.getAttribute('aria-valuenow'), '10')
    assert.equal(await multi.evaluate((el) => el === document.activeElement), true)
    await p.click('[data-chart=zoom]')
    assert.ok((await end(multi)) < 19)
    await p.click('[data-chart=reset]')
    assert.equal(await end(multi), 19)
  })
  await t.test('320px touch, hover, long press, refresh and cancellation', async () => {
    const session = await p.context().newCDPSession(p)
    const touch = (type, touchPoints) => session.send('Input.dispatchTouchEvent', { type, touchPoints })
    for (const colorScheme of ['light', 'dark']) {
      await p.emulateMedia({ colorScheme })
      for (const area of [main, multi]) {
        await area.scrollIntoViewIfNeeded()
        const { x, y, width, height } = await area.boundingBox()
        const start = { x: x + 0.3 * width, y: y + height * 0.45 },
          finish = { ...start, x: x + 0.77 * width }
        await touch('touchStart', [start])
        await touch('touchMove', [finish])
        await touch('touchEnd', [])
        assert.ok((await end(area)) < 19)
        await area.press('0')
        assert.equal(await end(area), 19)
      }
      await multi.hover()
      assert.match(await multi.getAttribute('aria-valuetext'), /Alpha/)
      const { x, y, width, height } = await multi.boundingBox()
      const hit = { x: x + width * 0.32, y: y + height / 2 }
      await touch('touchStart', [hit])
      await p.waitForTimeout(580)
      const at = await multi.getAttribute('aria-valuetext')
      assert.match(at, /Beta/)
      await touch('touchMove', [{ ...hit, x: x + width * 0.8 }])
      await touch('touchEnd', [])
      assert.equal(await multi.getAttribute('aria-valuetext'), at)
      await p.evaluate(() => render())
      assert.equal(await multi.getAttribute('aria-valuetext'), at)
      await p.touchscreen.tap(1, 1)
      assert.equal(await multi.getAttribute('aria-valuetext'), null)
      await p.click('[data-chart=peak]')
      assert.equal(await multi.getAttribute('aria-valuenow'), '19')
      await multi.press('Escape')
      assert.equal(await p.evaluate(() => document.documentElement.scrollWidth), 320)
      assert.equal(
        await p
          .locator('.mc-wrap button')
          .evaluateAll((bs) =>
            bs.every((b) => b.offsetHeight >= 44 && b.getBoundingClientRect().right <= innerWidth)
          ),
        true
      )
    }
  })
  await t.test('legend and restricted SVG', async () => {
    const toggles = p.locator('.multi-chart input[type=checkbox]')
    assert.equal(await toggles.count(), 2)
    await toggles.first().uncheck()
    assert.equal(await multi.locator('g[data-index]').count(), 1)
    const [file] = await Promise.all([p.waitForEvent('download'), p.click('[data-chart=svg]')])
    const text = await readFile(await file.path(), 'utf8')
    assert.equal(
      await p.evaluate(
        (text) =>
          new DOMParser().parseFromString(text, 'image/svg+xml').querySelector('parsererror') === null,
        text
      ),
      true
    )
    assert.match(text, /双向合计/)
    assert.match(text, /Beta/)
    assert.match(await multi.innerHTML(), /重启 &lt;&amp;&gt;/)
    assert.doesNotMatch(text, /重启|system\.reboot|event-marker/, 'analysis SVG contains annotations')
    assert.match(text, /B\/s/)
    assert.doesNotMatch(text, /Alpha|d:1/)
    await p.locator('.multi-chart button').last().press('Enter')
    assert.equal(await p.evaluate(() => window.selected), 'd:1')
    await p.evaluate(() => render({ privacy: true }))
    assert.equal(await p.locator('[data-chart=svg]:visible').count(), 0)
    assert.doesNotMatch(await p.innerHTML('#feature'), /Alpha|Beta|重启/)
  })
  await t.test('history gate, refresh, gaps, and empty selections', async () => {
    await p.evaluate(() => {
      const root = document.querySelector('.an-chart')
      root.parentNode.classList.add('an-results')
      const json = document.createElement('button')
      json.dataset.export = 'json'
      json.disabled = true
      root.after(json)
      render()
    })
    const save = p.locator('[data-chart=svg]')
    assert.equal(await save.isDisabled(), true)
    await p.evaluate(() => (document.querySelector('[data-export=json]').disabled = false))
    assert.equal(await save.isEnabled(), true)
    await p.evaluate(() => (document.querySelector('[data-export=json]').hidden = true))
    assert.equal(await save.isVisible(), false)
    await p.evaluate(() => {
      document.querySelector('[data-export=json]').remove()
      render({
        canExport: () => false,
        lines: [
          {
            key: 'k',
            name: '长名称'.repeat(16),
            points: [
              [1, 3, 10, 20, 2],
              [6, 8, 5, 5, 2]
            ]
          }
        ]
      })
    })
    assert.equal(await save.isDisabled(), true)
    await multi.press('Home')
    await multi.press('ArrowRight')
    assert.match(await multi.getAttribute('aria-valuetext'), /无采样/)
    assert.equal(await p.evaluate(() => document.documentElement.scrollWidth), 320)
    await p.evaluate(() => render({ lines: [{ key: 'k', name: '无数据', points: [[0, 1, 1, 1, 0]] }] }))
    assert.equal(await save.isDisabled(), true)
    assert.equal(await multi.locator('.mc-peak').count(), 0)
    await p.evaluate(() => cleanup())
    assert.equal(await multi.count(), 0)
  })
  assert.deepEqual(errors, [])
})
