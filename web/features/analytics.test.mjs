import { readFile } from 'node:fs/promises'
import test from 'node:test'
import assert from 'node:assert/strict'
import { build } from 'esbuild'
import { chromium } from 'playwright-core'
import { fileURLToPath } from 'node:url'

async function analyticsPage(t, timezoneId = 'UTC') {
  const { outputFiles } = await build({
    stdin: {
      contents: "export {featureHost} from '../host.js';export {mount} from './analytics.js'",
      resolveDir: fileURLToPath(new URL('.', import.meta.url))
    },
    write: false,
    bundle: true,
    globalName: 'app'
  })
  const browser = await chromium.launch({ channel: process.env.CHROME_CHANNEL || 'chrome', headless: true })
  t.after(() => browser.close())
  const page = await browser.newPage({ offline: true, timezoneId })
  page.setDefaultTimeout(5000)
  await page.setContent('<main></main>')
  await page.addScriptTag({ content: outputFiles[0].text })
  return page
}

test('host range change during initial analytics read wins over the delayed response', async (t) => {
  const page = await analyticsPage(t)
  const result = await page.evaluate(async () => {
    const calls = [],
      errors = []
    let release
    const first = new Promise((resolve) => (release = resolve))
    const read = async (_, args) => {
      calls.push(args.from)
      if (calls.length === 1) await first
      const current = { from: args.from, to: args.to, covered: 5, resolution: 5, windows: 0 }
      const measured = { down: 123, downAt: args.from }
      return {
        current: { ...current, measured },
        previous: { ...current, ...args.compare },
        billing: current,
        step: 60,
        devices: [],
        groups: [],
        interfaces: [],
        calendar: {},
        heat: Array(168).fill({ covered: 0, down: 0, up: 0 }),
        events: [],
        lines: [
          { key: 'wan', name: 'WAN', points: [[args.from, args.from + 5, 615, 0, 5]], measured },
          {
            key: 'd:a',
            name: 'A',
            points: [[args.from, args.from + 5, 400, 0, 5]],
            merged: true,
            peak: { total: 80, down: 80, up: 0 }
          }
        ]
      }
    }
    const host = app.featureHost(
      document.querySelector('main'),
      async () => ({ read }),
      (e) => errors.push(String(e))
    )
    const update = (from) => host.update(app.mount, { from, to: 1700003600 })
    await update(1700000000)
    document.querySelector('[name=bill]').value = '17'
    const refreshed = update(1699997000)
    await new Promise((resolve) => setTimeout(resolve, 0))
    release()
    await refreshed
    await new Promise((resolve) => setTimeout(resolve, 0))
    const summary = document.querySelector('.an-summary').textContent
    const bill = document.querySelector('[name=bill]').value
    const peaks = document.querySelector('.an-peaks').textContent
    host.dispose()
    return { calls, errors, bill, summary, peaks }
  })
  assert.deepEqual(result.errors, [])
  assert.deepEqual(result.calls, [1700000000, 1699997000])
  assert.equal(result.bill, '17')
  assert.match(result.summary, /实测峰值 ↓ 123 B\/s/)
  assert.match(result.summary, /对比期 WAN · 无留存实测峰值/)
  assert.match(result.peaks, /多 MAC 同帧聚合峰值 80 B\/s/)
  assert.doesNotMatch(result.peaks, /实测峰值/)
  assert.match(result.summary, /1\.8 小时/)
})

test('analytics refresh, privacy and missing overlays with the real host', async (t) => {
  const page = await analyticsPage(t)
  await page.evaluate(() => {
    const device = { key: 'd:02:00:00:00:00:01', name: 'PrivatePhone' }
    const link = { key: 'i:wan', name: 'PrivateLink' }
    window.calls = []
    const read = async (_, args, signal) => {
      calls.push(args)
      if (!args.compare && window.holdHeat) {
        await new Promise((resolve) => (window.releaseHeat = resolve))
        if (window.failHeat) throw Error()
      }
      if (window.blockHeat && !args.compare)
        await new Promise((_, reject) =>
          signal.addEventListener('abort', () => reject(signal.reason), { once: true })
        )
      if (window.block) {
        window.block = false
        await new Promise((resolve) => (window.release = resolve))
        if (window.failReport) throw Error()
      }
      const current = { from: args.from, to: args.to, covered: 5, resolution: 5, windows: 0 }
      const devices = args.from === 1700001000 ? [device] : []
      if (window.reverse) devices.unshift({ key: 'd:other', name: 'Other' })
      return {
        current,
        previous: { ...current, ...args.compare },
        billing: current,
        step: 60,
        devices,
        groups: [
          { key: 'g:', name: '未设置分组' },
          { key: 'g:未设置分组', name: '未设置分组' }
        ],
        interfaces: [link],
        calendar: {},
        heat: Array(168).fill({ covered: 0, down: 0, up: 0 }),
        events: [{ at: args.from, kind: 'device.new', message: device.key }],
        lines: [
          { key: 'wan', name: 'WAN' },
          ...[...devices, link].filter((x) => args.keys.includes(x.key))
        ].map((x) => ({ ...x, points: [[args.from, args.from + 5, 1, 0, 5]] }))
      }
    }
    window.host = app.featureHost(
      document.querySelector('main'),
      async () => ({ read }),
      (e) => {
        throw e
      }
    )
    window.refreshRange = (from, to, preempt) =>
      host.update(app.mount, { from, to, privacy: false }, { read, preempt })
    window.update = (from, privacy = false) =>
      host.update(app.mount, { from: 1700000000 + from, to: 1700500000, privacy })
  })
  const reset = async (privacy = false) => {
    await page.evaluate(async (privacy) => {
      host.dispose()
      calls.length = 0
      await update(1000, privacy)
    }, privacy)
    await page.waitForSelector('[data-line]')
  }
  for (const explicitRange of [undefined, true])
    await t.test('pause during range change keeps target and export ' + explicitRange, async () => {
      await reset()
      const to = 1700500005,
        from = to - (explicitRange ? 499000 : 3600)
      await page.evaluate(
        async ({ from, to, explicitRange }) => {
          window.block = true
          window.change = host.update(app.mount, { from, to, privacy: false, explicitRange })
          await new Promise((r) => setTimeout(r, 0))
          host.setPaused(true)
        },
        { from, to, explicitRange }
      )
      const hidden = await page.locator('.an-results').isHidden()
      await page.evaluate(async () => {
        release()
        await change
      })
      const [file] = await Promise.all([page.waitForEvent('download'), page.click('[data-export=json]')])
      const { current } = JSON.parse(await readFile(await file.path(), 'utf8'))
      assert.deepEqual([current.from, current.to], [from, to])
      assert.ok(hidden)
      await page.evaluate(() => document.querySelector('form').requestSubmit())
      assert.equal(await page.evaluate(() => calls.at(-1).from), from)
    })
  for (const explicitRange of [false, true])
    await t.test('paused failed range read respects explicitRange=' + explicitRange, async () => {
      await reset()
      const visible = await page.evaluate(async (explicitRange) => {
        window.block = true
        window.failReport = true
        const change = host.update(app.mount, {
          from: 1700000999,
          to: 1700500005,
          privacy: false,
          explicitRange
        })
        await new Promise((r) => setTimeout(r, 0))
        host.setPaused(true)
        release()
        await change
        window.failReport = false
        return !document.querySelector('.an-results').hidden
      }, explicitRange)
      assert.equal(visible, !explicitRange)
      assert.equal(await page.isEnabled('[data-export=json]'), !explicitRange)
    })
  for (const fail of [false, true])
    await t.test('pause freezes automatic heatmap completion, failure=' + fail, async () => {
      await reset()
      await page.click('[data-span="30"]')
      await page.focus('[data-hour="115"]')
      const before = await page.innerText('.an-range')
      await page.evaluate((fail) => {
        window.failHeat = fail
        window.holdHeat = true
        window.releaseHeat = null
        window.rolling = refreshRange(1700001005, 1700500005, false)
      }, fail)
      await page.waitForFunction(() => !!window.releaseHeat)
      assert.equal(await page.innerText('.an-range'), before)
      await page.evaluate(async () => {
        host.setPaused(true)
        window.holdHeat = false
        releaseHeat()
        await rolling
      })
      assert.equal(await page.innerText('.an-range'), before)
      assert.equal(await page.evaluate(() => document.activeElement.dataset.hour), '115')
      await page.click('[data-span="30"]')
      assert.notEqual(await page.innerText('.an-range'), before)
    })
  await t.test('rolling heatmap retains selected hour and focus', async () => {
    await reset()
    await page.setViewportSize({ width: 320, height: 780 })
    await page.click('[data-span="30"]')
    await page.focus('[data-hour="115"]')
    await page.evaluate(() => refreshRange(1700001005, 1700500005, false))
    assert.equal(await page.evaluate(() => document.activeElement.dataset.hour), '115')
    assert.match(await page.innerText('.an-hours output'), /周五 19/)
  })
  for (const mode of ['30', 'year'])
    await t.test('same-end preemption resumes ' + mode, async () => {
      await reset()
      await page.evaluate(() => (window.blockHeat = true))
      await page.click('[data-span="' + mode + '"]')
      await page.evaluate(() => {
        window.blockHeat = false
        return refreshRange(1700001100, 1700500000, true)
      })
      assert.equal(await page.locator('[data-heat-retry]').count(), 0)
      assert.equal(await page.locator('[data-hour]').count(), 168)
      assert.equal(await page.locator('[data-date]').count(), mode === '30' ? 30 : 365)
    })
  await t.test('slow polling publishes a result and coalesces queued periods', async () => {
    await reset()
    const result = await page.evaluate(async () => {
      host.dispose()
      calls.length = 0
      const tick = (i) =>
        host.update(
          app.mount,
          { from: 1700001000 + i * 5, to: 1700500000 + i * 5, privacy: false },
          { preempt: false }
        )
      const flush = () => new Promise((r) => setTimeout(r, 0))
      window.block = true
      await tick(0)
      const first = release
      window.block = true
      const a = tick(1)
      await flush()
      const second = release
      const b = tick(2),
        c = tick(3)
      await flush()
      const before = calls.length
      window.block = true
      first()
      second()
      await flush()
      const published = !document.querySelector('.an-results').hidden
      window.block = false
      release()
      await Promise.all([a, b, c])
      return [before, calls.map((x) => x.from), published]
    })
    assert.deepEqual(result, [2, [1700001000, 1700001005, 1700001015], true])
  })
  await t.test('ranking focus follows identity through reorder', async () => {
    await reset()
    await page.focus('[data-line]')
    await page.evaluate(async () => {
      window.reverse = true
      await update(1000)
      window.reverse = false
    })
    assert.equal(await page.getAttribute(':focus', 'data-line'), '1')
    await page.focus('[data-device="1"]')
    await page.evaluate(() => update(1000))
    assert.equal(await page.getAttribute(':focus', 'data-device'), '0')
  })
  await t.test('rolling heatmap follows the exact end within a day', async () => {
    await reset()
    await page.click('[data-span="30"]')
    await page.evaluate(() => host.update(app.mount, { from: 1700001000, to: 1700500300, privacy: false }))
    assert.deepEqual(await page.evaluate(() => [calls.at(-1).to, !!calls.at(-1).compare]), [
      1700500300,
      false
    ])
  })
  await t.test('calendar comparison falls back within the API limit', async () => {
    await reset()
    await page.selectOption('[name=period]', 'month')
    await page.click('.an-action')
    await page.evaluate(() =>
      host.update(app.mount, {
        from: Date.UTC(2023, 2, 30) / 1000,
        to: Date.UTC(2024, 2, 30) / 1000,
        privacy: false
      })
    )
    const q = await page.evaluate(() => calls.at(-1))
    assert.equal(q.compare.to - q.compare.from, 366 * 86400)
    assert.match(await page.innerText('.an-summary'), /等时长/)
  })
  await t.test('a delayed second request cannot block the third', async () => {
    await reset()
    const starts = await page.evaluate(async () => {
      window.block = true
      const second = update(2000)
      await new Promise((r) => setTimeout(r, 0))
      const third = update(3000)
      await new Promise((r) => setTimeout(r, 0))
      const starts = calls.map((c) => c.from)
      release()
      await Promise.all([second, third])
      return starts
    })
    assert.deepEqual(starts, [1700001000, 1700002000, 1700003000])
    assert.match(await page.innerText('.an-summary'), /23:03:20/)
  })
  await t.test('privacy redraw precedes network completion', async () => {
    await reset()
    await page.click('[data-line]')
    await page.waitForFunction(() =>
      document.querySelector('.an-chart').textContent.includes('PrivatePhone')
    )
    const state = await page.evaluate(async () => {
      window.block = true
      const wait = update(1000, true)
      await new Promise((r) => setTimeout(r, 0))
      const state = {
        html: document.querySelector('main').innerHTML,
        exports: document.querySelectorAll('[data-export]:enabled:not([hidden])').length
      }
      release()
      await wait
      return state
    })
    assert.equal(state.html.includes('PrivatePhone') || state.html.includes('02:00:00:00:00:01'), false)
    assert.equal(state.exports, 0)
    assert.equal(await page.locator('[data-export]:enabled').count(), 0)
    assert.equal(await page.locator('[data-export]:visible').count(), 0)
    assert.equal(await page.locator('[data-device]').innerText(), '设备 1')
  })
  await t.test('leaving privacy restores export controls', async () => {
    await reset(true)
    await page.evaluate(() => update(1000, false))
    assert.equal(await page.locator('[data-export]:visible:enabled').count(), 2)
  })
  await t.test('the system category remains distinct from a user group with the same label', async () => {
    await reset()
    await page.selectOption('.an-tab', 'groups')
    assert.deepEqual(await page.locator('.an-list strong').allTextContents(), [
      '未设置分组（系统分类）',
      '未设置分组'
    ])
  })
  await t.test('missing overlays are removed without losing valid lines', async () => {
    await reset()
    await page.click('[data-line]')
    await page.selectOption('.an-tab', 'interfaces')
    await page.click('[data-line]')
    await page.evaluate(() => update(2000))
    assert.match(await page.innerText('[role=status]'), /无记录/)
    await page.evaluate(() => update(3000))
    assert.deepEqual(await page.evaluate(() => calls.at(-1).keys), ['i:wan'])
  })
})

test('heatmaps keep civil weeks, keyboard navigation and the report range', async (t) => {
  const page = await analyticsPage(t)
  await page.addStyleTag({ path: fileURLToPath(new URL('../style.css', import.meta.url)) })
  await page.addStyleTag({ path: fileURLToPath(new URL('analytics.css', import.meta.url)) })
  await page.evaluate(() => {
    const to = Date.UTC(2024, 2, 20) / 1000
    window.reads = []
    window.routes = []
    const read = async (method, args) => {
      reads.push({ method, ...args })
      if (window.failure) throw Error()
      if (window.delay) await new Promise((resolve) => (window.resume = resolve))
      const current = { from: args.from, to: args.to, windows: 2, covered: 1800, resolution: 60 }
      const keys = ['wan', ...args.keys]
      const heat = Array.from({ length: 168 }, (_, i) => ({ covered: i ? 60 : 0, down: i, up: i }))
      return {
        current,
        previous: args.compare && { ...current, ...args.compare },
        billing: current,
        heat,
        step: 60,
        events: [],
        groups: [],
        calendar: {
          '2024-02-29': { covered: 86400, down: 900, up: 100 },
          '2024-03-19': { covered: 1800, down: 0, up: 0 }
        },
        devices: [{ key: 'd:a', name: 'Desk' }],
        interfaces: [{ key: 'i:x', name: 'Link' }],
        lines: keys.map((key) => ({
          key,
          name: key,
          points: [
            [args.from, args.from + 60, 60, 120, 60],
            [args.from + 60, args.from + 120, 0, 0, 0]
          ]
        }))
      }
    }
    window.closePage = app.mount(document.querySelector('main'), {
      read,
      refresh: (fn) => (window.refresh = fn),
      go: (...route) => routes.push(route),
      from: to - 1800,
      to,
      now: to,
      signal: new AbortController().signal
    })
  })
  await page.waitForSelector('[data-cell]')
  await t.test('hour intensity is also encoded by a variable-width mark', async () => {
    const widths = await page.evaluate(() =>
      [1, 2, 3, 4].map((level) => {
        const cell = document.querySelector('.an-hours [data-hour][data-level="' + level + '"]')
        const style = getComputedStyle(cell, '::after')
        if (style.backgroundColor !== getComputedStyle(cell).color || parseFloat(style.height) < 3) return 0
        return parseFloat(style.width)
      })
    )
    assert.ok(
      widths.every((v, i) => v > (i ? widths[i - 1] : 0)),
      String(widths)
    )
    const gap = page.locator('.an-hours [data-hour="0"]')
    assert.match(await gap.getAttribute('aria-label'), /无采样/)
    assert.equal(await gap.getAttribute('data-level'), 'missing')
    assert.equal(await gap.locator('[aria-hidden="true"]').count(), 1)
  })
  await t.test('single day and insufficient samples', async () => {
    assert.ok((await page.locator('[data-cell]').first().boundingBox()).width <= 48)
    assert.match(await page.innerText('.an-summary'), /还需 18 个/)
  })
  await t.test('leap date, missing vs idle and keyboard', async () => {
    await page.click('[data-span="30"]')
    await page.waitForSelector('[data-date="2024-02-29"]')
    assert.equal(await page.locator('[data-date]').count(), 30)
    const leap = page.locator('[data-date="2024-02-29"]')
    assert.match(await leap.getAttribute('aria-label'), /周四.*1 KB/)
    assert.match(await page.getAttribute('[data-date="2024-03-19"]', 'aria-label'), /0 B/)
    assert.match(await page.getAttribute('[data-date="2024-03-01"]', 'aria-label'), /无采样/)
    await leap.focus()
    await page.keyboard.press('ArrowRight')
    assert.equal(await page.getAttribute(':focus', 'data-date'), '2024-03-07')
    await page.keyboard.press('ArrowDown')
    assert.equal(await page.getAttribute(':focus', 'data-date'), '2024-03-08')
    await page.keyboard.press('Enter')
    assert.match(await page.innerText('.an-calendar output'), /2024-03-08/)
    await page.click('[data-span="year"]')
    await page.waitForFunction(() => document.querySelectorAll('[data-date]').length === 366)
    assert.equal(await page.locator('[data-date][tabindex="0"]').count(), 1)
    assert.equal(await page.locator('[data-hour]').count(), 168)
    assert.equal(await page.evaluate(() => reads.at(-1).to - reads.at(-1).from), 366 * 86400)
    await page.selectOption('.an-calendar select', { label: '2024-12' })
    assert.equal(await page.getAttribute(':focus', 'data-date'), '2024-12-01')
    await page.locator('[data-hour="0"]').press('ArrowDown')
    assert.equal(await page.getAttribute(':focus', 'data-hour'), '24')
    await page.selectOption('.an-year', '2023')
    await page.waitForFunction(() => document.querySelectorAll('[data-date]').length === 365)
    await page.evaluate(() => (window.failure = true))
    await page.click('[data-span="30"]')
    await page.waitForSelector('[data-heat-retry]')
    assert.ok(await page.isVisible('.an-summary'))
    await page.evaluate(() => (window.failure = false))
    await page.click('[data-heat-retry]')
    await page.waitForSelector('[data-date="2024-02-29"]')
    await page.click('[data-span="current"]')
    assert.equal(await page.locator('[data-date]').count(), 1)
  })
  await t.test('late annual response cannot replace the current heatmap', async () => {
    await page.evaluate(() => (window.delay = true))
    await page.click('[data-span="year"]')
    await page.click('[data-span="current"]')
    await page.evaluate(() => {
      window.delay = false
      window.resume()
    })
    assert.equal(await page.locator('[data-date]').count(), 1)
    assert.equal(await page.getAttribute('[data-span="current"]', 'aria-pressed'), 'true')
    await page.locator('[data-hour="42"]').focus()
    await page.evaluate(() => window.refresh())
    assert.equal(await page.getAttribute(':focus', 'data-hour'), '42')
  })
  await t.test('line legend and keyboard point inspection', async () => {
    await page.click('[data-line]')
    await page.locator('.multi-chart button').last().press('Enter')
    assert.deepEqual(await page.evaluate(() => routes.at(-1)), ['devices', 'd:a'])
    await page.selectOption('.an-tab', 'interfaces')
    await page.click('[data-line]')
    await page.locator('.multi-chart button').last().press('Enter')
    assert.deepEqual(await page.evaluate(() => routes.at(-1)), ['interfaces', 'i:x'])
    await page.selectOption('.an-mode', 'traffic')
    await page.locator('.an-scrub').press('Home')
    assert.match(await page.innerText('.an-point'), /180 B/)
    await page.locator('.an-scrub').press('End')
    assert.match(await page.innerText('.an-point'), /无采样/)
    assert.equal(await page.evaluate(() => reads[0].from === reads.at(-1).from), true)
  })
  await t.test('cross-block navigation and resize keep the selected cell visible', async () => {
    await page.setViewportSize({ width: 320, height: 800 })
    await page.click('[data-span="year"]')
    await page.selectOption('.an-calendar select', { label: '2023-12' })
    assert.equal(await page.getAttribute(':focus', 'data-date'), '2023-12-01')
    await page.locator('[data-hour="28"]').press('ArrowRight')
    assert.equal(await page.getAttribute(':focus', 'data-hour'), '29')
    await page.selectOption('.an-hours select', '23')
    assert.equal(await page.getAttribute(':focus', 'data-hour'), '47')
    await page.keyboard.press('ArrowRight')
    assert.equal(await page.getAttribute(':focus', 'data-hour'), '47')
    for (const width of [1440, 320]) {
      await page.setViewportSize({ width, height: 800 })
      await page.evaluate(
        () => new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve)))
      )
      assert.equal(await page.getAttribute(':focus', 'data-hour'), '47')
      assert.equal(
        await page.evaluate(() => {
          const b = document.activeElement.getBoundingClientRect()
          return document.elementFromPoint(b.x + b.width / 2, b.y + b.height / 2) === document.activeElement
        }),
        true
      )
    }
  })
  await t.test('responsive viewport and focus', async () => {
    await page.addScriptTag({ path: fileURLToPath(import.meta.resolve('axe-core/axe.min.js')) })
    await page.emulateMedia({ reducedMotion: 'reduce' })
    await page.click('[data-span="year"]')
    await page.waitForSelector('[data-date="2023-12-31"]')
    for (const width of [320, 375, 390, 430, 768, 769, 899, 900, 1024, 1280, 1440, 1920])
      for (const colorScheme of ['light', 'dark']) {
        await page.setViewportSize({ width, height: 900 })
        await page.emulateMedia({ colorScheme })
        for (const span of ['current', '30', 'year']) {
          await page.click('[data-span="' + span + '"]')
          await page.waitForFunction(
            (n) => document.querySelectorAll('[data-date]').length === n,
            { current: 1, 30: 30, year: 365 }[span]
          )
          await page.evaluate(
            () => new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r)))
          )
          const bad = await page.evaluate(() => {
            const grid = document.querySelector('.an-heat').getBoundingClientRect()
            return Array.from(document.querySelectorAll('.an-heat :is(button,span,select,output,.an-grid)'))
              .flatMap((e) => {
                const b = e.getBoundingClientRect()
                return b.width &&
                  (b.left < 0 ||
                    b.right > innerWidth ||
                    b.left < grid.left - 0.5 ||
                    b.right > grid.right + 0.5 ||
                    e.scrollWidth > e.clientWidth + 1 ||
                    (innerWidth <= 768 && e.matches('button') && (b.width < 44 || b.height < 44)))
                  ? [[e.className, e.dataset.cell, b.left, b.right]]
                  : []
              })
              .slice(0, 2)
          })
          assert.deepEqual(bad, [], width + ' ' + colorScheme + ' ' + span + ' ' + JSON.stringify(bad))
        }
        assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), width)
        await page.locator('[data-date]').first().press('End')
        assert.equal(await page.getAttribute(':focus', 'data-date'), '2023-12-31')
        await page.keyboard.press('Home')
        if (width === 320 || width === 1920) {
          const issues = await page.evaluate(async () =>
            (await axe.run('.an')).violations.map((v) => [
              v.id,
              v.nodes[0].target,
              v.nodes[0].failureSummary
            ])
          )
          assert.deepEqual(issues, [])
        }
        const size = await page.locator('[data-cell]').first().boundingBox()
        if (width <= 768) assert.ok(size.width >= 44 && size.height >= 44)
      }
  })
})

test('pause rejects a delayed refresh while retaining settings and navigation', async (t) => {
  const p = await analyticsPage(t)
  await p.evaluate(() => {
    window.calls = []
    window.c = {
      from: 1700000000,
      to: 1700000600,
      paused: false,
      signal: new AbortController().signal,
      refresh: (fn) => (window.tick = fn),
      read: async (_, q) => {
        calls.push(q)
        if (window.delay) await new Promise((r) => (window.release = r))
        if (window.aborted) throw new DOMException('Aborted', 'AbortError')
        const current = {
          from: q.from,
          to: q.to,
          windows: 0,
          covered: 5,
          resolution: 5,
          average: { down: 100, up: 0, total: 100 }
        }
        return {
          current,
          previous: { ...current, ...q.compare },
          billing: current,
          step: 60,
          events: [],
          devices: [],
          groups: [],
          interfaces: [],
          lines: [],
          calendar: {},
          heat: Array(168).fill({ covered: 0, down: 0, up: 0 })
        }
      }
    }
    app.mount(document.querySelector('main'), c)
  })
  await p.waitForSelector('.an-summary p')
  const initial = await p.innerText('.an-summary p')
  await p.evaluate(async () => {
    window.delay = true
    c.from += 5
    c.to += 5
    const r = tick()
    c.paused = true
    window.delay = false
    release()
    await r
  })
  assert.equal(await p.innerText('.an-summary p'), initial)
  assert.equal(await p.isEnabled('[data-export=json]'), true)
  assert.match(await p.innerText('.an-summary'), /100 B\/s/)
  await p.evaluate(async () => {
    c.paused = false
    c.from += 5
    c.to += 5
    window.delay = true
    const r = tick()
    c.paused = true
    window.aborted = true
    window.delay = false
    release()
    await r
    window.aborted = false
  })
  assert.equal(await p.innerText('.an-summary p'), initial)
  assert.ok(await p.isVisible('.an-results'))
  await p.evaluate(async () => {
    c.from -= 10
    c.to -= 10
    c.bits = true
    await tick()
  })
  assert.equal(await p.innerText('.an-summary p'), initial)
  assert.match(await p.innerText('.an-summary'), /800 bit\/s/)
  await p.evaluate(async () => {
    c.from -= 600
    await tick()
  })
  assert.notEqual(await p.innerText('.an-summary p'), initial)
})

for (const [zone, start, end, period, wantFrom, wantTo] of [
  [
    'America/Santiago',
    '2024-04-07T00:00',
    '2024-04-08T00:00',
    'day',
    '2024-04-06T00:00-03:00',
    '2024-04-07T00:00-04:00'
  ],
  [
    'Australia/Sydney',
    '2023-11-15T02:30',
    '2023-11-15T02:45',
    'month',
    '2023-10-15T02:30+11:00',
    '2023-10-15T02:45+11:00'
  ],
  [
    'America/New_York',
    '2024-03-11T01:30',
    '2024-03-11T02:30',
    'day',
    '2024-03-10T01:30-05:00',
    '2024-03-10T03:00-04:00'
  ],
  [
    'America/New_York',
    '2024-11-04T01:10',
    '2024-11-04T01:50',
    'day',
    '2024-11-03T01:10-04:00',
    '2024-11-03T01:50-04:00'
  ],
  [
    'America/New_York',
    '2024-11-04T00:00',
    '2024-11-04T03:00',
    'day',
    '2024-11-03T00:00-04:00',
    '2024-11-03T03:00-05:00'
  ],
  [
    'Australia/Lord_Howe',
    '2024-10-07T02:10',
    '2024-10-07T03:00',
    'day',
    '2024-10-06T02:30+11:00',
    '2024-10-06T03:00+11:00'
  ]
])
  test('civil comparison ' + zone + ' ' + start, async (t) => {
    const p = await analyticsPage(t, zone)
    const compare = await p.evaluate(
      ([start, end, period]) => {
        let query
        app.mount(document.querySelector('main'), {
          from: Date.parse(start) / 1000,
          to: Date.parse(end) / 1000,
          signal: new AbortController().signal,
          refresh() {},
          read: async (_, q) => {
            query = q
            throw Error()
          }
        })
        document.querySelector('[name=period]').value = period
        document.querySelector('form').requestSubmit()
        return query.compare
      },
      [start, end, period]
    )
    assert.deepEqual(compare, { from: Date.parse(wantFrom) / 1000, to: Date.parse(wantTo) / 1000 })
  })

async function rankPage(t) {
  const page = await analyticsPage(t)
  await page.setViewportSize({ width: 320, height: 760 })
  for (const path of ['../style.css', 'analytics.css'])
    await page.addStyleTag({ path: fileURLToPath(new URL(path, import.meta.url)) })
  await page.evaluate(() => {
    window.routes = []
    window.queries = []
    window.context = {
      from: 1700000000,
      to: 1700086400,
      paused: true,
      signal: new AbortController().signal,
      go: (...args) => routes.push(args),
      refresh: (fn) => (window.refresh = fn),
      read: async (method, q) => {
        queries.push(q)
        const current = { from: q.from, to: q.to, covered: 86399, windows: 0, resolution: 5 }
        const devices = [
          { key: 'd:a', name: 'PrivatePhone', bytes: { down: 5, up: 0, total: 5 }, covered: 5 },
          { key: 'd:b', name: 'OtherPhone' }
        ]
        if (window.reverse) devices.reverse()
        return {
          current,
          previous: { ...current, ...q.compare, covered: 86400 },
          billing: current,
          step: 60,
          devices,
          groups: [
            {
              key: 'g:secret',
              name: 'SecretGroup',
              deviceIndexes: window.invalid ? [99] : [window.reverse ? 1 : 0]
            },
            { key: 'g:', name: '未设置分组', deviceIndexes: [window.reverse ? 0 : 1] }
          ],
          interfaces: [],
          calendar: {},
          events: [],
          heat: Array(168).fill({ covered: 0, down: 0, up: 0 }),
          lines: [{ key: 'wan', name: 'WAN', points: [[q.from, q.from + 5, 5, 0, 5]] }]
        }
      }
    }
    app.mount(document.querySelector('main'), context)
  })
  await page.waitForSelector('.an-summary h2')
  return page
}
test('D08 ten CSV fields including both WAN periods', async (t) => {
  const p = await rankPage(t)
  const [file] = await Promise.all([p.waitForEvent('download'), p.click('[data-export=csv]')])
  const rows = (await readFile(await file.path(), 'utf8'))
    .trim()
    .split(/\r?\n/)
    .map((row) => row.split(','))
  assert.deepEqual(
    rows.map((row) => row.length),
    Array(7).fill(10)
  )
  for (const row of rows.slice(1, 3)) assert.equal(row.at(-1), '""')
})
test('D08 incomplete coverage cannot round to full', async (t) => {
  const p = await rankPage(t)
  const lines = await p.locator('.an-summary p').allTextContents()
  assert.match(lines[0], /99\.9%/)
  assert.match(lines[1], /100%/)
})
test('D08 group follows the report device across refresh and privacy', async (t) => {
  const p = await rankPage(t)
  await p.selectOption('.an-tab', 'groups')
  const group = p.locator('[data-group="0"]')
  assert.equal(await group.count(), 1)
  await group.focus()
  await p.keyboard.press('Enter')
  const member = p.locator('.an-members [data-device]')
  assert.equal(await member.count(), 1)
  assert.equal(await member.textContent(), 'PrivatePhone')
  assert.equal(await p.evaluate(() => queries.length), 1)
  await member.focus()
  await p.evaluate(async () => {
    window.reverse = true
    await refresh()
  })
  assert.equal(await p.evaluate(() => document.activeElement.textContent), 'PrivatePhone')
  await p.keyboard.press('Enter')
  assert.deepEqual(await p.evaluate(() => routes), [['devices', 'd:a']])
  for (const colorScheme of ['light', 'dark']) {
    await p.emulateMedia({ colorScheme })
    assert.ok(
      await p.evaluate(
        () =>
          document.documentElement.scrollWidth <= innerWidth &&
          [...document.querySelectorAll('.an-list button')].every(
            (b) =>
              b.offsetHeight >= 44 && b.offsetWidth >= 44 && b.getBoundingClientRect().right <= innerWidth
          )
      )
    )
  }
  await p.evaluate(async () => {
    context.privacy = true
    await refresh()
  })
  assert.doesNotMatch(await p.locator('.an-list').innerHTML(), /Phone|SecretGroup|g:secret|d:a/)
  assert.match(await member.innerText(), /设备/)
  await group.click()
  assert.equal(await member.count(), 0)
  await p.evaluate(async () => {
    window.invalid = true
    await refresh()
  })
  assert.equal(await p.locator('.an-list [data-group="0"]').count(), 0)
})
test('D08 civil day, Monday week and month compare only elapsed local time', async (t) => {
  const p = await rankPage(t)
  for (const [period, from, to, start, end] of [
    ['day', '2024-03-13', '2024-03-13T13:47:12', '2024-03-12', '2024-03-12T13:47:12'],
    ['week', '2024-03-11', '2024-03-13T13:47:12', '2024-03-04', '2024-03-06T13:47:12'],
    ['month', '2024-03-01', '2024-03-13T13:47:12', '2024-02-01', '2024-02-13T13:47:12'],
    ['month', '2024-03-01', '2024-03-31T13:47:12', '2024-02-01', '2024-03-01']
  ]) {
    const epoch = (s) => Date.parse(s + 'Z') / 1000
    const q = await p.evaluate(
      ([period, from, to]) => {
        Object.assign(context, { from, to })
        document.querySelector('[name=period]').value = period
        document.querySelector('form').requestSubmit()
        return queries.at(-1)
      },
      [period, epoch(from), epoch(to)]
    )
    assert.deepEqual([q.from, q.to, q.compare.from, q.compare.to], [from, to, start, end].map(epoch))
  }
})
