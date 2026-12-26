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
    if (action === '[type=submit]') await page.check('[name=confirmCleanup]')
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

for (const scheme of ['light', 'dark']) {
  test('MQTT setup, masked edits and recovery at 320px ' + scheme, async (t) => {
    const page = await fixture(t, scheme)
    page.setDefaultTimeout(2500)
    await page.evaluate(async () => {
      controller.abort()
      ctx.signal = new AbortController().signal
      ctx.config = async () => ({})
      ctx.toast = (message) => (window.feedback = message)
      ctx.read = async () => ({ revision: server, ...window.extra })
      ctx.save = async (_, c) => {
        saved.push(c)
        return { ...c, mqtt: { ...c.mqtt, url: '********', username: '********', password: '********' } }
      }
      await feature.mount(document.querySelector('#root'), ctx)
    })
    const root = page.locator('#root')
    const addr = page.locator('[name=mqttURL]')
    const output = page.locator('[data-mqtt-note]')
    const text = await root.innerText()
    for (const phrase of [
      'mqtt://',
      ':1883',
      'mqtts://',
      ':8883',
      '明文',
      '8123',
      'homeassistant',
      'WRTFlow',
      '独立',
      '首次'
    ])
      assert.ok(text.includes(phrase), phrase)
    assert.equal(await page.inputValue('[name=entities]'), 'wan')
    assert.equal(await page.isChecked('[name=cleanup]'), false)
    assert.equal(await page.isVisible('[name=cleanup]'), false)
    assert.equal(await page.isChecked('[name=mqtt]'), false)
    await page.check('[name=mqtt]')
    await page.check('[name=discovery]')
    await addr.fill('mqtt://example.invalid:1883')
    assert.match(await page.locator('[data-transport]').innerText(), /明文/)
    await page.fill('[name=username]', 'fixture-account')
    await page.fill('[name=password]', 'fixture-value')
    await page.evaluate(() => refresh())
    assert.equal(await addr.inputValue(), 'mqtt://example.invalid:1883')
    for (const field of ['mqttURL', 'password', 'username'])
      assert.equal(await page.getAttribute('[name=' + field + ']', 'type'), 'password')
    const save = page.locator('[data-mqtt-save]')
    const summary = page.locator('[data-mqtt-cleanup] summary')
    await summary.click()
    await page.check('[name=cleanup]')
    await summary.click()
    assert.ok(await page.isVisible('[data-cleanup-alert]'))
    await save.click()
    assert.equal(await page.evaluate(() => saved.length), 0)
    assert.match(await output.innerText(), /首次/)
    await page.uncheck('[name=cleanup]')
    await summary.click()
    for (const invalid of [
      'mqtt://example.invalid',
      'mqtt://example.invalid:0',
      'mqtt://example.invalid:1883/path',
      'mqtt://example.invalid:1883?x',
      'mqtt://user@example.invalid:1883',
      'http://example.invalid:8123'
    ]) {
      await addr.fill(invalid)
      await save.click()
      assert.equal(await page.evaluate(() => saved.length), 0)
      assert.match(await output.innerText(), /地址|端口/)
      assert.doesNotMatch(await root.innerText(), /example.invalid|fixture-/)
    }
    await addr.fill('mqtts://example.invalid:8883')
    assert.match(await page.locator('[data-transport]').innerText(), /TLS/)
    for (const checkbox of await page.locator('[name^=metric_]').all()) await checkbox.uncheck()
    await save.click()
    assert.match(await output.innerText(), /至少.*指标/)
    await page.check('[name=metric_traffic]')
    await save.focus()
    await page.keyboard.press('Enter')
    await page.waitForFunction(() => saved.length === 1)
    assert.deepEqual(await page.evaluate(() => [saved[0].mqtt, saved[0].entities, saved[0].metrics]), [
      {
        enabled: true,
        url: 'mqtts://example.invalid:8883',
        id: 'wrtflow',
        username: 'fixture-account',
        password: 'fixture-value',
        discovery: true,
        cleanup: false
      },
      ['wan'],
      ['traffic']
    ])
    assert.match(await output.innerText(), /已保存.*自动发现/)
    assert.equal(await addr.inputValue(), '********')
    assert.doesNotMatch(await root.innerHTML(), /example.invalid|fixture-/)
    await page.evaluate(async () => {
      window.extra = { status: { mqtt: { ok: false, at: 1 } } }
      await refresh()
    })
    assert.match(await page.innerText('[role=status]'), /证书/)
    await addr.focus()
    await page.keyboard.type('mqtt://[fd00::1]:1883')
    await save.click()
    assert.equal(await page.evaluate(() => saved.length), 1)
    assert.match(await output.innerText(), /重新填写.*密码/)
    await page.fill('[name=password]', 'fixture-replacement')
    await save.click()
    assert.equal(await page.evaluate(() => saved.length), 1)
    assert.match(await output.innerText(), /重新填写.*用户名/)
    await page.fill('[name=username]', 'fixture-account')
    await save.click()
    assert.deepEqual(
      await page.evaluate(() => [saved[1].mqtt.url, saved[1].mqtt.password, saved[1].mqtt.username]),
      ['mqtt://[fd00::1]:1883', 'fixture-replacement', 'fixture-account']
    )
    for (const key of ['username', 'password', 'mqttURL'])
      assert.equal(await page.inputValue('[name=' + key + ']'), '********')
    await save.click()
    assert.deepEqual(
      await page.evaluate(() => [saved[2].mqtt.url, saved[2].mqtt.password, saved[2].mqtt.username]),
      ['********', '********', '********']
    )
    await summary.focus()
    await page.keyboard.press('Space')
    assert.ok(await page.isVisible('[name=cleanup]'))
    assert.ok(
      await page.evaluate(
        () =>
          document.documentElement.scrollWidth <= innerWidth &&
          [
            ...document.querySelectorAll('[data-mqtt-save], [data-mqtt-cleanup] summary, [name=mqttURL]')
          ].every((el) => el.offsetHeight >= 44 && el.offsetWidth >= 44)
      )
    )
    await page.evaluate(async () => {
      ctx.privacy = true
      await refresh()
    })
    assert.equal(await addr.count(), 0)
    assert.doesNotMatch(await root.innerHTML(), /fixture-|example.invalid|fd00|wrtflow/i)
  })
}

async function maskedEditor(t, scheme) {
  const page = await fixture(t, scheme)
  page.setDefaultTimeout(3000)
  await page.evaluate(async () => {
    controller.abort()
    ctx.signal = new AbortController().signal
    ctx.config = async () => ({
      mqtt: { id: 'boxA', enabled: true, url: '********', username: '********', password: '********' }
    })
    ctx.read = async () => ({ revision: server })
    await feature.mount(document.querySelector('#root'), ctx)
  })
  return page
}

test('MQTT changing to plaintext never retains masked account after clearing password', async (t) => {
  const page = await maskedEditor(t, 'light')
  await page.fill('[name=mqttURL]', 'mqtt://example.invalid:1883')
  await page.fill('[name=password]', '')
  await page.click('[data-mqtt-save]')
  assert.equal(await page.evaluate(() => saved.length), 0)
  assert.match(await page.innerText('[data-mqtt-note]'), /重新填写.*用户名/)
  await page.fill('[name=username]', '')
  await page.click('[data-mqtt-save]')
  assert.deepEqual(await page.evaluate(() => [saved[0].mqtt.username, saved[0].mqtt.password]), ['', ''])
})

test('MQTT disabling cancels deletion and keeps retained messages', async (t) => {
  const page = await maskedEditor(t, 'dark')
  await page.click('[data-mqtt-cleanup] summary')
  await page.check('[name=cleanup]')
  await page.uncheck('[name=mqtt]')
  assert.equal(await page.isChecked('[name=cleanup]'), false)
  assert.ok(await page.isDisabled('[name=cleanup]'))
  assert.equal(await page.isVisible('[data-cleanup-alert]'), false)
  assert.match(await page.innerText('form'), /不会删除.*保留消息/)
  await page.click('[data-mqtt-save]')
  assert.deepEqual(await page.evaluate(() => [saved[0].mqtt.enabled, saved[0].mqtt.cleanup]), [
    false,
    false
  ])
  assert.match(await page.innerText('[data-mqtt-note]'), /不会删除.*保留消息/)
})

for (const key of ['username', 'password'])
  test('MQTT cleanup requires unchanged ' + key + ' and fresh confirmation', async (t) => {
    const page = await maskedEditor(t, 'dark')
    await page.click('[data-mqtt-cleanup] summary')
    await page.check('[name=cleanup]')
    await page.fill('[name=' + key + ']', 'fixture-edit')
    await page.click('[data-mqtt-save]')
    assert.equal(await page.evaluate(() => saved.length), 0)
    assert.match(await page.innerText('[data-mqtt-note]'), /单独保存.*用户名.*密码/)
    await page.fill('[name=' + key + ']', '********')
    await page.click('[data-mqtt-save]')
    assert.equal(await page.evaluate(() => saved.length), 0)
    const confirm = page.locator('[name=confirmCleanup]')
    await confirm.check()
    await page.uncheck('[name=cleanup]')
    await page.check('[name=cleanup]')
    assert.equal(await confirm.isChecked(), false)
    await confirm.focus()
    await page.keyboard.press('Space')
    await page.click('[data-mqtt-save]')
    assert.deepEqual(
      await page.evaluate(() => saved.map((c) => [c.mqtt.cleanup, c.mqtt.username, c.mqtt.password])),
      [[true, '********', '********']]
    )
  })

for (const scheme of ['light', 'dark'])
  test('MQTT compact guide at 320px ' + scheme, async (t) => {
    const page = await maskedEditor(t, scheme)
    const guide = page.locator('.wi-guide')
    const height = (await guide.boundingBox()).height
    t.diagnostic('guide height ' + height)
    assert.ok(height <= 180)
    assert.ok(await page.isVisible('[name=mqttURL]'))
    const summary = guide.locator('summary')
    assert.ok((await summary.boundingBox()).height >= 44)
    await summary.focus()
    await page.keyboard.press('Enter')
    assert.match(await guide.innerText(), /明文会暴露账号、密码和指标/)
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), 320)
    await page.keyboard.press('Space')
    assert.equal((await guide.boundingBox()).height, height)
  })

test('MQTT historical review rejects draft credentials', async (t) => {
  const page = await fixture(t)
  const review = page.getByText('我已核查并处理历史主题')
  for (const key of ['username', 'password']) {
    await page.fill('[name=' + key + ']', 'fixture-edit')
    await review.click()
    assert.equal(await page.evaluate(() => writes.length), 0)
    await page.fill('[name=' + key + ']', '')
  }
  await review.click()
  assert.deepEqual(await page.evaluate(() => writes), [{ ref: 'a'.repeat(32), confirm: 'verified' }])
})

for (const scheme of ['light', 'dark']) {
  test('MQTT cleanup consumes confirmation on every save and scope change ' + scheme, async (t) => {
    const page = await maskedEditor(t, scheme)
    const confirm = page.locator('[name=confirmCleanup]')
    await page.click('[data-mqtt-cleanup] summary')
    await page.check('[name=cleanup]')
    await confirm.check()
    await page.click('[data-mqtt-save]')
    assert.equal(await page.evaluate(() => saved.length), 1)
    await page.fill('[name=entities]', 'wan, i:extra')
    await page.click('[type=submit]')
    assert.equal(await page.evaluate(() => saved.length), 1)
    assert.ok(await confirm.isVisible())
    assert.equal(await confirm.isChecked(), false)
    assert.match(await page.innerText('[data-mqtt-note]'), /确认删除/)
    await confirm.check()
    await page.uncheck('[name=metric_quality]')
    assert.equal(await confirm.isChecked(), false)
    await page.click('[data-mqtt-save]')
    assert.equal(await page.evaluate(() => saved.length), 1)
    await confirm.check()
    await page.click('[type=submit]')
    assert.deepEqual(await page.evaluate(() => saved.map((c) => c.entities)), [['wan'], ['wan', 'i:extra']])
    assert.equal(await confirm.isChecked(), false)
    await page.click('[data-mqtt-save]')
    assert.equal(await page.evaluate(() => saved.length), 2)
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), 320)
    await page.evaluate(async () => {
      ctx.writable = false
      await refresh()
    })
    assert.equal(await confirm.count(), 0)
    await page.evaluate(() => document.querySelector('form').requestSubmit())
    assert.equal(await page.evaluate(() => saved.length), 2)
  })

  test('MQTT cleanup consumes confirmation on forbidden and preserves draft ' + scheme, async (t) => {
    const page = await maskedEditor(t, scheme)
    await page.evaluate(() => {
      window.denied = true
      ctx.save = async (_, c) => {
        saved.push(c)
        if (denied) throw Error('forbidden')
        return c
      }
    })
    await page.fill('[name=entities]', 'wan, i:extra')
    await page.click('[data-mqtt-cleanup] summary')
    await page.check('[name=cleanup]')
    const confirm = page.locator('[name=confirmCleanup]')
    await confirm.check()
    await page.click('[type=submit]')
    assert.equal(await page.evaluate(() => saved.length), 1)
    assert.equal(await confirm.isChecked(), false)
    assert.ok(await page.isChecked('[name=cleanup]'))
    assert.equal(await page.inputValue('[name=entities]'), 'wan, i:extra')
    await page.evaluate(() => {
      window.denied = false
    })
    await page.click('[data-mqtt-save]')
    assert.equal(await page.evaluate(() => saved.length), 1)
    await confirm.focus()
    await page.keyboard.press('Space')
    await page.click('[data-mqtt-save]')
    assert.equal(await page.evaluate(() => saved.length), 2)
    assert.equal(await page.evaluate(() => JSON.stringify(saved[0]) === JSON.stringify(saved[1])), true)
  })
}
