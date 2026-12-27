import { esc, format, stamp } from '../lib.js'

const measured = (v) => Number.isFinite(v) && v >= 0
const value = (v, unit = '') => (measured(v) ? Number(v.toFixed(2)) + unit : '—')
const ms = (v) => value(v, ' ms')
const bytes = (v) => (measured(v) ? format(v) : '—')
const actions = {
  Run: 'quality.speedRun',
  Servers: 'quality.speedServers',
  Install: 'quality.speedInstall',
  Cancel: 'quality.speedCancel'
}
const phases = { ping: '空载延迟', download: '下载', upload: '上传' }

function route(r) {
  return (
    esc(r.wan || '自动路由') +
    ' · ' +
    esc(r.server || (r.serverId ? '节点' : '自动选点')) +
    (r.serverId ? ' #' + esc(r.serverId) : '')
  )
}
export function speedOrigin(r, privacy) {
  return r.source === 'ookla'
    ? 'Ookla' + (r.scheduled ? ' · 定时' : ' · 手动') + (privacy ? '' : ' · ' + route(r))
    : '旧版记录'
}
export function speedDetails(r) {
  const latency =
    r.source === 'ookla'
      ? '下载负载 ' +
        ms(r.downLoaded) +
        ' · 上传负载 ' +
        ms(r.upLoaded) +
        '</p><p>抖动 ' +
        ms(r.jitter) +
        ' · 丢包 ' +
        value(r.loss, '%')
      : '负载 ' + ms(r.loaded)
  return (
    '<p>空载 ' +
    ms(r.idle) +
    ' · ' +
    latency +
    '</p><p>测速流量 ↓ ' +
    bytes(r.downBytes) +
    ' ↑ ' +
    bytes(r.upBytes) +
    '</p>'
  )
}

function gauge(current, limit, label, direction) {
  const arc = 'M 20 120 A 90 90 0 0 1 200 120'
  const ratio = measured(current) ? (100 * current) / limit : 0
  return `<div class="wq-dial">
    <svg aria-hidden="true" viewBox="0 0 220 135">
      <path d="${arc}"/>
      ${ratio ? `<path d="${arc}" class="${direction}" pathLength="100" stroke-dasharray="${ratio} 100"/>` : ''}
      <path class="wq-ticks" d="M 32 120 A 78 78 0 0 1 188 120" pathLength="100" stroke-dasharray=".6 4.37"/>
    </svg>
    <div>${label}<strong>${value(current)}</strong>Mbps</div>
    <small>0</small><small>${limit}</small>
  </div>`
}

// CLI progress is local to the current phase. Each half spans one transfer.
function graph(samples, max) {
  const series = (phase, key, tone) => {
    const points = samples.filter((s) => s.phase === phase && measured(s[key]) && measured(s.progress))
    if (!points.length) return ''
    const xy = points.map((s) => [
      (phase === 'upload' ? 160 : 0) + 150 * Math.min(1, s.progress),
      80 - (76 * s[key]) / max
    ])
    const [x, y] = xy.at(-1)
    return `<g class="${tone}"><polyline points="${xy.join(' ')}"/><circle cx="${x}" cy="${y}" r="2"/></g>`
  }
  return `<figure class="wq-curve">
    <figcaption>速度曲线 <small>0 – ${max} Mbps</small></figcaption>
    <svg viewBox="-3 0 316 84" preserveAspectRatio="none" aria-hidden="true">
      <path class="wq-axis" d="M0 4H310 M0 42H310 M0 80H310 M155 0V84"/>
      ${series('download', 'down', 'wq-down')}${series('upload', 'up', 'wq-up')}
    </svg>
    <div class="wq-range"><span>↓ 下载进度</span><span>↑ 上传进度</span></div>
  </figure>`
}
function dashboard(s) {
  const samples = s.samples || []
  const r = s.result
  if (!r && s.job !== 'run') return ''
  const last = samples.at(-1)
  const upload = !r && last?.phase === 'upload'
  const metrics = r || last || {}
  const peak = Math.max(1, ...[metrics, ...samples].flatMap((p) => [p.down, p.up]).filter(measured))
  const base = 10 ** Math.floor(Math.log10(peak))
  const max = base * [1, 2, 5, 10].find((n) => n * base >= peak)
  const rate = upload ? metrics.up : metrics.down
  const label = upload ? '上传' : '下载'
  const stat = (key, v) => '<div><dt>' + key + '</dt><dd>' + v + '</dd></div>'
  return `<div class="wq-live">
    ${gauge(rate, max, label, upload ? 'wq-up' : 'wq-down')}
    <div>${graph(samples, max)}
    <dl class="wq-stats">${stat('↓ 下载 Mbps', value(metrics.down))}${stat('↑ 上传 Mbps', value(metrics.up))}</dl></div>
    <div><dl class="wq-stats">${stat('空载', ms(metrics.idle))}${stat('下载负载', ms(metrics.downLoaded))}${stat('上传负载', ms(metrics.upLoaded))}</dl>
    ${r ? `<p>抖动 ${ms(r.jitter)} · 丢包 ${value(r.loss, '%')}</p><p>测速流量 ↓ ${bytes(r.downBytes)} ↑ ${bytes(r.upBytes)}</p>` : ''}
    <p>${route(r || s)}</p>${r ? '<p>' + stamp(r.at, 'display') + '</p>' : ''}</div>
  </div>`
}
function description(s) {
  if (s.job === 'install') return '正在下载并验证官方 CLI…'
  if (s.job === 'servers') return '正在获取节点…'
  if (s.job === 'run') {
    const p = s.samples?.at(-1)
    return p && Object.hasOwn(phases, p.phase)
      ? phases[p.phase] + ' · ' + (measured(p.progress) ? Math.round(p.progress * 100) + '%' : '进行中')
      : '正在连接测速节点…'
  }
  if (s.state === 'unsupported') return '当前架构暂不支持测速，其他功能可正常使用。'
  if (s.state === 'invalid') return 'CLI 校验失败，请重新安装官方版本。'
  if (s.state === 'missing')
    return '未安装官方 CLI。安装时将从 Ookla 下载适用于当前架构的软件并校验完整性。'
  if (s.state !== 'ready') return '无法确认 CLI 状态，请刷新页面重试。'
  if (s.error) return '任务未完成'
  if (s.result) return s.result.ok ? '测速完成' : '测速未完成'
  return '已就绪'
}
const tips = new Map([
  ['speed_busy', '任务已变更、正在运行或操作过于频繁，请核对状态并至少等待 10 秒后重试。'],
  ['speed_cooldown', '距离上次启动不足 5 分钟，请稍后再测。'],
  ['speed_wan', '所选 WAN 不可用，请检查线路或重新选择出口。'],
  ['speed_unavailable', '官方 CLI 不可用，请检查安装状态和设备架构。'],
  ['speed_consent', '请先阅读并同意使用条款及流量提示。'],
  ['config_changed', '网络质量设置已变更，请在主动探测下方重新加载设置。'],
  ['forbidden', '请以管理员身份登录后重试。'],
  ['state_not_saved', '任务状态尚未持久化，重启后可能丢失。请核对结果，避免重复操作。']
])
const link = (path, title) =>
  `<a href="https://www.speedtest.net/about/${path}" target="_blank" rel="noopener noreferrer">${title}</a>`
const controls = `<div class="wq-controls">
  <div class="wq-choice">
    <label>WAN 出口<select name="wan"></select></label>
    <label>测速节点<select name="server"></select></label>
    <label hidden>节点 ID<input name="node" type="text" inputmode="numeric" maxlength="10" pattern="[1-9][0-9]{0,9}" required></label>
    <button type="button" data-action="Servers">获取节点</button>
  </div>
  <p>仅限个人非商业用途。Ookla 可能收集和共享 IP、设备标识和位置等信息。测速将占用带宽并消耗大量流量，可能产生费用。</p>
  <label class="wq-toggle"><input type="checkbox" name="accept"><span>我已阅读并同意 ${link('eula', '最终用户许可协议')}、${link('terms', '使用条款')}、${link('privacy', '隐私政策')} 及 GDPR 数据处理，知悉流量风险。</span></label>
  <button type="button" data-action="Install">一键安装</button>
  <button type="button" data-action="Run">开始测速</button>
</div><button type="button" data-action="Cancel">取消任务</button>`

function options(select, pairs) {
  const value = select.value
  const html = pairs
    .map(([id, label]) => '<option value="' + esc(id) + '">' + esc(label) + '</option>')
    .join('')
  if (select.innerHTML === html) return
  select.innerHTML = html
  if (pairs.some(([id]) => String(id) === value)) select.value = value
}

// Never turn a selected, temporarily offline WAN into automatic routing.
function wanOptions(select, wans) {
  const offline = select.value && !wans?.includes(select.value)
  const choices = [['', '自动路由'], ...(wans || []).map((w) => [w, w])]
  if (offline) choices.push([select.value, select.value + '（离线，请重新选择）'])
  options(select, choices)
  return !!offline
}

const browserZone = Intl.DateTimeFormat().resolvedOptions().timeZone
const repeatLabel = (h) => (h === 24 ? '每天一次' : '每 ' + h + ' 小时')
function clockTimes(time, hours) {
  if (!time || !hours) return ''
  const times = []
  for (let hour = Number(time.slice(0, 2)) % hours; hour < 24; hour += hours)
    times.push(String(hour).padStart(2, '0') + time.slice(2))
  return times.join('、')
}
function localMinute(seconds) {
  return seconds ? stamp(seconds, 'input') : ''
}
function planLabel(plan) {
  if (!plan) return '已关闭'
  if (!plan.at) return repeatLabel(plan.everyHours) + ' · ' + plan.time + '（' + plan.zone + '）'
  return '仅一次 · ' + stamp(plan.at, 'display') + '（' + browserZone + '）'
}

function scheduleEditor(box, plan, save) {
  box.innerHTML = `<summary>定时测速 · ${esc(planLabel(plan))}</summary>
    ${plan ? '<p>已保存 · ' + route(plan) + '</p>' : ''}
    <label class="wq-toggle"><input type="checkbox" name="scheduleEnabled" ${plan ? 'checked' : ''}>启用定时测速</label>
    <div class="wq-plan-fields">
      <div class="wq-choice">
        <label>执行方式<select name="scheduleMode"><option value="repeat">定期</option><option value="once">仅一次</option></select></label>
        <label>执行日期和时间<input type="datetime-local" name="scheduleAt" required></label>
        <label>起始时间<input type="time" name="scheduleTime" required></label>
        <label>重复间隔<select name="scheduleHours">${[1, 2, 3, 4, 6, 8, 12, 24].map((h) => '<option value="' + h + '">' + repeatLabel(h) + '</option>').join('')}</select></label>
        <label>计划 WAN 出口<select name="scheduleWan"></select></label>
        <label>计划节点 ID（0 自动）<input name="scheduleNode" type="text" inputmode="numeric" maxlength="10" pattern="0|[1-9][0-9]{0,9}" required></label>
      </div>
      <p>保存时使用浏览器时区 ${esc(browserZone)}。<span></span></p>
      <label class="wq-toggle"><input type="checkbox" name="scheduleAccept"><span>我同意 Ookla ${link('eula', '最终用户许可协议')}、${link('terms', '使用条款')}、${link('privacy', '隐私政策')} 及 GDPR 数据处理，授权在后台按计划调用 CLI 测速，知悉每次都会占用带宽并可能消耗大量计费流量。</span></label>
    </div>
    <button type="button">保存测速计划</button>
    <div role="status"></div>`
  const field = (name) => box.querySelector('[name=schedule' + name + ']')
  const enabled = field('Enabled'),
    mode = field('Mode'),
    at = field('At'),
    time = field('Time'),
    hours = field('Hours'),
    wan = field('Wan'),
    node = field('Node'),
    consent = field('Accept')
  const button = box.querySelector('button'),
    note = box.querySelector('[role=status]')
  mode.value = plan?.at ? 'once' : 'repeat'
  at.value = localMinute(plan?.at)
  time.value = plan?.time || '03:00'
  hours.value = plan?.everyHours || 24
  node.value = plan?.serverId || 0
  if (plan?.wan) options(wan, [[plan.wan, plan.wan]])
  let state, locked
  function sync() {
    if (!state) return
    const ready = state.state === 'ready'
    box.hidden = !plan && !ready
    enabled.disabled = locked || (!ready && !enabled.checked)
    box.querySelector('.wq-plan-fields').hidden = !enabled.checked || !ready
    const once = mode.value === 'once'
    at.parentElement.hidden = !once
    time.parentElement.hidden = hours.parentElement.hidden = once
    box.querySelector('p span').textContent = once
      ? '到期后不再执行。'
      : '每天执行时刻为 ' + clockTimes(time.value, Number(hours.value)) + '。'
    const offline = wanOptions(wan, state.wans)
    for (const input of [mode, at, time, hours, wan, node, consent]) input.disabled = locked || !ready
    button.disabled = locked || (enabled.checked ? !ready || !consent.checked || offline : !plan)
  }
  box.oninput = (e) => {
    if (e.target !== consent) consent.checked = false
    note.textContent = ''
    sync()
  }
  button.onclick = () => {
    if (button.disabled || locked) return
    if (!enabled.checked) return save(null)
    if (!consent.checked || state.state !== 'ready') return
    const data = { accept: true, zone: browserZone, wan: wan.value, serverId: Number(node.value) }
    if (!node.checkValidity() || data.serverId > 2147483647) {
      note.textContent = '请输入 0 到 2147483647 之间的节点 ID。'
      return node.focus()
    }
    if (mode.value === 'once') {
      data.at = Date.parse(at.value) / 1000
      if (
        !at.checkValidity() ||
        !Number.isSafeInteger(data.at) ||
        data.at % 60 ||
        data.at * 1000 <= Date.now() ||
        localMinute(data.at) !== at.value
      ) {
        note.textContent = '请选择未来的有效日期和时间，精确到分钟。'
        return at.focus()
      }
    } else {
      if (!time.reportValidity() || time.value.length !== 5) return
      data.time = time.value
      data.everyHours = Number(hours.value)
    }
    return save(data)
  }
  return (s, lock) => {
    state = s
    locked = lock
    sync()
  }
}

export function speedtest(root, ctx, refresh, changed) {
  const writable = ctx.writable && !ctx.privacy
  root.hidden = true
  root.innerHTML = `<div class="wq-heading"><h3>Ookla Speedtest CLI</h3><small></small></div>
    <div role="status"></div><div class="wq-measurement"></div><div role="alert"></div>
    ${writable ? controls : '<p>安装和测速需要管理权限。</p>'}
    <p class="wq-next-run"></p><p class="wq-skipped"></p>
    ${writable ? '<details class="wq-plan" hidden></details>' : ''}`
  const find = (selector) => root.querySelector(selector)
  const note = find('[role=status]'),
    warning = find('[role=alert]')
  const accept = find('[name=accept]'),
    wan = find('[name=wan]'),
    server = find('[name=server]'),
    node = find('[name=node]')
  const run = find('[data-action=Run]'),
    install = find('[data-action=Install]'),
    cancel = find('[data-action=Cancel]')
  let plan,
    syncPlan,
    s,
    timer,
    revision,
    busy = false,
    live = true,
    ticket = 0,
    budget = 0,
    message = ''
  function dispose() {
    live = false
    clearTimeout(timer)
    ctx.signal.removeEventListener?.('abort', dispose)
    root.onclick = null
    root.replaceChildren()
  }
  ctx.signal.addEventListener?.('abort', dispose, { once: true })
  const active = () => live && !ctx.signal.aborted && !ctx.privacy && !!ctx.writable === !!writable
  function sync() {
    if (!s || !writable || !active()) return
    const ready = s.state === 'ready'
    const canInstall = s.state === 'missing' || s.state === 'invalid'
    const locked = busy || !revision
    syncPlan?.(s, locked)
    find('.wq-controls').hidden = !!s.job || (!ready && !canInstall)
    find('.wq-choice').hidden = !ready
    cancel.hidden = !s.job
    cancel.disabled = locked || !s.id
    install.hidden = !canInstall
    install.textContent = s.state === 'invalid' ? '一键修复安装' : '一键安装'
    run.hidden = !ready
    run.textContent = s.cooldown > 0 ? '冷却中 · 剩余 ' + Math.ceil(s.cooldown) + ' 秒' : '开始测速'
    const offline = wanOptions(wan, s.wans)
    const servers = (s.serversWan || '') === wan.value ? s.servers || [] : []
    const entries = [
      [0, '自动选择'],
      ...servers.map((v) => [
        v.id,
        [v.name, v.location, v.country].filter(Boolean).join(' · ') + ' #' + v.id
      ]),
      ['manual', '手动输入 ID']
    ]
    if (Number(server.value) > 0 && !servers.some((v) => v.id === Number(server.value))) {
      node.value = server.value
      server.value = 'manual'
    }
    options(server, entries)
    node.parentElement.hidden = server.value !== 'manual'
    for (const input of [wan, server, node, accept]) input.disabled = locked || !!s.job
    for (const button of find('.wq-controls').querySelectorAll('button'))
      button.disabled =
        locked ||
        !!s.job ||
        !accept.checked ||
        (button !== install && offline) ||
        (button === run && s.cooldown > 0)
  }
  function render() {
    root.hidden = false
    find('small').textContent = s.arch || ''
    const label = (s.scheduled ? '定时测速 · ' : '') + description(s)
    find('.wq-next-run').textContent =
      s.nextRun > 0
        ? '下次测速 · ' + stamp(s.nextRun, 'display') + '（' + browserZone + '）'
        : plan?.at && s.nextRun === 0
          ? '一次性计划已到期'
          : ''
    find('.wq-skipped').textContent = s.scheduleError ? '上次跳过 · ' + s.scheduleError : ''
    if (note.textContent !== label) note.textContent = label
    find('.wq-measurement').innerHTML = dashboard(s)
    const error = [message, s.error].filter(Boolean).join(' ')
    if (warning.textContent !== error) warning.textContent = error
    sync()
  }
  function schedule() {
    clearTimeout(timer)
    if (s.job && budget > 0) {
      timer = setTimeout(() => {
        budget--
        void poll()
      }, 1000)
    } else if (!s.job && s.cooldown > 0 && writable) {
      timer = setTimeout(() => {
        s = { ...s, cooldown: s.cooldown - 1 }
        sync()
        schedule()
      }, 1000)
    }
  }
  function show(next) {
    if (next.job && (!s?.job || s.id !== next.id)) {
      budget = 135
      message = ''
    }
    s = next
    if (s.job && !budget) message = '等待超时，请刷新页面核对任务状态。'
    render()
    schedule()
  }
  async function poll() {
    const seq = ++ticket
    try {
      const next = await ctx.read('quality.speedStatus', {})
      if (!active() || seq !== ticket) return
      const finished = s?.job === 'run' && !next.job
      show(next)
      if (finished) void refresh()
    } catch {
      if (!active() || seq !== ticket) return
      warning.textContent = '未能获取任务进度，请检查连接并刷新页面。'
      schedule()
    }
  }
  if (writable) {
    wan.onchange = () => {
      server.value = '0'
      node.value = ''
      sync()
    }
    server.onchange = accept.onchange = sync
    root.onclick = async (e) => {
      const button = e.target.closest('button[data-action]')
      if (!button || !active() || !s || busy || !revision || button.disabled || button.closest('[hidden]'))
        return
      const action = button.dataset.action
      const args = { revision }
      if (action === 'Cancel') args.id = s.id
      else {
        if (!accept.checked) return
        args.accept = true
        if (action !== 'Install') args.wan = wan.value
        if (action === 'Run') {
          const manual = server.value === 'manual'
          if (manual && (!node.checkValidity() || Number(node.value) > 2147483647)) {
            warning.textContent = '节点 ID 必须是 1 到 2147483647 之间的整数。'
            node.focus()
            return
          }
          args.serverId = Number(manual ? node.value : server.value)
        }
      }
      busy = true
      ++ticket
      clearTimeout(timer)
      message = ''
      sync()
      try {
        const reply = await ctx.write(actions[action], args)
        if (!active()) return
        if (action !== 'Cancel') {
          s = {
            ...s,
            job: action.toLowerCase(),
            id: reply?.id,
            samples: [],
            result: null,
            scheduled: false,
            error: '',
            wan: args.wan,
            serverId: args.serverId
          }
          render()
        } else message = '已请求取消任务。'
        budget = 135
      } catch (err) {
        if (!active()) return
        const code = err?.code || err?.message
        if (code === 'config_changed') changed()
        message = tips.get(code) || '未确认操作结果，请刷新页面核对任务状态，避免重复提交。'
      } finally {
        if (active()) {
          await poll()
          busy = false
          sync()
        }
      }
    }
  }
  return {
    dispose,
    configurePlan(saved, save) {
      plan = saved
      syncPlan = scheduleEditor(find('.wq-plan'), plan, save)
      if (s) render()
    },
    feedback(text) {
      find('.wq-plan [role=status]').textContent = text
    },
    allow(version) {
      revision = version
      sync()
    },
    // A slow report must never replace a newer management response or task update.
    get sequence() {
      return ticket
    },
    summary(next, sequence) {
      if (!active() || sequence !== ticket || busy || !next || (s?.job && budget > 0)) return
      show(next)
    }
  }
}
