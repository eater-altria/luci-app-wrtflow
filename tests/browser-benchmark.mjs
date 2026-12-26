// Run after npm run build. Only this test injects faults into the production page.
import assert from 'node:assert/strict'
import { chromium } from 'playwright-core'
import { livePreview } from '../tools/preview-live.mjs'
import { prepare, navigate, timed, validate } from '../tools/browser-benchmark.mjs'

const browser = await chromium.launch({
  channel: process.env.CHROME_CHANNEL || 'chrome',
  args: ['--disable-background-networking', '--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1']
})
let server
try {
  server = await livePreview({ count: 10, writable: false })
  for (const mode of [
    'name',
    'hiddenCount',
    'tinyCount',
    'transparentCount',
    'clippedCount',
    'zero',
    'normal'
  ]) {
    const client = await prepare(browser, server.base, 1)
    const { page, sample } = client
    try {
      await page.route('**/api', async (route) => {
        const response = await route.fetch()
        await new Promise((resolve) => setTimeout(resolve, 550))
        await route.fulfill({ response })
      })
      await page.addInitScript((mode) => {
        function inject() {
          if (!window.__bench?.curveMs) return requestAnimationFrame(inject)
          if (mode === 'name') {
            const style = document.createElement('style')
            style.textContent =
              '#rows .entry .truncate{visibility:hidden!important}#rows .entry .truncate small{visibility:visible!important}'
            document.head.append(style)
          } else if (mode.endsWith('Count')) {
            const card = document.querySelector('[data-card=online] strong')
            if (card && /^\d+$/.test(card.textContent.trim())) {
              if (mode === 'hiddenCount') {
                const child = document.createElement('span')
                child.style.visibility = 'hidden'
                child.textContent = card.textContent
                card.replaceChildren(child)
              } else if (mode === 'transparentCount') {
                card.style.color = 'transparent'
              } else if (mode === 'clippedCount') {
                card.style.clipPath = 'inset(100%)'
              } else {
                Object.assign(card.style, { fontSize: '0px', height: '33px', width: '48px' })
              }
            }
            requestAnimationFrame(inject)
          } else if (mode === 'zero') {
            const card = document.querySelector('[data-card=online] strong')
            if (card) card.textContent = '0'
            requestAnimationFrame(inject)
          }
        }
        requestAnimationFrame(inject)
      }, mode)
      await timed(client, 'navigate', () => navigate(client), 2200)
      await timed(client, 'validate', () => validate(client, 10), 1000)
      assert.equal(sample.online, 10)
      assert.equal(sample.actualDevices, 10)
      assert.equal(sample.http.filter((r) => r.status === 200).length, 2)
      assert.ok(sample.firstChartMs > 0)
      if (mode === 'name') {
        const entry = page.locator('#rows button.entry').first()
        assert.equal(
          (await entry.innerText()).trim(),
          (await entry.locator('small').first().innerText()).trim()
        )
        assert.match(await entry.innerText(), /192\.0\.2\./)
        assert.equal(sample.rankingVisible, false)
        assert.equal(sample.timeout, true)
        assert.equal(sample.readyMs, undefined)
      } else if (mode.endsWith('Count')) {
        assert.equal(sample.onlineVisible, false)
        assert.equal(sample.displayedOnline, null)
        assert.equal(sample.timeout, true)
        assert.equal(sample.readyMs, undefined)
      } else if (mode === 'zero') {
        assert.equal(sample.timeout, false)
        assert.equal(sample.displayedOnline, 0)
        assert.match(sample.errors.join(' '), /displayed online/)
        assert.equal(sample.readyMs, undefined)
      } else {
        assert.deepEqual(sample.errors, [])
        assert.equal(sample.displayedOnline, 10)
        assert.ok(sample.readyMs >= sample.firstChartMs)
      }
      console.log('PASS', mode)
    } finally {
      await client.context.close()
    }
  }
} finally {
  await server?.stop()
  await browser.close()
}
