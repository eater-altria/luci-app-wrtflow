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
            if (window.stale) throw new Error('config_changed')
            window.saved = data
            return data
          },
          read: async (k) =>
            k.endsWith('history')
              ? { alerts: [] }
              : {
                  active: 0,
                  states: {
                    r: {
                      mute: now + 3600,
                      seen: now,
                      baselines: [
                        {
                          direction: 'down',
                          previousSeconds: 3240,
                          currentSeconds: 3600,
                          previousRate: 2,
                          currentRate: 2.3,
                          changePct: 15
                        },
                        {
                          direction: 'up',
                          previousSeconds: 3600,
                          currentSeconds: 3100,
                          previousRate: 50,
                          currentRate: 20,
                          reason: 'coverage'
                        },
                        {
                          direction: 'total',
                          previousSeconds: 3600,
                          currentSeconds: 3600,
                          previousRate: 0,
                          currentRate: 25,
                          reason: 'zero_base'
                        },
                        { direction: 'up', previousSeconds: 0, currentSeconds: 0, reason: 'target' },
                        { direction: '<img src=x>', reason: '<img src=x>' }
                      ]
                    }
                  }
                },
          toast: () => {},
          refresh: (f) => (window.refresh = f)
        }
        await alerts.mount(document.querySelector('main'), ctx)
      })
      assert.equal(await page.locator('.al-status button').getAttribute('data-action'), 'unmute')
      const evidence = page.locator('.al-baseline')
      const text = await evidence.innerText()
      for (const part of [
        '最近检查',
        '下行 · 增幅 15%',
        '近 1 小时均速 2.3 B/s · 采样 100%',
        '前 1 小时均速 2 B/s · 采样 90%',
        '两段有效采样均需达 90%',
        '前 1 小时均速为 0',
        '目标不可用',
        '均速 — · 采样 0%'
      ])
        assert.ok(text.includes(part), text)
      assert.equal(await evidence.locator('img').count(), 0)
      await page.addScriptTag({ path: require.resolve('axe-core/axe.min.js') })
      const baselineViolations = await page.evaluate(async () =>
        (
          await axe.run(document.querySelector('.al-baseline'), {
            runOnly: { type: 'tag', values: ['wcag2a', 'wcag2aa', 'wcag21aa'] }
          })
        ).violations.map((v) => v.id)
      )
      assert.deepEqual(baselineViolations, [])
      await page.evaluate(async () => {
        ctx.now -= 4800
        await refresh()
      })
      assert.equal(await evidence.count(), 0, 'future baseline visible after clock rollback')
      assert.ok((await page.locator('.al-status').innerText()).includes('暂无小时增幅数据'))
      await page.evaluate(async () => {
        ctx.now += 4800
        await refresh()
      })
      assert.equal(await evidence.innerText(), text)
      const tg = page.locator('.al-channel[data-id="telegram"]')
      const summary = tg.locator('summary')
      await summary.click()
      await tg.locator('select').selectOption('true')
      assert.equal(await summary.innerText(), 'Telegram · 启用（待保存）')
      assert.equal(await tg.locator('button').count(), 0)
      const chat = tg.locator('[name=chat]')
      const hint = await chat.getAttribute('aria-describedby')
      assert.ok(hint)
      assert.match(await tg.locator('#' + hint).innerText(), /私聊.*chat.id.*群聊.*负号/)
      await chat.fill('-1001234567890')
      assert.equal(await chat.evaluate((n) => n.checkValidity()), true)
      await chat.fill('123 456')
      assert.equal(await chat.evaluate((n) => n.checkValidity()), false)
      await chat.fill('@public_channel')
      assert.equal(await chat.evaluate((n) => n.checkValidity()), true)
      await chat.fill('')
      assert.equal(await chat.evaluate((n) => n.checkValidity()), false)
      await tg.locator('select').selectOption('false')
      assert.equal(await summary.innerText(), 'Telegram · 关闭')
      assert.equal(await chat.evaluate((n) => n.checkValidity()), true)
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), 320)
      await summary.click()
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
        if (privacy) assert.equal(await evidence.count(), 0)
        assert.equal(await page.locator('button,[name=from]').count(), 0)
        await page.evaluate(() => {
          ctx.privacy = false
          ctx.writable = true
          return refresh()
        })
      }
      await page.evaluate(() => (window.stale = true))
      await page.locator('.al-save').click()
      assert.ok(await page.locator('.al-save').isDisabled())
      await page.locator('[data-action=reload]').click()
      assert.ok(await page.locator('.al-save').isEnabled())
      await page.close()
    }
  } finally {
    await browser.close()
  }
})

// A standalone feature worktree may not include the shell yet. In that
// case point ALERT_HOST at the host.js from an archived integration tree.
const hostPath = process.env.ALERT_HOST || './web/host.js'
test(
  'host revokes alert access while an older status request is blocked',
  { skip: !require('node:fs').existsSync(hostPath) },
  async () => {
    const bundle = buildSync({
      stdin: {
        contents: `export {featureHost} from ${JSON.stringify(hostPath)};export {mount} from './web/features/alerts.js'`,
        resolveDir: process.cwd()
      },
      bundle: true,
      write: false,
      globalName: 'bundle'
    })
    const browser = await chromium.launch({
      channel: process.env.CHROME_CHANNEL || 'chrome',
      args: ['--disable-background-networking']
    })
    try {
      const page = await browser.newPage({ offline: true, viewport: { width: 320, height: 900 } })
      await page.setContent('<main></main>')
      await page.addScriptTag({ content: bundle.outputFiles[0].text })
      const result = await page.evaluate(async () => {
        let writes = 0,
          blocked,
          release,
          started
        const ready = new Promise((resolve) => (started = resolve))
        const ctx = { privacy: false, now: 100, toast() {} }
        const host = bundle.featureHost(
          document.querySelector('main'),
          async () => ({
            writable: true,
            config: async () => ({
              channels: [{ kind: 'smtp', enabled: true, from: 'private@example.invalid' }]
            }),
            read: async (k) => {
              if (blocked) {
                started()
                await blocked
              }
              return k.endsWith('status') ? { states: { r: { mute: 200 } } } : { alerts: [] }
            },
            write: async () => {
              writes++
            },
            save: async () => {
              writes++
              return {}
            }
          }),
          (e) => {
            throw e
          }
        )
        await host.update(bundle.mount, ctx)
        await new Promise((resolve) => setTimeout(resolve, 0))
        const button = document.querySelector('[data-action=test]'),
          form = document.querySelector('form')
        if (!button || !form) throw Error('expected writable fixture')
        blocked = new Promise((resolve) => (release = resolve))
        const pending = host.update(bundle.mount, { ...ctx, now: 105 })
        await ready
        const privacy = host.update(bundle.mount, { ...ctx, privacy: true })
        await new Promise((resolve) => setTimeout(resolve, 0))
        const visible = !!document.querySelector('[name=from]')
        button.click()
        form.requestSubmit()
        release()
        await pending
        await privacy
        await new Promise((resolve) => setTimeout(resolve, 0))
        return {
          visible,
          writes,
          hiddenAfter: !document.querySelector('[name=from],.al-save,[data-action=test]')
        }
      })
      assert.deepEqual(result, { visible: false, writes: 0, hiddenAfter: true })
    } finally {
      await browser.close()
    }
  }
)

test('rule editor exposes thresholds, enforces event constraints and preserves extension settings', async () => {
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
        viewport: { width: 320, height: 820 },
        colorScheme
      })
      await page.setContent('<main></main>')
      for (const path of ['web/style.css', 'web/features/alerts.css']) await page.addStyleTag({ path })
      await page.addScriptTag({ content: bundle.outputFiles[0].text })
      await page.evaluate(async () => {
        window.messages = []
        await alerts.mount(document.querySelector('main'), {
          writable: true,
          privacy: false,
          now: 123,
          refresh() {},
          toast: (s) => messages.push(s),
          config: async () => ({
            channels: [{ kind: 'relay', enabled: true, url: '********' }],
            rules: [
              {
                id: 'a',
                name: '家庭流量',
                enabled: true,
                level: 'critical',
                target: 'g:home',
                count: 3,
                duration: 60,
                conditions: [{ metric: 'bytes', direction: 'down', window: '30d', threshold: 1073741824 }]
              }
            ]
          }),
          read: async (k) => (k.endsWith('history') ? { alerts: [] } : { states: {}, active: 0 }),
          save: async (_, data) => {
            window.saved = data
            return data
          }
        })
      })
      const row = page.locator('.al-rule')
      const summary = await row.locator('summary').innerText()
      for (const part of ['严重', 'g:home', '近 30 天', '下行', '1 GiB'])
        assert.ok(summary.includes(part), summary)
      await row.locator('summary').click()
      const metric = row.locator('[name=metric]').first()
      assert.equal(await metric.locator('option').count(), 19)
      assert.match(await metric.locator('[value="quality.redials"]').textContent(), /接口.*估算/)
      assert.match(await metric.locator('[value="quality.pppoeRedials"]').textContent(), /PPPoE.*确认/)
      assert.match(await metric.locator('[value="quality.publicIPChanged"]').textContent(), /公网.*确认/)
      assert.equal(await metric.locator('[value="speed.complete"]').textContent(), '测速结果上报')
      assert.match(await metric.locator('[value="wan.ip"]').textContent(), /接口/)
      const controls = await row.evaluate((node) => {
        const select = node.querySelector('[name=metric]')
        const result = {}
        for (const option of select.options) {
          select.value = option.value
          select.dispatchEvent(new Event('change', { bubbles: true }))
          result[option.value] = ['unit', 'window', 'direction', 'threshold'].filter(
            (name) => !node.querySelector('[name=' + name + ']').disabled
          )
        }
        return result
      })
      for (const [key, fields] of Object.entries(controls)) {
        const expected =
          {
            bytes: ['unit', 'window', 'direction', 'threshold'],
            rate: ['unit', 'direction', 'threshold'],
            deviation: ['direction', 'threshold']
          }[key] ||
          ([
            'quality.rtt',
            'quality.jitter',
            'quality.redials',
            'quality.pppoeRedials',
            'quality.lossPct',
            'system.storagePct'
          ].includes(key)
            ? ['threshold']
            : [])
        assert.deepEqual(fields, expected, key)
      }
      await metric.selectOption('rate')
      assert.equal(await row.locator('[name=unit] option:checked').textContent(), 'GiB/s')
      await metric.selectOption('bytes')
      await row.locator('[name=unit]').selectOption('GiB')
      await row.locator('[name=threshold]').fill('1.5')
      await row.locator('[data-action=addCondition]').click()
      assert.ok(await metric.locator('[value="speed.complete"]').isDisabled())
      assert.ok(await metric.locator('[value="wan.ip"]').isDisabled())
      assert.ok(await metric.locator('[value="quality.publicIPChanged"]').isDisabled())
      await row.locator('[data-action=removeCondition]').last().click()
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), 320)
      await page.addScriptTag({ path: require.resolve('axe-core/axe.min.js') })
      const violations = await page.evaluate(async () =>
        (
          await axe.run(document.querySelector('.al-page'), {
            runOnly: { type: 'tag', values: ['wcag2a', 'wcag2aa', 'wcag21aa'] }
          })
        ).violations.map((v) => [v.id, v.nodes.map((n) => n.target)])
      )
      assert.deepEqual(violations, [])
      for (const width of [320, 768, 1280]) {
        await page.setViewportSize({ width, height: 820 })
        assert.ok(
          await page.evaluate(
            () =>
              document.documentElement.scrollWidth === innerWidth &&
              [...document.querySelectorAll('.al-page :is(input,select,summary,button)')]
                .filter((n) => n.offsetHeight)
                .every((n) => n.offsetHeight >= 44 && n.offsetWidth >= 44)
          )
        )
      }
      await page.setViewportSize({ width: 320, height: 820 })
      await page.locator('.al-save').click()
      assert.equal(await page.evaluate(() => saved.rules[0].conditions[0].threshold), 1610612736)
      assert.deepEqual(await page.evaluate(() => saved.channels.find((c) => c.kind === 'relay')), {
        kind: 'relay',
        enabled: true,
        url: '********'
      })
      await row.locator('summary').click()
      await metric.selectOption('device.new')
      assert.match(await row.innerText(), /完整 MAC/)
      const extension = page.locator('.al-extension')
      assert.match(await extension.innerText(), /relay.*已启用/)
      await extension.locator('[name=enabled]').selectOption('false')
      assert.equal(await extension.locator('strong').innerText(), 'relay · 关闭（待保存）')
      await extension.locator('[name=enabled]').selectOption('true')
      assert.equal(await extension.locator('strong').innerText(), 'relay · 已启用')
      await extension.locator('[name=enabled]').selectOption('false')
      await page.locator('[name=maskDevices]').selectOption('true')
      await metric.selectOption('wan.ip')
      assert.ok(await row.locator('[data-action=addCondition]').isDisabled())
      await page.locator('.al-save').click()
      assert.deepEqual(await page.evaluate(() => saved.channels.find((c) => c.kind === 'relay')), {
        kind: 'relay',
        enabled: false,
        url: '********'
      })
      assert.equal(await page.evaluate(() => saved.maskDevices), true)
      const q = await page.evaluate(() => saved.rules[0])
      assert.deepEqual(
        [q.target, q.count, q.duration, q.conditions],
        ['wan', 1, 0, [{ metric: 'wan.ip', threshold: 1 }]]
      )
      await row.locator('summary').click()
      await metric.selectOption('quality.publicIPChanged')
      assert.ok(await row.locator('[data-action=addCondition]').isDisabled())
      await page.locator('.al-save').click()
      const pulse = await page.evaluate(() => saved.rules[0])
      assert.deepEqual(
        [pulse.target, pulse.count, pulse.duration, pulse.conditions],
        ['wan', 1, 0, [{ metric: 'quality.publicIPChanged', threshold: 1 }]]
      )
      await row.locator('summary').click()
      await metric.selectOption('speed.complete')
      assert.ok(await row.locator('[data-action=addCondition]').isDisabled())
      for (const field of ['count', 'duration', 'target', 'any', 'threshold'])
        assert.ok(await row.locator('[name=' + field + ']').isDisabled())
      const hint = await row.locator('.al-hint').innerText()
      for (const phrase of [
        '手动和定时测速成功或失败',
        '取消或跳过不触发',
        '不含 IP、节点、地址或结果链接',
        '冷却时间设为 0 秒'
      ])
        assert.ok(hint.includes(phrase), hint)
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), 320)
      await row.locator('[name=cooldown]').fill('0')
      await page.locator('.al-save').click()
      const speed = await page.evaluate(() => saved.rules[0])
      assert.deepEqual(
        [speed.target, speed.count, speed.duration, speed.any, speed.cooldown, speed.conditions],
        ['wan', 1, 0, false, 0, [{ metric: 'speed.complete', threshold: 1 }]]
      )
      assert.match(await row.locator('summary').innerText(), /测速结果上报/)
      await row.locator('summary').click()
      await metric.selectOption('quality.pppoeRedials')
      await row.locator('[name=threshold]').fill('3')
      await page.locator('.al-save').click()
      assert.deepEqual(await page.evaluate(() => saved.rules[0].conditions), [
        { metric: 'quality.pppoeRedials', threshold: 3 }
      ])
      await page.close()
    }
  } finally {
    await browser.close()
  }
})

test('alerts binds every action to the displayed editor across sessions', async () => {
  const bundle = buildSync({
    stdin: {
      contents:
        "export {mount} from './web/features/alerts.js'; export {connect} from './web/api.js'; export {featureHost} from './web/host.js'",
      resolveDir: process.cwd()
    },
    bundle: true,
    write: false,
    globalName: 'app'
  })
  const browser = await chromium.launch({
    channel: process.env.CHROME_CHANNEL || 'chrome',
    args: ['--disable-background-networking']
  })
  try {
    for (const op of [
      'config.set',
      'alerts.test',
      'alerts.ack',
      'alerts.mute',
      'alerts.unmute',
      'incident',
      'unsaved',
      'status',
      'fallback',
      'crossing',
      'historyCrossing',
      'split'
    ]) {
      const page = await browser.newPage({
        offline: true,
        viewport: { width: 320, height: 850 },
        colorScheme: op === 'fallback' ? 'dark' : 'light'
      })
      await page.setContent('<main></main>')
      for (const path of ['web/style.css', 'web/features/alerts.css']) await page.addStyleTag({ path })
      await page.addScriptTag({ content: bundle.outputFiles[0].text })
      await page.evaluate(async (op) => {
        window.writes = []
        let incident = 'first',
          current = 'OLD',
          split = false,
          release
        const state = { active: true, incidentRef: incident, mute: 0 }
        window.statusReads = 0
        window.messages = []
        const context = {
          privacy: false,
          now: 100,
          toast(message) {
            messages.push(message)
          }
        }
        window.fetch = async (url, options) => {
          const ok = (data) => Response.json({ version: 1, data })
          if (!options.body) return ok({ writable: true, token: 'local' })
          const { method, args } = JSON.parse(options.body.get('request'))
          if (method === 'config.get')
            return ok({
              revision: current,
              config: {
                channels: [{ kind: 'webhook', url: '********', enabled: true }],
                rules: [
                  {
                    id: 'a',
                    name: current,
                    enabled: true,
                    level: 'critical',
                    target: 'wan',
                    count: 1,
                    conditions: [{ metric: 'quality.wanDown', threshold: 1 }]
                  }
                ]
              }
            })
          if (op === 'unsaved' && method === 'alerts.status') {
            window.statusReads++
            return ok({ revision: current, active: 1, states: { a: state } })
          }
          if (method === 'alerts.status' && split) {
            const revision = current
            await new Promise((resolve) => {
              release = resolve
            })
            return ok({ revision, active: 1, states: { a: { active: true } } })
          }
          if (method === 'alerts.status' && op === 'crossing' && current === 'NEW') {
            op = 'status'
            return Response.json({ error: 'config_changed' })
          }
          if (method === 'alerts.status')
            return ok({
              revision: op === 'fallback' ? undefined : current,
              active: 1,
              states: { a: { active: true, incidentRef: incident, mute: op === 'alerts.unmute' ? 400 : 0 } }
            })
          if (method === 'alerts.history') {
            if (split) {
              split = false
              current = 'NEW'
              setTimeout(release, 10)
              return ok({
                revision: current,
                alerts: [{ message: 'NEW history', level: 'critical', at: 100, key: 'wan' }]
              })
            }
            if (op === 'historyCrossing' && current === 'NEW') {
              op = 'status'
              return Response.json({ error: 'config_changed' })
            }
            return ok({ revision: op === 'fallback' ? undefined : current, alerts: [] })
          }
          if (method === 'alerts.ack') {
            window.lastRef = args.incidentRef
            if (op === 'incident' && args.incidentRef !== incident) {
              writes.push([method, args.revision])
              return Response.json({ error: 'incident_changed' })
            }
          }
          writes.push([method, args.revision])
          if (args.revision !== current) return Response.json({ error: 'config_changed' })
          if (op === 'unsaved') {
            if (method === 'alerts.ack') state.ack = true
            if (method === 'alerts.mute') state.mute = args.seconds ? 3700 : 0
            return Response.json({ error: 'state_not_saved' })
          }
          return ok({ ok: true })
        }
        const host = app.featureHost(
          document.querySelector('main'),
          async (signal) => (window.api = await app.connect(signal)),
          console.error
        )
        await host.update(app.mount, context)
        window.advance = async () => {
          if (op === 'incident') {
            incident = 'second'
            return
          }
          if (op === 'split') {
            split = true
            return host.update(app.mount, context)
          }
          current = 'NEW'
          await api.config('alerts')
          if (['status', 'fallback', 'crossing', 'historyCrossing', 'split'].includes(op))
            await host.update(app.mount, context)
        }
      }, op)
      await page.waitForSelector('[data-action=ack]')
      await page.fill('[name=zone]', 'Asia/Shanghai')
      if (op === 'unsaved') {
        const expected = []
        for (const action of ['ack', 'mute', 'unmute', 'test']) {
          const button = page.locator('[data-action=' + action + ']').first()
          if (action === 'test') await button.evaluate((el) => (el.closest('details').open = true))
          await button.click()
          expected.push(['alerts.' + (action === 'unmute' ? 'mute' : action), 'OLD'])
          await page.waitForFunction((n) => messages.length >= n, expected.length, { timeout: 2000 })
          const message = await page.evaluate(() => messages.at(-1))
          assert.match(message, action === 'test' ? /已排队.*请勿重复/ : /已生效.*重启/)
          await page.waitForFunction((n) => statusReads === n + 1, expected.length, { timeout: 2000 })
          assert.deepEqual(await page.evaluate(() => writes), expected)
          assert.equal(await page.inputValue('[name=zone]'), 'Asia/Shanghai')
          if (action === 'ack') assert.match(await page.innerText('.al-status'), /已确认/)
          if (action === 'mute') await page.waitForSelector('[data-action=unmute]')
          if (action === 'unmute') await page.waitForSelector('[data-action=mute]')
        }
        assert.equal(await page.evaluate(() => lastRef), 'first')
        assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= 320))
        await page.close()
        continue
      }
      await page.evaluate(() => advance())
      if (op === 'incident') {
        await page.click('[data-action=ack]')
        assert.equal(await page.evaluate(() => window.lastRef), 'first')
        await page.waitForFunction(
          () => document.querySelector('[data-action=ack]')?.dataset.incidentRef === 'second',
          null,
          { timeout: 2500 }
        )
        assert.equal(await page.evaluate(() => writes.length), 1)
        assert.equal(await page.inputValue('[name=zone]'), 'Asia/Shanghai')
        await page.click('[data-action=ack]')
        assert.equal(await page.evaluate(() => window.lastRef), 'second')
        await page.close()
        continue
      }
      if (!['status', 'fallback', 'crossing', 'historyCrossing', 'split'].includes(op)) {
        await page.evaluate(
          (op) =>
            document
              .querySelector(op === 'config.set' ? '.al-save' : '[data-action=' + op.split('.')[1] + ']')
              .click(),
          op
        )
        await page.waitForFunction(() => writes.length)
        assert.deepEqual(await page.evaluate(() => writes), [
          [op === 'alerts.unmute' ? 'alerts.mute' : op, 'OLD']
        ])
      }
      await page.waitForSelector('[data-action=reload]', { timeout: 3000 })
      assert.doesNotMatch(await page.innerText('.al-log'), /NEW history/)
      assert.equal(await page.inputValue('[name=zone]'), 'Asia/Shanghai')
      assert.equal(
        await page.locator('.al-status [data-action=ack],.al-status [data-action=mute]').count(),
        0
      )
      assert.ok(await page.isDisabled('.al-save'))
      assert.ok(await page.isDisabled('[data-action=test]'))
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= 320))
      if (op === 'status' || op === 'fallback') {
        await page.addScriptTag({ path: require.resolve('axe-core/axe.min.js') })
        assert.deepEqual(
          await page.evaluate(async () =>
            (
              await axe.run(document.querySelector('.al-page'), {
                runOnly: { type: 'tag', values: ['wcag2a', 'wcag2aa', 'wcag21aa'] }
              })
            ).violations.map((v) => v.id)
          ),
          []
        )
      }
      await page.click('[data-action=reload]')
      await page.waitForSelector('[data-action=ack]')
      assert.match(await page.innerText('.al-status'), /NEW/)
      await page.click('[data-action=ack]')
      assert.deepEqual(await page.evaluate(() => writes.at(-1)), ['alerts.ack', 'NEW'])
      await page.close()
    }
  } finally {
    await browser.close()
  }
})
