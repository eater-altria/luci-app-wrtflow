import { multiChart } from '../chart.js'
import { esc, format, percent, duration, stamp, csv } from '../lib.js'

function comparison(from, to, mode) {
  function shift(t) {
    const d = new Date(t * 1000)
    if (mode === 'month') {
      const date = d.getDate()
      d.setDate(1)
      d.setMonth(d.getMonth() - 1)
      d.setDate(Math.min(date, new Date(d.getFullYear(), d.getMonth() + 1, 0).getDate()))
    } else d.setDate(d.getDate() - (mode === 'day' ? 1 : 7))
    return +d / 1000
  }
  const start = shift(from),
    end = shift(to - 1) + 1
  return { from: start, to: end > start ? end : start + to - from }
}
function validReport(data) {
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
    [data.current, data.previous, data.billing].every(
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
        rows.push([s.from, s.to, type, 'wan', 'WAN', s.bytes?.down, s.bytes?.up, s.bytes?.total, s.covered])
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
function heatmap(p, key) {
  const value = (c) => (key === 'total' ? c.down + c.up : c[key])
  function grid(entries) {
    const high = Math.max(1, ...entries.map(([, c]) => value(c)))
    return entries
      .map(([label, c]) => {
        const info =
          label + ' · ' + (c.covered ? format(value(c)) + ' · 已采集 ' + duration(c.covered) : '无采样')
        return `<button type="button" data-cell="${esc(info)}" title="${esc(info)}" style="--level:${c.covered ? Math.round(10 + (65 * value(c)) / high) : 0}%">${esc(label)}</button>`
      })
      .join('')
  }
  const dates = []
  const d = new Date(p.current.from * 1000)
  d.setHours(12, 0, 0, 0)
  const last = stamp(p.current.to - 1, 'ymd')
  while (dates.length < 370 && stamp(+d / 1000, 'ymd') <= last) {
    const k = stamp(+d / 1000, 'ymd')
    dates.push([k.slice(5), p.calendar[k] || { down: 0, up: 0, covered: 0 }])
    d.setDate(d.getDate() + 1)
  }
  return `<h3>流量日历</h3><div class="an-grid">${grid(dates)}</div><h3>每周各时段</h3><div class="an-grid">${grid(p.heat.map((c, i) => ['一二三四五六日'[Math.floor(i / 24)] + ' ' + String(i % 24).padStart(2, '0') + '时', c]))}</div>`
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
 <article><div class="an-flex"><h2>流量趋势</h2><select aria-label="趋势指标" class="an-mode"><option value="speed">速率</option><option value="traffic">流量</option></select></div><p class="an-note"></p><div class="an-chart"></div><div class="an-peaks"></div></article>
 <article><div class="an-flex"><h2>流量排行</h2><select class="an-tab" aria-label="排行对象">${options(tabs)}</select><select class="an-sort" aria-label="排行依据">${options(metrics)}</select></div>
 <p class="an-help"></p><div class="an-list"></div></article>
 <article><div class="an-flex"><h2>WAN 热力图</h2><select class="an-dir" aria-label="热力指标">${options({ total: '合计', down: '下载', up: '上传' })}</select></div>
 <p>颜色越深流量越大，灰色表示无采样。点选查看流量与覆盖时间。</p><output></output><div class="an-heat"></div></article>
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
    active = { compare, billDay: +bill.value, step: +step.value, period: period.value }
    return load()
  }
  function measuredText(m) {
    const direction = (k) => (m?.[k + 'At'] ? rate(m[k]) + '（' + stamp(m[k + 'At'], 'export') + '）' : '—')
    return m ? '实测峰值 ↓ ' + direction('down') + '　↑ ' + direction('up') : '无留存实测峰值'
  }
  function summary() {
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
    const coverage = (s) =>
      duration(span(s)) + ' · 覆盖 ' + duration(s.covered) + '（' + percent(s.covered / span(s)) + '）'
    const change = (current, previous) => {
      if (!previous || !Number.isFinite(current)) return '—'
      const delta = (current / previous - 1) * 100
      return (delta > 0 ? '+' : '') + delta.toFixed(1) + '%'
    }
    const comparable = span(c) === span(b) && c.covered === span(c) && b.covered === span(b)
    el('.an-summary').innerHTML =
      `<h2>WAN 流量分析</h2><p>${esc(zone)} · 本期 ${range(c)} · ${coverage(c)}</p>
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
 <p>实测峰值按方向独立保存，旧档或截断区间可能缺失。最长源帧 ${duration(c.resolution)}。95 分位按整刻钟计算，排除缺测和边缘窗口，有效 ${c.windows} 个，至少需 20 个。</p>
 <p>账期 ${range(billing)} · 已采集 ${duration(billing.covered)}。覆盖满 24 小时且达到已过时间的 80% 才按均速估算，短月按月末结算。</p>`
  }
  function select(k) {
    if (report.devices.some((r) => r.key === k)) ctx.go('devices', k)
  }
  function chart() {
    cleanup?.()
    cleanup = null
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
    cleanup = multiChart(area, {
      lines,
      events: ctx.privacy ? [] : report.events,
      bits: ctx.bits,
      metric: el('.an-mode').value,
      onSelect: select
    })
  }
  function ranking() {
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
    el('.an-list').innerHTML =
      rows
        .map(({ r, i }, n) => {
          const name = esc(label(r)) + (!ctx.privacy && r.key === 'g:' ? '（系统分类）' : '')
          return `<div><div class="an-flex"><b>${n + 1}</b>${tab === 'devices' ? `<button data-device="${i}">${name}</button>` : `<strong>${name}</strong>`} ${bytes(r.bytes?.total)} ${pct(r.sharePct)}
 ${tab === 'groups' ? '' : `<button data-line="${i}" aria-pressed="${chosen.has(r.key)}">${chosen.has(r.key) ? '移除' : '叠加'}</button>`}</div>
 <p>↓ ${bytes(r.bytes?.down)}　↑ ${bytes(r.bytes?.up)} · 实时 ${rate(r.live?.total)}（↓ ${rate(r.live?.down)}　↑ ${rate(r.live?.up)}）</p></div>`
        })
        .join('') || '暂无记录'
  }
  function heat() {
    el('output').textContent = ''
    el('.an-heat').innerHTML = report.current.covered
      ? heatmap(report, el('.an-dir').value)
      : '所选区间无 WAN 采样'
  }
  const exportButtons = root.querySelectorAll('[data-export]')
  function enableExport(enabled) {
    for (const button of exportButtons) {
      button.hidden = !!ctx.privacy
      button.disabled = !!ctx.privacy || !enabled
    }
  }
  function redrawIdentities() {
    if (ctx.privacy) for (const tab of Object.keys(tabs)) report[tab].forEach(label)
    ranking()
    chart()
  }
  function clearIdentities() {
    cleanup?.()
    cleanup = null
    for (const selector of ['.an-list', '.an-chart', '.an-peaks']) el(selector).replaceChildren()
  }
  async function load() {
    const id = ++serial
    const { from, to } = ctx
    pending = { from, to }
    enableExport(false)
    status.textContent = '正在读取流量…'
    try {
      const { period, ...args } = active
      if (period !== 'custom') args.compare = comparison(from, to, period)
      const data = await ctx.read('analytics.report', {
        ...args,
        from,
        to,
        zone,
        keys: [...chosen]
      })
      if (disposed || ctx.signal.aborted || serial !== id) return
      if (!validReport(data) || data.current.from !== from || data.current.to !== to)
        throw new Error('invalid_report')
      report = data
      let removed = 0
      for (const key of chosen) {
        if (!report.lines.some((line) => line.key === key)) {
          chosen.delete(key)
          removed++
        }
      }
      el('.an-results').hidden = false
      summary()
      redrawIdentities()
      heat()
      enableExport(true)
      status.textContent =
        (removed ? `本期有 ${removed} 条叠加曲线无记录，已移除。` : '') +
        (data.current.covered ? '' : '本期无 WAN 采样，请检查采集状态或更换区间。')
    } catch {
      if (disposed || serial !== id || ctx.signal.aborted) return
      report = null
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
    if (d.cell) el('output').textContent = d.cell
    if (
      !pending &&
      !disposed &&
      !ctx.signal.aborted &&
      report.current.from === ctx.from &&
      report.current.to === ctx.to &&
      !ctx.privacy &&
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
    // Host callbacks are serialized. Do not let an old read hold up a new range.
    // load owns the generation check and handles its own errors.
    if (!pending || pending.from !== ctx.from || pending.to !== ctx.to) void load()
  })
  readForm()
  return () => {
    disposed = true
    cleanup?.()
  }
}
