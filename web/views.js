export const views = [
  ['overview', 'gauge', '网络总览', '总览'],
  ['devices', 'monitor-smartphone', '终端设备', '终端'],
  ['interfaces', 'ethernet-port', '网络接口', '接口'],
  ['analytics', 'chart-line', '流量分析'],
  ['services', 'network', '网络服务'],
  ['quality', 'activity', '网络质量'],
  ['alerts', 'bell', '告警中心'],
  ['diagnostics', 'cpu', '网络诊断'],
  ['settings', 'settings', '系统设置'],
  ['integrations', 'cable', '外部集成']
]
export function resolveRoute(hash) {
  const [name, raw] = hash.slice(1).split('/')
  const view = views.some(([v]) => v === name) ? name : 'overview'
  let key = ''
  try {
    key = decodeURIComponent(raw || '')
  } catch {}
  if (!/^[a-zA-Z0-9_.:-]{1,128}$/.test(key)) key = ''
  const external = views.slice(3).some(([v]) => v === view)
  const target = external
    ? key
    : view === 'devices'
      ? key.startsWith('d:')
        ? key
        : 'devices'
      : view === 'interfaces' && key.startsWith('i:')
        ? key
        : 'wan'
  return { view, target, external }
}
