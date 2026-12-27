import assert from 'node:assert/strict'
import test from 'node:test'
import { build } from 'esbuild'
import { chromium } from 'playwright-core'

test('Ookla installation, node selection, live progress, history and access controls', async (t) => {
  const bundle = await build({
    entryPoints: ['web/features/quality.js'],
    bundle: true,
    globalName: 'quality',
    write: false
  })
  const browser = await chromium.launch({
    channel: process.env.CHROME_CHANNEL || 'chrome',
    args: ['--disable-background-networking']
  })
  t.after(() => browser.close())
  const page = await browser.newPage({ offline: true })
  await page.clock.install()
  await page.setContent(
    '<html lang="zh-CN"><head><title>网络质量</title></head><body><main></main></body></html>'
  )
  for (const path of ['web/style.css', 'web/features/quality.css']) await page.addStyleTag({ path })
  await page.addScriptTag({ content: bundle.outputFiles[0].text })
  await page.addScriptTag({ path: 'node_modules/axe-core/axe.min.js' })
  await page.evaluate(async () => {
    const root = document.querySelector('main')
    window.controller = new AbortController()
    window.statusReads = 0
    window.writes = []
    window.cli = { state: 'unsupported', arch: 'mips', wans: ['wan', 'secondWan'] }
    window.historyRows = [{ at: 100, down: 10, up: 5, idle: 9, loaded: 18, source: 'legacy', ok: true }]
    window.ctx = {
      signal: controller.signal,
      writable: true,
      from: 1,
      to: 300,
      zone: 'UTC',
      toast() {},
      refresh(fn) {
        window.refresh = fn
      },
      revision: () => 'r1',
      config: async () => ({ interval: 60, targets: [] }),
      read: async (method) => {
        if (method === 'quality.speedStatus') {
          statusReads++
          return structuredClone(cli)
        }
        if (method !== 'quality.summary') throw Error(method)
        return {
          revision: 'r1',
          days: [],
          issues: [],
          probes: [],
          changes: [],
          speedtest: structuredClone(cli),
          speeds: historyRows
        }
      },
      write: async (method, args) => {
        writes.push([method, args])
        if (window.conflict) throw Error('config_changed')
        if (method === 'quality.speedCancel') {
          cli.job = ''
          return { id: cli.id }
        }
        cli.id = writes.length
        cli.job = {
          'quality.speedRun': 'run',
          'quality.speedInstall': 'install',
          'quality.speedServers': 'servers'
        }[method]
        cli.wan = args.wan
        cli.serverId = args.serverId
        return { id: cli.id }
      }
    }
    await quality.mount(root, ctx)
  })
  const panel = page.locator('.wq-speedtest')
  const run = panel.locator('[data-action=Run]')
  const install = panel.locator('[data-action=Install]')
  const servers = panel.locator('[data-action=Servers]')
  const cancel = panel.locator('[data-action=Cancel]')
  const wan = panel.locator('[name=wan]')
  const server = panel.locator('[name=server]')
  const accept = panel.locator('[name=accept]')
  const node = panel.locator('[name=node]')
  assert.match(await panel.innerText(), /暂不支持测速/)
  assert.equal(await install.isVisible(), false)
  assert.equal(await run.isVisible(), false)
  assert.ok(await page.locator('.wq-admin form').isVisible())
  await page.evaluate(() => {
    Object.assign(cli, { state: 'missing', arch: 'arm64' })
    refresh()
  })
  assert.ok(await install.isDisabled())
  await accept.check()
  await install.click()
  assert.ok(await cancel.isVisible())
  await page.evaluate(() => {
    Object.assign(cli, { job: '', state: 'ready' })
  })
  await page.clock.runFor(1050)
  assert.ok(await run.isEnabled())
  await wan.selectOption('secondWan')
  await servers.click()
  await page.evaluate(() =>
    Object.assign(cli, {
      job: '',
      serversWan: 'secondWan',
      servers: [{ id: 123, name: '<img src=x>', location: 'A'.repeat(64), country: 'CN' }]
    })
  )
  await page.clock.runFor(1050)
  await server.selectOption('123')
  await wan.selectOption('wan')
  assert.equal(await server.inputValue(), '0')
  assert.equal(await server.locator('option[value="123"]').count(), 0)
  await wan.selectOption('secondWan')
  await server.selectOption('manual')
  await node.fill('2147483648')
  await run.click()
  assert.match(await panel.innerText(), /2147483647/)
  await node.fill('321')
  await run.click()
  await cancel.click()
  await server.selectOption('123')
  await run.click()
  assert.deepEqual(await page.evaluate(() => writes), [
    ['quality.speedInstall', { revision: 'r1', accept: true }],
    ['quality.speedServers', { revision: 'r1', accept: true, wan: 'secondWan' }],
    ['quality.speedRun', { revision: 'r1', accept: true, wan: 'secondWan', serverId: 321 }],
    ['quality.speedCancel', { revision: 'r1', id: 3 }],
    ['quality.speedRun', { revision: 'r1', accept: true, wan: 'secondWan', serverId: 123 }]
  ])
  await page.evaluate(() => {
    cli.samples = [
      { phase: 'ping', progress: 1, idle: 12 },
      { phase: 'download', progress: 0.5, down: 60 },
      { phase: 'download', progress: 1, down: 120 },
      { phase: 'upload', progress: 0.5, down: 120, up: 45, idle: 12, downLoaded: 41, upLoaded: 24 }
    ]
  })
  await page.clock.runFor(1050)
  assert.equal(await panel.locator('.wq-curve polyline').count(), 2)
  assert.match(await panel.innerText(), /上传 · 50%/)
  assert.equal(await panel.locator('.wq-dial strong').innerText(), '45')
  assert.match(await panel.innerText(), /41 ms/)
  await page.evaluate(() => {
    cli.job = ''
    cli.cooldown = 300
    cli.result = {
      at: 200,
      ok: true,
      source: 'ookla',
      down: 120,
      up: 53,
      idle: 12,
      downLoaded: 41,
      upLoaded: 27,
      jitter: 2.5,
      loss: 0,
      serverId: 123,
      server: '<img src=x>',
      wan: 'secondWan'
    }
    historyRows.push(cli.result)
  })
  await page.clock.runFor(1050)
  assert.ok(await run.isDisabled())
  assert.match(await panel.innerText(), /测速完成/)
  assert.equal(await page.locator('img').count(), 0)
  assert.equal(await page.locator('input[name=interval]').inputValue(), '60')
  const history = await page.locator('[data-history=speed]').textContent()
  for (const name of [
    '旧版记录',
    '负载 18 ms',
    'Ookla',
    'secondWan',
    '下载负载 41 ms',
    '上传负载 27 ms',
    '丢包 0%'
  ])
    assert.ok(history.includes(name), name)
  for (const width of [320, 768, 1280])
    for (const colorScheme of ['light', 'dark']) {
      await page.setViewportSize({ width, height: 900 })
      await page.emulateMedia({ colorScheme })
      assert.ok(
        await page.evaluate(
          () =>
            document.documentElement.scrollWidth <= innerWidth &&
            [
              ...document.querySelectorAll('.wq-speedtest button,.wq-speedtest input,.wq-speedtest select')
            ].every((e) => !e.offsetWidth || (e.offsetWidth >= 44 && e.offsetHeight >= 44))
        )
      )
      const violations = await page.evaluate(async () =>
        (
          await axe.run(document.querySelector('.wq-speedtest'), {
            runOnly: { type: 'tag', values: ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa'] }
          })
        ).violations.map((v) => [v.id, v.nodes[0].target, v.nodes[0].failureSummary])
      )
      assert.deepEqual(violations, [])
    }
  await page.evaluate(() => {
    Object.assign(cli, { cooldown: 0, result: null, error: '测速失败，请切换节点 <img>' })
    refresh()
  })
  assert.match(await panel.innerText(), /测速失败，请切换节点 <img>/)
  assert.equal(await page.locator('img').count(), 0)
  await page.evaluate(() => {
    window.conflict = true
  })
  await run.click()
  assert.ok(await run.isDisabled())
  assert.ok(await page.locator('.wq-admin [type=submit]').isDisabled())
  await page.evaluate(() => {
    ctx.privacy = true
    refresh()
  })
  assert.doesNotMatch(await page.locator('main').innerHTML(), /secondWan|<form|123&lt;|切换节点/)
  await page.evaluate(() => {
    ctx.privacy = false
    ctx.writable = false
    cli.job = 'run'
    refresh()
  })
  assert.equal(await panel.locator('button').count(), 0)
  const reads = await page.evaluate(() => statusReads)
  await page.clock.runFor(160000)
  assert.equal(await page.evaluate(() => statusReads), reads + 135)
  await page.evaluate(() => {
    cli.id++
    refresh()
  })
  await page.clock.runFor(1050)
  await page.evaluate(() => controller.abort())
  await page.clock.runFor(10000)
  assert.equal(await page.evaluate(() => statusReads), reads + 136)
})

test('once and recurring plans preserve masked probes and unsaved drafts independently', async (t) => {
  const bundle = await build({
    entryPoints: ['web/features/quality.js'],
    bundle: true,
    globalName: 'quality',
    write: false
  })
  const browser = await chromium.launch({
    channel: process.env.CHROME_CHANNEL || 'chrome',
    args: ['--disable-background-networking']
  })
  t.after(() => browser.close())
  const page = await browser.newPage({
    offline: true,
    timezoneId: 'Asia/Shanghai',
    viewport: { width: 320, height: 800 }
  })
  await page.clock.setFixedTime(new Date('2030-01-02T00:00:00Z'))
  await page.setContent('<main></main>')
  for (const path of ['web/style.css', 'web/features/quality.css']) await page.addStyleTag({ path })
  await page.addScriptTag({ content: bundle.outputFiles[0].text })
  await page.addScriptTag({ path: 'node_modules/axe-core/axe.min.js' })
  await page.evaluate(async () => {
    window.writes = []
    window.rev = 'v0'
    window.cfg = {
      interval: 60,
      targets: [{ kind: 'http', id: 'probe1', url: '********', proxy: { url: '********' } }]
    }
    window.state = { state: 'ready', wans: ['wan1', 'wan2'] }
    window.ctx = {
      signal: new AbortController().signal,
      writable: true,
      zone: 'Asia/Shanghai',
      toast() {},
      refresh(fn) {
        window.refresh = fn
      },
      revision: () => rev,
      config: async () => structuredClone(cfg),
      read: async () => ({
        revision: rev,
        days: [],
        issues: [],
        changes: [],
        probes: [],
        speeds: [],
        speedtest: structuredClone(state)
      }),
      save: async (module, data, version) => {
        if (module !== 'quality' || version !== rev) throw Error('config_changed')
        writes.push({ data, version })
        cfg = data
        rev = 'v' + writes.length
        state.nextRun = data.schedule ? data.schedule.at || 1893574800 : 0
        return structuredClone(data)
      }
    }
    await quality.mount(document.querySelector('main'), ctx)
  })
  const pane = page.locator('.wq-plan')
  const field = (name) => pane.locator('[name=schedule' + name + ']')
  const enable = field('Enabled'),
    consent = field('Accept'),
    save = pane.locator('button')
  await pane.locator('summary').click()
  assert.equal(await enable.isChecked(), false)
  await enable.check()
  assert.equal(await field('Hours').inputValue(), '24')
  await field('Hours').selectOption('6')
  await field('Wan').selectOption('wan2')
  await field('Node').fill('678')
  await page.locator('[name=accept]').check()
  assert.ok(await save.isDisabled())
  assert.match(await pane.innerText(), /03:00、09:00、15:00、21:00/)
  await consent.check()
  await page.locator('[name=interval]').fill('77')
  await save.evaluate((button) => Promise.all(button.getAnimations().map((a) => a.finished)))
  for (const colorScheme of ['light', 'dark']) {
    await page.emulateMedia({ colorScheme })
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= 320))
    const violations = await page.evaluate(async () =>
      (
        await axe.run(document.querySelector('.wq-plan'), {
          runOnly: { type: 'tag', values: ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa'] }
        })
      ).violations.map((v) => [v.id, v.nodes[0].target, v.nodes[0].failureSummary])
    )
    assert.deepEqual(violations, [])
  }
  await save.click()
  const common = { accept: true, zone: 'Asia/Shanghai', serverId: 678, wan: 'wan2' }
  const repeat = { ...common, time: '03:00', everyHours: 6 }
  assert.deepEqual(await page.evaluate(() => writes[0]), {
    version: 'v0',
    data: {
      interval: 60,
      targets: [{ kind: 'http', id: 'probe1', url: '********', proxy: { url: '********' } }],
      schedule: repeat
    }
  })
  assert.equal(await page.locator('[name=interval]').inputValue(), '77')
  assert.match(await pane.innerText(), /每 6 小时/)
  assert.match(await page.locator('.wq-next-run').innerText(), /Asia\/Shanghai/)
  await field('Mode').selectOption('once')
  await field('At').fill('2030-01-02T07:00')
  await consent.check()
  await save.click()
  assert.match(await pane.innerText(), /未来/)
  await field('At').fill('2030-01-02T10:15')
  await page.locator('.wq-admin [type=submit]').click()
  assert.deepEqual(await page.evaluate(() => writes[1].data.schedule), repeat)
  assert.equal(await field('At').inputValue(), '2030-01-02T10:15')
  assert.ok(await save.isDisabled())
  await consent.check()
  await save.click()
  assert.deepEqual(await page.evaluate(() => writes[2].data.schedule), {
    ...common,
    at: Date.parse('2030-01-02T02:15:00Z') / 1000
  })
  assert.equal(await page.evaluate(() => writes[2].data.interval), 77)
  await page.clock.setFixedTime(new Date('2030-01-03T00:00:00Z'))
  await page.evaluate(() => {
    Object.assign(state, { state: 'missing', nextRun: 0, scheduleError: 'WAN 离线 <img>' })
    refresh()
  })
  assert.match(await page.locator('.wq-next-run').innerText(), /已到期/)
  assert.match(await page.locator('.wq-skipped').innerText(), /WAN 离线/)
  assert.equal(await page.locator('img').count(), 0)
  await enable.uncheck()
  await save.click()
  assert.equal(await page.evaluate(() => Object.hasOwn(writes[3].data, 'schedule')), false)
  assert.equal(await pane.isVisible(), false)
  await page.evaluate(() => {
    state.state = 'ready'
    refresh()
  })
  await enable.check()
  await consent.check()
  await page.evaluate(() => {
    rev = 'other'
    refresh()
  })
  assert.ok(await save.isDisabled())
  await page.evaluate(() => {
    ctx.privacy = true
    refresh()
  })
  assert.equal(await pane.count(), 0)
  assert.doesNotMatch(await page.locator('main').innerHTML(), /wan2|WAN 离线/)
})
