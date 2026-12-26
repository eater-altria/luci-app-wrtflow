// npm run build && node tests/platform-contrast.mjs
// Reuse one complete platform matrix. No axe finding is removed or reclassified in matrix.json.
import { execFileSync } from 'node:child_process'
import { writeFile } from 'node:fs/promises'
import { fileURLToPath } from 'node:url'
import assert from 'node:assert/strict'

if (import.meta.main) {
  execFileSync(process.execPath, [fileURLToPath(new URL('./platform-browser.mjs', import.meta.url))], {
    stdio: 'inherit',
    env: { ...process.env, QUICK: '0', FULL_AXE: '1', REVIEW_CONTRAST: '1' }
  })
}

const results = []
const rules = ['color-contrast', 'label-content-name-mismatch']
const graphics = ['#plot-area', '#ring', '.an-chart', '#tabs']

// Runs in the page. Contrast is calculated on unrounded sRGB components,
// with foreground alpha composited over the actual backing color.
async function inspect({ targets, shots, names }) {
  const pixels = {}
  for (const [selector, base64] of Object.entries(shots)) {
    const img = new Image()
    img.src = 'data:image/png;base64,' + base64
    await img.decode()
    const c = document.createElement('canvas')
    c.width = img.width
    c.height = img.height
    const ctx = c.getContext('2d')
    ctx.drawImage(img, 0, 0)
    pixels[selector] = ctx
  }
  function rgba(s) {
    if (!/^rgba?\(/.test(s)) throw Error('unsupported color ' + s)
    const [r, g, b, a = 1] = s.match(/[\d.]+/g).map(Number)
    return [r, g, b, a]
  }
  const over = ([r, g, b, a], base) => [r, g, b].map((v, i) => a * v + (1 - a) * base[i])
  function luminance(rgb) {
    if (rgb.length !== 3 || !rgb.every(Number.isFinite)) throw Error('invalid sRGB triplet')
    return rgb.reduce((sum, v, i) => {
      const c = v / 255
      return sum + [0.2126, 0.7152, 0.0722][i] * (c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4)
    }, 0)
  }
  function contrast(fg, bg) {
    const a = luminance(over(fg, bg)),
      b = luminance(bg)
    return (Math.max(a, b) + 0.05) / (Math.min(a, b) + 0.05)
  }
  function measure(el, rects) {
    const style = getComputedStyle(el)
    const color = el instanceof SVGElement ? style.fill : style.color
    const fg = rgba(color)
    const size = parseFloat(style.fontSize)
    const threshold = size >= 24 || (size >= (14 * 96) / 72 && Number(style.fontWeight) >= 700) ? 3 : 4.5
    const layers = []
    let solid = false
    const group = rects.length && Object.keys(pixels).find((s) => el.closest(s))
    for (let p = el; p; p = p.parentElement) {
      const css = getComputedStyle(p)
      if (+css.opacity !== 1 || css.mixBlendMode !== 'normal' || css.filter !== 'none')
        return { manual: 'opacity/filter/blend' }
      if (solid) continue
      if (!group && (css.backgroundImage !== 'none' || css.backdropFilter !== 'none'))
        return { manual: 'complex background' }
      const bg = rgba(css.backgroundColor)
      if (bg[3]) layers.push(bg)
      solid = bg[3] === 1
    }
    let background,
      ratio = Infinity
    if (group) {
      // Use the rendered surface behind the text, including glass, SVG strokes
      // and ring segments. The screenshot hides glyphs only, not their layout.
      const ctx = pixels[group],
        box = el.closest(group).getBoundingClientRect()
      for (const r of rects) {
        const x = Math.ceil(r.x - box.x),
          y = Math.ceil(r.y - box.y)
        const w = Math.floor(r.right - box.x) - x,
          h = Math.floor(r.bottom - box.y) - y
        if (w <= 0 || h <= 0 || x < 0 || y < 0 || x + w > ctx.canvas.width || y + h > ctx.canvas.height)
          return { manual: 'text outside capture' }
        const data = ctx.getImageData(x, y, w, h).data
        for (let i = 0; i < data.length; i += 4) {
          const bg = [data[i], data[i + 1], data[i + 2]]
          const value = contrast(fg, bg)
          if (value < ratio) {
            ratio = value
            background = bg
          }
        }
      }
    } else {
      if (!solid) return { manual: 'no opaque base' }
      background = layers.reduceRight((base, layer) => over(layer, base), [0, 0, 0])
      ratio = contrast(fg, background)
    }
    return {
      color,
      background,
      layers,
      threshold,
      ratio,
      method: group ? 'rendered ' + group : 'css',
      ...(ratio < threshold
        ? group
          ? { manual: 'low contrast in sampled rectangle' }
          : { failure: 'low contrast' }
        : {})
    }
  }
  function check({ selector, rule }) {
    const matches = document.querySelectorAll(selector)
    if (matches.length !== 1) return { manual: 'selector count ' + matches.length }
    const el = matches[0]
    if (!el.checkVisibility({ visibilityProperty: true, opacityProperty: true }))
      return { manual: 'hidden' }
    if (rule === 'label-content-name-mismatch') {
      const text = el.innerText.trim(),
        label = el.getAttribute('aria-label')
      if (!el.hasAttribute('data-hour')) return { manual: 'other control', text, label }
      const i = Number(el.dataset.hour)
      const hour =
        '周' + '一二三四五六日'[Math.floor(i / 24)] + ' ' + String(i % 24).padStart(2, '0') + ' 时'
      const result = { text, label, title: el.title }
      if (
        !names.includes(label) ||
        label !== el.title ||
        !label.startsWith(hour + ' · ') ||
        (text === '–' && (!label.endsWith('无采样') || getComputedStyle(el).borderStyle !== 'dashed'))
      )
        return { ...result, failure: 'inconsistent hour, accessible name or missing-data cue' }
      if (text === '–') return { ...result, manual: 'symbol vs spoken missing-data description' }
      return label.includes(text) ? result : { ...result, failure: 'label not in name' }
    }
    if (el.matches(':hover')) return { manual: 'hover' }
    const nodes = [...el.childNodes].filter((n) => n.nodeType === Node.TEXT_NODE && n.data.trim())
    if (!nodes.length) return { manual: 'no direct text' }
    const list = el.closest('.an-list')
    if (list) el.scrollIntoView({ block: 'center', behavior: 'instant' })
    const rects = nodes.flatMap((n) => {
      const range = document.createRange()
      range.selectNodeContents(n)
      return [...range.getClientRects()].filter((r) => r.width > 0 && r.height > 0)
    })
    if (!rects.length) return { manual: 'no glyph box' }
    const blocked =
      list &&
      rects.find((r) => !el.contains(document.elementFromPoint(r.x + r.width / 2, r.y + r.height / 2)))
    const obstacle =
      blocked && document.elementFromPoint(blocked.x + blocked.width / 2, blocked.y + blocked.height / 2)
    return {
      ...(blocked
        ? {
            manual: 'obscured after centering rank',
            box: blocked.toJSON(),
            parent: el.getBoundingClientRect().toJSON(),
            scrollWidth: el.scrollWidth,
            obstacle: obstacle?.tagName + '.' + obstacle?.className
          }
        : {}),
      text: nodes
        .map((n) => n.data.trim())
        .join(' ')
        .slice(0, 50),
      ...measure(el, rects)
    }
  }
  const list = document.querySelector('.an-list'),
    before = list?.scrollTop
  const checks = targets.map((target) => {
    try {
      return { ...target, ...check(target) }
    } catch (e) {
      return { ...target, manual: e.message }
    }
  })
  if (list) list.scrollTop = before
  // Additional checks outside axe's incomplete nodes: titles, axes, output
  // and one instance of each actual calendar/hour color level.
  const extras = []
  const seen = new Set()
  for (const el of document.querySelectorAll('h1,h2,h3,.an-heat output,.an-grid span,.an-grid button')) {
    if (!el.checkVisibility() || !el.innerText.trim()) continue
    if (
      el.hasAttribute('data-date') &&
      (!names.includes(el.getAttribute('aria-label')) ||
        !el.getAttribute('aria-label')?.startsWith(el.innerText.trim() + ' 日 · ') ||
        !el.title.startsWith(el.dataset.date))
    )
      extras.push({ failure: 'calendar label or title', date: el.dataset.date })
    const level = el.dataset.level
    const kind = level
      ? el.parentElement.getAttribute('aria-label') + ' ' + level
      : el.matches('.an-grid span')
        ? 'axis'
        : null
    if (kind && seen.has(kind)) continue
    seen.add(kind)
    extras.push({ kind: kind || el.localName, text: el.innerText.slice(0, 70), ...measure(el, []) })
  }
  if (document.querySelector('.an-hours')) {
    const cells = [...document.querySelectorAll('.an-hours button[data-hour]')]
    if (cells.length !== 168) extras.push({ failure: 'missing hourly buttons', count: cells.length })
    for (const cell of cells) {
      if (
        !names.includes(cell.title) ||
        cell.title !== cell.getAttribute('aria-label') ||
        !cell.title.includes(' 时 · ')
      )
        extras.push({ failure: 'missing hourly accessible name', hour: cell.dataset.hour })
      if (cell.dataset.level === 'missing') {
        const dash = cell.querySelector('.an-gap[aria-hidden="true"]')
        const rect = dash?.getBoundingClientRect()
        if (
          !cell.title.endsWith('无采样') ||
          getComputedStyle(cell).borderStyle !== 'dashed' ||
          !(rect?.width >= 5 && rect.height >= 1)
        )
          extras.push({ failure: 'missing hour has no visible gap mark', hour: cell.dataset.hour })
      } else if (!cell.textContent) {
        const surface = measure(cell.parentElement, []).background
        const style = getComputedStyle(cell)
        const background = style.backgroundColor
        const fillContrast = surface && contrast(rgba(background), surface)
        const mark = getComputedStyle(cell, '::after')
        const fraction = parseFloat(mark.width) / cell.clientWidth
        const markContrast = surface && contrast(rgba(mark.backgroundColor), over(rgba(background), surface))
        const visibleMark =
          parseFloat(mark.height) >= 3 &&
          markContrast >= 3 &&
          Math.abs(fraction - Number(cell.dataset.level) / 5) < 0.01
        extras.push({
          kind: 'hour intensity',
          title: cell.title,
          level: cell.dataset.level,
          background,
          surface,
          fillContrast,
          border: style.border,
          outline: style.outline,
          markContrast,
          fraction,
          ...(visibleMark ? {} : { failure: 'missing or low-contrast intensity mark' })
        })
      }
    }
  }
  return { checks, extras }
}

async function keyboard(p, theme, width) {
  const report = []
  for (const grid of ['.an-calendar', '.an-hours']) {
    const first = p.locator(grid + ' [data-cell]').first()
    await first.focus()
    const keys = ['Home', 'End', 'ArrowLeft', 'ArrowUp']
    if (grid === '.an-hours') {
      keys.push('scroll then ArrowUp')
      if (await p.locator('.an-hours [data-hour]:empty').count()) keys.push('filled cell Enter')
    }
    for (const key of keys) {
      if (key === 'scroll then ArrowUp') {
        // User scrolls a focused Thursday into view immediately below the pinned
        // description. Move up to Wednesday, which is still in the viewport.
        const start = p.locator('[data-hour="72"]')
        await start.focus()
        await start.evaluate((el) => {
          const rowAbove = document.querySelector('[data-hour="48"]')
          scrollBy({ top: rowAbove.getBoundingClientRect().top - 4, behavior: 'instant' })
        })
      }
      if (key === 'filled cell Enter') await p.locator('.an-hours [data-hour]:empty').first().focus()
      await p.keyboard.press(key.split(' ').at(-1))
      const step = await p.evaluate((grid) => {
        const cell = document.activeElement,
          section = document.querySelector(grid)
        if (!section.contains(cell) || !cell.dataset.cell) return { failure: 'focus left heatmap' }
        const output = section.querySelector('output')
        const b = cell.getBoundingClientRect(),
          sticky = output.getBoundingClientRect()
        const focus = getComputedStyle(cell)
        const top = document.elementFromPoint(b.x + b.width / 2, b.y + b.height / 2)
        const covered = top !== cell
        const overlap = sticky.bottom > b.top && sticky.top < b.bottom
        const title = cell.title
        const problem = title !== output.textContent || !title || focus.outlineStyle === 'none'
        const hiddenOutput = sticky.top < -1 || sticky.bottom > innerHeight + 1
        return {
          title,
          outline: focus.outline,
          top: b.top,
          bottom: b.bottom,
          sticky: [sticky.top, sticky.bottom],
          covered,
          overlap,
          hiddenOutput,
          ...(problem
            ? { failure: 'missing selected text or focus outline' }
            : hiddenOutput
              ? { manual: 'description outside viewport' }
              : covered || overlap
                ? { manual: 'focus occlusion', obstacle: top?.outerHTML.slice(0, 100) }
                : {})
        }
      }, grid)
      report.push({ grid, key, ...step })
      if (step.covered || step.overlap || step.hiddenOutput)
        await p.screenshot({ path: '.work/platform/focus-' + theme + '-' + width + '-' + key + '.png' })
      if (key === 'filled cell Enter' && [320, 1440].includes(width))
        await p.screenshot({ path: '.work/platform/filled-' + theme + '-' + width + '.png' })
      if (grid === '.an-hours' && key === 'End' && [320, 1440].includes(width))
        await p.screenshot({ path: '.work/platform/heat-' + theme + '-' + width + '.png' })
    }
    await first.press('Home')
    await first.blur()
  }
  return report
}

export async function review(p, entry) {
  const { route, width, theme, incomplete } = entry
  const targets = incomplete
    .filter((x) => rules.includes(x.id))
    .flatMap((x) => x.nodes.map(([path]) => ({ selector: path.join(' '), rule: x.id })))
  const shots = {}
  const scroll = await p.evaluate(() => [scrollX, scrollY])
  let names = [],
    steps = []
  try {
    for (const selector of graphics) {
      const root = p.locator(selector)
      if (
        !(await root.isVisible()) ||
        !(await root.evaluate(
          (el, targets) => targets.some((t) => el.contains(document.querySelector(t.selector))),
          targets
        ))
      )
        continue
      if (selector !== '#tabs')
        await root.evaluate((el) => el.scrollIntoView({ block: 'center', behavior: 'instant' }))
      shots[selector] = (
        await root.screenshot({
          style:
            'svg text {fill:transparent!important} .ring-label, #tabs button {-webkit-text-fill-color:transparent!important}'
        })
      ).toString('base64')
    }
    if (route === 'analytics') {
      const session = await p.context().newCDPSession(p)
      try {
        const { nodes } = await session.send('Accessibility.getFullAXTree')
        names = nodes.filter((n) => n.role?.value === 'button').map((n) => n.name?.value)
      } finally {
        await session.detach()
      }
    }
    const { checks, extras } = await p.evaluate(inspect, { targets, shots, names })
    const clipped = checks.find((t) => t.box)
    if (clipped) {
      await p
        .locator(clipped.selector)
        .evaluate((el) => el.scrollIntoView({ block: 'center', behavior: 'instant' }))
      await p.screenshot({ path: '.work/platform/rank-' + theme + '-' + width + '.png' })
    }
    if (route === 'analytics') steps = await keyboard(p, theme, width)
    results.push({ route, width, theme, checks, extras, steps })
  } finally {
    await p.evaluate(([x, y]) => scrollTo(x, y), scroll)
  }
}
export async function finish(entries, dir) {
  const all = results.flatMap((r) => [...r.checks, ...r.extras, ...r.steps])
  const failures = all.filter((x) => x.failure)
  const manual = all.filter((x) => x.manual)
  const count = results.reduce((n, r) => n + r.checks.length, 0)
  const summary = {
    layouts: results.length,
    incomplete: count,
    byRule: Object.fromEntries(
      rules.map((rule) => {
        const nodes = results.flatMap((r) => r.checks).filter((n) => n.rule === rule)
        return [
          rule,
          {
            total: nodes.length,
            automatic: nodes.filter((n) => !n.manual && !n.failure).length,
            manual: nodes.filter((n) => n.manual).length,
            failures: nodes.filter((n) => n.failure).length
          }
        ]
      })
    ),
    checks: all.length,
    manual: manual.length,
    failures: failures.length
  }
  await writeFile(dir + '/contrast.json', JSON.stringify({ summary, results }))
  console.log('Contrast review', summary)
  assert.equal(results.length, entries.length)
  assert.equal(
    count,
    entries
      .flatMap((e) => e.incomplete)
      .filter((x) => rules.includes(x.id))
      .reduce((n, x) => n + x.count, 0)
  )
  assert.equal(failures.length, 0, 'Inspect .work/platform/contrast.json')
}
