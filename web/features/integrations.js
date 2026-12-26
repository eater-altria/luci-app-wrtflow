import { saveConfig, showWarning } from './config-feedback.js'
import { esc, format, stamp } from '../lib.js'

const groups = {
  traffic: '流量和速率',
  devices: '在线终端数',
  quality: '网络质量',
  alerts: '活跃告警',
  system: '采集与存储',
  nikki: '控制器状态与连接数'
}
const channels = { mqtt: 'MQTT', nikki: 'Nikki / Mihomo', influx: 'InfluxDB', webhook: 'Webhook' }
const hints = {
  mqtt: '填写 mqtts://主机:端口。仅使用本机独占的设备 ID，清理会删除该 ID 的已记录及所选主题。取消自动发现后仍会发布指标。迁移或关闭前请保持原地址、ID 和 MQTT 启用状态，勾选清理并保存。等显示清理完成后，再取消清理并关闭或迁移。',
  nikki: '填写控制器根地址。令牌使用 Bearer 认证，仅查询连接和代理列表。',
  influx: '填写 v2 写入地址，包含 org 和 bucket。使用 Token 认证，发送所选指标和事件。',
  webhook: '以 JSON 发送事件编号、时间、类型和级别，可选 Bearer 令牌。'
}
const entries = Object.entries
const count = (n) => (Number.isSafeInteger(n) && n >= 0 ? n : '—')
const card = (title, content) => `<section><h3>${title}</h3>${content}</section>`
const check = (name, label, on) =>
  `<label class="wi-check"><input type="checkbox" name="${name}" ${on === true ? 'checked' : ''}>${label}</label>`
const field = (name, label, val, secret = false, max = 2048) =>
  `<label>${label}<input type="${secret ? 'password' : 'text'}" autocomplete="${secret ? 'new-password' : 'off'}" spellcheck="false" maxlength="${max}" name="${name}" value="${esc(typeof val === 'string' ? val : '')}"></label>`
function fields(c) {
  const selection = entries(groups)
    .map(([k, v]) => check('metric_' + k, v, c.metrics?.includes(k) ?? true))
    .join('')
  return (
    card(
      '指标导出',
      check('prometheus', '开放 Prometheus 指标', c.prometheus) +
        '<p>下列选择同时用于 Prometheus、MQTT 和 InfluxDB。对外发送的指标可能包含终端标识。</p><div class="wi-options">' +
        selection +
        '</div>' +
        field('entities', '流量对象（逗号分隔，最多 32 个）', c.entities?.join(', ') ?? 'wan', false, 768) +
        '<p>填写 wan、i:接口名或 d:小写 MAC。仅在已知时导出采样值。</p>'
    ) +
    entries(channels)
      .map(([k, label]) => {
        const v = c[k] ?? {}
        return card(
          label,
          check(k, '启用' + label, v.enabled) +
            '<p>' +
            hints[k] +
            '</p>' +
            field(k + 'URL', '服务地址', v.url, true) +
            (k === 'mqtt'
              ? field('id', '设备 ID', v.id ?? 'wrtflow', false, 32) +
                field('username', '用户名', v.username, false, 128) +
                field('password', '密码', v.password, true, 512) +
                check('discovery', 'Home Assistant 自动发现', v.discovery) +
                check('cleanup', '清空代理上的保留数据并暂停发布', v.cleanup)
              : field(k + 'Token', '令牌', v.token, true, 1024))
        )
      })
      .join('')
  )
}
function collect(form) {
  const f = new FormData(form)
  const entities = f
    .get('entities')
    .split(',')
    .map((k) => k.trim())
  const metrics = Object.keys(groups).filter((k) => f.has('metric_' + k))
  const c = { prometheus: f.has('prometheus'), entities, metrics }
  if (
    !metrics.length ||
    entities.length > 32 ||
    new Set(entities).size !== entities.length ||
    entities.some((k) => !/^(wan|i:[A-Za-z0-9_.-]{1,15}|d:([0-9a-f]{2}:){5}[0-9a-f]{2})$/.test(k))
  )
    throw Error()
  for (const k of Object.keys(channels)) {
    const url = f.get(k + 'URL')
    if (url !== '********' && (url || f.has(k))) {
      const u = new URL(url)
      if (
        u.username ||
        u.password ||
        u.hash ||
        (k === 'mqtt'
          ? !['mqtt:', 'mqtts:'].includes(u.protocol) || !u.port
          : !['http:', 'https:'].includes(u.protocol))
      )
        throw Error()
    }
    c[k] = {
      enabled: f.has(k),
      url,
      ...(k === 'mqtt'
        ? {
            id: f.get('id'),
            username: f.get('username'),
            password: f.get('password'),
            discovery: f.has('discovery'),
            cleanup: f.has('cleanup')
          }
        : { token: f.get(k + 'Token') })
    }
  }
  if (!/^[A-Za-z0-9_-]{1,32}$/.test(c.mqtt.id) || (c.mqtt.password && !c.mqtt.username)) throw Error()
  if (!c.mqtt.enabled) c.mqtt.cleanup = false
  return c
}
function summary(data, c, privacy) {
  const line = (label, val) => `<div class="wi-line"><span>${label}</span><strong>${val}</strong></div>`
  let html = line('Prometheus', c.prometheus ? '已启用' : '关闭')
  for (const [k, label] of entries({ ...channels, influxEvents: 'InfluxDB 事件' })) {
    const st = data.status?.[k]
    html += line(
      label,
      !c[k === 'influxEvents' ? 'influx' : k]?.enabled
        ? '关闭'
        : !st
          ? '等待数据'
          : (k === 'nikki' && data.nikki?.issue ? '数据异常' : st.ok === true ? '成功' : '失败') +
            ' · ' +
            (Number.isFinite(st.at) ? stamp(st.at) : '—')
    )
  }
  html += line('发现主题', count(data.pending)) + line('队列已丢弃事件', count(data.dropped))
  for (const [key, name] of entries({ webhook: 'Webhook', influxEvents: 'InfluxDB' })) {
    const d = data.outputs?.[key]
    if (d && c[key === 'webhook' ? 'webhook' : 'influx']?.enabled)
      html += line(
        name + ' 事件',
        '排队 ' + count(d.queued) + ' · 失败 ' + count(d.failed) + ' · 丢弃 ' + count(d.dropped)
      )
  }
  if (data.archived > 0 && Number.isSafeInteger(data.archiveLimit)) {
    html += line('MQTT 已归档范围', count(data.archived) + ' / ' + count(data.archiveLimit))
    if (data.archiveBlocked === true) html += '<p>归档已满，已暂停连接、发布和清理。请先释放一个范围。</p>'
    html +=
      '<p>核查归档时，关闭 MQTT，填写原代理地址与设备 ID 后保存。确认空清单不会连接代理。仍有主题时，请先核实归属，再启用原代理并清理。</p>'
    if (!c.mqtt?.enabled && c.mqtt?.url)
      html += line(
        '当前地址与设备 ID',
        data.scopeKnown === true ? '已匹配，已记录 ' + count(data.scopeTopics) + ' 个主题' : '未匹配清单'
      )
  }
  if (c.mqtt?.cleanup && !data.archiveBlocked)
    html += line(
      'MQTT 清理',
      data.cleaned === true
        ? data.cleanupPartial
          ? '仅清理已知主题，请核查原代理上的历史数据'
          : '清理完成'
        : '尚未完成，请保留原配置'
    )
  if (c.mqtt?.enabled && data.cleanupPartial === true)
    html += '<p>历史主题清单不完整。请在原代理上核查设备 ID，手动处理遗留的保留消息。</p>'
  let out = card('最近一次传输', html)
  if (!c.nikki?.enabled) return out
  const v = data.nikki
  let body =
    line(
      '本机 Nikki 实例',
      data.localRunning === true ? '运行中' : data.localRunning === false ? '已停止' : '未知'
    ) +
    '<p>控制器可位于其他主机。本机实例状态独立显示。仅统计当前活跃连接自建立以来的字节，未包含已结束或绕过内核的连接。节点、组与路径会重叠，不计入 WAN。</p>'
  if (!v) body += '<p>暂无控制器数据，请检查地址、令牌和连接。</p>'
  else {
    const issue = new Map([
      ['http', '控制器返回 HTTP 错误'],
      ['auth', '认证失败，请检查令牌'],
      ['limit', '响应超出解析上限'],
      ['invalid', '控制器响应格式异常'],
      ['unreachable', '无法读取代理列表']
    ])
    if (issue.has(v.issue)) body += '<p>' + issue.get(v.issue) + '</p>'
    body += line('活跃连接', v.unknown ? '未知' : count(v.active))
    if (v.unknown && v.active > 0) body += line('已确认的连接', count(v.active))
    if (v.partial) body += '<p>部分数据缺失或已截断。</p>'
    const labels = new Map([
      ['direct', '直连'],
      ['proxy', '代理'],
      ['unknown', '未知']
    ])
    for (const row of v.rows.slice(0, 131)) {
      const label =
        row.kind === 'route'
          ? (labels.get(row.name) ?? '未知')
          : (row.kind === 'node' ? '节点' : '策略组') + ' · ' + (privacy ? '已隐藏' : esc(row.name))
      const bytes = (n) => (count(n) === '—' ? '—' : format(n))
      body +=
        line(
          label,
          count(row.active) +
            ' 条 · ' +
            (row.delay > 0 && Number.isFinite(row.delay) ? row.delay + ' ms' : '延迟未知')
        ) +
        '<p>下载 ' +
        bytes(row.down) +
        ' · 上传 ' +
        bytes(row.up) +
        '</p>'
    }
    if (!v.rows.length && !v.unknown && v.active === 0) body += '<p>当前没有活跃连接。</p>'
  }
  return out + card('Mihomo 观测范围', body)
}
export async function mount(root, ctx) {
  root.innerHTML =
    '<div class="wi-panel"><div role="status">正在读取集成状态…</div><form hidden autocomplete="off"><fieldset></fieldset><p>建议使用 TLS。保留八个星号沿用原值，清空可删除。每 15 秒更新一次。</p><button type="submit">保存设置</button></form></div>'
  const [status, form, set, button] = ['[role=status]', 'form', 'fieldset', 'button'].map((k) =>
    root.querySelector(k)
  )
  let config,
    revision,
    version = 0,
    stale = false,
    busy = false,
    verified = false
  const current = () => ctx.revision?.('integrations')
  const matches = () => typeof revision === 'string' && revision.length > 0 && current() === revision
  function lock() {
    set.disabled = busy || stale
    button.disabled = busy || stale || !verified
  }
  function conflict() {
    ++version
    stale = true
    verified = false
    lock()
    status.innerHTML = card(
      '集成设置已变化',
      '<p>当前表单无法核对最新版本，已暂停保存和核查。重新加载会丢弃未保存的编辑。</p><button type="button">重新加载设置</button>'
    )
    status.querySelector('button').onclick = async () => {
      if (ctx.signal.aborted || busy) return
      config = undefined
      showWarning(form)
      stale = false
      form.hidden = true
      set.replaceChildren()
      status.textContent = '正在重新加载…'
      await refresh()
    }
  }
  function unchanged() {
    return (
      form.elements.namedItem('id')?.value === config?.mqtt?.id &&
      form.elements.namedItem('mqttURL')?.value === config?.mqtt?.url
    )
  }
  lock()
  const dispose = () => {
    ++version
    config = undefined
    form.hidden = true
    set.replaceChildren()
    status.replaceChildren()
    form.onsubmit = null
  }
  if (ctx.signal.aborted) {
    dispose()
    return
  }
  ctx.signal.addEventListener('abort', dispose, { once: true })
  function show(c) {
    config = c
    revision = ctx.revision?.('integrations', c)
    verified = false
    lock()
    if (ctx.writable && !ctx.privacy) {
      set.innerHTML = fields(c)
      form.hidden = false
    } else {
      form.hidden = true
      set.replaceChildren()
    }
  }
  async function refresh() {
    if (ctx.signal.aborted) return
    const seq = ++version
    if (ctx.privacy || !ctx.writable) {
      if (!form.hidden) {
        form.hidden = true
        set.replaceChildren()
      }
      status.textContent = '正在读取状态…'
    } else if (form.hidden && config) {
      show(config)
    }
    if (busy) return
    if (stale) return conflict()
    try {
      if (!config) {
        const c = await ctx.config('integrations')
        if (ctx.signal.aborted || seq !== version) return
        show(c)
      }
      const data = await ctx.read('integrations.summary')
      if (ctx.signal.aborted || seq !== version) return
      if (!matches() || revision !== data.revision) return conflict()
      verified = true
      lock()
      status.innerHTML = summary(data, config, ctx.privacy)
      if (
        ctx.writable &&
        !ctx.privacy &&
        ((config.mqtt?.enabled && config.mqtt.cleanup && data.cleaned === true) ||
          (!config.mqtt?.enabled && data.offlineReview === true)) &&
        /^[A-Za-z0-9_-]{1,32}$/.test(config.mqtt?.id || '') &&
        data.cleanupPartial === true &&
        typeof data.reviewRef === 'string' &&
        /^[0-9a-f]{32}$/.test(data.reviewRef)
      ) {
        const target = document.createElement('p')
        target.textContent =
          '核查已保存的设备 ID「' +
          config.mqtt.id +
          '」。请先在原代理上核实并处理历史主题。确认仅更新本机记录。'
        const review = document.createElement('button')
        review.type = 'button'
        review.textContent = '我已核查并处理历史主题'
        review.onclick = async () => {
          if (ctx.signal.aborted || seq !== version || !ctx.writable || ctx.privacy || review.disabled)
            return
          if (!matches() || stale) return conflict()
          if (busy || !verified) return
          if (!unchanged()) return ctx.toast('地址或设备 ID 已编辑，请先恢复或保存设置')
          ++version
          busy = true
          verified = false
          lock()
          review.disabled = true
          try {
            await ctx.write('integrations.confirmCleanup', { ref: data.reviewRef, confirm: 'verified' })
          } catch (error) {
            if (ctx.signal.aborted) return
            if (error.message === 'config_changed') return conflict()
            ctx.toast('核查确认失败，请检查最新状态')
          } finally {
            busy = false
            lock()
          }
          await refresh()
        }
        status.querySelector('section').append(target, review)
      }
    } catch {
      if (seq === version) {
        verified = false
        lock()
        status.textContent = '无法读取集成状态，等待刷新。'
      }
    }
  }
  form.onsubmit = async (e) => {
    e.preventDefault()
    if (ctx.signal.aborted || ctx.privacy || !ctx.writable || button.disabled || busy || stale || !verified)
      return
    if (!matches()) return conflict()
    let c
    try {
      c = collect(form)
    } catch {
      ctx.toast('请检查指标、对象、服务地址和 MQTT 设置')
      return
    }
    if (c.mqtt.cleanup && !unchanged()) return ctx.toast('请先取消清理，单独保存并核对代理地址与设备 ID')
    ++version
    busy = true
    verified = false
    lock()
    status.textContent = '正在保存设置…'
    try {
      const { next, warning } = await saveConfig(ctx, 'integrations', c, revision)
      if (!ctx.signal.aborted) {
        showWarning(form, warning)
        if (!next && warning) {
          set.replaceChildren()
          return conflict()
        }
        show(next)
        ctx.toast(warning || '集成设置已保存')
      }
    } catch (error) {
      if (ctx.signal.aborted) return
      if (error.message === 'config_changed') return conflict()
      ctx.toast('未能保存，请检查设置和权限')
    } finally {
      busy = false
      lock()
    }
    await refresh()
  }
  ctx.refresh(refresh)
  await refresh()
  return dispose
}
