import { $, esc, format, icon, percent, stamp, duration } from './lib.js'

export const cards = {
  live: ['实时速率', 'activity'],
  today: ['今日流量', 'calendar-days'],
  month: ['本月流量', 'chart-line'],
  online: ['在线终端', 'monitor-smartphone'],
  usage: ['带宽利用率', 'gauge'],
  health: ['网络健康', 'shield-check'],
  events: ['最近事件', 'clock-3'],
  alerts: ['当前告警', 'bell']
}
const missing = '—'
export function cardValues(d, info, bits, privacy) {
  const current = (dir) =>
    d.currentSeconds > 0 && Number.isFinite(d.recent?.[dir]) ? d.recent[dir] / d.currentSeconds : null
  const speed = (dir) => (current(dir) == null ? missing : format(current(dir), true, bits))
  const usage = (dir, mbps) =>
    current(dir) == null || !(mbps > 0) ? missing : percent((current(dir) * 8) / (mbps * 1e6))
  const period = (p) =>
    p?.covered > 0 && Number.isFinite(p.down) && Number.isFinite(p.up)
      ? [format(p.down + p.up), '已记录 ' + duration(p.covered)]
      : [missing, '暂无覆盖记录']
  const issues = info?.issues
  const events = info?.events?.slice().sort((a, b) => b.at - a.at)
  const rtt = info?.signals?.['quality.rtt']
  const health = issues?.length
    ? issues.length + ' 项异常'
    : issues && Object.keys(info?.signals || {}).length
      ? '未发现异常'
      : missing
  return {
    live: ['↓ ' + speed('down'), '↑ ' + speed('up')],
    today: period(info?.today),
    month: period(info?.month),
    online: [info?.online ?? missing, '台设备'],
    usage: ['↓ ' + usage('down', info?.downMbps), '↑ ' + usage('up', info?.upMbps)],
    health: [
      health,
      issues?.length
        ? privacy
          ? '问题详情已隐藏'
          : issues[0].message
        : Number.isFinite(rtt)
          ? '往返延迟 ' + rtt + ' ms'
          : '暂无延迟记录'
    ],
    events: events?.length
      ? [stamp(events[0].at, 'hm'), privacy ? '事件详情已隐藏' : events[0].message]
      : [missing, events ? '暂无事件' : '暂无记录'],
    alerts: [info?.activeAlerts ?? missing, '条未恢复告警']
  }
}
export function overview(s, d) {
  const values = cardValues(d, s.info, s.bits, s.privacy)
  const root = $('overview-cards')
  const html = s.order
    .filter((id) => !s.hidden.includes(id))
    .map((id) => {
      const [title, glyph] = cards[id]
      const [value, note] = values[id]
      const view = { online: 'devices', alerts: 'alerts', health: 'quality' }[id]
      const action =
        id === 'events' && !s.privacy && s.info?.events?.length
          ? 'data-action="events"'
          : view && (s.available.has(view) || view === 'devices')
            ? 'data-view="' + view + '"'
            : ''
      const tag = action ? 'button' : 'div'
      return `<${tag} class="overview-item" data-card="${id}" ${action}><span>${icon(glyph)}${title}</span><strong>${esc(value)}</strong><small title="${esc(note)}">${esc(note)}</small></${tag}>`
    })
    .join('')
  if (root._html !== html) {
    const focus = root.contains(document.activeElement) && document.activeElement.dataset.card
    root.innerHTML = html
    root._html = html
    if (focus) root.querySelector('[data-card="' + focus + '"]')?.focus({ preventScroll: true })
  }
  root.hidden = !html
}
