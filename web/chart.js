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
  const max = Math.max(0, ...values.map((p) => Math.max(lines.down ? p.d : 0, lines.up ? p.u : 0)))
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
  for (const p of points) {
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
  const area = $('plot-area'),
    cursor = $('cursor'),
    tip = $('tooltip')
  function hide() {
    current = -1
    cursor.hidden = tip.hidden = true
  }
  function focus(index) {
    if (!points.length) return
    current = Math.max(0, Math.min(points.length - 1, index))
    const p = points[current]
    const tpl = mode.values[current]
    const dateKey = data.to - data.from > 86400 ? 'full' : data.step >= 60 ? 'hm' : 'hms'
    const time = stamp(p.a, dateKey) + ' – ' + stamp(p.z, dateKey)
    const [down, up] = [tpl.d, tpl.u].map((n) => format(n, mode.rate, options.bits))
    const label = time + '，' + (p.n ? '下载 ' + down + '，上传 ' + up : '暂无记录')
    area.setAttribute('aria-valuenow', current)
    area.setAttribute('aria-valuetext', label)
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
    const width = tip.offsetWidth
    tip.style.left =
      Math.max(0, Math.min(w - width, p.x + width + 14 <= w ? p.x + 14 : p.x - width - 14)) + 'px'
  }
  function draw() {
    if (!data) return
    w = area.clientWidth
    const height = area.clientHeight
    if (!w || !height) return
    const empty = !data.covered || !data.series.length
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
    mode = plotModel(data.series, options.metric, options.bits, options.lines)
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
    const width = { md: 3.6, full: 6.9, hm: 3.35, hms: 4.7 }[dateKey] * font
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
  area.addEventListener('pointerdown', follow)
  area.addEventListener('pointermove', follow)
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
    }
    if (e.key === 'Escape') hide()
  })
  document.addEventListener('pointerdown', (e) => {
    if (!area.contains(e.target)) hide()
  })
  new ResizeObserver(draw).observe(area)
  return (next, opts) => {
    if (data && (next.target !== data.target || next.step !== data.step || next.to < data.to)) hide()
    data = next
    options = opts
    draw()
  }
}
