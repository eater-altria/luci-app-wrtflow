// Production dashboard + loopback Go fixture. Run after npm run build.
import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import { chromium } from 'playwright-core'
import { buildFixture, livePreview } from '../tools/preview-live.mjs'

const bin = buildFixture()
const browser = await chromium.launch({ channel: 'chrome', args: ['--disable-background-networking'] })
async function download(p, button) {
  const [file] = await Promise.all([p.waitForEvent('download'), p.click(button)])
  return readFile(await file.path(), 'utf8')
}
async function scenario(mode) {
  const server = await livePreview({ bin, count: 8 })
  const context = await browser.newContext({
    timezoneId: 'UTC',
    reducedMotion: 'reduce',
    viewport: { width: 320, height: 780 },
    colorScheme: mode === 'lost' ? 'dark' : 'light'
  })
  context.setDefaultTimeout(9000)
  const errors = []
  const disableStorage = () =>
    Object.defineProperty(window, 'localStorage', {
      get() {
        throw new DOMException('disabled', 'SecurityError')
      }
    })
  if (mode === 'bus') await context.addInitScript(disableStorage)
  if (mode === 'lostChannel')
    await context.addInitScript(() => {
      const post = BroadcastChannel.prototype.postMessage
      BroadcastChannel.prototype.postMessage = function (data) {
        if (data.value !== 0) return post.call(this, data)
      }
    })

  async function tab(view) {
    const p = await context.newPage()
    p.on('pageerror', (err) => errors.push(err.message))
    p.on('dialog', (d) => d.accept())
    if (mode === 'reader' && view === 'analytics') await p.addInitScript(disableStorage)
    await p.goto(server.base + '/#' + view)
    await p.waitForSelector(view === 'devices' ? '[data-manage]' : '.an-summary p')
    await p.click('#pause')
    return p
  }
  try {
    const writer = await tab('devices'),
      list = await tab('devices'),
      analytics = await tab('analytics')
    const json = '[data-export=json]',
      csv = '[data-export=csv]'
    await writer.click('.export')
    const writerBounds = JSON.parse(await download(writer, '[data-save=json]'))
    const old = JSON.parse(await download(analytics, json))
    assert.equal(old.devices.length, 8)
    await analytics.fill('[name=bill]', '14')
    await list.click('.export')
    const initial = JSON.parse(await download(list, '[data-save=json]'))
    await list.click('.export')
    await writer.click('[data-manage]')
    for (let i = 0; i < 2; i++) await writer.locator('[data-key]').nth(i).check()
    await writer.click('.dv-management summary')
    await writer.selectOption('[name=action]', 'merge')
    let release,
      writes = 0
    const hold = new Promise((resolve) => (release = resolve))
    await writer.route('**/manage', async (r) => {
      writes++
      await hold
      if (mode === 'never') return r.abort()
      const response = await r.fetch()
      assert.equal(response.status(), 200)
      if (mode === 'lost') return r.abort()
      await r.fulfill({ response })
    })
    await Promise.all([writer.waitForRequest('**/manage'), writer.click('[data-apply]')])
    await writer.evaluate(() => (location.hash = 'analytics'))
    await writer.waitForSelector('.an-summary p')
    if (mode === 'quota') {
      const filled = await writer.evaluate(() => {
        let size = 0
        for (let step = 4194304; step; step >>= 1) {
          try {
            localStorage.setItem('quota', 'x'.repeat(size + step))
            size += step
          } catch (e) {
            if (e.name !== 'QuotaExceededError') throw e
          }
        }
        return [size, Object.keys(localStorage).filter((k) => k.startsWith('wrtflow.history.v1.')).length]
      })
      assert.ok(filled[0] > 0)
      assert.equal(filled[1], 1)
    }
    const waiting = async (p) => {
      await p.waitForSelector('.an-summary p')
      assert.equal(await p.locator('.an-list [data-device]').count(), 0)
      assert.equal(await p.locator('.an-summary .an-cards').count(), 0)
      assert.match(await p.innerText('.an-summary p'), /核对/)
    }
    await waiting(writer)
    await waiting(analytics)

    assert.ok(await list.isHidden('#download'))
    assert.ok(await list.isDisabled('.export'))
    for (const p of [writer, analytics]) {
      assert.ok(await p.isDisabled(json))
      assert.ok(await p.isDisabled(csv))
      await p.evaluate(() => {
        window.attempted = 0
        const click = HTMLAnchorElement.prototype.click
        HTMLAnchorElement.prototype.click = () => window.attempted++
        for (const b of document.querySelectorAll('[data-export]')) {
          b.disabled = false
          b.click()
          b.disabled = true
        }
        HTMLAnchorElement.prototype.click = click
      })
      assert.equal(await p.evaluate(() => window.attempted), 0)
    }
    if (mode === 'lost') {
      for (const privacy of [true, false]) {
        await list.evaluate(
          (privacy) => localStorage.setItem('wrtflow.display.v1', JSON.stringify({ privacy })),
          privacy
        )
        await writer.waitForFunction(
          (privacy) => document.querySelector('[data-export=json]')?.hidden === privacy,
          privacy
        )
        assert.ok(await writer.isDisabled(json))
        await waiting(writer)
      }
    }
    for (const p of [list, writer, analytics]) {
      assert.ok(await p.isVisible('.notice[role=status]:not([hidden])'))
      assert.ok(await p.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
    }
    // Hold a same-interval pre-commit report. It must not block the new read
    // or overwrite the verified result if it finishes last.
    let releaseReport
    if (mode === 'confirmed') {
      const gate = new Promise((resolve) => (releaseReport = resolve))
      let arrived
      const held = new Promise((resolve) => (arrived = resolve))
      await analytics.route(
        '**/api',
        async (r) => {
          const response = await r.fetch()
          arrived()
          await gate
          await r.fulfill({ response }).catch(() => {})
        },
        { times: 1 }
      )
      await analytics.click('.an-action')
      await held
    }
    // With storage disabled, a tab opened after dispatch sees only completion.
    const late = mode === 'bus' ? await tab('analytics') : null
    release()
    if (late) {
      await late.waitForFunction(() => document.querySelectorAll('.an-list [data-device]').length === 7)
      assert.equal(JSON.parse(await download(late, json)).devices.length, 7)
      assert.equal(await late.getAttribute('#pause', 'title'), '恢复刷新')
    }
    if (mode === 'never') {
      for (const p of [list, analytics, writer]) {
        await p.waitForFunction(() => document.querySelector('#sync').title.includes('未确认'))
        assert.ok(await p.isDisabled(p === list ? '.export' : json))
      }
      await analytics.click('.an-action')
      await analytics.waitForSelector('.an-summary p')
      assert.ok(await analytics.isDisabled(csv))
      await waiting(analytics)
      await waiting(writer)
    } else {
      for (const p of [analytics, writer]) {
        const report = JSON.parse(await download(p, json))
        if (p === analytics) releaseReport?.()
        const frozen = p === writer ? writerBounds : old.current
        assert.deepEqual([report.current.from, report.current.to], [frozen.from, frozen.to])
        assert.equal(report.devices.length, 7)
        assert.equal((await download(p, csv)).split('\n').filter((x) => x.includes('devices')).length, 7)
        assert.equal(await p.getAttribute('#pause', 'title'), '恢复刷新')
      }
      await list.click('.export')
      const updated = JSON.parse(await download(list, '[data-save=json]'))
      assert.deepEqual([updated.from, updated.to], [initial.from, initial.to])
      assert.equal(updated.rows.filter((r) => r.role === 'device').length, 7)
      assert.equal(await list.locator('#rows tr').count(), 7)
      if (mode !== 'lost') assert.equal(await analytics.inputValue('[name=bill]'), '14')
    }
    if (mode === 'quota') {
      assert.deepEqual(
        await list.evaluate(() =>
          Object.keys(localStorage).filter((k) => k.startsWith('wrtflow.history.v1.'))
        ),
        []
      )
    }
    assert.equal(writes, 1)
    assert.deepEqual(errors, [])
    console.log('PASS', mode)
  } finally {
    await context.close()
    await server.stop()
  }
}
async function batch() {
  const server = await livePreview({ bin, count: 130 })
  const p = await browser.newPage()
  p.on('dialog', (d) => d.accept())
  p.setDefaultTimeout(8000)
  try {
    await p.goto(server.base + '/#devices')
    await p.waitForSelector('[data-manage]')
    await p.click('#pause')
    await p.click('[data-manage]')
    await p.click('.dv-management summary')
    const keys = await p
      .locator('[data-key]')
      .evaluateAll((all) => all.slice(0, 2).map((e) => e.dataset.key))
    const apply = async (count) => {
      for (const key of keys.slice(0, count)) await p.check('[data-key="' + key + '"]')
      await p.selectOption('.dv-management [name=action]', 'group')
      await p.fill('.dv-management [name=value]', 'R16')
      await p.click('[data-apply]')
    }
    const profiles = () =>
      p.evaluate(async (keys) => {
        const response = await fetch('/api', {
          method: 'POST',
          body: new URLSearchParams({
            request: JSON.stringify({ version: 1, method: 'devices.list', args: { limit: 128, offset: 0 } })
          })
        })
        const { data } = await response.json()
        return keys.map((key) => data.devices.find((d) => d.key === key))
      }, keys)
    await Promise.all([p.waitForResponse('**/manage'), apply(1)])
    await p.waitForSelector('[data-key]:not(:checked)')
    await p.waitForFunction(
      () => !document.querySelector('[data-key]:checked') && !document.querySelector('.export').disabled
    )
    const before = await profiles()
    assert.equal(before[0].profile.group, 'R16')
    let writes = 0
    const offsets = []
    await p.route('**/manage', async (route) => {
      writes++
      const response = await route.fetch()
      assert.ok((await response.json()).data)
      await route.abort()
    })
    p.on('request', (r) => {
      if (!r.url().endsWith('/api')) return
      const { method, args } = JSON.parse(new URLSearchParams(r.postData()).get('request'))
      if (method === 'devices.list') offsets.push(args.offset)
      if (method === 'devices.detail') offsets.push('detail')
    })
    await Promise.all([p.waitForRequest('**/manage'), apply(2)])
    await p.waitForSelector('.export:enabled')
    assert.deepEqual(offsets.slice(0, 2), [0, 128])
    const after = await profiles()
    assert.equal(after[0].revision, before[0].revision)
    assert.notEqual(after[1].revision, before[1].revision)
    assert.ok(after.every((d) => d.profile.group === 'R16'))
    assert.equal(writes, 1)
    console.log('PASS batch with unchanged first revision')
  } finally {
    await p.close()
    await server.stop()
  }
}
try {
  await batch()
  for (const mode of ['confirmed', 'quota', 'bus', 'reader', 'lostChannel', 'lost', 'never'])
    await scenario(mode)
} finally {
  await browser.close()
}
