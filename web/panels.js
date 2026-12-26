import { views } from './views.js'
import {
  $,
  rowName,
  total,
  sortRows,
  format,
  quantity,
  stamp,
  percent,
  duration,
  slicesFor,
  esc,
  icon,
  deviceIcon
} from './lib.js'

export const devices = (data) => data.rows.filter((r) => r.role === 'device')
export const interfaces = (data) => data.rows.filter((r) => r.role !== 'device' && /^i:/.test(r.key))
const role = { wan: '外网', lan: '局域网', other: '其他接口' }
const colors = ['var(--slice-0)', 'var(--slice-1)', 'var(--slice-2)', 'var(--slice-3)', 'var(--slice-4)']
export const allRows = (s, d) => (s.view === 'interfaces' ? interfaces(d) : devices(d))
export const title = (s, d) => {
  const e = d?.rows.find((r) => r.key === s.target)
  return e ? rowName(e) : views.find(([v]) => s.view === v)?.[2]
}
function paint(el, html) {
  if (el._source === html) return
  const focused = el.contains(document.activeElement) ? document.activeElement : null
  const idx = focused ? [...el.querySelectorAll('button')].indexOf(focused) : -1
  el.innerHTML = html
  el._source = html
  if (idx >= 0) {
    const btns = [...el.querySelectorAll('button')]
    const key = focused.dataset.target
    const next = key
      ? btns.find((b) => b.dataset.target === key)
      : focused.dataset.view
        ? btns.find((b) => b.dataset.view === focused.dataset.view)
        : btns[idx]
    next?.focus({ preventScroll: true })
  }
}

export function nav(s, d) {
  const links = views.filter(([v, , , short]) => short || s.available.has(v))
  for (const compact of [false, true]) {
    const root = $(compact ? 'tabs' : 'navigation')
    const html = (compact ? links.slice(0, 3) : links)
      .map(([view, glyph, name, short]) => {
        const count = d
          ? view === 'devices'
            ? devices(d).length
            : view === 'interfaces'
              ? interfaces(d).length
              : 0
          : 0
        return (
          '<button data-view="' +
          view +
          '" ' +
          (s.view === view ? 'aria-current="page"' : '') +
          '>' +
          icon(glyph) +
          (compact ? short : name) +
          (count && !compact ? '<span class="badge">' + count + '</span>' : '') +
          '</button>'
        )
      })
      .join('')
    paint(
      root,
      html +
        (compact
          ? '<button data-action="menu" aria-haspopup="dialog" ' +
            (s.external ? 'aria-current="page"' : '') +
            '>' +
            icon('menu') +
            '更多</button>'
          : '')
    )
    if (!compact)
      paint(
        $('extra-links'),
        links
          .slice(3)
          .map(([v, g, t]) => '<button data-view="' + v + '">' + icon(g) + t + '</button>')
          .join('')
      )
  }
  if (!d) {
    paint($('links'), '')
    $('router').textContent = 'WRTFlow'
    return
  }
  $('router').textContent = d.router || 'WRTFlow'
  const score = (r) => (r.name === d.wan ? 0 : r.name === d.lan ? 1 : r.present ? 2 : 3)
  const rows = interfaces(d).sort((a, b) => score(a) - score(b) || a.name.localeCompare(b.name))
  paint(
    $('links'),
    rows
      .slice(0, 7)
      .map(
        (e) =>
          '<button data-target="' +
          esc(e.key) +
          '" title="' +
          esc(e.name) +
          ' · ' +
          (e.present ? '已连接' : '未连接') +
          '" ' +
          (s.target === e.key ? 'aria-current="page"' : '') +
          '>' +
          icon(deviceIcon(e)) +
          '<span class="truncate">' +
          esc(e.name) +
          '</span>' +
          '<span class="status-dot ' +
          (e.present ? '' : 'idle') +
          '" role="img" aria-label="' +
          (e.present ? '已连接' : '未连接') +
          '"></span></button>'
      )
      .join('')
  )
}

export function summary(s, d) {
  const detail = d.rows.find((e) => e.key === s.target)
  const label = title(s, d)
  $('heading').textContent = label
  $('heading').title = label
  document.title = label + ' · 流量监测'
  const source = detail
    ? detail.role === 'device'
      ? '单台终端'
      : role[detail.role]
    : s.target === 'devices'
      ? '全部终端'
      : d.wan || '外网'
  $('source-name').textContent = source
  const useClients = s.view === 'devices'
  const choices = useClients ? devices(d) : interfaces(d)
  const selector = $('source-options')
  const prefix = useClients
    ? '<option value="devices">全部终端</option>'
    : '<option value="wan">外网总览</option>'
  const options = sortRows(choices, 'name', true)
    .map(
      (r) =>
        '<option value="' +
        esc(r.key) +
        '">' +
        esc(rowName(r)) +
        (useClients && r.name && r.ip ? ' · ' + esc(r.ip) : '') +
        '</option>'
    )
    .join('')
  if (s.privacy || document.activeElement !== selector || selector.value !== s.target) {
    paint(selector, prefix + options)
    selector.value = s.target
  }
  $('source').title = source
  $('detail').hidden = !detail
  document.querySelector('.back').hidden = !detail
  if (detail) {
    let info =
      detail.role === 'device'
        ? [
            detail.ip,
            detail.ipv6,
            detail.mac?.toUpperCase(),
            detail.present ? '近 5 分钟活跃' : '上次活跃 ' + stamp(detail.seen)
          ].filter(Boolean)
        : [
            detail.present ? '已连接' : '未连接',
            detail.role === 'lan' ? '下载按发送统计，上传按接收统计' : '下载按接收统计，上传按发送统计'
          ]
    $('detail').innerHTML = icon(deviceIcon(detail)) + '<span>' + info.map(esc).join('　') + '</span>'
  }
  const speed = s.range !== 'custom' && d.currentSeconds && !s.paused
  const recent = (dir) =>
    speed
      ? format(d.recent[dir] / d.currentSeconds, true, s.bits)
      : d.covered
        ? '均速 ' + format(d.total[dir] / d.covered, true, s.bits)
        : '—'
  const third =
    s.range === 'live'
      ? '最近 10 分钟'
      : s.range === 'today'
        ? '今天'
        : s.range === 'custom'
          ? '所选时段'
          : { hour: '最近 1 小时', week: '最近 7 天', month: '最近 30 天' }[s.range]
  const stats = [
    ['down', 'arrow-down-circle', '下载流量', d.total.down, recent('down')],
    ['up', 'arrow-up-circle', '上传流量', d.total.up, recent('up')],
    ['all', 'arrow-up-down', '总流量', total(d.total), third]
  ]
  $('stats').innerHTML = stats
    .map(([cls, glyph, name, n, sub]) => {
      const [num, unit] = quantity(n)
      const amount = d.covered ? num + '<small>' + unit + '</small>' : '—'
      return (
        '<div class="' +
        cls +
        '"><span>' +
        icon(glyph) +
        name +
        '</span><strong title="' +
        (d.covered ? n.toLocaleString('zh-CN') + ' B' : '暂无记录') +
        '">' +
        amount +
        '</strong><span class="sub">' +
        sub +
        '</span></div>'
      )
    })
    .join('')
  const first = Math.max(d.from, d.first)
  const last = Math.min(d.to, d.last)
  const fmt = stamp(d.from, 'ymd') === stamp(d.to, 'ymd') && s.range !== 'custom' ? 'hm' : 'full'
  $('period').textContent = stamp(d.from, fmt) + ' – ' + stamp(d.to, fmt)
  const part = d.first && d.first > d.from && d.first < d.to
  let note = d.covered
    ? (part ? '从 ' + stamp(first, 'full') + ' 开始记录，' : '') +
      '已记录 ' +
      duration(d.covered) +
      '，每点 ' +
      duration(d.step)
    : d.first
      ? '首条记录在 ' + stamp(d.first)
      : '等待首条记录'
  if (d.covered && last - first - d.covered > 5) note += '，未采集 ' + duration(last - first - d.covered)
  if (d.covered && d.resolution > 5) note += '。跨采样区间的流量按时间比例估算'
  $('coverage').textContent = note
  const warnings = []
  if (d.deviceError && d.deviceError !== 'starting')
    warnings.push(
      {
        unavailable: '终端计数暂时不可用，网卡仍在采集',
        lan: '等待局域网接口就绪',
        capacity: '终端计数已达容量上限'
      }[d.deviceError] || '终端计数暂时不可用'
    )
  if (d.hardwareOffload) warnings.push('已开启硬件流量卸载，部分终端流量可能未计入')
  if (d.storeError)
    warnings.push(
      {
        write: '暂时无法保存历史，请检查磁盘空间',
        damaged: '部分历史文件无法读取，已跳过损坏的记录',
        pruned: '存储已达上限，较早的历史已清理'
      }[d.storeError]
    )
  if (d.limited) warnings.push('达到采集容量上限，历史记录可能不完整')
  if (d.ignoredRelays) warnings.push(d.ignoredRelays + ' 条转发计量规则未生效')
  if (d.last && d.now - d.last > 20) warnings.push('采样已中断，请检查采集服务')
  $('notice').hidden = !warnings.length
  $('notice').innerHTML = warnings.length
    ? icon('triangle-alert') +
      '<span>' +
      esc(warnings.join('。')) +
      '。</span><button data-action="about">查看说明</button>'
    : ''
}

export function distribution(s, d) {
  const grouped = s.view !== 'interfaces' && (s.target === 'wan' || s.target === 'devices')
  const mode = s.share
  const down = d.total.down
  const up = d.total.up
  const { sum, top } = grouped
    ? slicesFor(devices(d), mode)
    : {
        sum: down + up,
        top: [
          { name: '下载', amount: down, color: 'var(--download)' },
          { name: '上传', amount: up, color: 'var(--upload)' }
        ]
      }
  $('share-title').textContent = grouped ? '终端占比' : '收发占比'
  $('share-filter').hidden = !grouped
  const hint = grouped ? { all: '终端合计', down: '终端下载', up: '终端上传' }[mode] : '总流量'
  let circles = '',
    offset = 0
  const list = top
    .map((v, i) => {
      const part = sum ? v.amount / sum : 0
      const gap = part < 1 ? Math.min(part * 25, 0.55) : 0
      if (part > 0) {
        circles +=
          '<circle cx="100" cy="100" r="84" pathLength="100" stroke="' +
          v.color +
          '" stroke-dasharray="' +
          (100 * part - gap) +
          ' 100" stroke-dashoffset="' +
          (-offset - gap / 2) +
          '" data-index="' +
          i +
          '"/>'
        offset += part * 100
      }
      const tag = v.key ? 'button' : 'div'
      return (
        '<' +
        tag +
        ' class="slice" data-index="' +
        i +
        '" ' +
        (v.key ? 'data-target="' + esc(v.key) + '"' : '') +
        ' title="' +
        esc(v.name) +
        ' ' +
        format(v.amount) +
        '">' +
        '<span class="dot" style="--tone:' +
        v.color +
        '"></span><span class="truncate">' +
        esc(v.name) +
        '</span>' +
        '<small>' +
        format(v.amount) +
        '</small><b>' +
        esc(percent(part)) +
        '</b></' +
        tag +
        '>'
      )
    })
    .join('')
  function label(name, n) {
    const [num, unit] = quantity(n)
    return (
      '<small class="truncate">' +
      esc(name) +
      '</small><strong>' +
      num +
      '<span>' +
      unit +
      '</span></strong>'
    )
  }
  const mainLabel = sum ? label(hint, sum) : '<small>暂无流量</small>'
  const desc = top.map((v) => v.name + ' ' + format(v.amount)).join('，')
  const ring = $('ring')
  ring.innerHTML =
    '<svg aria-label="' +
    esc(desc || '暂无流量') +
    '" role="img" viewBox="0 0 200 200"><g transform="rotate(-90 100 100)" fill="none" stroke-width="24">' +
    (circles || '<circle cx="100" cy="100" r="84" stroke="var(--track)"/>') +
    '</g></svg><div aria-hidden="true" class="ring-label">' +
    mainLabel +
    '</div>'
  const slices = $('slices')
  paint(slices, list || '<div class="empty">所选时段没有终端流量</div>')
  // Keep the legend as the single keyboard and navigation target for each device.
  for (const button of slices.querySelectorAll('button[data-target]')) {
    button.onfocus = () => select(button.dataset.index)
    button.onblur = () => select(null)
    const sector = ring.querySelector(`circle[data-index="${button.dataset.index}"]`)
    if (!sector) continue
    sector.style.cursor = 'pointer'
    sector.onclick = () => button.click()
  }
  function select(index) {
    // A repaint can move the pointer over empty SVG space while the legend keeps focus.
    index ??= slices.querySelector('button:focus')?.dataset.index
    ring
      .querySelectorAll('circle[data-index]')
      .forEach((c) => (c.style.opacity = index == null || c.dataset.index === index ? '1' : '.32'))
    const v = top[index]
    ring.querySelector('.ring-label').innerHTML = v ? label(v.name, v.amount) : mainLabel
  }
  for (const el of [ring, slices]) {
    el.onpointerover = (e) => select(e.target.closest('[data-index]')?.dataset.index)
    el.onpointerleave = () => select(null)
  }
  if (slices.contains(document.activeElement)) select(null)
}

export function table(s, d) {
  const isLink = s.view === 'interfaces'
  const overview = s.view === 'overview'
  const list = allRows(s, d)
  const active = sortRows(list, 'all').filter((e) => total(e))
  const sum = list.reduce((n, r) => n + total(r), 0)
  const names = new Map(active.slice(0, active.length > 5 ? 4 : 5).map((e, i) => [e.key, colors[i]]))
  const q = s.filter.trim().toLowerCase()
  const visible = isLink || overview || !s.visible ? list : list.filter((r) => s.visible.has(r.key))
  const rows = sortRows(
    q
      ? visible.filter((r) =>
          [r.name, r.ip, r.ipv6, r.mac, role[r.role]].some((v) => v?.toLowerCase().includes(q))
        )
      : visible,
    s.sort,
    s.asc
  )
  if (!isLink && !overview && s.pinned?.size)
    rows.sort((a, b) => (s.pinned.get(a.key) ?? Infinity) - (s.pinned.get(b.key) ?? Infinity))
  $('list-title').textContent = isLink ? '接口明细' : overview ? '终端排行' : '终端明细'
  $('count').textContent = q ? rows.length + ' / ' + visible.length : String(visible.length)
  $('caption').textContent = (isLink ? '网络接口' : '终端设备') + '的流量明细，选择名称查看详情'
  $('all').hidden = !overview
  $('search').placeholder = s.privacy ? '搜索显示名称' : isLink ? '搜索接口' : '搜索设备或 IP'
  $('search').setAttribute(
    'aria-label',
    s.privacy ? '搜索显示名称' : isLink ? '搜索接口名称' : '搜索设备名称、IP 或 MAC'
  )
  const showRate = s.range !== 'custom' && !s.paused
  const headers = [
    ['name', isLink ? '接口名称' : '设备名称'],
    ['down', '下载流量'],
    ['up', '上传流量'],
    ['all', '总流量'],
    ['', isLink ? '连接状态' : '流量占比']
  ]
  paint(
    $('table-head'),
    '<tr>' +
      headers
        .map(([key, t]) => {
          const selected = key === s.sort
          return (
            '<th scope="col" ' +
            (selected ? 'aria-sort="' + (s.asc ? 'ascending' : 'descending') + '"' : '') +
            '>' +
            (key
              ? '<button data-sort="' +
                key +
                '">' +
                t +
                (selected ? icon(s.asc ? 'arrow-up' : 'arrow-down') : '') +
                '</button>'
              : t) +
            '</th>'
          )
        })
        .join('') +
      '</tr>'
  )
  const max = overview ? 5 : s.limit
  const items = rows.slice(0, max).map((r) => {
    const name = esc(rowName(r))
    const other = esc(isLink ? role[r.role] : (r.name && r.ip) || r.ipv6 || r.mac?.toUpperCase())
    const share = sum ? total(r) / sum : 0
    const portion = esc(percent(share))
    const color = names.get(r.key) || 'var(--rest)'
    const bar =
      '<span class="bar" aria-hidden="true"><span style="--tone:' +
      color +
      ';width:' +
      100 * share +
      '%"></span></span>'
    const state = r.present ? '已连接' : '未连接'
    const meter = isLink
      ? '<span class="status-dot ' + (r.present ? '' : 'idle') + '"></span><small>' + state + '</small>'
      : bar + '<small>' + portion + '</small>'
    const seconds = r.currentSeconds ?? d.currentSeconds
    const direction = (key) =>
      format(r[key]) +
      (showRate && seconds > 0 ? '<small>' + format(r.recent[key] / seconds, true, s.bits) + '</small>' : '')
    const key = esc(r.key)
    return (
      '<tr data-target="' +
      key +
      '"><td><button data-target="' +
      key +
      '" class="entry" title="' +
      name +
      ' ' +
      other +
      '">' +
      '<span class="avatar">' +
      icon(deviceIcon(r)) +
      '</span><span class="truncate">' +
      name +
      '<small>' +
      other +
      '</small></span>' +
      '<span class="row-mobile summary">' +
      '<span>' +
      format(total(r)) +
      '</span>' +
      '<small>' +
      (isLink ? state : portion) +
      '</small></span>' +
      '<span class="row-mobile row-arrow">' +
      icon('chevron-right') +
      '</span></button>' +
      '<span class="row-mobile volumes"><span class="down-text">' +
      icon('arrow-down') +
      '<span class="sr">下载</span>' +
      format(r.down) +
      '</span>' +
      '<span class="up-text">' +
      icon('arrow-up') +
      '<span class="sr">上传</span>' +
      format(r.up) +
      '</span>' +
      (isLink ? '' : bar) +
      '</span></td>' +
      '<td>' +
      direction('down') +
      '</td><td>' +
      direction('up') +
      '</td><td><strong>' +
      format(total(r)) +
      '</strong></td>' +
      '<td><div class="meter">' +
      meter +
      icon('chevron-right') +
      '</div></td></tr>'
    )
  })
  paint($('rows'), items.join(''))
  $('list-empty').hidden = !!items.length
  $('list-empty').textContent = q
    ? '没有匹配的结果，请更换关键词。'
    : isLink
      ? '未找到接口记录。'
      : '所选时段还没有终端记录。'
  document.querySelector('.more').hidden = overview || rows.length <= max
  $('sort').value = s.sort
}

export function relaySummary(d) {
  if (d?.private) return '隐私模式已隐藏转发计量规则。'
  const rules = Array.isArray(d?.relays) ? d.relays.slice(0, 32) : []
  const info = rules.length
    ? '以下转发规则匹配了当前的 LAN 接口。仅凭规则不能确认所选时段是否测到流量。<br>' +
      rules.map(esc).join('<br>') +
      '<br>路由器主动访问这些服务时，流量也可能计入终端统计。'
    : '默认不统计路由器与内网服务之间的流量。'
  const warning =
    Number.isSafeInteger(d?.ignoredRelays) && d.ignoredRelays > 0
      ? '<br>' +
        esc(String(d.ignoredRelays)) +
        ' 条规则未生效。请检查内网地址、协议和端口，最多启用 32 条不同的规则。'
      : ''
  return (
    info +
    warning +
    '<br><a class="text-button" href="/cgi-bin/luci/admin/status/wrtflow/settings">设置转发计量</a>'
  )
}

export function help(d) {
  const period = (value, unit) =>
    Number.isSafeInteger(value) && value > 0 ? ' ' + value + ' ' + unit : '未知'
  const summary = d?.first
    ? '首条记录 ' +
      stamp(d.first, 'display') +
      '。最近保存 ' +
      stamp(d.saved, 'display') +
      '。已用 ' +
      format(d.diskBytes) +
      '，上限 ' +
      format(d.diskLimit) +
      '。'
    : '等待采集服务返回记录。'
  $('help').innerHTML = [
    [
      '外网总量',
      '总览按选定的 WAN 接口汇总收发流量，包含路由器自身流量。多个接口按链路去重。PPPoE 默认按逻辑接口计量。管理员可改用独占承载接口，仅影响后续统计。网卡明细可能重复记录同一批流量，请勿将两层读数相加。'
    ],
    [
      '终端统计',
      '按 MAC 地址统计选定的多个 LAN 接口上与本地网段以外通信的单播流量，默认排除局域网互传。多个转发端口可分别计量，重复的服务规则会去重。服务流量不能再加到外网总量中。代理、协议开销和硬件卸载都可能造成差异。'
    ],
    [
      '代理流量',
      'Nikki 即使选择 DIRECT（直连），也可能由路由器重新建立外部连接。本机记录的流量可能与终端统计重叠，不能把终端和本机流量相加作为外网总量。'
    ],
    ['转发计量', relaySummary(d)],
    [
      '曲线和时段',
      '实时显示最近 10 分钟。采样间隔' +
        period(d?.interval, '秒') +
        '。所选时段的总流量为下载与上传之和。曲线可切换速率和分时流量。字节单位按显示偏好使用十进制或二进制，比特速率使用十进制。时间采用浏览器时区。'
    ],
    [
      '历史记录',
      '保存间隔' +
        period(d?.saveMinutes, '分钟') +
        '，保留期限' +
        period(d?.days, '天') +
        '。较早的记录会合并汇总，实际保留时长受存储配额限制。断电可能丢失最近一次保存后的数据。暂停刷新不会停止采集。'
    ],
    ['本机存储', summary]
  ]
    .map(([heading, body]) => '<h3>' + heading + '</h3><p>' + body + '</p>')
    .join('')
}
