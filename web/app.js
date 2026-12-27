import { columns, preferences, displayData, privateExport } from './display.js'
import { cards, overview, overviewEvent } from './overview.js'
import * as modules from 'wrtflow:features'
import { connect, request as readAPI } from './api.js'
import { views, resolveRoute } from './views.js'
import { featureHost } from './host.js'
import {
  $,
  setBinary,
  setClock,
  icon,
  esc,
  datesFor,
  stamp,
  quickDates,
  csv,
  rowName,
  total
} from './lib.js'
import { chart, exportPlot } from './chart.js'
import { nav, summary, distribution, table, devices, interfaces, help, title } from './panels.js'

for (const node of document.querySelectorAll('[data-icon]')) node.outerHTML = icon(node.dataset.icon)
const container = $('dashboard')
const renderChart = chart()
const s = {
  order: Object.keys(cards),
  hidden: [],
  available: new Set(Object.keys(modules)),
  privacy: false,
  view: 'overview',
  target: 'wan',
  range: 'live',
  custom: null,
  metric: 'speed',
  bits: false,
  share: 'all',
  sort: 'all',
  asc: false,
  filter: '',
  limit: 30,
  lines: { down: true, up: true },
  historyDirty: false,
  paused: false
}
let data = null,
  shortcuts = null,
  shortcutRequest,
  historyEvents = null,
  controller,
  timer,
  received = 0,
  failure = false
const currentTime = () =>
  data ? data.now + Math.floor((Date.now() - received) / 1000) : Math.floor(Date.now() / 1000)
const unavailable = {
  unavailable: '采集服务无响应，请检查路由器上的 wrtflow 服务是否正常运行。',
  unknown_target: '没找到这台设备或接口的记录，请返回列表重新选择。',
  invalid_time: '时间范围无效，请检查起止时间（单次最多查 93 天）。',
  invalid_query: '查询参数有误，请重新选择时段。',
  session: 'LuCI 登录已过期，请重新登录。',
  network: '暂时连不上路由器，稍后会自动重试。'
}

const zone = Intl.DateTimeFormat().resolvedOptions().timeZone
let toastTimer
function toast(text) {
  if (failure === 'session') return
  $('toast').textContent = text
  $('toast').hidden = false
  clearTimeout(toastTimer)
  toastTimer = setTimeout(() => ($('toast').hidden = true), 4000)
}
function expireSession() {
  if (failure === 'session') return
  failure = 'session'
  clearTimeout(timer)
  clearTimeout(toastTimer)
  controller?.abort()
  controller = null
  shortcutRequest?.abort()
  shortcuts = null
  Object.assign(s, {
    page: null,
    info: null,
    events: [],
    names: null,
    visible: null,
    pinned: null,
    filter: ''
  })
  host.dispose()
  extension.dispose()
  data = historyEvents = exportData = exportSvg = helpSnapshot = null
  renderChart(null, s)
  for (const dialog of document.querySelectorAll('dialog')) dialog.close()
  for (const id of ['feature', 'detail', 'notice', 'toast', 'dashboard', 'skeleton']) {
    $(id).hidden = true
    $(id).replaceChildren()
  }
  for (const id of ['event-list', 'export-info', 'help', 'period', 'date-note']) $(id).replaceChildren()
  container.setAttribute('aria-busy', 'false')
  document.title = $('heading').title = $('heading').textContent = 'WRTFlow'
  nav(s, null)
  syncState()
  document.body.classList.add('no-side')
  document.querySelectorAll('.top,.filters,.sidebar,#tabs').forEach((el) => el.remove())
  $('error').innerHTML =
    icon('triangle-alert') +
    '<span>' +
    unavailable.session +
    '</span><button data-action="login">重新登录</button>'
  $('error').hidden = false
  $('error').querySelector('button').focus()
}
function featureError(err) {
  if (err?.message === 'session' || failure === 'session') return expireSession()
  if (s.external) failure = 'unavailable'
  if (!s.external && err?.message === 'unavailable') {
    $('device-extension').hidden = true
    return
  }
  const el = $(s.external ? 'feature' : 'device-extension')
  el.hidden = false
  if (!el.childElementCount) {
    el.innerHTML = '<div role="alert" class="banner">页面加载失败<button>重试</button></div>'
    el.querySelector('button').onclick = () => load()
  } else toast('页面刷新失败，请稍后再试')
}
const host = featureHost($('feature'), connect, featureError)
const extension = featureHost($('device-extension'), connect, featureError, beginDeviceWrite)
// One opaque marker per mutation avoids clobbering simultaneous writers.
// The completion token also invalidates tabs that missed both storage events.
const historyKey = 'wrtflow.history.v1'
const prefix = historyKey + '.'
// Beyond the management timeout plus all three bounded verification attempts.
// A stale marker can only be retired on a fresh page, never by a paused tab.
const markerLifetime = 60000
const pendingWrites = new Map()
// A stale storage entry must not override an acknowledgement received via
// the channel if storage permissions changed after dispatch.
const confirmedWrites = new Set()
const writeWarning = '设备修改结果未确认，已暂停导出。请一分钟后核对设备信息并刷新页面。'
const pendingWarning = '正在同步设备修改，当前排行可能不是最新，导出已暂停。'
const warning = document.createElement('div')
warning.className = 'notice'
warning.setAttribute('role', 'status')
warning.hidden = true
$('notice').after(warning)
let unverifiedWrite = false,
  revision = 0,
  expiry,
  bus
try {
  bus = new BroadcastChannel(historyKey)
} catch {}
function snapshot(initial = false) {
  const markers = new Map(pendingWrites)
  let token = ''
  try {
    token = localStorage.getItem(historyKey) || ''
    // A suspended tab can miss the completion broadcast while retaining
    // the start in memory. A durable completion supersedes that exact ID.
    const complete = token.startsWith(prefix) ? token : prefix + token
    markers.delete(complete)
    for (const key of Object.keys(localStorage)) {
      if (!key.startsWith(prefix) || key === complete || confirmedWrites.has(key)) continue
      const value = Number(localStorage.getItem(key))
      if (!value) continue
      if (initial && Math.abs(value) < Date.now()) {
        localStorage.removeItem(key)
        continue
      }
      if (!markers.has(key)) markers.set(key, value)
    }
  } catch {}
  return { token, markers }
}
let shared = snapshot(true)
function blocked() {
  return unverifiedWrite || shared.markers.size > 0
}
function historyCurrent(version) {
  if (version !== revision || blocked()) return false
  // A click can precede delivery of the storage event.
  const current = snapshot()
  return !current.markers.size && current.token === shared.token
}
function monitorWrites() {
  clearTimeout(expiry)
  if (!shared.markers.size) return
  let remaining = markerLifetime
  for (const deadline of shared.markers.values()) remaining = Math.min(remaining, deadline - Date.now())
  if (remaining <= 0) unverifiedWrite = true
  else expiry = setTimeout(() => syncWrites(), remaining + 1)
}
function syncWrites(skipRead = false, force = false) {
  const before = shared
  shared = snapshot()
  const wasUnknown = unverifiedWrite
  monitorWrites()
  if (failure === 'session') return
  if (
    !force &&
    before.token === shared.token &&
    wasUnknown === unverifiedWrite &&
    before.markers.size === shared.markers.size &&
    [...shared.markers].every(([id, value]) => before.markers.get(id) === value)
  )
    return
  invalidateExport()
  s.historyDirty = true
  if (!shared.markers.size || unverifiedWrite) revision++
  s.page?.historyChanged?.()
  syncState()
  if (!skipRead && (!shared.markers.size || unverifiedWrite) && (!s.external || s.view === 'analytics')) {
    s.page.report = s.page.replay = null
    void load(true, false, true)
  }
}
monitorWrites()
window.addEventListener('storage', (e) => {
  if (e.key === historyKey && e.newValue)
    rememberWrite(e.newValue.startsWith(prefix) ? e.newValue : prefix + e.newValue, 0)
  if (!e.key || e.key === historyKey || e.key.startsWith(prefix)) syncWrites()
})
window.addEventListener('pageshow', () => syncWrites())
function rememberWrite(id, value) {
  if (value) {
    if (!confirmedWrites.has(id)) pendingWrites.set(id, value)
    return
  }
  pendingWrites.delete(id)
  if (confirmedWrites.has(id)) return
  confirmedWrites.add(id)
  setTimeout(() => confirmedWrites.delete(id), markerLifetime)
}
if (bus)
  bus.onmessage = ({ data }) => {
    if (typeof data?.id !== 'string' || !data.id.startsWith(prefix) || !Number.isSafeInteger(data.value))
      return
    rememberWrite(data.id, data.value)
    // A channel-only reader may have opened after dispatch and missed the
    // pending marker. Completion alone must invalidate its current report.
    syncWrites(false, !data.value && shared.token !== data.id.slice(prefix.length))
  }

function completeStorage(id) {
  // The suffix fits in less space than the pending marker we release.
  const token = id.slice(prefix.length)
  let saved = false
  try {
    localStorage.setItem(historyKey, token)
    saved = true
  } catch {}
  // Never couple removal to allocating a new key: quota can run out in flight.
  try {
    localStorage.removeItem(id)
  } catch {
    try {
      localStorage.setItem(id, '0')
    } catch {}
  }
  if (!saved) {
    try {
      localStorage.setItem(historyKey, token)
    } catch {}
  }
}

function publish(id, value, skipRead = false) {
  rememberWrite(id, value)
  if (value) {
    try {
      localStorage.setItem(id, String(value))
    } catch {}
  } else completeStorage(id)
  // Storage availability can differ across tabs or change mid-operation.
  // Compare snapshots to coalesce the two delivery paths.
  try {
    bus?.postMessage({ id, value })
  } catch {}
  syncWrites(skipRead, true)
}

// A changed target revision makes the original optimistic batch impossible
// to apply again. Read a consistent bounded catalog, never replay the write.
async function changed(expected, signal) {
  if (expected.size === 1) {
    const [key, revision] = expected.entries().next().value
    const to = currentTime()
    const { device } = await readAPI('devices.detail', { key, from: to - 60, to, zone }, signal)
    return typeof device?.revision === 'string' && device.revision && device.revision !== revision
  }
  const limit = 128,
    seen = new Set()
  let total,
    catalog,
    different = false
  for (let offset = 0; offset < 512; offset += limit) {
    const page = await readAPI('devices.list', { limit, offset }, signal)
    if (!offset) {
      total = page.total
      catalog = page.catalog
      if (!Number.isInteger(total) || total < 1 || total > 512 || typeof catalog !== 'string' || !catalog)
        return false
    }
    if (
      page.total !== total ||
      page.catalog !== catalog ||
      page.devices.length !== Math.min(limit, total - offset)
    )
      return false
    for (const { key, revision } of page.devices) {
      if (seen.has(key) || typeof revision !== 'string' || !revision) return false
      seen.add(key)
      if (expected.has(key) && expected.get(key) !== revision) different = true
    }
    if (seen.size === total) return different
  }
  return false
}
async function verifyDeviceWrite(id, expected) {
  if (expected.size) {
    for (const delay of [400, 1200, 3000]) {
      await new Promise((resolve) => setTimeout(resolve, delay))
      if (failure === 'session') break
      const check = new AbortController()
      const timeout = setTimeout(() => check.abort(), 2500)
      try {
        if (await changed(expected, check.signal)) return publish(id, 0)
      } catch (err) {
        if (err?.message === 'session') expireSession()
      } finally {
        clearTimeout(timeout)
      }
    }
  }
  publish(id, -(Date.now() + markerLifetime))
}
function beginDeviceWrite(args) {
  const keys = args?.keys || []
  const expected = new Map()
  if (keys.every((key) => typeof args.expected?.[key] === 'string' && args.expected[key]))
    for (const key of keys) expected.set(key, args.expected[key])
  const id = prefix + Array.from(crypto.getRandomValues(new Uint32Array(4))).join('-')
  publish(id, Date.now() + markerLifetime)
  return (detached, error) => {
    if (
      error &&
      !['state_not_saved', 'invalid_arguments', 'device_changed', 'forbidden', 'busy'].includes(
        error.message
      )
    ) {
      void verifyDeviceWrite(id, expected)
      return
    }
    // A still-mounted editor issues its own invalidateHistory on success.
    publish(id, 0, !detached && (!error || error.message === 'state_not_saved'))
  }
}

function showPeriod(from, to) {
  s.bounds = [from, to]
  periodLabel(from, to)
}

function periodLabel(from, to) {
  const format = s.range === 'custom' ? 'display' : 'full'
  $('period').textContent = stamp(from, format) + ' – ' + stamp(to, format)
}

async function readAnalytics(method, args, signal) {
  const page = s.page
  // Independent heatmaps use the same endpoint without a comparison interval.
  if (method !== 'analytics.report' || !args?.compare || args.from !== page.from || args.to !== page.to)
    return readAPI(method, args, signal)
  const key = JSON.stringify(args)
  const ticket = (page.reading = {})
  const version = revision
  try {
    // Restore the last displayed report through the normal rendering callback
    // when pausing an in-flight poll. Never replay across mounts or queries.
    const replay = page.replay
    page.replay = null
    const result = s.paused && replay?.key === key ? replay.result : await readAPI(method, args, signal)
    if (
      page === s.page &&
      page.reading === ticket &&
      historyCurrent(version) &&
      !signal.aborted &&
      result?.current?.from === args.from &&
      result.current.to === args.to
    ) {
      page.report = { key, result }
      showPeriod(args.from, args.to)
    }
    return result
  } finally {
    if (page.reading === ticket) page.reading = null
  }
}

function ctx() {
  const now = currentTime()
  const [start, end] = (s.paused && s.bounds) || datesFor(s.range, now, s.custom)
  const page = s.page
  const history = s.view === 'devices' && data?.target === s.target ? data : null
  return {
    now,
    from: history?.from ?? (start < 0 ? now + start : start),
    to: history?.to ?? (end || now),
    zone,
    target: s.target,
    privacy: s.privacy,
    paused: s.paused,
    explicitRange: false,
    historyRevision: revision,
    // Capture historyRevision before reading. Check it at publication and
    // download time. The watcher also revokes controls while a read is pending.
    historyCurrent: (version) => page === s.page && historyCurrent(version),
    watchHistory(fn) {
      page.historyChanged = fn
      return () => {
        if (page.historyChanged === fn) delete page.historyChanged
      }
    },
    bits: s.bits,
    data,
    go: (...args) => {
      if (page === s.page) go(...args)
    },
    toast: (text) => {
      if (page === s.page) toast(text)
    },
    invalidateHistory() {
      if (page !== s.page || s.view !== 'devices') return
      s.historyDirty = true
      invalidateExport()
      // Never join the extension refresh queue from one of its own callbacks.
      void load()
    },
    updateDevices({ names, visible, pinned }) {
      if (page !== s.page || s.view !== 'devices') return
      if (names !== undefined) s.names = names instanceof Map ? names : new Map(Object.entries(names || {}))
      if (visible !== undefined) s.visible = visible ? new Set(visible) : null
      if (pinned !== undefined) s.pinned = new Map((pinned || []).map((k, i) => [k, i]))
      render()
    }
  }
}
function syncState() {
  const paused = s.paused
  const btn = $('pause')
  btn.innerHTML = icon(paused ? 'play' : 'pause')
  btn.title = paused ? '恢复刷新' : '暂停刷新'
  btn.setAttribute('aria-label', btn.title)
  const status = $('sync')
  status.classList.toggle('paused', paused)
  status.classList.toggle('warn', !!failure || blocked())
  warning.hidden = failure === 'session' || !blocked() || (s.external && s.view !== 'analytics')
  const message = unverifiedWrite ? writeWarning : pendingWarning
  if (warning.textContent !== message) warning.textContent = message
  const statusLabel = failure
    ? '更新失败'
    : paused
      ? '已暂停'
      : !data && !s.external
        ? '正在连接'
        : s.range === 'custom'
          ? '历史记录'
          : '更新于 ' + stamp(s.external ? currentTime() : data.last || data.now, 'hms')
  $('last-update').textContent = statusLabel
  status.title = blocked() ? message : statusLabel
  btn.hidden = s.range === 'custom'
  btn.disabled = !s.external && container.hidden && !paused
  for (const b of $('presets').querySelectorAll('[data-range]'))
    b.setAttribute('aria-pressed', b.dataset.range === s.range)
  $('calendar').setAttribute('aria-pressed', s.range === 'custom')
  for (const b of container.querySelectorAll('[data-line]'))
    b.setAttribute('aria-pressed', s.lines[b.dataset.line])
  document.querySelector('.export').disabled = !canExport()
}

function render() {
  const shown = displayData(s, data)
  nav(s, shown ?? displayData(s, shortcuts))
  syncState()
  if (!data || s.external) return
  s.events = s.privacy ? [] : (historyEvents ?? s.info?.events ?? [])
  if (s.view === 'overview') overview(s, shown)
  summary(s, shown)
  if (s.range === 'custom') periodLabel(data.from, data.to)
  distribution(s, shown)
  table(s, shown)
  renderChart(data, s)
}
function schedule() {
  clearTimeout(timer)
  if (
    s.paused ||
    document.hidden ||
    failure === 'session' ||
    failure === 'unknown_target' ||
    failure === 'invalid_time'
  )
    return
  if (s.range === 'custom' && !failure) return
  const period = failure ? 8000 : s.range === 'live' ? 5000 : s.range === 'hour' ? 10000 : 30000
  timer = setTimeout(() => load(false), period)
}

async function readDashboard(from, to, target, signal) {
  const params = new URLSearchParams({ from, to, target })
  const path = location.pathname.replace(/\/+$/, '') + '/data?' + params.toString()
  const response = await fetch(path, { cache: 'no-store', credentials: 'same-origin', signal })
  if ([401, 403].includes(response.status) || response.redirected) throw new Error('session')
  if (!response.headers.get('content-type')?.includes('application/json')) throw new Error('network')
  const next = await response.json()
  if (next.error) throw new Error(next.error)
  if (!response.ok || !Array.isArray(next.series) || !Array.isArray(next.rows) || next.target !== target)
    throw new Error('network')
  return next
}

// A direct feature URL has no dashboard yet. Share one read across feature
// switches without changing the active range, chart, export or feature context.
async function loadShortcuts() {
  if (data || shortcuts || shortcutRequest) return
  const request = (shortcutRequest = new AbortController())
  const timeout = setTimeout(() => request.abort(), 9000)
  try {
    const snapshot = await readDashboard(-600, 0, 'wan', request.signal)
    if (request.signal.aborted || data || !s.external) return
    const rows = interfaces(snapshot)
    if (!rows.length) return
    const { router, wan, lan } = snapshot
    shortcuts = { router, wan, lan, rows }
    nav(s, displayData(s, shortcuts))
  } catch (err) {
    // A transient failure can retry on the next feature refresh.
    if (!request.signal.aborted && err.message === 'session') expireSession()
  } finally {
    clearTimeout(timeout)
    if (shortcutRequest === request) shortcutRequest = null
  }
}

async function load(interactive = true, explicitRange = false, preempt = explicitRange) {
  if (failure === 'session') return
  clearTimeout(timer)
  controller?.abort()
  const request = (controller = new AbortController())
  if (interactive) $('skeleton').hidden = false
  if (s.external) {
    failure = false
    void loadShortcuts()
    const context = ctx()
    context.explicitRange = explicitRange
    if (s.view === 'analytics') {
      s.page.explicitRange = explicitRange
      s.page.from = context.from
      s.page.to = context.to
      if (!s.page.report) showPeriod(context.from, context.to)
    } else showPeriod(context.from, context.to)
    await host.update(
      modules[s.view],
      context,
      s.view === 'analytics' ? { read: readAnalytics, preempt } : undefined
    )
    if (request === controller) {
      s.page.explicitRange = false
      $('skeleton').hidden = true
      container.setAttribute('aria-busy', 'false')
      controller = null
      syncState()
      schedule()
    }
    return
  }
  shortcutRequest?.abort()
  shortcutRequest = null
  const info =
    s.view === 'overview'
      ? readAPI('system.summary', { zone }, request.signal).catch((err) => {
          if (request === controller && err?.message === 'session') expireSession()
          return null
        })
      : null
  const version = historyVersion
  const timeout = setTimeout(() => request.abort(), 9000)
  const [from, to] = (s.paused && s.bounds) || datesFor(s.range, currentTime(), s.custom)
  if (interactive) {
    container.setAttribute('aria-busy', 'true')
    document.querySelector('.export').disabled = true
    $('error').hidden = true
  }
  try {
    // Keep chart annotations out of traffic exports and feature contexts.
    const { events, ...next } = await readDashboard(from, to, s.target, request.signal)
    if (request !== controller || version !== historyVersion) return
    historyEvents = Array.isArray(events) ? events.map(overviewEvent) : null
    data = next
    shortcuts = null
    confirmedVersion = version
    s.historyDirty = false
    // Relative presets resolve against the last collected frame, not wall time.
    s.bounds = [next.from, next.to]
    received = Date.now()
    failure = false
    container.hidden = false
    $('skeleton').hidden = true
    $('error').hidden = true
    render()
    if (info) {
      const nextInfo = await info
      if (request !== controller) return
      $('summary-error').hidden = !!nextInfo
      if (nextInfo?.events) nextInfo.events = nextInfo.events.map(overviewEvent)
      s.info = nextInfo
      overview(s, data)
      if (!historyEvents) {
        s.events = s.privacy ? [] : nextInfo?.events || []
        renderChart(data, s)
      }
    }
    clearTimeout(timeout)
    if (s.view === 'devices' && modules[s.view]) {
      $('device-extension').hidden = false
      await extension.update(
        modules[s.view],
        { ...ctx(), explicitRange },
        { read: readAPI, preempt: false }
      )
    }
  } catch (err) {
    if (request !== controller) return
    request.abort()
    if (
      !Object.hasOwn(unavailable, err.message) &&
      err.name !== 'AbortError' &&
      !(err instanceof TypeError && err.message.includes('fetch'))
    )
      console.error(err)
    if (err.message === 'session') return expireSession()
    failure = Object.hasOwn(unavailable, err.message) ? err.message : 'network'
    const back = failure === 'unknown_target'
    if (interactive) container.hidden = true
    $('error').innerHTML =
      icon('triangle-alert') +
      '<span>' +
      unavailable[failure] +
      '</span><button data-action="' +
      (back ? 'back' : 'retry') +
      '">' +
      (back ? '返回列表' : '重试') +
      '</button>'
    $('error').hidden = false
    syncState()
  } finally {
    clearTimeout(timeout)
    if (request === controller) {
      $('skeleton').hidden = true
      container.setAttribute('aria-busy', 'false')
      controller = null
      schedule()
    }
  }
}

const legacySpan = 93 * 86400
const analyticsSpan = 366 * 86400 + 2 * 3600
const maxSpan = () => (s.view === 'analytics' ? analyticsSpan : legacySpan)
const spanLabel = () => (s.view === 'analytics' ? '366 天 2 小时' : '93 天')
function route() {
  if (failure === 'session') return
  invalidateExport()
  s.route = location.hash
  s.info = null
  s.events = []
  host.dispose()
  extension.dispose()
  Object.assign(s, resolveRoute(location.hash), { page: {}, names: null, visible: null, pinned: null })
  if (s.external && !s.available.has(s.view)) Object.assign(s, resolveRoute('#overview'))
  if (s.custom && s.custom[1] - s.custom[0] > maxSpan()) {
    const end = s.custom[1]
    s.custom = [end - maxSpan(), end]
    toast('当前页面最多查 93 天，已自动截取最后 93 天。')
  }
  failure = false
  $('feature').hidden = !s.external
  $('device-extension').hidden = s.view !== 'devices' || !modules[s.view]
  $('summary-error').hidden = true
  $('overview-cards').hidden = s.view !== 'overview'
  $('notice').hidden =
    $('detail').hidden =
    $('error').hidden =
    document.querySelector('.back').hidden =
      true
  container.hidden = true
  document.querySelector('.export').hidden = s.external
  document.title = $('heading').title = $('heading').textContent = views.find(([v]) => v === s.view)[2]
  $('menu').close()
  s.filter = ''
  s.limit = 30
  $('search').value = ''
  s.sort = 'all'
  s.asc = false
  s.lines = { down: true, up: true }
  nav(s, displayData(s, data ?? shortcuts))
  syncState()
  window.scrollTo({ top: 0, behavior: 'instant' })
  load()
}
function go(view, target) {
  const hash = '#' + view + (target ? '/' + encodeURIComponent(target).replaceAll('%3A', ':') : '')
  if (hash === location.hash) route()
  else location.hash = hash
}
document.querySelector('.skip').addEventListener('click', (e) => {
  // The fragment is the active route, not a document anchor.
  e.preventDefault()
  $('main').focus()
})
window.addEventListener('hashchange', route)
function range(preset, custom) {
  invalidateExport()
  s.page.report = null
  s.page.replay = null
  s.bounds = null
  s.range = preset
  s.custom = custom || null
  if (preset === 'custom') s.paused = false
  syncState()
  load(true, true)
}
function localInput(seconds) {
  return stamp(seconds, 'input') + (seconds % 60 ? ':' + String(seconds % 60).padStart(2, '0') : '')
}
function fillDates(a, b) {
  for (const [field, seconds] of [
    [$('from'), a],
    [$('to'), b]
  ]) {
    field.value = localInput(seconds)
    // Preserve the exact occurrence of a repeated local time on a fall-back day.
    field.dataset.seconds = seconds
  }
  $('invalid').hidden = true
}
function dateDialog() {
  const now = currentTime()
  const [a, b] = (s.paused && s.bounds) || datesFor(s.range, now, s.custom)
  fillDates(a < 0 ? now + a : a, b || now)
  renderDateNote()
  $('dates').showModal()
}
function renderDateNote() {
  $('date-note').textContent =
    '按本机时间查询，单次最长 ' +
    spanLabel() +
    (data?.first ? '；最早记录于 ' + stamp(data.first, 'display') : '') +
    '。'
}
function readLocal(field) {
  const original = Number(field.dataset.seconds)
  if (original && localInput(original) === field.value) return original
  const parsed = new Date(field.value)
  const seconds = +parsed / 1000
  // Date normalizes a spring-forward gap to a different time.
  if (!Number.isInteger(seconds) || localInput(seconds) !== field.value) return NaN
  // Date chooses the first occurrence. Reuse the endpoint's offset only if
  // the edited local time also exists at that offset.
  const offset = new Date(original * 1000).getTimezoneOffset()
  const preferred = seconds + (offset - parsed.getTimezoneOffset()) * 60
  return localInput(preferred) === field.value ? preferred : seconds
}
$('date-form').addEventListener('submit', (e) => {
  e.preventDefault()
  const a = readLocal($('from'))
  const b = readLocal($('to'))
  const invalid = $('invalid')
  invalid.textContent =
    !a || !b
      ? '这个时间点不存在，请检查日期或夏令时切换。'
      : b <= a
        ? '结束时间必须晚于开始时间。'
        : b - a > maxSpan()
          ? '单次查询不能超过 ' + spanLabel() + '。'
          : a > currentTime() || b > currentTime()
            ? '不能选择未来的时间。'
            : ''
  invalid.hidden = !invalid.textContent
  if (!invalid.hidden) return
  $('dates').close()
  range('custom', [a, b])
})

let historyVersion = 0,
  confirmedVersion,
  exportVersion,
  exportData = null,
  exportSvg

function closeExport() {
  $('download').close()
  exportData = exportSvg = exportVersion = null
  $('export-info').replaceChildren()
}

function invalidateExport() {
  historyVersion++
  closeExport()
}

function canExport() {
  return (
    !s.external &&
    !container.hidden &&
    !failure &&
    !s.historyDirty &&
    historyCurrent(revision) &&
    confirmedVersion === historyVersion &&
    s.route === location.hash &&
    data?.target === s.target
  )
}

function renderExportInfo() {
  $('export-info').textContent =
    title(s, exportData) +
    '，' +
    stamp(exportData.from, 'display') +
    ' 至 ' +
    stamp(exportData.to, 'display') +
    '。流量按字节导出。' +
    (s.privacy ? '身份信息已隐藏。' : '')
}

function exportDialog() {
  if (!canExport()) return
  exportVersion = confirmedVersion
  exportSvg = exportPlot()
  exportData = displayData(s, data)
  renderExportInfo()
  for (const b of $('download').querySelectorAll('[data-save]')) {
    b.disabled =
      b.dataset.save === 'svg'
        ? !exportSvg
        : b.dataset.save === 'json'
          ? false
          : b.dataset.save === 'series'
            ? !data.covered
            : b.dataset.save === 'devices'
              ? !devices(data).length
              : !interfaces(data).length
  }
  $('download').showModal()
}
function save(kind) {
  const d = exportData
  if (!d || !$('download').open || exportVersion !== historyVersion || !canExport()) return closeExport()
  const from = stamp(d.from, 'export'),
    to = stamp(d.to, 'export')
  if (kind === 'svg') return download(exportSvg, 'image/svg+xml', 'trend.svg')
  if (kind === 'json')
    return download(JSON.stringify(s.privacy ? privateExport(d) : d), 'application/json', 'traffic.json')
  const target = s.privacy ? privateExport(d).target : d.target
  const rows =
    kind === 'series'
      ? [
          ['对象', '开始时间', '结束时间', '下载 (B)', '上传 (B)', '总计 (B)', '有效采样 (s)'],
          ...d.series.map(([a, b, x, y, n]) => [
            target,
            stamp(a, 'export'),
            stamp(b, 'export'),
            n ? x : '',
            n ? y : '',
            n ? x + y : '',
            n
          ])
        ]
      : [
          [
            '名称',
            'IPv4',
            'IPv6',
            'MAC',
            '类型',
            '开始时间',
            '结束时间',
            '下载 (B)',
            '上传 (B)',
            '总计 (B)'
          ],
          ...(kind === 'devices' ? devices : interfaces)(d).map((r) => [
            rowName(r),
            r.ip,
            r.ipv6,
            r.mac,
            r.role,
            from,
            to,
            r.down,
            r.up,
            total(r)
          ])
        ]
  download(
    csv(rows),
    'text/csv',
    kind + '-' + from.replace(/[-: ]/g, '') + '-' + to.replace(/[-: ]/g, '') + '.csv'
  )
}
function download(content, mime, name) {
  const blob = new Blob([content], { type: mime + ';charset=utf-8' })
  const link = document.createElement('a')
  link.href = URL.createObjectURL(blob)
  link.download = 'wrtflow-' + name
  document.body.append(link)
  link.click()
  link.remove()
  setTimeout(() => URL.revokeObjectURL(link.href), 30000)
  $('download').close()
}

function showOrder() {
  $('card-order').innerHTML = s.order
    .map((id, i) => {
      const title = cards[id][0]
      return `<div><label><input type="checkbox" data-show="${id}" ${s.hidden.includes(id) ? '' : 'checked'}>${title}</label>
    <button data-shift="-1" data-id="${id}" aria-label="上移${title}" ${i === 0 ? 'disabled' : ''}>${icon('arrow-up')}</button>
    <button data-shift="1" data-id="${id}" aria-label="下移${title}" ${i === s.order.length - 1 ? 'disabled' : ''}>${icon('arrow-down')}</button></div>`
    })
    .join('')
}
$('card-order').onchange = (e) => {
  const {
    checked,
    dataset: { show }
  } = e.target
  s.hidden = s.hidden.filter((id) => id !== show)
  if (!checked) s.hidden.push(show)
  saveDisplay()
  render()
}
$('card-order').onclick = (e) => {
  const b = e.target.closest('button')
  if (!b) return
  const { id, shift } = b.dataset
  const i = s.order.indexOf(id)
  s.order.splice(i, 1)
  s.order.splice(i + Number(shift), 0, id)
  showOrder()
  $('card-order')
    .querySelector('[data-show="' + id + '"]')
    .focus()
  saveDisplay()
  render()
}
const storeKey = 'wrtflow.display.v1'
function saveDisplay() {
  try {
    localStorage.setItem(storeKey, JSON.stringify(preferences(s)))
  } catch {
    toast('偏好保存失败，仅本次浏览有效')
  }
}
function applyDisplay(prefs) {
  Object.assign(s, preferences(prefs))
  setBinary(s.binary)
  setClock(s.hour12, s.dateOrder)
  for (const id of Object.keys(columns))
    document.querySelector('.ranking').classList.toggle('omit-' + id, s.omitted.includes(id))
}
function displayControls() {
  const option = (name, label, checked) =>
    `<label><input type="checkbox" data-option="${name}" ${checked ? 'checked' : ''}>${label}</label>`
  $('settings-options').innerHTML =
    option('privacy', '隐私模式', s.privacy) +
    '<p class="note">隐藏页面和导出中的设备名、IP 和 MAC，并锁定配置修改。切换会丢弃当前未保存的编辑，但地址栏链接仍含原始 ID。</p>' +
    option('binary', '二进制单位（MiB、GiB）', s.binary) +
    option('bits', '速率使用比特单位（bit/s）', s.bits) +
    '<label class="date-order">日期格式<select data-option="dateOrder">' +
    '<option value="ymd">年-月-日</option><option value="mdy">月/日/年</option>' +
    '<option value="dmy">日/月/年</option></select></label>' +
    option('hour12', '12 小时制', s.hour12) +
    (document.fullscreenEnabled
      ? '<button class="text-button" data-action="fullscreen">' +
        icon(document.fullscreenElement ? 'minimize' : 'maximize') +
        (document.fullscreenElement ? '退出全屏' : '进入全屏') +
        '</button>'
      : '') +
    '<h3>列表显示列</h3>' +
    Object.entries(columns)
      .map(([id, label]) => option(id, label, !s.omitted.includes(id)))
      .join('')
  $('settings-options').querySelector('[data-option=dateOrder]').value = s.dateOrder
}
let helpSnapshot = null
$('about').addEventListener('close', () => {
  if (!$('about').open) helpSnapshot = null
})

function setHelp(info) {
  const base = data || {}
  // Go omits empty relay lists and zero counts. Keep both on the same snapshot.
  const current = info?.status
  const status = current && typeof current === 'object' && !Array.isArray(current) ? current : base
  helpSnapshot = {
    first: base.first,
    saved: base.saved,
    diskBytes: base.diskBytes,
    diskLimit: base.diskLimit,
    days: status.days ?? base.days,
    relays: s.privacy ? [] : (status.relays ?? []),
    ignoredRelays: s.privacy ? 0 : (status.ignoredRelays ?? 0),
    interval: info?.interval,
    saveMinutes: info?.saveMinutes,
    private: s.privacy
  }
  renderHelp()
}

function renderHelp() {
  const focused = $('help').contains(document.activeElement)
  help(helpSnapshot)
  if (focused) $('help').querySelector('a')?.focus({ preventScroll: true })
}

function refreshDisplay(previousPrivacy = s.privacy) {
  applyDisplay(s)
  if (previousPrivacy !== s.privacy) {
    closeExport()
    $('about').close()
    helpSnapshot = null
    $('help').replaceChildren()
    // Invalidate callbacks before cleanup, including callbacks from pending mounts.
    Object.assign(s, { page: {}, names: null, visible: null, pinned: null })
    host.dispose()
    extension.dispose()
    $('feature').replaceChildren()
    $('device-extension').replaceChildren()
  }
  if (s.privacy) {
    s.filter = $('search').value = ''
    $('toast').hidden = true
    $('events').close()
    for (const id of ['event-list', 'toast']) $(id).replaceChildren()
    // Hidden plots have zero width, so a resize-based redraw cannot clear them.
    renderChart(null, s)
    if (s.external) {
      for (const id of ['rows', 'ring', 'slices', 'source-options', 'source-name', 'detail']) {
        $(id).replaceChildren()
        delete $(id)._source
      }
      $('source').title = ''
    }
    if (s.external || s.view !== 'overview') {
      $('overview-cards').replaceChildren()
      $('overview-cards')._html = null
    }
  }
  // Reformat open dialogs without resetting edits or taking a new export snapshot.
  if ($('dates').open) renderDateNote()
  if ($('about').open && helpSnapshot) renderHelp()
  if ($('download').open && exportData) renderExportInfo()
  render()
  if (s.external) load(false)
  else if (s.view === 'devices' && data?.target === s.target && modules[s.view]) {
    $('device-extension').hidden = false
    extension.update(modules[s.view], ctx(), { read: readAPI, preempt: false })
  }
}
$('settings-options').onchange = (e) => {
  const previousPrivacy = s.privacy
  const {
    checked,
    dataset: { option }
  } = e.target
  if (Object.hasOwn(columns, option)) {
    s.omitted = s.omitted.filter((id) => id !== option)
    if (!checked) s.omitted.push(option)
  } else if (option === 'dateOrder') s.dateOrder = e.target.value
  else if (['privacy', 'bits', 'binary', 'hour12'].includes(option)) s[option] = checked
  saveDisplay()
  refreshDisplay(previousPrivacy)
}
applyDisplay(null)
try {
  applyDisplay(JSON.parse(localStorage.getItem(storeKey)))
} catch {}
window.addEventListener('storage', (e) => {
  if (failure === 'session' || e.key !== storeKey) return
  const previousPrivacy = s.privacy
  try {
    applyDisplay(JSON.parse(e.newValue))
  } catch {
    return
  }
  if ($('preferences').open) {
    displayControls()
    showOrder()
  }
  refreshDisplay(previousPrivacy)
})
const actions = {
  fullscreen: async () => {
    $('preferences').close()
    try {
      if (document.fullscreenElement) await document.exitFullscreen()
      else await document.documentElement.requestFullscreen()
    } catch {
      toast('无法进入全屏，请检查浏览器权限')
    }
  },

  preferences: () => {
    $('menu').close()
    displayControls()
    showOrder()
    $('preferences').showModal()
  },
  events: () => {
    $('event-list').innerHTML = (s.info?.events || [])
      .slice()
      .sort((a, b) => b.at - a.at)
      .map(
        (e) =>
          '<p><time>' + stamp(e.at) + '</time> ' + esc(s.privacy ? '事件详情已隐藏' : e.message) + '</p>'
      )
      .join('')
    $('events').showModal()
  },
  menu: () => $('menu').showModal(),
  back: () => go(s.view),
  sidebar: () => {
    const closed = document.body.classList.toggle('no-side')
    const b = document.querySelector('.toggle-sidebar')
    b.title = closed ? '展开侧边栏' : '收起侧边栏'
    b.setAttribute('aria-label', b.title)
  },
  pause: () => {
    s.paused = !s.paused
    host.setPaused(s.paused)
    extension.setPaused(s.paused)
    if (s.paused) {
      clearTimeout(timer)
      if (s.view === 'analytics' && s.page.explicitRange) {
        syncState()
        return
      }
      if (
        s.view === 'analytics' &&
        s.page.report &&
        s.page.reading &&
        (s.page.from !== s.bounds[0] || s.page.to !== s.bounds[1])
      ) {
        s.page.replay = s.page.report
        syncState()
        void load(false, false, true)
        return
      }
      if (controller && s.bounds && !s.external && s.historyDirty) {
        // Supersede the moving query with a mandatory read of the visible interval.
        syncState()
        void load()
        return
      }
      if (controller && s.bounds) {
        controller.abort()
        controller = null
        $('skeleton').hidden = true
        container.setAttribute('aria-busy', 'false')
      }
      render()
    } else {
      syncState()
      load()
    }
  },
  unit: () => {
    s.bits = !s.bits
    saveDisplay()
    refreshDisplay()
  },
  dates: dateDialog,
  about: () => {
    const dialog = $('about')
    setHelp(s.info)
    dialog.showModal()
    if (s.info) return
    const request = new AbortController()
    dialog.addEventListener('close', () => request.abort(), { once: true })
    readAPI('system.status', {}, request.signal)
      .then((info) => {
        if (!request.signal.aborted && dialog.open) setHelp(info)
      })
      .catch((err) => {
        if (err.message === 'session') expireSession()
      })
  },
  export: exportDialog,
  close: (b) => b.closest('dialog')?.close(),
  retry: () => load(),
  login: () => location.reload(),
  more: () => {
    s.limit += 30
    render()
  }
}
document.addEventListener('click', (e) => {
  if (e.target.closest('#feature,#device-extension')) return
  const btn = e.target.closest('button,tr[data-target]')
  if (!btn || btn.disabled) return
  const v = btn.dataset
  if (v.action && Object.hasOwn(actions, v.action)) actions[v.action](btn)
  else if (v.range) range(v.range)
  else if (v.view) go(v.view)
  else if (v.target) go(v.target.startsWith('i:') ? 'interfaces' : 'devices', v.target)
  else if (v.quick) fillDates(...quickDates(v.quick, currentTime(), data?.first))
  else if (v.save) save(v.save)
  else if (v.sort) {
    s.asc = s.sort === v.sort ? !s.asc : v.sort === 'name'
    s.sort = v.sort
    render()
  } else if (v.line) {
    const other = v.line === 'down' ? 'up' : 'down'
    s.lines[v.line] = !s.lines[v.line]
    if (!s.lines[v.line]) s.lines[other] = true
    syncState()
    renderChart(data, s)
  }
})
$('source-options').addEventListener('change', (e) => {
  const key = e.target.value
  if (key === 'wan') go(s.view === 'interfaces' ? 'interfaces' : 'overview')
  else if (key === 'devices') go('devices')
  else go(key.startsWith('i:') ? 'interfaces' : 'devices', key)
})
$('search').addEventListener('input', (e) => {
  s.filter = e.target.value
  s.limit = 30
  if (data) render()
})
$('sort').addEventListener('change', (e) => {
  s.sort = e.target.value
  s.asc = s.sort === 'name'
  render()
})
$('metric').addEventListener('change', (e) => {
  s.metric = e.target.value
  renderChart(data, s)
})
$('share-mode').addEventListener('change', (e) => {
  s.share = e.target.value
  render()
})
document.addEventListener('visibilitychange', () => {
  if (document.hidden) clearTimeout(timer)
  else if (!s.paused && s.range !== 'custom') load(false)
})
window.addEventListener('online', () => {
  if (!s.paused) load(false)
})
route()
