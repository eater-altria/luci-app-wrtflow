import { saveConfig } from './config-feedback.js'
import { esc, format, stamp } from '../lib.js'
const num = (v, u = '') => (Number.isFinite(v) && v >= 0 ? Number(v.toFixed(2)) + u : '—')
const ms = (v) => num(v, ' ms')
const list = (a, f) =>
  a.length
    ? [...a]
        .reverse()
        .map((x) => '<div class="wq-row">' + f(x) + '</div>')
        .join('')
    : '<p>暂无记录</p>'
const states = { up: '在线', down: '离线' }
const issues = {
  wan: 'WAN 连接异常',
  target: '单目标异常',
  dns: 'DNS 解析异常',
  ipv6: 'IPv6 异常',
  proxy: '代理路径异常',
  latency: '高延迟',
  congestion: '可能拥塞',
  loss: '探测丢包'
}
const kinds = { 'wan.down': '断开', 'wan.up': '恢复', 'wan.redial': '疑似重拨', 'wan.ip': '接口地址' }
const name = (map, k) => (Object.hasOwn(map, k) ? map[k] : '未知')
const family = (v) => (v === 'ipv4' ? 'IPv4' : v === 'ipv6' ? 'IPv6' : '地址族未知')
const series = (r) => (Number.isSafeInteger(r.series) && r.series > 0 ? ' · 序列 ' + r.series : ' · 旧记录')
const protocol = (v) => (v === 'publicip' ? '公网地址' : esc(v))
function redial(x) {
  if (x.kind !== 'wan.redial') return name(kinds, x.kind)
  if (x.redialType === 'pppoe') return 'PPPoE 重拨'
  return x.redialType === 'other' ? '普通重连' : '疑似重拨（协议未知）'
}
function stats(pairs) {
  return (
    '<dl class="wq-stats">' +
    pairs.map(([label, value]) => '<div><dt>' + label + '</dt><dd>' + value + '</dd></div>').join('') +
    '</dl>'
  )
}
const measured = (v) => Number.isFinite(v) && v >= 0
function trend(rows, speed, date) {
  const valid = (r) =>
    speed
      ? r.ok && measured(r.down) && measured(r.up)
      : r.covered > 0 && measured(r.onlinePct) && r.onlinePct <= 100
  const samples = rows.filter(valid)
  if (samples.length < 2) return ''
  const limit = speed ? Math.max(1, ...samples.flatMap((r) => [r.down, r.up])) : 100
  const pitch = 300 / rows.length
  const width = Math.min(28, pitch * 0.8)
  const marks = rows
    .map((row, i) => {
      const mid = (i + 0.5) * pitch
      if (!valid(row)) return '<path class="wq-gap" d="M' + (mid - 1) + ' 71h2" />'
      const bar = (v, x, w, tone) => {
        const height = 70 * (v / limit)
        return `<rect class="${tone}" x="${x}" width="${w}" y="${tone === 'wq-off' ? 2 : 72 - height}" height="${height}" rx="${Math.min(2, w * 0.15)}"/>`
      }
      if (speed)
        return (
          bar(row.down, mid - width / 2, width * 0.46, 'wq-a') +
          bar(row.up, mid + width * 0.04, width * 0.46, 'wq-b')
        )
      return (
        bar(row.onlinePct, mid - width / 2, width, 'wq-a') +
        bar(100 - row.onlinePct, mid - width / 2, width, 'wq-off')
      )
    })
    .join('')
  const sameDay = speed && date(rows[0].at).split(' ')[0] === date(rows.at(-1).at).split(' ')[0]
  const label = (row) => (speed ? date(row.at).split(' ')[sameDay ? 1 : 0] || date(row.at) : esc(row.date))
  const caption = speed ? '历次测速（Mbps）' : '每日在线率'
  const legend = speed ? '<span>下载</span><span>上传</span>' : '<span>在线</span><span>离线</span>'
  return `<figure class="wq-trend"><figcaption>${caption}<small>${num(limit, speed ? '' : '%')}</small></figcaption>
 <svg viewBox="0 0 300 75" preserveAspectRatio="none" aria-hidden="true"><path class="wq-axis" d="M0 2H300 M0 37H300 M0 72H300"/>${marks}</svg>
 <div class="wq-range"><span>${label(rows[0])}</span><span>${label(rows.at(-1))}</span></div>
 <div class="wq-legend">${legend}${samples.length !== rows.length ? '<span>缺测</span>' : ''}</div></figure>`
}
function history(key, title, body) {
  return `<details data-history="${key}"><summary>${title}</summary>${body}</details>`
}
function probeHistory(d, ctx, date, state) {
  const groups = new Map()
  const key = (x) => JSON.stringify([x.id, x.kind, x.path, x.series ?? 0])
  for (const row of d.probeHistory || []) {
    if (ctx.privacy && row.kind === 'publicip') continue
    const id = key(row)
    if (!groups.has(id)) groups.set(id, [])
    groups.get(id).push(row)
  }
  if (!groups.size) return '<p>所选时段没有保留的主动探测记录。</p>'
  const ids = [...groups.keys()]
  if (!groups.has(state.key)) {
    state.key = ids[0]
    state.page = 0
  }
  state.ids = ids
  const rows = groups.get(state.key)
  const events = (d.probeEvents || []).filter((x) => key(x) === state.key)
  const choices = ids
    .map((id, i) => {
      const r = groups.get(id)[0]
      return (
        '<option value="' +
        i +
        '" ' +
        (id === state.key ? 'selected' : '') +
        '>' +
        (ctx.privacy ? '目标 ' + (i + 1) : esc(r.id)) +
        ' · ' +
        protocol(r.kind) +
        ' · ' +
        (r.path === 'proxy' ? '代理' : '直接') +
        series(r) +
        '</option>'
      )
    })
    .join('')
  const valid = rows.filter((x) => measured(x.rtt))
  const peak = Math.max(0, ...valid.map((x) => x.rtt))
  const limit = peak || 1
  const from = rows[0].from,
    to = rows.at(-1).to
  const x = (t) => (300 * (t - from)) / (to - from)
  const marks = rows
    .map((r) => {
      const mid = x((r.from + r.to) / 2)
      if (!measured(r.rtt)) {
        const span = Math.min(10, 0.8 * (x(r.to) - x(r.from)))
        return '<path class="wq-gap" d="M' + (mid - span / 2) + ' 71h' + span + '"/>'
      }
      const w = Math.min(22, 0.8 * (x(r.to) - x(r.from)))
      const h = (70 * r.rtt) / limit
      return (
        '<rect class="wq-a" x="' +
        (mid - w / 2) +
        '" width="' +
        w +
        '" height="' +
        h +
        '" y="' +
        (72 - h) +
        '" rx="1"/>'
      )
    })
    .join('')
  const chart =
    valid.length < 2
      ? ''
      : `<figure class="wq-trend wq-latency"><figcaption>平均 RTT<small>峰值 ${ms(peak)}</small></figcaption>
  <svg aria-hidden="true" viewBox="0 0 300 75" preserveAspectRatio="none"><path class="wq-axis" d="M0 2H300 M0 37H300 M0 72H300"/>${marks}</svg>
  <div class="wq-range"><span>${date(from)}</span><span>${date(to)}</span></div>
  <p>空白为缺测，底部短线表示该时段全部探测失败。</p></figure>`
  const pages = Math.ceil(events.length / 12)
  state.page = Math.max(0, Math.min(state.page, pages - 1))
  const end = events.length - state.page * 12
  const log = events.length
    ? history(
        'events',
        '故障与恢复 · ' + events.length,
        (pages > 1
          ? `<div class="wq-pages"><button type="button" data-page="-1" ${state.page ? '' : 'disabled'}>上一页</button><span>${state.page + 1} / ${pages}</span><button type="button" data-page="1" ${state.page === pages - 1 ? 'disabled' : ''}>下一页</button></div>`
          : '') +
          list(
            events.slice(Math.max(0, end - 12), end),
            (e) =>
              `<strong>${date(e.at)} · ${name({ down: '确认离线', recovered: '恢复在线', observed: '异常观测或依据变化' }, e.event)}</strong><p>${e.state ? name(states, e.state) : '确认中'} · ${e.issues.map((k) => name(issues, k)).join('、') || '无附加诊断'}</p>`
          )
      )
    : '<p>所选时段没有记录到故障或诊断变化。</p>'
  return (
    `<label>探测目标<select data-series>${choices}</select></label>` +
    chart +
    log +
    history(
      'latency',
      '分时明细 · ' + rows.length,
      list(
        rows,
        (r) =>
          `<strong>${date(r.from)} 至 ${date(r.to)}</strong><p>${num(r.samples, ' 次')} · RTT ${ms(r.rtt)} · 抖动 ${ms(r.jitter)} · 失败率 ${num(r.lossPct, '%')}</p>`
      )
    ) +
    '<p>最多保留 2048 次目标观测。最早记录于 ' +
    date(d.probeOldest) +
    '。诊断依据来自当时的探测窗口。</p>'
  )
}
function report(d, ctx, state) {
  const date = (t) => (Number.isSafeInteger(t) && t > 0 ? stamp(t, 'display') : '—')
  const throughput = (mbps) => (measured(mbps) ? format(mbps * 125000, true, ctx.bits) : '—')
  const title = (t, b) => '<section><h3>' + t + '</h3>' + b + '</section>'
  const days = d.days.filter((x) => x.covered > 0 && measured(x.onlinePct) && x.onlinePct <= 100)
  const total = (k) => days.reduce((sum, x) => sum + x[k], 0)
  const covered = total('covered')
  const availability = covered
    ? stats([
        ['区间在线率', num(100 * (1 - total('offline') / covered), '%')],
        ['断网次数', num(total('count'))],
        ['离线累计', num(total('offline'), ' 秒')]
      ]) +
      trend(d.days, false, date) +
      history(
        'days',
        '每日明细',
        list(d.days, (x) =>
          x.covered > 0
            ? `<strong>${esc(x.date)} · 在线 ${num(x.onlinePct, '%')}</strong><p>覆盖 ${num(x.covered, ' 秒')} · 断网 ${num(x.count, ' 次')} · 累计 ${num(x.offline, ' 秒')} · 最长 ${num(x.longest, ' 秒')}</p>`
            : esc(x.date) + ' · 无覆盖'
        )
      )
    : '<p>所选时段暂无 WAN 覆盖</p>'
  const latest = [...d.speeds].reverse().find((s) => s.ok)
  const speeds =
    (latest
      ? stats([
          ['下载 Mbps', num(latest.down)],
          ['上传 Mbps', num(latest.up)]
        ]) +
        '<p>最近成功 · ' +
        date(latest.at) +
        '</p>'
      : '') +
    trend(d.speeds, true, date) +
    (d.speeds.length
      ? history(
          'speed',
          '测速明细',
          list(
            d.speeds,
            (s) =>
              `<strong>${date(s.at)} · ${s.ok ? '完成' : '未完成'}</strong><p>下载 ${throughput(s.down)} · 上传 ${throughput(s.up)} · 空载 ${ms(s.idle)} · 负载 ${ms(s.loaded)}</p><p>测速载荷 ↓ ${measured(s.downBytes) ? format(s.downBytes) : '—'} ↑ ${measured(s.upBytes) ? format(s.upBytes) : '—'}</p>`
          )
        )
      : '<p>所选时段暂无测速记录</p>')
  const publicLog = ctx.privacy
    ? ''
    : history(
        'public',
        '公网地址观测',
        list(
          d.publicChanges || [],
          (x) =>
            date(x.at) +
            ' · ' +
            esc(x.id) +
            series(x) +
            ' · ' +
            name(
              {
                baseline4: 'IPv4 首次观测',
                baseline6: 'IPv6 首次观测',
                changed4: 'IPv4 公网地址变化',
                changed6: 'IPv6 公网地址变化'
              },
              x.kind
            )
        ) +
          '<p>仅记录观测类型，最多显示 128 条。不同地址族分别建立基线。服务重启或更换端点后重新建立基线。</p>'
      )
  const diagnostics = d.issues.length
    ? list(d.issues, (s) => {
        const [k, ids] = s.split(':')
        return (
          name(issues, k) +
          ' · ' +
          (s === 'wan:telemetry' ? 'WAN 接口状态' : ctx.privacy ? '目标已隐藏' : esc(ids))
        )
      })
    : ''
  return (
    title('WAN · ' + name(states, d.wan), availability + '<p>在线率仅统计有覆盖的时段。</p>') +
    title(
      '测速历史' + (d.running ? ' · 进行中' : ''),
      (d.lastSpeed > 0 && (d.lastSpeed < ctx.from || d.lastSpeed >= ctx.to)
        ? '<p>最近测速启动于 ' + date(d.lastSpeed) + '，在所选区间之外。</p>'
        : '') + speeds
    ) +
    title(
      '实时探测',
      list(
        d.probes.filter((p) => !ctx.privacy || p.kind !== 'publicip'),
        (p) =>
          `<strong>${ctx.privacy ? '目标' : esc(p.id)} · ${protocol(p.kind)} · ${family(p.family)} · ${p.path === 'proxy' ? '代理' : '直接'} · ${p.state ? name(states, p.state) : '确认中'}</strong>${p.kind === 'publicip' ? '<p>公网观测 · ' + family(p.publicFamily) + '</p>' : ''}${stats(
            [
              ['平均 RTT', ms(p.rtt)],
              ['抖动', ms(p.jitter)],
              ['丢包', num(p.lossPct, '%')]
            ]
          )}<p>${date(p.at)} · ${num(p.samples, ' 次')}</p><p>${[
            ['DNS', p.dns],
            ['建连', p.connect],
            ['首字节', p.response]
          ]
            .filter(([, v]) => measured(v))
            .map(([k, v]) => k + ' ' + ms(v))
            .join(' · ')}</p>`
      ) +
        diagnostics +
        history(
          'help',
          '如何解读探测结果',
          '<p>接口在线不保证互联网可达。丢包按探测失败次数估算，权限和目标服务也可能影响结果。直接路径未显式设置代理，无法排除透明代理。代理失败也可能来自目标。</p>'
        )
    ) +
    title('探测历史', probeHistory(d, ctx, date, state)) +
    title(
      '重拨与地址变化',
      list(
        d.changes,
        (x) =>
          `${date(x.at)} · ${ctx.privacy ? 'WAN' : esc(x.name)} · ${redial(x)} ${ctx.privacy && x.address ? '••••' : esc(x.address)}`
      ) +
        '<p>接口地址经过 NAT 后可能与公网出口不同。仅协议明确为 PPPoE 时单独统计拨号。</p>' +
        publicLog
    )
  )
}
function renderReport(output, html) {
  const previous = [...output.querySelectorAll('section')].map((s) => s.scrollTop)
  const opened = new Set([...output.querySelectorAll('details[open]')].map((el) => el.dataset.history))
  const focus = output.contains(document.activeElement)
    ? document.activeElement.closest('details')?.dataset.history
    : null
  output.innerHTML = html
  for (const item of output.querySelectorAll('details')) {
    item.open = opened.has(item.dataset.history)
    if (item.dataset.history === focus) item.querySelector('summary').focus({ preventScroll: true })
  }
  output.querySelectorAll('section').forEach((s, i) => {
    s.scrollTop = previous[i] || 0
  })
}
function field(key, label, value, min, max) {
  return `<label>${label}<input name="${key}" ${min != null ? 'type="number" required min="' + min + '" max="' + max + '"' : 'type="password" autocomplete="new-password" maxlength="1024"'} value="${esc(value)}"></label>`
}
const toggle = (key, label, value) =>
  `<label class="wq-toggle"><input type="checkbox" name="${key}" ${value ? 'checked' : ''}>${label}</label>`
function editor(form, c) {
  const s = c.speed || {}
  form.innerHTML = `<h3>主动探测</h3>${toggle('enabled', '启用定期探测', c.enabled)}
 <div class="wq-fields">${field('interval', '间隔（秒）', c.interval ?? 60, 10, 3600)}${field('timeout', '超时（秒）', c.timeout ?? 4, 1, 8)}${field('fail', '连续失败次数', c.fail ?? 3, 1, 10)}${field('recover', '连续恢复次数', c.recover ?? 2, 1, 10)}</div>
 <p>最多 8 个目标。星号表示保留原地址。删除目标后，需重新填写位置变化的地址。</p>
 <p>公网地址探测仅访问你填写的 HTTPS 服务，服务会看到出口地址。响应须为单个纯文本公网 IP，最多 64 字节，不跟随重定向。</p>
 <div class="wq-targets"></div><button type="button">添加目标</button>
 <h3>测速</h3>${toggle('speed', '允许手动或定时测速', s.enabled)}
 <p>使用可信的 HTTP(S) 服务，每次最多下载和上传各 4 MiB。下载不足 64 KiB 时不计算下载速率。定时启用后可能立即测速。手动间隔至少 5 分钟。</p>
 <div class="wq-fields">${field('download', '下载地址（GET / HEAD）', s.download?.url)}${field('upload', '上传地址（POST）', s.upload?.url)}${field('minutes', '定时间隔（0 关闭，60–10080 分钟）', s.minutes ?? 0, 0, 10080)}</div>
 <button type="submit">保存设置</button>`
  const box = form.querySelector('.wq-targets'),
    add = form.querySelector('button')
  function target(t = {}) {
    if (box.children.length >= 8) return
    const row = document.createElement('fieldset')
    row.innerHTML = `<legend>探测目标</legend><label>标识<input name="id" required maxlength="24" pattern="[a-zA-Z0-9_\\-]{1,24}" value="${esc(t.id)}"></label>
 <label>协议<select name="kind">${['http', 'tcp', 'dns', 'icmp', 'publicip'].map((k) => '<option value="' + k + '" ' + (t.kind === k ? 'selected' : '') + '>' + (k === 'publicip' ? '公网地址（HTTPS）' : k) + '</option>').join('')}</select></label>
 ${field('url', '', t.url)}<label>查询域名<input name="domain" maxlength="253" value="${esc(t.domain)}"></label>
 ${toggle('useProxy', '使用 HTTP 代理', Boolean(t.proxy?.url))}
 ${field('proxy', 'HTTP 代理地址', t.proxy?.url)}<button type="button">删除目标</button>`
    box.append(row)
    const f = row.elements
    f.url.required = true
    function sync() {
      const k = f.kind.value
      f.domain.disabled = k !== 'dns'
      f.domain.required = !f.domain.disabled
      f.domain.parentElement.hidden = f.domain.disabled
      f.useProxy.parentElement.hidden = k !== 'http'
      f.proxy.disabled = k !== 'http' || !f.useProxy.checked
      f.proxy.required = !f.proxy.disabled
      f.proxy.parentElement.hidden = f.proxy.disabled
      f.url.parentElement.firstChild === f.url && f.url.before(document.createTextNode(' '))
      f.url.parentElement.firstChild.textContent = {
        icmp: '目标 IP',
        tcp: '目标 IP 和端口（IP:端口）',
        http: 'HTTP(S) 地址',
        publicip: '公网地址查询服务（HTTPS）',
        dns: 'DNS 服务器（IP:端口）'
      }[k]
    }
    function pathChanged() {
      if (f.url.value === '********') {
        f.url.value = ''
        f.url.placeholder = '代理路径已变更，请重新填写目标地址'
      }
      sync()
    }
    f.useProxy.onchange = pathChanged
    f.proxy.oninput = pathChanged
    f.kind.onchange = () => {
      f.url.value = ''
      sync()
    }
    sync()
    row.querySelector('button').onclick = () => {
      for (let x = row.nextElementSibling; x; x = x.nextElementSibling) {
        for (const input of [x.elements.url, x.elements.proxy])
          if (input.value === '********') {
            input.value = ''
            input.required = !input.disabled
          }
      }
      row.remove()
      add.disabled = false
    }
    add.disabled = box.children.length >= 8
  }
  add.onclick = () => target()
  for (const t of c.targets || []) target(t)
}
function payload(form) {
  const f = form.elements
  const targets = [...form.querySelectorAll('fieldset')].map((row) => {
    const x = row.elements
    if (x.kind.value === 'publicip' && x.url.value.trim() !== '********') {
      const raw = x.url.value.trim()
      try {
        const dest = new URL(raw)
        if (!raw.startsWith('https://') || dest.username || dest.password || /[#\\]/.test(raw))
          throw Error()
      } catch {
        throw Error('public_url')
      }
    }
    return {
      id: x.id.value,
      kind: x.kind.value,
      url: x.url.value.trim(),
      ...(x.kind.value === 'http' && x.url.value.trim() !== '********'
        ? { secret: x.url.value.trim() }
        : {}),
      domain: x.domain.disabled ? '' : x.domain.value.trim(),
      proxy: { url: x.proxy.disabled ? '' : x.proxy.value.trim() }
    }
  })
  if (f.enabled.checked && !targets.length) throw Error('need_target')
  if (new Set(targets.map((t) => t.id)).size !== targets.length) throw Error('duplicate_id')
  if (f.minutes.valueAsNumber > 0 && f.minutes.valueAsNumber < 60) throw Error('minutes')
  if (f.speed.checked && (!f.download.value.trim() || !f.upload.value.trim())) throw Error('need_speed')
  return {
    enabled: f.enabled.checked,
    interval: +f.interval.value,
    timeout: +f.timeout.value,
    fail: +f.fail.value,
    recover: +f.recover.value,
    targets,
    speed: {
      enabled: f.speed.checked,
      minutes: +f.minutes.value,
      download: { url: f.download.value.trim() },
      upload: { url: f.upload.value.trim() }
    }
  }
}
export async function mount(root, ctx) {
  root.innerHTML =
    '<div class="wq"><div role="status">正在读取网络质量…</div><div class="wq-report"></div><div class="wq-admin"></div></div>'
  const output = root.querySelector('.wq-report'),
    status = root.querySelector('[role=status]'),
    admin = root.querySelector('.wq-admin')
  const state = { page: 0 }
  let data,
    timer,
    budget = 0,
    manual = false
  const stop = () => {
    clearTimeout(timer)
    budget = 0
    manual = false
  }
  ctx.signal.addEventListener?.('abort', stop, { once: true })
  function poll() {
    clearTimeout(timer)
    if (ctx.signal.aborted || !budget) return
    timer = setTimeout(() => {
      budget--
      void refresh()
    }, 2000)
  }
  function draw() {
    if (!data || ctx.signal.aborted || mode !== access()) return
    const focus = output.contains(document.activeElement) ? document.activeElement : null
    const selector = focus?.matches('[data-series]')
      ? '[data-series]'
      : focus?.matches('[data-page]')
        ? '[data-page="' + focus.dataset.page + '"]'
        : null
    renderReport(output, report(data, ctx, state))
    if (selector) output.querySelector(selector)?.focus({ preventScroll: true })
  }
  output.onchange = (e) => {
    if (e.target.matches('[data-series]')) {
      state.key = state.ids[e.target.selectedIndex]
      state.page = 0
      draw()
    }
  }
  output.onclick = (e) => {
    const button = e.target.closest('[data-page]')
    if (button) {
      state.page += Number(button.dataset.page)
      draw()
    }
  }
  let mode,
    generation = 0,
    seq = 0,
    summaryVersion,
    running = null,
    updateButton = () => {}
  const access = () => (ctx.privacy ? 'private' : ctx.writable ? 'write' : 'read')
  async function configure(ticket) {
    const valid = () => !ctx.signal.aborted && ticket === generation && access() === 'write'
    let c
    try {
      c = await ctx.config('quality')
    } catch {
      if (valid()) {
        admin.textContent = '读取质量设置失败，请刷新重试'
        mode = undefined
      }
      return
    }
    if (!valid()) return
    admin.innerHTML =
      '<button type="button" disabled>立即测速</button><div role="status"></div><form></form><button type="button" hidden>放弃草稿并重新读取设置</button>'
    const run = admin.querySelector('button'),
      form = admin.querySelector('form')
    const note = admin.querySelector('[role=status]'),
      reload = admin.lastElementChild
    reload.onclick = () => {
      if (!valid() || form.inert) return
      mode = undefined
      void refresh()
    }
    let busy = false
    // The session may have read another version since this form was rendered.
    const versionOf = (config) => ctx.revision?.('quality', config)
    let version = versionOf(c),
      syncWarning
    const conflict = () => {
      const first = reload.hidden
      reload.hidden = false
      note.textContent =
        syncWarning ||
        '配置版本缺失、已在其他会话更新或服务已重启。草稿仍保留，请重新读取设置后再保存或测速。'
      if (first) ctx.toast(note.textContent)
    }
    const sync = () => {
      // Either initial read may finish first. Older servers omit the revision.
      const mismatch = summaryVersion !== undefined && summaryVersion !== version
      if (valid() && !form.inert && (!reload.hidden || mismatch)) conflict()
      form.querySelector('[type=submit]').disabled = busy || !reload.hidden || !valid()
      run.disabled =
        !valid() || busy || form.inert || !reload.hidden || running !== false || c.speed?.enabled !== true
    }
    updateButton = sync
    editor(form, c)
    if (typeof version !== 'string' || !version) conflict()
    sync()
    form.onsubmit = async (e) => {
      e.preventDefault()
      if (!valid() || form.inert || busy || !reload.hidden) return
      form.inert = true
      sync()
      try {
        const { next, warning } = await saveConfig(ctx, 'quality', payload(form), version)
        if (!valid()) return
        if (!next && warning) {
          syncWarning = warning
          editor(form, c)
          return conflict()
        }
        version = versionOf(next)
        if (typeof version !== 'string' || !version) {
          conflict()
          return
        }
        c = next
        // Supersede any summary requested before this save.
        summaryVersion = undefined
        editor(form, c)
        reload.hidden = true
        note.textContent =
          warning || (c.enabled ? '设置已保存，探测已启用。' : '设置已保存，主动探测已关闭。')
        ctx.toast(warning || '设置已保存')
        await refresh()
      } catch (err) {
        if (valid()) {
          const code = err?.code || err?.message
          if (code === 'config_changed') return conflict()
          const hints = new Map([
            ['public_url', '请填写不含登录信息或片段的 HTTPS 公网地址查询服务。'],
            ['need_target', '请先添加探测目标。'],
            ['duplicate_id', '每个目标的标识必须唯一。'],
            ['minutes', '定时间隔请填 0 或 60 至 10080 分钟。'],
            ['need_speed', '请同时填写下载和上传地址。']
          ])
          note.textContent =
            hints.get(code) ||
            (code === 'missing_secret'
              ? '地址或代理路径已变化，请重新填写相关地址。'
              : '保存失败，草稿已保留。请检查目标、代理路径和间隔。')
          ctx.toast(note.textContent)
        }
      } finally {
        form.inert = false
        sync()
      }
    }
    run.onclick = async () => {
      if (
        !valid() ||
        busy ||
        form.inert ||
        !reload.hidden ||
        running !== false ||
        c.speed?.enabled !== true
      )
        return
      busy = true
      sync()
      try {
        await ctx.write('quality.speed', { revision: version })
        if (valid()) {
          budget = 18
          manual = true
          note.textContent = '测速已开始，请稍候。'
          ctx.toast('测速已开始')
        }
      } catch (err) {
        if (valid()) {
          if ((err?.code || err?.message) === 'config_changed') return conflict()
          note.textContent = '无法开始测速，请确认已启用测速，且距上次启动满 5 分钟。'
          ctx.toast(note.textContent)
        }
      } finally {
        if (valid()) await refresh()
        busy = false
        sync()
      }
    }
  }
  async function refresh() {
    if (ctx.signal.aborted) return
    const ticket = ++seq
    let setup
    if (mode !== access()) {
      stop()
      data = null
      summaryVersion = undefined
      state.key = null
      state.ids = []
      mode = access()
      generation++
      admin.replaceChildren()
      output.replaceChildren()
      updateButton = () => {}
      running = null
      if (mode === 'write') setup = configure(generation)
    }
    try {
      const d = await ctx.read('quality.summary', { from: ctx.from, to: ctx.to, zone: ctx.zone })
      if (ctx.signal.aborted || ticket !== seq) return
      summaryVersion = d.revision
      data = d
      draw()
      status.textContent = ''
      if (d.running && !running && !manual) budget = 18
      running = !!d.running
      if (running) {
        if (budget) poll()
        else if (manual) status.textContent = '测速状态尚未确认，请刷新页面。'
      } else {
        if (manual) {
          const note = admin.querySelector('[role=status]')
          const started = d.lastSpeed || ctx.now
          const result = d.speeds.find((s) => s.at === started)
          if (note)
            note.textContent =
              started < ctx.from || started >= ctx.to
                ? '测速已结束，启动时间在所选区间之外。请切换至最近时段查看。'
                : result?.ok
                  ? '测速已完成。'
                  : result
                    ? '测速未完成，请检查服务响应和下载载荷。'
                    : '测速已结束，所选时段没有对应记录。'
        }
        stop()
      }
      updateButton()
    } catch (err) {
      if (ticket === seq && !ctx.signal.aborted) {
        const changed = (err?.code || err?.message) === 'config_changed'
        if (changed) summaryVersion = null
        status.textContent = changed ? '质量配置已变化，请重新读取。' : '读取失败，请刷新重试'
        output.replaceChildren()
        if (budget) poll()
        else if (manual) {
          const note = admin.querySelector('[role=status]')
          if (note) note.textContent = '测速状态读取失败，请刷新页面。'
        }
        running = true
        updateButton()
      }
    }
    await setup
  }
  // The host serializes returned promises. Let privacy changes revoke
  // controls immediately, while seq discards superseded reports.
  ctx.refresh(() => {
    void refresh()
  })
  await refresh()
}
