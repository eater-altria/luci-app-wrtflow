import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import { buildSync } from 'esbuild'
import { chromium } from 'playwright-core'

const html = readFileSync('web/index.html', 'utf8')
const bundle = buildSync({
  stdin: {
    contents: `export { distribution, help } from './web/panels.js'
      export { displayData } from './web/display.js'`,
    resolveDir: process.cwd()
  },
  bundle: true,
  write: false,
  globalName: 'panels'
})
const browser = await chromium.launch({
  channel: process.env.CHROME_CHANNEL || 'chrome',
  args: ['--disable-background-networking']
})
async function pageFor(colorScheme) {
  const page = await browser.newPage({
    offline: true,
    viewport: { width: 320, height: 800 },
    hasTouch: true,
    colorScheme
  })
  await page.setContent(
    html.match(/<section class="panel distribution"[\s\S]*?<\/section>/)[0] +
      html.match(/<dialog id="about"[\s\S]*?<\/dialog>/)[0]
  )
  await page.addStyleTag({ path: 'web/style.css' })
  await page.addScriptTag({ content: bundle.outputFiles[0].text })
  await page.evaluate(() => {
    window.hits = []
    const slices = document.querySelector('#slices')
    slices.addEventListener('click', (e) => {
      const button = e.target.closest('button[data-target]')
      if (button) hits.push(button.dataset.target)
    })
    window.draw = (share = 'all', target = 'wan', privacy = false, count = 6) => {
      const s = { view: 'overview', target, share, privacy }
      const rows = Array.from({ length: count }, (_, i) => ({
        key: 'd:' + i,
        name: 'fixture-' + i,
        role: 'device',
        down: 6 - i,
        up: i + 1
      }))
      const d = panels.displayData(s, {
        rows,
        total: { down: 10, up: 10 },
        wan: 'fixture-wan',
        lan: 'fixture-lan',
        relays: ['fixture-relay']
      })
      panels.distribution(s, d)
      panels.help(d)
    }
    draw('down')
  })
  return page
}

// Exercise painted strokes rather than the rectangular SVG bounding box.
async function point(page, fraction) {
  const box = await page.locator('#ring svg').boundingBox()
  const a = 2 * Math.PI * fraction
  return [box.x + box.width * (0.5 + 0.42 * Math.sin(a)), box.y + box.height * (0.5 - 0.42 * Math.cos(a))]
}
try {
  for (const scheme of ['light', 'dark']) {
    await test('ring forwards only device clicks to its current legend · ' + scheme, async (t) => {
      const page = await pageFor(scheme)
      t.after(() => page.close())
      const hits = () => page.evaluate(() => window.hits)
      const label = page.locator('.ring-label small')
      await page.addScriptTag({ path: 'node_modules/axe-core/axe.min.js' })
      const violations = await page.evaluate(async () => {
        const results = await window.axe.run('#breakdown', {
          runOnly: { type: 'tag', values: ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa'] }
        })
        return results.violations.map((v) => v.id)
      })
      assert.deepEqual(violations, [])
      const first = await point(page, 0.1)
      await page.mouse.move(...first)
      assert.equal(await label.textContent(), 'fixture-0')
      await page.mouse.click(...first)
      assert.deepEqual(await hits(), ['d:0'])
      await page.mouse.move(...(await point(page, 0.94)))
      assert.equal(await label.textContent(), '其他 2 台')
      await page.mouse.click(...(await point(page, 0.94)))
      await page.locator('#ring svg').click()
      assert.deepEqual(await hits(), ['d:0'])
      await page.evaluate(() => draw('up', 'wan', true))
      assert.doesNotMatch(await page.locator('#ring').innerHTML(), /fixture-|d:\d/)
      assert.doesNotMatch(await page.locator('#help').textContent(), /fixture-/)
      await page.touchscreen.tap(...(await point(page, 0.36)))
      assert.deepEqual(await hits(), ['d:0', 'd:4'])
      const legend = page.locator('#slices button').first()
      await legend.focus()
      assert.equal(await label.textContent(), await legend.locator('.truncate').textContent())
      await page.evaluate(() => draw('up', 'wan', true))
      assert.equal(await legend.evaluate((b) => document.activeElement === b), true)
      assert.equal(await label.textContent(), await legend.locator('.truncate').textContent())
      await legend.press('Enter')
      assert.deepEqual(await hits(), ['d:0', 'd:4', 'd:5'])
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
      await page.evaluate(() => draw('all', 'd:0'))
      await page.mouse.move(...(await point(page, 0.25)))
      assert.equal(await label.textContent(), '下载')
      await page.touchscreen.tap(...(await point(page, 0.75)))
      await page.evaluate(() => draw('all', 'wan', false, 0))
      await page.touchscreen.tap(...(await point(page, 0.25)))
      assert.deepEqual(await hits(), ['d:0', 'd:4', 'd:5'])
    })
    await test('help reflects effective settings and unknown values · ' + scheme, async (t) => {
      const page = await pageFor(scheme)
      t.after(() => page.close())
      await page.evaluate(() => document.querySelector('#about').showModal())
      const help = page.locator('#help')
      const show = async (data) => {
        await page.evaluate((d) => panels.help(d), data)
        return help.innerText()
      }
      const current = await show({
        interval: 7,
        saveMinutes: 43,
        days: 21,
        wan: 'fixture-wan',
        lan: 'fixture-lan'
      })
      assert.match(current, /7 秒/)
      assert.match(current, /43 分钟/)
      assert.match(current, /21 天/)
      assert.match(current, /去重/)
      assert.match(current, /多.*端口/)
      assert.doesNotMatch(current, /fixture-|只统计|5 秒采样|15 分钟|1,000,000/)
      assert.ok(await help.evaluate((el) => el.scrollWidth <= el.clientWidth))
      for (const data of [null, {}, { interval: 0, saveMinutes: -1, days: '<img>' }]) {
        const text = await show(data)
        assert.match(text, /采样间隔未知/)
        assert.match(text, /保存间隔未知/)
        assert.doesNotMatch(text, /90 天|NaN|undefined/)
        assert.equal(await help.locator('img').count(), 0)
      }
      assert.match(await show({ interval: 1 }), /1 秒[\s\S]*保存间隔未知/)
      assert.match(await show({ saveMinutes: 1440 }), /采样间隔未知[\s\S]*1440 分钟/)
    })
  }
} finally {
  await browser.close()
}
