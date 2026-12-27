import assert from 'node:assert/strict'
import { copyFile, mkdir, readFile, readdir, writeFile } from 'node:fs/promises'
import { join } from 'node:path'
import { chromium } from 'playwright-core'
import { livePreview, buildFixture } from '../tools/preview-live.mjs'
import { views } from '../web/views.js'

const bin = buildFixture()
const browser = await chromium.launch({
  channel: process.env.CHROME_CHANNEL || 'chrome',
  args: ['--disable-background-networking']
})
const errors = []
const marks = []
const pass = (label) => {
  marks.push(label)
  console.log('PASS', label)
}
const root = '.work/platform'
await mkdir(root, { recursive: true })
const member = 'd:02:20:26:00:00:01',
  owner = 'd:02:20:26:00:00:00'
const mainData = (r) => r.url().includes('/data?')
const method = (m) => (r) => {
  if (!/\/(manage|api)$/.test(r.url())) return false
  return JSON.parse(new URLSearchParams(r.request().postData()).get('request'))?.method === m
}
const settle = (p) =>
  p.waitForFunction(
    () =>
      document.querySelector('#skeleton').hidden &&
      document.querySelector('#dashboard').getAttribute('aria-busy') !== 'true'
  )
const idle = (p) =>
  p.evaluate(() => new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r))))
const waitText = (p, selector, text) =>
  p.waitForFunction(([s, t]) => document.querySelector(s)?.innerText.includes(t), [selector, text])
async function exported(p, kind) {
  await p.click('[data-action=export]')
  const [file] = await Promise.all([p.waitForEvent('download'), p.click('[data-save=' + kind + ']')])
  return readFile(await file.path(), 'utf8')
}
async function privacy(p) {
  await p.click('.sidebar [data-action=preferences]')
  await p.click('[data-option=privacy]')
  await p.click('#preferences .primary')
}
async function scenario(count, write, fn) {
  const server = await livePreview({ count, writable: write, bin })
  const ctx = await browser.newContext({
    timezoneId: 'UTC',
    locale: 'zh-CN',
    reducedMotion: 'reduce',
    viewport: { width: 1440, height: 990 }
  })
  ctx.setDefaultTimeout(11000)
  const page = async (view) => {
    const p = await ctx.newPage()
    p.on('pageerror', (e) => errors.push(e.message))
    p.on('request', (r) => {
      if (!r.url().startsWith(server.base + '/') && !r.url().startsWith('blob:'))
        errors.push('unexpected external request')
    })
    p.on('dialog', (d) => d.accept())
    if (view) {
      await p.goto(server.base + '/#' + view)
      await settle(p)
    }
    return p
  }
  try {
    await fn(server, page)
  } catch (e) {
    for (const [n, p] of ctx.pages().entries())
      if (!p.isClosed()) {
        await p.screenshot({ path: root + '/action-error-' + n + '.png' }).catch(() => {})
        console.error(p.url(), (await p.locator('body').innerText()).slice(-420))
      }
    throw e
  } finally {
    await ctx.close()
    await server.stop()
  }
}

async function shortcuts(server, page) {
  const p = await page()
  const links = p.locator('#links button')
  const keys = () => links.evaluateAll((buttons) => buttons.map((b) => b.dataset.target))
  const routes = [...views.map(([view]) => view), 'interfaces/i:ppp-demo', 'devices/' + owner]
  let expected
  for (const route of routes) {
    await p.goto('about:blank')
    for (const reload of [false, true]) {
      if (reload) await p.reload()
      else await p.goto(server.base + '/#' + route)
      await settle(p)
      await links.first().waitFor({ state: 'visible', timeout: 4000 })
      expected ??= await keys()
      assert.ok(expected.includes('i:ppp-demo'))
      assert.deepEqual(await keys(), expected, route + (reload ? ' reload' : ' direct'))
    }
  }
  await p.goto('about:blank')
  let reads = 0
  p.on('request', (r) => {
    if (mainData(r)) reads++
  })
  await p.goto(server.base + '/#quality')
  await links.first().waitFor()
  const label = await links.first().innerText()
  await privacy(p)
  assert.doesNotMatch(await links.first().innerText(), new RegExp(label))
  await p.click('#navigation [data-view=services]')
  await settle(p)
  await privacy(p)
  assert.equal(await links.first().innerText(), label)
  assert.equal(reads, 1)
  await links.first().click()
  await p.waitForSelector('#dashboard[aria-busy=false]')
  assert.equal(new URL(p.url()).hash, '#interfaces/' + expected[0])
  await p.close()
  pass('interface shortcuts on direct entry, reload, private display and navigation')
}

async function devices(server, page) {
  const p = await page()
  const [first] = await Promise.all([p.waitForResponse(mainData), p.goto(server.base + '/#devices')])
  const initial = await first.json()
  await p.waitForSelector('[data-manage]')
  await settle(p)
  await p.click('#pause')
  assert.equal(await p.getAttribute('#pause', 'aria-label'), '恢复刷新')
  const a = initial.rows.find((x) => x.key === owner),
    b = initial.rows.find((x) => x.key === member)
  assert.ok(a.down && b.down)
  assert.equal(await p.locator('#rows tr').count(), 10)
  async function edit(action, keys, value) {
    if ((await p.getAttribute('[data-manage]', 'aria-expanded')) !== 'true') await p.click('[data-manage]')
    if (!(await p.isVisible('[data-apply]'))) await p.click('.dv-management summary')
    for (const key of keys) await p.check('[data-key="' + key + '"]')
    await p.selectOption('.dv-management [name=action]', action)
    if (value) await p.fill('.dv-management [name=value]', value)
    const [answer, history] = await Promise.all([
      p.waitForResponse(method('devices.' + (value ? 'update' : action))),
      p.waitForResponse(mainData),
      p.click('[data-apply]')
    ])
    assert.ok((await answer.json()).data)
    const data = await history.json()
    await settle(p)
    return data
  }
  const merged = await edit('merge', [owner, member])
  assert.equal(merged.from, initial.from)
  assert.equal(merged.to, initial.to)
  assert.ok(!merged.rows.some((x) => x.key === member))
  for (const key of ['up', 'down'])
    assert.equal(merged.rows.find((x) => x.key === owner)[key], a[key] + b[key])
  assert.equal(await p.getAttribute('#pause', 'aria-label'), '恢复刷新')
  await p.waitForFunction(() => document.querySelectorAll('#rows tr').length === 9)
  assert.equal(await p.locator('#rows tr[data-target="' + member + '"]').count(), 0)
  const saved = JSON.parse(await exported(p, 'json'))
  assert.ok(!JSON.stringify(saved).includes(member))
  pass('paused merge updates totals, visible rows and export')
  const to = Math.floor(initial.to / 60) * 60,
    from = to - 420
  const civil = (at) => new Date(at * 1000).toISOString().slice(0, 16)
  await p.click('#calendar')
  await p.fill('#from', civil(from))
  await p.fill('#to', civil(to))
  const [custom] = await Promise.all([p.waitForResponse(mainData), p.click('#date-form [type=submit]')])
  const before = await custom.json()
  await settle(p)
  const split = await edit('split', [owner])
  assert.equal(split.from, from)
  assert.equal(split.to, to)
  for (const key of ['down', 'up']) {
    const group = split.rows.filter((x) => [owner, member].includes(x.key))
    assert.equal(group.length, 2)
    assert.equal(group[0][key] + group[1][key], before.rows.find((x) => x.key === owner)[key])
  }
  await p.waitForFunction(() => document.querySelectorAll('#rows tr').length === 10)
  pass('custom period split conserves per-member bytes')
  await edit('tags', [owner, member], 'work,storage')
  await p.fill('.dv-tools [name=query]', 'storage')
  await p.waitForFunction(() => document.querySelectorAll('#rows tr').length === 2)
  await p.fill('.dv-tools [name=query]', '')
  const [summary, detail] = await Promise.all([
    p.waitForResponse(mainData),
    p.waitForResponse(method('devices.detail')),
    p.click('#rows button[data-target="' + owner + '"]')
  ])
  const m = await summary.json(),
    d = (await detail.json()).data
  const args = JSON.parse(new URLSearchParams(detail.request().postData()).get('request')).args
  assert.deepEqual([args.from, args.to], [m.from, m.to])
  for (const dir of ['down', 'up']) assert.equal(d.periods.selected[dir], m.total[dir])
  await waitText(p, '.dv-content', '家庭存储')
  pass('batch tags, filtering, rank navigation, matching detail boundaries')
  const other = await page('overview')
  await other.waitForSelector('#plot-area svg')
  await privacy(other)
  await p.waitForFunction(
    () => !document.body.innerText.includes('家庭存储') && !document.querySelector('.dv-edit form')
  )
  for (const tab of [p, other]) {
    assert.doesNotMatch(await tab.locator('body').innerText(), /家庭存储|192\.0\.2\.|02:20:26:00:/i)
    for (const kind of ['devices', 'series', 'interfaces', 'json', 'svg'])
      assert.doesNotMatch(await exported(tab, kind), /家庭存储|192\.0\.2\.|02:20:26:00:/i)
  }
  await other.reload()
  await other.waitForSelector('#plot-area svg')
  assert.doesNotMatch(await other.locator('body').innerText(), /家庭存储|192\.0\.2\./)
  await privacy(other)
  await waitText(p, '.dv-content', '家庭存储')
  pass('cross-tab privacy, CSV, JSON and SVG, reload and clear')
  await other.close()
  await p.close()
}

async function recover(server, page) {
  const p = await page()
  let release
  const gate = new Promise((resolve) => {
    release = resolve
  })
  await p.route(
    '**/data?*',
    async (r) => {
      await gate
      await r.fulfill({ status: 503, json: { error: 'unavailable' } })
    },
    { times: 1 }
  )
  await p.goto(server.base + '/#overview')
  await p.waitForSelector('#skeleton')
  release()
  await p.waitForSelector('#error [data-action=retry]')
  await p.click('#error [data-action=retry]')
  await p.waitForSelector('#plot-area svg')
  await settle(p)
  assert.ok(await p.isHidden('#error'))
  pass('skeleton, unavailable history and real retry')
  for (const name of ['hour', 'today', 'week', 'month', 'live']) {
    const [r] = await Promise.all([p.waitForResponse(mainData), p.click('[data-range=' + name + ']')])
    const data = await r.json()
    assert.ok(!data.error && data.to > data.from)
    await settle(p)
    assert.equal(await p.getAttribute('[data-range=' + name + ']', 'aria-pressed'), 'true')
  }
  await p.click('#peak')
  await p.press('#plot-area', 'ArrowLeft')
  assert.ok(await p.isVisible('#tooltip'))
  await p.click('#zoom-in')
  assert.ok(await p.isEnabled('#reset-zoom'))
  await p.dblclick('#plot-area')
  assert.ok(await p.isDisabled('#reset-zoom'))
  await p.click('[data-line=up]')
  assert.equal(await p.getAttribute('[data-line=up]', 'aria-pressed'), 'false')
  pass('time presets, keyboard cursor, legend toggle and zoom reset')
  await p.route('**/data?*', (r) => r.fulfill({ status: 401, json: { error: 'forbidden' } }), { times: 1 })
  await p.click('[data-range=hour]')
  await p.waitForSelector('#error [data-action=login]')
  assert.doesNotMatch(await p.locator('body').innerText(), /192\.0\.2\.|家庭存储|书房电脑/)
  pass('authentication expiry clears private values')
  await p.close()
}

async function empty(server, page) {
  const p = await page('overview')
  await p.waitForSelector('#chart-empty')
  assert.equal(await p.locator('#plot-area svg').count(), 0)
  assert.equal(await p.locator('#rows tr').count(), 0)
  await p.setViewportSize({ width: 320, height: 800 })
  for (const [view] of views) {
    await p.goto(server.base + '/#' + view)
    await settle(p)
    await idle(p)
    assert.ok(await p.isHidden('#error'), view)
    const txt = await p.locator('body').innerText()
    assert.doesNotMatch(txt, /undefined|\[object Object\]|NaN|加载失败|读取失败/, view)
    assert.ok(await p.evaluate(() => document.documentElement.scrollWidth <= innerWidth), view)
    if (view === 'settings') assert.ok(await p.isDisabled('[data-op=backup]'))
  }
  pass('zero devices, all empty and read-only views at 320px')
}

async function backups(server, page) {
  const alpha = join(server.dir, 'alpha', 'wrtflow')
  const beta = join(server.dir, 'beta', 'wrtflow')
  await mkdir(beta, { recursive: true })
  const manage = async (tab, op) => {
    const [res] = await Promise.all([
      tab.waitForResponse(method('storage.' + op)),
      tab.click(op === 'backup' ? '[data-op=backup]' : '[data-confirm]')
    ])
    const result = await res.json()
    assert.ok(result.data?.accepted && result.data.jobId, JSON.stringify(result))
    await tab.waitForFunction(() =>
      /已完成|失败|未确认/.test(document.querySelector('[data-feedback]').innerText)
    )
    assert.match(await tab.innerText('[data-feedback]'), /已完成/)
  }
  const selectDir = async (tab, dir) => {
    await tab.fill('[name=backupDir]', dir)
    const [res] = await Promise.all([
      tab.waitForResponse(method('config.set')),
      tab.click('[data-config=storage] [type=submit]')
    ])
    assert.equal((await res.json()).data?.config?.backupDir, dir)
    await tab.waitForSelector('[data-op=backup]:enabled')
  }
  const b = await page('settings')
  await selectDir(b, alpha)
  await manage(b, 'backup')
  const names = (dir) => readdir(dir).then((files) => files.filter((f) => f.endsWith('.wfb')))
  const originals = await names(alpha)
  assert.equal(originals.length, 1)
  const file = originals[0]
  await copyFile(join(alpha, file), join(beta, file))
  const a = await page('settings')
  await a.waitForSelector('[data-op=delete]:enabled')
  assert.equal(await a.inputValue('[name=backupDir]'), alpha)
  await selectDir(b, beta)
  await waitText(a, '[data-selection]', '其他会话')
  assert.equal(await a.inputValue('[name=backupDir]'), alpha)
  for (const op of ['backup', 'restore', 'delete', 'maintain'])
    assert.ok(await a.isDisabled('[data-op=' + op + ']'))
  await a.click('[data-refresh]')
  await a.waitForSelector('[data-backups]:enabled')
  assert.equal(await a.inputValue('[name=backupDir]'), beta)
  assert.ok(await a.isDisabled('[data-op=delete]'))
  assert.deepEqual(await names(alpha), originals)
  assert.deepEqual(await names(beta), originals)
  pass('a second management session cannot silently retarget a selected backup')
  for (const op of ['restore', 'delete']) {
    await a.waitForSelector('[data-backups]:enabled')
    const index = await a
      .locator('[data-backups] option')
      .evaluateAll((all, f) => all.findIndex((el) => el.textContent.includes('manual/' + f)), file)
    assert.ok(index >= 0)
    await a.selectOption('[data-backups]', { index })
    await a.click('[data-op=' + op + ']')
    assert.ok((await a.innerText('[data-choice]')).includes(join(beta, file)))
    await manage(a, op)
  }
  assert.deepEqual(await names(alpha), originals)
  assert.deepEqual(await names(beta), [])
  assert.ok((await names(join(server.dir, 'wrtflow'))).length > 0, 'restore saves the previous history')
  await a.click('[data-op=maintain]')
  await manage(a, 'maintain')
  await a.close()
  await b.close()
  pass('real backup, verified restore, rollback snapshot, delete and retention jobs')
}

try {
  await scenario(10, true, async (...args) => {
    await shortcuts(...args)
    await devices(...args)
    await recover(...args)
  })
  await scenario(2, true, backups)
  await scenario(0, false, empty)
  assert.deepEqual(errors, [])
} finally {
  await browser.close()
  await writeFile(root + '/actions.json', JSON.stringify({ marks, errors }, null, 2))
}
