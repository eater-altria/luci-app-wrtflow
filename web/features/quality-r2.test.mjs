import assert from 'node:assert/strict'
import { build } from 'esbuild'
import { chromium } from 'playwright-core'

const bundle = await build({
  entryPoints: ['web/features/quality.js'],
  bundle: true,
  globalName: 'quality',
  write: false
})
const browser = await chromium.launch({
  channel: process.env.CHROME_CHANNEL || 'chrome',
  headless: true,
  args: ['--disable-background-networking']
})
try {
  for (const colorScheme of ['light', 'dark']) {
    const page = await browser.newPage({
      offline: true,
      colorScheme,
      viewport: { width: 320, height: 820 }
    })
    await page.setContent(
      '<html lang="zh-CN"><head><title>网络质量</title></head><body><main></main></body></html>'
    )
    for (const path of ['web/style.css', 'web/features/quality.css']) await page.addStyleTag({ path })
    await page.addScriptTag({ content: bundle.outputFiles[0].text })
    await page.addScriptTag({ path: 'node_modules/axe-core/axe.min.js' })
    await page.evaluate(async () => {
      const root = document.querySelector('main')
      const point = { id: 'same', kind: 'http', path: 'direct', samples: 1, rtt: 42, from: 100, to: 110 }
      const pub = { ...point, id: 'privateEcho', kind: 'publicip', series: 3 }
      window.saved = []
      window.ctx = {
        signal: new AbortController().signal,
        writable: true,
        privacy: false,
        zone: 'UTC',
        from: 1,
        to: 1000,
        toast() {},
        revision: () => 'v',
        refresh(fn) {
          window.reloadQuality = fn
        },
        read: async () => ({
          days: [],
          speeds: [],
          issues: [],
          running: false,
          revision: 'v',
          probes: [
            { ...point, family: 'ipv4' },
            { ...point, family: 'ipv6' },
            { ...point, ipv6: false },
            { ...pub, family: 'unknown', publicFamily: 'ipv6' }
          ],
          changes: ['pppoe', 'other', undefined].map((redialType) => ({
            at: 100,
            name: 'wan',
            kind: 'wan.redial',
            redialType,
            address: ''
          })),
          publicChanges: [
            { ...pub, at: 100, kind: 'baseline6' },
            { ...pub, at: 110, kind: 'changed6' }
          ],
          probeHistory: [{ ...point, series: 1 }, { ...point, series: 2, rtt: 83 }, pub],
          probeEvents: [],
          probeOldest: 100
        }),
        config: async () => ({ targets: [{ id: 'same', kind: 'http', url: '********' }] }),
        save: async (_, data, version) => {
          saved.push([data, version])
          return { ...data, targets: data.targets.map((x) => ({ ...x, url: '********' })) }
        }
      }
      await quality.mount(root, ctx)
    })
    const report = page.locator('.wq-report')
    for (const label of [
      'http · IPv4',
      'http · IPv6',
      'http · 地址族未知',
      '公网观测 · IPv6',
      'PPPoE 重拨',
      '普通重连',
      '协议未知',
      'IPv6 首次观测',
      'IPv6 公网地址变化'
    ])
      assert.ok((await report.textContent()).includes(label), label)
    assert.equal(await page.locator('[data-series] option').count(), 3)
    assert.equal(await page.locator('.wq-latency').count(), 0)
    await page.selectOption('[data-series]', '1')
    assert.match(await page.locator('[data-history=latency]').textContent(), /83 ms/)
    await page.selectOption('select[name=kind]', 'publicip')
    assert.equal(await page.inputValue('input[name=url]'), '')
    assert.ok(await page.isHidden('input[name=useProxy]'))
    await page.fill('input[name=url]', 'http://localhost')
    await page.click('button[type=submit]')
    assert.equal(await page.evaluate(() => saved.length), 0)
    assert.match(await page.innerText('.wq-admin [role=status]'), /HTTPS/)
    await page.fill('input[name=url]', 'https://echo.invalid/private')
    await page.click('button[type=submit]')
    assert.deepEqual(await page.evaluate(() => [saved.length, saved[0][0].targets[0].kind, saved[0][1]]), [
      1,
      'publicip',
      'v'
    ])
    assert.equal(await page.inputValue('input[name=url]'), '********')
    assert.ok(
      await page.evaluate(
        () =>
          document.documentElement.scrollWidth <= 320 &&
          [...document.querySelectorAll('button,input,select')].every(
            (e) => !e.offsetWidth || (e.offsetWidth >= 44 && e.offsetHeight >= 44)
          )
      )
    )
    const violations = await page.evaluate(async () =>
      (
        await axe.run({ runOnly: { type: 'tag', values: ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa'] } })
      ).violations.map((x) => [x.id, x.nodes[0].target])
    )
    assert.deepEqual(violations, [])
    await page.evaluate(() => {
      ctx.privacy = true
      reloadQuality()
    })
    await page.waitForSelector('.wq-report section')
    assert.doesNotMatch(
      await page.innerHTML('main'),
      /privateEcho|publicip|公网地址观测|echo.invalid|<form/
    )
    await page.close()
    console.log('PASS', colorScheme, 320)
  }
} finally {
  await browser.close()
}
