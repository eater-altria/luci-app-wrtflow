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
  const conflicts = {}
  for (const scenario of ['refresh', 'config_changed', 'summary-first', 'config-first']) {
    const result = await page.evaluate(async (scenario) => {
      const root = document.querySelector('main')
      let revision = 'old',
        refresh,
        writes = 0,
        release
      const wait = new Promise((resolve) => {
        release = resolve
      })
      const summary = { days: [], probes: [], issues: [], changes: [], speeds: [] }
      const ctx = {
        signal: new AbortController().signal,
        writable: true,
        toast() {},
        revision: (_, c) => c.version,
        config: async () => {
          const version = revision
          if (scenario === 'summary-first') await wait
          return { version, interval: 60, targets: [], speed: { enabled: true } }
        },
        read: async () => {
          if (scenario === 'config-first') await wait
          if (scenario === 'config_changed' && revision === 'other') throw new Error('config_changed')
          return { ...summary, revision: scenario.endsWith('-first') ? 'new' : revision }
        },
        refresh(fn) {
          refresh = fn
        },
        write: async () => writes++,
        save: async () => writes++
      }
      const pending = quality.mount(root, ctx)
      const settle = () => new Promise((resolve) => setTimeout(resolve, 0))
      await settle()
      release()
      await pending
      const admin = root.querySelector('.wq-admin')
      const form = admin.querySelector('form')
      form.elements.interval.value = '77'
      if (!scenario.endsWith('-first')) {
        revision = 'other'
        refresh()
        await settle()
      }
      const run = admin.firstElementChild,
        reload = admin.lastElementChild
      const locked =
        run.disabled &&
        form.querySelector('[type=submit]').disabled &&
        !reload.hidden &&
        admin.innerText.includes('其他会话') &&
        form.elements.interval.value === '77'
      revision = 'old'
      refresh()
      await settle()
      const sticky = !reload.hidden && run.disabled && form.querySelector('[type=submit]').disabled
      if (locked) {
        run.click()
        form.dispatchEvent(new Event('submit', { cancelable: true }))
      }
      revision = 'new'
      reload.click()
      await settle()
      const restored =
        !admin.firstElementChild.disabled &&
        admin.lastElementChild.hidden &&
        admin.querySelector('form').elements.interval.value === '60'
      return { locked, sticky, restored, writes }
    }, scenario)
    conflicts[scenario] = result
  }
  assert.deepEqual(
    conflicts,
    Object.fromEntries(
      Object.keys(conflicts).map((key) => [key, { locked: true, sticky: true, restored: true, writes: 0 }])
    )
  )
  const dynamic = await page.evaluate(async () => {
    const root = document.querySelector('main')
    let writes = 0,
      reads = 0
    const api = {
      writable: true,
      revision: () => 'fixture',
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
          revision: () => 'fixture',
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
          revision: () => 'fixture',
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
        const target = { id: 'local', path: 'direct', kind: 'http' }
        report = {
          ...report,
          probeOldest: 100,
          probeHistory: [10, 12, 15].map((rtt, i) => ({
            ...target,
            from: 100 + i * 10,
            to: 110 + i * 10,
            rtt,
            samples: 1,
            lossPct: 0
          })),
          probeEvents: Array.from({ length: 13 }, (_, i) => ({
            ...target,
            at: 100 + i,
            event: 'observed',
            state: 'down',
            issues: ['target']
          }))
        }
        await refresh()
        root.querySelector('[data-history=events]').open = true
        root.querySelector('[data-page="1"]').click()
        await refresh()
        if (!root.querySelector('.wq-pages').innerText.includes('2 / 2')) throw Error('history paging')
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
        report = { ...report, days: days.slice(0, 1), speeds: [], probeHistory: [], probeEvents: [] }
        await refresh()
        return { trends, gap, retained, saved, fit, empty: !root.querySelector('.wq-trend') }
      })
      assert.deepEqual(history, { trends: 2, gap: 2, retained: true, saved: true, fit: true, empty: true })
      console.log(width, colorScheme, 'pass')
    }
  await page.setViewportSize({ width: 320, height: 800 })
  const versioned = await page.evaluate(async () => {
    const root = document.querySelector('main')
    const revisions = new WeakMap(),
      writes = [],
      saves = []
    let current = 'initial'
    const record = (v) => {
      revisions.set(v, current)
      return v
    }
    const hostPage = host.featureHost(
      root,
      async () => ({
        writable: true,
        revision: (module, original) => (original ? revisions.get(original) : current),
        config: async () =>
          record({
            interval: 60,
            speed: { enabled: true, download: { url: '********' }, upload: { url: '********' } }
          }),
        read: async () => ({ days: [], issues: [], changes: [], probes: [], speeds: [] }),
        save: async (_, value, version) => {
          saves.push(version)
          current = 'saved'
          return record(value)
        },
        write: async (method, args) => {
          writes.push([method, args.revision])
          throw Error('config_changed')
        },
        toast() {}
      }),
      console.error
    )
    await hostPage.update(quality.mount, { privacy: false, from: 1, to: 1000, zone: 'UTC' })
    current = 'other-read'
    root.querySelector('form').requestSubmit()
    await new Promise((resolve) => setTimeout(resolve, 10))
    current = 'changed'
    root.querySelector('[name=interval]').value = '120'
    const button = root.querySelector('.wq-admin>button')
    button.click()
    await new Promise((resolve) => setTimeout(resolve, 10))
    button.click()
    root.querySelector('form').requestSubmit()
    const result = {
      writes,
      saves,
      locked: button.disabled && root.querySelector('[type=submit]').disabled,
      draft: root.querySelector('[name=interval]').value,
      conflict: root.innerText.includes('其他会话'),
      reload: !root.querySelector('.wq-admin').lastElementChild.hidden
    }
    hostPage.dispose()
    current = ''
    await hostPage.update(quality.mount, { privacy: false, from: 1, to: 1000, zone: 'UTC' })
    root.querySelector('.wq-admin>button').click()
    root.querySelector('form').requestSubmit()
    result.missingBlocked =
      root.querySelector('.wq-admin>button').disabled &&
      root.querySelector('[type=submit]').disabled &&
      !root.querySelector('.wq-admin').lastElementChild.hidden
    hostPage.dispose()
    return result
  })
  assert.deepEqual(versioned, {
    writes: [['quality.speed', 'saved']],
    saves: ['initial'],
    missingBlocked: true,
    locked: true,
    draft: '120',
    conflict: true,
    reload: true
  })
  await page.clock.install()
  await page.evaluate(async () => {
    const root = document.querySelector('main')
    let running = false
    const item = { kind: 'dns', id: 'telemetry', path: 'direct' }
    window.runs = 0
    window.testHost = host.featureHost(
      root,
      async () => ({
        writable: true,
        revision: () => 'fixture',
        config: async () => ({
          interval: 60,
          speed: { enabled: true, download: { url: '********' }, upload: { url: '********' } }
        }),
        save: async () => {
          throw Error('config_changed')
        },
        write: async () => {
          running = true
          setTimeout(() => (running = false), 500)
        },
        read: async () => {
          runs++
          return {
            days: [],
            probes: [],
            speeds: [],
            changes: [],
            running,
            lastSpeed: 3000,
            issues: ['dns:telemetry', 'wan:telemetry'],
            probeOldest: 1000,
            probeHistory: [10, null, 20].map((rtt, i) => ({
              ...item,
              from: 1000 + i * 10,
              to: 1010 + i * 10,
              samples: 1,
              rtt,
              lossPct: rtt == null ? 100 : 0
            })),
            probeEvents: [
              { ...item, event: 'down', issues: ['dns'], at: 1010, state: 'down' },
              { ...item, event: 'recovered', issues: [], at: 1020, state: 'up' }
            ]
          }
        }
      }),
      console.error
    )
    window.context = { privacy: false, from: 1000, to: 1030, now: 3000, zone: 'UTC', toast() {} }
    await testHost.update(quality.mount, context)
    root.querySelector('.wq-admin>button').click()
  })
  await page.clock.runFor(4000)
  assert.deepEqual(
    await page.evaluate(() => {
      const root = document.querySelector('main')
      const form = root.querySelector('form')
      const enabled = !root.querySelector('.wq-admin>button').disabled
      form.elements.interval.value = '90'
      form.requestSubmit()
      return {
        runs,
        enabled,
        lockedDuringSave: root.querySelector('.wq-admin>button').disabled,
        ended: root.innerText.includes('区间之外') && !root.innerText.includes('进行中'),
        evidence:
          root.innerText.includes('DNS 解析异常 · telemetry') && root.innerText.includes('WAN 接口状态'),
        bars: root.querySelectorAll('.wq-latency rect').length,
        failed: root.querySelectorAll('.wq-latency .wq-gap').length,
        log: root.textContent.includes('确认离线') && root.textContent.includes('恢复在线')
      }
    }),
    {
      runs: 3,
      enabled: true,
      lockedDuringSave: true,
      ended: true,
      evidence: true,
      bars: 2,
      failed: 1,
      log: true
    }
  )
  await page.clock.runFor(310000)
  assert.deepEqual(
    await page.evaluate(() => {
      const root = document.querySelector('main')
      const info = {
        runs,
        draft: root.querySelector('form').elements.interval.value,
        conflict: root.innerText.includes('其他会话')
      }
      root.querySelector('.wq-admin').lastElementChild.click()
      return info
    }),
    { runs: 3, draft: '90', conflict: true }
  )
  await page.clock.runFor(10)
  assert.equal(await page.locator('input[name=interval]').inputValue(), '60')
  await page.evaluate(async () => {
    await testHost.update(quality.mount, { ...context, privacy: true })
    if (document.querySelector('main').innerHTML.includes('telemetry')) throw Error('target leaked')
    await testHost.update(quality.mount, context)
    document.querySelector('.wq-admin>button').click()
  })
  await page.clock.runFor(100)
  const reads = await page.evaluate(() => {
    testHost.dispose()
    return runs
  })
  await page.clock.runFor(40000)
  assert.equal(await page.evaluate(() => runs), reads)
  await page.evaluate(async () => {
    window.runs = 0
    window.stuck = host.featureHost(
      document.querySelector('main'),
      async () => ({
        writable: false,
        read: async () => {
          runs++
          return { running: true, issues: [], days: [], probes: [], changes: [], speeds: [] }
        }
      }),
      console.error
    )
    await stuck.update(quality.mount, context)
  })
  await page.clock.runFor(80000)
  assert.equal(await page.evaluate(() => runs), 19)
  await page.evaluate(() => stuck.dispose())
} finally {
  await browser.close()
}
