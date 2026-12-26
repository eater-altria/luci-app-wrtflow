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
          const s={page:1,view:'devices',target:'devices'}, currentTime=()=>100,datesFor=()=>[1,100],zone='UTC',data={}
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
          await host.update(ui.mount, shellContext())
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
