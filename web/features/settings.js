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
  backup_unavailable: '备份目录不可用，请检查挂载点、目录权限和剩余空间。',
  write: '历史数据写入失败，请检查磁盘挂载、目录权限和剩余空间。',
  damaged: '部分历史数据已损坏，请检查存储设备并核对备份。',
  pruned: '历史空间已达上限，部分旧记录已被清理，实际保留时间可能短于设定值。',
  unavailable: '存储目录不可用，请检查磁盘挂载、目录权限和剩余空间。'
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
    <div class="ws-row"><span role="status">正在加载配置…</span>
      <button type="submit" class="primary" disabled>保存${title}</button>
      <button type="button" data-discard hidden>放弃修改并重新加载</button></div></form>`
}
const layout = `<div class="ws-top"><p data-access></p><button type="button" data-refresh>${icon('refresh-cw')}刷新状态</button></div>
  <div class="ws-grid">
    <section class="panel">${heading('cpu', '运行状态')}<div data-system>正在加载…</div></section>
    <section class="panel">${heading('hard-drive', '历史空间')}<div data-storage>正在加载…</div></section>
    ${configForm(
      'system',
      '运行配置',
      'sliders-horizontal',
      `
      <label>资源档位<select required name="profile">${Object.entries(profiles)
        .map(([k, v]) => `<option value="${k}">${v}</option>`)
        .join('')}</select></label>
      <div data-budget></div>
      <p>档位决定了历史记录的精细程度和同时查询数。内存紧张时会先合并旧记录，实在不够才会清理最早的数据。注意，这里的堆内存预算并不等于整个进程的总内存占用。</p>
      ${fields('system')}
      <p>采样越频繁，越容易捕捉到短时流量峰值；保存越勤，意外断电时丢的数据越少，但对闪存或磁盘的写入也会增加。如果某个方向的带宽填 0，就不统计该方向的带宽利用率。</p>`
    )}
    ${configForm(
      'storage',
      '存储策略',
      'database',
      `
      ${fields('storage')}
      <p>保留天数和容量上限以先触发的为准，超出后会清理旧数据。备份文件单独占用空间，且手动备份不计入定时备份的保留份数。将备份间隔设为 0 可关闭定时备份。</p>
      <label data-dir>备份目录<input name="backupDir" autocomplete="off" spellcheck="false" placeholder="留空则使用历史目录"></label>
      <label data-dir>备份挂载点（可选）<input name="backupMount" autocomplete="off" spellcheck="false" placeholder="例如 /mnt/nas" aria-describedby="ws-mount-help"></label>
      <p id="ws-mount-help">备份目录须放在挂载点下的专用 wrtflow 子目录中。如果备份目录在 /mnt 下且这里留空，系统会要求它的上一级目录本身已挂载；如果实际挂载点在更上层（例如备份到 /mnt/nas/archive/wrtflow，而挂载点是 /mnt/nas），请在这里填 /mnt/nas。</p>
      <p>如果备份目录留空，或放在 /tmp、/etc、/usr/lib 下，挂载点请保持为空。/tmp 等临时目录里的文件在重启后可能丢失，重要备份请另行保存。</p>`
    )}
  </div>
  <section class="panel ws-backups">
    <div class="ws-row">${heading('clock-3', '备份与恢复')}<button data-op="backup" class="primary" disabled>${icon('database')}立即备份</button></div>
    <p>备份只包含历史流量数据，不会保存系统配置和密码。恢复前请确认备份文件来源可靠。</p>
    <div data-last></div><p role="status" data-feedback></p>
    <div class="ws-picker"><label>可用备份<select data-backups disabled></select></label>
      <button data-op="restore" disabled>恢复所选备份</button><button data-op="delete" class="ws-danger" disabled>删除备份</button></div>
    <p data-selection></p>
    <div class="ws-row ws-clean"><p>按当前已保存的保留天数和容量上限，立即清理过期或超出的历史记录。</p><button data-op="maintain" class="ws-danger" disabled>清理历史</button></div>
  </section>
  <section class="panel">${heading('settings', '更多设置')}
    <a class="ws-uci" href="/cgi-bin/luci/admin/status/wrtflow/settings">${icon('arrow-up-left')}前往 LuCI 设置历史路径与转发计量</a>
    <div class="ws-links">${links.map(([view, label, glyph]) => `<button data-dest="${view}">${icon(glyph)}${label}${icon('chevron-right')}</button>`).join('')}</div>
  </section>
  <dialog aria-labelledby="ws-confirm-heading">
    <h2 id="ws-confirm-heading"></h2><p data-warning></p><strong data-choice></strong>
    <div class="dialog-actions"><button autofocus data-cancel>取消</button><button data-confirm class="ws-danger"></button></div>
  </dialog>`

function systemHTML(st, privacy) {
  if (!st) return '<p class="ws-danger">暂时无法读取运行状态，请刷新重试。</p>'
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
      : '<p>请检查路由器系统时间，确认 NTP 服务正常且能连上时间服务器。系统会依据时钟是否稳定来判断是否能可靠计算流量增量。</p>') +
    (used?.reservedFrames > 0 ? `<p>另有 ${number(used.reservedFrames)} 帧等待写入磁盘。</p>` : '') +
    (privacy && issues.length
      ? `<p>当前有 ${issues.length} 条运行提示，隐私模式下已隐藏详情。</p>`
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
  if (!st) return '<p class="ws-danger">无法读取存储状态，已暂时停用管理操作，请刷新重试。</p>'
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
      <p>最多保留 ${number(policy.days)} 天，空间不够时会提前清理旧记录。</p>
      <p>${policy.backupHours === 0 ? '已关闭定时备份' : `每 ${number(policy.backupHours)} 小时自动备份一次，最多保留 ${number(policy.backupCount)} 份`}。</p>
    </div>`
        : ''
    }
    <p>历史目录　${privacy ? '已隐藏' : esc(st.path || '—')}</p>
    ${st.legacyBytes > 0 ? `<p>旧版历史数据已单独保留（${bytes(st.legacyBytes)}），不占用当前历史容量上限。</p>` : ''}
    ${st.legacyChanged ? '<p class="ws-alert">检测到旧版历史数据在升级后有变动，新旧版本已分开保存，请核对回滚期间的记录。</p>' : ''}
    ${st.stateProblem ? '<p class="ws-alert">运行状态保存失败，请检查磁盘挂载和目录写入权限。</p>' : ''}
    ${st.backupProblem ? `<p class="ws-alert">${lookup({ manual: '手动备份', scheduled: '定时备份', both: '手动和定时备份', inventory: '备份清单' }, st.backupProblem, '备份')}异常，请检查磁盘挂载、目录权限和剩余空间。</p>` : ''}
    ${st.problem && !(st.backupProblem && st.problem === 'backup_unavailable') ? `<p class="ws-alert">${lookup(problems, st.problem, '存储异常，请检查目录权限和剩余空间。')}</p>` : ''}`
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
  const syncWarning = '设置已生效，但未能确认已写入磁盘，重启后请再检查。'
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
      ? '当前处于隐私模式，已隐藏路径和备份名称并禁止修改；关闭隐私模式后可按账户权限操作。'
      : !ctx.writable
        ? '当前为只读状态，如需修改设置，请换用管理员账户登录。'
        : '这里的设置对整台路由器生效，与图表所选时段无关。'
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
          ['堆内存预算', number(b.heapMiB) + ' MiB'],
          ['并发读取', number(b.readers)],
          ['读数上限', number(b.readings)],
          ['帧数上限', number(b.frames)]
        ])
      : '<p>暂无该档位的预算信息</p>'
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
        ? '存储设置已在其他会话中被修改，请先刷新状态再重新选择备份；如果表单里有未保存的改动，请核对后放弃旧草稿。'
        : selected
          ? validId(selected.ref)
            ? '备份来源　' + (origin(selected) || selected.name)
            : '该备份缺少有效标识，请刷新列表后再试。'
          : requireSelection && list.length
            ? '之前选中的备份已变动，请重新选择。'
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
      : `<option>${ctx.privacy ? '已隐藏' : outdated() ? '请先刷新配置' : Array.isArray(st?.backups) ? '暂无可用备份' : '无法获取列表'}</option>`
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
      feedback.textContent = '存储状态已更新，操作已取消，请重新选择。'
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
      feedback.textContent = result === 'ok' ? name + '已完成。' : name + '失败，请检查存储状态和剩余空间。'
      job = null
    } else if ((storage && result !== 'running') || Date.now() >= job.deadline) {
      feedback.textContent = name + '结果未确认，请先刷新状态查看任务进度，避免重复操作。'
      job = null
    } else {
      feedback.textContent =
        name + '已提交，' + (storage ? '正在核对执行结果…' : '暂时读不到存储状态，稍后会自动重新核对。')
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
            (uncertain.has(form.dataset.config) ? syncWarning : '') + '读取配置失败，请刷新重试。'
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
      state.textContent = '正在重新加载…'
      refresh()
    }
    form.oninput = (e) => {
      e.target.setCustomValidity('')
      if (e.target.name === 'backupDir') form.elements.namedItem('backupMount').setCustomValidity('')
      dirty.add(key)
      state.textContent = '有未保存的修改'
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
          dir.setCustomValidity(
            '备份目录须位于 /mnt、/tmp、/etc 或 /usr/lib 下，以 /wrtflow 结尾，且长度不超过 240 字节；留空则使用历史目录。'
          )
          dir.reportValidity()
          return
        }
        const mount = form.elements.namedItem('backupMount')
        if (mount.value && (!mount.value.startsWith('/mnt/') || !dir.value.startsWith(mount.value + '/'))) {
          mount.setCustomValidity(
            mount.value.startsWith('/mnt/') && mount.value === dir.value
              ? '不要直接备份到挂载点根目录，请在挂载点下建一个专用子目录，例如 /mnt/nas/wrtflow。'
              : dir.value.startsWith('/mnt/')
                ? '挂载点必须位于 /mnt 下，且是备份目录的上级路径。'
                : '当前备份目录不需要填写挂载点，请留空。'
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
              ? '没有修改权限。'
              : err?.message === 'config_changed'
                ? '配置已在别处被修改，请核对后放弃当前草稿并重新加载。'
                : '保存结果未确认，请检查配置内容和目录权限。'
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
      feedback.textContent = '任务已提交，等待存储服务响应…'
    } catch (err) {
      if (alive())
        feedback.textContent =
          err?.message === 'forbidden'
            ? '没有操作权限。'
            : err?.message === 'config_changed'
              ? '存储设置刚被改动，本次操作已取消，请刷新状态后重试。'
              : '未能确认任务是否提交成功，请先刷新状态，再决定要不要重试。'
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
          '恢复后会用这份备份替换现有历史数据，系统配置不变。提交后新采集到的样本只会保留备份末尾之后的部分，且仍受容量和保留期限制。操作前建议先做好备份，并确认文件来源。',
        delete: '确定要永久删除这份备份吗？删除后无法恢复，但不会影响当前的历史数据。',
        maintain: '将按当前已保存的保留天数和容量上限清理历史数据。过期或超出上限的记录会被永久删除，无法恢复。'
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
