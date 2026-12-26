import assert from 'node:assert/strict'
import { once } from 'node:events'
import { readFile } from 'node:fs/promises'
import { chromium } from 'playwright-core'
import { preview, fixture } from '../tools/preview.mjs'

const server = preview()
server.listen(0, '127.0.0.1')
await once(server, 'listening')
const origin = 'http://127.0.0.1:' + server.address().port
const browser = await chromium.launch({ channel: process.env.CHROME_CHANNEL || 'chrome', headless: true })
const errors = []
const check = async (page, what, timeout = 5000) => page.waitForFunction(what, null, { timeout })
async function open(width, scheme = 'light', route = 'overview', scale = 1) {
  const page = await browser.newPage({
    colorScheme: scheme,
    viewport: { width, height: 900 },
    isMobile: width <= 500,
    hasTouch: width <= 500,
    locale: 'zh-CN',
    timezoneId: 'Asia/Shanghai',
    reducedMotion: 'reduce'
  })
  page.setDefaultTimeout(4500)
  page.on('pageerror', (e) => errors.push(e.message))
  page.on('request', (r) => {
    if (!r.url().startsWith(origin) && !r.url().startsWith('blob:') && !r.url().startsWith('data:'))
      errors.push('external request ' + r.url())
  })
  await page.goto(origin + '/#' + route)
  await page.waitForSelector('#dashboard[aria-busy="false"]')
  assert.equal(await page.isVisible('#error'), false)
  if (scale !== 1) await page.addStyleTag({ content: 'html{font-size:' + scale * 100 + '%}' })
  return page
}
const waitAfter = async (page, selector) => {
  await Promise.all([page.waitForResponse((r) => r.url().includes('/data?')), page.click(selector)])
  await page.waitForSelector('#dashboard[aria-busy=false]')
}
async function audit(page) {
  await page.addScriptTag({ path: 'node_modules/axe-core/axe.min.js' })
  const failures = await page.evaluate(async () => {
    const r = await window.axe.run({
      runOnly: { type: 'tag', values: ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'best-practice'] }
    })
    return r.violations.map((v) => [v.id, v.nodes[0].target, v.nodes[0].failureSummary])
  })
  assert.deepEqual(failures, [])
}

try {
  const p = await open(1440)
  await audit(p)
  assert.equal(await p.locator('tbody tr').count(), 5)
  assert.equal(await p.locator('#ring circle').count(), 5)
  for (const key of ['hour', 'today', 'week', 'month', 'live']) {
    await waitAfter(p, '[data-range="' + key + '"]')
    assert.equal(await p.getAttribute('[data-range="' + key + '"]', 'aria-pressed'), 'true')
  }
  await p.click('[data-action="pause"]')
  assert.match(await p.innerText('#last-update'), /暂停/)
  await p.hover('#plot-area')
  await p.waitForSelector('#tooltip')
  await p.focus('#plot-area')
  await p.keyboard.press('Home')
  await p.keyboard.press('ArrowRight')
  assert.equal(await p.getAttribute('#plot-area', 'aria-valuenow'), '1')
  await p.keyboard.press('Escape')
  assert.ok(!(await p.isVisible('#tooltip')))
  await p.click('button[data-line="down"]')
  assert.equal(await p.locator('.curve').count(), 1)
  await p.click('button[data-line="up"]')
  assert.equal(await p.locator('.curve').count(), 1)
  await p.click('button[data-line="up"]')
  await p.click('#unit')
  assert.match(await p.innerText('#unit'), /bit\/s/)
  await p.selectOption('#metric', 'bytes')
  assert.ok(!/\/s/.test(await p.innerText('#unit')))
  await p.selectOption('#metric', 'speed')
  await p.selectOption('#share-mode', 'up')
  assert.match(await p.innerText('.ring-label'), /终端上传/)
  await p.click('[data-action=dates]')
  await p.click('[data-quick=yesterday]')
  const lower = await p.inputValue('#from')
  await p.fill('#to', lower)
  await p.click('#date-form [type=submit]')
  assert.ok(await p.isVisible('#invalid'))
  await p.click('[data-quick="24h"]')
  await waitAfter(p, '#date-form [type=submit]')
  assert.equal(await p.getAttribute('#calendar', 'aria-pressed'), 'true')
  await waitAfter(p, '#all')
  assert.equal(await p.locator('tbody tr').count(), 12)
  await p.fill('#search', 'iPhone')
  assert.equal(await p.locator('tbody tr').count(), 1)
  await waitAfter(p, '.entry')
  assert.equal(await p.innerText('#heading'), 'iPhone')
  assert.equal(await p.locator('#ring circle').count(), 2)
  await waitAfter(p, '.back')
  await p.click('[data-sort="up"]')
  assert.equal(await p.getAttribute('th[aria-sort]', 'aria-sort'), 'descending')
  await waitAfter(p, '#links button:nth-child(2)')
  assert.equal(await p.innerText('#heading'), 'br-lan')
  await waitAfter(p, '#navigation [data-view=interfaces]')
  assert.equal(await p.locator('tbody tr').count(), 4)
  await p.click('[data-action="sidebar"]')
  assert.ok(!(await p.isVisible('.sidebar')))
  await p.click('[data-action="sidebar"]')
  for (const key of ['series', 'devices', 'interfaces']) {
    await p.click('[data-action=export]')
    const [download] = await Promise.all([p.waitForEvent('download'), p.click('[data-save=' + key + ']')])
    const contents = await readFile(await download.path(), 'utf8')
    assert.ok(contents.includes('下载 (B)') && contents.includes('上传 (B)'))
    assert.ok(contents.split('\r\n').length > 3)
  }
  await p.close()
  console.log('filters, dates, keyboard, curves, drill-down, sorting and three CSV exports passed')
  for (const [width, scheme, scale] of [
    [320, 'dark', 1],
    [375, 'light', 1],
    [390, 'light', 1],
    [430, 'dark', 1],
    [640, 'dark', 1],
    [681, 'light', 1],
    [768, 'light', 1],
    [820, 'dark', 1],
    [899, 'light', 1],
    [900, 'dark', 1],
    [1024, 'light', 1],
    [1055, 'light', 1],
    [1280, 'dark', 1],
    [1440, 'light', 1],
    [390, 'light', 1.5],
    [390, 'light', 2],
    [1440, 'dark', 2]
  ]) {
    const page = await open(width, scheme, 'devices', scale)
    const issues = await page.evaluate(() => {
      const widgets = [...document.querySelectorAll('a,button,select,input')].filter(
        (e) => !e.classList.contains('skip') && e.offsetWidth > 0
      )
      const small =
        innerWidth < 900
          ? widgets
              .filter((e) => e.offsetWidth < 44 || e.offsetHeight < 44)
              .map((e) => e.outerHTML.slice(0, 70))
          : []
      const overflow = document.documentElement.scrollWidth - innerWidth
      return { small, overflow }
    })
    if (issues.overflow || issues.small.length) errors.push([width, scale, issues])
    if ([320, 390, 820, 1280].includes(width) && scale === 1) await audit(page)
    if (width === 390 && scale === 1) {
      await page.tap('#tabs [data-view="overview"]')
      await page.waitForSelector('#all')
      await page.tap('#plot-area')
      assert.ok(await page.isVisible('#tooltip'))
      await page.tap('#calendar')
      await page.waitForSelector('#dates')
      await page.tap('#dates [data-action=close]')
      await page.tap('.mobile-info')
      assert.ok(await page.isVisible('#about'))
      assert.equal(
        await page.locator('#help a').getAttribute('href'),
        '/cgi-bin/luci/admin/status/wrtflow/settings'
      )
      await page.tap('#about .primary')
    }
    await page.close()
  }
  console.log('responsive layouts, touch targets and accessibility checked')
  const page = await open(1280)
  await page.route('**/data?*', (route) => {
    const d = fixture(new URL(route.request().url()).searchParams)
    d.rows[0].name = '<script>hello</script>'
    return route.fulfill({ json: d })
  })
  await waitAfter(page, '[data-range=hour]')
  assert.match(await page.innerText('#rows'), /<script>/)
  assert.equal(await page.locator('#rows script').count(), 0)
  await page.unrouteAll({ behavior: 'wait' })
  await page.route('**/data?*', (route) => route.fulfill({ status: 403, body: '' }))
  await page.click('[data-range=week]')
  await page.waitForSelector('#error')
  assert.ok(!(await page.isVisible('#dashboard')))
  await page.close()
  assert.deepEqual(errors, [])
  console.log('untrusted names and expired session passed')
} finally {
  await browser.close()
  server.close()
}
