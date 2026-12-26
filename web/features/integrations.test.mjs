import test from 'node:test'
import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
const require = createRequire(import.meta.url)
const { chromium } = require('playwright-core')
const { buildSync } = require('esbuild')
const bundle = buildSync({
  entryPoints: ['web/features/integrations.js'],
  bundle: true,
  write: false,
  globalName: 'feature'
}).outputFiles[0].text
async function fixture(t, colorScheme = 'light') {
  const browser = await chromium.launch({
    channel: process.env.CHROME_CHANNEL || 'chrome',
    args: ['--disable-background-networking']
  })
  t.after(() => browser.close())
  const page = await browser.newPage({ offline: true, viewport: { width: 320, height: 820 }, colorScheme })
  await page.setContent('<main><h1>集成</h1><div id="root"></div></main>')
  for (const path of ['web/style.css', 'web/features/integrations.css']) await page.addStyleTag({ path })
  await page.addScriptTag({ content: bundle })
  await page.evaluate(async () => {
    window.server = 'A'
    window.saved = []
    window.writes = []
    window.local = ''
    window.controller = new AbortController()
    window.ctx = {
      signal: controller.signal,
      writable: true,
      privacy: false,
      refresh: (f) => (window.refresh = f),
      toast: () => {},
      revision: () => local,
      config: async () => {
        window.local = server
        return { mqtt: { enabled: true, cleanup: true, id: 'box' + server, url: '********' } }
      },
      read: async () => ({
        revision: server,
        cleaned: true,
        cleanupPartial: true,
        reviewRef: server.toLowerCase().repeat(32),
        ...window.extra
      }),
      save: async (_, c) => {
        saved.push(c)
        if (local !== server) throw Error('config_changed')
        return c
      },
      write: async (_, q) => {
        writes.push(q)
        if (local !== server) throw Error('config_changed')
      }
    }
    await feature.mount(document.querySelector('#root'), ctx)
  })
  return page
}
test('stale masked MQTT editor cannot submit after a different session changes broker', async (t) => {
  const page = await fixture(t)
  await page.evaluate(async () => {
    window.server = 'B'
    await refresh()
    document.querySelector('form').requestSubmit()
  })
  assert.equal(await page.evaluate(() => saved.length), 0)
  assert.equal(await page.locator('button[type=submit]').isDisabled(), true)
  assert.equal(await page.locator('[name=id]').inputValue(), 'boxA')
  await page.getByRole('button', { name: '重新加载设置' }).click()
  await page.waitForFunction(() => document.querySelector('[name=id]')?.value === 'boxB')
  assert.equal(await page.locator('button[type=submit]').isEnabled(), true)
})
test('stale summary cannot confirm another broker', async (t) => {
  const page = await fixture(t, 'dark')
  await page.evaluate(async () => {
    window.server = 'B'
    await refresh()
  })
  assert.equal(await page.getByText('我已核查并处理历史主题').count(), 0)
})

test('write conflicts lock the draft until explicit reload, including a late server switch', async (t) => {
  const page = await fixture(t)
  for (const action of ['[type=submit]', '[role=status] button']) {
    await page.evaluate(() => {
      window.server = server === 'A' ? 'B' : 'A'
    })
    await page.click(action)
    await page.getByRole('button', { name: '重新加载设置' }).waitFor()
    assert.ok(await page.isDisabled('[type=submit]'))
    await page.evaluate(() => refresh())
    assert.ok(await page.isDisabled('[type=submit]'))
    await page.getByRole('button', { name: '重新加载设置' }).click()
    await page.waitForFunction(() => !document.querySelector('[type=submit]').disabled)
  }
  assert.deepEqual(await page.evaluate(() => [saved.length, writes.length]), [1, 1])
  await page.evaluate(async () => {
    window.extra = { revision: undefined }
    await refresh()
  })
  assert.ok(await page.isDisabled('[type=submit]'))
})
test('review identity, offline archive recovery and privacy at 320px', async (t) => {
  const page = await fixture(t)
  await page.addScriptTag({ path: require.resolve('axe-core') })
  const review = page.getByText('我已核查并处理历史主题')
  const id = page.locator('[name=id]')
  await id.fill('changed')
  await page.evaluate(() => refresh())
  assert.equal(await id.inputValue(), 'changed')
  await review.click()
  await page.click('[type=submit]')
  assert.deepEqual(await page.evaluate(() => [saved.length, writes.length]), [0, 0])
  await page.evaluate(async () => {
    window.extra = { archived: 16, archiveLimit: 16, archiveBlocked: true, cleaned: false }
    await refresh()
  })
  assert.match(await page.innerText('[role=status]'), /归档已满/)
  assert.equal(await review.count(), 0)
  await page.uncheck('[name=mqtt]')
  await id.fill('boxA')
  await page.evaluate(() => {
    window.extra = {
      archived: 16,
      archiveLimit: 16,
      scopeKnown: true,
      scopeTopics: 0,
      offlineReview: true,
      cleaned: false
    }
  })
  await page.click('[type=submit]')
  await review.waitFor()
  assert.match(await page.innerText('[role=status]'), /设备 ID「boxA」/)
  for (const colorScheme of ['light', 'dark']) {
    await page.emulateMedia({ colorScheme })
    const box = await review.boundingBox()
    assert.ok(box.width >= 44 && box.height >= 44)
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), 320)
    assert.deepEqual(
      await page.evaluate(async () =>
        (
          await axe.run(document.querySelector('#root'), {
            runOnly: ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa']
          })
        ).violations.map((v) => [v.id, v.nodes.map((n) => [n.target, n.failureSummary])])
      ),
      []
    )
  }
  await review.click()
  assert.deepEqual(await page.evaluate(() => writes), [{ ref: 'a'.repeat(32), confirm: 'verified' }])
  await page.evaluate(async () => {
    ctx.privacy = true
    await refresh()
  })
  assert.doesNotMatch(await page.innerText('#root'), /boxA/)
  assert.equal(await id.count(), 0)
  await page.evaluate(async () => {
    ctx.privacy = false
    ctx.writable = false
    await refresh()
  })
  assert.equal(await review.count(), 0)
})

for (const scheme of ['light', 'dark']) {
  test('Nikki separates confirmed rows from unknown totals in ' + scheme, async (t) => {
    const page = await fixture(t, scheme)
    await page.evaluate(async () => {
      controller.abort()
      ctx.signal = new AbortController().signal
      ctx.privacy = true
      ctx.config = async () => ({ nikki: { enabled: true } })
      window.extra = {
        nikki: { unknown: true, partial: true, issue: 'invalid', active: 0, rows: [] }
      }
      await feature.mount(document.querySelector('#root'), ctx)
    })
    const status = page.locator('.wi-line').filter({ hasText: '活跃连接' })
    assert.equal(await status.count(), 1)
    assert.match(await status.innerText(), /未知/)
    assert.doesNotMatch(await page.locator('main').innerText(), /当前没有活跃连接/)
    await page.evaluate(async () => {
      extra.nikki.active = 1
      extra.nikki.rows = [{ kind: 'node', name: 'sensitive-example', active: 1, down: 9, up: 3 }]
      await refresh()
    })
    assert.match(await status.innerText(), /未知/)
    assert.match(await page.locator('main').innerText(), /已确认的连接\s*1/)
    assert.doesNotMatch(await page.locator('main').innerHTML(), /sensitive-example/)
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
    await page.evaluate(async () => {
      extra.nikki = { active: 0, rows: [] }
      await refresh()
    })
    assert.match(await page.locator('main').innerText(), /当前没有活跃连接/)
  })
}
