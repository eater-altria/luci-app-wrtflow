import { createRequire } from 'node:module'
import { existsSync, readFileSync } from 'node:fs'
import { test } from 'node:test'
import assert from 'node:assert/strict'
const require = createRequire(import.meta.url)
const { chromium } = require('playwright-core')
const src = require('esbuild').buildSync({
  entryPoints: ['web/features/devices.js'],
  bundle: true,
  globalName: 'ui',
  write: false
}).outputFiles[0].text

test('devices shell integration', async (t) => {
  const browser = await chromium.launch({ channel: 'chrome', args: ['--disable-background-networking'] })
  try {
    const page = await browser.newPage({ offline: true, viewport: { width: 320, height: 780 } })
    await page.setContent('<main></main>')
    await page.addStyleTag({ path: 'web/features/devices.css' })
    await page.addScriptTag({ content: src })
    await page.evaluate(() => {
      const key = 'd:02:00:00:00:00:01'
      const device = {
        key,
        revision: 'fixture',
        members: [key, 'd:02:00:00:00:00:02'],
        name: 'phone',
        state: 'online',
        profile: { group: 'old', pinned: true },
        online: 0,
        continuous: 0
      }
      window.ctx = {
        target: 'devices',
        writable: true,
        refresh: (f) => (window.refresh = f),
        toast() {},
        write: async (_, args) => (window.saved = args),
        read: async () => ({ devices: [], device, series: [], periods: { selected: {} } })
      }
      window.device = device
      window.mount = async () => {
        window.dispose?.()
        window.dispose = ui.mount(document.querySelector('main'), ctx)
        await refresh()
      }
    })
    await t.test('empty without shell callback', async () => {
      await page.evaluate(() => mount())
      assert.match(await page.locator('.dv-content').innerText(), /尚未发现设备/)
    })
    await t.test('sync merged raw keys, search and pins', async () => {
      await page.evaluate(async () => {
        ctx.read = async () => ({ devices: [device], device, series: [], periods: { selected: {} } })
        ctx.updateDevices = (data) => (window.mapping = data)
        await mount()
      })
      await page.fill('[name=query]', 'phone')
      const result = await page.evaluate(() => mapping)
      assert.deepEqual(result.visible, result.pinned)
      assert.equal(result.visible.length, 2)
      assert.equal(result.names[result.visible[1]], 'phone')
      await page.fill('[name=query]', 'absent')
      assert.deepEqual(await page.evaluate(() => mapping.visible), [])
    })
    await t.test('refresh does not overwrite draft or persist stale fields', async () => {
      await page.evaluate(async () => {
        ctx.target = device.key
        await mount()
      })
      await page.click('.dv-edit summary')
      await page.fill('[name=note]', 'draft')
      await page.evaluate(async () => {
        device.profile.group = 'new'
        await refresh()
      })
      assert.equal(await page.inputValue('[name=note]'), 'draft')
      await page.click('form button')
      assert.deepEqual(await page.evaluate(() => saved.profile), { note: 'draft' })
      assert.equal(await page.inputValue('[name=group]'), 'new')
    })
    await t.test('directional sample peaks and merged frame fallback', async () => {
      await page.evaluate(async () => {
        const selected = {
          down: 510,
          up: 305,
          seconds: 10,
          peak: 81.5,
          peakAt: 120,
          measuredDown: { rate: 100, at: 120 },
          frameDown: { rate: 51, seconds: 10, at: 120 },
          frameUp: { rate: 30.5, seconds: 10, at: 120 }
        }
        window.peakDevice = { ...device, members: [device.key] }
        ctx.read = async () => ({ device: peakDevice, series: [], periods: { selected } })
        ctx.target = device.key
        await mount()
      })
      const text = () => page.locator('.dv-content').innerText()
      assert.match(await text(), /下载实测峰值\s*100 B\/s/)
      assert.match(await text(), /上传最高帧均速\s*31 B\/s/)
      await page.evaluate(async () => {
        peakDevice.members.push('d:02:00:00:00:00:02')
        await refresh()
      })
      assert.doesNotMatch(await text(), /实测峰值/)
      assert.match(await text(), /下载最高帧均速\s*51 B\/s/)
    })
    const relatedFixture = async () =>
      page.evaluate(async () => {
        const d = {
          ...device,
          group: 'home',
          profile: { ...device.profile, note: 'PRIVATE_NOTE' },
          addresses: [{ key: device.key, ip: '192.168.50.2', at: 105 }]
        }
        const key = 's:tcp:443:443:192.168.50.2'
        window.requests = []
        Object.assign(ctx, {
          privacy: false,
          from: 100,
          to: 110,
          target: d.key,
          writable: true,
          read: async (m, a) => {
            if (m === 'devices.detail')
              return { device: d, periods: { selected: {} }, series: [], serviceEvidence: { [key]: 105 } }
            if (m === 'alerts.history') {
              requests.push(a.key)
              const x = {
                id: 'a',
                kind: 'open',
                at: 105,
                key: a.key,
                message: a.key === 'g:home' ? 'GROUP_ALERT' : 'PRIVATE_ALERT'
              }
              return { alerts: [x, x] }
            }
            return {
              services: [
                {
                  key,
                  name: 'PRIVATE_HTTPS',
                  ip: '192.168.50.2',
                  proto: 'tcp',
                  port: 443,
                  seconds: 0,
                  down: 777,
                  up: 0,
                  hairpinSeconds: 5,
                  hairpinDown: 6,
                  hairpinUp: 4
                },
                {
                  key: 's:tcp:80:80:192.168.50.2',
                  ip: '192.168.50.2',
                  name: 'STALE_HTTP',
                  seconds: 5,
                  down: 1,
                  up: 0
                }
              ]
            }
          }
        })
        await mount()
      })
    await t.test('service evidence separates WAN and hairpin', async () => {
      await relatedFixture()
      const text = await page.locator('.dv-related').textContent()
      assert.match(text, /PRIVATE_HTTPS/)
      assert.match(text, /回流.*10 B/)
      assert.doesNotMatch(text, /777 B|STALE_HTTP/)
    })
    await t.test('current group alert is distinct and deduplicated', async () => {
      await relatedFixture()
      assert.ok(await page.evaluate(() => requests.includes('g:home')))
      const text = await page.locator('.dv-related').textContent()
      assert.match(text, /当前分组/)
      assert.equal(text.split('GROUP_ALERT').length, 2)
      assert.equal(text.split('PRIVATE_ALERT').length, 3)
    })
    await t.test('privacy revocation clears sensitive state before IO and blocks submission', async () => {
      await relatedFixture()
      const state = await page.evaluate(async () => {
        let writes = 0
        ctx.write = async () => writes++
        const f = document.querySelector('.dv-edit form')
        f.elements.note.value = 'draft'
        ctx.privacy = true
        f.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }))
        ctx.read = () => new Promise(() => {})
        refresh()
        const root = document.querySelector('main')
        const pending = root.innerHTML
        dispose()
        return {
          writes,
          leaked: /PRIVATE_|draft|192.168.50.2|dv-edit.*<form/.test(pending),
          disposed: root.innerHTML
        }
      })
      assert.deepEqual(state, { writes: 0, leaked: false, disposed: '' })
    })
    await t.test('switching privacy while a related request is pending discards its response', async () => {
      await relatedFixture()
      const result = await page.evaluate(async () => {
        let release
        const wait = new Promise((resolve) => (release = resolve))
        const original = ctx.read
        ctx.read = async (m, a) => {
          if (m === 'traffic.services') await wait
          return original(m, a)
        }
        const stale = refresh()
        await new Promise((resolve) => setTimeout(resolve, 0))
        ctx.privacy = true
        await refresh()
        release()
        await stale
        const hidden = document.querySelector('main').innerHTML
        ctx.privacy = false
        ctx.writable = false
        await refresh()
        const readOnly = !document.querySelector('form')
        dispose()
        return { sensitive: /PRIVATE_|192.168.50.2|GROUP_ALERT|<form/.test(hidden), readOnly }
      })
      assert.deepEqual(result, { sensitive: false, readOnly: true })
    })
    await t.test('paused custom range invalidates exactly once per successful write', async () => {
      const calls = await page.evaluate(async () => {
        window.confirm = () => true
        const keys = device.members
        const devices = keys.map((key) => ({ ...device, key, members: [key] }))
        const calls = []
        Object.assign(ctx, {
          target: 'devices',
          writable: true,
          privacy: false,
          paused: true,
          from: 100,
          to: 105,
          read: async () => ({ devices }),
          write: async (m) => calls.push(m),
          invalidateHistory: () => calls.push([ctx.from, ctx.to, ctx.paused])
        })
        await mount()
        document.querySelector('[data-manage]')?.click()
        for (const action of ['merge', 'split', 'pinned', 'restore']) {
          if (action === 'restore')
            ctx.write = async () => {
              throw Error()
            }
          document.querySelector('[name=action]').value = action
          document.querySelectorAll('[data-key]').forEach((x) => x.click())
          document.querySelector('[data-apply]').click()
          await new Promise((resolve) => setTimeout(resolve, 0))
        }
        delete ctx.invalidateHistory
        return calls
      })
      assert.deepEqual(calls, [
        'devices.merge',
        [100, 105, true],
        'devices.split',
        [100, 105, true],
        'devices.update',
        [100, 105, true]
      ])
    })
    await t.test('trusted current duration and missing telemetry', async () => {
      await page.evaluate(async () => {
        window.current = { down: 390, up: 0, seconds: 5, rateSeconds: 4.875 }
        ctx.target = device.key
        ctx.read = async () => ({ device, series: [null, 1], periods: { selected: {}, current } })
        await mount()
      })
      const speed = () => page.locator('.dv-line').filter({ hasText: '当前' }).first().innerText()
      assert.match(await speed(), /80 B\/s/)
      await page.evaluate(async () => {
        delete current.rateSeconds
        await refresh()
      })
      assert.match(await speed(), /—/)
    })
    await t.test('compact list and paging preserve full filter and row identity', async () => {
      await page.evaluate(async () => {
        const devices = Array.from({ length: 50 }, (_, i) => {
          const key = 'd:02:00:00:00:00:' + i.toString(16).padStart(2, '0')
          return { ...device, key, members: [key], name: 'phone' + i }
        })
        ctx.target = 'devices'
        ctx.read = async () => ({ devices })
        ctx.go = (_, k) => (window.opened = k)
        await mount()
      })
      assert.equal(await page.locator('.dv-row:visible').count(), 0)
      await page.fill('[name=query]', 'phone')
      assert.equal(await page.evaluate(() => mapping.visible.length), 50)
      await page.click('[data-manage]')
      const count = await page.locator('.dv-row:visible').count()
      assert.ok(count > 0 && count <= 8)
      await page.locator('[data-key]').first().check()
      await page.click('[data-next]')
      await page.evaluate(() => refresh())
      await page.locator('[data-open]').first().click()
      assert.equal(
        await page.evaluate(() => opened),
        'd:02:00:00:00:00:' + count.toString(16).padStart(2, '0')
      )
      await page.click('[data-prev]')
      assert.ok(await page.locator('[data-key]').first().isChecked())
    })
    await t.test('editor refreshes history and service queries use dashboard bounds', async () => {
      const result = await page.evaluate(async () => {
        const calls = []
        Object.assign(ctx, {
          target: device.key,
          from: 103,
          to: 108,
          data: { from: 100, to: 105 },
          write: async (m) => calls.push(m),
          invalidateHistory: () => calls.push('invalidate'),
          read: async (m, a) => {
            if (m === 'devices.detail' || m === 'traffic.services') calls.push([m, a.from, a.to])
            return { device, series: [], periods: { selected: {} } }
          }
        })
        await mount()
        const f = document.querySelector('.dv-edit form')
        f.elements.note.value = 'note'
        f.requestSubmit()
        await new Promise((resolve) => setTimeout(resolve, 0))
        delete ctx.invalidateHistory
        delete ctx.data
        return calls
      })
      assert.deepEqual(
        result.filter((x) => typeof x === 'string'),
        ['devices.update', 'invalidate']
      )
      for (const method of ['devices.detail', 'traffic.services']) {
        const reads = result.filter((x) => x[0] === method)
        assert.ok(reads.length >= 2)
        for (const read of reads) assert.deepEqual(read, [method, 100, 105])
      }
    })
    await t.test('compact list and detail fit both themes with accessible controls', async () => {
      await page.addStyleTag({ path: 'web/style.css' })
      await page.evaluate(() => document.querySelector('main').classList.add('container'))
      await page.addScriptTag({ path: require.resolve('axe-core/axe.min.js') })
      for (const colorScheme of ['light', 'dark']) {
        await page.emulateMedia({ colorScheme })
        for (const width of [320, 1024]) {
          await page.setViewportSize({ width, height: 780 })
          for (const detail of [false, true]) {
            await page.evaluate(async (detail) => {
              const d = { ...device, profile: { ...device.profile, note: '长'.repeat(160) } }
              const v = { seconds: 5, down: 123456789, up: 100, rateSeconds: 4.875 }
              const periods = Object.fromEntries(
                ['current', 'today', 'week', 'month', 'history', 'selected'].map((k) => [k, v])
              )
              ctx.target = detail ? d.key : 'devices'
              ctx.read = async () => ({ devices: [d], device: d, periods, series: [1, null, 3] })
              await mount()
            }, detail)
            if (!detail) {
              assert.ok((await page.locator('.dv-panel').boundingBox()).height <= 150)
              await page.click('[data-manage]')
            } else {
              assert.ok((await page.locator('.dv-bars').boundingBox()).y < 550)
            }
            await page.evaluate(() => document.querySelectorAll('details').forEach((x) => (x.open = true)))
            const checks = await page.evaluate(async () => {
              const root = document.querySelector('.dv-panel')
              const small = [...root.querySelectorAll('input,button,summary,select')]
                .filter((x) => x.getClientRects().length && (x.offsetWidth < 44 || x.offsetHeight < 44))
                .map((x) => x.outerHTML.slice(0, 90))
              const audit = await axe.run(root, {
                runOnly: { type: 'tag', values: ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa'] }
              })
              return {
                small,
                overflow:
                  root.scrollWidth > root.clientWidth || root.getBoundingClientRect().right > innerWidth,
                violations: audit.violations.map((v) => [
                  v.id,
                  v.nodes[0].target,
                  v.nodes[0].failureSummary
                ])
              }
            })
            assert.deepEqual(checks, { small: [], overflow: false, violations: [] })
          }
        }
      }
    })
    await t.test('UTF-8 byte limits identify invalid fields before editor and batch writes', async () => {
      await page.evaluate(async () => {
        window.messages = []
        window.writes = []
        Object.assign(ctx, {
          target: device.key,
          writable: true,
          privacy: false,
          toast: (m) => messages.push(m),
          write: async (m, a) => writes.push(a),
          read: async () => ({ devices: [device], device, series: [], periods: { selected: {} } })
        })
        await mount()
      })
      await page.click('.dv-edit summary')
      for (const [field, value, message] of [
        ['name', '甲'.repeat(22), /名称.*64.*字节/],
        ['group', '甲'.repeat(11), /分组.*32.*字节/],
        ['note', '甲'.repeat(54), /备注.*160.*字节/],
        ['tags', '甲'.repeat(9), /标签.*24.*字节/],
        ['tags', 'a,b,c,d,e,f,g,h,i', /标签.*8/]
      ]) {
        const input = page.locator('.dv-edit [name=' + field + ']')
        const old = await input.inputValue()
        await input.fill(value)
        await page.click('form button')
        assert.equal(await page.evaluate(() => writes.length), 0)
        assert.match(await page.evaluate(() => messages.at(-1)), message)
        assert.ok(await input.evaluate((el) => el === document.activeElement))
        await input.fill(old)
      }
      await page.fill('[name=name]', '甲'.repeat(21) + '&')
      await page.click('form button')
      assert.equal(await page.evaluate(() => writes[0].profile.name), '甲'.repeat(21) + '&')
      await page.evaluate(async () => {
        ctx.target = 'devices'
        await mount()
      })
      await page.click('[data-manage]')
      await page.check('[data-key]')
      await page.click('.dv-management summary')
      for (const [action, message] of [
        ['group', /分组.*32.*字节/],
        ['tags', /标签.*24.*字节/]
      ]) {
        await page.selectOption('[name=action]', action)
        await page.fill('[name=value]', '甲'.repeat(11))
        await page.click('[data-apply]')
        assert.equal(await page.evaluate(() => writes.length), 1)
        assert.match(await page.evaluate(() => messages.at(-1)), message)
      }
    })
    await t.test('polling preserves keyboard focus and disclosure state without scrolling', async () => {
      await page.setViewportSize({ width: 320, height: 660 })
      await relatedFixture()
      for (const title of ['档案资料', '在线时间线', 'IP 历史', '当前连接', '关联告警', '所选时段服务']) {
        const summary = page.locator('summary').filter({ hasText: title })
        await summary.focus()
        await page.keyboard.press('Enter')
        const top = await page.evaluate(() => window.scrollY)
        await page.evaluate(() => refresh())
        assert.equal(await page.evaluate(() => document.activeElement.textContent), title)
        assert.equal(await summary.evaluate((el) => el.parentElement.open), true)
        assert.equal(await page.evaluate(() => window.scrollY), top)
        await page.keyboard.press('Space')
      }
    })
    await t.test('merged chart supports keyboard, touch, missing bins and a short last bin', async () => {
      const touch = await browser.newPage({
        offline: true,
        hasTouch: true,
        isMobile: true,
        timezoneId: 'UTC',
        viewport: { width: 320, height: 760 }
      })
      try {
        await touch.setContent(
          '<meta name="viewport" content="width=device-width,initial-scale=1"><main class="container"></main>'
        )
        for (const path of ['web/style.css', 'web/features/devices.css']) await touch.addStyleTag({ path })
        await touch.addScriptTag({ content: src })
        await touch.evaluate(
          (d) => {
            const series = (window.curveValues = Array(49).fill(20))
            series[0] = 0
            series[1] = null
            series[48] = 77
            ui.mount(document.querySelector('main'), {
              target: d.key,
              from: 100,
              to: 197,
              refresh: (f) => {
                window.poll = f
              },
              read: async () => ({ device: d, series, periods: { selected: {} } })
            })
          },
          await page.evaluate(() => device)
        )
        const slider = touch.getByRole('slider')
        assert.equal(await slider.count(), 1)
        const output = touch.locator('figure output')
        await slider.press('Home')
        assert.match(await output.innerText(), /00:01:40.*00:01:42.*0 B\/s/s)
        await slider.press('ArrowRight')
        assert.match(await output.innerText(), /00:01:42.*00:01:44.*无采样/s)
        assert.match(await slider.getAttribute('aria-valuetext'), /无采样/)
        await touch.evaluate(() => poll())
        assert.ok(await slider.evaluate((el) => document.activeElement === el && el.value === '1'))
        await slider.press('End')
        assert.match(await output.innerText(), /00:03:16.*00:03:17.*77 B\/s/s)
        await touch.locator('.dv-bars').tap()
        assert.equal(await slider.inputValue(), '24')
        await slider.press('Home')
        const box = await slider.boundingBox()
        await touch.touchscreen.tap(box.x + box.width / 2, box.y + box.height / 2)
        assert.equal(await slider.inputValue(), '24')
        assert.match(await output.innerText(), /20 B\/s/)
        assert.equal(await touch.evaluate(() => document.documentElement.scrollWidth), 320)
        await touch.evaluate(async () => {
          curveValues.fill(null)
          await poll()
        })
        assert.equal(await slider.count(), 0)
        assert.match(await touch.innerText('.dv-content'), /无合并速率数据/)
      } finally {
        await touch.close()
      }
    })
    const shell = process.env.WRTFLOW_WEB || 'web'
    if (existsSync(shell + '/host.js')) {
      await t.test('host lifecycle and application device mapping', async () => {
        const app = readFileSync(shell + '/app.js', 'utf8')
        const context = app.match(/function ctx\(\) \{[\s\S]*?\n\}/)?.[0]
        assert.ok(context)
        const host = require('esbuild').buildSync({
          entryPoints: [shell + '/host.js'],
          bundle: true,
          globalName: 'hostUI',
          write: false
        }).outputFiles[0].text
        await page.addScriptTag({ content: host })
        await page.addScriptTag({
          content: `(()=>{
          const s={page:{},view:'devices',target:'devices'}, currentTime=()=>100,datesFor=()=>[1,100],zone='UTC',data={}
          const revision=7, historyCurrent=(v)=>v===revision
          function render(){window.synced={names:[...s.names],visible:s.visible&&[...s.visible],pinned:[...s.pinned.keys()]}}
          ${context}
          window.shellContext=ctx
        })()`
        })
        await page.evaluate(async () => {
          dispose()
          window.host = hostUI.featureHost(
            document.querySelector('main'),
            async () => ({ read: async () => ({ devices: [device] }) }),
            (err) => {
              throw err
            }
          )
          const context = shellContext()
          if (context.historyRevision !== 7 || !context.historyCurrent(7) || context.historyCurrent(6))
            throw Error('stale history revision')
          await host.update(ui.mount, context)
          await host.update(ui.mount, shellContext())
        })
        await page.fill('[name=query]', 'phone')
        const model = await page.evaluate(() => synced)
        assert.deepEqual(model.visible, model.pinned)
        assert.equal(model.names.length, 2)
        await page.evaluate(() => host.dispose())
        assert.equal(await page.locator('.dv-panel').count(), 0)
      })
    }
  } finally {
    await browser.close()
  }
})
