import { test } from 'node:test'
import assert from 'node:assert/strict'
import { chromium } from 'playwright-core'
import { buildSync } from 'esbuild'

test('device evidence in narrow light and dark layouts', async (t) => {
  const browser = await chromium.launch({ channel: 'chrome', args: ['--disable-background-networking'] })
  t.after(() => browser.close())
  const src = buildSync({
    entryPoints: ['web/features/devices.js'],
    bundle: true,
    globalName: 'ui',
    write: false
  }).outputFiles[0].text
  for (const colorScheme of ['light', 'dark']) {
    const page = await browser.newPage({
      colorScheme,
      offline: true,
      hasTouch: true,
      viewport: { width: 320, height: 750 }
    })
    await page.setContent('<main></main>')
    for (const path of ['web/style.css', 'web/features/devices.css']) await page.addStyleTag({ path })
    await page.addScriptTag({ content: src })
    await page.evaluate(async () => {
      const key = 'd:02:00:00:00:00:01'
      window.data = {
        device: {
          key,
          members: [key],
          profile: {},
          name: 'phone',
          state: 'unknown',
          last: 1700000100,
          lastOnline: 1700000000,
          addresses: [{ key, ip: '2001:db8::1234', since: 1700000000, at: 1700000100 }]
        },
        periods: { selected: {} },
        series: [],
        connections: Array(12).fill('tcp · example · 443'),
        connectionCount: 29,
        connectionsTruncated: true,
        connectionsIncomplete: true
      }
      window.ctx = { target: key, read: async () => data, refresh: (f) => (window.refresh = f) }
      ui.mount(document.querySelector('main'), ctx)
      await refresh()
    })
    const last = page.locator('.dv-line').filter({ hasText: '最后在线' }).locator('strong')
    assert.equal(await last.count(), 1)
    assert.notEqual(await last.innerText(), '—')
    for (const title of ['IP 历史', '当前连接']) await page.tap('[data-section="' + title + '"] summary')
    const panel = page.locator('[data-section="当前连接"]')
    assert.match(await panel.innerText(), /29 条/)
    assert.match(await panel.innerText(), /仅显示 12 条/)
    assert.match(await panel.innerText(), /不完整/)
    assert.match(await page.locator('[data-section="IP 历史"]').innerText(), /至/)
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= 320), true)
    await page.evaluate(async () => {
      delete data.device.lastOnline
      delete data.connectionCount
      data.connections = null
      await refresh()
    })
    assert.equal(await last.innerText(), '—')
    assert.match(await panel.innerText(), /不可用/)
    await page.evaluate(async () => {
      Object.assign(data, {
        connections: [],
        connectionCount: 0,
        connectionsIncomplete: false,
        connectionsTruncated: false
      })
      await refresh()
    })
    assert.match(await panel.innerText(), /0 条/)
    await page.evaluate(async () => {
      ctx.privacy = true
      await refresh()
    })
    assert.equal(await panel.count(), 0)
    assert.doesNotMatch(await page.locator('main').textContent(), /2001:db8|example|phone/)
    await page.close()
  }
})
