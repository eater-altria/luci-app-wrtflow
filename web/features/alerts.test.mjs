import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import test from 'node:test'

const require = createRequire(import.meta.url)
const { chromium } = require('playwright-core')
const { buildSync } = require('esbuild')

test('alerts preserves edits and masks, revokes access immediately and uses router time', async () => {
  const bundle = buildSync({
    entryPoints: ['web/features/alerts.js'],
    bundle: true,
    write: false,
    globalName: 'alerts'
  })
  const browser = await chromium.launch({
    channel: process.env.CHROME_CHANNEL || 'chrome',
    args: ['--disable-background-networking']
  })
  try {
    for (const colorScheme of ['light', 'dark']) {
      const page = await browser.newPage({
        offline: true,
        viewport: { width: 320, height: 900 },
        colorScheme
      })
      await page.setContent('<main></main>')
      for (const path of ['web/style.css', 'web/features/alerts.css']) await page.addStyleTag({ path })
      await page.addScriptTag({ content: bundle.outputFiles[0].text })
      await page.evaluate(async () => {
        const now = Math.floor(Date.now() / 1000) - 7200
        const channels = [
          {
            kind: 'smtp',
            from: 'private@example.invalid',
            to: 'notify@example.invalid',
            enabled: true,
            url: '********',
            password: '********'
          },
          { kind: 'ha', enabled: true, url: '********', token: '********' }
        ]
        window.ctx = {
          writable: true,
          now,
          privacy: false,
          signal: new AbortController().signal,
          config: async () => ({ channels }),
          save: async (_, data) => {
            window.saved = data
            return data
          },
          read: async (k) =>
            k.endsWith('history') ? { alerts: [] } : { active: 0, states: { r: { mute: now + 3600 } } },
          toast: () => {},
          refresh: (f) => (window.refresh = f)
        }
        await alerts.mount(document.querySelector('main'), ctx)
      })
      assert.equal(await page.locator('.al-status button').getAttribute('data-action'), 'unmute')
      await page.locator('.al-channel summary').first().click()
      const from = page.locator('[name=from]')
      await from.fill('changed@example.invalid')
      await page.evaluate(() => refresh())
      assert.equal(await from.inputValue(), 'changed@example.invalid')
      await page.locator('.al-save').click()
      assert.deepEqual(
        await page.evaluate(() =>
          saved.channels.slice(0, 2).map((c) => [c.kind, c.url, c.password || c.token])
        ),
        [
          ['smtp', '********', '********'],
          ['ha', '********', '********']
        ]
      )
      await page.locator('.al-channel summary').first().click()
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), 320)
      for (const [writable, privacy] of [
        [true, true],
        [false, false]
      ]) {
        assert.equal(await from.count(), 1)
        const hidden = await page.evaluate(
          ([writable, privacy]) => {
            Object.assign(ctx, { writable, privacy })
            const promise = refresh()
            const gone = !document.querySelector('[name=from],.al-save,.al-status button')
            return promise.then(() => gone)
          },
          [writable, privacy]
        )
        assert.ok(hidden)
        assert.equal(await page.locator('button,[name=from]').count(), 0)
        await page.evaluate(() => {
          ctx.privacy = false
          ctx.writable = true
          return refresh()
        })
      }
      await page.close()
    }
  } finally {
    await browser.close()
  }
})
