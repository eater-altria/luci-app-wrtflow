import { esc } from '../lib.js'
import { connect, measured, coverage } from './diagnostics.js'

const port = (n) => Number.isInteger(n) && n > 0 && n <= 65535
function valid(s) {
  return (
    typeof s.name === 'string' &&
    s.name.trim() &&
    [...s.name].length <= 64 &&
    typeof s.ip === 'string' &&
    /^[a-fA-F0-9:.]{2,45}$/.test(s.ip) &&
    ['tcp', 'udp'].includes(s.proto) &&
    port(s.external) &&
    port(s.port)
  )
}
function serviceForm(s = {}) {
  return `<div class="wf-svc-fields">
 <label>名称<input name="name" required maxlength="64" value="${esc(s.name)}"></label>
 <label>协议<select name="proto"><option value="tcp">TCP</option><option value="udp" ${s.proto === 'udp' ? 'selected' : ''}>UDP</option></select></label>
 <label>后端 IP<input name="ip" required maxlength="45" value="${esc(s.ip)}"></label>
 <label>外部端口<input type="number" name="external" required min="1" max="65535" value="${esc(s.external)}"></label>
 <label>后端端口<input type="number" name="port" required min="1" max="65535" value="${esc(s.port)}"></label>
 <button type="button" data-remove>移除</button></div>`
}
function editor(c) {
  return `<details><summary>转发服务设置</summary><form><fieldset>
 <label class="wf-svc-check"><input name="autoServices" type="checkbox" ${c.autoServices ? 'checked' : ''}>自动发现 UCI 端口转发</label>
 <p>每 30 秒自动读取一次本机端口转发规则。手动添加的条目优先，手动与自动合计最多 32 项；仅支持单个端口，这里只做流量统计，不会新增或修改防火墙端口转发。</p>
 <div data-rows>${(c.services || []).map(serviceForm).join('')}</div>
 <button type="button" data-add>添加服务</button> <button type="submit">保存设置</button>
 </fieldset><output role="status"></output></form></details>`
}
function parse(form) {
  const services = []
  const keys = new Set()
  for (const row of form.querySelectorAll('.wf-svc-fields')) {
    const read = (k) => row.querySelector('[name="' + k + '"]').value.trim()
    const s = {
      name: read('name'),
      ip: read('ip'),
      proto: read('proto'),
      port: Number(read('port')),
      external: Number(read('external'))
    }
    const key = [s.ip, s.proto, s.port, s.external].join(',')
    if (!valid(s) || keys.has(key) || services.length >= 32) throw Error()
    services.push(s)
    keys.add(key)
  }
  return { services, autoServices: form.elements.autoServices.checked }
}
function render({ services }, ctx) {
  if (!Array.isArray(services) || services.length > 1024) throw Error()
  if (!services.length)
    return '<section><h3>暂无转发服务记录</h3><p>所选时段内还没有记录到服务流量。请检查时间范围、上方服务设置和内网网段；新规则生效后需连续两次有效采样才会显示。</p></section>'
  const pair = (label, d, u, t) => {
    if (!Number.isSafeInteger(t) || t < 0 || d < 0 || u < 0) throw Error()
    return `<div><strong>${label}</strong>${t ? `<div>↓ ${measured(d)}　↑ ${measured(u)}</div>` : ''}<small>${coverage(t, ctx)}</small></div>`
  }
  const groups = { tcp: [], udp: [] }
  services.forEach((s, i) => {
    if (!valid(s)) throw Error()
    groups[s.proto].push(`<section><h4>${ctx.privacy ? '服务 ' + (i + 1) : esc(s.name)}</h4>
 <p>${s.proto.toUpperCase()} ${ctx.privacy ? '' : s.external + ' → ' + esc(s.ip.includes(':') ? '[' + s.ip + ']' : s.ip) + ':' + s.port}</p>
 <div class="wf-svc-grid">${pair('外网入站', s.down, s.up, s.seconds)}${pair('内网回流', s.hairpinDown, s.hairpinUp, s.hairpinSeconds)}</div></section>`)
  })
  const protocols = Object.keys(groups).filter((p) => groups[p].length)
  return `<div class="wf-svc-tabs" role="group" aria-label="筛选服务协议">${['all', ...protocols].map((p) => `<button type="button" data-keep="${p}" data-filter="${p}">${p === 'all' ? '全部' : p.toUpperCase()}</button>`).join('')}</div>
 ${protocols.map((p) => `<div data-protocol="${p}"><h3>${p.toUpperCase()} · ${groups[p].length} 项</h3>${groups[p].join('')}</div>`).join('')}`
}
export async function mount(root, ctx) {
  root.innerHTML = `<div class="wf-svc"><div class="wf-svc-head"><h2>转发服务</h2><button type="button" data-diag>查看计量诊断</button></div><p>仅统计经过端口转发（DNAT）的 TCP 和 UDP 连接：后端收到的流量记为下载，返回的流量记为上传；外网入站与内网回流分别按请求入口和回复出口归类。若存在非对称路由，回复流量可能漏计或归入另一类；路由器自身主动发起的连接、反向代理重新建立的连接均不计入，开启流量卸载也可能导致漏计。</p><section data-editor></section><div data-live>正在读取…</div></div>`
  const config = root.querySelector('[data-editor]')
  config.onclick = (e) => {
    if (!ctx.writable || ctx.privacy) return
    if (e.target.closest('[data-add]')) {
      const rows = config.querySelector('[data-rows]')
      if (rows.childElementCount >= 32) {
        config.querySelector('output').textContent = '手动添加的服务已达 32 项上限。'
        return
      }
      rows.insertAdjacentHTML('beforeend', serviceForm())
      rows.lastElementChild.querySelector('input').focus()
    }
    if (e.target.closest('[data-remove]')) e.target.closest('.wf-svc-fields').remove()
  }
  root.querySelector('[data-diag]').onclick = () => ctx.go('diagnostics')
  let selected = 'all'
  await connect(root, ctx, 'traffic.services', render, editor, parse, (view) => {
    const tabs = view.querySelectorAll('[data-filter]')
    const apply = (proto) => {
      selected = proto
      for (const tab of tabs) tab.setAttribute('aria-pressed', String(tab.dataset.filter === proto))
      for (const group of view.querySelectorAll('[data-protocol]'))
        group.hidden = proto !== 'all' && group.dataset.protocol !== proto
    }
    for (const tab of tabs) tab.onclick = () => apply(tab.dataset.filter)
    apply([...tabs].some((tab) => tab.dataset.filter === selected) ? selected : 'all')
  })
}
