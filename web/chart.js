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
  const values = series.map(([a, z, d, u, n]) => ({
    a,
    z,
    n,
    d: n ? d / (rate ? n : 1) : 0,
    u: n ? u / (rate ? n : 1) : 0
  }))
  const max = values.reduce((m, p) => Math.max(m, lines.down ? p.d : 0, lines.up ? p.u : 0), 0)
  const factor = rate && bits ? 8 : 1
  const i = Math.min(6, Math.max(0, Math.floor(Math.log10(max * factor || 1) / 3)))
  const scale = 1000 ** i / factor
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
    ? '正在读取采样记录…'
    : !data.first
      ? '正在采集，首个采样约需 5 秒。'
      : data.to <= data.first
        ? '所选时段早于首条记录。请换一个时段。'
        : data.target === 'wan' && !data.wan
          ? '外网接口未连接。可在网络接口中查看其他网卡。'
          : '此时段没有采样记录，请换一个时段。'

export function chart() {
  let data,
    options,
    points = [],
    current = -1,
    w,
    mode
  let windowRange,
    hold,
    contact,
    pinnedAt,
    peakIndex = 0
  const area = $('plot-area'),
    cursor = $('cursor'),
    tip = $('tooltip')
  function cancelHold() {
    clearTimeout(hold)
    contact = null
  }
  function hide() {
    cancelHold()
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
    const messages = (options.events || [])
      .filter((e) => e.at >= p.a && e.at < p.z)
      .map((e) => e.message || e.kind)
      .join(' · ')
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
    if (messages) tip.innerHTML += '<p>' + esc(messages) + '</p>'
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
    const empty = !data.covered || !series.length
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
    if (options.lines.down) body += seriesPath(points, 'd', base, 'download')
    if (options.lines.up) body += seriesPath(points, 'u', base, 'upload')
    for (const event of options.events || []) {
      if (event.at < values[0].a || event.at >= values.at(-1).z) continue
      body += marker(tx(event.at), top, base, event)
    }
    peakIndex = values.findIndex(
      (p) => p.n && ((options.lines.down && p.d === mode.max) || (options.lines.up && p.u === mode.max))
    )
    $('peak').disabled = peakIndex < 0
    $('peak').textContent =
      peakIndex < 0 ? '无采样' : '区间峰值 ' + format(mode.max, mode.rate, options.bits)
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
    $('unit').title = mode.rate ? '切换为' + (options.bits ? '字节每秒' : '比特每秒') : '每个时间段的流量'
    $('unit').disabled = !mode.rate
    $('unit').setAttribute('aria-label', unit + '，' + $('unit').title)
    const maxDown = Math.max(...values.map((p) => p.d)),
      maxUp = Math.max(...values.map((p) => p.u))
    $('chart-summary').textContent =
      '横轴为时间，纵轴为' +
      (mode.rate ? '平均速率' : '分时流量') +
      '。最高下载 ' +
      format(maxDown, mode.rate, options.bits) +
      '，最高上传 ' +
      format(maxUp, mode.rate, options.bits) +
      '。'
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
  function follow(e) {
    if (!points.length) return
    const x = e.clientX - area.getBoundingClientRect().left
    let idx = 0
    for (let i = 1; i < points.length; i++)
      if (Math.abs(points[i].x - x) < Math.abs(points[idx].x - x)) idx = i
    focus(idx)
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
  $('reset-zoom').onclick = area.ondblclick = () => {
    windowRange = null
    hide()
    draw()
  }
  $('peak').onclick = () => {
    if (peakIndex >= 0) {
      area.focus()
      focus(peakIndex)
    }
  }
  area.addEventListener('pointerdown', (e) => {
    hide()
    follow(e)
    if (e.pointerType === 'touch') {
      contact = { x: e.clientX, y: e.clientY }
      hold = setTimeout(() => {
        contact = null
        pinnedAt = points[current]?.a
      }, 500)
    }
  })
  area.addEventListener('pointerup', cancelHold)
  area.addEventListener('pointermove', (e) => {
    if (contact && Math.hypot(e.clientX - contact.x, e.clientY - contact.y) > 8) cancelHold()
    if (pinnedAt === undefined) follow(e)
  })
  area.addEventListener('pointerleave', (e) => {
    if (e.pointerType !== 'touch') hide()
  })
  area.addEventListener('pointercancel', hide)
  area.addEventListener('blur', hide)
  area.addEventListener('focus', () => {
    if (current < 0) focus(points.length - 1)
  })
  area.addEventListener('keydown', (e) => {
    if (!points.length) return
    const k = current < 0 ? points.length - 1 : current
    const idx = {
      ArrowLeft: k - 1,
      ArrowDown: k - 1,
      ArrowRight: k + 1,
      ArrowUp: k + 1,
      Home: 0,
      End: points.length - 1
    }[e.key]
    if (idx !== undefined) {
      e.preventDefault()
      focus(idx)
      if (pinnedAt !== undefined) pinnedAt = points[current].a
    }
    if (e.key === 'Escape') hide()
  })
  document.addEventListener('pointerdown', (e) => {
    if (!area.contains(e.target)) hide()
  })
  new ResizeObserver(draw).observe(area)
  return (next, opts) => {
    if (!next) {
      hide()
      data = mode = options = windowRange = null
      points = []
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

function marker(x, top, base, event) {
  return `<path class="event-marker" stroke="var(--warning)" stroke-dasharray="3 3" d="M${pt(x, top)}V${base}"><title>${esc(event.message || event.kind)}</title></path>`
}

export function multiChart(root, { lines, events = [], bits = false, metric = 'speed', onSelect }) {
  const box = document.createElement('div')
  box.className = 'multi-chart'
  root.replaceChildren(box)
  const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg')
  const legend = document.createElement('div')
  const readout = document.createElement('div')
  box.append(svg, readout, legend)
  svg.setAttribute('aria-label', '各对象双向合计趋势')
  svg.setAttribute('role', 'img')
  const rate = metric === 'speed'
  let from = Infinity,
    to = -Infinity,
    max = null
  const series = lines.map(({ key, name, color, points }, i) => {
    const tone =
      typeof color === 'string' && /^(#[a-f0-9]{3,8}|var\(--[a-z0-9-]+\)|[a-z]+)$/i.test(color)
        ? color
        : `var(--slice-${i % 5})`
    const button = document.createElement('button')
    button.type = 'button'
    button.textContent = name
    button.style.setProperty('--tone', tone)
    button.disabled = !onSelect
    button.onclick = () => onSelect?.(key)
    legend.append(button)
    const values = points.map(([a, z, d, u, n]) => {
      from = Math.min(from, a)
      to = Math.max(to, z)
      const value = n > 0 && Number.isFinite(d) && Number.isFinite(u) ? (d + u) / (rate ? n : 1) : null
      if (value != null) max = Math.max(max, value)
      return { a, z, value }
    })
    return { key, name, tone, values }
  })
  function draw() {
    const width = box.clientWidth
    if (!width) return
    svg.setAttribute('viewBox', `0 0 ${width} 220`)
    if (!(to > from) || max === null) {
      readout.textContent = '暂无记录'
      return
    }
    const x = (t) => 8 + ((width - 16) * (t - from)) / (to - from)
    const y = (v) => 190 - (154 * v) / (max || 1)
    const time = (t) => stamp(t, to - from > 86400 ? 'full' : 'hms')
    let body = `<text x="8" y="16">${format(max, rate, bits)}</text><path stroke="var(--line)" d="M8 190H${width - 8}"/><text x="8" y="212">${time(from)}</text><text x="${width - 8}" y="212" text-anchor="end">${time(to)}</text>`
    for (const e of events || []) if (e.at >= from && e.at < to) body += marker(x(e.at), 28, 190, e)
    series.forEach(({ tone, values, name }, i) => {
      let path = '',
        end,
        connected = false
      for (const { a, z, value } of values) {
        if (value == null) {
          connected = false
          continue
        }
        const pos = pt(x((a + z) / 2), y(value))
        path += (connected && end === a ? 'L' : 'M') + pos + 'h0'
        connected = true
        end = z
      }
      body += `<g data-index="${i}"><title>${esc(name)}</title><path d="${path}" fill="none" stroke="${tone}" stroke-width="3" stroke-linecap="round"/><path d="${path}" fill="none" stroke="transparent" stroke-width="14" stroke-linecap="round"/></g>`
    })
    svg.innerHTML = body
    svg.onclick = (e) => {
      const group = e.target.closest('g[data-index]')
      if (group) onSelect?.(series[group.dataset.index].key)
    }
    svg.onpointermove = svg.onpointerdown = (e) => {
      const t = from + ((e.clientX - svg.getBoundingClientRect().left - 8) / (width - 16)) * (to - from)
      const labels = series.map(({ name, values }) => {
        const p = values.find((p) => p.a <= t && t < p.z)
        return name + ' ' + (p?.value == null ? '—' : format(p.value, rate, bits))
      })
      for (const event of events || [])
        if (Math.abs(x(t) - x(event.at)) < 8) labels.push(event.message || event.kind)
      readout.textContent = [time(t), ...labels].join(' · ')
    }
  }
  const observer = new ResizeObserver(draw)
  observer.observe(box)
  draw()
  return () => {
    observer.disconnect()
    box.remove()
  }
}

// Inline presentation properties so the file can be opened outside the dashboard.
export function exportPlot() {
  const svg = $('plot-area').querySelector('svg')
  if (!svg) return null
  const copy = svg.cloneNode(true)
  const elements = svg.querySelectorAll('*')
  copy.querySelectorAll('*').forEach((el, i) => {
    const style = getComputedStyle(elements[i])
    for (const key of [
      'fill',
      'stroke',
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
  const width = svg.clientWidth,
    height = svg.clientHeight
  copy.setAttribute('height', height + 30)
  copy.setAttribute('viewBox', `0 -30 ${width} ${height + 30}`)
  const bg = document.createElementNS(svg.namespaceURI, 'rect')
  bg.setAttribute('width', width)
  bg.setAttribute('height', height + 30)
  bg.setAttribute('y', -30)
  bg.setAttribute('fill', getComputedStyle(document.documentElement).getPropertyValue('--bg-cell'))
  copy.prepend(bg)
  const caption = document.createElementNS(svg.namespaceURI, 'text')
  caption.setAttribute('y', -10)
  caption.setAttribute('fill', getComputedStyle(document.body).color)
  caption.setAttribute('font-size', 12)
  caption.textContent =
    $('unit').textContent +
    ' · ' +
    Array.from(document.querySelectorAll('.legend [aria-pressed=true]'), (b) => b.textContent).join(' / ')
  copy.append(caption)
  return new XMLSerializer().serializeToString(copy)
}
