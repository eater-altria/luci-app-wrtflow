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
  nikki: '填写控制器根地址，令牌走 Bearer 认证，只用来读取连接和代理列表。',
  influx: '填写 v2 写入地址（需包含 org 和 bucket），使用 Token 认证，推送勾选的指标和事件。',
  webhook: '以 JSON 推送事件编号、时间、类型和级别，支持可选的 Bearer 令牌。'
}
const entries = Object.entries
const count = (n) => (Number.isSafeInteger(n) && n >= 0 ? n : '—')
const card = (title, content) => `<section><h3>${title}</h3>${content}</section>`
const check = (name, label, on) =>
  `<label class="wi-check"><input type="checkbox" name="${name}" ${on === true ? 'checked' : ''}>${label}</label>`
const field = (name, label, val, secret = false, max = 2048) =>
  `<label>${label}<input type="${secret ? 'password' : 'text'}" autocomplete="${secret ? 'new-password' : 'off'}" spellcheck="false" maxlength="${max}" name="${name}" value="${esc(typeof val === 'string' ? val : '')}"></label>`
const mask = '********'
function mqttFields(m = {}) {
  return card(
    'MQTT 与 Home Assistant',
    check('mqtt', '启用 MQTT', m.enabled) +
      `<div class="wi-guide">
      <code>mqtts://证书域名:8883</code>（TLS）<br>
      <code>mqtt://局域网主机:1883</code>（明文）
      <p>接入 HA 请用同一个 Broker，别填网页端口 8123。</p>
      <details><summary>首次设置与连接安全</summary>
      <p>先勾选“启用 MQTT”。推荐用 TLS，域名要和证书一致；明文会暴露账号、密码和指标，只适合在可信局域网内使用，主机填 IP 或主机名都行。</p>
      <p>接入 Home Assistant（HA）前，请先在 HA 里配好 MQTT 集成。不要直接用 HA 管理员密码，也别把账号密码写进地址里。</p>
      </details>
    </div>
    <label>Broker 地址<input name="mqttURL" type="password" autocomplete="new-password" spellcheck="false" autocapitalize="none" maxlength="2048" aria-describedby="wi-transport"></label>
    <p id="wi-transport" data-transport></p>
    <p>建议新建一个独立的 MQTT 账号。</p>
    <div class="wi-pair">` +
      field('username', 'MQTT 用户名', '', true, 128) +
      field('password', 'MQTT 密码', '', true, 512) +
      '</div><p>保留星号即可沿用原值；更换 Broker 地址时，需要重填或清空用户名和密码。</p>' +
      field('id', '设备 ID（本机专用）', m.id ?? 'wrtflow', false, 32) +
      '<p>同一 Broker 下不能和其他设备重名，支持 1–32 位英文字母、数字、短横线或下划线。</p>' +
      check('discovery', 'Home Assistant 自动发现', m.discovery) +
      `<p>接入 HA 请勾选自动发现，默认前缀为 <code>homeassistant</code>。配置完成后，在 HA 的 MQTT 设备里查找“WRTFlow + 设备 ID”（如 WRTFlow wrtflow）。</p>
    <p>上方至少勾选一项指标。首次配置建议先选“流量和速率”和默认对象 <code>wan</code>，不需要勾选下面的清理。</p>
    <details data-mqtt-cleanup ${m.cleanup ? 'open' : ''}>
      <summary>迁移或停用前清理（会删除数据）</summary>
      <p>只取消自动发现的话，普通指标仍会继续推送；直接关闭 MQTT，Broker 上则会留下之前的保留消息。</p>
      <p>清理前请保持原来的 Broker 地址、设备 ID 和 MQTT 开启状态。清理会删掉该设备 ID 已记录和当前勾选的保留主题，请确认没有其他设备共用这个 ID。</p>` +
      check('cleanup', '清空 Broker 上的保留数据并暂停推送', m.cleanup) +
      `<p>勾选并保存后，请在上方查看清理进度；如果提示需要核查，请先到 Broker 上处理历史主题。等清理完成后，再取消勾选清理并关闭或迁移。</p>
    </details>
    <p data-cleanup-alert hidden>开启清理会删除 Broker 上的保留数据并暂停推送，每次保存前都需要重新勾选确认。</p>
    <div data-cleanup-confirm hidden>` +
      check('confirmCleanup', '确认删除设备 ID「' + esc(m.id ?? 'wrtflow') + '」的保留数据（仅本机使用）', false) +
      `</div>
    <p data-mqtt-off hidden>直接关闭 MQTT 不会删除 Broker 上已有的保留消息。</p>
    <button type="button" data-mqtt-save>保存全部集成设置</button>
    <p data-mqtt-note aria-live="polite"></p>`
  )
}

function mqttTransport(form, saved, changed) {
  const url = form.elements.mqttURL.value
  form.querySelector('[data-transport]').textContent =
    url === mask
      ? '已沿用原地址（已隐藏），直接输入新地址即可替换。'
      : /^mqtt:\/\//i.test(url)
        ? '当前为明文连接，账号、密码和指标都不会加密。'
        : /^mqtts:\/\//i.test(url)
          ? '当前使用 TLS 加密，请确认域名和证书一致。'
          : '请填写包含协议和端口的完整地址（输入时会隐藏显示）。'
  const { mqtt, cleanup, confirmCleanup } = form.elements
  cleanup.disabled = !mqtt.checked
  if (!mqtt.checked) cleanup.checked = false
  if (changed !== confirmCleanup) confirmCleanup.checked = false
  form.querySelector('[data-cleanup-alert]').hidden = !cleanup.checked
  form.querySelector('[data-cleanup-confirm]').hidden = !cleanup.checked
  form.querySelector('[data-mqtt-off]').hidden = mqtt.checked || !saved.url
}

function mqttError(c, saved, confirmed) {
  const m = c.mqtt
  if (!c.metrics.length) return ['metric_traffic', '请至少勾选一项要导出的指标。']
  if ((m.url === mask && !saved?.url) || (m.enabled && !m.url))
    return ['mqttURL', '请填写 Broker 地址和端口。']
  if (m.url && m.url !== mask) {
    try {
      const u = new URL(m.url)
      if (
        !/^mqtts?:\/\/[^\s\/?#@]+\/?$/i.test(m.url) ||
        !u.hostname ||
        !Number(u.port) ||
        new TextEncoder().encode(m.url).length > 2048
      )
        throw Error()
    } catch {
      return ['mqttURL', '地址格式应为 mqtt://主机:端口 或 mqtts://主机:端口，不要包含账号、路径或参数。']
    }
  }
  if (!/^[A-Za-z0-9_-]{1,32}$/.test(m.id))
    return ['id', '设备 ID 需为 1–32 位英文字母、数字、短横线或下划线。']
  if (m.cleanup && saved?.url && !sameCredentials(m, saved))
    return ['cleanup', '修改账号密码时不能同时清理，请先取消清理、单独保存用户名和密码，再执行清理。']
  if (m.password === mask && (m.url !== mask || !saved?.password))
    return ['password', '请重新填写 MQTT 密码；如果新 Broker 不需要密码，把密码框清空即可。']
  if (m.username === mask && (m.url !== mask || !saved?.username))
    return ['username', '请重新填写 MQTT 用户名；如果不需要认证，把用户名和密码都清空。']
  if (m.password && !m.username.trim()) return ['username', '填了密码时，MQTT 用户名也不能为空。']
  for (const [key, max] of [
    ['username', 128],
    ['password', 512]
  ])
    if (new TextEncoder().encode(m[key]).length > max || /[\0\r\n]/.test(m[key]))
      return [key, 'MQTT 用户名不能超过 128 字节，密码不能超过 512 字节，且不能包含换行等控制字符。']
  if (m.cleanup && !saved?.url) return ['cleanup', '首次配置不能直接清理，请先取消清理并保存 Broker 地址。']
  if (m.cleanup && (m.url !== saved.url || m.id !== saved.id))
    return ['cleanup', '修改了 Broker 地址或设备 ID 时不能直接清理，请先取消清理、单独保存核对后再执行。']
  if (m.cleanup && !confirmed) return ['confirmCleanup', '请核对设备 ID，并勾选确认删除保留数据。']
}
function sameCredentials(m, saved) {
  return ['username', 'password'].every((k) => m[k] === (saved?.[k] ? mask : ''))
}
function fields(c) {
  const selection = entries(groups)
    .map(([k, v]) => check('metric_' + k, v, c.metrics?.includes(k) ?? true))
    .join('')
  return (
    card(
      '指标导出',
      check('prometheus', '开放 Prometheus 指标', c.prometheus) +
        '<p>以下勾选项同时作用于 Prometheus、MQTT 和 InfluxDB。注意：导出的指标可能包含终端标识信息。</p><div class="wi-options">' +
        selection +
        '</div>' +
        field('entities', '流量对象（逗号分隔，最多 32 个）', c.entities?.join(', ') ?? 'wan', false, 768) +
        '<p>可填 wan、i:接口名 或 d:小写 MAC；只有采集到数据时才会导出对应指标。</p>'
    ) +
    entries(channels)
      .map(([k, label]) => {
        const v = c[k] ?? {}
        if (k === 'mqtt') return mqttFields(v)
        return card(
          label,
          check(k, '启用' + label, v.enabled) +
            '<p>' +
            hints[k] +
            '</p>' +
            field(k + 'URL', '服务地址', v.url, true) +
            field(k + 'Token', '令牌', v.token, true, 1024)
        )
      })
      .join('')
  )
}
function collect(form, saved) {
  const f = new FormData(form)
  // Consume the confirmation before validation or any asynchronous write.
  form.elements.confirmCleanup.checked = false
  const entities = f
    .get('entities')
    .split(',')
    .map((k) => k.trim())
  const metrics = Object.keys(groups).filter((k) => f.has('metric_' + k))
  const c = { prometheus: f.has('prometheus'), entities, metrics }
  if (
    entities.length > 32 ||
    new Set(entities).size !== entities.length ||
    entities.some((k) => !/^(wan|i:[A-Za-z0-9_.-]{1,15}|d:([0-9a-f]{2}:){5}[0-9a-f]{2})$/.test(k))
  )
    throw Error()
  for (const k of Object.keys(channels)) {
    const url = f.get(k + 'URL')
    if (k !== 'mqtt' && url !== '********' && (url || f.has(k))) {
      const u = new URL(url)
      if (u.username || u.password || u.hash || !['http:', 'https:'].includes(u.protocol)) throw Error()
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
            cleanup: f.has('mqtt') && f.has('cleanup')
          }
        : { token: f.get(k + 'Token') })
    }
  }
  const invalid = mqttError(c, saved, f.has('confirmCleanup'))
  if (invalid) {
    const [key, message] = invalid
    if (key === 'cleanup') form.querySelector('[data-mqtt-cleanup]').open = true
    form.elements[key].focus()
    form.querySelector('[data-mqtt-note]').textContent = message
    throw Object.assign(Error(), { hint: message })
  }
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
  if (c.mqtt?.enabled && data.status?.mqtt?.ok === false)
    html +=
      '<p>MQTT 发送失败。请检查 Broker 地址、端口、账号密码和主题写入权限；使用 TLS 时也确认一下证书和路由器系统时间是否准确。</p>'
  if (c.mqtt?.enabled && c.mqtt.discovery && !c.mqtt.cleanup && data.status?.mqtt?.ok === true)
    html +=
      '<p>如果 HA 没自动发现设备，请检查两边连的是不是同一个 Broker，以及发现前缀和订阅权限是否一致。这里显示成功只代表 Broker 已收到消息。</p>'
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
    html += line('MQTT 历史归档', count(data.archived) + ' / ' + count(data.archiveLimit))
    if (data.archiveBlocked === true)
      html += '<p>归档已满，已暂停连接、推送和清理，请先核查并释放一条历史归档。</p>'
    html +=
      '<p>核查归档方法：先关闭 MQTT，填回原来的 Broker 地址和设备 ID 并保存。如果主题清单已空，确认后即可释放（不会连接 Broker）；如果仍有残留主题，请先确认归属，再重新启用该 Broker 执行清理。</p>'
    if (!c.mqtt?.enabled && c.mqtt?.url)
      html += line(
        '当前地址与设备 ID',
        data.scopeKnown === true
          ? '已匹配归档，共记录 ' + count(data.scopeTopics) + ' 个主题'
          : '未匹配到历史归档'
      )
  }
  if (c.mqtt?.cleanup && !data.archiveBlocked)
    html += line(
      'MQTT 清理',
      data.cleaned === true
        ? data.cleanupPartial
          ? '仅清理了已记录的主题，请检查原 Broker 上的历史数据'
          : '清理完成'
        : '进行中，请先保留当前配置'
    )
  if (c.mqtt?.enabled && data.cleanupPartial === true)
    html += '<p>本机记录的历史主题不完整，请去原 Broker 上按设备 ID 检查并手动清理残留的保留消息。</p>'
  let out = card('最近一次传输', html)
  if (!c.nikki?.enabled) return out
  const v = data.nikki
  let body =
    line(
      '本机 Nikki 实例',
      data.localRunning === true ? '运行中' : data.localRunning === false ? '已停止' : '未知'
    ) +
    '<p>控制器可以部署在其他主机上，本机实例状态会单独显示。这里只统计当前活跃连接建立后的流量，不含已断开或绕过内核的连接；节点、策略组和路径数据存在重叠，且不计入 WAN 总流量。</p>'
  if (!v) body += '<p>暂时拿不到控制器数据，请检查地址、令牌和网络连通性。</p>'
  else {
    const issue = new Map([
      ['http', '控制器返回了 HTTP 错误'],
      ['auth', '认证失败，请检查令牌是否正确'],
      ['limit', '控制器返回的数据量超出解析上限'],
      ['invalid', '控制器返回的数据格式异常'],
      ['unreachable', '无法获取代理列表']
    ])
    if (issue.has(v.issue)) body += '<p>' + issue.get(v.issue) + '</p>'
    body += line('活跃连接', v.unknown ? '未知' : count(v.active))
    if (v.unknown && v.active > 0) body += line('已确认的连接', count(v.active))
    if (v.partial) body += '<p>部分数据缺失或已被截断。</p>'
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
  return out + card('Mihomo 连接统计', body)
}
export async function mount(root, ctx) {
  root.innerHTML =
    '<div class="wi-panel"><div role="status">正在加载集成状态…</div><form hidden autocomplete="off"><fieldset></fieldset><p>建议优先使用 TLS 加密连接。输入框保留 8 个星号（********）表示沿用原值，清空即可删除。状态每 15 秒自动刷新。</p><button type="submit">保存设置</button></form></div>'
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
    const shortcut = set.querySelector('[data-mqtt-save]')
    if (shortcut) shortcut.disabled = button.disabled
  }
  function conflict() {
    ++version
    stale = true
    verified = false
    lock()
    status.innerHTML = card(
      '设置已在别处更新',
      '<p>当前页面不是最新配置，已暂时锁定保存和核查操作。重新加载后可继续，但未保存的修改会丢失。</p><button type="button">重新加载设置</button>'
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
      form.elements.namedItem('mqttURL')?.value === config?.mqtt?.url &&
      sameCredentials(
        { username: form.elements.username.value, password: form.elements.password.value },
        config.mqtt
      )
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
      const m = c.mqtt ?? {}
      const address = form.elements.mqttURL
      address.value = m.url ? mask : ''
      form.elements.username.value = m.username ? mask : ''
      form.elements.password.value = m.password ? mask : ''
      for (const input of [address, form.elements.password, form.elements.username])
        input.onfocus = () => {
          if (input.value === mask) input.select()
        }
      mqttTransport(form, m)
      set.oninput = (event) => {
        mqttTransport(form, m, event.target)
        set.querySelector('[data-mqtt-note]').textContent = ''
      }
      const shortcut = set.querySelector('[data-mqtt-save]')
      shortcut.disabled = button.disabled
      shortcut.onclick = () => form.requestSubmit()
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
      status.textContent = '正在加载状态…'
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
          '请先到原 Broker 上核查设备 ID「' +
          config.mqtt.id +
          '」并手动处理残留的历史主题；点击确认只会更新本机记录。'
        const review = document.createElement('button')
        review.type = 'button'
        review.textContent = '我已核查并处理历史主题'
        review.onclick = async () => {
          if (ctx.signal.aborted || seq !== version || !ctx.writable || ctx.privacy || review.disabled)
            return
          if (!matches() || stale) return conflict()
          if (busy || !verified) return
          if (!unchanged()) return ctx.toast('你修改了地址、设备 ID 或账号密码，请先恢复原值或保存设置后再确认')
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
            ctx.toast('确认失败，请先查看最新状态后再试')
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
        status.textContent = '暂时无法获取集成状态，稍后会自动重试。'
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
      c = collect(form, config.mqtt)
    } catch (error) {
      ctx.toast(error.hint || '请检查勾选项、流量对象、服务地址和 MQTT 配置')
      return
    }
    if (c.mqtt.cleanup && !unchanged())
      return ctx.toast('修改了 Broker 地址或设备 ID 时不能直接清理，请先取消清理并单独保存')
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
        const note = set.querySelector('[data-mqtt-note]')
        if (note && !warning) {
          note.textContent = !next.mqtt?.enabled
            ? '已保存，MQTT 已关闭（不会删除 Broker 上已有的保留消息）。'
            : next.mqtt.cleanup
              ? '清理设置已保存，请在上方查看清理进度。'
              : '已保存，MQTT 已启用，自动发现已' +
                (next.mqtt.discovery ? '开启' : '关闭') +
                '，可在上方查看最近一次传输结果。'
        }
        ctx.toast(warning || '集成设置已保存')
      }
    } catch (error) {
      if (ctx.signal.aborted) return
      if (error.message === 'config_changed') return conflict()
      ctx.toast('保存失败，请检查输入内容和操作权限')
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
