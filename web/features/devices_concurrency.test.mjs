import { test } from 'node:test'
import assert from 'node:assert/strict'
import { chromium } from 'playwright-core'
import { buildSync } from 'esbuild'
import { livePreview } from '../../tools/preview-live.mjs'

const launch = () =>
  chromium.launch({
    channel: process.env.CHROME_CHANNEL || 'chrome',
    args: ['--disable-background-networking']
  })
const key = (i) => 'd:02:20:26:00:00:' + String(i).padStart(2, '0')
const method = (r) =>
  r.url().endsWith('/api')
    ? JSON.parse(new URLSearchParams(r.request().postData()).get('request')).method
    : ''
test('device edits in two browser sessions against the Go preview', async (t) => {
  const server = await livePreview({ count: 8 })
  t.after(() => server.stop())
  const browser = await launch()
  t.after(() => browser.close())
  const pages = await Promise.all(
    [1, 2].map(() =>
      browser.newPage({ viewport: { width: 320, height: 780 }, hasTouch: true, isMobile: true })
    )
  )
  const [a, b] = pages
  async function open(p, i) {
    p.setDefaultTimeout(14000)
    await p.goto('about:blank')
    await p.goto(server.base + '/#devices/' + key(i))
    await p.click('.dv-edit summary')
  }
  async function submit(p) {
    const result = p.waitForResponse((r) => r.url().endsWith('/manage'))
    await p.click('.dv-edit form button')
    return (await result).json()
  }
  async function poll(p) {
    await p.waitForResponse((r) => method(r) === 'devices.detail')
    await p.waitForResponse((r) => method(r) === 'alerts.history')
  }
  for (const lost of [false, true])
    await t.test(
      'a post-submit edit equal to the old baseline survives polling and ' +
        (lost ? 'lost acknowledgement' : 'acknowledgement'),
      async () => {
        await open(a, 4)
        let release, arrived
        const gate = new Promise((resolve) => {
          release = resolve
        })
        const ready = new Promise((resolve) => {
          arrived = resolve
        })
        await a.route(
          '**/manage',
          async (route) => {
            const response = await route.fetch()
            arrived()
            await gate
            if (lost) await route.abort('failed')
            else await route.fulfill({ response })
          },
          { times: 1 }
        )
        const note = '[name=note]'
        let writes = 0
        const count = (r) => {
          if (r.url().endsWith('/manage')) writes++
        }
        a.on('request', count)
        const saved = lost
          ? a.waitForEvent('requestfailed', (r) => r.url().endsWith('/manage'))
          : a.waitForResponse((r) => r.url().endsWith('/manage'))
        await a.fill(note, 'draft-A')
        await a.click('.dv-edit form button')
        let during
        try {
          await ready
          await a.fill(note, '')
          await poll(a)
          during = await a.inputValue(note)
        } finally {
          release()
        }
        if (lost) await saved
        else assert.ok((await (await saved).json()).data)
        await poll(a)
        assert.equal(writes, 1)
        a.off('request', count)
        assert.deepEqual([during, await a.inputValue(note)], ['', ''])
        assert.ok((await submit(a)).data)
        await open(b, 4)
        assert.equal(await b.inputValue(note), '')
      }
    )
  await t.test('clearing a submitted note survives a rejected write and a later poll', async () => {
    await Promise.all(pages.map((p) => open(p, 5)))
    const note = '[name=note]'
    await a.fill(note, 'draft A')
    let release, arrived
    const gate = new Promise((resolve) => {
      release = resolve
    })
    const ready = new Promise((resolve) => {
      arrived = resolve
    })
    await a.route(
      '**/manage',
      async (route) => {
        arrived()
        await gate
        await route.continue()
      },
      { times: 1 }
    )
    const first = submit(a)
    try {
      await ready
      await a.fill(note, '')
      await b.fill(note, 'saved B')
      assert.ok((await submit(b)).data)
    } finally {
      release()
    }
    assert.equal((await first).error, 'device_changed')
    await poll(a)
    assert.equal(await a.inputValue(note), '')
    assert.match(await a.innerText('.dv-conflict'), /saved B/)
    assert.ok(await a.isDisabled('.dv-edit form button'))
    await poll(a)
    assert.equal(await a.inputValue(note), '')
    a.once('dialog', (d) => d.accept())
    const applied = a.waitForResponse('**/manage')
    await a.click('[data-overwrite]')
    assert.ok((await (await applied).json()).data)
    await open(b, 5)
    assert.equal(await b.inputValue(note), '')
  })
  await t.test('a dirty field survives refresh without overriding a saved change', async () => {
    await Promise.all(pages.map((p) => open(p, 1)))
    await a.fill('[name=note]', 'draft A')
    await b.fill('[name=note]', 'save B')
    assert.ok((await submit(b)).data)
    await poll(a)
    assert.equal(await a.inputValue('[name=note]'), 'draft A')
    assert.match(await a.innerText('.dv-edit'), /冲突/)
    assert.ok(await a.isDisabled('.dv-edit form button'))
    await open(b, 1)
    assert.equal(await b.inputValue('[name=note]'), 'save B')
    a.once('dialog', (d) => d.dismiss())
    await a.click('[data-overwrite]')
    assert.equal(await a.inputValue('[name=note]'), 'draft A')
    a.once('dialog', (d) => d.accept())
    const applied = a.waitForResponse((r) => r.url().endsWith('/manage'))
    await a.click('[data-overwrite]')
    assert.ok((await (await applied).json()).data)
    await open(b, 1)
    assert.equal(await b.inputValue('[name=note]'), 'draft A')
  })
  await t.test('independent fields rebase after polling', async () => {
    await Promise.all(pages.map((p) => open(p, 2)))
    await a.fill('[name=note]', 'note A')
    await b.fill('[name=group]', 'home B')
    assert.ok((await submit(b)).data)
    await poll(a)
    assert.equal(await a.inputValue('[name=group]'), 'home B')
    assert.ok((await submit(a)).data)
    await open(b, 2)
    assert.equal(await b.inputValue('[name=note]'), 'note A')
    assert.equal(await b.inputValue('[name=group]'), 'home B')
  })
  await t.test('server rejects a change made while the merge confirmation is open', async () => {
    await open(b, 1)
    await a.goto(server.base + '/#devices')
    await a.waitForFunction(() => document.querySelector('[data-manage]')?.textContent.includes('8'))
    await a.click('[data-manage]')
    for (const i of [0, 1]) {
      const selected = a.locator('[data-key="' + key(i) + '"]')
      if (!(await selected.count())) await a.click('[data-next]')
      await selected.check()
    }
    await a.click('.dv-management summary')
    await a.selectOption('[name=action]', 'merge')
    const ready = a.waitForEvent('dialog')
    const click = a.click('[data-apply]')
    const dialog = await ready
    try {
      await b.fill('[name=note]', 'updated during confirmation')
      assert.ok((await submit(b)).data)
    } catch (err) {
      await dialog.dismiss()
      throw err
    }
    const response = a.waitForResponse((r) => r.url().endsWith('/manage'))
    await dialog.accept()
    await click
    assert.equal((await (await response).json()).error, 'device_changed')
    await a.waitForFunction(() => document.querySelector('[data-apply]')?.disabled)
    assert.match(await a.innerText('.dv-management output'), /已选 2.*变化/)
    assert.match(await a.innerText('[data-manage]'), /8/)
    await open(b, 1)
    assert.equal(await b.inputValue('[name=note]'), 'updated during confirmation')
  })
  await t.test('a merged secondary retains its own draft', async () => {
    await open(a, 3)
    await a.fill('[name=note]', 'do not transfer')
    await b.goto(server.base + '/#devices')
    await b.waitForFunction(() => document.querySelector('[data-manage]')?.textContent.includes('8'))
    await b.click('[data-manage]')
    for (const i of [0, 3]) {
      const target = b.locator('[data-key="' + key(i) + '"]')
      if (!(await target.count())) await b.click('[data-next]')
      await target.check()
    }
    await b.click('.dv-management summary')
    await b.selectOption('[name=action]', 'merge')
    b.once('dialog', (d) => d.accept())
    const response = b.waitForResponse((r) => r.url().endsWith('/manage'))
    await b.click('[data-apply]')
    assert.ok((await (await response).json()).data)
    await poll(a)
    assert.equal(await a.inputValue('[name=note]'), 'do not transfer')
    assert.ok(await a.isVisible('[name=note]'))
    assert.ok(await a.isDisabled('.dv-edit form button'))
    assert.equal(await a.locator('[data-overwrite]:visible').count(), 0)
    assert.match(await a.innerText('.dv-edit'), /成员|归属/)
    await open(b, 0)
    assert.notEqual(await b.inputValue('[name=note]'), 'do not transfer')
  })
})

test('device management regressions', async (t) => {
  const browser = await launch()
  t.after(() => browser.close())
  const p = await browser.newPage({ offline: true, viewport: { width: 320, height: 780 } })
  p.setDefaultTimeout(3000)
  await p.setContent('<main></main>')
  for (const path of ['web/style.css', 'web/features/devices.css']) await p.addStyleTag({ path })
  await p.addScriptTag({
    content: buildSync({
      entryPoints: ['web/features/devices.js'],
      bundle: true,
      write: false,
      globalName: 'ui'
    }).outputFiles[0].text
  })
  await p.evaluate(
    (keys) => {
      window.rows = keys.map((key, i) => ({
        key,
        members: [key],
        revision: 'v' + i,
        name: 'device' + i,
        state: 'online',
        last: 100 - i,
        profile: { tags: ['A,B', 'C，D', 'E\\F'] }
      }))
      window.start = async (detail = false) => {
        window.dispose?.()
        window.writes = []
        window.invalidations = 0
        window.messages = []
        window.reads = []
        window.ctx = {
          writable: true,
          privacy: false,
          target: detail ? rows[0].key : 'devices',
          from: 100,
          to: 105,
          refresh: (f) => (window.poll = f),
          toast: (m) => messages.push(m),
          invalidateHistory: () => invalidations++,
          read: async (m, a) => {
            reads.push(a)
            return {
              devices: rows.slice(a.offset || 0, (a.offset || 0) + (a.limit || rows.length)),
              total: rows.length,
              catalog: 'abc',
              device: rows[0],
              periods: { selected: {} },
              series: []
            }
          },
          write: async (m, a) => {
            writes.push(a)
          }
        }
        window.dispose = ui.mount(document.querySelector('main'), ctx)
        await poll()
      }
    },
    Array.from({ length: 7 }, (_, i) => key(i))
  )
  await t.test('unknown discovery times do not display the Unix epoch', async () => {
    await p.evaluate(async () => {
      const old = rows[0]
      rows[0] = { ...old, first: 0, last: 0 }
      await start(true)
      rows[0] = old
    })
    const dates = await p
      .locator('.dv-kpis .dv-line')
      .evaluateAll((nodes) =>
        nodes
          .filter((n) => /首次发现|最后发现/.test(n.textContent))
          .map((n) => n.querySelector('strong').textContent)
      )
    assert.deepEqual(dates, ['—', '—'])
  })
  await t.test('an uncertain write followed by a different remote edit requires confirmation', async () => {
    await p.evaluate(async () => {
      await start(true)
      ctx.write = async (_, args) => {
        writes.push(args)
        if (writes.length === 1) {
          await new Promise((resolve) => (window.failWrite = resolve))
          throw Error('timeout')
        }
      }
    })
    await p.click('.dv-edit summary')
    await p.fill('[name=note]', 'first write')
    await p.click('form button')
    await p.fill('[name=note]', '')
    await p.evaluate(() => failWrite())
    await p.waitForFunction(() => messages.length > 0)
    await p.evaluate(async () => {
      await poll()
      const old = rows[0]
      rows[0] = { ...old, revision: 'remote', profile: { ...old.profile, note: 'someone else' } }
      await poll()
      rows[0] = old
    })
    assert.equal(await p.inputValue('[name=note]'), '')
    assert.ok(await p.isDisabled('form button'))
    assert.match(await p.innerText('.dv-conflict'), /someone else/)
    p.once('dialog', (d) => d.accept())
    await p.click('[data-overwrite]')
    assert.deepEqual(await p.evaluate(() => writes.map((w) => [w.profile.note, w.expected[rows[0].key]])), [
      ['first write', 'v0'],
      ['', 'remote']
    ])
  })
  await t.test('tag boundaries survive editor round trip', async () => {
    await p.evaluate(() => start(true))
    await p.click('.dv-edit summary')
    await p.fill('[name=tags]', (await p.inputValue('[name=tags]')) + ', new')
    await p.click('form button')
    assert.deepEqual(await p.evaluate(() => writes[0].profile.tags), ['A,B', 'C，D', 'E\\F', 'new'])
  })
  await t.test('memory-only save invalidates history and warns after reload', async () => {
    const result = await p.evaluate(async () => {
      await start()
      ctx.write = async () => {
        throw Error('state_not_saved')
      }
      document.querySelector('[data-manage]').click()
      document.querySelector('[data-key]').click()
      const before = reads.length
      document.querySelector('[data-apply]').click()
      await new Promise((r) => setTimeout(r, 10))
      return [
        invalidations,
        reads.length > before,
        messages.join(' '),
        document.querySelector('main').innerText
      ]
    })
    assert.deepEqual(result.slice(0, 2), [1, true])
    assert.match(result.join(' '), /内存.*未.*(写入|保存|持久化)/)
  })
  await t.test('membership changes block primary drafts and explicit discard is cancellable', async () => {
    await p.evaluate(() => start(true))
    await p.click('.dv-edit summary')
    await p.fill('[name=note]', 'primary draft')
    await p.evaluate(async () => {
      rows[0].members = [rows[0].key, rows[1].key]
      rows[0].revision = 'merged'
      await poll()
      document.querySelector('form').requestSubmit()
    })
    assert.ok(await p.isDisabled('form button'))
    assert.equal(await p.evaluate(() => writes.length), 0)
    p.once('dialog', (d) => d.dismiss())
    await p.click('[data-discard]')
    assert.equal(await p.inputValue('[name=note]'), 'primary draft')
    p.once('dialog', (d) => d.accept())
    await p.click('[data-discard]')
    assert.equal(await p.inputValue('[name=note]'), '')
    await p.fill('[name=note]', 'merged draft')
    await p.evaluate(async () => {
      rows[0].members = [rows[0].key]
      rows[0].revision = 'split'
      await poll()
    })
    assert.ok(await p.isDisabled('form button'))
    assert.equal(await p.inputValue('[name=note]'), 'merged draft')
  })
  await t.test('selection and batch input survive a changed or missing member', async () => {
    await p.evaluate(() => start())
    await p.click('[data-manage]')
    await p.locator('[data-key]').first().check()
    await p.click('.dv-management summary')
    await p.selectOption('[name=action]', 'group')
    await p.fill('[name=value]', 'batch draft')
    await p.evaluate(async () => {
      rows[0].revision = 'changed'
      await poll()
    })
    assert.ok(await p.isDisabled('[data-apply]'))
    assert.equal(await p.inputValue('[name=value]'), 'batch draft')
    await p.evaluate(async () => {
      const old = rows.shift()
      await poll()
      rows.unshift(old)
    })
    assert.match(await p.innerText('.dv-management output'), /已选 1.*变化/)
    assert.equal(await p.evaluate(() => writes.length), 0)
    await p.click('[data-clear]')
    assert.equal(await p.inputValue('[name=value]'), 'batch draft')
  })
  await t.test('mixed pages retry once and never publish a partial catalog', async () => {
    const result = await p.evaluate(async () => {
      await start()
      const queries = [],
        counts = []
      const all = Array.from({ length: 512 }, (_, i) => {
        const key =
          'd:02:00:00:00:' +
          Math.floor(i / 256)
            .toString(16)
            .padStart(2, '0') +
          ':' +
          (i % 256).toString(16).padStart(2, '0')
        return { ...rows[0], key, members: [key] }
      })
      ctx.read = async (_, a) => {
        queries.push(a.offset)
        return {
          devices: all.slice(a.offset, a.offset + a.limit),
          total: 512,
          catalog: queries.length === 1 ? 'v1' : 'v2'
        }
      }
      ctx.updateDevices = (data) => counts.push(Object.keys(data.names).length)
      await poll()
      const offsets = [...queries]
      ctx.read = async () => {
        throw Error('response_limit')
      }
      await poll()
      return [offsets, counts, document.querySelector('[role=status]').textContent]
    })
    assert.deepEqual(result.slice(0, 2), [[0, 128, 0, 128, 256, 384], [512]])
    assert.match(result[2], /大小限制/)
  })
  await t.test('conflict controls fit 320px in both themes', async () => {
    await p.addScriptTag({ path: 'node_modules/axe-core/axe.min.js' })
    await p.evaluate(() => start(true))
    await p.click('.dv-edit summary')
    await p.fill('[name=note]', 'draft')
    await p.evaluate(async () => {
      rows[0] = { ...rows[0], revision: 'race', profile: { ...rows[0].profile, note: '<&'.repeat(80) } }
      await poll()
    })
    assert.ok(await p.isVisible('[data-overwrite]'))
    for (const colorScheme of ['light', 'dark']) {
      await p.emulateMedia({ colorScheme })
      const result = await p.evaluate(async () => {
        const root = document.querySelector('.dv-panel')
        const audit = await axe.run(root, {
          runOnly: { type: 'tag', values: ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa'] }
        })
        return {
          overflow:
            root.scrollWidth > root.clientWidth || document.documentElement.scrollWidth > innerWidth,
          small: [...root.querySelectorAll('.dv-conflict button')].some(
            (x) => x.offsetWidth < 44 || x.offsetHeight < 44
          ),
          violations: audit.violations.map((v) => [v.id, v.nodes[0].failureSummary])
        }
      })
      assert.deepEqual(result, { overflow: false, small: false, violations: [] })
    }
  })
  await t.test('keyboard follows the same device through page changes', async () => {
    await p.evaluate(() => start())
    await p.click('[data-manage]')
    await p.locator('[data-open]').last().focus()
    await p.evaluate(async () => {
      rows[6].last = 999
      await poll()
    })
    assert.equal(await p.innerText('[data-page]'), '2 / 2')
    assert.match(await p.innerText(':focus'), /device5/)
    await p.evaluate(async () => {
      rows[5].archived = true
      await poll()
    })
    assert.ok(await p.evaluate(() => document.activeElement.matches('[data-manage],[data-open]')))
  })
})
