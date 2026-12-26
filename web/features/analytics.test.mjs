import test from 'node:test'
import assert from 'node:assert/strict'
import { build } from 'esbuild'
import { chromium } from 'playwright-core'
import { fileURLToPath } from 'node:url'

test('host range change during initial analytics read wins over the delayed response', async (t) => {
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
  const page = await browser.newPage()
  await page.setContent('<main></main>')
  await page.addScriptTag({ content: outputFiles[0].text })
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
