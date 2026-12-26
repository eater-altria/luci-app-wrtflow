import { cards } from './overview.js'
export const columns = { down: '下载流量', up: '上传流量', total: '总流量', share: '占比或连接状态' }
export function preferences(p) {
  const ordered = Array.isArray(p?.order) ? p.order : []
  const order = [...new Set([...ordered, ...Object.keys(cards)])].filter(
    (id) => typeof id === 'string' && Object.hasOwn(cards, id)
  )
  return {
    order,
    hidden: order.filter((id) => Array.isArray(p?.hidden) && p.hidden.includes(id)),
    bits: p?.bits === true,
    binary: p?.binary === true,
    dateOrder: ['mdy', 'dmy'].includes(p?.dateOrder) ? p.dateOrder : 'ymd',
    privacy: p?.privacy === true,
    hour12: p?.hour12 === true,
    omitted: Object.keys(columns).filter((id) => Array.isArray(p?.omitted) && p.omitted.includes(id))
  }
}

const labels = new Map()
function maskedName(row) {
  if (!labels.has(row.key))
    labels.set(row.key, (row.role === 'device' ? '终端 ' : '接口 ') + (labels.size + 1))
  return labels.get(row.key)
}
export function displayData(s, data) {
  if (!data) return null
  const rows = data.rows
    .filter((r) => r.role === 'device' || r.key.startsWith('i:'))
    .map((r) => {
      if (s.privacy) return { ...r, name: maskedName(r), ip: '', ipv6: '', mac: '', icon: '' }
      const name = s.names?.get(r.key)
      return name ? { ...r, name: String(name) } : r
    })
  if (!s.privacy) return { ...data, rows }
  return { ...data, rows, router: 'WRTFlow', wan: data.wan ? '外网' : '', lan: '局域网', relays: [] }
}
export function privateExport(d) {
  const { from, to, now, step, covered, series } = d
  const traffic = ({ down, up }) => ({ down, up })
  const target =
    d.rows.find((r) => r.key === d.target)?.name ||
    (['devices', 'wan'].includes(d.target) ? d.target : '未知')
  const rows = d.rows.map((r) => ({ name: r.name, role: r.role, ...traffic(r) }))
  return { from, to, now, step, covered, series, target, total: traffic(d.total), rows }
}
