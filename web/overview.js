import { $, esc, format, icon, numeric, percent, stamp, duration } from './lib.js'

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
const eventLabels = new Map([
  ['device.online:online', '设备上线'],
  ['device.offline:offline', '设备离线'],
  ['wan.up:wan.up', '外网已连接'],
  ['wan.down:wan.down', '外网已断开'],
  ['wan.redial:wan.redial', '外网接口重新连接'],
  ['quality.publicIPChanged:quality.publicIPChanged', '公网地址已确认变化'],
  ['wan.ip:wan.ip', '接口地址变化'],
  ['speed.complete:complete', '测速完成'],
  ['speed.complete:incomplete', '测速未完成'],
  ['quality.change:up', '探测恢复正常'],
  ['quality.change:down', '探测失败'],
  ['nikki.up:Mihomo controller recovered', 'Mihomo 控制器已恢复'],
  ['nikki.down:Mihomo controller unavailable', 'Mihomo 控制器不可用']
])

export function overviewEvent(event) {
  const { kind, message } = event
  return { ...event, message: eventLabels.get(kind + ':' + message) ?? (message || kind) }
}

const missing = '—'
function primaryIssue(issues) {
  const score = (issue) =>
    (issue.level === 'critical' ? 6 : issue.level === 'info' ? 0 : 3) +
    (issue.code === 'migration.recoveryRequired' ? 2 : issue.code === 'migration.failed' ? 1 : 0)
  return issues?.reduce((best, v) => (!best || score(v) > score(best) ? v : best), null)
}
export function healthTarget(issues) {
  const code = primaryIssue(issues)?.code || ''
  if (!code || code.startsWith('quality.')) return 'quality'
  if (code.startsWith('nikki.')) return 'integrations'
  if (/^(?:migration\.|state\.|backup\.|(?:store|quota|damaged|legacy|budget|clock)$)/.test(code))
    return 'settings'
  return 'diagnostics'
}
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
  const issue = primaryIssue(issues)
  const failures = issues?.filter((v) => v.level !== 'info').length
  const health = issues?.length
    ? failures
      ? failures + ' 项异常'
      : issues.length + ' 项提示'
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
          : issue.message
        : Number.isFinite(rtt)
          ? '往返延迟 ' + numeric(rtt, 1) + ' ms'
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
      const view = { online: 'devices', alerts: 'alerts', health: healthTarget(s.info?.issues) }[id]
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
