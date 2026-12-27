import { $, stamp, numeric, units, bitrateUnits, esc, icon, format } from './lib.js'

const round = (n) => Math.round(n * 100) / 100
const pt = (x, y) => round(x) + ',' + round(y)
function extent(maximum) {
  if (!maximum) return 1
  const mag = Math.pow(10, Math.floor(Math.log10(maximum)))
  return [1, 1.2, 1.6, 2, 2.4, 3, 4, 5, 6, 8, 10].find((n) => n * mag >= maximum) * mag
}
export function plotModel(series, metric, bits, lines) {
  const rate = metric === 'speed'
  const values = series.map(([a, z, d, u, n]) => {
    const covered = n > 0 && Number.isFinite(d) && Number.isFinite(u) ? n : 0
    return {
      a,
      z,
      n: covered,
      d: covered ? d / (rate ? covered : 1) : 0,
      u: covered ? u / (rate ? covered : 1) : 0
    }
  })
  const max = values.reduce((m, p) => Math.max(m, lines.down ? p.d : 0, lines.up ? p.u : 0), 0)
  const factor = rate && bits ? 8 : 1
  const base = rate && bits ? 1000 : units[1] === 'KiB' ? 1024 : 1000
  let i = 0
  while (i < units.length - 1 && max * factor >= base ** (i + 1)) i++
  const scale = base ** i / factor
  const peak = extent(max / scale)
  const unit = (rate && bits ? bitrateUnits : units)[i] + (rate ? '/s' : '')
  return { values, peak, unit, scale, rate, max }
}

// Monotone cubic segments go through each measured value without overshoot.
export function smooth(points) {
  if (!points.length) return ''
  const slopes = points.slice(1).map(([x, y], i) => (y - points[i][1]) / (x - points[i][0]))
  const tangent = points.map((_, i) => {
    if (!i) return slopes[0] || 0
    if (i === points.length - 1) return slopes[i - 1] || 0
    const a = slopes[i - 1],
      b = slopes[i]
    return a * b <= 0 ? 0 : (2 * a * b) / (a + b)
  })
  let path = 'M' + pt(...points[0])
  for (let i = 1; i < points.length; i++) {
    const [x0, y0] = points[i - 1],
      [x, y] = points[i],
      h = (x - x0) / 3
    path += 'C' + pt(x0 + h, y0 + h * tangent[i - 1]) + ' ' + pt(x - h, y - h * tangent[i]) + ' ' + pt(x, y)
  }
  return path
}

function seriesPath(points, key, base, kind) {
  let s = '',
    run = []
  const color = 'var(--' + kind + ')'
  function finish(last) {
    if (!run.length) return
    const d = smooth(run)
    const [x, y] = run.at(-1)
    if (run.length > 1) {
      s +=
        '<path d="' +
        d +
        'L' +
        pt(x, base) +
        'L' +
        pt(run[0][0], base) +
        'Z" fill="url(#fill-' +
        kind +
        ')"/>'
      s += '<path d="' + d + '" class="curve ' + kind + '" stroke="' + color + '"/>'
    }
    if (run.length === 1 || last) {
      s +=
        key === 'd'
          ? '<circle cx="' + x + '" cy="' + y + '" r="4.25"'
          : '<rect x="' + (x - 3.75) + '" y="' + (y - 3.75) + '" width="7.5" height="7.5" rx="2"'
      s += ' fill="' + color + '" stroke="var(--dot-border)" stroke-width="1.8"/>'
    }
    run = []
  }
  let end
  for (const p of points) {
    if (p.a > end) finish(false)
    end = p.z
    if (!p.n) {
      finish(false)
      continue
    }
    run.push([p.x, p[key]])
  }
  finish(true)
  return s
}

const emptyMessage = (data) =>
  !data
    ? '正在加载数据…'
    : !data.first
      ? '正在采集数据，约 5 秒后显示。'
      : data.to <= data.first
        ? '所选时段早于最早记录，请换个时间段。'
        : data.target === 'wan' && !data.wan
          ? '外网接口未连接，可在“网络接口”查看其他网卡。'
          : '这个时段没有数据，请换个时间段。'

// Both charts select complete sampling bins. A vertical touch still scrolls the page.
function gestures(
  area,
  { points, index, focus, hide, pin, pinned, select, zoom, reset, activate, restingIndex }
) {
  const controller = new AbortController()
  const listen = (node, type, fn) => node.addEventListener(type, fn, { signal: controller.signal })
  let drag, timer, anchor, click
  const svg = () => area.querySelector('svg') || area
  const clearBand = () => svg().querySelector('.chart-band')?.remove()
  function cancel() {
    clearTimeout(timer)
    drag = null
    anchor = null
    clearBand()
  }
  function band(a, b) {
    const first = points()[Math.min(a, b)],
      last = points()[Math.max(a, b)]
    if (!first || !last) return
    let rect = svg().querySelector('.chart-band')
    if (!rect) {
      rect = document.createElementNS('http://www.w3.org/2000/svg', 'rect')
      rect.setAttribute('class', 'chart-band')
      rect.setAttribute('height', '100%')
      svg().append(rect)
    }
    rect.setAttribute('x', first.x)
    rect.setAttribute('width', last.x - first.x)
  }
  function nearest(e) {
    const mark = e.target.closest('.event-marker')
    if (mark) return Number(mark.dataset.bin)
    const x = e.clientX - area.getBoundingClientRect().left
    const bins = points()
    let i = 0
    for (let j = 1; j < bins.length; j++) if (Math.abs(bins[j].x - x) < Math.abs(bins[i].x - x)) i = j
    return i
  }
  listen(area, 'pointerdown', (e) => {
    if (!points().length || e.button !== 0 || (!e.isPrimary && e.isTrusted)) return
    clearTimeout(click)
    cancel()
    hide()
    const i = nearest(e)
    drag = {
      id: e.pointerId,
      x: e.clientX,
      y: e.clientY,
      i,
      line: e.target.closest('g[data-index]')?.dataset.index
    }
    if (e.isTrusted) area.setPointerCapture(e.pointerId)
    focus(i)
    if (e.pointerType === 'touch')
      timer = setTimeout(() => {
        drag = null
        pin()
      }, 500)
  })
  listen(area, 'pointermove', (e) => {
    if (!points().length || pinned() || anchor != null) return
    if (drag && drag.id !== e.pointerId) return
    const i = nearest(e)
    if (drag) {
      const dx = Math.abs(e.clientX - drag.x),
        dy = Math.abs(e.clientY - drag.y)
      if (Math.max(dx, dy) > 8) clearTimeout(timer)
      if (dx > 10 && dx > dy) drag.selecting = true
      if (drag.selecting) band(drag.i, i)
    }
    if (i !== index()) focus(i)
  })
  listen(area, 'pointerup', (e) => {
    if (!drag || drag.id !== e.pointerId) return
    const { i, selecting, line } = drag
    cancel()
    if (selecting && points().length) select(i, nearest(e))
    else if (activate && line != null && e.pointerType !== 'touch') {
      // Defer a curve click so double click can reset without changing route.
      clearTimeout(click)
      click = setTimeout(() => activate(+line), 350)
    }
  })
  listen(area, 'dblclick', () => {
    clearTimeout(click)
    cancel()
    reset()
  })
  listen(area, 'pointerleave', (e) => {
    if (!drag && e.pointerType !== 'touch' && anchor == null && !pinned()) hide()
  })
  for (const event of ['pointercancel', 'blur'])
    listen(area, event, () => {
      cancel()
      hide()
    })
  const resting = () => restingIndex?.() ?? points().length - 1
  listen(area, 'focus', () => {
    if (index() < 0) focus(resting())
  })
  listen(document, 'pointerdown', (e) => {
    if (!area.contains(e.target)) {
      clearTimeout(click)
      cancel()
      hide()
    }
  })
  listen(area, 'keydown', (e) => {
    if (!points().length || e.ctrlKey || e.metaKey || e.altKey) return
    const k = index() < 0 ? resting() : index()
    const idx = {
      ArrowLeft: k - 1,
      ArrowDown: k - 1,
      ArrowRight: k + 1,
      ArrowUp: k + 1,
      Home: 0,
      End: points().length - 1
    }[e.key]
    if (idx !== undefined) {
      if (e.shiftKey) anchor ??= k
      else cancel()
      focus(idx)
      if (pinned()) pin()
      if (anchor != null) band(anchor, index())
    } else if (e.key === 'Enter' && anchor != null) {
      const start = anchor
      cancel()
      select(start, k)
    } else if (['+', '=', '-', '0', 'Escape'].includes(e.key)) {
      cancel()
      if (e.key === 'Escape') hide()
      else if (e.key === '0') reset()
      else zoom(e.key === '-' ? 2 : 0.5)
    } else return
    e.preventDefault()
  })
  return {
    cancel,
    dispose() {
      cancel()
      clearTimeout(click)
      controller.abort()
    }
  }
}

const instructions = '方向键切换时间点，拖动或 Shift+方向键加回车可框选放大，双击或按 0 重置，长按锁定'

export function chart() {
  let data,
    options,
    points = [],
    current = -1,
    w,
    mode
  let windowRange,
    pinnedAt,
    peakIndex = 0
  const area = $('plot-area'),
    cursor = $('cursor'),
    tip = $('tooltip'),
    details = $('chart-events')
  function eventDetails(rows) {
    details.hidden = !rows.some((p) => p.verbose)
    if (details.hidden) details.open = false
    details.lastElementChild.innerHTML = details.hidden
      ? ''
      : rows
          .filter((p) => p.messages.length)
          .map(
            (p) =>
              '<p><time>' +
              stamp(p.a, 'display') +
              ' – ' +
              stamp(p.z, 'display') +
              '</time><br>' +
              esc(p.messages.join(' · ')) +
              '</p>'
          )
          .join('')
  }
  function hide() {
    pinnedAt = undefined
    current = -1
    cursor.hidden = tip.hidden = true
    tip.replaceChildren()
    area.removeAttribute('aria-valuetext')
  }
  function focus(index) {
    if (!points.length) return
    current = Math.max(0, Math.min(points.length - 1, index))
    const p = points[current]
    const tpl = mode.values[current]
    const dateKey = data.to - data.from > 86400 ? 'full' : data.step >= 60 ? 'hm' : 'hms'
    const time = stamp(p.a, dateKey) + ' – ' + stamp(p.z, dateKey)
    const [down, up] = [tpl.d, tpl.u].map((n) => format(n, mode.rate, options.bits))
    const messages = p.messages.join(' · ')
    const label = time + '，' + (p.n ? '下载 ' + down + '，上传 ' + up : '暂无记录')
    area.setAttribute('aria-valuenow', current)
    area.setAttribute('aria-valuetext', label + ' ' + messages)
    cursor.hidden = tip.hidden = false
    cursor.style.left = p.x + 'px'
    const [d, u] = cursor.children
    d.hidden = !p.n || !options.lines.down
    u.hidden = !p.n || !options.lines.up
    d.style.top = p.d + 'px'
    u.style.top = p.u + 'px'
    tip.innerHTML =
      '<time>' +
      time +
      '</time>' +
      (p.n
        ? '<div><span class="key down"></span>下载<b>' +
          down +
          '</b></div><div><span class="key up"></span>上传<b>' +
          up +
          '</b></div>'
        : '<div>暂无记录</div>')
    if (messages)
      tip.innerHTML +=
        '<p>' + (p.verbose ? p.messages.length + ' 项事件，详见图下列表' : esc(messages)) + '</p>'
    const width = tip.offsetWidth
    tip.style.left =
      Math.max(0, Math.min(w - width, p.x + width + 14 <= w ? p.x + 14 : p.x - width - 14)) + 'px'
  }
  function draw() {
    if (!data) return
    w = area.clientWidth
    const height = area.clientHeight
    if (!w || !height) return
    const series = windowRange
      ? data.series.filter(([a, z]) => a < windowRange[1] && z > windowRange[0])
      : data.series
    if (windowRange && !series.length) {
      windowRange = null
      return draw()
    }
    input.cancel()
    const empty =
      !series.length ||
      (!data.covered &&
        !options.events?.some((e) => e.at >= data.series[0][0] && e.at < data.series.at(-1)[1]))
    $('zoom-out').disabled = $('reset-zoom').disabled = !windowRange
    $('zoom-in').disabled = series.length < 3
    document.querySelector('.plot-tools').hidden = empty
    area.hidden = false
    area.tabIndex = empty ? -1 : 0
    area.setAttribute('aria-disabled', String(empty))
    $('chart-empty').hidden = !empty
    if (empty) {
      $('chart-empty').textContent = emptyMessage(data)
      $('chart-summary').textContent = emptyMessage(data)
      area.innerHTML = ''
      $('unit').hidden = true
      points = []
      eventDetails([])
      hide()
      return
    }
    mode = plotModel(series, options.metric, options.bits, options.lines)
    const { peak, values, scale, unit } = mode
    const labelWidth = Math.max(...[0, 1, 2, 3, 4].map((i) => numeric((i * peak) / 4).length))
    const font = parseFloat(getComputedStyle(document.documentElement).fontSize)
    const left = Math.max(20, labelWidth * 0.51 * font + 8)
    const right = w - 6
    const top = 10,
      base = height - 1.85 * font
    const length = values.length
    const span = values.at(-1).z - values[0].a
    const tx = (t) => left + (span ? (t - values[0].a) / span : 0) * (right - left)
    const y = (n) => round(base - ((base - top) * n) / (scale * peak))
    points = values.map((p) => ({ ...p, x: round(tx((p.a + p.z) / 2)), d: y(p.d), u: y(p.u) }))
    let body =
      '<defs>' +
      ['download', 'upload']
        .filter((_, i) => (i ? options.lines.up : options.lines.down))
        .map(
          (kind) =>
            '<linearGradient id="fill-' +
            kind +
            '" x1="0" y1="0" x2="0" y2="1"><stop offset="0%" stop-color="var(--' +
            kind +
            ')" stop-opacity=".22"/><stop offset="100%" stop-color="var(--' +
            kind +
            ')" stop-opacity=".015"/></linearGradient>'
        )
        .join('') +
      '</defs>'
    for (let i = 0; i <= 4; i++) {
      const v = (peak * i) / 4,
        yy = y(v * scale)
      body +=
        '<path class="grid ' +
        (i ? '' : 'base') +
        '" d="M' +
        pt(left, yy) +
        'H' +
        right +
        '"/><text x="' +
        (left - 9) +
        '" y="' +
        (yy + 4) +
        '" text-anchor="end">' +
        numeric(v) +
        '</text>'
    }
    const dateKey = span >= 4 * 86400 ? 'md' : span > 86400 ? 'full' : span >= 1800 ? 'hm' : 'hms'
    const width = Math.max(3.6, stamp(values[0].a, dateKey).length * 0.65) * font
    const ticks = Math.max(1, Math.min(6, length, Math.floor((right - left) / width)))
    let lastLabel = ''
    for (let i = 0; i <= ticks; i++) {
      const t = values[0].a + Math.round((span * i) / ticks)
      const anchor = i === 0 ? 'start' : i === ticks ? 'end' : 'middle'
      const label = stamp(t, dateKey)
      if (label !== lastLabel)
        body +=
          '<text x="' +
          tx(t) +
          '" y="' +
          (height - 4) +
          '" text-anchor="' +
          anchor +
          '">' +
          label +
          '</text>'
      lastLabel = label
    }
    body += gaps(values, tx, values[0].a, values.at(-1).z, top, base)
    if (options.lines.down) body += seriesPath(points, 'd', base, 'download')
    if (options.lines.up) body += seriesPath(points, 'u', base, 'upload')
    body += eventMarkers(points, options.events, base + 8)
    for (const p of points) p.verbose = p.messages.length > 3 || p.messages.join(' · ').length > 38
    eventDetails(points)
    peakIndex = values.findIndex(
      (p) => p.n && ((options.lines.down && p.d === mode.max) || (options.lines.up && p.u === mode.max))
    )
    $('peak').disabled = peakIndex < 0
    $('peak').textContent = peakIndex < 0 ? '无采样' : '峰值 ' + format(mode.max, mode.rate, options.bits)
    if (peakIndex >= 0)
      body +=
        '<circle cx="' +
        points[peakIndex].x +
        '" cy="' +
        y(mode.max) +
        '" r="4" fill="var(--bg-cell)" stroke="var(--ink)" stroke-width="2"/>'
    area.innerHTML =
      '<svg aria-hidden="true" width="' +
      w +
      '" height="' +
      height +
      '" viewBox="0 0 ' +
      w +
      ' ' +
      height +
      '">' +
      body +
      '</svg>'
    area.setAttribute('aria-valuemax', length - 1)
    $('unit').hidden = false
    $('unit').innerHTML = esc(unit) + (mode.rate ? icon('arrow-up-down') : '')
    $('unit').title = mode.rate
      ? '切换为' + (options.bits ? '字节/秒 (B/s)' : '比特/秒 (bit/s)')
      : '各分段流量'
    $('unit').disabled = !mode.rate
    $('unit').setAttribute('aria-label', unit + '，' + $('unit').title)
    const maxDown = Math.max(...values.map((p) => p.d)),
      maxUp = Math.max(...values.map((p) => p.u))
    $('chart-summary').textContent =
      instructions +
      '。横轴为时间，纵轴为' +
      (mode.rate ? '平均速率' : '分时流量') +
      '。最高下载 ' +
      format(maxDown, mode.rate, options.bits) +
      '，最高上传 ' +
      format(maxUp, mode.rate, options.bits) +
      '。'
    if (peakIndex < 0) $('chart-summary').textContent = '当前区间无采样。' + instructions
    // Keep the selected time, not its shifting index in the live series.
    if (pinnedAt !== undefined) {
      current = points.findIndex((p) => p.a <= pinnedAt && pinnedAt < p.z)
      if (current < 0) hide()
    }
    if (current >= 0) focus(current)
    else {
      area.setAttribute('aria-valuenow', length - 1)
      area.removeAttribute('aria-valuetext')
    }
  }
  function select(a, b) {
    if (a === b || !points[a] || !points[b]) return
    windowRange = [points[Math.min(a, b)].a, points[Math.max(a, b)].z]
    hide()
    draw()
  }
  function zoom(factor) {
    if (!points.length) return
    const count = Math.max(2, Math.ceil(points.length * factor))
    const anchor = points[current < 0 ? Math.floor(points.length / 2) : current]
    const center = data.series.findIndex(([a]) => a === anchor.a)
    const first = Math.max(0, Math.min(data.series.length - count, center - Math.floor(count / 2)))
    windowRange =
      count >= data.series.length ? null : [data.series[first][0], data.series[first + count - 1][1]]
    hide()
    draw()
  }
  $('zoom-in').onclick = () => zoom(0.5)
  $('zoom-out').onclick = () => zoom(2)
  const reset = ($('reset-zoom').onclick = () => {
    windowRange = null
    hide()
    draw()
  })
  $('peak').onclick = () => {
    if (peakIndex >= 0) {
      area.focus()
      focus(peakIndex)
    }
  }
  const input = gestures(area, {
    points: () => points,
    index: () => current,
    focus,
    hide,
    pin: () => (pinnedAt = points[current]?.a),
    pinned: () => pinnedAt != null,
    select,
    zoom,
    reset
  })
  new ResizeObserver(draw).observe(area)
  return (next, opts) => {
    if (!next) {
      input.cancel()
      hide()
      data = mode = options = windowRange = null
      points = []
      eventDetails([])
      area.replaceChildren()
      return
    }
    if (
      data &&
      (next.target !== data.target ||
        next.step !== data.step ||
        next.to < data.to ||
        options.page !== opts.page ||
        options.range !== opts.range ||
        options.custom !== opts.custom)
    ) {
      windowRange = null
      hide()
    }
    data = next
    options = { ...opts, events: opts.privacy ? [] : opts.events }
    draw()
  }
}

const milestones = new Set([
  'wan.down',
  'wan.up',
  'wan.redial',
  'system.reboot',
  'system.start',
  'system.gap'
])

// Index the full, half-open intervals before thinning glyphs. Inspection always
// uses the selected bin, even when the axis is too narrow for every dot.
function eventMarkers(bins, events, y) {
  const ordered = [...(events || [])].filter((e) => Number.isFinite(e.at)).sort((a, b) => a.at - b.at)
  let i = 0,
    body = ''
  const last = new Map()
  for (const [index, bin] of bins.entries()) {
    bin.messages = []
    while (i < ordered.length && ordered[i].at < bin.a) i++
    if (i === ordered.length || ordered[i].at >= bin.z) continue
    const groups = new Map()
    while (i < ordered.length && ordered[i].at < bin.z) {
      const { kind, message, level } = ordered[i++]
      const text = message || kind
      if (!text) continue
      const key = JSON.stringify([kind, text])
      const group = groups.get(key) || { text, count: 0, important: false }
      group.count++
      group.important ||= milestones.has(kind) || level === 'warning' || level === 'critical'
      groups.set(key, group)
    }
    const x = bin.x
    let highlights = ''
    for (const [key, { text, count, important }] of groups) {
      const label = count > 1 ? text + ' ' + count + ' 次' : text
      bin.messages.push(label)
      if (!important && last.has(key) && x - last.get(key) < 8) continue
      last.set(key, x)
      const title = '<title>' + esc(label) + '</title>'
      if (important)
        highlights += `<path class="event-marker" data-bin="${index}" fill="var(--warning)" d="M${pt(x, y - 3.5)}l2.5 3.5-2.5 3.5-2.5-3.5Z">${title}</path>`
      else
        body += `<circle class="event-marker" data-bin="${index}" fill="var(--fine)" cx="${x}" cy="${round(y)}" r="1.65">${title}</circle>`
    }
    body += highlights
  }
  return body
}

// Empty intervals interrupt the line. Coalesce adjacent missing bins into a
// single path per series instead of creating one DOM node per missing sample.
function gaps(values, x, from, to, top, base, tone = 'var(--muted)') {
  let path = '',
    end = from
  const add = (a, z) => {
    if (z > a) path += 'M' + pt(x(a), top) + 'H' + round(x(z)) + 'V' + base + 'H' + round(x(a)) + 'Z'
  }
  for (const p of values) {
    if (!p.n) continue
    add(end, p.a)
    end = p.z
  }
  add(end, to)
  return path
    ? `<path class="mc-gap" d="${path}" fill="${tone}" fill-opacity=".12" stroke="${tone}" stroke-dasharray="3 4" stroke-width=".8" pointer-events="none"><title>无采样</title></path>`
    : ''
}

// Analytics replaces the chart on every report. Keep only interaction state,
// never samples or display text, across redraws of the same container.
const chartState = new WeakMap()
export function multiChart(
  root,
  {
    lines,
    events = [],
    bits = false,
    metric = 'speed',
    onSelect,
    privacy = false,
    canExport,
    inspector,
    privateLabels
  }
) {
  const rate = metric === 'speed'
  const title = '双向合计' + (rate ? '速率' : '流量') + '趋势'
  const state = chartState.get(root)
  const pointsByStart = new Map()
  const series = lines.map(({ key, name, color, points }, i) => {
    const tone =
      typeof color === 'string' && /^(#[a-f0-9]{3,8}|var\(--[a-z0-9-]+\)|[a-z]+)$/i.test(color)
        ? color
        : `var(--slice-${i % 5})`
    const values = points.map(([a, z, d, u, n]) => {
      pointsByStart.set(a, z)
      const ok = n > 0 && Number.isFinite(d) && Number.isFinite(u)
      return { a, z, n: ok ? n : 0, value: ok ? (d + u) / (rate ? n : 1) : null }
    })
    // Only use explicit anonymous labels in privacy mode, never the supplied series name.
    if (privacy) name = privateLabels?.get(key) ?? '对象 ' + (i + 1)
    return { key, name, tone, values, i, visible: true }
  })
  const timeline = []
  for (const [a, z] of [...pointsByStart].sort(([a], [b]) => a - b)) {
    const prior = timeline.at(-1)
    if (prior && prior.z < a) timeline.push({ a: prior.z, z: a })
    timeline.push({ a, z })
  }
  const start = timeline[0]?.a,
    end = timeline.at(-1)?.z
  const resume =
    state &&
    state.privacy === privacy &&
    state.start <= start &&
    state.end >= start &&
    end >= state.end &&
    end - start === state.end - state.start
  if (resume) for (const line of series) line.visible = !state.hidden.has(line.key)
  if (series.length && !series.some((l) => l.visible)) series[0].visible = true
  let windowRange = resume ? state.windowRange : null,
    inspectedAt = resume ? state.inspectedAt : null,
    pinnedAt = resume ? state.pinnedAt : null
  let current = -1,
    bins = [],
    peak,
    active = [],
    currentEvents = [],
    width
  const wrap = document.createElement('div')
  wrap.className = 'mc-wrap'
  wrap.innerHTML = `<div class="multi-chart">
 <div class="mc-area" tabindex="0" role="slider" aria-valuemin="0" aria-valuemax="0" aria-valuenow="0" aria-label="${title}，${instructions}"><svg aria-hidden="true"></svg></div>
 <p class="mc-readout"></p><div class="mc-legend"></div></div>
 <div class="mc-tools"><button type="button" data-chart="peak"></button>
 <button type="button" data-chart="zoom">放大</button><button type="button" data-chart="out">缩小</button>
 <button type="button" data-chart="reset">重置</button><button type="button" data-chart="svg">导出 SVG</button></div>`
  root.replaceChildren(wrap)
  const area = wrap.querySelector('.mc-area'),
    svg = area.querySelector('svg')
  const legend = wrap.querySelector('.mc-legend'),
    readout = wrap.querySelector('.mc-readout')
  const controls = Object.fromEntries(
    [...wrap.querySelectorAll('[data-chart]')].map((b) => [b.dataset.chart, b])
  )
  const amount = (n) => format(n, rate, bits)
  const time = (t) => stamp(t, bins.at(-1)?.z - bins[0]?.a > 86400 ? 'full' : 'hms')
  // Mirror the host's pending/invalid report gate, including callers using the original API.
  const reportButton = root.closest('.an-results')?.querySelector('[data-export="json"]')
  const allowed = () =>
    !privacy &&
    (!reportButton || (!reportButton.hidden && !reportButton.disabled)) &&
    (!canExport || canExport())
  function syncExport() {
    controls.svg.hidden = privacy || !!reportButton?.hidden
    controls.svg.disabled = !peak || !allowed()
  }
  const access = new MutationObserver(syncExport)
  if (reportButton)
    access.observe(reportButton, { attributes: true, attributeFilter: ['disabled', 'hidden'] })
  for (const line of series) {
    const row = document.createElement('div')
    row.className = 'mc-series'
    const label = document.createElement('label')
    const toggle = document.createElement('input')
    toggle.type = 'checkbox'
    toggle.checked = line.visible
    toggle.setAttribute('aria-label', '显示 ' + line.name + ' 曲线')
    label.style.setProperty('--tone', line.tone)
    label.append(toggle, document.createElement('i'), document.createTextNode(line.name))
    row.append(label)
    line.toggle = toggle
    toggle.onchange = () => {
      line.visible = toggle.checked
      draw()
    }
    if (onSelect && !String(line.key).startsWith('g:')) {
      const detail = document.createElement('button')
      detail.type = 'button'
      detail.textContent = '详情'
      detail.setAttribute('aria-label', line.name + ' 详情')
      detail.onclick = () => onSelect(line.key)
      row.append(detail)
    }
    legend.append(row)
  }
  function hide() {
    current = -1
    pinnedAt = null
    if (!inspector) {
      area.removeAttribute('aria-valuetext')
      area.setAttribute('aria-valuenow', Math.max(0, bins.length - 1))
    }
    svg.querySelector('.mc-guide')?.remove()
    readout.textContent = peak ? '拖动框选放大，双击重置，长按锁定；虚线表示无采样' : '暂无记录'
  }
  // The persistent inspector and transient guide share the visible bins and series.
  function inspect(i) {
    const { a, z } = bins[i]
    const labels = []
    for (const line of active) {
      const p = line.visibleValues.find((p) => p.a <= a && p.z > a)
      labels.push(line.name + ' ' + (p?.value == null ? '无采样' : amount(p.value)))
    }
    labels.push(...(bins[i].messages || []))
    const text = [time(a) + ' – ' + time(z), ...labels].join(' · ')
    area.setAttribute('aria-valuenow', i)
    area.setAttribute('aria-valuetext', text)
    if (inspector) {
      inspectedAt = a
      const { slider, point, range } = inspector
      slider.value = String(i)
      point.textContent = [range({ from: a, to: z }), ...labels].join(' · ')
      slider.setAttribute('aria-valuetext', point.textContent)
    }
    return text
  }
  function focus(i) {
    if (!bins.length) return
    current = Math.max(0, Math.min(bins.length - 1, i))
    const { x } = bins[current]
    readout.textContent = inspect(current)
    let guide = svg.querySelector('.mc-guide')
    if (!guide) {
      guide = document.createElementNS(svg.namespaceURI, 'path')
      guide.setAttribute('class', 'mc-guide')
      guide.setAttribute('stroke', 'var(--ink)')
      guide.setAttribute('pointer-events', 'none')
      svg.append(guide)
    }
    guide.setAttribute('d', 'M' + x + ' 28V190')
  }
  function inspectedIndex() {
    return bins.findIndex((b) => b.a <= inspectedAt && inspectedAt < b.z)
  }
  function draw() {
    width = area.clientWidth
    if (!width) return
    input.cancel()
    active = series.filter((l) => l.visible)
    for (const l of series) l.toggle.disabled = l.visible && active.length === 1
    bins = windowRange ? timeline.filter((b) => b.a < windowRange[1] && b.z > windowRange[0]) : timeline
    if (!bins.length && windowRange) {
      windowRange = null
      return draw()
    }
    const from = bins[0]?.a,
      to = bins.at(-1)?.z
    const x = (t) => 8 + ((width - 16) * (t - from)) / (to - from)
    for (const b of bins) b.x = round(x((b.a + b.z) / 2))
    peak = null
    for (const l of active) {
      l.visibleValues = l.values.filter((p) => p.a < to && p.z > from)
      l.peak = null
      for (const p of l.visibleValues) if (p.n && (!l.peak || p.value > l.peak.value)) l.peak = p
      if (l.peak && (!peak || l.peak.value > peak.value)) peak = l.peak
    }
    controls.zoom.disabled = bins.length < 3
    controls.out.disabled = controls.reset.disabled = !windowRange
    controls.peak.disabled = !peak
    controls.peak.textContent = peak ? '峰值 ' + amount(peak.value) : '无采样'
    syncExport()
    area.setAttribute('aria-valuemax', Math.max(0, bins.length - 1))
    area.tabIndex = bins.length ? 0 : -1
    svg.setAttribute('viewBox', `0 0 ${width} 220`)
    currentEvents = privacy ? [] : (events || []).filter((e) => e.at >= from && e.at < to)
    if (!bins.length || (!peak && !inspector && !windowRange && !currentEvents.length)) {
      svg.replaceChildren()
      hide()
      return
    }
    const y = (v) => round(190 - (154 * v) / (peak?.value || 1))
    let body = `<text x="8" y="16">${peak ? amount(peak.value) : '无采样'}</text><path stroke="var(--line)" d="M8 190H${width - 8}"/><text x="8" y="212">${time(from)}</text><text x="${width - 8}" y="212" text-anchor="end">${time(to)}</text>`
    body += eventMarkers(bins, currentEvents, 197)
    for (const l of active) {
      let path = '',
        last
      for (const p of l.visibleValues) {
        if (!p.n) {
          last = null
          continue
        }
        path += (last === p.a ? 'L' : 'M') + pt(x((p.a + p.z) / 2), y(p.value)) + 'h0'
        last = p.z
      }
      body += gaps(l.visibleValues, x, from, to, 28, 190, l.tone)
      if (!l.peak) continue
      const p = l.peak
      body += `<g data-index="${l.i}"><title>${esc(l.name)}</title>
     <path d="${path}" fill="none" stroke="${l.tone}" stroke-width="3" stroke-linecap="round"/>
     <path d="${path}" fill="none" stroke="transparent" stroke-width="14" stroke-linecap="round"/>
     <circle class="mc-peak" cx="${round(x((p.a + p.z) / 2))}" cy="${y(p.value)}" r="4" fill="var(--bg-cell)" stroke="${l.tone}" stroke-width="2"><title>${esc(l.name)} · 峰值 ${amount(p.value)} · ${time(p.a)}</title></circle></g>`
    }
    svg.innerHTML = body
    if (pinnedAt != null) current = bins.findIndex((b) => b.a <= pinnedAt && b.z > pinnedAt)
    if (inspector) {
      inspector.slider.max = String(bins.length - 1)
      const i = inspectedIndex()
      if (current >= 0) current = Math.max(0, i)
      else inspect(Math.max(0, i))
    }
    if (current >= 0) focus(current)
    else hide()
  }
  function setRange(range) {
    windowRange = range
    hide()
    draw()
  }
  function select(a, b) {
    if (a !== b) setRange([bins[Math.min(a, b)].a, bins[Math.max(a, b)].z])
  }
  function zoom(factor) {
    if (!bins.length) return
    const count = Math.max(2, Math.ceil(bins.length * factor))
    // Moving to a toolbar button dismisses the guide but keeps the inspected time.
    const index = inspector ? inspectedIndex() : current
    const center = timeline.indexOf(bins[index < 0 ? Math.floor(bins.length / 2) : index])
    const first = Math.max(0, Math.min(timeline.length - count, center - Math.floor(count / 2)))
    setRange(count >= timeline.length ? null : [timeline[first].a, timeline[first + count - 1].z])
  }
  const reset = () => setRange(null)
  const input = gestures(area, {
    points: () => bins,
    index: () => current,
    focus,
    hide,
    pin: () => (pinnedAt = bins[current]?.a),
    pinned: () => pinnedAt != null,
    select,
    zoom,
    reset,
    restingIndex: inspector && (() => Number(inspector.slider.value)),
    activate: (i) => onSelect?.(series[i].key)
  })
  if (inspector) {
    inspector.slider.oninput = () => {
      pinnedAt = null
      focus(Number(inspector.slider.value))
    }
  }
  controls.zoom.onclick = () => zoom(0.5)
  controls.out.onclick = () => zoom(2)
  controls.reset.onclick = reset
  controls.peak.onclick = () => {
    if (!peak) return
    area.focus()
    focus(bins.findIndex((b) => b.a === peak.a))
  }
  controls.svg.onclick = () => {
    if (!wrap.isConnected || !root.contains(wrap) || !allowed() || !peak) return
    const content = serialize(
      svg,
      title,
      active.map((l) => [l.name, getComputedStyle(l.toggle.parentNode.querySelector('i')).backgroundColor])
    )
    const link = document.createElement('a')
    const url = URL.createObjectURL(new Blob([content], { type: 'image/svg+xml' }))
    link.download = 'traffic.svg'
    link.href = url
    link.click()
    setTimeout(() => URL.revokeObjectURL(url), 1000)
  }
  const observer = new ResizeObserver(() => {
    if (width !== area.clientWidth) draw()
  })
  observer.observe(area)
  draw()
  if (resume && state.focus) {
    const { key, action, at } = state.focus
    const row = series.find((l) => l.key === key)?.toggle.closest('.mc-series')
    const target = key != null ? row?.querySelector(action) : action ? controls[action] : area
    target?.focus({ preventScroll: true })
    if (target === area && at != null) {
      const i = bins.findIndex((b) => b.a <= at && at < b.z)
      if (i >= 0) focus(i)
    }
  }
  return () => {
    const el = document.activeElement
    const line = series.find((l) => l.toggle.closest('.mc-series').contains(el))
    const focused = wrap.contains(el)
    chartState.set(root, {
      start,
      end,
      privacy,
      windowRange,
      pinnedAt,
      inspectedAt,
      hidden: new Set(series.filter((l) => !l.visible).map((l) => l.key)),
      focus: focused
        ? { key: line?.key, action: line ? el.localName : el.dataset.chart, at: bins[current]?.a }
        : null
    })
    if (inspector) {
      inspector.slider.oninput = null
      inspector.slider.removeAttribute('aria-valuetext')
    }
    access.disconnect()
    observer.disconnect()
    input.dispose()
    wrap.remove()
  }
}
// Inline presentation properties so the file can be opened outside the dashboard.
export function exportPlot() {
  const svg = $('plot-area').querySelector('svg')
  if (!svg) return null
  const labels = [...document.querySelectorAll('.legend [aria-pressed=true]')].map((b) => [
    b.textContent.trim(),
    getComputedStyle(b.querySelector('.key') || b).borderTopColor
  ])
  return serialize(svg, '流量趋势 · ' + $('unit').textContent, labels)
}
function serialize(svg, title, labels) {
  const copy = svg.cloneNode(true)
  const elements = svg.querySelectorAll('*')
  copy.querySelectorAll('*').forEach((el, i) => {
    const style = getComputedStyle(elements[i])
    for (const key of [
      'fill',
      'stroke',
      'fill-opacity',
      'stroke-opacity',
      'stroke-width',
      'stroke-dasharray',
      'stroke-linecap',
      'stroke-linejoin',
      'stop-color',
      'font-size'
    ]) {
      if (key === 'fill' && el.getAttribute(key)?.startsWith('url(')) continue
      el.style.setProperty(key, style.getPropertyValue(key))
    }
  })
  copy.querySelectorAll('.mc-guide,.chart-band,.event-marker').forEach((node) => node.remove())
  const width = svg.clientWidth,
    height = svg.clientHeight
  const fullWidth = Math.max(320, width, ...labels.map(([name]) => 48 + Array.from(name).length * 14))
  const extra = 40 + 20 * labels.length
  const description = document.createElementNS(svg.namespaceURI, 'title')
  description.textContent = title
  copy.prepend(description)
  copy.removeAttribute('aria-hidden')
  copy.setAttribute('width', fullWidth)
  copy.setAttribute('height', height + extra)
  copy.setAttribute('viewBox', `0 ${-extra} ${fullWidth} ${height + extra}`)
  const bg = document.createElementNS(svg.namespaceURI, 'rect')
  bg.setAttribute('width', fullWidth)
  bg.setAttribute('height', height + extra)
  bg.setAttribute('y', -extra)
  bg.setAttribute('fill', getComputedStyle(document.documentElement).getPropertyValue('--bg-cell'))
  copy.prepend(bg)
  const caption = (text, x, y) => {
    const node = document.createElementNS(svg.namespaceURI, 'text')
    node.setAttribute('x', x)
    node.setAttribute('y', y)
    node.setAttribute('fill', getComputedStyle(document.body).color)
    node.setAttribute('font-size', 13)
    node.textContent = text
    copy.append(node)
  }
  caption(title, 10, 22 - extra)
  labels.forEach(([name, color], i) => {
    const y = 42 - extra + i * 20
    const mark = document.createElementNS(svg.namespaceURI, 'circle')
    mark.setAttribute('cx', 16)
    mark.setAttribute('cy', y - 4)
    mark.setAttribute('r', 5)
    mark.setAttribute('fill', color)
    copy.append(mark)
    caption(name, 30, y)
  })
  return new XMLSerializer().serializeToString(copy)
}
