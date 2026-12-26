import { saveConfig, showWarning } from './config-feedback.js'
import { esc, format, stamp } from '../lib.js'

const metrics = {
  bytes: '累计流量',
  rate: '持续带宽',
  deviation: '小时流量增幅 · %',
  offline: '指定设备离线',
  'device.new': '发现新设备',
  'quality.wanDown': 'WAN 断线',
  'quality.redials': '近一小时接口重连次数（估计）',
  'quality.pppoeRedials': '近一小时 PPPoE 重拨次数（确认）',
  'quality.publicIPChanged': '公网地址变化（确认）',
  'wan.ip': '接口地址变化',
  'quality.ipv6Down': 'IPv6 不可用',
  'quality.rtt': '延迟 · ms',
  'quality.jitter': '抖动 · ms',
  'quality.lossPct': '丢包率 · %',
  'quality.dnsDown': 'DNS 故障',
  'system.storagePct': '存储占用 · %',
  'system.storeFailed': '持久化失败',
  'system.collectorFailed': '采集异常'
}
const levels = { info: '提示', warning: '警告', critical: '严重' }
const channels = {
  webhook: 'Webhook',
  bark: 'Bark',
  telegram: 'Telegram',
  gotify: 'Gotify',
  ha: 'Home Assistant',
  smtp: 'SMTP'
}
const fields = {
  webhook: ['url'],
  bark: ['url', 'token'],
  telegram: ['token', 'chat'],
  gotify: ['url', 'token'],
  ha: ['url', 'token'],
  smtp: ['url', 'from', 'to', 'password']
}
const labels = {
  url: '完整 HTTPS 地址',
  from: '发件邮箱兼登录名',
  to: '收件邮箱',
  password: '授权密码',
  token: '令牌',
  chat: '会话 ID'
}
const action = (k, label, id = '', ref = '') =>
  `<button type="button" data-action="${k}" data-id="${esc(id)}"${ref ? ` data-incident-ref="${esc(ref)}"` : ''}>${label}</button>`
const input = (key, label, value, type = 'text', attrs = '') =>
  `<label>${label}<input name="${key}" type="${type}" autocomplete="off" value="${esc(value)}" ${attrs}></label>`
const select = (key, label, value, opts) =>
  `<label>${label}<select name="${key}">${Object.entries(opts)
    .map(([k, v]) => `<option value="${esc(k)}" ${k === value ? 'selected' : ''}>${esc(v)}</option>`)
    .join('')}</select></label>`
const num = (k, l, v, min, max) => input(k, l, v, 'number', `required min="${min}" max="${max}"`)
const toggle = (v) => select('enabled', '状态', String(!!v), { false: '关闭', true: '启用' })
const units = { B: 1, KiB: 1024, MiB: 1024 ** 2, GiB: 1024 ** 3, TiB: 1024 ** 4 }
const isEvent = (k) => ['device.new', 'wan.ip', 'quality.publicIPChanged'].includes(k)
const isTraffic = (k) => ['bytes', 'rate'].includes(k)
function condition(v = {}) {
  const size = v.threshold ?? 1
  const unit =
    (isTraffic(v.metric) &&
      Object.keys(units)
        .reverse()
        .find((k) => size >= units[k] && Number.isInteger(size / units[k]))) ||
    'B'
  return `<div class="al-condition al-grid">${select('metric', '指标', v.metric || 'quality.wanDown', metrics)}
 ${input('threshold', '达到阈值', size / units[unit], 'number', 'required step="any" min="0" max="1000000000000000000"')}
 ${select('unit', '单位', unit, Object.fromEntries(Object.keys(units).map((k) => [k, k])))}
 ${select('direction', '方向', v.direction || 'total', { total: '上下行合计', up: '上行', down: '下行' })}
 ${select('window', '周期', v.window || 'day', { day: '今天', week: '本周', month: '本月', '24h': '滚动 24 小时', '30d': '滚动 30 天' })}
 ${action('removeCondition', '移除条件')}<p class="al-hint"></p></div>`
}
function rule(v) {
  return `<details class="al-rule" data-id="${esc(v.id)}" ${v.name ? '' : 'open'}><summary>${esc(v.name || '新规则')}</summary>
 <div class="al-grid">${input('name', '规则名称', v.name, 'text', 'required maxlength="96"')}${toggle(v.enabled)}
 ${input('target', '目标', v.target || 'wan', 'text', 'required maxlength="98"')}
 ${select('level', '级别', v.level || 'warning', levels)}
 ${select('any', '匹配方式', String(!!v.any), { false: '全部满足', true: '任一满足' })}
 ${num('count', '连续次数', v.count ?? 1, 1, 720)}
 ${num('duration', '持续秒数', v.duration ?? 0, 0, 86400)}
 ${num('cooldown', '冷却秒数', v.cooldown ?? 300, 0, 604800)}</div>
 <div class="al-conditions">${(v.conditions || [{}]).map(condition).join('')}</div>
 <div class="al-actions">${action('addCondition', '添加条件')}${action('delete', '删除规则')}</div></details>`
}
function channel(kind, v = {}) {
  const help =
    kind === 'telegram'
      ? '<p id="al-chat-hint">私聊请先向机器人发送 /start，再填这段对话的数字 ID（chat.id）。群聊请先添加机器人，填写群 ID 并保留负号。公开频道可填 @频道用户名，机器人须有发消息权限。填写后先保存，再测试。</p>'
      : ''
  return `<details class="al-channel" data-id="${kind}" data-enabled="${!!v.enabled}"><summary>${channels[kind]} · ${v.enabled ? '已启用' : '关闭'}</summary><div class="al-grid">${toggle(v.enabled)}
 ${fields[kind]
   .map((k) => {
     let label = labels[k]
     if (k === 'url' && kind === 'smtp') label = 'smtps://主机:端口'
     if (k === 'url' && ['gotify', 'bark'].includes(kind)) label = 'HTTPS 服务根地址'
     if (k === 'token' && kind === 'bark') label = '设备码'
     const secret = ['url', 'password', 'token'].includes(k)
     return input(
       k,
       label,
       secret && v[k] ? '********' : v[k] || '',
       secret ? 'password' : 'text',
       'maxlength="2048"' +
         (k === 'chat'
           ? ' aria-describedby="al-chat-hint" pattern="-?[0-9]+|@[a-zA-Z0-9_]+" title="填写聊天数字 ID，保留群组负号，或填写公开频道的 @用户名"'
           : '') +
         (kind === 'telegram' && v.enabled ? ' required' : '')
     )
   })
   .join('')}</div>${help}${v.enabled ? action('test', '测试已保存的渠道', kind) : ''}</details>`
}
const all = (node, s) => [...node.querySelectorAll(s)]
const field = (node, k) => node.querySelector('[name="' + k + '"]')
const value = (node, k) => field(node, k).value
function adaptRule(row) {
  const items = all(row, '.al-condition')
  const pulse = items.some((item) => isEvent(value(item, 'metric')))
  for (const name of ['target', 'count', 'duration', 'any']) {
    const input = field(row, name)
    input.disabled = pulse
    input.parentElement.hidden = pulse
  }
  row.querySelector('[data-action=addCondition]').disabled = pulse || items.length >= 6
  const parts = items.map((item) => {
    const metric = field(item, 'metric')
    for (const option of metric.options) if (isEvent(option.value)) option.disabled = items.length > 1
    item.querySelector('[data-action=removeCondition]').disabled = items.length === 1
    const suffix = ['window', 'direction'].flatMap((name) => {
      const el = field(item, name)
      return el.disabled ? [] : [el.selectedOptions[0].textContent]
    })
    const threshold = field(item, 'threshold')
    if (!threshold.disabled)
      suffix.push(
        '≥ ' +
          threshold.value +
          (isTraffic(metric.value) ? ' ' + field(item, 'unit').selectedOptions[0].textContent : '')
      )
    return [metrics[metric.value], ...suffix].join(' ')
  })
  const summary = row.querySelector('summary')
  summary.textContent = value(row, 'name').trim() || '新规则'
  const detail = document.createElement('span')
  detail.textContent = [
    value(row, 'enabled') === 'true' ? '启用' : '关闭',
    levels[value(row, 'level')],
    value(row, 'metric') === 'device.new' ? '任意新设备' : pulse ? 'wan' : value(row, 'target'),
    parts.join(value(row, 'any') === 'true' ? ' 或 ' : ' 且 ')
  ].join(' · ')
  summary.append(detail)
}
function adapt(node) {
  const k = value(node, 'metric')
  const unit = field(node, 'unit')
  for (const opt of unit.options) opt.textContent = opt.value + (k === 'rate' ? '/s' : '')
  const threshold = field(node, 'threshold')
  threshold.max = ['quality.lossPct', 'system.storagePct'].includes(k)
    ? 100
    : 1e18 / (isTraffic(k) ? units[unit.value] : 1)
  node.querySelector('.al-hint').textContent = isEvent(k)
    ? k === 'device.new'
      ? '发现新设备即触发。未开启通知脱敏时，外部渠道会发送设备的完整 MAC 地址。'
      : k === 'quality.publicIPChanged'
        ? '需先配置公网地址探测。仅在确认地址变化时触发，通知不含探测标识或地址。'
        : '接口地址变化即触发，不代表公网出口变化。通知只标识接口，不发送 IP 地址。'
    : {
        bytes: '每分钟检查一次，按已采集的流量累计。',
        deviation: '最近一小时与前一小时比较，两段各需至少 90% 的采集覆盖。',
        rate: '按每次采样计算，可配合连续次数和持续秒数使用。',
        offline: '请在目标中填写 d: 和设备的小写 MAC 地址。',
        'quality.pppoeRedials': '只统计近一小时确认的 PPPoE 重拨。缺少证据时不判断。',
        'quality.redials': '按接口状态与运行时间估计近一小时的重连次数，包含非 PPPoE 接口。',
        'quality.lossPct': '按探测失败比例计算，范围为 0 到 100%。'
      }[k] || '单独使用网络质量或系统条件时，目标填 wan。'
  for (const [name, show] of Object.entries({
    unit: isTraffic(k),
    direction: ['bytes', 'rate', 'deviation'].includes(k),
    window: k === 'bytes',
    threshold: [
      'bytes',
      'rate',
      'deviation',
      'quality.rtt',
      'quality.lossPct',
      'quality.redials',
      'quality.pppoeRedials',
      'quality.jitter',
      'system.storagePct'
    ].includes(k)
  })) {
    const el = field(node, name)
    el.disabled = !show
    el.parentElement.hidden = !show
  }
}
function serialize(form, extensions) {
  const rules = all(form, '.al-rule').map((n) => {
    const conditions = all(n, '.al-condition').map((c) => {
      const metric = value(c, 'metric')
      const v = {
        metric,
        threshold: field(c, 'threshold').disabled
          ? 1
          : Number(value(c, 'threshold')) * (isTraffic(metric) ? units[value(c, 'unit')] : 1)
      }
      for (const key of ['window', 'direction']) if (!field(c, key).disabled) v[key] = value(c, key)
      return v
    })
    const pulse = isEvent(conditions[0].metric)
    return {
      id: n.dataset.id,
      name: value(n, 'name').trim(),
      target: pulse ? 'wan' : value(n, 'target').trim(),
      enabled: value(n, 'enabled') === 'true',
      level: value(n, 'level'),
      any: !pulse && value(n, 'any') === 'true',
      count: pulse ? 1 : +value(n, 'count'),
      duration: pulse ? 0 : +value(n, 'duration'),
      cooldown: +value(n, 'cooldown'),
      conditions
    }
  })
  const list = all(form, '.al-channel').map((n) => {
    const kind = n.dataset.id
    const obj = { kind, enabled: value(n, 'enabled') === 'true' }
    for (const k of fields[kind]) obj[k] = value(n, k)
    return obj
  })
  if (list.length + extensions.length > 6) {
    for (let i = list.length - 1; i >= 0 && list.length + extensions.length > 6; i--) {
      const channel = list[i]
      if (!channel.enabled && fields[channel.kind].every((k) => !channel[k])) list.splice(i, 1)
    }
  }
  const extensionRows = all(form, '.al-extension')
  list.push(...extensions.map((c, i) => ({ ...c, enabled: value(extensionRows[i], 'enabled') === 'true' })))
  return {
    maskDevices: value(form, 'maskDevices') === 'true',
    zone: value(form, 'zone').trim(),
    quiet: value(form, 'quiet').trim(),
    rules,
    channels: list
  }
}
function baselineText(state, rule, bits, now) {
  const rows = state.baselines
  const empty = '小时增幅暂无评估数据'
  if (!Array.isArray(rows) || !rows.length)
    return rule?.conditions?.some((c) => c.metric === 'deviation') ? '<p>' + empty + '</p>' : ''
  if (
    !Number.isSafeInteger(state.seen) ||
    state.seen <= 0 ||
    state.seen > 253402300799 ||
    !Number.isSafeInteger(now) ||
    state.seen > now
  )
    return '<p>' + empty + '</p>'
  const directions = { down: '下行', up: '上行', total: '上下行合计' }
  const hour = (rate, seconds) => {
    if (!Number.isInteger(seconds) || seconds < 0 || seconds > 3600) return '未知'
    let speed = '—'
    if (seconds && Number.isFinite(rate) && rate >= 0) {
      const amount = bits ? rate * 8 : rate
      speed =
        amount > 0 && amount < 100
          ? Number(amount.toPrecision(4)) + (bits ? ' bit/s' : ' B/s')
          : format(rate, true, bits)
    }
    return speed + ' · 覆盖 ' + Number((seconds / 36).toFixed(2)) + '%'
  }
  const at = stamp(state.seen)
  return (
    '<div class="al-baseline"><strong>最近评估 · ' +
    esc(at) +
    '</strong>' +
    rows
      .slice(0, 6)
      .map((b) => {
        if (!b || typeof b.direction !== 'string' || !Object.hasOwn(directions, b.direction))
          return '<p>' + empty + '</p>'
        const reason =
          b.reason === 'target'
            ? '目标不可用'
            : b.reason === 'coverage'
              ? '两段覆盖均需达到 90%'
              : b.reason === 'zero_base'
                ? '前一小时均速为零'
                : '数据不足'
        const result =
          !b.reason &&
          [b.previousSeconds, b.currentSeconds].every(
            (s) => Number.isInteger(s) && s >= 3240 && s <= 3600
          ) &&
          Number.isFinite(b.previousRate) &&
          b.previousRate > 0 &&
          Number.isFinite(b.currentRate) &&
          b.currentRate >= 0 &&
          Number.isFinite(b.changePct) &&
          b.changePct >= -100
            ? '实际增幅 ' + Number(b.changePct.toFixed(2)) + '%'
            : '无法评估，' + reason
        return (
          '<p>' +
          directions[b.direction] +
          ' · ' +
          result +
          '<br>最近一小时均速 ' +
          hour(b.currentRate, b.currentSeconds) +
          '<br>前一小时均速 ' +
          hour(b.previousRate, b.previousSeconds) +
          '</p>'
        )
      })
      .join('') +
    '</div>'
  )
}

export async function mount(root, ctx) {
  root.innerHTML =
    '<section class="al-page"><h2>告警中心</h2><div class="al-status" aria-live="polite">正在读取状态…</div><div class="al-config"></div><div class="al-log"></div></section>'
  const page = root.firstElementChild
  const status = page.querySelector('.al-status'),
    log = page.querySelector('.al-log'),
    config = page.querySelector('.al-config')
  let saved,
    version,
    conflict = false,
    access,
    revision = 0,
    busy = false,
    reading = false,
    pending = false,
    seq = 0
  const extensions = () => (saved?.channels || []).filter((c) => !Object.hasOwn(channels, c.kind))
  const names = () => new Map((saved?.rules || []).map((q) => [q.id, q.name]))
  function changed(warning) {
    if ((conflict && !warning) || !saved || ctx.signal?.aborted) return
    conflict = true
    status.innerHTML =
      '<p role="alert"></p>' + action('reload', warning ? '重新读取设置' : '放弃草稿并重新读取')
    status.firstElementChild.textContent =
      warning || '其他会话已修改配置。当前草稿尚未保存，告警操作已暂停。'
    for (const button of all(config, '[data-action=test],.al-save')) button.disabled = true
    ctx.toast(warning || '配置已更改，请重新读取后再操作')
  }
  function render(c) {
    const expected = ctx.writable && !ctx.privacy ? ctx.revision?.('alerts', c) : undefined
    if (ctx.writable && !ctx.privacy && ctx.revision && !expected) throw new Error('unavailable')
    conflict = false
    version = expected
    status.textContent = '正在读取状态…'

    if (!ctx.writable || ctx.privacy) {
      saved = undefined
      config.textContent = ctx.privacy ? '隐私模式已隐藏配置。' : '当前为只读模式。'
      return
    }
    saved = c
    // Keep array positions stable for the platform's masked credentials.
    const order = [
      ...new Set([
        ...(c.channels || []).map((v) => v.kind).filter((k) => Object.hasOwn(channels, k)),
        ...Object.keys(channels)
      ])
    ]
    config.innerHTML = `<form novalidate><fieldset><h3>规则与免打扰</h3>
 <div class="al-grid">${input('zone', '时区', c.zone || ctx.zone || 'Local')}${input('quiet', '免打扰时段，如 22:00-07:00', c.quiet || '')}</div>
 <p>目标可填 wan、d: 加小写 MAC 或 g: 加组名。合并后，成员规则统计整台逻辑设备，拆分后跟随原 MAC。含累计或增幅条件的规则每分钟检查一次，其他非事件规则随采样检查。日、周、月累计条件进入新周期后，尚未触发的规则重新计算连续次数与持续时间。</p>
 <div class="al-rules">${(c.rules || []).map(rule).join('')}</div>${action('add', '添加规则')}
 <h3>通知渠道</h3>
 <p>测试使用上次保存的配置，会立即排队发送。保留星号可沿用原值，清空可删除。</p>
 ${select('maskDevices', '外发通知中的设备标识', String(!!c.maskDevices), { false: '发送完整 MAC 地址', true: '隐藏 MAC 地址' })}
 <p>浏览器隐私模式不改变后台通知。新设备和指定设备通知默认包含完整 MAC 地址。隐藏后仍会发送规则名称和组名，请避免在名称中填写私人信息。</p>
 ${extensions()
   .map(
     (ch) =>
       `<div class="al-extension al-grid" data-extension="${esc(ch.kind)}" data-enabled="${!!ch.enabled}"><strong>${esc(ch.kind)} · ${ch.enabled ? '已启用' : '关闭'}</strong>${toggle(ch.enabled)}</div>`
   )
   .join('')}
 ${order
   .map((k) =>
     channel(
       k,
       c.channels?.find((v) => v.kind === k)
     )
   )
   .join('')}
 <button class="al-save" type="submit">保存全部设置</button></fieldset></form>`
    all(config, '.al-condition').forEach(adapt)
    all(config, '.al-rule').forEach(adaptRule)
  }
  async function load() {
    if (!ctx.writable || ctx.privacy) {
      render({})
      return
    }
    const ticket = ++revision
    try {
      const c = await ctx.config('alerts')
      if (ticket === revision && !ctx.signal?.aborted) render(c || {})
    } catch {
      if (ticket !== revision || ctx.signal?.aborted) return
      if (conflict) return ctx.toast('配置读取失败，请重试')
      config.innerHTML = '配置读取失败。' + action('reload', '重试')
    }
  }
  async function refresh() {
    const mode = ctx.privacy ? 'private' : ctx.writable ? 'write' : 'read'
    if (reading && access === mode) {
      pending = true
      return
    }
    const ticket = ++seq
    if (access !== mode) {
      access = mode
      ++revision
      saved = undefined
      version = undefined
      conflict = false
      status.textContent = '正在读取状态…'
      log.replaceChildren()
      config.replaceChildren()
      await load()
      if (ctx.signal?.aborted || ticket !== seq) return
    }
    if (reading || conflict) return
    reading = true
    pending = false
    const editor = saved
    try {
      const expected = version
      // Each read can be consistent on its own but straddle a configuration change.
      const read = async (method) => {
        const result = await ctx.read(method, {})
        if (expected && result.revision != null && result.revision !== expected)
          throw new Error('config_changed')
        return result
      }
      const [s, h] = await Promise.all([read('alerts.status'), read('alerts.history')])
      if (ctx.signal?.aborted || ticket !== seq) return
      if (conflict || editor !== saved) return
      if (expected && s.revision == null) {
        // Older gateways omit the status revision. Do not replace the editor.
        const current = (await ctx.read('config.get', { module: 'alerts' })).revision
        if (ctx.signal?.aborted || ticket !== seq || conflict || editor !== saved) return
        if (current !== expected) return changed()
      }
      const n = names(),
        entries = Object.entries(s.states)
      status.innerHTML =
        `<h3>${esc(s.active)} 条活动告警</h3><p>已发送 ${esc(s.sent)} · 失败 ${esc(s.failed)} · 未投递 ${esc(s.dropped)}</p>` +
        (ctx.privacy
          ? ''
          : Object.entries(s.channels || {})
              .map(
                ([kind, c]) =>
                  `<p>${esc(Object.hasOwn(channels, kind) ? channels[kind] : kind)} · 已发送 ${esc(c.sent)} · 失败 ${esc(c.failed)} · 未投递 ${esc(c.dropped)}</p>`
              )
              .join('')) +
        (entries
          .map(([id, v]) => {
            const muted = v.mute > ctx.now
            return `<div class="al-row"><span>${ctx.privacy ? '规则' : esc(n.get(id) || id)} · ${v.active ? (v.ack ? '已确认' : '告警中') : v.hits ? '持续观察' : '未触发'}${muted ? ' · 静默至 ' + stamp(v.mute) : ''}</span>${saved && ctx.writable && !ctx.privacy ? '<div class="al-actions">' + (v.active && !v.ack && typeof v.incidentRef === 'string' && v.incidentRef ? action('ack', '确认', id, v.incidentRef) : '') + action(muted ? 'unmute' : 'mute', muted ? '解除静默' : '静默 1 小时', id) + '</div>' : ''}${
              ctx.privacy
                ? ''
                : baselineText(
                    v,
                    saved?.rules?.find((q) => q.id === id),
                    ctx.bits,
                    ctx.now
                  )
            }</div>`
          })
          .join('') || '暂无启用的规则')
      log.innerHTML =
        '<h3>最近记录</h3>' +
        (h.alerts
          .map(
            (v) =>
              `<div class="al-row"><strong>${esc(levels[v.level])} · ${ctx.privacy ? (v.kind === 'recover' ? '恢复' : '触发') : esc(v.message)}</strong><span>${stamp(v.at)} ${ctx.privacy ? '' : esc(v.key)} ${v.dropped ? '· 通知未投递' : v.suppressed ? '· 已抑制通知' : ''}</span></div>`
          )
          .join('') || '暂无告警记录')
    } catch (err) {
      if (ticket === seq && !conflict && editor === saved && !ctx.signal?.aborted) {
        if (err?.message === 'config_changed' && saved) return changed()
        status.innerHTML = '状态读取失败。' + action('refresh', '重试')
        log.textContent = ''
      }
    } finally {
      reading = false
      if ((pending || ticket !== seq) && !ctx.signal?.aborted) void refresh()
    }
  }
  page.onchange = (e) => {
    const ch = e.target.closest('.al-channel, .al-extension')
    if (ch && e.target.name === 'enabled') {
      const enabled = e.target.value === 'true'
      const draft = e.target.value !== ch.dataset.enabled
      const label = draft ? (enabled ? '启用' : '关闭') + '（待保存）' : enabled ? '已启用' : '关闭'
      const name = ch.dataset.extension ?? channels[ch.dataset.id]
      ch.querySelector('summary, strong').textContent = name + ' · ' + label
      if (ch.dataset.id === 'telegram') {
        for (const input of all(ch, 'input')) input.required = enabled
      }
      return
    }
    const row = e.target.closest('.al-rule')
    if (!row) return
    if (['metric', 'unit'].includes(e.target.name)) adapt(e.target.closest('.al-condition'))
    adaptRule(row)
  }
  page.onclick = async (e) => {
    const b = e.target.closest('button[data-action]')
    if (!b || busy || ctx.signal?.aborted || !page.contains(b)) return
    const { action: k, id } = b.dataset
    if (k === 'refresh') return refresh()
    if (!ctx.writable || ctx.privacy) return
    const rules = config.querySelector('.al-rules'),
      row = b.closest('.al-rule')
    if (k === 'reload') {
      await load()
      return refresh()
    }
    if (conflict || !saved) return
    if (k === 'add') {
      if (rules.children.length >= 32) return ctx.toast('最多 32 条规则')
      rules.insertAdjacentHTML('beforeend', rule({ id: 'r' + Date.now().toString(36) }))
      adapt(rules.lastElementChild.querySelector('.al-condition'))
      adaptRule(rules.lastElementChild)
      field(rules.lastElementChild, 'name').focus()
      return
    }
    if (k === 'delete') {
      row.remove()
      return
    }
    if (k === 'addCondition') {
      const list = row.querySelector('.al-conditions')
      if (list.children.length >= 6) return ctx.toast('每条规则最多 6 个条件')
      list.insertAdjacentHTML('beforeend', condition())
      adapt(list.lastElementChild)
      adaptRule(row)
      return
    }
    if (k === 'removeCondition') {
      if (all(row, '.al-condition').length === 1) return ctx.toast('请至少保留一个条件')
      b.closest('.al-condition').remove()
      adaptRule(row)
      return
    }
    busy = true
    const editor = saved
    try {
      const args =
        k === 'test'
          ? { kind: id }
          : k === 'ack'
            ? { id, incidentRef: b.dataset.incidentRef }
            : { id, seconds: k === 'mute' ? 3600 : 0 }
      if (version) args.revision = version
      await ctx.write('alerts.' + (k === 'unmute' ? 'mute' : k), args)
      ctx.toast(k === 'test' ? '测试已排队，请查看发送统计' : '状态已更新')
      await refresh()
    } catch (err) {
      if (editor !== saved || ctx.signal?.aborted) return
      if (err?.message === 'config_changed') return changed()
      if ((err?.code || err?.message) === 'state_not_saved') {
        // The gateway only snapshots after the action succeeds. Never replay it.
        ctx.toast(
          k === 'test'
            ? '测试通知已排队，请勿重复发送。状态未写入存储，重启后统计可能丢失。'
            : '操作已生效，但状态未写入存储，重启后可能丢失。请核对告警状态。'
        )
        await refresh()
        return
      }
      if (err?.message === 'incident_changed') {
        b.disabled = true
        ctx.toast('本次告警已结束或已重新触发，请核对最新状态。')
        return refresh()
      }
      ctx.toast('操作失败，请检查规则或渠道状态')
    } finally {
      busy = false
    }
  }
  page.onsubmit = async (e) => {
    e.preventDefault()
    if (
      !saved ||
      conflict ||
      !ctx.writable ||
      ctx.privacy ||
      busy ||
      ctx.signal?.aborted ||
      !config.contains(e.target)
    )
      return
    const form = e.target,
      invalid = form.querySelector('input:invalid')
    if (invalid) {
      const details = invalid.closest('details')
      if (details) details.open = true
      invalid.reportValidity()
      return
    }
    const data = serialize(form, extensions())
    if (data.channels.length > 6) return ctx.toast('最多保存 6 个渠道，请清空不再使用的渠道')
    for (const [i, q] of data.rules.entries()) {
      let problem = ''
      if (!q.name || new TextEncoder().encode(q.name).length > 96) problem = '名称需填写且不能超过 96 字节'
      const mac = /^d:([a-f0-9]{2}:){5}[a-f0-9]{2}$/.test(q.target)
      if (
        !mac &&
        q.target !== 'wan' &&
        (!/^g:.+/.test(q.target) || new TextEncoder().encode(q.target.slice(2)).length > 96)
      )
        problem = '请填写有效目标'
      if (q.target !== 'wan' && q.conditions.every((c) => /^(quality|system)\./.test(c.metric)))
        problem = '仅使用网络质量或系统指标时，目标须填 wan'
      for (const c of q.conditions) {
        if (
          isEvent(c.metric) &&
          (q.target !== 'wan' || q.count !== 1 || q.duration || q.conditions.length !== 1)
        )
          problem = '事件需单独设置，目标为 wan，连续 1 次，持续 0 秒'
        if (!(c.threshold > 0 && c.threshold <= 1e18)) problem = '阈值必须大于零，换算后不能超过 10¹⁸'
        if (c.metric === 'offline' && !mac) problem = '离线条件需要指定设备'
        if (['quality.lossPct', 'system.storagePct'].includes(c.metric) && c.threshold > 100)
          problem = '百分比不能超过 100'
      }
      if (problem) {
        const row = all(form, '.al-rule')[i]
        row.open = true
        row.scrollIntoView({ block: 'nearest' })
        return ctx.toast('规则 ' + (i + 1) + ' · ' + problem)
      }
    }
    busy = true
    form.firstElementChild.disabled = true
    try {
      const ticket = ++revision
      const { next, warning } = await saveConfig(ctx, 'alerts', data, version)
      if (ticket !== revision || ctx.signal?.aborted) return
      if (!next && warning) {
        config.replaceChildren()
        return changed(warning)
      }
      render(next)
      if (warning && saved) showWarning(config.querySelector('form'), warning)
      ctx.toast(warning || '设置已保存')
      await refresh()
    } catch (err) {
      if (ctx.signal?.aborted || !config.contains(form)) return
      if (err?.message === 'config_changed') return changed()
      ctx.toast('保存失败，请检查目标、阈值、时区及渠道字段')
    } finally {
      busy = false
      form.firstElementChild.disabled = false
    }
  }
  // The shell serializes returned promises. Never keep an access-mode
  // change waiting for an earlier request. Coalesce reads inside this page.
  ctx.refresh(async () => {
    void refresh()
  })
  void refresh()
}
