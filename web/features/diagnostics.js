import { saveConfig } from './config-feedback.js'
import { esc, format, duration, stamp } from '../lib.js'

const labels = {
  wan: '外网',
  devices: '终端',
  router: '路由器自身',
  lan: '局域网互传',
  ipv4: 'IPv4 终端',
  ipv6: 'IPv6 终端',
  unattributed: '未归属流量'
}
export function measured(value) {
  if (!Number.isFinite(value)) throw Error()
  return (value < 0 ? '−' : '') + format(Math.abs(value))
}
export function coverage(seconds, ctx) {
  if (!Number.isSafeInteger(seconds) || seconds < 0 || seconds > ctx.to - ctx.from) throw Error()
  if (!seconds) return '无采样'
  const span = ctx.to - ctx.from
  if (seconds === span) return seconds + ' 秒 · 100.0%'
  const percent = (seconds * 100) / span
  const label = percent > 99.9 ? '>99.9' : percent < 0.1 ? '<0.1' : percent.toFixed(1)
  return seconds + ' 秒 · ' + label + '%'
}
// Serialise read/compare/write across same-origin tabs where Web Locks are
// available. Older/insecure browsers still share a queue within this page.
let pending = Promise.resolve()
function saveExclusive(task, signal) {
  if (globalThis.navigator?.locks?.request)
    return navigator.locks.request('wrtflow.traffic.save', { signal }, task)
  const next = pending.then(task)
  pending = next.catch(() => {})
  return next
}
export function connect(root, ctx, method, render, editor, parse, bind) {
  const view = root.querySelector('[data-live]')
  const config = root.querySelector('[data-editor]')
  let seq = 0
  let defaultLAN = null
  const refresh = async () => {
    const current = ++seq
    try {
      const data = await ctx.read(method, { from: ctx.from, to: ctx.to })
      if (!ctx.signal.aborted && seq === current) {
        const expanded = view.querySelector('[data-explain]')?.open
        const breakdown = view.querySelector('[data-reconciliation] details')?.open
        const focus = view.contains(document.activeElement) ? document.activeElement.dataset.keep : null
        view.innerHTML = render(data, ctx)
        if (expanded && view.querySelector('[data-explain]'))
          view.querySelector('[data-explain]').open = true
        if (breakdown) view.querySelector('[data-reconciliation] details')?.setAttribute('open', '')
        bind?.(view, data, ctx)
        if (focus) {
          const target = view.querySelector('[data-keep="' + CSS.escape(focus) + '"]')
          const fallback = focus === 'history' ? view.querySelector('[data-trend-title]') : null
          ;(target ?? fallback)?.focus({ preventScroll: true })
        }
        if (
          method === 'traffic.diagnostics' &&
          typeof data.defaultLAN === 'string' &&
          /^[a-zA-Z0-9_]{1,32}$/.test(data.defaultLAN)
        )
          defaultLAN = data.defaultLAN
      }
    } catch {
      if (!ctx.signal.aborted && seq === current)
        view.innerHTML =
          '<p role="alert">读取失败，请检查采集服务是否正常运行。</p><button type="button" data-retry>重试</button>'
    }
  }
  view.onclick = (e) => {
    if (e.target.closest('[data-retry]')) refresh()
  }
  ctx.refresh(refresh)
  const load = async (current, warning) => {
    if (!ctx.writable || ctx.privacy) {
      config.hidden = true
      return
    }
    try {
      const initial = current ?? (await ctx.config('traffic'))
      if (ctx.signal.aborted) return
      config.innerHTML = editor(initial)
      const form = config.querySelector('form')
      const status = form.querySelector('output')
      const fields = form.querySelector('fieldset')
      if (warning) {
        config.querySelector('details').open = true
        status.textContent = warning
      }
      let locked = false
      form.onsubmit = async (e) => {
        e.preventDefault()
        if (fields.disabled || !ctx.writable || ctx.privacy || ctx.signal.aborted) return
        let patch
        try {
          patch = parse(form, defaultLAN)
        } catch (err) {
          if (err.message === 'carrier') {
            status.textContent =
              'PPPoE 底层接口填写有误：每行填一个已在上方选中的外网逻辑接口和对应的专用底层接口，最多 8 行，不能重复，也不能填 lo。'
            return
          }
          if (err.message === 'unselected_lan') {
            status.textContent = '附加网段所属的内网未参与采集，请先在上方“内网逻辑接口”中填写该名称。'
            return
          }
          status.textContent = '输入有误，请检查格式、是否有重复项，或是否超出数量上限。'
          return
        }
        fields.disabled = true
        status.textContent = '正在保存…'
        try {
          await saveExclusive(async () => {
            if (ctx.signal.aborted || !ctx.writable || ctx.privacy) return
            const latest = await ctx.config('traffic')
            if (Object.keys(patch).some((k) => JSON.stringify(latest[k]) !== JSON.stringify(initial[k]))) {
              status.textContent = '配置已在别处更新，请重新打开页面后再编辑。'
              return
            }
            if (ctx.signal.aborted || !ctx.writable || ctx.privacy) return
            const revision = (latest.revision ?? 0) + 1
            if (!Number.isSafeInteger(revision) || revision < 1) throw Error()
            const expected = ctx.revision?.('traffic', latest)
            const { next: result, warning } = await saveConfig(
              ctx,
              'traffic',
              { ...latest, ...patch, revision },
              expected
            )
            if (ctx.signal.aborted || !ctx.writable || ctx.privacy) return
            if (warning) {
              locked = true
              if (result) return load(result, warning)
              status.textContent = warning + '请重新打开页面。'
              return
            }
            for (const k of Object.keys(patch)) initial[k] = result[k]
            status.textContent =
              '配置已保存。规则生效后需连续两次有效采样才会有数据，稍后可在计量诊断页确认采样情况。'
          }, ctx.signal)
          await refresh()
        } catch (err) {
          status.textContent = [err?.code, err?.message].some(
            (v) => v === 'config_conflict' || v === 'config_changed'
          )
            ? '配置已在别处更新，请重新打开页面后再编辑。'
            : '保存失败，请检查配置、权限和服务状态。'
        } finally {
          fields.disabled = locked
        }
      }
    } catch {
      if (!ctx.signal.aborted) {
        config.innerHTML =
          '<p role="alert">配置读取失败，暂时无法编辑。</p><button type="button">重试</button>'
        config.querySelector('button').onclick = () => load()
      }
    }
  }
  return Promise.all([refresh(), load()])
}

const fields = [
  ['wans', '外网逻辑接口', 'wan wan6'],
  ['lans', '内网逻辑接口', 'lan guest'],
  ['excludeInterfaces', '排除网卡设备', 'eth2'],
  ['excludeCIDRs', '排除网段', '192.168.20.0/24']
]
function editor(c) {
  const carriers = Object.entries(c.pppoeCarriers || {})
    .map(([network, device]) => network + ' ' + device)
    .join('\n')
  const counters = Object.entries(c.counterLimits || {})
    .map(([name, v]) => name + ' ' + v.bits + ' ' + v.maxMbps)
    .join('\n')
  const local = Object.entries(c.localCIDRs || {})
    .flatMap(([n, ps]) => ps.map((p) => n + ' ' + p))
    .join('\n')
  return `<details><summary>计量范围</summary><form><fieldset><p>多项之间用空格分隔；外网和内网各最多填 8 个，留空则沿用启动设置。排除网段不会改变网卡原始流量计数。</p>
 ${fields.map(([k, label, hint]) => `<label>${label}<input name="${k}" placeholder="${hint}" maxlength="1600" value="${esc((c[k] || []).join(' '))}"></label>`).join('')}
 <div class="wf-diag-binding"><label>PPPoE 专用底层接口（可选）<textarea name="pppoeCarriers" aria-describedby="carrier-help" rows="2" maxlength="512" spellcheck="false" placeholder="wan eth0.2">${esc(carriers)}</textarea></label>
 <p id="carrier-help">每行填一个外网逻辑接口和它独占的底层接口，用空格隔开；外网名须已在上方填写，最多 8 行。只有确认该接口未被其他线路共用时才填写，不要填共享接口或 lo。</p>
 <p>切换统计来源后会重新起算，只影响之后的外网汇总，不会重算历史数据。如果绑定失效或底层接口被共用，受影响的在线线路会暂不计入汇总，也不会自动切回会话层。转发服务和网络探测仍使用三层接口。清空并保存即可恢复默认方式；回退旧版本前也请先清空并保存。</p></div>
 <label>附加本地网段（每行填一个内网逻辑接口和网段，空格隔开）<textarea name="local" rows="3" maxlength="3000" placeholder="guest 192.168.30.0/24">${esc(local)}</textarea></label>
 <label>已知网卡计数器（每行填网卡名、位宽、单向速率上限 Mbps）<textarea name="counters" rows="2" maxlength="1200" placeholder="eth0 32 1000">${esc(counters)}</textarea></label><p>仅在确认网卡计数器是 32 位或 64 位时填写。未填写时，正常增长按单向 1,000,000 Mbps 上限统计，遇到计数回退不会猜测是否溢出回绕；增量超限或可能多次回绕的时段会留空。</p>
 <label class="wf-diag-check"><input type="checkbox" name="lanTotal" ${c.lanTotal ? 'checked' : ''}>统计经过路由器的局域网互传</label>
 <p>只记录经过路由器转发的内网连接，发起方向记作下载、回复方向记作上传；不含端口转发（DNAT），同一网桥内直通的流量无法统计。</p>
 <button type="submit">保存范围</button></fieldset><output role="status"></output></form></details>`
}
function parse(form, defaultLAN) {
  const raw = new FormData(form)
  const c = {
    counterLimits: Object.create(null),
    localCIDRs: Object.create(null),
    lanTotal: raw.has('lanTotal')
  }
  const valid = /^[a-zA-Z0-9_]{1,32}$/
  const cidr = /^[a-fA-F0-9:.]+\/\d{1,3}$/
  const names = new Set()
  for (const [k] of fields) {
    const list = raw.get(k).split(/\s+/).filter(Boolean)
    const network = k === 'wans' || k === 'lans'
    const re = network ? valid : k === 'excludeInterfaces' ? /^[a-zA-Z0-9][a-zA-Z0-9_.:-]{0,14}$/ : cidr
    if (list.length > (network ? 8 : k === 'excludeInterfaces' ? 16 : 32) || list.some((n) => !re.test(n)))
      throw Error()
    if (network)
      for (const n of list) {
        if (names.has(n)) throw Error()
        names.add(n)
      }
    c[k] = list
  }
  const bindings = raw
    .get('pppoeCarriers')
    .split(/\n/)
    .filter((line) => line.trim())
  const carriers = Object.create(null)
  const used = new Set()
  if (bindings.length > 8) throw Error('carrier')
  for (const line of bindings) {
    const [network, device, ...rest] = line.trim().split(/\s+/)
    if (
      rest.length ||
      !c.wans.includes(network) ||
      !device ||
      !/^[a-zA-Z0-9][a-zA-Z0-9_.:-]{0,14}$/.test(device) ||
      device === 'lo' ||
      Object.hasOwn(carriers, network) ||
      used.has(device)
    )
      throw Error('carrier')
    carriers[network] = device
    used.add(device)
  }
  // Keep the key for conflict detection. JSON omits it when removing the last binding.
  c.pppoeCarriers = bindings.length ? carriers : undefined
  const counters = raw
    .get('counters')
    .split(/\n/)
    .filter((s) => s.trim())
  if (counters.length > 32) throw Error()
  for (const line of counters) {
    const [name, bits, rate, ...rest] = line.trim().split(/\s+/)
    if (
      rest.length ||
      !/^[a-zA-Z0-9][a-zA-Z0-9_.:-]{0,14}$/.test(name) ||
      c.counterLimits[name] ||
      !['32', '64'].includes(bits) ||
      !/^\d{1,7}$/.test(rate) ||
      Number(rate) < 1 ||
      Number(rate) > 1000000
    )
      throw Error()
    c.counterLimits[name] = { bits: Number(bits), maxMbps: Number(rate) }
  }
  const lines = raw
    .get('local')
    .trim()
    .split(/\n/)
    .filter((l) => l.trim())
  if (lines.length > 32) throw Error()
  for (const line of lines) {
    const [name, p, ...rest] = line.trim().split(/\s+/)
    if (rest.length || !valid.test(name) || !cidr.test(p)) throw Error()
    if (c.lans.length ? !c.lans.includes(name) : name !== defaultLAN) throw Error('unselected_lan')
    ;(c.localCIDRs[name] ??= []).push(p)
  }
  return c
}
const pageSize = 6
const signed = (n) => (n > 0 ? '+' : '') + measured(n)
function binCoverage(b) {
  const span = b.to - b.from
  return b.seconds === span
    ? '采样完整 ' + duration(span)
    : '部分采样 ' + b.seconds + ' 秒 / ' + span + ' 秒'
}
function period(b) {
  const start = stamp(b.from, 'display'),
    end = stamp(b.to, 'display')
  return start + ' – ' + (start.slice(0, 10) === end.slice(0, 10) ? end.slice(11) : end)
}
function trend(history, ctx) {
  let last = ctx.from
  const parts = { down: [], up: [] }
  let max = 0
  for (const b of history) {
    if (
      !Number.isSafeInteger(b.from) ||
      !Number.isSafeInteger(b.to) ||
      b.from < last ||
      b.to > ctx.to ||
      b.from >= b.to ||
      !Number.isSafeInteger(b.seconds) ||
      b.seconds < 0 ||
      b.seconds > b.to - b.from
    )
      throw Error()
    last = b.to
    if (!b.seconds) continue
    if (![b.down, b.up].every((v) => Number.isInteger(v) && Math.abs(v) <= 2 ** 63)) throw Error()
    max = Math.max(max, Math.abs(b.down), Math.abs(b.up))
  }
  const hasData = history.some((b) => b.seconds)
  if (!hasData)
    return '<p>所选时段内，外网、终端和路由器自身没有同时采到数据的重叠时段，请检查各自的采样覆盖情况。</p>'
  const step = 10 ** Math.floor(Math.log10(max || 1))
  const scale = Math.ceil((max || 1) / step) * step
  const x = (t) => (1000 * (t - ctx.from)) / (ctx.to - ctx.from)
  let gaps = ''
  last = ctx.from
  for (const b of history) {
    const start = x(b.from),
      end = x(b.to)
    if (!b.seconds || last < b.from)
      gaps +=
        '<rect x="' + x(last) + '" width="' + ((b.seconds ? start : end) - x(last)) + '" height="200" />'
    if (b.seconds) {
      for (const key of ['down', 'up']) {
        const y = 100 - (94 * b[key]) / scale
        // A short capped segment keeps a single covered bucket visible between gaps.
        const op = last === b.from && parts[key].length && parts[key].at(-1) !== '' ? 'L' : 'M'
        parts[key].push(op + (start + end) / 2 + ' ' + y + 'h0.01')
      }
    } else {
      parts.down.push('')
      parts.up.push('')
    }
    last = b.to
  }
  if (last < ctx.to) gaps += '<rect x="' + x(last) + '" width="' + (1000 - x(last)) + '" height="200" />'
  const time = (t) => stamp(t, ctx.to - ctx.from >= 86400 ? 'full' : 'hms')
  return `<div class="wf-diag-legend"><strong>下载差异</strong><strong>上传差异</strong></div>
 <div class="wf-diag-chart">
 <div class="wf-diag-axis" aria-hidden="true"><span>${signed(scale)}</span><span>0 B</span><span>${signed(-scale)}</span></div>
 <div class="wf-diag-plot" role="slider" tabindex="0" aria-label="外网差异逐段查看" aria-valuemin="1" aria-valuemax="${history.length}" data-keep="plot">
 <svg aria-hidden="true" viewBox="0 0 1000 200" preserveAspectRatio="none">
 <g fill="var(--track)">${gaps}</g>
 <path d="M0 6H1000M0 53H1000M0 147H1000M0 194H1000" stroke="var(--line)"/>
 <path d="M0 100H1000" stroke="var(--muted)" data-zero=""/>
 ${['down', 'up'].map((k) => `<path data-series="${k}" d="${parts[k].join(' ')}"/>`).join('')}
 </svg><div class="wf-diag-cursor"><i></i><i></i></div></div>
 <div class="wf-diag-times"><span>${time(ctx.from)}</span><span>${time(ctx.to)}</span></div></div>
 <div class="wf-diag-reading" data-scale="${scale}"></div>
 <small>移动鼠标、滑动或按方向键可查看各时段数值，按 Home / End 跳到首尾。灰色空白表示缺少重叠采样，未采满的时段只计实测流量。</small>
 <div class="wf-diag-pages"><button type="button" data-keep="prev">上一页</button><span role="status"></span><button type="button" data-keep="next">下一页</button></div>
 <div class="wf-diag-list"></div>`
}

function bindTrend(view, { history }, ctx, state) {
  const plot = view.querySelector('.wf-diag-plot')
  if (!plot) return
  const reading = view.querySelector('.wf-diag-reading'),
    cursor = plot.querySelector('.wf-diag-cursor')
  const count = history.length
  const select = (index) => {
    state.index = Math.min(count - 1, Math.max(0, index))
    const b = history[state.index]
    const label = period(b)
    const info = b.seconds
      ? '下载 ' + signed(b.down) + '，上传 ' + signed(b.up) + '，' + binCoverage(b)
      : '无重叠采样'
    plot.setAttribute('aria-valuenow', state.index + 1)
    plot.setAttribute('aria-valuetext', label + '，' + info)
    cursor.style.left = (100 * ((b.from + b.to) / 2 - ctx.from)) / (ctx.to - ctx.from) + '%'
    ;['down', 'up'].forEach((k, i) => {
      const dot = cursor.children[i]
      dot.hidden = !b.seconds
      if (b.seconds) dot.style.top = 50 - (47 * b[k]) / Number(reading.dataset.scale) + '%'
    })
    reading.innerHTML = `<small>${label}</small>${b.seconds ? `<strong>↓ ${signed(b.down)}</strong> <strong>↑ ${signed(b.up)}</strong><small>${binCoverage(b)}</small>` : '无重叠采样'}`
  }
  const pointer = (e) => {
    const rect = plot.getBoundingClientRect()
    const time = ctx.from + ((e.clientX - rect.left) / rect.width) * (ctx.to - ctx.from)
    const i = history.findIndex((b) => b.to > time)
    select(i < 0 ? count - 1 : i)
  }
  plot.onpointerdown = pointer
  plot.onpointermove = (e) => {
    if (e.pointerType === 'mouse' || e.buttons) pointer(e)
  }
  plot.onkeydown = (e) => {
    const jump = {
      ArrowLeft: state.index - 1,
      ArrowDown: state.index - 1,
      ArrowRight: state.index + 1,
      ArrowUp: state.index + 1,
      Home: 0,
      End: count - 1,
      PageUp: state.index + pageSize,
      PageDown: state.index - pageSize
    }
    if (!Object.hasOwn(jump, e.key)) return
    e.preventDefault()
    select(jump[e.key])
  }
  const pages = view.querySelector('.wf-diag-pages'),
    list = view.querySelector('.wf-diag-list')
  const show = (page) => {
    const total = Math.ceil(count / pageSize)
    state.page = Math.max(0, Math.min(page, total - 1))
    pages.querySelector('span').textContent = state.page + 1 + ' / ' + total + ' 页'
    pages.firstElementChild.disabled = !state.page
    pages.lastElementChild.disabled = state.page === total - 1
    const end = count - state.page * pageSize
    list.innerHTML = history
      .slice(Math.max(0, end - pageSize), end)
      .reverse()
      .map(
        (b, i) =>
          `<button type="button" data-bin="${end - 1 - i}" data-keep="bin${i}"><span>${period(b)}</span>${b.seconds ? `<strong>↓ ${signed(b.down)}</strong><strong>↑ ${signed(b.up)}</strong><small>${binCoverage(b)}</small>` : '<small>无重叠采样</small>'}</button>`
      )
      .join('')
  }
  pages.firstElementChild.onclick = () => show(state.page - 1)
  pages.lastElementChild.onclick = () => show(state.page + 1)
  list.onclick = (e) => {
    const row = e.target.closest('[data-bin]')
    if (row) {
      select(Number(row.dataset.bin))
      plot.focus()
    }
  }
  select(state.index ?? count - 1)
  show(state.page ?? 0)
}

function differences(diff, common, ctx) {
  if (!diff?.seconds) return '<p>缺少重叠采样时段，暂时无法计算差异量和差异率。</p>'
  const valid = common?.seconds === diff.seconds
  const down = valid ? common.down : null
  const up = valid ? common.up : null
  const bytes = (n) => Number.isInteger(n) && n >= 0
  const rate = (value, base) => {
    if (!bytes(base) || !base) return '未知'
    const percent = (Math.abs(value) * 100) / base
    const sign = value < 0 ? '−' : value > 0 ? '+' : ''
    if (percent > 0 && percent < 0.1) return value < 0 ? '&gt;−0.1%' : '&lt;+0.1%'
    return sign + percent.toFixed(1) + '%'
  }
  const rows = [
    ['下载', diff.down, down],
    ['上传', diff.up, up],
    ['合计', diff.down + diff.up, bytes(down) && bytes(up) ? down + up : null]
  ]
  return `<p>有效重叠采样 ${coverage(diff.seconds, ctx)}。差异率以这段时间内的外网流量为基准，合计按上下行总流量计算。</p>
  <div class="wf-diag-grid wf-diag-diff">${rows.map(([label, value, base]) => `<article data-difference><span>${label}</span><strong>${signed(value)}</strong><small>${rate(value, base)}</small></article>`).join('')}</div>
  ${!bytes(down) || !bytes(up) || !down || !up ? '<small>当重叠时段内的外网流量缺失、采样时长不一致或流量为 0 时，对应差异率显示为未知。</small>' : ''}`
}

function pppoeComparison(paths, wans, stale, ctx) {
  if (!Array.isArray(paths) || !paths.length) return { html: '', hasReadings: false }
  if (paths.length > 8) throw Error()
  const sources = new Map([
    ['logical', '会话接口'],
    ['carrier', '底层接口'],
    ['unavailable', '不可用']
  ])
  const valid = (m) =>
    Number.isSafeInteger(m?.seconds) &&
    m.seconds > 0 &&
    m.seconds <= ctx.to - ctx.from &&
    [m.down, m.up].every((n) => Number.isInteger(n) && n >= 0)
  let hasReadings = false
  const rows = paths
    .map(({ name, logical, carrier, source, session, underlay }, i) => {
      const index = wans.findIndex((w) => w.name === name)
      const title = ctx.privacy ? (index < 0 ? '线路 ' + (i + 1) : '外网 ' + (index + 1)) : esc(name)
      const selected = stale ? '未知' : (sources.get(source) ?? '未知')
      const paired = valid(session) && valid(underlay) && session.seconds === underlay.seconds
      if (paired) hasReadings = true
      const layer = (label, device, meter) => {
        const suffix = ctx.privacy || !device ? '' : ' · ' + esc(device)
        const value = paired ? '↓ ' + measured(meter.down) + '　↑ ' + measured(meter.up) : '未知'
        return `<div><span>${label}${suffix}</span><strong>${value}</strong></div>`
      }
      return `<article data-pppoe><header><h4>${title}</h4><span>当前统计来源 · ${selected}</span></header>
    ${layer('会话接口', logical, session)}${layer('底层接口', carrier, underlay)}
    <small>${paired ? '同时采样 ' + coverage(session.seconds, ctx) : '缺少同时采样或读数不完整。若底层接口属于网桥且无法确认流量方向，两层读数不能直接对比。'}</small></article>`
    })
    .join('')
  const html = `<section><h3>PPPoE 双层对照</h3>
    <p>按当前的接口对应关系查询所选时段，只对比两层都有读数的时间。如果其间改过网络拓扑或重新拨号，历史数据可能对应旧会话。</p>
    <div class="wf-diag-grid">${rows}</div>
    <p>每条外网只会选其中一层计入总流量，两层数据不能相加。底层接口可能被多条线路共用，也会多算一层封装开销；开启流量卸载同样会影响读数，因此两层的差值不能直接证明触发了卸载或代理。</p></section>`
  return { html, hasReadings }
}

function issueText(issue, privacy) {
  if (privacy && issue.code === 'pppoe_gap')
    return ['PPPoE 两层读数差异较大', '可能是封装开销、底层接口共用或流量卸载所致，请检查相关设置。']
  if (privacy && issue.code === 'pppoe_conflict')
    return [
      'PPPoE 统计来源冲突',
      '受影响的在线外网暂不计入汇总，不会自动切换统计层，请核对 PPPoE 底层接口设置。'
    ]
  return [issue.message, issue.advice]
}

const combined = (meter) => meter.down + meter.up
function validPair(meter, signed = false) {
  return [meter?.down, meter?.up].every((n) => Number.isSafeInteger(n) && (signed || n >= 0))
}

function sharedReadings(r, ctx) {
  return (
    Number.isSafeInteger(r?.seconds) &&
    r.seconds > 0 &&
    r.seconds <= ctx.to - ctx.from &&
    [r.rawWAN, r.rawDevices, r.router, r.reference, r.clients, r.local].every((m) => validPair(m)) &&
    validPair(r.rawDifference, true) &&
    validPair(r.difference, true)
  )
}

function reconcile(r, ctx) {
  if (!sharedReadings(r, ctx)) return ''
  function result(label, difference, basis) {
    const delta = combined(difference)
    const base = combined(basis)
    const percent = base ? (Math.abs(delta) * 100) / base : null
    const sign = delta < 0 ? '−' : delta > 0 ? '+' : ''
    const value = !base
      ? '未知'
      : percent > 0 && percent < 0.005
        ? delta < 0
          ? '&gt;−0.01%'
          : '&lt;+0.01%'
        : sign + percent.toFixed(2) + '%'
    return `<div><span>${label}</span><strong>${value}</strong><span>${signed(delta)}</span></div>`
  }
  const rows = [
    ['原始外网', r.rawWAN],
    ['原始终端', r.rawDevices],
    ['路由器自身', r.router],
    ['原始差额', r.rawDifference, true],
    ['PPPoE 会话 IP', r.reference],
    ['终端 IP', r.clients],
    ['本机承接的终端段', r.local],
    ['IP 层差额', r.difference, true]
  ]
  return `<section data-reconciliation><h3>同期外网差异</h3>
  <small>共同采样 ${coverage(r.seconds, ctx)}${r.seconds < ctx.to - ctx.from ? ' · 仅比较已采样部分' : ''}</small>
  <div class="wf-diag-rates">${result('原始差异率', r.rawDifference, r.rawWAN)}${result('IP 层差异率', r.difference, r.reference)}</div>
  <p>本机承接的终端段 <strong>${measured(combined(r.local))}</strong>，可能包括透明代理、DNS 重定向或旧中继，无法据此识别具体程序。</p>
  <details><summary data-keep="breakdown">查看同期组成与算法</summary>
  <table><thead><tr><th scope="col">计量项</th><th scope="col">下载</th><th scope="col">上传</th></tr></thead>
  <tbody>${rows
    .map(([name, m, isDelta]) => {
      const fmt = isDelta ? signed : measured
      return `<tr><th scope="row">${name}</th><td>${fmt(m.down)}</td><td>${fmt(m.up)}</td></tr>`
    })
    .join('')}</tbody></table>
  <p>原始差额 = 原始外网 − 原始终端 − 路由器自身。IP 层差额 = PPPoE 会话 IP − 终端 IP + 本机承接的终端段 − 路由器自身。本机主动访问及代理上游仍计入路由器自身。</p>
  <p>两项差异率均用上下行差额之和除以对应的外网总量，分母为零时未知。保留实测残差，不改变原有流量和账单。下方原始统计的覆盖时段可能更长。</p></details></section>`
}

function historyView(view, { history, reconciliation: r }, ctx, state) {
  const host = view.querySelector('[data-trend]')
  const title = view.querySelector('[data-trend-title]')
  const ip = r?.history
  const aligned =
    sharedReadings(r, ctx) &&
    Array.isArray(ip) &&
    ip.length === history.length &&
    ip.every(
      (b, i) =>
        b?.from === history[i].from &&
        b.to === history[i].to &&
        Number.isSafeInteger(b.seconds) &&
        b.seconds >= 0 &&
        b.seconds <= b.to - b.from &&
        (!b.seconds || validPair(b, true))
    ) &&
    ip.reduce((sum, b) => sum + b.seconds, 0) === r.seconds
  const draw = () => {
    const useIP = aligned && state.ip
    title.textContent = useIP ? '差额历史 · IP 层口径' : '差额历史 · 原始口径'
    const buckets = useIP ? ip : history
    host.innerHTML = trend(buckets, ctx)
    if (useIP) host.querySelector('[role=slider]').setAttribute('aria-label', 'IP 层差额逐段查看')
    bindTrend(host, { history: buckets }, ctx, state)
  }
  if (aligned) {
    host.insertAdjacentHTML(
      'beforebegin',
      '<label class="wf-diag-mode">切换原始与 IP 层口径<select data-keep="history"><option value="raw">原始差额</option><option value="ip">IP 层差额</option></select></label>'
    )
    const select = view.querySelector('[data-keep=history]')
    select.value = state.ip ? 'ip' : 'raw'
    select.onchange = () => {
      state.ip = select.value === 'ip'
      draw()
    }
  } else state.ip = false
  draw()
}

function report(
  { telemetry: t, pppoe, reconciliation, issues, meters, history, difference, commonWAN, hardwareOffload },
  ctx
) {
  if (!Array.isArray(issues) || !Array.isArray(history) || history.length > 96 || !meters || !t)
    throw Error()
  const stale = issues.some((i) => i.code === 'stale')
  const unknown = issues.some((i) => i.code === 'offload_unknown')
  const setting = (value) => {
    if (stale || typeof value !== 'boolean') return '未知'
    return value ? '已开启' : unknown ? '未知' : '已关闭'
  }
  const links = (t.wans || [])
    .map(
      (w, i) =>
        `<li>${ctx.privacy ? '外网 ' + (i + 1) : esc(w.name) + ' · ' + esc(w.device)}　${stale || !w.known ? '未知' : w.up ? '已连接' : '未连接'}</li>`
    )
    .join('')
  const comparison = pppoeComparison(pppoe, t.wans || [], stale, ctx)
  const hasData = Object.keys(labels).some((k) => meters[k]?.seconds > 0)
  const summary = reconcile(reconciliation, ctx)
  const empty = comparison.hasReadings || summary ? '所选时段暂无汇总流量数据' : '所选时段暂无流量数据'
  const address =
    stale || !t.wans?.length
      ? '状态未知'
      : t.wans.some((w) => w.known && w.up && w.ipv6) || t.ipv6 === true
        ? '已检测到'
        : t.wans.every((w) => w.known) && t.ipv6 === false
          ? '暂未检测到'
          : '状态未知'
  const rows = Object.entries(labels)
    .filter(([k]) => meters[k]?.seconds || !['lan', 'ipv4'].includes(k))
    .map(([k, label]) => {
      const m = meters[k]
      const content = m?.seconds
        ? `<div>↓ ${measured(m.down)}　↑ ${measured(m.up)}</div><small>合计 ${measured(m.down + m.up)} · ${coverage(m.seconds, ctx)}</small>`
        : `<div>未知</div><small>${k === 'unattributed' ? '仅在有直接记录时显示，不能用外网差值估算。' : '所选时段无采样'}</small>`
      return `<article data-meter="${k}"><strong>${label}</strong>${content}</article>`
    })
    .join('')
  return `${summary}<section><h3>当前采集状态</h3><ul>${links || '<li>暂未检测到外网接口</li>'}</ul>
 <p>当前所选外网的 IPv6 地址${address}。下方 IPv6 终端数据仅反映所选时段的统计，地址和流量都不能替代主动连通性测试。</p>
 <p>内网 ${ctx.privacy ? (t.lans || []).length + ' 个' : (t.lans || []).map(esc).join('、') || '未获取'} · 终端规则${stale ? '未知' : t.rules ? '已加载' : '未就绪'} · 软件卸载配置${setting(t.softwareOffload)} · 硬件卸载配置${setting(hardwareOffload)}。这里仅反映配置开关，无法确认实际加速是否生效。</p>
 ${
   issues
     .map((i) => issueText(i, ctx.privacy))
     .map(
       ([message, advice]) =>
         `<div class="wf-diag-note"><strong>${esc(message)}</strong><div>${esc(advice)}</div></div>`
     )
     .join('') || '<p>当前没有发现采集异常。</p>'
 }</section>
 ${comparison.html}
 <section><h3>流量与覆盖</h3>${hasData ? '' : `<p>${empty}，可调整时间范围或检查上方采集状态。</p>`}<div class="wf-diag-grid">${rows}</div></section>
 <section><h3>外网差异 · 原始口径</h3><p>计算方式为“外网 − 终端 − 路由器自身”，只比较三方都有采样的重叠时段；零轴上方表示外网更大，下方表示外网更小。</p>
 <p>如果路由器上运行了代理，路由器自身的出入站（input/output）会包含代理对外连接，终端侧也会统计客户端到代理的连接，同一份流量被计入两处时差值就会为负。因此不要把终端和路由器自身流量简单相加当作外网总量；规则中的 DIRECT 只表示代理选择了直连出口，不代表客户端绕过了代理。</p>
 ${differences(difference, commonWAN, ctx)}
 ${summary ? '' : '<small>没有可用的同期 IP 层读数。旧记录不补算。</small>'}
 <details data-explain><summary data-keep="explain">为什么会有差异？</summary><p>部分内核统计出口流量时，每个数据包会多算 14 字节的以太网帧头；隧道封装、代理转发等也会带来偏差，所以这个差值不能直接当作未归属流量。</p></details></section>
 <section><h3 data-trend-title data-keep="history-title" tabindex="-1"></h3><div data-trend></div></section>`
}
export async function mount(root, ctx) {
  root.innerHTML =
    '<div class="wf-diag"><div class="wf-diag-head"><h2>计量诊断</h2><button type="button" data-services>查看转发服务</button></div><div data-live>正在读取…</div><section data-editor></section></div>'
  root.querySelector('[data-services]').onclick = () => ctx.go('services')
  const state = {}
  await connect(root, ctx, 'traffic.diagnostics', report, editor, parse, (view, data, context) =>
    historyView(view, data, context, state)
  )
}
