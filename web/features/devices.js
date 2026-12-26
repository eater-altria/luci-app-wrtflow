import { esc, format, duration, stamp, deviceIcon, icon } from '../lib.js'
const states = { online: '在线', unknown: '待确认', offline: '离线' }
const kinds = {
  smartphone: '手机',
  tablet: '平板',
  monitor: '电脑',
  laptop: '笔记本',
  router: '路由器',
  tv: '电视',
  server: '服务器',
  cctv: '摄像头',
  speaker: '音箱',
  box: '其他',
  watch: '手表',
  printer: '打印机',
  lightbulb: '照明',
  'gamepad-2': '游戏机'
}
const opts = (map, v) =>
  Object.entries(map)
    .map(([k, n]) => `<option value="${esc(k)}" ${k === v ? 'selected' : ''}>${esc(n)}</option>`)
    .join('')
const keyOK = (k) => /^d:([0-9a-f]{2}:){5}[0-9a-f]{2}$/.test(k)
const valid = (d) =>
  d &&
  keyOK(d.key) &&
  Array.isArray(d.members) &&
  d.members.every(keyOK) &&
  Object.hasOwn(states, d.state) &&
  d.profile &&
  typeof d.name === 'string'
const when = (t) => (Number.isFinite(t) && t > 0 ? stamp(t, 'display') : '—')
const type = (d) => d.profile.kind || deviceIcon({ name: d.name, role: 'device' })
const glyph = (d, privacy) =>
  privacy
    ? icon('box')
    : icon(
        Object.hasOwn(kinds, d.profile.icon)
          ? d.profile.icon
          : Object.hasOwn(kinds, type(d))
            ? type(d)
            : 'box'
      )
const line = (title, value, detail) =>
  `<div class="dv-line"><span>${esc(title)}</span><strong>${esc(value)}</strong>${detail ? `<small>${esc(detail)}</small>` : ''}</div>`
const section = (title, rows, empty = '暂无记录') =>
  `<details data-section="${esc(title)}"><summary>${esc(title)}</summary>${rows || `<p>${empty}</p>`}</details>`
const textFields = {
  name: ['名称', 64],
  group: ['分组', 32],
  tags: ['标签', 24],
  note: ['备注', 160]
}
const encoder = new TextEncoder()
function profileError(profile) {
  for (const [key, [label, limit]] of Object.entries(textFields)) {
    if (!Object.hasOwn(profile, key)) continue
    const values = key === 'tags' ? profile.tags : [profile[key]]
    if (key === 'tags') {
      if (values.length > 8) return [key, '标签最多 8 个']
      if (new Set(values).size !== values.length) return [key, '标签不能重复']
    }
    for (const v of values) {
      if (encoder.encode(v).length > limit)
        return [key, (key === 'tags' ? '单个' : '') + label + '最多 ' + limit + ' 字节（UTF-8）']
      if (v === '*' || /[\p{Cc}\p{Cf}]/u.test(v)) return [key, label + '包含不支持的字符']
    }
  }
}
const formatTags = (items = []) => (items || []).map((t) => t.replace(/[\\,，]/g, '\\$&')).join(', ')
function tags(value) {
  const result = []
  let tag = ''
  for (let i = 0; i < value.length; i++) {
    const ch = value[i]
    if (ch === '\\' && /[\\,，]/.test(value[i + 1])) tag += value[++i]
    else if (ch === ',' || ch === '，') {
      if (tag.trim()) result.push(tag.trim())
      tag = ''
    } else tag += ch
  }
  if (tag.trim()) result.push(tag.trim())
  return result
}
function editor(d) {
  const p = d.profile
  return `<details><summary>编辑设备</summary><form>
${Object.entries(textFields)
  .map(
    ([k, [n]]) =>
      `<label>${k === 'tags' ? '标签（逗号分隔，含逗号写 \\,）' : n}<input name="${k}" value="${esc(k === 'tags' ? formatTags(p.tags) : p[k])}"></label>`
  )
  .join('')}
<label>类型<select name="kind">${opts({ '': '自动', ...kinds }, p.kind)}</select></label>
<label>图标<select name="icon">${opts({ '': '随类型', ...kinds }, p.icon)}</select></label>
<label><input type="checkbox" name="pinned" ${p.pinned ? 'checked' : ''}>收藏置顶</label>
<label><input type="checkbox" name="archived" ${p.archived ? 'checked' : ''}>归档</label>
<button>保存修改</button></form><div class="dv-conflict" hidden><p role="alert"></p><div class="dv-controls"><button data-overwrite>覆盖冲突并保存</button><button data-discard>放弃草稿并刷新</button></div></div></details>`
}
function curve(series, bits) {
  if (
    !Array.isArray(series) ||
    series.length > 96 ||
    series.some((n) => n !== null && (!Number.isFinite(n) || n < 0))
  )
    throw Error()
  if (!series.some(Number.isFinite)) return '<p>所选时段暂无合并速率数据</p>'
  const max = Math.max(1, ...series.filter(Number.isFinite))
  return `<figure><figcaption>合并速率 · 拖动或按方向键查看各时段</figcaption>
  <div class="dv-bars" aria-hidden="true">${series.map((n) => (n !== null ? `<i title="${format(n, true, bits)}" style="height:${Math.max(1, (n / max) * 100)}%"></i>` : '<span></span>')).join('')}</div>
  <input type="range" min="0" max="${series.length - 1}" value="0" aria-label="合并速率采样区间">
  <output aria-live="off"></output></figure>`
}

function bindCurve(content, series, from, to, bits, previous, focused) {
  const slider = content.querySelector('figure input')
  if (!slider) return
  const bars = content.querySelector('.dv-bars')
  const output = content.querySelector('figure output')
  const step = Math.ceil((to - from) / 96)
  const timed =
    Number.isSafeInteger(from) &&
    Number.isSafeInteger(to) &&
    to > from &&
    Math.ceil((to - from) / step) === series.length
  if (previous) slider.value = previous.value
  slider.oninput = () => {
    const i = slider.valueAsNumber
    const start = from + i * step
    const left = when(start),
      right = when(Math.min(to, start + step))
    const period = timed
      ? left + ' 至 ' + (left.slice(0, 10) === right.slice(0, 10) ? right.slice(11) : right)
      : '时段未知'
    const rate = series[i] === null ? '无采样' : format(series[i], true, bits)
    const label = period + ' · ' + rate
    output.textContent = label
    slider.setAttribute('aria-valuetext', `第 ${i + 1} 段，共 ${series.length} 段，${label}`)
    bars.querySelector('.dv-selected')?.classList.remove('dv-selected')
    bars.children[i].classList.add('dv-selected')
  }
  bars.onclick = (event) => {
    const rect = bars.getBoundingClientRect()
    if (!rect.width) return
    slider.value = String(Math.floor(((event.clientX - rect.left) * series.length) / rect.width))
    slider.oninput()
    slider.focus({ preventScroll: true })
  }
  slider.oninput()
  if (focused) slider.focus({ preventScroll: true })
}
function connectionRows({ connections, connectionCount, connectionsTruncated, connectionsIncomplete }) {
  if (!Array.isArray(connections)) return ''
  const rows = connections.slice(0, 12)
  const known = Number.isSafeInteger(connectionCount) && connectionCount >= rows.length
  const notes = []
  if (connectionsIncomplete) notes.push('记录不完整')
  if (connectionsTruncated || connections.length > rows.length || (known && connectionCount > rows.length))
    notes.push('仅显示 ' + rows.length + ' 条')
  return (
    line('双向连接', known ? connectionCount + ' 条' : '总数未知', notes.join(' · ')) +
    rows.map((x) => line('目标', x)).join('')
  )
}
function stats(data, ctx) {
  const { device: d, periods: p, series } = data
  const s = p.selected
  const pct = (n) => (Number.isFinite(n) ? n.toFixed(1) + '%' : '—')
  const rate = (n) => format(n, true, ctx.bits)
  const peak = (label, point) =>
    point?.at > 0 && Number.isFinite(point.rate)
      ? line(
          label,
          rate(point.rate),
          when(point.at) + (point.seconds ? ' · 帧长 ' + duration(point.seconds) : '')
        )
      : ''
  const measured = d.members.length === 1
  const peaks = [
    ['下载', s.measuredDown, s.frameDown],
    ['上传', s.measuredUp, s.frameUp]
  ]
    .map(([name, sample, frame]) =>
      measured && sample?.at ? peak(name + '实测峰值', sample) : peak(name + '最高帧均速', frame)
    )
    .join('')
  return `<div class="dv-heading"><h3>${glyph(d, ctx.privacy)} ${esc(ctx.privacy ? '设备详情' : d.name)} · ${states[d.state]}</h3>
<small>${d.members.length > 1 ? '合并流量' : '流量'} · 下载 / 上传</small></div>
<div class="dv-kpis dv-traffic">${Object.entries({
    current: '当前',
    selected: '所选时段',
    today: '今天',
    week: '本周',
    month: '本月',
    history: '保留期'
  })
    .map(([k, n]) => {
      const v = p[k]
      return line(
        n,
        v?.seconds > 0 &&
          [v.down, v.up].every((x) => Number.isFinite(x) && x >= 0) &&
          (k !== 'current' || (Number.isFinite(v.rateSeconds) && v.rateSeconds > 0))
          ? [v.down, v.up].map((x) => (k === 'current' ? rate(x / v.rateSeconds) : format(x))).join(' / ')
          : '—'
      )
    })
    .join('')}
</div>
${d.members.length > 1 ? curve(series, ctx.bits) : ''}
<div class="dv-kpis dv-wide">${peaks + line('双向最高帧均速', s.seconds ? rate(s.peak || 0) : '—', s.peakAt ? '始于\n' + when(s.peakAt) : '') + line('终端占比 · 排名', pct(s.sharePct) + ' · ' + (s.rank || '—'))}</div>
<div class="dv-heading"><h3>在线概况</h3><small>在线率（不含待确认） ${d.known ? pct((100 * d.online) / d.known) : '—'}</small></div>
<div class="dv-kpis">${line('首次发现', when(d.first)) + line('最后发现', when(d.last)) + line('最后在线', when(d.lastOnline)) + line('连续在线', duration(d.continuous)) + line('累计在线', duration(d.online))}</div>
${ctx.privacy ? '' : section('档案资料', line('设备地址', d.members.map((k) => k.slice(2)).join(' / ')) + line('类型 · 厂商', (kinds[type(d)] || '其他') + ' · ' + (d.vendor || '未识别')) + line('分组 · 标签', [d.group, ...(d.profile.tags || [])].filter(Boolean).join(' · ') || '—') + line('备注', d.profile.note || '—'))}
${section(
  '在线时间线',
  [...(d.timeline || [])]
    .reverse()
    .map((x) => line(when(x.at), states[x.state]))
    .join('')
)}
${
  ctx.privacy
    ? ''
    : section(
        'IP 历史',
        [...(d.addresses || [])]
          .sort((a, b) => b.at - a.at)
          .map((x) =>
            line(
              x.since > 0 && x.since < x.at ? when(x.since) + ' 至 ' + when(x.at) : when(x.at),
              x.ip + ' · ' + x.key.slice(2)
            )
          )
          .join('')
      ) + section('当前连接', connectionRows(data), '连接跟踪暂不可用')
}
`
}
function serviceRows(services, evidence) {
  if (!Array.isArray(services)) return '<p>服务统计暂不可用</p>'
  if (!services.length) return ''
  const rows = []
  for (const s of services) {
    if (
      typeof s?.key !== 'string' ||
      !s.key.startsWith('s:') ||
      typeof s.ip !== 'string' ||
      !s.key.endsWith(':' + s.ip) ||
      !Number.isSafeInteger(evidence?.[s.key])
    )
      continue
    const usage = (seconds, down, up) =>
      Number.isFinite(seconds) &&
      seconds > 0 &&
      Number.isFinite(down) &&
      Number.isFinite(up) &&
      down >= 0 &&
      up >= 0
        ? format(down + up) + '（统计 ' + duration(seconds) + '）'
        : '无数据'
    const title = [s.name || s.ip, s.proto, s.port].join(' · ')
    rows.push(
      line(title, 'IP 记录于 ' + when(evidence[s.key])) +
        line('WAN', usage(s.seconds, s.down, s.up)) +
        line('回流', usage(s.hairpinSeconds, s.hairpinDown, s.hairpinUp))
    )
  }
  return rows.length
    ? '<p>按 IP 地址记录匹配。下方为该服务的全部流量，不一定完全属于这台设备。</p>' + rows.join('')
    : '<p>所选时段内没有唯一的 IP 归属记录，暂无法确认哪些服务属于这台设备。</p>'
}

function alertRows(results, keys, group) {
  const seen = new Set(),
    alerts = []
  let partial = false
  for (const [i, result] of results.entries()) {
    const entries = result.value?.alerts
    if (!Array.isArray(entries)) {
      partial = true
      continue
    }
    for (const x of entries) {
      if (x?.key !== keys[i] || !Number.isSafeInteger(x.at) || typeof x.message !== 'string') continue
      const id = JSON.stringify([x.key, x.at, x.id || x.message, x.kind])
      if (seen.has(id)) continue
      seen.add(id)
      alerts.push(x)
    }
  }
  return (
    alerts
      .sort((a, b) => b.at - a.at)
      .slice(0, 50)
      .map((x) =>
        line(
          (x.key === group ? '当前分组 ' + group.slice(2) : '设备 ' + x.key.slice(2)) + ' · ' + when(x.at),
          x.message
        )
      )
      .join('') + (partial ? '<p>部分告警加载失败</p>' : '')
  )
}

export function mount(root, ctx) {
  const detail = keyOK(ctx.target)
  let writable,
    privacy,
    openKeys = []
  root.innerHTML = `<section class="dv-panel"><div role="status">正在加载设备…</div><div class="dv-warning" role="alert" hidden></div><div class="dv-tools"></div><div class="dv-content"></div><div class="dv-related"></div><div class="dv-edit"></div></section>`
  const find = (s) => root.querySelector(s),
    tools = find('.dv-tools'),
    content = find('.dv-content'),
    related = find('.dv-related'),
    edit = find('.dv-edit'),
    status = find('[role=status]')
  let rows = [],
    selected = new Map(),
    generation = 0,
    closed = false,
    busy = false,
    primary,
    membership,
    latest,
    detached = false,
    conflicts = []
  const pageSize = 6
  let expanded = false,
    page = 0
  const baseline = new Map()
  // While awaiting the acknowledgement the server may already expose the
  // submitted profile. Do not rebase this editor on an intermediate poll.
  let pendingEditor
  // A rejected write protects subsequent input. A missing receipt also
  // protects the submitted values until we can identify a new revision.
  const protectedFields = new Map()
  const propOf = (field) => (field.type === 'checkbox' ? 'checked' : 'value')
  const dirty = (field) =>
    protectedFields.has(field.name) ||
    (baseline.has(field.name) && field[propOf(field)] !== baseline.get(field.name))
  function syncEditor(d) {
    if (pendingEditor) return
    latest = d
    const members = JSON.stringify(d.members)
    const changed = primary !== d.key || membership !== members
    detached = changed && [...edit.querySelectorAll('[name]')].some(dirty)
    if (changed && !detached) {
      const wasOpen = edit.querySelector('details')?.open
      primary = d.key
      membership = members
      edit.innerHTML = editor(d)
      if (wasOpen) edit.querySelector('details').open = true
      baseline.clear()
      protectedFields.clear()
    }
    conflicts = []
    if (!detached)
      for (const field of edit.querySelectorAll('[name]')) {
        const k = field.name,
          prop = propOf(field)
        const remote =
          k === 'tags' ? formatTags(d.profile.tags) : (d.profile[k] ?? (prop === 'checked' ? false : ''))
        const attempt = protectedFields.get(k)
        if (attempt) {
          if (!d.revision || d.revision === attempt.revision) continue
          if (remote === attempt.saved) baseline.set(k, remote)
          if (remote === baseline.get(k) || remote === field[prop]) protectedFields.delete(k)
        }
        if (!dirty(field) || field[prop] === remote) {
          if (field[prop] !== remote) field[prop] = remote
          baseline.set(k, remote)
        } else if (baseline.get(k) !== remote) {
          const name =
            textFields[k]?.[0] || { kind: '类型', icon: '图标', pinned: '收藏', archived: '归档' }[k]
          conflicts.push(
            name +
              '（最新：' +
              (typeof remote === 'boolean' ? (remote ? '是' : '否') : remote || '空') +
              '）'
          )
        }
      }
    const warning = edit.querySelector('.dv-conflict')
    warning.hidden = !detached && !conflicts.length
    edit.querySelector('form button').disabled = !warning.hidden
    warning.querySelector('[data-overwrite]').hidden = detached
    const message = detached
      ? '设备的归属或成员已变动，不能提交到当前设备。已保留原设备 ' + primary.slice(2) + ' 的草稿，如需编辑请先放弃草稿。'
      : conflicts.length
        ? '以下字段已在别处被修改，与你的草稿冲突：' + conflicts.join('、')
        : ''
    const alert = warning.querySelector('p')
    if (alert.textContent !== message) alert.textContent = message
  }
  function warn(message) {
    const node = find('.dv-warning')
    node.textContent = message
    node.hidden = !message
  }
  function selectionChanged() {
    return [...selected].some(
      ([key, revision]) => !rows.some((d) => d.key === key && d.revision === revision)
    )
  }
  function showSelection() {
    const changed = selectionChanged()
    find('output').textContent = '已选 ' + selected.size + (changed ? '，所选设备已有变化，请清空后重新选择' : '')
    find('[data-apply]').disabled = changed
  }
  const dead = () => closed || ctx.signal?.aborted
  const canWrite = () => !!ctx.writable && !ctx.privacy && !dead()
  function draw() {
    const q = find('[name=query]').value.trim().toLowerCase(),
      filter = find('[name=filter]').value,
      sort = find('[name=sort]').value
    const shown = rows.filter(
      (d) =>
        (filter === 'archived'
          ? d.archived
          : !d.archived &&
            (filter === 'all' ||
              filter === d.state ||
              (filter === 'fresh' && d.fresh) ||
              (filter === 'pinned' && d.profile.pinned))) &&
        (ctx.privacy ||
          [
            d.name,
            d.vendor,
            d.group,
            kinds[type(d)],
            d.profile.note,
            ...d.members,
            ...(d.profile.tags || []),
            ...(d.addresses || []).map((a) => a.ip)
          ]
            .join(' ')
            .toLowerCase()
            .includes(q))
    )
    shown.sort(
      (a, b) =>
        Number(!!b.profile.pinned) - Number(!!a.profile.pinned) ||
        (sort === 'name' ? a.name.localeCompare(b.name) : b[sort] - a[sort])
    )
    const focus = content.contains(document.activeElement) ? document.activeElement.dataset : null
    const focusedKey = focus?.key || openKeys[focus?.open]
    const position = focusedKey ? shown.findIndex((d) => d.key === focusedKey) : -1
    if (position >= 0) page = Math.floor(position / pageSize)
    const pages = Math.max(1, Math.ceil(shown.length / pageSize))
    page = Math.min(page, pages - 1)
    const start = page * pageSize
    const entries = expanded ? shown.slice(start, start + pageSize) : []
    openKeys = entries.map((d) => d.key)
    const toggle = find('[data-manage]')
    toggle.textContent = (expanded ? '收起档案' : '设备档案') + ' · ' + shown.length
    toggle.setAttribute('aria-expanded', String(expanded))
    find('.dv-management').hidden = !expanded
    find('.dv-pages').hidden = pages === 1
    find('[data-page]').textContent = page + 1 + ' / ' + pages
    find('[data-prev]').disabled = page === 0
    find('[data-next]').disabled = page === pages - 1
    const names = {},
      pinned = [],
      visible = []
    for (const d of rows)
      for (const k of d.members) {
        if (!ctx.privacy) names[k] = d.name
        if (d.profile.pinned) pinned.push(k)
      }
    for (const d of shown) visible.push(...d.members)
    ctx.updateDevices?.({
      names,
      pinned,
      visible: filter === 'all' && !q && !rows.some((d) => d.archived) ? null : visible
    })
    content.innerHTML =
      entries
        .map(
          (d, i) => `<div class="dv-row">
 ${writable ? `<input type="checkbox" data-key="${d.key}" aria-label="选择 ${esc(d.name)}" ${selected.has(d.key) ? 'checked' : ''}>` : ''}
 <button data-open="${i}">${glyph(d, ctx.privacy)}<span>${esc(ctx.privacy ? '设备 ' + (start + i + 1) : d.name)}${d.profile.pinned ? ' ★' : ''}${d.fresh ? ' · 新' : ''}<small>${esc(ctx.privacy ? '' : [d.group, ...(d.profile.tags || []), d.vendor, d.members.length > 1 ? d.members.length + ' 个地址' : d.key.slice(2)].filter(Boolean).join(' · '))}</small></span><small>${states[d.state]}</small></button></div>`
        )
        .join('') ||
      (shown.length ? '' : `<p>${rows.length ? '没有匹配的设备' : '尚未发现设备，等待下次采样。'}</p>`)
    if (focusedKey) {
      const target =
        position < 0
          ? toggle
          : focus.key
            ? find(`[data-key="${focusedKey}"]`)
            : find(`[data-open="${openKeys.indexOf(focusedKey)}"]`)
      target?.focus({ preventScroll: true })
    }
    if (writable) showSelection()
  }
  function resetAccess() {
    expanded = false
    page = 0
    privacy = !!ctx.privacy
    writable = canWrite()
    rows = []
    openKeys = []
    primary = latest = membership = undefined
    detached = false
    conflicts = []
    baseline.clear()
    protectedFields.clear()
    pendingEditor = undefined
    selected.clear()
    warn('')
    edit.replaceChildren()
    related.replaceChildren()
    content.replaceChildren()
    if (detail) return
    if (privacy) ctx.updateDevices?.({ names: {}, pinned: [], visible: null })
    tools.innerHTML = `<div class="dv-controls dv-toolbar"><button data-manage aria-expanded="false">设备档案</button><select name="filter" aria-label="筛选">${opts({ all: '未归档', ...states, fresh: '新设备', pinned: '已收藏', archived: '已归档' })}</select><input type="search" name="query" placeholder="搜索名称、地址或标签" aria-label="搜索设备" ${ctx.privacy ? 'hidden' : ''}></div><div hidden class="dv-management"><div class="dv-controls"><select name="sort" aria-label="排序">${opts({ last: '最近发现', first: '最新加入', online: '累计在线', name: '名称' })}</select><div class="dv-pages" hidden><button data-prev>上页</button><span data-page aria-live="polite"></span><button data-next>下页</button></div></div>
 ${writable ? `<details><summary>批量管理 · <output>已选 0</output></summary><div class="dv-controls"><select name="action" aria-label="操作">${opts({ pinned: '收藏置顶', unpin: '取消置顶', archived: '归档', restore: '恢复', group: '移入分组', tags: '替换标签', merge: '合并到先选的设备', split: '拆分为独立设备' })}</select><input hidden name="value" aria-label="分组或标签" placeholder="分组名或标签（逗号分隔，含逗号写 \\,）"><button data-apply>执行</button><button data-clear>清空选择</button></div></details>` : ''}</div>`
    tools.oninput = (e) => {
      if (['query', 'filter', 'sort'].includes(e.target.name)) page = 0
      if (writable) find('[name=value]').hidden = !['group', 'tags'].includes(find('[name=action]').value)
      draw()
    }
  }

  function replace(el, html) {
    const selector = 'details[data-section]'
    const open = new Set([...el.querySelectorAll(selector + '[open]')].map((x) => x.dataset.section))
    const active = document.activeElement
    const focused =
      el.contains(active) && active.matches('summary') ? active.parentElement.dataset.section : null
    el.innerHTML = html
    let restore
    for (const section of el.querySelectorAll(selector)) {
      section.open = open.has(section.dataset.section)
      if (section.dataset.section === focused) restore = section.querySelector('summary')
    }
    restore?.focus({ preventScroll: true })
  }
  async function loadDirectory(stale) {
    const limit = 128
    for (let attempt = 0; attempt < 2; attempt++) {
      const devices = []
      let catalog, total
      for (let offset = 0; offset < 512; offset += limit) {
        const data = await ctx.read('devices.list', { limit, offset })
        if (stale()) return
        if (!Array.isArray(data.devices) || !data.devices.every(valid)) throw Error()
        if (data.total === undefined && offset === 0 && data.devices.length <= 512) return data
        if (
          !Number.isInteger(data.total) ||
          data.total < 0 ||
          data.total > 512 ||
          typeof data.catalog !== 'string' ||
          !data.catalog
        )
          throw Error()
        if (!offset) {
          total = data.total
          catalog = data.catalog
        }
        if (total !== data.total || catalog !== data.catalog) break
        if (data.devices.length !== Math.min(limit, total - offset)) throw Error()
        devices.push(...data.devices)
        if (devices.length === total) {
          if (new Set(devices.map((d) => d.key)).size !== total) throw Error()
          return { devices, full: data.full }
        }
      }
    }
    throw Error('device_changed')
  }
  async function refresh() {
    if (dead()) return
    const seq = ++generation
    if (privacy !== !!ctx.privacy || writable !== canWrite()) resetAccess()
    const stale = () => dead() || seq !== generation || privacy !== !!ctx.privacy || writable !== canWrite()
    try {
      const { zone } = ctx
      const { from, to } =
        Number.isSafeInteger(ctx.data?.from) &&
        Number.isSafeInteger(ctx.data.to) &&
        ctx.data.from < ctx.data.to
          ? ctx.data
          : ctx
      if (!detail) {
        const data = await loadDirectory(stale)
        if (stale()) return
        rows = data.devices
        draw()
        status.textContent = data.full ? '设备数量已达上限，暂时无法添加新设备。' : ''
        return
      }
      const data = await ctx.read('devices.detail', { key: ctx.target, from, to, zone })
      if (stale()) return
      const d = data.device
      if (!valid(d) || !d.members.includes(ctx.target)) throw Error()
      const slider = content.querySelector('figure input')
      const focused = slider === document.activeElement
      replace(content, stats(data, ctx))
      bindCurve(content, data.series, from, to, ctx.bits, slider, focused)
      status.textContent = ''
      if (writable) syncEditor(d)
      if (ctx.privacy) return
      const group = d.group ? 'g:' + d.group : ''
      const keys = [...new Set(group ? [...d.members, group] : d.members)]
      const jobs = [
        () => ctx.read('traffic.services', { from, to }),
        ...keys.map((key) => () => ctx.read('alerts.history', { key }))
      ]
      const results = []
      for (let i = 0; i < jobs.length; i += 2) {
        if (stale()) return
        results.push(...(await Promise.allSettled(jobs.slice(i, i + 2).map(async (fn) => fn()))))
      }
      if (stale()) return
      const services = results.shift().value?.services
      replace(
        related,
        section('关联告警', alertRows(results, keys, group)) +
          section('所选时段服务', serviceRows(services, data.serviceEvidence))
      )
    } catch (err) {
      if (!stale())
        status.innerHTML =
          (err?.message === 'response_limit'
            ? '返回数据超过大小限制，无法加载。'
            : err?.message === 'device_changed'
              ? '设备列表刚有变化，请重新加载。'
              : '加载失败，当前显示的数据可能已过期。') + ' <button data-retry>重试</button>'
    }
  }
  async function save(op, keys, profile, submitted, expected) {
    if (busy || !canWrite() || !keys.length) return
    if (keys.some((k) => typeof expected[k] !== 'string' || !expected[k]))
      return ctx.toast('未获取到设备版本，请刷新后重试。')
    const error = profile && profileError(profile)
    if (error) {
      const [key, message] = error
      const field = detail ? edit.querySelector(`[name="${key}"]`) : find('[name=value]')
      field?.focus()
      ctx.toast(message)
      return
    }
    busy = true
    const edits = submitted && new Set()
    pendingEditor = edits
    try {
      let unsaved = false
      try {
        await ctx.write('devices.' + op, { keys, expected, ...(profile ? { profile } : {}) })
      } catch (err) {
        if (err?.message !== 'state_not_saved') {
          if (!canWrite()) return
          const uncertain =
            submitted &&
            pendingEditor === edits &&
            !['device_changed', 'invalid_arguments', 'forbidden', 'busy'].includes(err?.message)
          if (edits && pendingEditor === edits) {
            for (const k of edits) {
              if (!protectedFields.has(k)) protectedFields.set(k, {})
            }
          }
          pendingEditor = undefined
          if (uncertain) {
            for (const k of submitted.keys()) {
              protectedFields.set(k, {
                revision: expected[primary],
                saved: k === 'tags' ? formatTags(profile.tags) : profile[k]
              })
            }
            ctx.toast('未收到保存确认，已保留草稿，请核对最新内容后再提交。')
            await refresh()
          } else if (err?.message === 'device_changed') {
            ctx.toast('设备信息已在别处更新，请核对后再提交。')
            await refresh()
          } else ctx.toast('保存失败，请检查输入长度、选择数量或修改权限。')
          return
        }
        unsaved = true
      }
      let message = unsaved ? '修改已在内存中生效，但未能写入存储，重启后可能丢失，请检查存储状态。' : ''
      try {
        ctx.invalidateHistory?.()
      } catch {
        message += '请手动刷新流量排行。'
      }
      if (!canWrite()) return
      if (submitted && pendingEditor === edits && keys[0] === primary) {
        for (const [k, value] of submitted) {
          protectedFields.delete(k)
          const field = edit.querySelector(`[name="${k}"]`)
          // Keep a subsequent edit dirty even if it restores the old value.
          const saved = k === 'tags' ? formatTags(profile.tags) : profile[k]
          baseline.set(k, field[propOf(field)] === value ? value : saved)
        }
      }
      pendingEditor = undefined
      selected.clear()
      warn(message)
      ctx.toast(message || '设备档案已更新')
      await refresh()
    } finally {
      pendingEditor = undefined
      busy = false
    }
  }
  content.onchange = (e) => {
    const k = e.target.dataset.key
    if (!canWrite() || !keyOK(k)) return
    if (e.target.checked) selected.set(k, rows.find((d) => d.key === k)?.revision)
    else selected.delete(k)
    showSelection()
  }
  edit.onsubmit = (e) => {
    e.preventDefault()
    submitEditor(false)
  }
  function submitEditor(overwrite) {
    if (!canWrite() || !latest || detached || (!overwrite && conflicts.length)) return
    const expected = { [primary]: latest.revision }
    if (
      overwrite &&
      (!conflicts.length || !window.confirm('确定用你的内容覆盖以下字段？' + conflicts.join('、')))
    )
      return
    const profile = {}
    const submitted = new Map()
    for (const field of edit.querySelectorAll('[name]')) {
      const k = field.name
      const value = field.type === 'checkbox' ? field.checked : field.value
      if (value === baseline.get(k) && !(overwrite && protectedFields.has(k))) continue
      submitted.set(k, value)
      profile[k] = k === 'tags' ? tags(value) : typeof value === 'string' ? value.trim() : value
    }
    if (submitted.size) save('update', [primary], profile, submitted, expected)
    else ctx.toast('没有需要保存的修改')
  }
  const click = (e) => {
    const btn = e.target.closest('button')
    if (!btn) return
    if (btn.matches('[data-manage],[data-prev],[data-next]')) {
      if (btn.hasAttribute('data-manage')) expanded = !expanded
      else page = Math.max(0, page + (btn.hasAttribute('data-next') ? 1 : -1))
      draw()
      if (btn.disabled) find('[data-open]')?.focus()
      return
    }
    if (btn.hasAttribute('data-retry')) return refresh()
    if (btn.hasAttribute('data-open') && keyOK(openKeys[btn.dataset.open]))
      return ctx.go('devices', openKeys[btn.dataset.open])
    if (!canWrite()) return
    if (btn.hasAttribute('data-overwrite')) return submitEditor(true)
    if (btn.hasAttribute('data-discard')) {
      if (!busy && latest && window.confirm('确定放弃当前草稿，并载入最新内容？')) {
        baseline.clear()
        protectedFields.clear()
        syncEditor(latest)
        refresh()
      }
      return
    }
    if (btn.hasAttribute('data-clear')) {
      selected.clear()
      draw()
      return
    }
    if (!btn.hasAttribute('data-apply')) return
    if (selectionChanged()) return showSelection()
    const expected = Object.fromEntries(selected)
    const keys = [...selected.keys()],
      a = find('[name=action]').value,
      v = find('[name=value]').value.trim()
    if (!keys.length || keys.length > 64) return ctx.toast('请选择 1 到 64 个设备')
    if (a === 'merge' || a === 'split') {
      if (a === 'merge' && keys.length < 2) return ctx.toast('合并至少需要选择 2 个设备')
      const name = rows.find((d) => d.key === keys[0]).name
      if (
        window.confirm(
          a === 'merge'
            ? `确定将所选设备合并到「${name}」？各设备的原始历史记录会保留。`
            : '确定将所选设备的全部成员拆分为独立设备？'
        )
      )
        save(a, keys, undefined, undefined, expected)
      return
    }
    save(
      'update',
      keys,
      {
        pinned: { pinned: true },
        unpin: { pinned: false },
        archived: { archived: true },
        restore: { archived: false },
        group: { group: v },
        tags: { tags: tags(v) }
      }[a],
      undefined,
      expected
    )
  }
  edit.oninput = (e) => {
    if (pendingEditor && baseline.has(e.target.name)) pendingEditor.add(e.target.name)
    if (canWrite() && latest && (conflicts.length || detached)) syncEditor(latest)
  }
  root.addEventListener('click', click)
  const unsubscribe = ctx.refresh(refresh)
  refresh()
  return () => {
    closed = true
    if (typeof unsubscribe === 'function') unsubscribe()
    primary = latest = membership = undefined
    detached = false
    conflicts = []
    baseline.clear()
    protectedFields.clear()
    pendingEditor = undefined
    selected.clear()
    rows = []
    openKeys = []
    edit.oninput = edit.onsubmit = tools.oninput = content.onchange = null
    root.removeEventListener('click', click)
    root.replaceChildren()
  }
}
