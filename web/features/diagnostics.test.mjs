import test from 'node:test'
import assert from 'node:assert/strict'
import { build } from 'esbuild'
import { chromium } from 'playwright-core'
import { readFile } from 'node:fs/promises'
import { fileURLToPath } from 'node:url'

test('traffic trend, gaps, paging, services and accessible mobile layout', async (t) => {
  const dir = fileURLToPath(new URL('.', import.meta.url))
  const { outputFiles } = await build({
    stdin: {
      contents:
        "export {mount as diag} from './diagnostics.js';export {mount as services} from './services.js'",
      resolveDir: dir
    },
    bundle: true,
    write: false,
    globalName: 'features'
  })
  const css = (
    await Promise.all(
      ['../style.css', 'diagnostics.css', 'services.css'].map((f) => readFile(dir + f, 'utf8'))
    )
  ).join('\n')
  const browser = await chromium.launch({
    channel: process.env.CHROME_CHANNEL || 'chrome',
    headless: true,
    args: ['--disable-background-networking']
  })
  t.after(() => browser.close())
  for (const [width, colorScheme] of [
    [320, 'light'],
    [320, 'dark'],
    [1024, 'light']
  ]) {
    const page = await browser.newPage({
      offline: true,
      colorScheme,
      hasTouch: true,
      viewport: { width, height: 840 },
      timezoneId: 'UTC'
    })
    page.setDefaultTimeout(2500)
    await page.setContent(
      '<!doctype html><html lang="zh"><title>Traffic</title><main style="padding:16px"></main></html>'
    )
    await page.addStyleTag({ content: css })
    await page.addScriptTag({ content: outputFiles[0].text })
    await page.addScriptTag({ path: fileURLToPath(import.meta.resolve('axe-core/axe.min.js')) })
    await page.evaluate(async () => {
      const from = 1700000000
      const history = Array.from({ length: 96 }, (_, i) => ({
        from: from + i * 60,
        to: from + (i + 1) * 60,
        seconds: i === 1 ? 0 : i === 2 ? 15 : 60,
        down: i === 1 ? 0 : (i - 45) * 1000,
        up: i === 1 ? 0 : (10 - i) * 500
      }))
      const services = ['udp', 'tcp'].map((proto, i) => ({
        proto,
        name: 'private-' + proto,
        ip: '192.168.0.5',
        external: 443,
        port: 8443,
        down: 10,
        up: 15,
        seconds: 60,
        hairpinSeconds: i ? 0 : 60,
        hairpinDown: 2,
        hairpinUp: 4
      }))
      window.payload = { history, telemetry: {}, issues: [], meters: {}, services }
      window.ctx = {
        from,
        to: from + 5760,
        read: async () => payload,
        writable: true,
        signal: new AbortController().signal,
        refresh: (f) => (window.reloadTraffic = f),
        config: async () => ({}),
        revision: (_, original) => (original ? 'original' : 'unrelated'),
        go: (v) => (window.dest = v)
      }
      window.root = document.querySelector('main')
      await features.diag(root, ctx)
    })
    const audit = async () => {
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true)
      await page.evaluate(() =>
        Promise.all(
          document
            .getAnimations()
            .filter((a) => a instanceof CSSTransition)
            .map((a) => a.finished.catch(() => {}))
        )
      )
      assert.ok(
        await page.evaluate(() =>
          [...document.querySelectorAll('button,summary,input,select,textarea,[role=slider]')]
            .filter((e) => e.offsetWidth)
            .every((e) => Math.min(e.offsetWidth, e.offsetHeight) >= 44)
        )
      )
      const errors = await page.evaluate(async () =>
        (
          await axe.run(document.querySelector('main'), {
            runOnly: { type: 'tag', values: ['wcag2a', 'wcag2aa', 'wcag21aa'] }
          })
        ).violations.map((v) => [v.id, v.nodes.map((n) => [n.target, n.failureSummary])])
      )
      assert.deepEqual(errors, [])
    }
    const chart = page.getByRole('slider')
    assert.equal(await chart.count(), 1)
    assert.equal(await page.locator('[data-zero]').count(), 1)
    const comparison = page.locator('[data-reconciliation]')
    const mode = page.locator('[data-keep=history]')
    assert.equal(await comparison.count(), 0)
    assert.equal(await mode.count(), 0)
    await page.evaluate(async () => {
      payload.difference = { down: -80, up: 60, seconds: 60 }
      payload.commonWAN = { down: 100, up: 100, seconds: 60 }
      const history = payload.history.map(({ from, to }, i) => ({
        from,
        to,
        seconds: i === 0 ? 5 : i === 2 ? 15 : 0,
        down: i === 0 ? -4 : 0,
        up: i === 2 ? 5 : 0
      }))
      payload.reconciliation = {
        seconds: 20,
        rawWAN: { down: 800, up: 200 },
        rawDevices: { down: 880, up: 220 },
        router: { down: 60, up: 40 },
        reference: { down: 700, up: 200 },
        clients: { down: 820, up: 210 },
        local: { down: 176, up: 55 },
        rawDifference: { down: -140, up: -60 },
        difference: { down: -4, up: 5 },
        history
      }
      await reloadTraffic()
    })
    assert.equal(await comparison.count(), 1)
    assert.match(await comparison.innerText(), /仅比较已采样部分/)
    assert.match(await comparison.innerText(), /−20\.00%[\s\S]*\+0\.11%/)
    assert.match(await comparison.innerText(), /20 秒/)
    assert.match(await comparison.innerText(), /231 B/)
    assert.match(await comparison.innerText(), /\+1 B/)
    assert.match(await page.locator('[data-difference]').last().innerText(), /−10\.0%/)
    assert.ok((await comparison.boundingBox()).y < 840)
    const historySection = page.locator('section').filter({ has: chart })
    const historyTitle = historySection.getByRole('heading')
    const original = await page.evaluate(async () => {
      const snapshot = structuredClone(payload)
      const bucket = { from: ctx.from, to: ctx.to, seconds: 60 }
      payload.history = [{ ...bucket, down: -145, up: 0 }]
      payload.difference = { down: -145, up: 0, seconds: 60 }
      payload.commonWAN = { down: 1000, up: 0, seconds: 60 }
      const pair = (down) => ({ down, up: 0 })
      payload.reconciliation = {
        seconds: 60,
        rawWAN: pair(1000),
        rawDevices: pair(1045),
        router: pair(100),
        reference: pair(960),
        clients: pair(1000),
        local: pair(200),
        rawDifference: pair(-145),
        difference: pair(60),
        history: [{ ...bucket, down: 60, up: 0 }]
      }
      await reloadTraffic()
      return snapshot
    })
    assert.equal(await mode.inputValue(), 'raw')
    assert.match(await chart.getAttribute('aria-valuetext'), /−145 B/)
    await mode.press('i')
    assert.match(await chart.getAttribute('aria-valuetext'), /\+60 B/)
    assert.equal(await historyTitle.innerText(), '差额历史 · IP 层口径')
    assert.equal(await historySection.locator('[data-difference]').count(), 0)
    assert.match(await page.locator('[data-difference]').last().innerText(), /−145 B/)
    assert.ok(await mode.evaluate((e) => e === document.activeElement))
    await chart.press('Home')
    await page.evaluate(async () => {
      delete payload.reconciliation
      await reloadTraffic()
    })
    assert.equal(await mode.count(), 0)
    assert.equal(await historyTitle.innerText(), '差额历史 · 原始口径')
    assert.match(await chart.getAttribute('aria-valuetext'), /−145 B/)
    assert.ok(await chart.evaluate((e) => e === document.activeElement))
    await page.evaluate(async (snapshot) => {
      window.payload = snapshot
      await reloadTraffic()
    }, original)
    assert.equal(await mode.inputValue(), 'raw')
    assert.equal(await historyTitle.innerText(), '差额历史 · 原始口径')
    await mode.press('i')
    assert.equal(await mode.inputValue(), 'ip')
    await page.evaluate(async () => {
      delete payload.reconciliation
      await reloadTraffic()
    })
    assert.equal(await mode.count(), 0)
    assert.ok(await historyTitle.evaluate((e) => e === document.activeElement))
    await page.evaluate(() => reloadTraffic())
    assert.equal(await page.evaluate(() => document.activeElement.tagName), 'H3')
    assert.ok(await historyTitle.evaluate((e) => e === document.activeElement))
    await page.keyboard.press('Tab')
    assert.ok(await chart.evaluate((e) => e === document.activeElement))
    await page.evaluate(async (snapshot) => {
      window.payload = snapshot
      await reloadTraffic()
    }, original)
    await comparison.locator('summary').click()
    assert.match(await comparison.innerText(), /176 B/)
    assert.doesNotMatch(await comparison.innerText(), /Nikki/)
    await audit()
    await mode.focus()
    await mode.press('i')
    assert.equal(await mode.inputValue(), 'ip')
    await chart.press('Home')
    assert.match(await chart.getAttribute('aria-valuetext'), /−4 B.*5 秒/)
    await chart.press('ArrowRight')
    assert.match(await chart.getAttribute('aria-valuetext'), /无重叠采样/)
    await chart.press('ArrowRight')
    await page.evaluate(() => reloadTraffic())
    assert.equal(await mode.inputValue(), 'ip')
    assert.equal(await historyTitle.innerText(), '差额历史 · IP 层口径')
    assert.match(await chart.getAttribute('aria-valuetext'), /\+5 B.*15 秒/)
    assert.ok(await chart.evaluate((e) => e === document.activeElement))
    assert.ok(await comparison.locator('details').evaluate((e) => e.open))
    await audit()
    await page.evaluate(async () => {
      const r = payload.reconciliation
      r.reference = { down: 0, up: 0 }
      r.difference = { down: -704, up: -195 }
      r.history[0].down = -704
      r.history[2].up = -195
      await reloadTraffic()
    })
    assert.match(await comparison.innerText(), /未知/)
    assert.doesNotMatch(await comparison.innerText(), /NaN|Infinity/)
    await mode.selectOption('raw')
    assert.equal(await chart.getAttribute('aria-label'), '外网差异逐段查看')
    await page.evaluate(async () => {
      ctx.privacy = true
      payload.telemetry.wans = [{ name: 'private-link', device: 'private-ppp' }]
      const r = payload.reconciliation
      r.seconds = ctx.to - ctx.from
      r.reference = { down: 70000, up: 20000 }
      r.clients = { down: 70117, up: 20015 }
      r.difference = { down: -1, up: 0 }
      r.history.forEach((b, i) => {
        b.seconds = b.to - b.from
        b.down = i ? 0 : -1
        b.up = 0
      })
      payload.history.forEach((b) => {
        b.seconds = b.to - b.from
      })
      await reloadTraffic()
    })
    assert.match(await comparison.innerText(), /5760 秒 · 100.0%/)
    assert.doesNotMatch(await comparison.innerText(), /仅比较已采样部分/)
    assert.match(await comparison.innerText(), />−0.01%/)
    assert.doesNotMatch(await page.locator('[data-live]').innerHTML(), /private-/)
    await mode.selectOption('ip')
    await chart.press('End')
    assert.match(await chart.getAttribute('aria-valuetext'), /下载 0 B，上传 0 B/)
    await chart.press('Home')
    assert.match(await chart.getAttribute('aria-valuetext'), /下载 −1 B/)
    await mode.focus()
    await page.evaluate(async () => {
      ctx.privacy = false
      delete payload.telemetry.wans
      payload.history[1].seconds = 0
      payload.history[2].seconds = 15
      payload.reconciliation.history[0].from++
      await reloadTraffic()
    })
    assert.equal(await mode.count(), 0)
    assert.equal(await chart.count(), 1)
    assert.ok(await historyTitle.evaluate((e) => e === document.activeElement))
    assert.equal(await historyTitle.innerText(), '差额历史 · 原始口径')
    await page.evaluate(async () => {
      delete payload.reconciliation.local
      await reloadTraffic()
    })
    assert.equal(await comparison.count(), 0)
    await page.evaluate(async () => {
      delete payload.reconciliation
      delete payload.commonWAN
      delete payload.difference
      await reloadTraffic()
    })
    assert.equal(await mode.count(), 0)
    assert.equal(await chart.count(), 1)
    await page.getByRole('button', { name: '查看转发服务' }).click()
    assert.equal(await page.evaluate(() => dest), 'services')
    await page.locator('[data-editor] summary').click()
    await page.locator('input[name=wans]').fill('unsaved')
    await page.locator('[data-explain] summary').click()
    await audit()
    assert.equal(await page.locator('[data-bin]').count(), 6)
    assert.equal(
      await page
        .locator('path[data-series="down"]')
        .getAttribute('d')
        .then((x) => x.match(/M/g).length),
      2
    )
    await chart.press('Home')
    assert.match(await chart.getAttribute('aria-valuetext'), /−45 KB/)
    await chart.press('ArrowRight')
    assert.match(await chart.getAttribute('aria-valuetext'), /无重叠采样/)
    await chart.press('ArrowRight')
    assert.match(await chart.getAttribute('aria-valuetext'), /15 秒/)
    await page.evaluate(() => reloadTraffic())
    assert.equal(await chart.getAttribute('aria-valuenow'), '3')
    assert.equal(await page.locator('input[name=wans]').inputValue(), 'unsaved')
    assert.equal(await page.locator('[data-explain]').evaluate((e) => e.open), true)
    assert.equal(await chart.evaluate((e) => document.activeElement === e), true)
    await chart.press('End')
    await chart.hover({ position: { x: 10, y: 50 } })
    assert.ok(Number(await chart.getAttribute('aria-valuenow')) < 10)
    await chart.tap({ position: { x: 100, y: 50 } })
    assert.ok(Number(await chart.getAttribute('aria-valuenow')) > 10)
    await page.getByRole('button', { name: '下一页' }).click()
    assert.equal(await page.locator('[data-bin]').first().getAttribute('data-bin'), '89')
    await audit()
    await page.locator('[data-bin]').first().click()
    assert.equal(await chart.getAttribute('aria-valuenow'), '90')
    await page.evaluate(async () => {
      payload.history.forEach((b) => (b.seconds = 0))
      await reloadTraffic()
    })
    await page.evaluate(() => {
      payload.issues = [{ code: 'offload_unknown', message: '卸载配置未知', advice: '检查配置' }]
      payload.hardwareOffload = true
      payload.telemetry.softwareOffload = false
      ctx.save = async (_, config, revision) => {
        window.savedRevision = revision
        return config
      }
    })
    await page.getByRole('button', { name: '保存范围' }).click()
    await page.locator('output').filter({ hasText: '配置已保存' }).waitFor()
    assert.match(await page.locator('output').innerText(), /连续两次有效采样/)
    assert.match(await page.locator('[data-live]').innerText(), /软件卸载配置未知.*硬件卸载配置已开启/)
    for (const flag of [false, true]) {
      await page.evaluate(async (value) => {
        payload.issues = [{ code: 'stale', message: '当前采样缺失', advice: '等待采样' }]
        payload.telemetry.wans = [{ name: 'wan', device: 'eth1', known: true, up: value }]
        payload.telemetry.rules = value
        payload.hardwareOffload = payload.telemetry.softwareOffload = value
        await reloadTraffic()
      }, flag)
      const status = page.locator('[data-live] section').first()
      assert.match(await status.innerText(), /wan · eth1\s+未知/)
      assert.match(await status.innerText(), /终端规则未知/)
      assert.doesNotMatch(await status.innerText(), /已连接|未连接|已加载|未就绪/)
      assert.match(await page.locator('[data-live]').innerText(), /软件卸载配置未知.*硬件卸载配置未知/)
    }
    await page.evaluate(async () => {
      payload.issues = []
      payload.hardwareOffload = payload.telemetry.softwareOffload = false
      await reloadTraffic()
    })
    assert.match(await page.locator('[data-live]').innerText(), /wan · eth1\s+已连接/)
    assert.match(await page.locator('[data-live]').innerText(), /终端规则已加载/)
    assert.match(await page.locator('[data-live]').innerText(), /软件卸载配置已关闭.*硬件卸载配置已关闭/)
    assert.equal(await page.evaluate(() => savedRevision), 'original')
    assert.equal(await chart.count(), 0)
    assert.match(await page.locator('main').innerText(), /没有同时采到数据的重叠时段/)
    const live = page.locator('[data-live]')
    assert.match(await live.innerText(), /所选时段暂无流量数据/)
    for (const key of ['wan', 'router', 'devices', 'unattributed', 'ipv6'])
      assert.match(await live.locator('[data-meter="' + key + '"]').innerText(), /未知/)
    await page.evaluate(async () => {
      payload.telemetry.wans[0].ipv6 = '2001:db8::1'
      payload.telemetry.ipv6 = true
      const m = { seconds: 60, down: 100, up: 300 }
      payload.meters = {
        wan: { seconds: 120, down: 2000, up: 3000 },
        devices: m,
        router: m,
        ipv6: m,
        unattributed: { ...m, down: 0, up: 0 }
      }
      payload.difference = { seconds: 60, down: -30, up: 60 }
      payload.history[0] = { ...payload.history[0], ...payload.difference }
      payload.commonWAN = m
      await reloadTraffic()
    })
    const rates = live.locator('[data-difference]')
    assert.deepEqual(await rates.allTextContents().then((rows) => rows.map((s) => s.replace(/\s/g, ''))), [
      '下载−30B−30.0%',
      '上传+60B+20.0%',
      '合计+30B+7.5%'
    ])
    assert.match(await live.locator('[data-meter="unattributed"]').innerText(), /0 B/)
    assert.match(await live.innerText(), /IPv6 地址已检测到/)
    assert.match(await live.locator('[data-meter="ipv6"]').innerText(), /60 秒/)
    await audit()
    for (const commonWAN of [
      undefined,
      { seconds: 59, down: 100, up: 300 },
      { seconds: 60, down: 0, up: 0 }
    ]) {
      await page.evaluate(async (m) => {
        payload.commonWAN = m
        await reloadTraffic()
      }, commonWAN)
      assert.equal(await rates.filter({ hasText: '未知' }).count(), 3)
      assert.match(await rates.first().innerText(), /−30 B/)
    }
    await page.evaluate(async () => {
      payload.commonWAN = { seconds: 60, down: 100000 }
      await reloadTraffic()
    })
    assert.match(await rates.first().innerText(), />−0\.1%/)
    assert.equal(await rates.filter({ hasText: '未知' }).count(), 2)
    await page.evaluate(async () => {
      payload.commonWAN.up = 100000
      await reloadTraffic()
    })
    assert.match(await rates.last().innerText(), /<\+0\.1%/)
    assert.ok(
      await live
        .locator('[data-meter], [data-difference]')
        .evaluateAll((cards) =>
          cards.every(
            (card) => card.scrollWidth <= card.clientWidth && card.scrollHeight <= card.clientHeight
          )
        )
    )
    await page.evaluate(async () => {
      payload.commonWAN = { seconds: 60, down: 0, up: 300 }
      payload.issues = [{ code: 'stale', message: '过期', advice: '等待' }]
      delete payload.meters.ipv6
      await reloadTraffic()
    })
    assert.match(await rates.first().innerText(), /未知/)
    assert.match(await rates.last().innerText(), /\+10.0%/)
    assert.match(await live.innerText(), /IPv6 地址状态未知/)
    assert.match(await live.locator('[data-meter="ipv6"]').innerText(), /未知/)
    await audit()
    assert.equal(await live.locator('[data-pppoe]').count(), 0)
    await page.evaluate(async () => {
      window.settings = { revision: 5, autoServices: true }
      window.writes = []
      ctx.config = async () => structuredClone(settings)
      ctx.save = async (_, config, expected) => {
        writes.push(expected)
        settings = JSON.parse(JSON.stringify(config))
        return structuredClone(settings)
      }
      const session = { down: 123, up: 0, seconds: 60 }
      payload.pppoe = ['logical', 'carrier', 'unavailable'].map((source, i) => ({
        source,
        name: 'privateLink' + i,
        logical: 'privatePPP' + i,
        carrier: 'privateEth' + i,
        session: i === 2 ? { ...session, seconds: 0 } : session,
        underlay: { down: 456, up: 12, seconds: i === 2 ? 0 : 60 }
      }))
      payload.telemetry.wans = payload.pppoe
        .slice()
        .reverse()
        .map((r) => ({ name: r.name, device: r.logical, up: true, known: true }))
      payload.issues = ['pppoe_gap', 'pppoe_conflict'].map((code) => ({
        code,
        message: 'privateLink',
        advice: 'privateEth'
      }))
      await features.diag(root, ctx)
    })
    const paths = live.locator('[data-pppoe]')
    assert.equal(await paths.count(), 3)
    assert.match(await paths.first().innerText(), /当前.*会话[\s\S]*123 B[\s\S]*0 B[\s\S]*456 B[\s\S]*12 B/)
    assert.match(await paths.nth(1).innerText(), /当前.*底层/)
    assert.match(await paths.last().innerText(), /不可用[\s\S]*缺少同时采样/)
    assert.doesNotMatch(await paths.last().innerText(), /\d B/)
    assert.match(await live.innerText(), /DIRECT/)
    assert.match(await paths.first().innerText(), /privatePPP0[\s\S]*privateEth0/)
    assert.match(await paths.first().innerText(), /同时采样 60 秒/)
    assert.match(await rates.first().innerText(), /−30 B/)
    await page.locator('[data-editor] summary').click()
    const carriers = page.locator('[name=pppoeCarriers]')
    const networks = page.locator('[name=wans]')
    const save = page.getByRole('button', { name: '保存范围' })
    assert.equal(await carriers.inputValue(), '')
    await audit()
    await save.click()
    await page.locator('output').filter({ hasText: '配置已保存' }).waitFor()
    assert.equal(await page.evaluate(() => Object.hasOwn(settings, 'pppoeCarriers')), false)
    await carriers.fill('wan eth1')
    await save.click()
    assert.match(await page.innerText('output'), /底层接口/)
    await networks.fill('wan wan2')
    for (const bad of [
      'other eth1',
      'wan lo',
      'wan',
      'wan eth1 extra',
      'wan eth/1',
      'wan 1234567890123456',
      'wan eth1\nwan eth2',
      'wan eth1\nwan2 eth1'
    ]) {
      await carriers.fill(bad)
      await save.click()
      assert.match(await page.innerText('output'), /底层接口/)
    }
    assert.equal(await page.evaluate(() => writes.length), 1)
    await carriers.fill('wan eth0.2\nwan2 eth1')
    await page.evaluate(() => reloadTraffic())
    assert.equal(await carriers.inputValue(), 'wan eth0.2\nwan2 eth1')
    await save.click()
    await page.locator('output').filter({ hasText: '配置已保存' }).waitFor()
    assert.deepEqual(
      await page.evaluate(() => [settings.pppoeCarriers, settings.autoServices, settings.revision, writes]),
      [{ wan: 'eth0.2', wan2: 'eth1' }, true, 7, ['original', 'original']]
    )
    await page.evaluate(() => features.diag(root, ctx))
    await page.locator('[data-editor] summary').click()
    assert.equal(await carriers.inputValue(), 'wan eth0.2\nwan2 eth1')
    await carriers.fill('')
    await save.click()
    await page.locator('output').filter({ hasText: '配置已保存' }).waitFor()
    assert.equal(await page.evaluate(() => settings.pppoeCarriers), undefined)
    await page.evaluate(() => {
      settings.pppoeCarriers = { wan: 'eth7' }
    })
    await save.click()
    await page.locator('output').filter({ hasText: '别处更新' }).waitFor()
    assert.equal(await page.evaluate(() => writes.length), 3)
    await page.evaluate(() => features.diag(root, { ...ctx, writable: false }))
    assert.equal(await carriers.count(), 0)
    assert.equal(await paths.count(), 3)
    await page.evaluate(() => features.diag(root, { ...ctx, privacy: true }))
    assert.equal(await carriers.count(), 0)
    assert.doesNotMatch(await page.innerHTML('main'), /private|eth7/)
    assert.match(await paths.first().innerText(), /外网 3/)
    assert.match(await live.innerText(), /两层读数差异较大/)
    assert.match(await live.innerText(), /统计来源冲突/)
    await audit()
    await page.evaluate(async () => {
      payload.issues = [{ code: 'stale', message: '过期', advice: '等待' }]
      payload.pppoe[0].session.seconds = 59
      await reloadTraffic()
    })
    assert.match(await paths.first().innerText(), /当前.*未知/)
    assert.doesNotMatch(await paths.first().innerText(), /123 B|456 B/)
    assert.doesNotMatch(await live.innerText(), /所选时段暂无/)
    await page.evaluate(async () => {
      payload.meters = {}
      payload.history = []
      payload.issues = []
      delete payload.difference
      delete payload.commonWAN
      const path = payload.pppoe[1]
      path.session = { down: 123, up: 0, seconds: 5 }
      path.underlay = { down: 400000, up: 12, seconds: 5 }
      await reloadTraffic()
    })
    const aggregate = live.locator('section').filter({ hasText: '流量与覆盖' })
    assert.match(await paths.nth(1).innerText(), /123 B[\s\S]*400 KB[\s\S]*同时采样 5 秒/)
    assert.match(await aggregate.innerText(), /所选时段暂无汇总流量数据/)
    assert.doesNotMatch(await live.innerText(), /所选时段暂无流量数据|private/)
    assert.match(await paths.last().innerText(), /属于网桥.*无法确认流量方向.*不能直接对比/)
    assert.match(await live.locator('[data-meter="wan"]').innerText(), /未知/)
    await audit()
    await page.evaluate(async () => {
      const idle = { down: 0, up: 0, seconds: 5 }
      Object.assign(payload.pppoe[1], { session: idle, underlay: idle })
      await reloadTraffic()
    })
    assert.match(await aggregate.innerText(), /所选时段暂无汇总流量数据/)
    assert.match(await paths.nth(1).innerText(), /0 B/)
    for (const underlay of [undefined, { seconds: 5, down: 0 }, { seconds: 0, down: 0, up: 0 }]) {
      await page.evaluate(async (m) => {
        payload.pppoe[1].underlay = m
        await reloadTraffic()
      }, underlay)
      assert.match(await aggregate.innerText(), /所选时段暂无流量数据/)
      assert.doesNotMatch(await paths.nth(1).innerText(), /0 B/)
    }
    await page.evaluate(() => {
      ctx.to = ctx.from + 86400
      Object.assign(payload.services[0], { seconds: 86399, hairpinSeconds: 1 })
      payload.services[1].seconds = 86400
      return features.services(root, ctx)
    })
    const coverageText = await page.locator('.wf-svc-grid small').allTextContents()
    assert.ok(coverageText.includes('86399 秒 · >99.9%'), coverageText.join(', '))
    assert.ok(coverageText.includes('1 秒 · <0.1%'))
    assert.ok(coverageText.some((v) => v.endsWith(' · 100.0%')))
    assert.ok(coverageText.includes('无采样'))
    assert.equal(await page.locator('[data-protocol]').count(), 2)
    await page.getByRole('button', { name: 'UDP', exact: true }).click()
    await page.evaluate(() => reloadTraffic())
    assert.equal(await page.locator('[data-protocol]:visible').count(), 1)
    assert.equal(await page.locator('[data-protocol]:visible').getAttribute('data-protocol'), 'udp')
    assert.match(await page.locator('[data-protocol]:visible').innerText(), /外网入站[\s\S]*内网回流/)
    await page.locator('summary').click()
    await page.locator('[data-add]').click()
    await page.getByRole('button', { name: '查看计量诊断' }).click()
    assert.equal(await page.evaluate(() => dest), 'diagnostics')
    await audit()
    await page.evaluate(() => features.services(root, { ...ctx, privacy: true }))
    assert.doesNotMatch(await page.locator('main').innerHTML(), /private-|192\.168|8443/)
    await page.close()
  }
})
