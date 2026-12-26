import test from 'node:test'
import assert from 'node:assert/strict'
import { build } from 'esbuild'
import { chromium } from 'playwright-core'
import { fileURLToPath } from 'node:url'

async function analyticsPage(t) {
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
  const page = await browser.newPage({ offline: true, timezoneId: 'UTC' })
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
    const read = async (_, args) => {
      calls.push(args)
      if (window.block) {
        window.block = false
        await new Promise((resolve) => (window.release = resolve))
      }
      const current = { from: args.from, to: args.to, covered: 5, resolution: 5, windows: 0 }
      const devices = args.from === 1700001000 ? [device] : []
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
