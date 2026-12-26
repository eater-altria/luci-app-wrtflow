// Run from the project root after the production build. No application hooks.
import { execFileSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { readFile, rename, writeFile } from 'node:fs/promises'
import { arch, cpus, platform, release } from 'node:os'
import { chromium } from 'playwright-core'
import { buildFixture, livePreview } from './preview-live.mjs'

function parameter(key, fallback, maximum) {
  const n = Number(process.env[key] ?? fallback)
  if (!Number.isInteger(n) || n < 1 || n > maximum) throw Error(key + ' must be 1..' + maximum)
  return n
}

const rounds = parameter('BENCH_ROUNDS', 12, 100)
const timeout = parameter('BENCH_TIMEOUT_MS', 15000, 120000)
const viewport = { width: 1440, height: 1000 }
const output = '.work/browser-benchmark.json'
const html = await readFile('build/root/usr/share/wrtflow/index.html')
const bin = buildFixture()
const report = {
  schema: 'wrtflow-browser-v1',
  started: new Date().toISOString(),
  environment: {
    os: [platform(), release(), arch()].join(' '),
    cpu: cpus()[0]?.model,
    node: process.version,
    go: execFileSync('go', ['version'], { encoding: 'utf8' }).trim(),
    gomaxprocs: process.env.GOMAXPROCS ?? null,
    playwright: JSON.parse(await readFile('node_modules/playwright-core/package.json', 'utf8')).version,
    htmlSha256: createHash('sha256').update(html).digest('hex')
  },
  settings: {
    rounds,
    timeoutMs: timeout,
    viewport,
    devices: [10, 80, 200, 500],
    clients: [1, 4],
    redraws: 8
  },
  groups: []
}

// Installed before the production bundle, in each new document. Only the
// browser's own time origin and frame clock are used for navigation metrics.
function observe() {
  const m = (window.__bench = { startEpochMs: performance.timeOrigin })
  function frame() {
    const plot = document.querySelector('#plot-area svg .curve.download')
    const error = document.querySelector('#error:not([hidden])')
    if (error) {
      m.failure = error.innerText
      return
    }
    if (!m.curveMs && plot && plot.getAttribute('d')) {
      const box = plot.getBoundingClientRect()
      if (
        box.width > 0 &&
        box.right > 0 &&
        box.left < innerWidth &&
        box.bottom > 0 &&
        box.top < innerHeight &&
        plot.checkVisibility({ visibilityProperty: true, opacityProperty: true })
      ) {
        m.curveMs = performance.now()
        requestAnimationFrame(() => {
          m.firstChartMs = performance.now()
        })
      }
    }
    if (
      m.curveMs &&
      document.querySelector('#dashboard[aria-busy=false]') &&
      document.querySelector('#overview-cards:not([hidden]) [data-card=online]') &&
      document.querySelector('#rows tr')
    ) {
      requestAnimationFrame(() => {
        m.readyMs = performance.now()
      })
    } else requestAnimationFrame(frame)
  }
  requestAnimationFrame(frame)
}

function redraw(count) {
  const button = document.querySelector('[data-line=up]')
  const area = document.querySelector('#plot-area')
  const samples = []
  for (let i = 0; i < count; i++) {
    const old = area.querySelector('svg')
    old.getBoundingClientRect()
    const start = performance.now()
    button.click()
    const svg = area.querySelector('svg')
    const width = svg.getBBox().width
    const elapsed = performance.now() - start
    const up = Boolean(i % 2)
    if (
      svg === old ||
      !(width > 0) ||
      !svg.querySelector('.curve.download') ||
      !!svg.querySelector('.curve.upload') !== up ||
      button.ariaPressed !== String(up)
    )
      throw Error('legend did not redraw the expected curves')
    samples.push(elapsed)
  }
  return samples
}

async function prepare(browser, base, client) {
  const context = await browser.newContext({
    viewport,
    timezoneId: 'UTC',
    locale: 'zh-CN',
    serviceWorkers: 'block'
  })
  const page = await context.newPage()
  const sample = { client, errors: [], timeout: false, http: [] }
  const responses = []
  page.on('pageerror', (err) => sample.errors.push(err.message))
  page.on('requestfailed', (r) => sample.errors.push(r.failure()?.errorText || 'failed request'))
  page.on('response', (r) => {
    if (!r.ok()) sample.errors.push(new URL(r.url()).pathname + ' HTTP ' + r.status())
    if (r.request().resourceType() === 'fetch') responses.push(r)
  })
  await page.addInitScript(observe)
  return { page, context, sample, responses, base }
}

async function navigate({ page, sample, base }) {
  await page.goto(base + '/#overview', { waitUntil: 'load', timeout })
  const metrics = await page.evaluate(async () => {
    const m = window.__bench
    while (!m.readyMs && !m.failure) await new Promise(requestAnimationFrame)
    return { ...m, loadMs: performance.getEntriesByType('navigation')[0].loadEventEnd }
  })
  Object.assign(sample, metrics)
  if (metrics.failure) throw Error(metrics.failure)
  if (!metrics.firstChartMs || !metrics.loadMs) throw Error('incomplete navigation timing')
}

// Inspect the production requests only after all clients have finished loading.
// Do not issue synthetic count queries that would compete for Go reader slots.
async function validate({ sample, responses }, devices) {
  if (sample.timeout) return
  const pair = responses.slice()
  for (const r of pair) {
    const path = new URL(r.url()).pathname
    const record = { path, status: r.status() }
    sample.http.push(record)
    const result = await r.json()
    if (result.error) {
      record.error = result.error
      sample.errors.push(path + ' ' + result.error)
      continue
    }
    if (path === '/data') {
      const keys = result.rows.filter((x) => x.role === 'device').map((x) => x.key)
      sample.actualDevices = new Set(keys).size
      sample.points = result.series.length
      if (sample.actualDevices !== devices || keys.length !== devices || !sample.points)
        throw Error('unexpected dashboard size')
    } else if (path === '/api' && result.version === 1) {
      sample.online = result.data.online
    }
  }
  if (pair.length !== 2) throw Error('expected dashboard and summary')
  if (!sample.errors.length && (sample.actualDevices !== devices || sample.online !== devices))
    throw Error('unexpected device count')
}

async function timed(client, phase, work) {
  const { sample } = client
  let timer
  try {
    await Promise.race([
      work(),
      new Promise((_, reject) => {
        timer = setTimeout(() => reject(new Error('benchmark timeout')), timeout)
      })
    ])
  } catch (err) {
    sample.timeout = err.name === 'TimeoutError' || err.message === 'benchmark timeout'
    sample.errors.push(phase + ' ' + err.message)
  } finally {
    clearTimeout(timer)
  }
}

async function round(browser, base, group, index) {
  const clients = await Promise.all(
    Array.from({ length: group.clients }, (_, i) => prepare(browser, base, i + 1))
  )
  try {
    await Promise.all(clients.map((c) => timed(c, 'navigate', () => navigate(c))))
    await Promise.all(clients.map((c) => timed(c, 'validate', () => validate(c, group.devices))))
    // The slowest navigation must finish before any client benchmarks layout.
    await Promise.all(
      clients.map((c) =>
        timed(c, 'redraw', async () => {
          if (c.sample.errors.length) return
          const requests = []
          c.page.on('request', (r) => requests.push(r.resourceType()))
          c.sample.redrawMs = await c.page.evaluate(redraw, report.settings.redraws)
          if (requests.length || c.responses.length !== 2)
            throw Error('unexpected request during measurement')
        })
      )
    )
  } finally {
    await Promise.all(clients.map((c) => c.context.close()))
  }
  const samples = clients.map((c) => c.sample)
  const starts = samples.map((s) => s.startEpochMs)
  return {
    round: index,
    startSpreadMs: starts.every(Number.isFinite) ? Math.max(...starts) - Math.min(...starts) : null,
    samples
  }
}

function stats(values) {
  if (!values.length) return null
  values.sort((a, b) => a - b)
  const q = (p) => values[Math.ceil(values.length * p) - 1]
  return { n: values.length, p50: q(0.5), p95: q(0.95), max: values.at(-1) }
}

function summarize(group) {
  const samples = group.runs.flatMap((r) => r.samples)
  const valid = samples.filter((s) => !s.errors.length)
  return {
    clientsMeasured: samples.length,
    failed: samples.length - valid.length,
    timeouts: samples.filter((s) => s.timeout).length,
    ...Object.fromEntries(
      ['loadMs', 'firstChartMs', 'readyMs', 'redrawMs'].map((key) => [
        key,
        stats(valid.flatMap((s) => s[key]))
      ])
    )
  }
}

async function save() {
  await writeFile(output + '.tmp', JSON.stringify(report, null, 2) + '\n')
  await rename(output + '.tmp', output)
}

const browser = await chromium.launch({
  channel: 'chrome',
  args: ['--disable-background-networking', '--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1']
})
report.environment.chrome = browser.version()
try {
  for (const devices of report.settings.devices) {
    const server = await livePreview({ bin, count: devices, writable: false })
    try {
      for (const clients of report.settings.clients) {
        const group = { devices, clients, runs: [] }
        report.groups.push(group)
        for (let i = 1; i <= rounds; i++) {
          group.runs.push(await round(browser, server.base, group, i))
          group.summary = summarize(group)
          await save()
          if (group.summary.failed) process.exitCode = 1
        }
        console.error(devices, clients, JSON.stringify(group.summary))
      }
    } finally {
      await server.stop()
    }
  }
  report.finished = new Date().toISOString()
} catch (err) {
  report.fatal = err.message
  throw err
} finally {
  await browser.close()
  await save()
}
