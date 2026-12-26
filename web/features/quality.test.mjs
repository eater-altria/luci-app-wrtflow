import assert from 'node:assert/strict'
import { build } from 'esbuild'
import { chromium } from 'playwright-core'

const bundle = await build({
  entryPoints: ['web/features/quality.js'],
  bundle: true,
  globalName: 'quality',
  write: false
})
const browser = await chromium.launch({
  channel: process.env.CHROME_CHANNEL || 'chrome',
  headless: true,
  args: ['--disable-background-networking']
})
try {
  const page = await browser.newPage({ offline: true })
  await page.setContent('<main></main>')
  for (const path of ['web/style.css', 'web/features/quality.css']) await page.addStyleTag({ path })
  await page.addScriptTag({ content: bundle.outputFiles[0].text })
  for (const width of [320, 768, 1280])
    for (const colorScheme of ['light', 'dark']) {
      await page.setViewportSize({ width, height: 800 })
      await page.emulateMedia({ colorScheme })
      const result = await page.evaluate(async () => {
        const root = document.querySelector('main')
        let reads = 0,
          saved,
          refresh
        const ctx = {
          writable: true,
          signal: new AbortController().signal,
          refresh(fn) {
            refresh = fn
          },
          read: async () => ({
            days: [],
            probes: [],
            issues: [],
            changes: [{ at: 42, kind: 'wan.ip', name: '<img>', address: '192.0.2.1' }],
            speeds: []
          }),
          config: async () => {
            reads++
            return {
              targets: [
                { id: 'a', kind: 'dns', url: '********', domain: 'office.internal.test' },
                { id: 'b', kind: 'http', url: '********', proxy: { url: '********' } }
              ]
            }
          },
          toast() {},
          save: async (_, c) => (saved = c)
        }
        await quality.mount(root, { ...ctx, privacy: true })
        const leak =
          reads > 0 ||
          root.innerHTML.includes('office.internal.test') ||
          root.innerText.includes('192.0.2.1') ||
          !!root.querySelector('img')
        await quality.mount(root, { ...ctx, writable: false })
        const readonly = !root.querySelector('form,button')
        await quality.mount(root, ctx)
        root.querySelector('fieldset button').click()
        const row = root.querySelector('fieldset').elements
        const cleared = row.url.value === '' && row.proxy.value === '' && row.proxy.required
        row.url.value = 'http://127.0.0.1'
        if (row.useProxy?.checked) row.useProxy.click()
        await refresh()
        const fits =
          document.documentElement.scrollWidth <= innerWidth &&
          [...root.querySelectorAll('button,input,select')].every(
            (x) => !x.offsetWidth || (x.offsetWidth >= 44 && x.offsetHeight >= 44)
          )
        root.querySelector('form').requestSubmit()
        await Promise.resolve()
        return {
          leak,
          readonly,
          cleared,
          fits,
          direct: saved?.targets[0]?.proxy?.url === '' && saved.targets[0].url === 'http://127.0.0.1'
        }
      })
      assert.deepEqual(result, { leak: false, readonly: true, cleared: true, fits: true, direct: true })
      console.log(width, colorScheme, 'pass')
    }
} finally {
  await browser.close()
}
