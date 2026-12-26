import { esc, icon, format, stamp, duration } from '../lib.js'

const profiles = { lite: '轻量', standard: '标准', advanced: '增强' }
const operations = {
  reload: '加载历史',
  save: '保存历史',
  backup: '立即备份',
  scheduled: '定时备份',
  restore: '恢复历史',
  delete: '删除备份',
  maintain: '清理历史'
}
const results = { ok: '完成', failed: '失败', running: '进行中' }
const problems = {
  backup_unavailable: '备份目录不可用，请检查备份挂载点、目录权限和剩余空间。',
  write: '历史写入失败，请检查挂载、目录权限和剩余空间。',
  damaged: '部分历史损坏，请检查介质并核对备份。',
  pruned: '历史已按容量上限裁剪，实际保留时间可能缩短。',
  unavailable: '存储不可用，请检查挂载、目录权限和剩余空间。'
}
const kinds = { manual: '手动', scheduled: '定时', local: '本地' }
const links = [
  ['devices', '终端管理', 'monitor-smartphone'],
  ['analytics', '流量分析', 'chart-line'],
  ['services', '网络服务', 'network'],
  ['quality', '质量探测', 'activity'],
  ['alerts', '告警规则', 'bell'],
  ['integrations', '外部集成', 'cable'],
  ['diagnostics', '网络诊断', 'cpu']
]
const schema = {
  system: {
    interval: ['采样间隔', '秒', 1, 15],
    saveMinutes: ['保存间隔', '分钟', 1, 1440],
    downMbps: ['下载带宽', 'Mbps', 0, 1e6, true],
    upMbps: ['上传带宽', 'Mbps', 0, 1e6, true]
  },
  storage: {
    days: ['保留天数', '天', 1, 36500],
    limitMiB: ['历史容量', 'MiB', 1, 4096],
    backupHours: ['备份间隔', '小时', 0, 8760],
    backupCount: ['保留定时备份', '份', 1, 32]
  }
}
const lookup = (dict, key, fallback = '—') => (Object.hasOwn(dict, key) ? dict[key] : fallback)
const bytes = (n) => (Number.isFinite(n) && n >= 0 ? format(n) : '—')
const time = (n) => (Number.isFinite(n) && n > 0 ? stamp(n, 'display') : '—')
const number = (n) => (Number.isFinite(n) ? n.toLocaleString('zh-CN') : '—')
const heading = (glyph, text) => `<h2>${icon(glyph)}${text}</h2>`
const facts = (items) =>
  `<dl>${items.map(([name, value]) => `<div><dt>${name}</dt><dd>${esc(value)}</dd></div>`).join('')}</dl>`
function validDir(path) {
  return (
    path === '' ||
    (new TextEncoder().encode(path).byteLength <= 240 &&
      /^\/(mnt|tmp|etc|usr\/lib)\//.test(path) &&
      path.endsWith('/wrtflow') &&
      !/[\\\0\r\n]/.test(path) &&
      path
        .slice(1)
        .split('/')
        .every((x) => x && x !== '.' && x !== '..'))
  )
}
function fields(module) {
  return (
    '<div class="ws-fields">' +
    Object.entries(schema[module])
      .map(
        ([id, [label, unit, min, max, decimal]]) =>
          `<label>${label}<span><input type="number" required name="${id}" min="${min}" max="${max}" step="${decimal ? 'any' : 1}" inputmode="${decimal ? 'decimal' : 'numeric'}">${unit}</span></label>`
      )
      .join('') +
    '</div>'
  )
}
function configForm(module, title, glyph, content) {
  return `<form class="panel" data-config="${module}">${heading(glyph, title)}
    <fieldset disabled>${content}</fieldset>
    <div class="ws-row"><span role="status">正在读取配置…</span>
      <button type="submit" class="primary" disabled>保存${title}</button>
      <button type="button" data-discard hidden>放弃修改并重新读取</button></div></form>`
}
const layout = `<div class="ws-top"><p data-access></p><button type="button" data-refresh>${icon('refresh-cw')}刷新状态</button></div>
  <div class="ws-grid">
    <section class="panel">${heading('cpu', '运行状态')}<div data-system>正在读取…</div></section>
    <section class="panel">${heading('hard-drive', '历史空间')}<div data-storage>正在读取…</div></section>
    ${configForm(
      'system',
      '运行配置',
      'sliders-horizontal',
      `
      <label>资源档位<select required name="profile">${Object.entries(profiles)
        .map(([k, v]) => `<option value="${k}">${v}</option>`)
        .join('')}</select></label>
      <div data-budget></div>
      <p>预算限制历史精度和并发读取。内存紧张时，旧记录会先合并，必要时淘汰。堆预算不等于进程总内存。</p>
      ${fields('system')}
      <p>采样越密，短时峰值越清晰。保存越频繁，断电时可能丢失的数据越少，介质写入也越多。带宽填 0 时不计算该方向的利用率。</p>`
    )}
    ${configForm(
      'storage',
      '存储策略',
      'database',
      `
      ${fields('storage')}
      <p>先达到的时间或容量上限会缩短保留期。备份另占空间，手动备份不参与定时轮换。备份间隔填 0 可停用定时备份。</p>
      <label data-dir>备份目录<input name="backupDir" autocomplete="off" spellcheck="false" placeholder="留空使用历史目录"></label>
      <label data-dir>备份挂载点（可选）<input name="backupMount" autocomplete="off" spellcheck="false" placeholder="例如 /mnt/nas" aria-describedby="ws-mount-help"></label>
      <p id="ws-mount-help">请在挂载点下使用专用的 wrtflow 子目录。使用 /mnt 下的目录时，留空要求备份目录的直接父目录已挂载。若备份到 /mnt/nas/archive/wrtflow，实际挂载点为 /mnt/nas，请填写 /mnt/nas。</p>
      <p>备份目录留空或位于 /tmp、/etc、/usr/lib 下时，挂载点请留空。临时目录重启后可能丢失，建议将重要备份另存。</p>`
    )}
  </div>
  <section class="panel ws-backups">
    <div class="ws-row">${heading('clock-3', '备份与恢复')}<button data-op="backup" class="primary" disabled>${icon('database')}立即备份</button></div>
    <p>仅备份历史数据，不包含配置和密码。恢复前请确认来源可信。</p>
    <div data-last></div><p role="status" data-feedback></p>
    <div class="ws-picker"><label>可用备份<select data-backups disabled></select></label>
      <button data-op="restore" disabled>恢复所选备份</button><button data-op="delete" class="ws-danger" disabled>删除备份</button></div>
    <p data-selection></p>
    <div class="ws-row ws-clean"><p>按已保存的策略整理过期和超额历史。</p><button data-op="maintain" class="ws-danger" disabled>清理历史</button></div>
  </section>
  <section class="panel">${heading('settings', '更多设置')}
    <a class="ws-uci" href="/cgi-bin/luci/admin/status/wrtflow/settings">${icon('arrow-up-left')}在 LuCI 设置历史路径与转发计量</a>
    <div class="ws-links">${links.map(([view, label, glyph]) => `<button data-dest="${view}">${icon(glyph)}${label}${icon('chevron-right')}</button>`).join('')}</div>
  </section>
  <dialog aria-labelledby="ws-confirm-heading">
    <h2 id="ws-confirm-heading"></h2><p data-warning></p><strong data-choice></strong>
    <div class="dialog-actions"><button autofocus data-cancel>取消</button><button data-confirm class="ws-danger"></button></div>
  </dialog>`

function systemHTML(st, privacy) {
  if (!st) return '<p class="ws-danger">运行状态暂不可用，请刷新重试。</p>'
  const uptime = st.started > 0 && st.now >= st.started ? duration(st.now - st.started) : '—'
  const clock = st.clockStable === true ? '时钟稳定' : st.clockStable === false ? '时钟未稳定' : '时钟未知'
  const sync =
    st.timeSync === 'synchronized' ? '已同步' : st.timeSync === 'unsynchronized' ? '未同步' : '无法确认'
  const issues = Array.isArray(st.issues) ? st.issues : []
  const used = st.historyUsage
  const ratio = (n, limit) =>
    Number.isFinite(n) && Number.isFinite(limit) ? number(n) + ' / ' + number(limit) : '—'
  return (
    `<div class="ws-highlight"><strong>${lookup(profiles, st.profile)}</strong><span>${clock}</span></div>` +
    facts([
      ['内核校时', sync],
      ['已运行', uptime],
      ['最近采样', time(st.last)],
      ['采样间隔', st.interval > 0 ? number(st.interval) + ' 秒' : '—'],
      ['保存间隔', st.saveMinutes > 0 ? number(st.saveMinutes) + ' 分钟' : '—'],
      ['内存读数', ratio(used?.readings, used?.readingLimit)],
      ['历史帧数', ratio(used?.frames, used?.frameLimit)]
    ]) +
    (st.timeSync === 'synchronized'
      ? ''
      : '<p>请核对路由器时间，检查 NTP 服务和时间服务器连接。时钟稳定性用于判断能否安全计算流量增量。</p>') +
    (used?.reservedFrames > 0 ? `<p>另有 ${number(used.reservedFrames)} 帧等待持久化。</p>` : '') +
    (privacy && issues.length
      ? `<p>有 ${issues.length} 项提示，隐私模式已隐藏详情。</p>`
      : issues.map((i) => `<p class="ws-alert">${esc(i.message)} ${esc(i.advice)}</p>`).join(''))
  )
}
function usageLabel(pct) {
  if (pct > 0 && pct < 1) return '<1%'
  if (pct > 99 && pct < 100) return '>99%'
  if (pct > 100 && pct < 101) return '>100%'
  return number(Math.round(pct)) + '%'
}
function storageHTML(st, privacy, policy) {
  if (!st) return '<p class="ws-danger">无法读取存储状态，已暂停管理操作。请刷新重试。</p>'
  const pct =
    Number.isFinite(st.bytes) && st.bytes >= 0 && Number.isFinite(st.limit) && st.limit > 0
      ? (100 * st.bytes) / st.limit
      : null
  const usage = pct == null ? '' : esc(usageLabel(pct))
  return `<div class="ws-highlight"><strong>${bytes(st.bytes)}</strong><span>上限 ${bytes(st.limit)}${pct == null ? '' : ' · 已用 ' + usage}</span></div>
    ${pct == null ? '' : `<progress aria-label="历史空间使用率" aria-valuetext="${usage}" value="${Math.min(100, pct)}" max="100"></progress>`}
    ${facts([
      ['磁盘最早记录', time(st.earliest)],
      ['内存最早记录', time(st.memoryEarliest)],
      ['预计保留', Number.isFinite(st.estimatedDays) ? number(st.estimatedDays) + ' 天' : '—'],
      ['已写入', bytes(st.writtenBytes)],
      ['最近保存', time(st.lastSave)]
    ])}
    ${
      policy
        ? `<div class="ws-policy">
      <p>最多保留 ${number(policy.days)} 天，超限提前裁剪。</p>
      <p>${policy.backupHours === 0 ? '已停用定时备份' : `每 ${number(policy.backupHours)} 小时定时备份，保留 ${number(policy.backupCount)} 份`}。</p>
    </div>`
        : ''
    }
    <p>历史目录　${privacy ? '已隐藏' : esc(st.path || '—')}</p>
    ${st.legacyBytes > 0 ? `<p>旧版历史已独立保留 · ${bytes(st.legacyBytes)}，不计入当前历史上限。</p>` : ''}
    ${st.legacyChanged ? '<p class="ws-alert">旧版历史在升级后已变化，两个版本的数据分开保留。请核对回滚期间的记录。</p>' : ''}
    ${st.stateProblem ? '<p class="ws-alert">运行状态保存失败，请检查挂载和写入权限。</p>' : ''}
    ${st.backupProblem ? `<p class="ws-alert">${lookup({ manual: '手动备份', scheduled: '定时备份', both: '手动及定时备份', inventory: '备份清单' }, st.backupProblem, '备份')}异常，请检查挂载、目录权限和剩余空间。</p>` : ''}
    ${st.problem && !(st.backupProblem && st.problem === 'backup_unavailable') ? `<p class="ws-alert">${lookup(problems, st.problem, '存储异常，请检查目录和剩余空间。')}</p>` : ''}`
}

const validId = (id) => typeof id === 'string' && id.trim().length > 0
const sameBackup = (a, b) => !!a && !!b && a.name === b.name && a.ref === b.ref

export function mount(root, ctx) {
  const page = document.createElement('div')
  page.className = 'ws-settings'
  page.innerHTML = layout
  root.replaceChildren(page)
  const $ = (selector) => page.querySelector(selector)
  const forms = [...page.querySelectorAll('form')]
  const picker = $('[data-backups]'),
    dialog = $('dialog'),
    feedback = $('[data-feedback]')
  const loaded = new Set(),
    revisions = new Map(),
    uncertain = new Set(),
    dirty = new Set()
  const syncWarning = '设置已生效，持久化未确认。请在重启后核对设置。'
  let system,
    storage,
    policy,
    list = [],
    selected,
    choice,
    requireSelection = false,
    job,
    timer,
    stopped = false,
    writing = false,
    version = 0,
    privacy = ctx.privacy
  const paths = [...page.querySelectorAll('[data-dir] input')]
  let draftPaths
  const alive = () => !stopped && !ctx.signal?.aborted
  const allowed = () => alive() && ctx.writable && !writing && !job
  const busy = () => !storage || storage.busy || storage.lastResult === 'running'
  const outdated = () => !!storage && storage.revision !== revisions.get('storage')
  function origin(b) {
    const folder = b.kind === 'local' ? storage.path : policy?.backupDir || storage.path
    if (!folder || ctx.privacy) return ''
    return folder + (b.kind === 'scheduled' ? '/scheduled/wrtflow/' : '/') + b.name.split('/').pop()
  }
  const label = (b) => [lookup(kinds, b.kind, '备份'), time(b.at), bytes(b.bytes), b.name].join(' · ')
  const description = (b) => [label(b), origin(b)].filter(Boolean).join(' · ')
  const can = (op) =>
    allowed() &&
    loaded.has('storage') &&
    !dirty.has('storage') &&
    !outdated() &&
    !busy() &&
    (!['restore', 'delete'].includes(op) || (!ctx.privacy && validId(selected?.ref)))
  function controls() {
    $('[data-access]').textContent = ctx.privacy
      ? '隐私模式已隐藏路径与备份名称并锁定修改。关闭隐私模式后按账户权限操作。'
      : !ctx.writable
        ? '当前会话只读。请使用具有管理权限的账户修改设置。'
        : '以下设置作用于整台路由器，与图表时段无关。'
    for (const form of forms) {
      const key = form.dataset.config
      const locked = !allowed() || !loaded.has(key) || (key === 'storage' && (ctx.privacy || busy()))
      form.querySelector('fieldset').disabled = locked
      form.querySelector('button').disabled = locked || !dirty.has(key) || (key === 'storage' && outdated())
      const reset = form.querySelector('[data-discard]')
      reset.hidden = !dirty.has(key)
      reset.disabled = !allowed() || (key === 'storage' && ctx.privacy)
    }
    picker.disabled = ctx.privacy || !list.length || writing || !!job
    for (const btn of page.querySelectorAll('[data-op]')) btn.disabled = !can(btn.dataset.op)
    $('[data-confirm]').disabled = !choice || !can(choice.op)
    $('[data-refresh]').disabled = writing
    for (const input of paths) input.closest('label').hidden = ctx.privacy
  }
  function budget() {
    const b = system?.budgets?.[$('[name=profile]').value]
    $('[data-budget]').innerHTML = b
      ? facts([
          ['堆预算', number(b.heapMiB) + ' MiB'],
          ['并发读取', number(b.readers)],
          ['读数上限', number(b.readings)],
          ['帧数上限', number(b.frames)]
        ])
      : '<p>暂无资源预算</p>'
  }
  function populate(form, config) {
    const key = form.dataset.config
    for (const input of form.querySelectorAll('input,select')) {
      input.value = paths.includes(input) && ctx.privacy ? '' : (config[input.name] ?? '')
      input.setCustomValidity('')
    }
    if (key === 'storage') policy = config
    revisions.set(key, ctx.revision?.(key, config))
    loaded.add(key)
    dirty.delete(key)
    budget()
  }
  function selection() {
    selected = list[picker.selectedIndex]
    if (selected) requireSelection = false
    $('[data-selection]').textContent = ctx.privacy
      ? '备份详情已隐藏'
      : outdated()
        ? '存储设置已在其他会话更新，请刷新状态后重新选择备份。如有未保存的修改，请先核对并放弃旧草稿。'
        : selected
          ? validId(selected.ref)
            ? '备份来源　' + (origin(selected) || selected.name)
            : '此备份缺少有效标识，请刷新清单后重试。'
          : requireSelection && list.length
            ? '原备份已变化，请重新选择备份。'
            : ''
    controls()
  }
  function showStorage() {
    $('[data-storage]').innerHTML = storageHTML(storage, ctx.privacy, outdated() ? null : policy)
    const st = storage
    $('[data-last]').innerHTML = facts([
      [
        '最近任务',
        st?.lastOp ? lookup(operations, st.lastOp) + ' · ' + lookup(results, st.lastResult) : '—'
      ],
      ['任务时间', time(st?.lastAt)],
      ['下次备份', time(st?.nextBackup)],
      ['最近备份成功', time(st?.lastBackupSuccess)],
      ['最近备份失败', time(st?.lastBackupFailure)],
      ['当前状态', !st ? '—' : busy() ? '处理中' : st.busy === false ? '空闲' : '—']
    ])
    list =
      !ctx.privacy && !outdated() && Array.isArray(st?.backups)
        ? st.backups.filter((b) => typeof b?.name === 'string' && b.name).sort((a, b) => b.at - a.at)
        : []
    const options = list.length
      ? list.map((b, i) => `<option value="${i}">${esc(label(b))}</option>`).join('')
      : `<option>${ctx.privacy ? '已隐藏' : outdated() ? '请刷新配置' : Array.isArray(st?.backups) ? '暂无备份' : '列表不可用'}</option>`
    const index = list.findIndex((b) => sameBackup(b, selected))
    if (outdated() || (selected && index < 0)) requireSelection = true
    if (options !== picker._options) {
      picker.innerHTML = options
      picker._options = options
    }
    // A ref can change even when every visible option has identical text.
    picker.selectedIndex = requireSelection && list.length ? -1 : Math.max(0, index)
    selection()
    if (
      choice &&
      (!can(choice.op) ||
        (choice.entry && (!sameBackup(choice.entry, selected) || choice.label !== description(selected))))
    ) {
      dialog.close()
      choice = null
      feedback.textContent = '存储状态已变化，请重新选择操作。'
    }
  }
  function currentResult(state) {
    return job && Array.isArray(state?.jobs)
      ? state.jobs.find((item) => item?.jobId === job.id && item.op === job.op)?.result
      : undefined
  }
  function checkJob() {
    if (!job) return
    clearTimeout(timer)
    const result = currentResult(storage)
    const name = operations[job.op]
    if (result === 'ok' || result === 'failed') {
      feedback.textContent = result === 'ok' ? name + '已完成。' : name + '失败，请检查存储状态和可用空间。'
      job = null
    } else if ((storage && result !== 'running') || Date.now() >= job.deadline) {
      feedback.textContent = name + '结果未确认。请刷新状态并核对任务，避免重复提交。'
      job = null
    } else {
      feedback.textContent =
        name + '已提交，' + (storage ? '正在核对结果…' : '暂时无法读取状态，稍后重新核对。')
      timer = setTimeout(() => refresh(true), 1500)
    }
  }
  async function refresh(statusOnly = false, reload = false) {
    if (!alive()) return
    if (privacy !== ctx.privacy) {
      privacy = ctx.privacy
      dialog.close()
      choice = null
      $('[data-choice]').textContent = ''
      if (privacy) {
        draftPaths = dirty.has('storage') ? paths.map((input) => input.value) : undefined
        for (const input of paths) input.value = ''
      } else if (draftPaths) {
        paths.forEach((input, i) => (input.value = draftPaths[i]))
        draftPaths = undefined
      } else loaded.delete('storage')
      $('[data-system]').innerHTML = systemHTML(system, privacy)
      showStorage()
    }
    controls()
    if (writing) return
    const ticket = ++version
    const pending = forms.filter(
      (f) => !loaded.has(f.dataset.config) || (reload && !dirty.has(f.dataset.config))
    )
    const requests = [
      ctx.read('storage.status', {}),
      ...(statusOnly
        ? []
        : [ctx.read('system.status', {}), ...pending.map((f) => ctx.config(f.dataset.config))])
    ]
    const [disk, initial, ...configs] = await Promise.allSettled(requests)
    if (!alive() || ticket !== version) return
    // A status read issued in parallel with the disk read can predate
    // its successful checkpoint. Re-read only after observing that result.
    const sys =
      currentResult(disk.value) === 'ok'
        ? (await Promise.allSettled([ctx.read('system.status', {})]))[0]
        : initial
    if (!alive() || ticket !== version) return
    storage = disk.value
    if (sys) {
      system = sys.value
      $('[data-system]').innerHTML = systemHTML(system, ctx.privacy)
    }
    if (initial) {
      pending.forEach((form, i) => {
        if (dirty.has(form.dataset.config)) return
        const config = configs[i].value
        const state = form.querySelector('[role=status]')
        if (config) {
          populate(form, config)
          state.textContent = uncertain.has(form.dataset.config) ? syncWarning : ''
        } else {
          if (form.dataset.config === 'storage') policy = undefined
          loaded.delete(form.dataset.config)
          state.textContent =
            (uncertain.has(form.dataset.config) ? syncWarning : '') + '配置读取失败，请刷新重试。'
        }
      })
    }
    if (sys) budget()
    checkJob()
    showStorage()
  }
  for (const form of forms) {
    const key = form.dataset.config
    const state = form.querySelector('[role=status]')
    form.querySelector('[data-discard]').onclick = () => {
      if (!allowed()) return
      dirty.delete(key)
      loaded.delete(key)
      if (key === 'storage') draftPaths = undefined
      state.textContent = '正在重新读取…'
      refresh()
    }
    form.oninput = (e) => {
      e.target.setCustomValidity('')
      if (e.target.name === 'backupDir') form.elements.namedItem('backupMount').setCustomValidity('')
      dirty.add(key)
      state.textContent = '尚未保存'
      budget()
      controls()
    }
    form.onsubmit = async (e) => {
      e.preventDefault()
      if (
        !allowed() ||
        !loaded.has(key) ||
        !dirty.has(key) ||
        (key === 'storage' && (ctx.privacy || busy() || outdated()))
      )
        return
      const payload = {}
      for (const id of Object.keys(schema[key])) payload[id] = form.elements.namedItem(id).valueAsNumber
      if (key === 'system') payload.profile = form.elements.namedItem('profile').value
      else {
        const dir = form.elements.namedItem('backupDir')
        if (!validDir(dir.value)) {
          dir.setCustomValidity('备份路径须在 240 字节以内，以 /wrtflow 结尾。留空使用历史目录。')
          dir.reportValidity()
          return
        }
        const mount = form.elements.namedItem('backupMount')
        if (mount.value && (!mount.value.startsWith('/mnt/') || !dir.value.startsWith(mount.value + '/'))) {
          mount.setCustomValidity(
            mount.value.startsWith('/mnt/') && mount.value === dir.value
              ? '请勿直接备份到挂载点根目录，请在挂载点下使用专用子目录，例如 /mnt/nas/wrtflow。'
              : dir.value.startsWith('/mnt/')
                ? '挂载点须为 /mnt 下覆盖备份目录的父路径。'
                : '此备份目录无需指定挂载点，请留空。'
          )
          mount.reportValidity()
          return
        }
        payload.backupDir = dir.value
        payload.backupMount = mount.value
      }
      if (!form.reportValidity()) return
      writing = true
      version++
      controls()
      if (key === 'storage') {
        // Discard the old inventory even when the save response is lost.
        storage = { ...storage, backups: null, busy: true }
        showStorage()
      }
      state.textContent = '正在保存…'
      try {
        const saved = await ctx.save(key, payload, revisions.get(key))
        if (!alive()) return
        if (key === 'storage') draftPaths = undefined
        populate(form, saved)
        uncertain.delete(key)
        state.textContent = '已保存'
      } catch (err) {
        if (alive() && err?.message === 'config_sync_uncertain') {
          // The server has already applied this revision. Discard the old
          // edit token, re-read once through refresh(), and never retry a write.
          uncertain.add(key)
          loaded.delete(key)
          dirty.delete(key)
          if (key === 'storage') draftPaths = undefined
          state.textContent = syncWarning
          return
        }
        if (alive())
          state.textContent =
            err?.message === 'forbidden'
              ? '没有写入权限。'
              : err?.message === 'config_changed'
                ? '设置已变化，请核对并放弃旧草稿后重新读取。'
                : '保存未确认，请核对配置与目录权限。'
      } finally {
        writing = false
        if (alive()) {
          controls()
          refresh()
        }
      }
    }
  }
  async function run(op, entry) {
    if (!can(op) || (entry && !sameBackup(entry, selected))) return
    writing = true
    version++
    controls()
    feedback.textContent = '正在提交…'
    try {
      const args =
        op === 'backup' ? {} : entry ? { name: entry.name, ref: entry.ref, confirm: op } : { confirm: op }
      if (revisions.get('storage')) args.revision = revisions.get('storage')
      const result = await ctx.write('storage.' + op, args)
      if (!alive()) return
      if (result?.accepted !== true || !validId(result.jobId)) throw Error('unconfirmed')
      job = { op, id: result.jobId, deadline: Date.now() + 45000 }
      feedback.textContent = '任务已接收，等待存储服务确认。'
    } catch (err) {
      if (alive())
        feedback.textContent =
          err?.message === 'forbidden'
            ? '没有管理权限。'
            : err?.message === 'config_changed'
              ? '存储设置已更改，操作已取消。请刷新状态。'
              : '未能确认任务提交，请刷新状态后再决定是否重试。'
    } finally {
      writing = false
      if (alive()) {
        controls()
        refresh()
      }
    }
  }
  picker.onchange = selection
  $('[data-refresh]').onclick = () => refresh(false, true)
  for (const link of page.querySelectorAll('[data-dest]')) link.onclick = () => ctx.go(link.dataset.dest)
  for (const button of page.querySelectorAll('[data-op]'))
    button.onclick = () => {
      const op = button.dataset.op
      if (!can(op)) return
      if (op === 'backup') return run(op)
      const entry = op === 'maintain' ? null : selected
      choice = { op, entry, label: entry ? description(entry) : '' }
      $('#ws-confirm-heading').textContent = operations[op]
      $('[data-choice]').textContent = choice.label
      $('[data-warning]').textContent = {
        restore:
          '所选备份将替换原历史，配置不变。提交后收到的样本仅保留备份末尾之后的部分，仍受容量和保留期限制。请先备份并核对来源。',
        delete: '将永久删除以下备份，无法撤销。当前历史不受影响。',
        maintain: '将按已保存的天数和容量上限整理历史。过期及超额记录会被删除，无法撤销。'
      }[op]
      $('[data-confirm]').textContent = '确认' + operations[op]
      controls()
      dialog.showModal()
    }
  dialog.onclose = () => {
    if (dialog.open) return
    choice = null
    $('[data-choice]').textContent = ''
  }
  $('[data-cancel]').onclick = () => dialog.close()
  $('[data-confirm]').onclick = () => {
    const action = choice
    choice = null
    dialog.close()
    if (action) run(action.op, action.entry)
  }
  const unsubscribe = ctx.refresh(() => refresh())
  controls()
  refresh()
  return () => {
    stopped = true
    clearTimeout(timer)
    if (typeof unsubscribe === 'function') unsubscribe()
    dialog.close()
    page.remove()
  }
}
