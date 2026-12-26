import { test } from 'node:test'
import assert from 'node:assert/strict'
import { chromium } from 'playwright-core'
import { buildSync } from 'esbuild'

test('privacy hides custom, typed and inferred icons in list and member detail', async (t) => {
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
      offline: true,
      hasTouch: true,
      viewport: { width: 320, height: 780 },
      colorScheme
    })
    await page.setContent('<main></main>')
    for (const path of ['web/style.css', 'web/features/devices.css']) await page.addStyleTag({ path })
    await page.addScriptTag({ content: src })
    const results = await page.evaluate(async () => {
      const key = (i) => 'd:02:00:00:00:00:0' + i
      const devices = [{ kind: 'server', icon: 'lightbulb' }, { kind: 'printer' }, {}].map(
        (profile, i) => ({
          key: key(i + 1),
          members: i ? [key(i + 1)] : [key(1), key(4)],
          state: 'online',
          name: 'phone',
          profile,
          last: 100 - i
        })
      )
      const results = []
      for (const target of ['devices', key(4), key(2), key(3)]) {
        const device = devices.find((d) => d.members.includes(target))
        const ctx = {
          target,
          privacy: false,
          writable: false,
          read: async () => ({ devices, device, periods: { selected: {} }, series: [] }),
          refresh: (f) => (ctx.tick = f)
        }
        const dispose = ui.mount(document.querySelector('main'), ctx)
        for (const privacy of [false, true, false]) {
          ctx.privacy = privacy
          await ctx.tick()
          const btn = document.querySelector('[data-manage]')
          if (btn?.getAttribute('aria-expanded') === 'false') btn.click()
          const icons = [
            ...document.querySelectorAll(device ? '.dv-heading h3 use' : '[data-open] use')
          ].map((el) => el.getAttribute('href'))
          results.push(icons)
          if (document.documentElement.scrollWidth > 320) throw Error('overflow')
        }
        dispose()
      }
      return results
    })
    const normal = ['#icon-lightbulb', '#icon-printer', '#icon-smartphone']
    assert.deepEqual(
      results,
      [normal, ...normal.map((x) => [x])].flatMap((a) => [a, a.map(() => '#icon-box'), a])
    )
    await page.close()
  }
})
