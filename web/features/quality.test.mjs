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
  await page.addScriptTag({ path: 'node_modules/axe-core/axe.min.js' })
  const hostBundle = await build({
    entryPoints: ['web/host.js'],
    bundle: true,
    globalName: 'host',
    write: false
  })
  await page.addScriptTag({ content: hostBundle.outputFiles[0].text })
  await page.setViewportSize({ width: 320, height: 800 })
  const dynamic = await page.evaluate(async () => {
    const root = document.querySelector('main')
    let writes = 0,
      reads = 0
    const api = {
      writable: true,
      toast() {},
      read: async () => ({
        days: [],
        probes: [{ id: 'internalId', at: 42 }],
        issues: ['dns:internalId'],
        changes: [],
        speeds: []
      }),
      config: async () => {
        reads++
        return {
          speed: { enabled: true },
          targets: [
            { id: 'internalId', kind: 'dns', domain: 'office.internal.test', url: '********' },
            { id: 'b', kind: 'http', url: '********' }
          ]
        }
      },
      write: async () => writes++,
      save: async () => writes++
    }
    const h = host.featureHost(root, async () => api, console.error)
    await h.update(quality.mount, { privacy: false })
    const run = root.querySelector('button'),
      form = root.querySelector('form')
    const row = root.querySelectorAll('fieldset')[1].elements
    row.useProxy.click()
    const cleared = row.url.value === ''
    let finish
    const read = api.read
    api.read = () =>
      new Promise((resolve) => {
        finish = resolve
      })
    const slow = h.update(quality.mount, { privacy: false })
    await new Promise((resolve) => setTimeout(resolve, 10))
    api.read = read
    const hide = h.update(quality.mount, { privacy: true })
    await new Promise((resolve) => setTimeout(resolve, 10))
    const pendingHidden = !root.querySelector('form,button')
    finish(await read())
    await slow
    await hide
    run.click()
    form.dispatchEvent(new Event('submit', { cancelable: true }))
    const hidden = !root.querySelector('input,button') && !root.innerHTML.includes('internalId')
    await h.update(quality.mount, { privacy: false })
    const restored = !!root.querySelector('form') && reads === 2
    await h.update(quality.mount, { privacy: false, writable: false })
    const revoked = !root.querySelector('form,button')
    h.dispose()
    return { writes, hidden, restored, revoked, cleared, pendingHidden }
  })
  assert.deepEqual(dynamic, {
    writes: 0,
    hidden: true,
    restored: true,
    revoked: true,
    cleared: true,
    pendingHidden: true
  })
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
      const history = await page.evaluate(async () => {
        const root = document.querySelector('main')
        let refresh,
          saveCount = 0
        const config = { interval: 60, targets: [], speed: { enabled: false } }
        const days = [100, null, 92].map((onlinePct, i) => ({
          date: '2026-01-0' + (1 + i),
          onlinePct,
          covered: onlinePct === null ? 0 : 100,
          offline: i === 2 ? 8 : 0,
          longest: i === 2 ? 8 : 0,
          count: i === 2 ? 1 : 0
        }))
        const speeds = [100, null, 80].map((v, i) => ({
          at: 1700000000 + i * 1200,
          ok: v != null,
          down: v,
          up: v == null ? null : v / 2,
          downBytes: v == null ? 0 : 2048,
          upBytes: 1024
        }))
        let report = { wan: 'up', days, speeds, issues: [], probes: [], changes: [] }
        await quality.mount(root, {
          signal: {},
          zone: 'UTC',
          writable: true,
          config: async () => config,
          read: async () => report,
          refresh: (f) => (refresh = f),
          toast() {},
          save: async (_, v) => {
            if (++saveCount > 1) throw Error('save failed')
            return v
          }
        })
        const trends = root.querySelectorAll('.wq-trend').length
        const gap = root.querySelectorAll('.wq-gap').length
        const draft = root.querySelector('[name=interval]')
        draft.value = '120'
        const details = root.querySelector('details')
        if (details) details.open = true
        await refresh()
        const retained =
          root.querySelector('[name=interval]') === draft &&
          draft.value === '120' &&
          !!root.querySelector('details[open]')
        const form = root.querySelector('form')
        form.requestSubmit()
        form.requestSubmit()
        await new Promise((resolve) => setTimeout(resolve, 10))
        const saved = saveCount === 1 && root.querySelector('[name=interval]').value === '120'
        const retry = root.querySelector('[name=interval]')
        retry.value = '130'
        form.requestSubmit()
        await new Promise((resolve) => setTimeout(resolve, 10))
        await refresh()
        if (
          saveCount !== 2 ||
          form.inert ||
          root.querySelector('[name=interval]') !== retry ||
          retry.value !== '130'
        )
          throw Error('draft lost after failed save')
        const findings = await axe.run(root, {
          runOnly: { type: 'tag', values: ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa'] }
        })
        if (findings.violations.length)
          throw Error(
            JSON.stringify(
              findings.violations.map((v) => [
                v.id,
                v.nodes.slice(0, 3).map((n) => [n.target, n.failureSummary])
              ])
            )
          )
        const fit = document.documentElement.scrollWidth <= innerWidth
        report = { ...report, days: days.slice(0, 1), speeds: [] }
        await refresh()
        return { trends, gap, retained, saved, fit, empty: !root.querySelector('.wq-trend') }
      })
      assert.deepEqual(history, { trends: 2, gap: 2, retained: true, saved: true, fit: true, empty: true })
      console.log(width, colorScheme, 'pass')
    }
} finally {
  await browser.close()
}
