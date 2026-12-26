import { mkdir, writeFile, readFile } from 'node:fs/promises'
import assert from 'node:assert/strict'
import { chromium } from 'playwright-core'
import { buildFixture, livePreview } from '../tools/preview-live.mjs'
import { views } from '../web/views.js'

const contrast = process.env.REVIEW_CONTRAST === '1' ? await import('./platform-contrast.mjs') : null
const routes = [
  ...views.map(([k]) => k),
  'devices/d:02:20:26:00:00:00',
  'interfaces/i:ppp-demo',
  'devices+manage',
  'devices/d:02:20:26:00:00:00+edit',
  'services+edit',
  'quality+edit',
  'alerts+edit',
  'diagnostics+edit',
  'settings+confirm'
]
const sizes = [320, 375, 390, 430, 768, 1024, 1440, 1920]
const quick = process.env.QUICK === '1'
const bin = buildFixture()
const server = await livePreview({ count: 80, bin })
const browser = await chromium.launch({ channel: process.env.CHROME_CHANNEL || 'chrome' })
const dir = '.work/platform'
await mkdir(dir, { recursive: true })
const issues = []
const evidence = []
const pageErrors = []
const responses = []
const accessibility = []
const axe = await readFile('node_modules/axe-core/axe.min.js', 'utf8')
const nameOf = (route) => route.replace(/[:/]/g, '-')
async function visit(p, route) {
  await p.goto('about:blank')
  const [path, mode] = route.split('+')
  const target = path.split('/')[0]
  const data = p.waitForResponse(
    (r) =>
      target === 'devices' || target === 'interfaces' || target === 'overview'
        ? r.url().includes('/data?')
        : r.url().endsWith('/api'),
    { timeout: 10000 }
  )
  await p.goto(server.base + '/#' + path)
  await data
  await p.waitForFunction(
    () =>
      document.querySelector('#skeleton').hidden &&
      document.querySelector('#error').hidden &&
      document.querySelector('#dashboard').getAttribute('aria-busy') !== 'true'
  )
  if (target === 'devices') {
    await p.waitForFunction(() => document.querySelector('#device-extension').innerText.trim().length > 8)
    if (path.includes('/')) {
      await p.waitForFunction(() => {
        const panel = document.querySelector('#device-extension')
        const services = panel?.querySelector('.dv-related')
        return (
          panel?.querySelector('.dv-content .dv-kpis') &&
          services?.textContent.includes('关联告警') &&
          services.textContent.includes('所选时段服务') &&
          services.querySelectorAll('summary').length >= 2
        )
      })
    } else {
      await p.waitForFunction(() => /·\s*80$/.test(document.querySelector('[data-manage]')?.textContent))
      if (mode === 'manage') {
        await p.click('[data-manage]')
        await p.click('.dv-management summary')
        await p.click('.dv-management [data-next]')
        await p.waitForFunction(
          () =>
            document.querySelector('.dv-management [data-page]')?.textContent.startsWith('2 /') &&
            document.querySelectorAll('.dv-content [data-open]').length === 6 &&
            document.querySelectorAll('.dv-content [data-key]').length === 6 &&
            document.querySelector('.dv-management [data-apply]')?.offsetWidth > 0
        )
      }
    }
  }
  if (target === 'settings') await p.waitForSelector('[data-config=storage] fieldset:enabled')
  if (target === 'analytics') {
    await p.waitForSelector('.an-summary .an-cards')
    if (contrast) {
      // A new live sample changes today's two accessible names. Measure the AX
      // tree and the rendered DOM against the same report, including its heatmap.
      await p.waitForSelector('.an-hours [data-hour]')
      await p.click('#pause')
      assert.equal(await p.getAttribute('#pause', 'title'), '恢复刷新')
    }
  }
  if (target === 'overview') await p.waitForSelector('#plot-area svg')
  if (target === 'diagnostics') await p.waitForSelector('.wf-diag-chart')
  if (mode === 'edit') {
    const ready = {
      services: '[data-add]',
      quality: '.wq-targets',
      alerts: '[data-action=add]',
      diagnostics: 'textarea[name=local]',
      devices: '.dv-edit'
    }[target]
    await p.waitForSelector(ready, { state: 'attached' })
    await p.evaluate(() => document.querySelectorAll('details').forEach((d) => (d.open = true)))
    if (target === 'services') await p.click('[data-add]')
    if (target === 'quality') await p.getByRole('button', { name: '添加目标' }).click()
    if (target === 'alerts') {
      await p.click('[data-action=add]')
      await p.click('.al-rule [data-action=addCondition]')
    }
    await p.waitForSelector(
      {
        services: '[data-remove]',
        quality: '.wq-targets input',
        alerts: '.al-rule input',
        diagnostics: 'textarea[name=local]',
        devices: '.dv-edit [name=note]'
      }[target]
    )
  }
  if (mode === 'confirm') {
    await p.click('[data-op=maintain]')
    await p.waitForSelector('dialog[open] [data-confirm]')
    assert.ok(await p.locator('dialog[open] [data-cancel]').evaluate((el) => el === document.activeElement))
  }
  await p.evaluate(() => new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r))))
}
try {
  for (const theme of ['light', 'dark']) {
    const context = await browser.newContext({
      colorScheme: theme,
      timezoneId: 'Asia/Shanghai',
      reducedMotion: 'reduce',
      bypassCSP: true
    })
    const p = await context.newPage()
    p.setDefaultTimeout(7000)
    p.on('pageerror', (e) => pageErrors.push(e.message))
    p.on('response', async (r) => {
      if (r.url().endsWith('/api')) {
        try {
          const body = await r.json()
          if (body.error)
            responses.push([
              p.url(),
              new URLSearchParams(r.request().postData()).get('request'),
              body.error
            ])
        } catch {}
      }
    })
    for (const route of routes) {
      await p.setViewportSize({ width: 1440, height: 980 })
      try {
        await visit(p, route)
      } catch (error) {
        issues.push({
          route,
          theme,
          problem: error.message,
          body: (await p.locator('body').innerText()).slice(-320)
        })
        await p.goto('about:blank')
        continue
      }
      const text = (await p.locator('body').innerText()).trim()
      console.log(theme, route, text.length, text.replace(/\n/g, ' ').slice(-90))
      if (
        text.includes('读取失败') ||
        text.includes('无法读取') ||
        text.includes('加载失败') ||
        text.includes('正在读取设备') ||
        text.includes('读取状态失败') ||
        text.includes('undefined') ||
        text.includes('[object Object]') ||
        text.includes('NaN')
      )
        issues.push({ route, theme, problem: 'unexpected state', text: text.slice(-400) })
      for (const width of quick ? [320, 1440] : sizes) {
        const height = width < 600 ? 800 : 980
        await p.setViewportSize({ width, height })
        await p.evaluate(() => new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r))))
        if (route === 'devices' && width === 320) {
          await p.focus('[data-manage]')
          const order = []
          for (let i = 0; i < 3; i++) {
            if (i) await p.keyboard.press('Tab')
            order.push(
              await p.evaluate(() => {
                const el = document.activeElement,
                  rect = el.getBoundingClientRect()
                return [el.name, Math.round(rect.y + scrollY), Math.round(rect.x)]
              })
            )
          }
          if (
            order.some(
              (v, i) =>
                i > 0 &&
                (v[1] < order[i - 1][1] - 5 ||
                  (Math.abs(v[1] - order[i - 1][1]) <= 5 && v[2] < order[i - 1][2]))
            )
          )
            issues.push({ theme, route, width, problem: 'tab sequence', order })
          await p.evaluate(() => {
            document.activeElement.blur()
            scrollTo(0, 0)
          })
        }
        if (route === 'settings+confirm') {
          const box = await p.locator('dialog[open] [data-confirm]').boundingBox()
          if (!box || box.y < 0 || box.y + box.height > height)
            issues.push({ theme, route, width, problem: 'confirmation not visible', box })
        }
        if (!quick && ([320, 1440].includes(width) || process.env.FULL_AXE === '1')) {
          if (contrast) await p.mouse.move(0, 0)
          if (!(await p.evaluate(() => typeof window.axe === 'object')))
            await p.addScriptTag({ content: axe })
          const { violations, incomplete, passes } = await p.evaluate(async () => {
            const result = await window.axe.run(document, {
              runOnly: { type: 'tag', values: ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa'] }
            })
            const summarize = (list) =>
              list.map((x) => ({
                id: x.id,
                impact: x.impact,
                count: x.nodes.length,
                nodes: x.nodes.map((n) => [n.target, n.failureSummary])
              }))
            return {
              violations: summarize(result.violations),
              incomplete: summarize(result.incomplete),
              passes: result.passes.length
            }
          })
          accessibility.push({ theme, route, width, violations, incomplete, passes })
          if (violations.length) issues.push({ theme, route, width, violations })
        }
        const info = await p.evaluate(() => {
          const clips = []
          for (const el of document.querySelectorAll(
            'article,section,h1,h2,h3,h4,button,label,small,strong,main,form,fieldset,table,svg[viewBox],input,select'
          )) {
            const box = el.getBoundingClientRect()
            if (
              !box.width ||
              !box.height ||
              el.closest('[hidden]') ||
              getComputedStyle(el).visibility === 'hidden'
            )
              continue
            if (box.x < -1 || box.right > innerWidth + 1)
              clips.push([el.tagName, String(el.className).slice(0, 60), box.left, box.right])
          }
          return { width: document.documentElement.scrollWidth, clips: clips.slice(0, 8) }
        })
        evidence.push({ route, width, theme, documentWidth: info.width })
        if (info.width > width || info.clips.length) issues.push({ theme, route, width, ...info })
        if ([320, 1440].includes(width) || process.env.SAVE_ALL === '1') {
          await p.screenshot({
            path: dir + '/' + theme + '-' + width + '-' + nameOf(route) + '.png',
            fullPage: true
          })
        }
        if (contrast && !quick && ([320, 1440].includes(width) || process.env.FULL_AXE === '1'))
          await contrast.review(p, accessibility.at(-1))
      }
    }
    await context.close()
  }
} finally {
  await browser.close()
  await server.stop()
  await writeFile(
    dir + '/matrix.json',
    JSON.stringify({ issues, evidence, pageErrors, responses, accessibility }, null, 2)
  )
}
console.log(
  'Layouts',
  evidence.length,
  'Issues',
  issues.length,
  'Errors',
  pageErrors,
  'API',
  responses.length
)
if (contrast) await contrast.finish(accessibility, dir)
assert.equal(evidence.length, routes.length * (quick ? 2 : sizes.length) * 2)
assert.deepEqual(pageErrors, [])
assert.deepEqual(responses, [])
assert.equal(issues.length, 0, 'Inspect .work/platform/matrix.json')
