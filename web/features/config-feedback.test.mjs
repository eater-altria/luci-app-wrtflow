import test from 'node:test'
import assert from 'node:assert/strict'
import { chromium } from 'playwright-core'
import { buildSync } from 'esbuild'

const pages = ['diagnostics', 'services', 'alerts', 'quality', 'integrations']
const bundle = buildSync({
  stdin: {
    resolveDir: process.cwd(),
    contents:
      "export {connect} from './web/api.js';" +
      pages.map((name) => 'export {mount as ' + name + "} from './web/features/" + name + ".js'").join('\n')
  },
  bundle: true,
  globalName: 'features',
  write: false
}).outputFiles[0].text

test('management editors reconcile applied settings without replaying a write', async (t) => {
  const browser = await chromium.launch({
    channel: process.env.CHROME_CHANNEL || 'chrome',
    args: ['--disable-background-networking']
  })
  t.after(() => browser.close())
  const page = await browser.newPage({ offline: true, viewport: { width: 320, height: 800 } })
  await page.setContent('<main></main>')
  for (const path of ['web/style.css', ...pages.map((n) => 'web/features/' + n + '.css')])
    await page.addStyleTag({ path })
  await page.addScriptTag({ content: bundle })
  for (const name of pages)
    await t.test(name, async () => {
      for (const mode of ['updated', 'failed', 'stale', 'timeout']) {
        await page.emulateMedia({ colorScheme: mode === 'updated' ? 'light' : 'dark' })
        const result = await page.evaluate(
          async ({ name, mode }) => {
            const root = document.querySelector('main')
            const controller = new AbortController()
            let revision = 'old',
              reads = 0
            const writes = [],
              messages = []
            const reply = (data) => Response.json({ version: 1, data })
            window.fetch = async (_, options) => {
              if (!options.body) return reply({ writable: true, token: 'fixture' })
              const { method, args } = JSON.parse(options.body.get('request'))
              if (method === 'config.set') {
                writes.push(args.revision)
                if (writes.length > 1) return Response.json({ error: 'config_changed' })
                if (mode === 'timeout') throw new DOMException('timeout', 'AbortError')
                revision = 'new'
                return Response.json({ error: 'config_sync_uncertain' })
              }
              if (method === 'config.get') {
                if (writes.length) {
                  reads++
                  if (mode === 'failed') return Response.json({ error: 'timeout' })
                }
                const config = {
                  revision: writes.length ? 1 : 0,
                  interval: 60,
                  targets: [],
                  mqtt: { url: '********', id: 'box' + revision },
                  lans: ['lan' + revision]
                }
                return reply({ revision: mode === 'stale' ? 'old' : revision, config })
              }
              return reply({
                revision,
                states: {},
                alerts: [],
                days: [],
                probes: [],
                changes: [],
                issues: [],
                speeds: [],
                services: []
              })
            }
            const ctx = {
              ...(await features.connect(controller.signal)),
              signal: controller.signal,
              toast: (m) => messages.push(m),
              refresh() {},
              from: 0,
              to: 300
            }
            await features[name](root, ctx)
            const tick = () => new Promise((resolve) => setTimeout(resolve, 0))
            await tick()
            const form = root.querySelector('form')
            if (form.closest('details')) form.closest('details').open = true
            const secret = form.querySelector('[name=mqttURL]')
            if (secret) secret.value = 'mqtts://private.invalid:443'
            if (name === 'diagnostics') form.elements.lans.value = 'lan2'
            // Await the actual async submit handler (alerts delegates to its panel).
            async function submit(form) {
              let owner = form
              while (!owner.onsubmit) owner = owner.parentElement
              const handler = owner.onsubmit
              let saving
              owner.onsubmit = (e) => {
                saving = handler.call(owner, e)
              }
              form.requestSubmit()
              owner.onsubmit = handler
              await saving
              await tick()
            }
            await submit(form)
            const button = root.querySelector('[type=submit]')
            const out = {
              reads,
              writes: [...writes],
              messages: [...messages],
              text: root.innerText.includes('重启后'),
              locked: button
                ? button.matches(':disabled') || button.closest('form').inert
                : !!root.querySelector('[data-action=reload]'),
              overflow: document.documentElement.scrollWidth > 320,
              secret: root.querySelector('[name=mqttURL]')?.value,
              lan: root.querySelector('[name=lans]')?.value
            }
            if (mode === 'updated' && !out.locked) {
              await submit(button.form)
              out.manualWrites = writes
            }
            controller.abort()
            return out
          },
          { name, mode }
        )
        assert.deepEqual(result.writes, ['old'], JSON.stringify(result))
        assert.equal(result.reads, mode === 'timeout' ? 0 : 1, JSON.stringify(result))
        if (mode === 'timeout') continue
        assert.equal(result.text, true, JSON.stringify(result))
        assert.doesNotMatch(result.messages.join(''), /保存失败|未能保存|private.invalid/)
        assert.equal(result.locked, mode !== 'updated', JSON.stringify(result))
        assert.equal(result.overflow, false)
        if (mode === 'updated') assert.deepEqual(result.manualWrites, ['old', 'new'])
        if (name === 'integrations') assert.notEqual(result.secret, 'mqtts://private.invalid:443')
        if (mode === 'updated' && name === 'integrations') assert.equal(result.secret, '********')
        if (mode === 'updated' && name === 'diagnostics') assert.equal(result.lan, 'lannew')
      }
    })
})
