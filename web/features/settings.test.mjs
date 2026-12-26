import assert from 'node:assert/strict'
import test from 'node:test'
import { readFile } from 'node:fs/promises'
import { build } from 'esbuild'
import { chromium } from 'playwright-core'

test('settings in an offline browser', async (t) => {
  const source = (
    await build({
      stdin: {
        contents:
          "export { mount } from './web/features/settings.js'; export { connect } from './web/api.js'",
        resolveDir: process.cwd()
      },
      bundle: true,
      globalName: 'settings',
      write: false
    })
  ).outputFiles[0].text
  const browser = await chromium.launch({
    channel: process.env.CHROME_CHANNEL || 'chrome',
    args: ['--disable-background-networking']
  })
  t.after(() => browser.close())
  const page = await browser.newPage({
    offline: true,
    locale: 'zh-CN',
    timezoneId: 'Asia/Shanghai',
    reducedMotion: 'reduce'
  })
  const errors = []
  page.on('pageerror', (e) => errors.push(e.message))
  page.setDefaultTimeout(3500)
  await page.setContent(
    '<!doctype html><html lang="zh-CN"><head><title>设置</title></head><body><main><div class="container"><h1>系统设置</h1><div id="feature"></div></div></main></body></html>'
  )
  for (const path of ['web/style.css', 'web/features/settings.css'])
    await page.addStyleTag({ content: await readFile(path, 'utf8') })
  await page.addScriptTag({ content: source })
  await page.addScriptTag({ path: 'node_modules/axe-core/axe.min.js' })
  await page.evaluate(() => {
    window.cfg = {
      system: { profile: 'standard', interval: 5, saveMinutes: 15, downMbps: 400, upMbps: 0 },
      storage: {
        days: 90,
        limitMiB: 128,
        backupDir: '/mnt/private/wrtflow',
        backupHours: 24,
        backupCount: 4
      }
    }
    window.sys = {
      profile: 'standard',
      now: 2000,
      started: 1000,
      last: 1998,
      clockStable: true,
      interval: 5,
      saveMinutes: 15,
      historyUsage: {
        readings: 1234,
        readingLimit: 212992,
        frames: 88,
        frameLimit: 14000,
        reservedFrames: 2
      },
      budgets: {
        standard: { heapMiB: 52, readers: 4, readings: 212992, frames: 14000 },
        advanced: { heapMiB: 160, readers: 8, readings: 655360, frames: 36000 }
      },
      issues: [{ message: '<img src=x>private', advice: '检查' }]
    }
    window.disk = {
      path: '/mnt/private/wrtflow',
      bytes: 1000,
      limit: 5000,
      estimatedDays: 20,
      earliest: 1000,
      memoryEarliest: 800,
      backupProblem: 'scheduled',
      lastBackupFailure: 1920,
      lastSave: 1980,
      busy: false,
      lastOp: 'backup',
      lastResult: 'ok',
      lastAt: 100,
      backups: [
        { name: 'private/a.wfb', ref: 'a1', at: 101, kind: 'manual', bytes: 500 },
        { name: 'local/b.wfb', ref: 'b1', at: 99, kind: 'local', bytes: 450 }
      ]
    }
    window.writes = []
    window.saves = []
    window.ctx = {
      signal: new AbortController().signal,
      writable: true,
      privacy: false,
      go: (v) => (window.dest = v),
      read: async (method) => {
        if (method === 'system.status') return structuredClone(sys)
        if (method !== 'storage.status' || window.failRead) throw Error('unavailable')
        return structuredClone(disk)
      },
      config: async (key) => structuredClone(cfg[key]),
      save: async (key, data) => {
        saves.push([key, data])
        if (window.failSave) throw Error('private')
        if (window.syncFault) {
          cfg[key] = data
          throw Error('config_sync_uncertain')
        }
        return (cfg[key] = data)
      },
      write: async (op, args) => {
        writes.push([op, args])
        const jobId = 'job-' + writes.length
        disk.jobs = [{ jobId, op: op.slice(8), result: 'running', at: disk.lastAt }]
        return { accepted: true, jobId }
      },
      refresh: (fn) => {
        window.update = fn
      }
    }
    window.dispose = settings.mount(document.querySelector('#feature'), ctx)
  })
  const loc = (s) => page.locator(s)
  const click = (s) => page.click(s)
  const count = () => page.evaluate(() => writes.length)
  const update = () => page.evaluate(() => update())
  const confirm = async (op) => {
    await click('[data-op=' + op + ']')
    await click('[data-confirm]')
  }
  const feedback = () => page.innerText('[data-feedback]')
  await page.waitForSelector('[data-budget] dl')
  await t.test('responsive layout and escaped status under light and dark themes', async () => {
    assert.equal(await loc('#feature img').count(), 0)
    assert.match(await page.innerText('[data-system]'), /<img/)
    assert.match(await page.innerText('[data-system]'), /1,234 \/ 212,992/)
    assert.match(await page.innerText('[data-system]'), /2 帧等待写入磁盘/)
    assert.match(await page.innerText('[data-storage]'), /90 天.*提前清理/)
    assert.match(await page.innerText('[data-storage]'), /24 小时.*4 份/)
    assert.match(
      await page.innerText('[data-storage]'),
      /磁盘最早记录[\s\S]+内存最早记录[\s\S]+定时备份异常/
    )
    assert.match(await page.innerText('[data-last]'), /最近备份失败[\s\S]+1970/)
    assert.equal(await loc('progress').getAttribute('value'), '20')
    assert.equal(await loc('.ws-uci').getAttribute('href'), '/cgi-bin/luci/admin/status/wrtflow/settings')
    await click('[data-dest=integrations]')
    assert.equal(await page.evaluate(() => window.dest), 'integrations')
    await page.evaluate(() => window.scrollTo(0, 0))
    for (const width of [320, 375, 390, 768, 899, 900, 1024, 1440]) {
      await page.setViewportSize({ width, height: 850 })
      for (const colorScheme of ['light', 'dark']) {
        await page.emulateMedia({ colorScheme })
        const issues = await page.evaluate(() => [
          document.documentElement.scrollWidth - innerWidth,
          ...Array.from(document.querySelectorAll('.ws-fields label span'))
            .filter((el) => {
              const range = document.createRange()
              range.selectNodeContents(el.lastChild)
              return range.getClientRects().length !== 1 || el.scrollWidth > el.clientWidth
            })
            .map((el) => el.textContent),
          ...Array.from(
            document.querySelectorAll('#feature input,#feature select,#feature button,#feature a')
          )
            .filter(
              (el) => el.offsetWidth && innerWidth < 900 && (el.offsetWidth < 44 || el.offsetHeight < 44)
            )
            .map((el) => el.outerHTML)
        ])
        assert.deepEqual(issues, [0], String(width))
        if (width === 320 || width === 390 || width === 1440) {
          if (process.env.SETTINGS_SCREENSHOTS)
            await page.screenshot({ path: 'build/settings-' + width + '-' + colorScheme + '.png' })
          const violations = await page.evaluate(async () =>
            (
              await window.axe.run({
                runOnly: { type: 'tag', values: ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa'] }
              })
            ).violations.map((v) => [v.id, v.nodes[0].target, v.nodes[0].failureSummary])
          )
          assert.deepEqual(violations, [])
        }
      }
    }
  })
  await t.test('kernel time sync and counter clock are independent', async () => {
    for (const [state, stable, label] of [
      ['synchronized', false, '已同步'],
      ['unsynchronized', true, '未同步'],
      ['unknown', true, '无法确认'],
      [undefined, false, '无法确认'],
      ['<img src=x>private', undefined, '无法确认']
    ]) {
      await page.evaluate(
        ([timeSync, clockStable]) => Object.assign(sys, { timeSync, clockStable }),
        [state, stable]
      )
      await update()
      const text = await page.innerText('[data-system]')
      assert.match(text, new RegExp('内核校时\\s*' + label))
      assert.match(text, stable === undefined ? /时钟未知/ : stable ? /时钟稳定/ : /时钟未稳定/)
      assert.equal(text.includes('NTP'), state !== 'synchronized')
      assert.equal(await loc('#feature img').count(), 0)
    }
    await page.evaluate(() => Object.assign(sys, { timeSync: 'unknown', clockStable: true }))
    await update()
  })
  await t.test('only empty and exactly full usage display their exact endpoints', async () => {
    try {
      for (const [used, label] of [
        [0, '0%'],
        [1, '<1%'],
        [50, '1%'],
        [1000, '20%'],
        [4950, '99%'],
        [4999, '>99%'],
        [5000, '100%'],
        [5001, '>100%'],
        [5500, '110%']
      ]) {
        await page.evaluate((bytes) => (disk.bytes = bytes), used)
        await update()
        assert.ok((await page.innerText('[data-storage]')).includes('已用 ' + label), label)
        assert.equal(await loc('progress').getAttribute('aria-valuetext'), label)
        assert.equal(await loc('progress').evaluate((el) => el.value), Math.min(100, used / 50))
      }
      for (const limit of [null, 0, Infinity]) {
        await page.evaluate((n) => (disk.limit = n), limit)
        await update()
        assert.equal(await loc('progress').count(), 0)
        assert.doesNotMatch(await page.innerText('[data-storage]'), /已用/)
      }
    } finally {
      await page.evaluate(() => Object.assign(disk, { bytes: 1000, limit: 5000 }))
      await update()
    }
  })
  await t.test('profile preview, dirty form and independent saves', async () => {
    await page.selectOption('[name=profile]', 'advanced')
    assert.match(await page.innerText('[data-budget]'), /160 MiB/)
    await page.fill('[name=interval]', '16')
    await click('[data-config=system] button')
    assert.equal(await page.evaluate(() => saves.length), 0)
    await page.fill('[name=interval]', '1')
    await page.fill('[name=upMbps]', '12.5')
    await update()
    assert.equal(await page.inputValue('[name=interval]'), '1')
    await click('[data-config=system] button')
    assert.deepEqual(await page.evaluate(() => saves[0]), [
      'system',
      { profile: 'advanced', interval: 1, saveMinutes: 15, downMbps: 400, upMbps: 12.5 }
    ])
    for (const path of [
      '/root/wrtflow',
      '/mnt/../wrtflow',
      '/mnt//wrtflow',
      '/tmp/wrong',
      '/tmp/' + '测'.repeat(80) + '/wrtflow'
    ]) {
      await page.fill('[name=backupDir]', path)
      await click('[data-config=storage] button')
      assert.equal(await page.evaluate(() => saves.length), 1)
    }
    await page.fill('[name=backupDir]', '/usr/lib/disk/wrtflow')
    await page.fill('[name=days]', '36500')
    await page.fill('[name=backupHours]', '0')
    await page.evaluate(() => (window.failSave = true))
    await click('[data-config=storage] button')
    assert.match(await page.innerText('[data-config=storage] [role=status]'), /未确认/)
    assert.equal(await page.inputValue('[name=days]'), '36500')
    await page.evaluate(() => (window.failSave = false))
    await click('[data-config=storage] button')
    assert.deepEqual(await page.evaluate(() => saves.at(-1)), [
      'storage',
      {
        days: 36500,
        limitMiB: 128,
        backupDir: '/usr/lib/disk/wrtflow',
        backupMount: '',
        backupHours: 0,
        backupCount: 4
      }
    ])
  })
  await t.test('optional cold-start mount covers only complete ancestor paths', async () => {
    const save = () => click('[data-config=storage] button')
    const mount = '[name=backupMount]'
    const dir = '[name=backupDir]'
    const before = await page.evaluate(() => saves.length)
    assert.equal(await page.inputValue(mount), '')
    await page.fill(mount, '/mnt/nas')
    await save()
    assert.equal(await page.evaluate(() => saves.length), before)
    await page.fill(dir, '/mnt/nas/archive/wrtflow')
    for (const path of [
      '/mnt/na',
      '/mnt/nas/',
      '/mnt/nas/archive/wrtflow',
      '/mnt/nas/../nas',
      '/tmp/nas'
    ]) {
      await page.fill(mount, path)
      await save()
      if (path === '/mnt/nas/archive/wrtflow')
        assert.match(await loc(mount).evaluate((el) => el.validationMessage), /挂载点根目录.*专用子目录/)
      assert.equal(await page.evaluate(() => saves.length), before)
    }
    await page.fill(mount, '/mnt/nas')
    await save()
    assert.equal(await page.evaluate(() => saves.at(-1)[1].backupMount), '/mnt/nas')
    await page.evaluate(() => {
      ctx.privacy = true
    })
    await update()
    assert.equal(await page.inputValue(mount), '')
    await page.evaluate(() => {
      ctx.privacy = false
    })
    await update()
    assert.equal(await page.inputValue(mount), '/mnt/nas')
    await page.fill(dir, '/mnt/nas/wrtflow')
    await page.fill(mount, '')
    await save()
    assert.equal(await page.evaluate(() => saves.at(-1)[1].backupMount), '')
  })
  await t.test('a failed directory sync refreshes applied settings without retry', async () => {
    await page.evaluate(() => (window.syncFault = true))
    for (const [key, name, value] of [
      ['system', 'interval', '13'],
      ['storage', 'limitMiB', '130']
    ]) {
      const count = await page.evaluate(() => saves.length)
      const form = '[data-config=' + key + ']'
      await page.fill(form + ' [name=' + name + ']', value)
      await click(form + ' button')
      assert.match(await page.innerText(form + ' [role=status]'), /已生效.*重启/)
      await update()
      assert.equal(await page.inputValue(form + ' [name=' + name + ']'), value)
      assert.ok(
        await loc(form + ' button')
          .first()
          .isDisabled()
      )
      assert.equal(await page.evaluate(() => saves.length), count + 1)
    }
    await page.evaluate(() => (window.syncFault = false))
  })
  await t.test('accepted jobs require a new result and block duplicate writes', async () => {
    await click('[data-op=backup]')
    assert.deepEqual(await page.evaluate(() => writes[0]), ['storage.backup', {}])
    assert.match(await feedback(), /核对/)
    assert.ok(await loc('[data-op=backup]').isDisabled())
    await page.evaluate(() => Object.assign(disk, { busy: true, lastResult: 'running' }))
    await update()
    assert.ok(await loc('[data-op=restore]').isDisabled())
    await page.evaluate(() => {
      sys.historyUsage.reservedFrames = 0
      Object.assign(disk, {
        busy: false,
        lastResult: 'ok',
        lastAt: 110,
        jobs: [{ ...disk.jobs[0], result: 'ok' }]
      })
    })
    await page.waitForFunction(() =>
      document.querySelector('[data-feedback]').textContent.includes('已完成')
    )
    assert.doesNotMatch(await page.innerText('[data-system]'), /帧等待写入磁盘/)
  })
  await t.test('selection, cancellation, restore failure, confirmed deletion and maintenance', async () => {
    await page.selectOption('[data-backups]', '1')
    await click('[data-op=restore]')
    assert.match(await page.innerText('[data-choice]'), /local\/b.wfb/)
    await click('[data-cancel]')
    assert.equal(await count(), 1)
    await confirm('restore')
    assert.deepEqual(await page.evaluate(() => writes.at(-1)), [
      'storage.restore',
      { name: 'local/b.wfb', ref: 'b1', confirm: 'restore' }
    ])
    await page.evaluate(() =>
      Object.assign(disk, {
        lastOp: 'restore',
        lastResult: 'failed',
        lastAt: 120,
        jobs: [{ ...disk.jobs[0], result: 'failed' }]
      })
    )
    await update()
    assert.match(await feedback(), /失败/)
    await confirm('delete')
    assert.deepEqual(await page.evaluate(() => writes.at(-1)), [
      'storage.delete',
      { name: 'local/b.wfb', ref: 'b1', confirm: 'delete' }
    ])
    await page.evaluate(() => {
      disk.backups.pop()
      disk.jobs[0].result = 'ok'
    })
    await update()
    assert.match(await feedback(), /已完成/)
    assert.ok(
      await loc('[data-op=restore]').isDisabled(),
      'deletion must not move selection to another file'
    )
    await page.selectOption('[data-backups]', '0')
    await click('[data-op=restore]')
    await page.evaluate(() => (disk.backups = []))
    await update()
    assert.equal(await loc('dialog').isVisible(), false)
    assert.equal(await count(), 3)
    await confirm('maintain')
    assert.deepEqual(await page.evaluate(() => writes.at(-1)), [
      'storage.maintain',
      { confirm: 'maintain' }
    ])
    await page.evaluate(() =>
      Object.assign(disk, {
        lastOp: 'maintain',
        lastAt: 130,
        lastResult: 'ok',
        jobs: [{ ...disk.jobs[0], result: 'ok' }]
      })
    )
    await update()
    assert.match(await feedback(), /已完成/)
  })
  await t.test('unconfirmed writes and hidden directory drafts', async () => {
    await page.evaluate(() => {
      ctx.write = async () => ({ accepted: false })
    })
    await click('[data-op=backup]')
    assert.match(await feedback(), /未能确认/)
    await page.fill('[name=backupDir]', '/mnt/private/draft/wrtflow')
    await page.fill('[name=backupMount]', '/mnt/private')
    await page.evaluate(() => (ctx.privacy = true))
    await update()
    assert.equal(await page.inputValue('[name=backupDir]'), '')
    assert.equal(await page.inputValue('[name=backupMount]'), '')
    await page.evaluate(() => (ctx.privacy = false))
    await update()
    assert.equal(await page.inputValue('[name=backupDir]'), '/mnt/private/draft/wrtflow')
    assert.equal(await page.inputValue('[name=backupMount]'), '/mnt/private')
  })
  await t.test('read failure, privacy and revocation', async () => {
    await page.evaluate(() => (window.failRead = true))
    await update()
    assert.ok(await loc('[data-op=backup]').isDisabled())
    assert.match(await page.innerText('[data-storage]'), /无法读取/)
    await page.evaluate(() => {
      window.failRead = false
      ctx.privacy = true
      ctx.writable = false
      disk.backups = [{ name: 'private.wfb', kind: 'local' }]
    })
    await update()
    assert.doesNotMatch(await page.innerHTML('#feature'), /private|usr\/lib\/disk/)
    assert.match(await page.innerText('[data-access]'), /隐私模式/)
    assert.match(await page.innerText('[data-system]'), /内核校时\s*无法确认[\s\S]*NTP/)
    assert.equal(await page.inputValue('[name=backupDir]'), '')
    assert.equal(await page.inputValue('[name=backupMount]'), '')
    assert.ok(await loc('[data-op=restore]').isDisabled())
    await page.evaluate(() => {
      ctx.privacy = false
      ctx.writable = false
    })
    await update()
    assert.ok(await loc('[name=days]').isDisabled())
    assert.match(await page.innerText('[data-access]'), /只读/)
    assert.ok(await loc('[name=profile]').isDisabled())
    assert.ok(await loc('[data-op=backup]').isDisabled())
    assert.equal(await count(), 4)
    await page.evaluate(() => dispose())
    assert.equal(await loc('.ws-settings').count(), 0)
  })
  async function reset(ref = 'folder-A') {
    await page.evaluate((ref) => {
      dispose()
      window.disk = {
        path: '/mnt/private/wrtflow',
        bytes: 1000,
        limit: 5000,
        busy: false,
        lastOp: 'reload',
        lastAt: 100,
        lastResult: 'ok',
        backups: [{ name: 'same.wfb', ref, at: 99, bytes: 5, kind: 'manual' }]
      }
      writes.length = 0
      ctx.writable = true
      ctx.write = async (method, args) => {
        writes.push([method, args])
        return { accepted: true, jobId: 'mine' }
      }
      window.dispose = settings.mount(document.querySelector('#feature'), ctx)
    }, ref)
    await page.waitForSelector('[data-budget] dl')
  }
  await t.test('old inventory without refs cannot restore or delete', async () => {
    await reset(null)
    assert.ok(await loc('[data-op=restore]').isDisabled())
    assert.ok(await loc('[data-op=delete]').isDisabled())
    assert.match(await page.innerText('[data-selection]'), /刷新/)
  })
  await t.test('another session replaces an identical entry during confirmation', async () => {
    for (const op of ['restore', 'delete']) {
      await reset()
      await click('[data-op=' + op + ']')
      await page.evaluate(() => (disk.backups[0].ref = 'folder-B'))
      await update()
      assert.equal(await loc('dialog').isVisible(), false)
      assert.equal(await count(), 0)
      assert.ok(await loc('[data-op=' + op + ']').isDisabled())
      await page.selectOption('[data-backups]', '0')
      await confirm(op)
      assert.deepEqual(await page.evaluate(() => writes[0]), [
        'storage.' + op,
        { name: 'same.wfb', ref: 'folder-B', confirm: op }
      ])
    }
  })
  await t.test('a refresh cannot silently transfer a backup choice to a different directory', async () => {
    await reset()
    await page.evaluate(() => {
      window.currentRevision = 'one'
      ctx.revision = () => currentRevision
      cfg.storage.backupDir = '/mnt/one/wrtflow'
      disk.revision = 'one'
    })
    await click('[data-refresh]')
    await page.waitForSelector('[data-op=delete]:enabled')
    await click('[data-op=delete]')
    assert.match(await page.innerText('[data-choice]'), /\/mnt\/one\/wrtflow\/same.wfb/)
    await click('[data-cancel]')
    await page.evaluate(() => {
      currentRevision = disk.revision = 'two'
      cfg.storage.backupDir = '/mnt/two/wrtflow'
      disk.backups[0].ref = 'folder-B'
    })
    await update()
    assert.equal(await page.inputValue('[name=backupDir]'), '/mnt/one/wrtflow')
    for (const op of ['restore', 'delete', 'backup', 'maintain'])
      assert.ok(await loc('[data-op=' + op + ']').isDisabled())
    assert.match(await page.innerText('[data-selection]'), /其他会话/)
    await click('[data-refresh]')
    assert.equal(await page.inputValue('[name=backupDir]'), '/mnt/two/wrtflow')
    assert.ok(await loc('[data-op=restore]').isDisabled())
    assert.equal(await page.evaluate(() => document.querySelector('[data-backups]').selectedIndex), -1)
    await page.selectOption('[data-backups]', '0')
    await click('[data-op=restore]')
    assert.match(await page.innerText('[data-choice]'), /\/mnt\/two\/wrtflow\/same.wfb/)
    await click('[data-cancel]')
    await page.fill('[name=days]', '198')
    assert.ok(await loc('[data-op=maintain]').isDisabled())
    await page.fill('[name=backupDir]', '/mnt/draft/wrtflow')
    assert.ok(await loc('[data-op=backup]').isDisabled())
    await click('[data-config=storage] [data-discard]')
    assert.equal(await page.inputValue('[name=backupDir]'), '/mnt/two/wrtflow')
    assert.equal(await count(), 0)
    await page.evaluate(() => {
      delete ctx.revision
    })
  })
  await t.test('accepted without a job ID never confirms success', async () => {
    await reset()
    await page.evaluate(() => (ctx.write = async () => ({ accepted: true })))
    await click('[data-op=backup]')
    assert.match(await feedback(), /未能确认/)
  })
  await t.test('two management sessions keep the original ref across a directory switch', async (t) => {
    const cfg = await page.evaluate(() => window.cfg)
    const requests = []
    let ref = 'folder-A'
    let release
    const pending = new Promise((resolve) => {
      release = resolve
    })
    t.after(() => release())
    async function session(token) {
      const tab = await browser.newPage({ offline: true })
      t.after(() => tab.close())
      tab.setDefaultTimeout(3500)
      tab.on('pageerror', (e) => errors.push(e.message))
      await tab.setContent('<main></main>')
      await tab.addScriptTag({ content: source })
      await tab.exposeFunction('respond', async ({ method, args }, auth) => {
        if (method === 'config.get') return { config: cfg[args.module] }
        if (method === 'system.status') return {}
        if (method === 'storage.status') {
          if (token === 'B' && ref === 'folder-B') await pending
          return { busy: false, backups: [{ name: 'same.wfb', ref, bytes: 5, at: 99 }] }
        }
        requests.push([auth, method, args])
        if (method === 'config.set') {
          cfg.storage = args.config
          ref = 'folder-B'
          return { config: cfg.storage }
        }
        if (args.ref !== ref) return { error: 'invalid' }
        return { accepted: true, jobId: 'new' }
      })
      await tab.evaluate(async (token) => {
        window.fetch = async (path, { body }) => {
          const data = body
            ? await respond(JSON.parse(body.get('request')), body.get('token'))
            : { token, writable: true }
          return Response.json(data.error ? data : { version: 1, data })
        }
        const signal = new AbortController().signal
        const api = await settings.connect(signal)
        settings.mount(document.querySelector('main'), { ...api, signal, refresh: () => {} })
      }, token)
      await tab.waitForSelector('[data-op=delete]:enabled')
      return tab
    }
    const a = await session('A')
    const b = await session('B')
    await a.click('[data-op=delete]')
    await b.fill('[name=backupDir]', '/mnt/B/wrtflow')
    await b.click('[data-config=storage] button')
    await b.waitForFunction(
      () => document.querySelector('[data-config=storage] [role=status]').textContent === '已保存'
    )
    assert.equal(cfg.storage.backupDir, '/mnt/B/wrtflow')
    assert.ok(await b.isDisabled('[data-op=delete]'))
    assert.ok(await b.isDisabled('[data-op=restore]'))
    assert.doesNotMatch(await b.innerText('[data-backups]'), /same.wfb/)
    await a.click('[data-confirm]')
    await a.waitForFunction(() =>
      document.querySelector('[data-feedback]').textContent.includes('未能确认')
    )
    assert.deepEqual(requests.at(-1), [
      'A',
      'storage.delete',
      { name: 'same.wfb', ref: 'folder-A', confirm: 'delete' }
    ])
    release()
    await b.waitForSelector('[data-backups]:enabled')
    assert.ok(await b.isDisabled('[data-op=restore]'))
    await b.selectOption('[data-backups]', '0')
    await b.click('[data-op=restore]')
    await b.click('[data-confirm]')
    await b.waitForFunction(() => document.querySelector('[data-feedback]').textContent.includes('未确认'))
    assert.deepEqual(requests.at(-1), [
      'B',
      'storage.restore',
      { name: 'same.wfb', ref: 'folder-B', confirm: 'restore' }
    ])
  })
  await t.test('same-second failed deletion cannot succeed from a missing row', async () => {
    await reset()
    await page.evaluate(() => {
      disk.lastOp = 'delete'
      const write = ctx.write
      ctx.write = async (...args) => {
        Object.assign(disk, {
          backups: [],
          lastResult: 'failed',
          jobId: 'mine',
          jobs: [{ jobId: 'mine', op: 'delete', result: 'failed', at: 100 }]
        })
        return write(...args)
      }
    })
    await update()
    await confirm('delete')
    assert.match(await feedback(), /失败/)
    assert.doesNotMatch(await feedback(), /已完成/)
  })
  await t.test('other sessions cannot confirm this job or hide its result', async () => {
    for (const result of ['failed', 'ok', null]) {
      await reset()
      await page.evaluate((result) => {
        const other = { jobId: 'other', op: 'delete', result: result === 'ok' ? 'failed' : 'ok', at: 101 }
        const write = ctx.write
        ctx.write = async (...args) => {
          Object.assign(disk, {
            backups: [],
            lastOp: 'delete',
            lastAt: 101,
            lastResult: other.result,
            jobId: 'other',
            jobs: [other, ...(result ? [{ jobId: 'mine', op: 'delete', result, at: 100 }] : [])]
          })
          return write(...args)
        }
      }, result)
      await confirm('delete')
      assert.match(await feedback(), result === 'ok' ? /已完成/ : result ? /失败/ : /未确认/)
    }
  })
  await t.test('restore boundary, reload, protected legacy branch and mount failure', async () => {
    await reset()
    assert.match(await page.innerText('[data-last]'), /加载历史.*完成/)
    await click('[data-op=restore]')
    const warning = await page.innerText('[data-warning]')
    assert.match(warning, /提交后.*样本.*保留|保留.*提交后.*样本/)
    assert.match(warning, /备份末尾之后.*容量和保留期/)
    assert.match(warning, /配置不变/)
    assert.doesNotMatch(warning, /暂停采集/)
    await click('[data-cancel]')
    await page.evaluate(() =>
      Object.assign(disk, {
        lastResult: 'failed',
        legacyBytes: 5000,
        legacyChanged: true,
        problem: 'backup_unavailable'
      })
    )
    await update()
    assert.match(await page.innerText('[data-last]'), /加载历史.*失败/)
    const status = await page.innerText('[data-storage]')
    assert.match(status, /旧版.*5 KB/)
    assert.match(status, /有变动/)
    assert.match(status, /备份.*挂载/)
    await page.evaluate(() => Object.assign(disk, { lastResult: 'ok', problem: '' }))
    await update()
    assert.match(await page.innerText('[data-last]'), /加载历史.*完成/)
    assert.doesNotMatch(await page.innerText('[data-storage]'), /不可用/)
  })
  await page.evaluate(() => dispose())
  assert.deepEqual(errors, [])
})
