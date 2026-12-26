import { multiChart } from '../chart.js'
import { esc, format, percent, duration, stamp, csv } from '../lib.js'

const maxSpan = 366 * 86400 + 7200
function comparison(from, to, mode) {
  function shift(t, afterDay = false) {
    // Do calendar arithmetic without passing through a local DST transition.
    const d = new Date(t * 1000)
    const y = d.getFullYear(),
      m = d.getMonth(),
      day = d.getDate()
    const target =
      mode === 'month'
        ? new Date(Date.UTC(y, m - 1, Math.min(day, new Date(Date.UTC(y, m, 0)).getUTCDate())))
        : new Date(Date.UTC(y, m, day - (mode === 'day' ? 1 : 7)))
    // The last wall hour can repeat. End at the next civil day boundary.
    if (afterDay)
      return +new Date(target.getUTCFullYear(), target.getUTCMonth(), target.getUTCDate() + 1) / 1000
    const h = d.getHours(),
      minute = d.getMinutes(),
      sec = d.getSeconds()
    // The Date constructor chooses the earlier occurrence of an ambiguous clock.
    const local = new Date(
      target.getUTCFullYear(),
      target.getUTCMonth(),
      target.getUTCDate(),
      h,
      minute,
      sec
    )
    if (local.getHours() === h && local.getMinutes() === minute && local.getDate() === target.getUTCDate())
      return +local / 1000
    // A nonexistent clock belongs at the jump, not that many minutes after it.
    const wall = +target / 1000 + h * 3600 + minute * 60 + sec
    let hi = +local / 1000,
      lo = hi - 86400
    while (lo + 1 < hi) {
      const mid = Math.floor((lo + hi) / 2)
      if (mid - new Date(mid * 1000).getTimezoneOffset() * 60 < wall) lo = mid
      else hi = mid
    }
    return hi
  }
  const endDate = new Date(to * 1000)
  const midnight = endDate.getHours() === 0 && endDate.getMinutes() === 0 && endDate.getSeconds() === 0
  const start = shift(from)
  let end = midnight ? shift(to - 1, true) : shift(to)
  // Once a shorter previous month is exhausted, the comparison must not
  // move backwards on each extra day of the current month.
  if (mode === 'month') {
    const first = new Date(from * 1000)
    const year = first.getFullYear(),
      month = first.getMonth()
    if (
      from === +new Date(year, month, 1) / 1000 &&
      to <= +new Date(year, month + 1, 1) / 1000 &&
      endDate.getDate() > new Date(year, month, 0).getDate()
    )
      end = from
  }
  if (start > 0 && end > start && end - start <= maxSpan && end <= 4133980800)
    return { from: start, to: end }
  const duration = to - from
  const anchor = Math.max(1, Math.min(start, 4133980800 - duration))
  return { from: anchor, to: anchor + duration, fallback: true }
}
function validReport(data, compare = true) {
  const number = (n) => Number.isFinite(n) && n >= 0
  const triple = (v) => v == null || (number(v.down) && number(v.up) && number(v.total))
  const measured = (m, range) =>
    m == null ||
    (typeof m === 'object' &&
      ['down', 'up'].every((key) => {
        const at = m[key + 'At']
        return at == null
          ? m[key] == null
          : Number.isSafeInteger(at) && at >= range.from && at < range.to && number(m[key])
      }))
  const cell = (c) => number(c.covered) && number(c.down) && number(c.up)
  const list = (v, limit, check) => Array.isArray(v) && v.length <= limit && v.every(check)
  const named = (r) => typeof r.key === 'string' && typeof r.name === 'string'
  return (
    number(data.step) &&
    data.step > 0 &&
    number(data.current.windows) &&
    number(data.current.resolution) &&
    [data.current, ...(compare ? [data.previous] : []), data.billing].every(
      (s) =>
        Number.isSafeInteger(s.from) &&
        Number.isSafeInteger(s.to) &&
        s.to > s.from &&
        number(s.covered) &&
        triple(s.bytes) &&
        triple(s.average) &&
        triple(s.peak) &&
        measured(s.measured, s) &&
        triple(s.p95) &&
        triple(s.estimate)
    ) &&
    list(data.heat, 168, cell) &&
    data.heat.length === 168 &&
    list(Object.values(data.calendar), 370, cell) &&
    Object.entries(tabs).every(([key]) =>
      list(
        data[key],
        4096,
        (r) =>
          named(r) &&
          r.key.startsWith({ devices: 'd:', groups: 'g:', interfaces: 'i:' }[key]) &&
          triple(r.bytes) &&
          triple(r.live)
      )
    ) &&
    list(
      data.lines,
      7,
      (l) =>
        named(l) &&
        l.points.length === data.lines[0].points.length &&
        triple(l.peak) &&
        measured(l.measured, data.current) &&
        list(
          l.points,
          240,
          (pt) =>
            Array.isArray(pt) &&
            pt.length === 5 &&
            pt.every(number) &&
            pt[1] > pt[0] &&
            pt[4] <= pt[1] - pt[0]
        )
    ) &&
    list(
      data.events,
      256,
      (e) => number(e.at) && typeof e.kind === 'string' && typeof e.message === 'string'
    )
  )
}
function download(kind, data) {
  const a = document.createElement('a')
  a.download = 'wrtflow-' + data.current.from + '.' + kind
  const rows = [
    ['from', 'to', 'type', 'key', 'name', 'down_B', 'up_B', 'total_B', 'covered_s', 'share_pct']
  ]
  if (kind === 'csv') {
    for (const type of ['current', 'previous']) {
      const s = data[type]
      if (s)
        rows.push([
          s.from,
          s.to,
          type,
          'wan',
          'WAN',
          s.bytes?.down,
          s.bytes?.up,
          s.bytes?.total,
          s.covered,
          ''
        ])
    }
    for (const type of ['devices', 'groups', 'interfaces'])
      for (const r of data[type])
        rows.push([
          data.current.from,
          data.current.to,
          type,
          r.key,
          r.name,
          r.bytes?.down,
          r.bytes?.up,
          r.bytes?.total,
          r.covered,
          r.sharePct
        ])
  }
  a.href = URL.createObjectURL(
    new Blob(
      [
        kind === 'json'
          ? JSON.stringify(data, (key, value) => (key === 'live' ? undefined : value))
          : csv(rows)
      ],
      {
        type: kind === 'json' ? 'application/json' : 'text/csv;charset=utf-8'
      }
    )
  )
  a.click()
  setTimeout(() => URL.revokeObjectURL(a.href), 30000)
}
const tabs = { devices: '设备', groups: '分组', interfaces: '接口' }
const metrics = { total: '合计', down: '下载', up: '上传', live: '实时' }
const options = (o) =>
  Object.entries(o)
    .map(([k, v]) => `<option value="${k}">${v}</option>`)
    .join('')
const range = (s) => stamp(s.from, 'export') + ' 至 ' + stamp(s.to, 'export')
const pct = (n) => (Number.isFinite(n) ? percent(n / 100) : '—')
function drawHeat(root, p, key) {
  const week = [...'一二三四五六日'].map((x) => '周' + x)
  const value = (c) => (key === 'total' ? c.down + c.up : c[key])
  const first = stamp(p.current.from, 'ymd')
  const last = stamp(p.current.to - 1, 'ymd')
  const dates = []
  // Traverse calendar labels independently of elapsed hours and DST.
  const day = new Date(first + 'T00:00:00Z')
  const offset = (day.getUTCDay() + 6) % 7
  while (dates.length < 370) {
    const date = day.toISOString().slice(0, 10)
    if (date > last) break
    dates.push(date)
    day.setUTCDate(day.getUTCDate() + 1)
  }
  function matrix(daily) {
    const cells = daily ? dates.map((date) => p.calendar[date]) : p.heat
    const high = Math.max(0, ...cells.map((c) => (c?.covered ? value(c) : 0)))
    const section = document.createElement('div')
    section.className = daily ? 'an-calendar' : 'an-hours'
    const previous = root.querySelector('.' + section.className)
    const old = previous?.querySelector('[tabindex="0"]')
    const restore = old && old === document.activeElement
    const restoreJump = previous?.querySelector('select') === document.activeElement
    const title = daily ? '流量日历' : '周小时累计'
    const levels = [0, 1, 2, 3, 4].map((i) => '<i data-level="' + i + '"></i>').join('')
    section.innerHTML = `<div class="an-flex"><h3>${title}</h3><span class="an-scale">${high ? '0 B ' + levels + ' ' + format(high) : ''}</span></div><output></output><div class="an-grid" role="group" aria-label="${title}" tabindex="-1"></div>`
    const grid = section.querySelector('.an-grid')
    const output = section.querySelector('output')
    let selected
    const buttons = cells.map((c, i) => {
      const x = daily ? Math.floor((i + offset) / 7) : i % 24
      const y = daily ? (i + offset) % 7 : Math.floor(i / 24)
      const date = dates[i]
      const hour = String(x).padStart(2, '0')
      const name = daily ? date + ' ' + week[y] : week[y] + ' ' + hour + ' 时'
      const b = document.createElement('button')
      b.type = 'button'
      b.tabIndex = -1
      const field = daily ? 'date' : 'hour'
      b.dataset[field] = daily ? date : String(i)
      if (old?.dataset[field] === b.dataset[field]) selected = b
      const n = c?.covered ? value(c) : 0
      b.dataset.level = c?.covered ? String(n ? Math.ceil((4 * n) / high) : 0) : 'missing'
      const info =
        name +
        ' · ' +
        metrics[key] +
        ' · ' +
        (c?.covered ? format(n) + ' · 已采集 ' + duration(c.covered) : '无采样')
      b.dataset.cell = b.title = info
      b.setAttribute('aria-label', daily ? +date.slice(-2) + ' 日 · ' + info : info)
      if (daily) b.textContent = String(+date.slice(-2))
      else if (!c?.covered) {
        const gap = document.createElement('span')
        gap.className = 'an-gap'
        gap.setAttribute('aria-hidden', 'true')
        b.append(gap)
      } else if (!n) b.textContent = '0'
      grid.append(b)
      b.onfocus = b.onclick = () => choose(b)
      b.onkeydown = (e) => {
        const next = {
          ArrowLeft: i - (daily ? 7 : 1),
          ArrowRight: i + (daily ? 7 : 1),
          ArrowUp: i - (daily ? 1 : 24),
          ArrowDown: i + (daily ? 1 : 24),
          Home: 0,
          End: cells.length - 1
        }[e.key]
        if (next === undefined) return
        e.preventDefault()
        if (!daily && ((x === 0 && e.key === 'ArrowLeft') || (x === 23 && e.key === 'ArrowRight'))) return
        buttons[next]?.focus()
      }
      return b
    })
    function choose(b) {
      if (selected) selected.tabIndex = -1
      selected = b
      b.tabIndex = 0
      output.textContent = b.dataset.cell
    }
    if (!daily || dates.length > 45) {
      const jump = document.createElement('select')
      const label = daily ? '跳至月份' : '跳至小时'
      jump.setAttribute('aria-label', label)
      jump.add(new Option(label, ''))
      if (!daily) {
        for (let h = 0; h < 24; h++) jump.add(new Option(String(h).padStart(2, '0') + ' 时', String(h)))
      } else
        dates.forEach((date, i) => {
          if (!i || date.endsWith('-01')) jump.add(new Option(date.slice(0, 7), String(i)))
        })
      jump.onchange = () => {
        if (jump.value !== '') {
          const row = daily ? 0 : Math.floor(Number(selected.dataset.hour) / 24)
          buttons[row * 24 + Number(jump.value)].focus()
        }
        jump.value = ''
      }
      section.firstElementChild.append(jump)
    }
    choose(selected || buttons[0])
    if (previous) previous.replaceWith(section)
    else root.append(section)
    // Reposition existing buttons so resizing never discards keyboard focus.
    let columns
    function layout() {
      const style = getComputedStyle(grid)
      const gap = parseFloat(style.columnGap)
      const available = grid.clientWidth - parseFloat(style.paddingRight) - 3 * parseFloat(style.fontSize)
      const capacity = Math.max(
        1,
        Math.floor(available / (parseFloat(style.getPropertyValue('--cell')) + gap))
      )
      const count = daily
        ? Math.min(capacity, Math.ceil((dates.length + offset) / 7))
        : [24, 12, 8, 6, 4, 3, 2, 1].find((n) => n <= capacity)
      if (columns === count) return false
      columns = count
      grid.querySelectorAll(':scope > span').forEach((e) => e.remove())
      function axis(text, row, col) {
        const label = document.createElement('span')
        label.textContent = text
        label.style.gridArea = row + ' / ' + col
        grid.append(label)
      }
      let lastX = -1,
        lastMonth
      buttons.forEach((b, i) => {
        const x = daily ? Math.floor((i + offset) / 7) : i % 24
        const y = daily ? (i + offset) % 7 : Math.floor(i / 24)
        const col = 2 + (x % columns)
        const row = 1 + 8 * Math.floor(x / columns)
        b.style.gridArea = row + y + 1 + ' / ' + col
        if (daily ? x === lastX : y !== 0) return
        lastX = x
        if (col === 2) week.forEach((name, n) => axis(name, row + n + 1, 1))
        if (!daily) axis(String(x).padStart(2, '0'), row, col)
        else {
          const month = dates[i].slice(5, 7)
          if (col === 2 || month !== lastMonth) axis(Number(month) + '月', row, col)
          lastMonth = month
        }
      })
      return true
    }
    layout()
    if (restore) selected.focus({ preventScroll: true })
    if (restoreJump) section.querySelector('select')?.focus({ preventScroll: true })
    return layout
  }
  if (!root.querySelector('.an-calendar')) root.replaceChildren()
  const calendar = matrix(true),
    hours = matrix(false)
  const observer = new ResizeObserver(() => {
    const movedCalendar = calendar()
    const movedHours = hours()
    const focused = document.activeElement
    if ((movedCalendar || movedHours) && root.contains(focused) && focused.matches('[data-cell]')) {
      focused.scrollIntoView({ block: 'nearest' })
    }
  })
  observer.observe(root)
  return () => observer.disconnect()
}
export function mount(root, ctx) {
  const zone = Intl.DateTimeFormat().resolvedOptions().timeZone || ctx.zone
  const chosen = new Set()
  let report,
    cleanup,
    serial = 0,
    disposed = false,
    privacy = ctx.privacy,
    active = {},
    pending = null
  const rate = (n) => (Number.isFinite(n) ? format(n, true, ctx.bits) : '—')
  const bytes = (n) => (Number.isFinite(n) ? format(n) : '—')
  const aliases = new Map()
  const counts = { 设备: 0, 分组: 0, 接口: 0 }
  function label(r) {
    if (!ctx.privacy || r.key === 'wan') return r.name
    if (!aliases.has(r.key)) {
      const kind = r.key.startsWith('d:') ? '设备' : r.key.startsWith('g:') ? '分组' : '接口'
      aliases.set(r.key, kind + ' ' + ++counts[kind])
    }
    return aliases.get(r.key)
  }
  root.innerHTML = `<div class="an">
 <form><div class="an-flex"><label>对比周期<select name="period">${options({ day: '前一天同期', week: '前一周同期', month: '前一月同期', custom: '自选区间' })}</select></label>
 <label>曲线粒度<select name="step">${options({ 0: '自动', 60: '分钟', 900: '15 分钟', 3600: '小时', 86400: '24 小时' })}</select></label>
 <label>每月账单日<input name="bill" type="number" min="1" max="31" required value="1"></label>
 <button class="an-action">应用</button></div>
 <div class="an-flex" hidden><label>对比开始<input type="datetime-local" name="start"></label><label>对比结束<input type="datetime-local" name="end"></label></div></form>
 <p role="status"></p><div class="an-results" hidden>
 <article class="an-summary"></article>
 <article><div class="an-flex"><h2>流量趋势</h2><select aria-label="趋势指标" class="an-mode"><option value="speed">速率</option><option value="traffic">流量</option></select></div><p class="an-note"></p><div class="an-chart"></div><div class="an-inspect" hidden><label>逐点查看双向合计<input type="range" class="an-scrub" min="0" value="0"></label><output class="an-point"></output></div><div class="an-peaks"></div></article>
 <article><div class="an-flex"><h2>流量排行</h2><select class="an-tab" aria-label="排行对象">${options(tabs)}</select><select class="an-sort" aria-label="排行依据">${options(metrics)}</select></div>
 <p class="an-help"></p><div class="an-list"></div></article>
 <article><div class="an-flex"><h2>WAN 热力图</h2><select class="an-dir" aria-label="热力指标">${options({ total: '合计', down: '下载', up: '上传' })}</select></div>
 <div class="an-flex"><button data-span="current">本期</button><button data-span="30">近 30 天</button><button data-span="year">年度</button><select class="an-year" aria-label="热力图年份"></select></div>
 <p>近 30 天以本期末日为准，年度按自然年统计。快捷区间只切换热力图，再次点击可刷新。蓝色越深流量越大，虚线框表示无采样。点选或用方向键查看，Home 和 End 跳至首尾。</p><p class="an-range" aria-live="polite"></p><div class="an-heat"></div></article>
 <div class="an-flex"><button hidden disabled data-export="csv">导出排行 CSV</button><button hidden disabled data-export="json">导出报告 JSON</button></div>
 </div></div>`
  const el = (s) => root.querySelector(s)
  const form = el('form'),
    fields = form.elements,
    status = el('[role=status]')
  const old = comparison(ctx.from, ctx.to, 'day')
  fields.start.value = stamp(old.from, 'input')
  fields.end.value = stamp(old.to, 'input')
  fields.period.onchange = () => {
    const custom = fields.period.value === 'custom'
    fields.start.closest('div').hidden = !custom
    for (const f of [fields.start, fields.end]) f.required = custom
  }
  function readForm() {
    const { start, end, period, bill, step } = fields
    const compare =
      period.value === 'custom'
        ? {
            from: start.value ? +new Date(start.value) / 1000 : 0,
            to: end.value ? +new Date(end.value) / 1000 : 0
          }
        : comparison(ctx.from, ctx.to, period.value)
    if (
      !(compare.from > 0 && compare.to > compare.from) ||
      (period.value === 'custom' &&
        (stamp(compare.from, 'input') !== start.value || stamp(compare.to, 'input') !== end.value))
    ) {
      status.textContent = '请检查对比时间，结束须晚于开始。'
      return
    }
    if (period.value === 'custom' && (compare.to - compare.from > maxSpan || compare.to > 4133980800)) {
      status.textContent = '对比区间最长为 366 天加 2 小时，结束时间须在接口支持范围内。'
      return
    }
    active = { compare, billDay: +bill.value, step: +step.value, period: period.value }
    return load()
  }
  function measuredText(m) {
    const direction = (k) => (m?.[k + 'At'] ? rate(m[k]) + '（' + stamp(m[k + 'At'], 'export') + '）' : '—')
    return m ? '实测峰值 ↓ ' + direction('down') + '　↑ ' + direction('up') : '无留存实测峰值'
  }
  function summary(fallback) {
    const { current: c, previous: b, billing } = report
    const cards = [
      ['本期 WAN', c.bytes],
      ['对比期 WAN', b.bytes],
      ['平均速率', c.average, true],
      ['源帧均速峰值', c.peak, true],
      ['95 分位', c.p95, true],
      ['本账期已用', billing.bytes],
      ['全期估算', billing.estimate]
    ]
    const span = (s) => s.to - s.from
    const coverage = (s) => {
      const seconds = span(s)
      const ratio = s.covered / seconds
      const share = ratio < 1 && ratio > 0.999 ? '>99.9%' : percent(ratio)
      const gap = seconds - s.covered
      return (
        duration(seconds) +
        ' · 覆盖 ' +
        duration(s.covered) +
        '（' +
        esc(share) +
        '）' +
        (gap > 0 ? ' · 缺测 ' + duration(gap) : '')
      )
    }
    const change = (current, previous) => {
      if (!previous || !Number.isFinite(current)) return '—'
      const delta = (current / previous - 1) * 100
      return (delta > 0 ? '+' : '') + delta.toFixed(1) + '%'
    }
    const comparable = span(c) === span(b) && c.covered === span(c) && b.covered === span(b)
    el('.an-summary').innerHTML =
      `<h2>WAN 流量分析</h2><p>${esc(zone)} · 本期 ${range(c)} · ${coverage(c)}</p>
 ${fallback ? '<strong>日历平移后的同期超出可用范围，已按本期等时长对比。</strong>' : ''}
 <p>对比 ${range(b)} · ${coverage(b)}</p>
 ${comparable ? '<p>合计变化 ' + change(c.bytes?.total, b.bytes?.total) + '</p>' : '<strong>区间时长不同或采样不完整，流量合计不可直接比较。</strong>'}
 <p>按实际覆盖时间计算的均速变化 ${change(c.average?.total, b.average?.total)}</p>
 <div class="an-cards">${cards
   .map(([title, v, isRate]) => {
     const fmt = isRate ? rate : bytes
     return `<div>${title}<strong>${fmt(v?.total)}</strong>↓ ${fmt(v?.down)}　↑ ${fmt(v?.up)}</div>`
   })
   .join('')}</div>
 <p>平均带宽利用率　↓ ${pct(c.utilPct?.down)}　↑ ${pct(c.utilPct?.up)}。未设带宽时留空。</p>
 <p>本期 WAN · ${measuredText(c.measured)}</p>
 <p>对比期 WAN · ${measuredText(b.measured)}</p>
 <p>实测峰值按方向独立保存，旧档或截断区间可能缺失。最长源帧 ${duration(c.resolution)}。</p><p>95 分位按整刻钟计算，排除缺测、边缘窗口和超过 15 分钟的源帧。有效 ${c.windows} 个，至少需 20 个。${c.windows < 20 ? `<strong>样本不足，还需 ${20 - c.windows} 个完整的 15 分钟窗口。</strong>` : ''}</p>
 <p>账期 ${range(billing)} · 已采集 ${duration(billing.covered)}。覆盖满 24 小时且达到已过时间的 80% 才按均速估算，短月按月末结算。</p>`
  }
  function select(k) {
    if (report.devices.some((r) => r.key === k)) ctx.go('devices', k)
    else if (report.interfaces.some((r) => r.key === k)) ctx.go('interfaces', k)
    else if (k === 'wan') ctx.go('overview')
  }
  function chart() {
    cleanup?.()
    cleanup = null
    const inspect = el('.an-inspect'),
      slider = el('.an-scrub'),
      point = el('.an-point')
    const focused = slider === document.activeElement
    inspect.hidden = true
    point.textContent = ''
    slider.oninput = null
    const area = el('.an-chart')
    area.replaceChildren()
    const peaks = el('.an-peaks')
    peaks.replaceChildren()
    for (const line of report.lines) {
      if (line.key === 'wan') continue
      const row = document.createElement('p')
      const source = line.merged ? '多 MAC 同帧聚合峰值' : '源帧均速峰值'
      row.textContent =
        label(line) +
        ' · ' +
        source +
        ' ' +
        rate(line.peak?.total) +
        '　↓ ' +
        rate(line.peak?.down) +
        '　↑ ' +
        rate(line.peak?.up) +
        (line.merged ? '' : ' · ' + measuredText(line.measured))
      peaks.append(row)
    }
    el('.an-note').textContent = '每点 ' + duration(report.step) + ' · 在排行中最多叠加六条设备或接口曲线'
    if (!report.lines.some((l) => l.points.some((pt) => pt[4] > 0))) {
      area.textContent = '所选区间无采样'
      return
    }
    const lines = report.lines.map((l, i) => ({
      ...l,
      name: label(l),
      color: ['#007aff', '#ff9500', '#34c759', '#af52de', '#ff375f', '#5ac8fa', '#a2845e'][i]
    }))
    inspect.hidden = false
    if (focused) slider.focus({ preventScroll: true })
    slider.max = String(lines[0].points.length - 1)
    slider.oninput = () => {
      const index = +slider.value
      const [from, to] = lines[0].points[index]
      slider.setAttribute('aria-valuetext', range({ from, to }))
      const values = lines.map((line) => {
        const [, , down, up, covered] = line.points[index] || []
        const value = covered
          ? el('.an-mode').value === 'speed'
            ? rate((down + up) / covered)
            : bytes(down + up)
          : '无采样'
        return line.name + ' ' + value
      })
      point.textContent = range({ from, to }) + ' · ' + values.join(' · ')
    }
    slider.oninput()
    cleanup = multiChart(area, {
      lines,
      events: ctx.privacy ? [] : report.events,
      privacy: ctx.privacy,
      canExport: () =>
        !pending && !disposed && !ctx.signal.aborted && !ctx.privacy && currentHistory(),
      bits: ctx.bits,
      metric: el('.an-mode').value,
      onSelect: select
    })
  }
  let rankedKeys = [],
    deviceKeys = [],
    openGroup = null
  // An older daemon may omit membership. Never infer it from names or
  // fetch a newer directory while viewing a frozen report.
  function membershipAvailable() {
    const seen = new Set()
    for (const { deviceIndexes: indexes } of report.groups) {
      if (!Array.isArray(indexes) || !indexes.length || indexes.length > report.devices.length) return false
      for (const i of indexes) {
        if (!Number.isSafeInteger(i) || i < 0 || i >= report.devices.length || seen.has(i)) return false
        seen.add(i)
      }
    }
    return seen.size === report.devices.length
  }
  function members(row) {
    if (row.key !== openGroup) return ''
    return (
      '<ul class="an-members">' +
      row.deviceIndexes
        .map((i) => {
          const d = report.devices[i]
          return `<li class="an-flex"><button type="button" data-device="${i}">${esc(label(d))}</button><span>${bytes(d.bytes?.total)}</span></li>`
        })
        .join('') +
      '</ul>'
    )
  }
  function ranking() {
    const list = el('.an-list')
    const focused = list.contains(document.activeElement) ? document.activeElement.dataset : null
    const action = focused?.device != null ? 'device' : focused?.group != null ? 'group' : 'line'
    const key = focused && (action === 'device' ? deviceKeys : rankedKeys)[focused[action]]
    const tab = el('.an-tab').value,
      sort = el('.an-sort').value
    const amount = (r) => (sort === 'live' ? r.live?.total : r.bytes?.[sort])
    const rows = report[tab]
      .map((r, i) => ({ r, i }))
      .sort((a, b) => (amount(b.r) ?? -1) - (amount(a.r) ?? -1))
    el('.an-help').textContent =
      (report.fallback ? '部分设备缺少目录，按原始记录显示。' : '') +
      (tab === 'interfaces' ? '接口可能重复计量，不计算占比。' : '占比按本期全部终端合计计算。') +
      ' 实时仅显示落在本期内、最近 30 秒的最新样本，导出不含实时速率。'
    const grouped = tab === 'groups'
    const available = grouped && membershipAvailable()
    rankedKeys = report[tab].map((r) => r.key)
    deviceKeys = grouped ? report.devices.map((r) => r.key) : rankedKeys
    if (!available || !rankedKeys.includes(openGroup)) openGroup = null
    if (grouped)
      el('.an-help').textContent += available
        ? ' 展开分组查看本期成员，选择设备进入详情。'
        : ' 成员信息不可用。'
    list.innerHTML =
      rows
        .map(({ r, i }, n) => {
          const name = esc(label(r)) + (!ctx.privacy && r.key === 'g:' ? '（系统分类）' : '')
          let control = ''
          if (!grouped)
            control = `<button data-line="${i}" aria-pressed="${chosen.has(r.key)}">${chosen.has(r.key) ? '移除' : '叠加'}</button>`
          else if (available) {
            const expanded = openGroup === r.key
            const text = (expanded ? '收起' : '展开') + '成员 · ' + r.deviceIndexes.length + ' 台'
            control = `<button type="button" data-group="${i}" aria-expanded="${expanded}" aria-label="${text} · ${name}">${text}</button>`
          }
          return `<div><div class="an-flex"><b>${n + 1}</b>${tab === 'devices' ? `<button data-device="${i}">${name}</button>` : `<strong>${name}</strong>`} ${bytes(r.bytes?.total)} ${pct(r.sharePct)}
 ${control}</div>
 <p class="an-rates"><span>↓ ${bytes(r.bytes?.down)}</span> <span>↑ ${bytes(r.bytes?.up)}</span> <span class="an-live">实时 ${rate(r.live?.total)}</span> <span>↓ ${rate(r.live?.down)}</span> <span>↑ ${rate(r.live?.up)}</span></p>${grouped ? members(r) : ''}</div>`
        })
        .join('') || '暂无记录'
    if (key) {
      const index = (action === 'device' ? deviceKeys : rankedKeys).indexOf(key)
      const button = list.querySelector('[data-' + action + '="' + index + '"]')
      if (button) {
        button.focus({ preventScroll: true })
        const box = button.getBoundingClientRect(),
          bounds = list.getBoundingClientRect()
        if (box.top < bounds.top || box.bottom > bounds.bottom) button.scrollIntoView({ block: 'nearest' })
      }
    }
  }
  const year = el('.an-year'),
    heatRoot = el('.an-heat')
  let stopLayout,
    heatData,
    heatID = 0,
    span = 'current'
  function heat() {
    if (!heatData) return
    const c = heatData.current
    el('.an-range').textContent =
      range(c) +
      ' · ' +
      zone +
      (c.resolution > 3600 ? ' · 源帧最长 ' + duration(c.resolution) + '，跨格流量为估算。' : '') +
      (c.covered ? '' : ' · 所选区间无 WAN 采样')
    stopLayout?.()
    stopLayout = drawHeat(heatRoot, heatData, el('.an-dir').value)
  }
  async function switchHeat(mode, explicit = true) {
    const automatic = !explicit && !ctx.paused
    const id = ++heatID
    const keep = mode === span && mode === '30' && heatData
    const ownerFrom = ctx.from,
      ownerTo = ctx.to
    span = mode
    for (const b of root.querySelectorAll('[data-span]'))
      b.setAttribute('aria-pressed', b.dataset.span === mode)
    if (mode === 'current') {
      heatData = report
      heat()
      return
    }
    const end = report.current.to
    const d = new Date((end - 1) * 1000)
    const from =
      +(mode === '30'
        ? new Date(d.getFullYear(), d.getMonth(), d.getDate() - 29)
        : new Date(+year.value, 0, 1)) / 1000
    const to = mode === '30' ? end : +new Date(+year.value + 1, 0, 1) / 1000
    if (!keep) {
      heatData = null
      stopLayout?.()
      stopLayout = null
      heatRoot.replaceChildren()
    }
    // Keep the published label and keyboard focus unchanged during background reads.
    if (!automatic || !keep)
      el('.an-range').textContent = (keep ? range(heatData.current) + ' · ' : '') + '正在读取热力图…'
    function stale() {
      return disposed || ctx.signal.aborted || id !== heatID || (automatic && ctx.paused && keep)
    }
    try {
      const data = await ctx.read('analytics.report', { from, to, zone, keys: [] })
      if (stale()) return
      if (!validReport(data, false) || data.current.from !== from || data.current.to !== to) throw Error()
      const { current, calendar, heat: hours } = data
      heatData = { current, calendar, heat: hours }
      heat()
    } catch (err) {
      if (stale()) return
      if (err?.name === 'AbortError' && (ownerFrom !== ctx.from || ownerTo !== ctx.to)) return
      heatData = null
      stopLayout?.()
      stopLayout = null
      el('.an-range').textContent = '热力图读取失败，请检查区间后重试。'
      heatRoot.innerHTML = '<button data-heat-retry>重试</button>'
    }
  }
  year.onchange = () => switchHeat('year')
  function syncHeat(explicit) {
    const anchor = new Date((report.current.to - 1) * 1000).getFullYear()
    if (!year.length || anchor > +year.options[0].value) {
      const previous = year.value
      year.replaceChildren()
      for (let y = Math.max(anchor, new Date().getFullYear()); y >= 1971; y--)
        year.add(new Option(y + ' 年', y))
      year.value = previous || String(anchor)
    }
    if (!explicit && ctx.paused && span === '30' && heatData) return
    if (span === 'current' || !heatData || (span === '30' && heatData.current.to !== report.current.to))
      return switchHeat(span, explicit)
  }
  const exportButtons = root.querySelectorAll('[data-export]')
  let reportRevision
  const currentHistory = () => ctx.historyCurrent?.(reportRevision) ?? true
  const panels = root.querySelectorAll('.an-results > article:not(.an-summary)')
  const unwatch = ctx.watchHistory?.(waitForHistory)
  function waitForHistory() {
    enableExport(false)
    heatID++
    stopLayout?.()
    stopLayout = null
    heatData = report = null
    heatRoot.replaceChildren()
    clearIdentities()
    for (const panel of panels) panel.hidden = true
    el('.an-results').hidden = false
    el('.an-summary').innerHTML = '<p>设备修改尚在核对，暂不显示分析报告。</p>'
    status.textContent = ''
  }
  function enableExport(enabled) {
    for (const button of exportButtons) {
      button.hidden = !!ctx.privacy
      button.disabled = !!ctx.privacy || !enabled || !currentHistory()
    }
  }
  function redrawIdentities() {
    if (ctx.privacy) for (const tab of Object.keys(tabs)) report[tab].forEach(label)
    ranking()
    chart()
  }
  function clearIdentities() {
    if (!report) openGroup = null
    rankedKeys = []
    deviceKeys = []
    cleanup?.()
    cleanup = null
    for (const selector of ['.an-list', '.an-chart', '.an-peaks', '.an-point'])
      el(selector).replaceChildren()
  }
  let inFlight, frozen
  function viewRange() {
    if (ctx.paused && frozen?.from === ctx.from && frozen?.to === ctx.to && report) return report.current
    return ctx
  }
  function freezeLateRead(id, paused, from, to) {
    if (id !== serial || paused || !ctx.paused || !report) return false
    frozen = { from, to }
    enableExport(true)
    status.textContent = ''
    return true
  }
  function load(explicit = true) {
    inFlight = readReport(explicit)
    return inFlight
  }
  async function readReport(explicit) {
    const id = ++serial
    const revision = ctx.historyRevision
    const { from, to } = viewRange()
    const paused = !!ctx.paused
    if (!paused || (from === ctx.from && to === ctx.to)) frozen = null
    if (explicit && report && (report.current.from !== from || report.current.to !== to)) {
      heatID++
      if (span === '30' && heatData?.current.to !== to) heatData = null
      report = null
      clearIdentities()
      el('.an-results').hidden = true
    }
    pending = { from, to, revision }
    enableExport(false)
    status.textContent = '正在读取流量…'
    try {
      const { period, ...args } = active
      const { fallback, ...compare } = period === 'custom' ? args.compare : comparison(from, to, period)
      args.compare = compare
      const data = await ctx.read('analytics.report', {
        ...args,
        from,
        to,
        zone,
        keys: [...chosen]
      })
      if (disposed || ctx.signal.aborted || serial !== id) return
      if (ctx.historyCurrent?.(revision) === false) return waitForHistory()
      if (!explicit && freezeLateRead(id, paused, from, to)) return
      if (!validReport(data) || data.current.from !== from || data.current.to !== to)
        throw new Error('invalid_report')
      report = data
      reportRevision = revision
      let removed = 0
      for (const key of chosen) {
        if (!report.lines.some((line) => line.key === key)) {
          chosen.delete(key)
          removed++
        }
      }
      el('.an-results').hidden = false
      for (const panel of panels) panel.hidden = false
      summary(fallback)
      redrawIdentities()
      enableExport(true)
      status.textContent =
        (removed ? `本期有 ${removed} 条叠加曲线无记录，已移除。` : '') +
        (data.current.covered ? '' : '本期无 WAN 采样，请检查采集状态或更换区间。')
      return syncHeat(explicit)
    } catch {
      if (disposed || serial !== id || ctx.signal.aborted) return
      if (ctx.historyCurrent?.(revision) === false) return waitForHistory()
      if (!explicit && freezeLateRead(id, paused, from, to)) return
      heatID++
      heatData = null
      report = null
      span = 'current'
      chosen.clear()
      clearIdentities()
      el('.an-results').hidden = true
      status.textContent = '读取失败。请检查区间和时区，点击应用重试。'
    } finally {
      if (serial === id) pending = null
    }
  }
  form.onsubmit = (e) => {
    e.preventDefault()
    readForm()
  }
  el('.an-tab').onchange = el('.an-sort').onchange = ranking
  el('.an-dir').onchange = heat
  el('.an-mode').onchange = chart
  el('.an-results').onclick = (e) => {
    const b = e.target.closest('button')
    if (!b || !report) return
    const d = b.dataset
    if (d.group != null) {
      const key = report.groups[+d.group].key
      openGroup = openGroup === key ? null : key
      b.focus({ preventScroll: true })
      ranking()
      return
    }
    if (d.device != null) select(report.devices[+d.device].key)
    if (d.line != null) {
      const key = report[el('.an-tab').value][+d.line].key
      if (chosen.has(key)) chosen.delete(key)
      else if (chosen.size < 6) chosen.add(key)
      else {
        status.textContent = '最多叠加六条曲线'
        return
      }
      ranking()
      load()
    }
    if (d.span || d.heatRetry != null) void switchHeat(d.span || span)
    if (
      !pending &&
      !disposed &&
      !ctx.signal.aborted &&
      report.current.from === viewRange().from &&
      report.current.to === viewRange().to &&
      !ctx.privacy &&
      currentHistory() &&
      ['csv', 'json'].includes(d.export)
    )
      download(d.export, report)
  }
  ctx.refresh(() => {
    if (disposed || ctx.signal.aborted) return
    if (privacy !== ctx.privacy) {
      privacy = ctx.privacy
      enableExport(false)
      clearIdentities()
      if (report) redrawIdentities()
    }
    // The host coalesces periodic updates while this promise is pending.
    // Explicit range changes preempt it via the host's reader and serial.
    // Older hosts have no intent flag. Recognize a preset duration change
    // without treating a fixed-start range growing on each tick as explicit.
    const explicit =
      ctx.explicitRange ??
      !!(
        report &&
        ctx.from !== report.current.from &&
        ctx.to - ctx.from !== report.current.to - report.current.from
      )
    if (ctx.historyRevision !== (pending ? pending.revision : reportRevision)) {
      frozen = null
      return load(true)
    }
    if (explicit) frozen = null
    if (!explicit && pending && pending.from === ctx.from && pending.to === ctx.to) return inFlight
    return load(explicit)
  })
  readForm()
  return () => {
    disposed = true
    unwatch?.()
    stopLayout?.()
    cleanup?.()
  }
}
