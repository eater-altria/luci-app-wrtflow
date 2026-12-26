export const $ = (id) => document.getElementById(id)
export const esc = (value) =>
  String(value ?? '').replace(
    /[&<>"']/g,
    (s) =>
      ({
        '&': '&amp;',
        '<': '&lt;',
        '>': '&gt;',
        '"': '&quot;',
        "'": '&#39;'
      })[s]
  )
export function icon(name) {
  return '<svg aria-hidden="true" class="icon" viewBox="0 0 24 24"><use href="#icon-' + name + '"/></svg>'
}
export const total = (row) => row.down + row.up
export const size = (row, dir) => (dir === 'all' ? total(row) : row[dir])
export const rowName = (row) => row?.name || row?.ip || row?.ipv6 || row?.mac?.toUpperCase() || '未知终端'
export const numeric = (n, places = 2) => Number(n.toFixed(places)).toString()
const decimal = ['B', 'KB', 'MB', 'GB', 'TB', 'PB', 'EB']
const binary = ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB', 'EiB']
export let units = decimal
export function setBinary(enabled) {
  units = enabled ? binary : decimal
}
export const bitrateUnits = ['bit', 'Kbit', 'Mbit', 'Gbit', 'Tbit', 'Pbit', 'Ebit']

export function quantity(n, bits = false) {
  let value = Math.max(0, n * (bits ? 8 : 1))
  let i = 0
  const base = !bits && units === binary ? 1024 : 1000
  while (value >= base - 0.05 && i < units.length - 1) {
    value /= base
    i++
  }
  const digits = i === 0 || value >= 100 ? 0 : value >= 10 ? 1 : 2
  return [numeric(value, digits), (bits ? bitrateUnits : units)[i]]
}
export function format(n, rate = false, bits = false) {
  const [value, unit] = quantity(n, bits && rate)
  return value + ' ' + unit + (rate ? '/s' : '')
}
export const percent = (part) => (part > 0 && part < 0.0005 ? '<0.1%' : numeric(100 * part, 1) + '%')
export const pad = (value) => String(value).padStart(2, '0')
let hour12 = false
let dateOrder = 'ymd'
export function setClock(value, order = 'ymd') {
  hour12 = value
  dateOrder = order
}
export function stamp(seconds, fields = 'full') {
  if (!seconds) return '—'
  const d = new Date(seconds * 1000)
  const month = pad(d.getMonth() + 1)
  const day = pad(d.getDate())
  const md = dateOrder === 'dmy' ? day + '/' + month : month + '/' + day
  const short = hour12 && fields !== 'export' && fields !== 'input'
  const hour = short
    ? (d.getHours() < 12 ? '上午' : '下午') + pad(d.getHours() % 12 || 12)
    : pad(d.getHours())
  const hm = hour + ':' + pad(d.getMinutes())
  const hms = hm + ':' + pad(d.getSeconds())
  const ymd = d.getFullYear() + '-' + month + '-' + day
  if (fields === 'display') {
    const date = dateOrder === 'ymd' ? ymd : md + '/' + d.getFullYear()
    return date + ' ' + hms
  }
  return { md, hm, hms, ymd, full: md + ' ' + hm, export: ymd + ' ' + hms, input: ymd + 'T' + hm }[fields]
}
export function duration(sec) {
  if (sec < 60) return sec + ' 秒'
  if (sec < 3600) return Math.floor(sec / 60) + ' 分钟'
  if (sec < 86400) return numeric(sec / 3600, 1) + ' 小时'
  return numeric(sec / 86400, 1) + ' 天'
}
export function datesFor(range, now, custom) {
  const midnight = new Date(now * 1000)
  midnight.setHours(0, 0, 0, 0)
  const start = Math.floor(+midnight / 1000)
  switch (range) {
    case 'custom':
      return custom
    case 'today':
      return [start, 0]
    case 'hour':
      return [-3600, 0]
    case 'week':
      return [-7 * 86400, 0]
    case 'month':
      return [-30 * 86400, 0]
    default:
      return [-600, 0]
  }
}
export function quickDates(range, now, first) {
  const t = new Date(now * 1000)
  const midnight = (day) => +new Date(t.getFullYear(), t.getMonth(), day) / 1000
  switch (range) {
    case 'yesterday':
      return [midnight(t.getDate() - 1), midnight(t.getDate())]
    case 'all':
      return [Math.floor((first || now - 600) / 60) * 60, now]
    case 'week':
      return [midnight(t.getDate() - ((t.getDay() + 6) % 7)), now]
    case 'month':
      return [midnight(1), now]
    default:
      return [now - 86400, now]
  }
}
const deviceIcons = new Set([
  'smartphone',
  'tablet',
  'monitor',
  'laptop',
  'router',
  'tv',
  'server',
  'cctv',
  'speaker',
  'box',
  'watch',
  'printer',
  'lightbulb',
  'gamepad-2'
])
export function deviceIcon(e) {
  if (e.role !== 'device')
    return { wan: 'globe', lan: 'network', other: 'ethernet-port' }[e.role] || 'cable'
  if (deviceIcons.has(e.icon)) return e.icon
  const name = e.name || ''
  for (const [re, code] of [
    [/phone|android|galaxy|pixel|redmi|手机/i, 'smartphone'],
    [/pad|平板/i, 'tablet'],
    [/macbook|laptop|notebook|笔记本/i, 'laptop'],
    [/tv|电视|盒子/i, 'tv'],
    [/nas|tower|disk|unraid|server|synology/i, 'server'],
    [/homepod|speaker|音箱/i, 'speaker'],
    [/router|mesh|gateway|wifi|路由|网关/i, 'router'],
    [/cam|监控|摄像/i, 'cctv'],
    [/watch|手表/i, 'watch'],
    [/lamp|bulb|灯/i, 'lightbulb'],
    [/printer|打印/i, 'printer'],
    [/switch|xbox|playstation/i, 'gamepad-2'],
    [/mac|pc|desktop|win|mini|电脑/i, 'monitor']
  ])
    if (re.test(name)) return code
  return 'box'
}

export function sortRows(rows, sort, asc = false) {
  return [...rows].sort((a, b) => {
    const byName = rowName(a).localeCompare(rowName(b), 'zh-CN', { numeric: true })
    const delta = sort === 'name' ? byName : size(a, sort) - size(b, sort)
    return (asc ? delta : -delta) || byName || a.key.localeCompare(b.key)
  })
}

// The remaining segments are combined. The denominator includes every
// measured device, never the WAN counter or a filtered subset of the table.
export function slicesFor(rows, mode) {
  const all = sortRows(rows, mode).filter((row) => size(row, mode) > 0)
  const sum = all.reduce((s, v) => s + size(v, mode), 0)
  const top = all.slice(0, all.length > 5 ? 4 : 5).map((r, i) => ({
    name: rowName(r),
    amount: size(r, mode),
    color: 'var(--slice-' + i + ')',
    key: r.key
  }))
  if (all.length > 5)
    top.push({
      name: '其他 ' + (all.length - 4) + ' 台',
      amount: all.slice(4).reduce((s, v) => s + size(v, mode), 0),
      color: 'var(--rest)'
    })
  return { top, sum }
}
export function csv(rows) {
  return (
    '\ufeff' +
    rows
      .map((row) =>
        row
          .map((value) => {
            let s = String(value ?? '')
            if (typeof value === 'string' && /^(?:[\s\u0000-\u001f]*[=+@-]|[\t\r\n])/.test(s)) s = "'" + s
            return '"' + s.replaceAll('"', '""') + '"'
          })
          .join(',')
      )
      .join('\r\n') +
    '\r\n'
  )
}
