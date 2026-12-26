import { esc, format } from '../lib.js'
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
function report(d, ctx) {
  const date = (t) =>
    Number.isSafeInteger(t) ? esc(new Date(t * 1000).toLocaleString('zh-CN', { timeZone: ctx.zone })) : '—'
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
              `<strong>${date(s.at)} · ${s.ok ? '完成' : '未完成'}</strong><p>下载 ${num(s.down, ' Mbps')} · 上传 ${num(s.up, ' Mbps')} · 空载 ${ms(s.idle)} · 负载 ${ms(s.loaded)}</p><p>测速载荷 ↓ ${measured(s.downBytes) ? format(s.downBytes) : '—'} ↑ ${measured(s.upBytes) ? format(s.upBytes) : '—'}</p>`
          )
        )
      : '<p>所选时段暂无测速记录</p>')
  const diagnostics = d.issues.length
    ? list(d.issues, (s) => {
        const [k, ids] = s.split(':')
        return (
          name(issues, k) +
          ' · ' +
          (ids === 'telemetry' ? 'WAN 接口状态' : ctx.privacy ? '目标已隐藏' : esc(ids))
        )
      })
    : ''
  return (
    title('WAN · ' + name(states, d.wan), availability + '<p>在线率仅统计有覆盖的时段。</p>') +
    title('测速历史' + (d.running ? ' · 进行中' : ''), speeds) +
    title(
      '实时探测',
      list(
        d.probes,
        (p) =>
          `<strong>${ctx.privacy ? '目标' : esc(p.id)} · ${esc(p.kind)} · ${p.path === 'proxy' ? '代理' : '直接'} · ${p.state ? name(states, p.state) : '确认中'}</strong>${stats(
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
    title(
      '重拨与地址变化',
      list(
        d.changes,
        (x) =>
          `${date(x.at)} · ${ctx.privacy ? 'WAN' : esc(x.name)} · ${name(kinds, x.kind)} ${ctx.privacy && x.address ? '••••' : esc(x.address)}`
      ) + '<p>接口地址经过 NAT 后可能与公网出口不同。</p>'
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
 <div class="wq-targets"></div><button type="button">添加目标</button>
 <h3>测速</h3>${toggle('speed', '允许手动或定时测速', s.enabled)}
 <p>使用可信的 HTTP(S) 服务，每次最多下载和上传各 4 MiB。定时启用后可能立即测速。手动间隔至少 5 分钟。</p>
 <div class="wq-fields">${field('download', '下载地址（GET / HEAD）', s.download?.url)}${field('upload', '上传地址（POST）', s.upload?.url)}${field('minutes', '定时间隔（0 关闭，60–10080 分钟）', s.minutes ?? 0, 0, 10080)}</div>
 <button type="submit">保存设置</button>`
  const box = form.querySelector('.wq-targets'),
    add = form.querySelector('button')
  function target(t = {}) {
    if (box.children.length >= 8) return
    const row = document.createElement('fieldset')
    row.innerHTML = `<legend>探测目标</legend><label>标识<input name="id" required maxlength="24" pattern="[a-zA-Z0-9_\\-]{1,24}" value="${esc(t.id)}"></label>
 <label>协议<select name="kind">${['http', 'tcp', 'dns', 'icmp'].map((k) => '<option ' + (t.kind === k ? 'selected' : '') + '>' + k + '</option>').join('')}</select></label>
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
    return {
      id: x.id.value,
      kind: x.kind.value,
      url: x.url.value.trim(),
      ...(x.kind.value === 'http' && x.url.value.trim() !== '********' ? { secret: x.url.value.trim() } : {}),
      domain: x.domain.disabled ? '' : x.domain.value.trim(),
      proxy: { url: x.proxy.disabled ? '' : x.proxy.value.trim() }
    }
  })
  if (
    (f.enabled.checked && !targets.length) ||
    new Set(targets.map((t) => t.id)).size !== targets.length ||
    (f.minutes.valueAsNumber > 0 && f.minutes.valueAsNumber < 60) ||
    (f.speed.checked && (!f.download.value.trim() || !f.upload.value.trim()))
  )
    throw Error()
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
  let mode,
    revision = 0,
    seq = 0,
    running = true,
    updateButton = () => {}
  const access = () => (ctx.privacy ? 'private' : ctx.writable ? 'write' : 'read')
  async function configure(ticket) {
    const valid = () => !ctx.signal.aborted && ticket === revision && access() === 'write'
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
    admin.innerHTML = '<button type="button" disabled>立即测速</button><form></form>'
    const run = admin.querySelector('button'),
      form = admin.querySelector('form')
    let busy = false
    const sync = () => {
      run.disabled = !valid() || busy || running || c.speed?.enabled !== true
    }
    updateButton = sync
    editor(form, c)
    sync()
    form.onsubmit = async (e) => {
      e.preventDefault()
      if (!valid() || form.inert) return
      form.inert = true
      try {
        const next = await ctx.save('quality', payload(form))
        if (!valid()) return
        c = next
        editor(form, c)
        sync()
        ctx.toast('设置已保存')
        await refresh()
      } catch {
        if (valid()) ctx.toast('保存失败，请检查目标、代理路径和间隔')
      } finally {
        form.inert = false
      }
    }
    run.onclick = async () => {
      if (!valid() || busy || running || c.speed?.enabled !== true) return
      busy = true
      sync()
      try {
        await ctx.write('quality.speed', {})
        if (valid()) ctx.toast('测速已开始')
      } catch {
        if (valid()) ctx.toast('无法开始测速，请检查设置和冷却时间')
      } finally {
        busy = false
        if (valid()) await refresh()
      }
    }
  }
  async function refresh() {
    if (ctx.signal.aborted) return
    const ticket = ++seq
    let setup
    if (mode !== access()) {
      mode = access()
      revision++
      admin.replaceChildren()
      output.replaceChildren()
      updateButton = () => {}
      running = true
      if (mode === 'write') setup = configure(revision)
    }
    try {
      const d = await ctx.read('quality.summary', { from: ctx.from, to: ctx.to, zone: ctx.zone })
      if (ctx.signal.aborted || ticket !== seq) return
      renderReport(output, report(d, ctx))
      status.textContent = ''
      running = !!d.running
      updateButton()
    } catch {
      if (ticket === seq && !ctx.signal.aborted) {
        status.textContent = '读取失败，请刷新重试'
        output.replaceChildren()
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
