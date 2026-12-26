// Local UI development fixture. Never installed on the router.
import { createServer } from 'node:http'
import { readFile } from 'node:fs/promises'
import { pathToFileURL } from 'node:url'

const names = [
  '客厅电视',
  'MacBook Pro',
  '家庭存储',
  'iPhone',
  '工作室电脑',
  'iPad Air',
  '智能音箱',
  '书房灯',
  'AirPrint 打印机',
  '卧室空调',
  '门口摄像头',
  '网关'
]
const weights = [0.327, 0.244, 0.168, 0.12, 0.043, 0.032, 0.023, 0.02, 0.01, 0.006, 0.005, 0.002]
const sampleDevice = (n, i) => ({
  key: 'd:02:00:00:00:00:' + i.toString(16).padStart(2, '0'),
  role: 'device',
  name: n,
  ip: '192.168.50.' + (i + 2),
  mac: '02:00:00:00:00:' + i.toString(16).padStart(2, '0'),
  present: true
})
const sampleLink = (name, i) => ({ key: 'i:' + name, role: i % 2 ? 'lan' : 'wan', name, present: true })
export function fixture(params, clock = Math.floor(Date.now() / 5000) * 5) {
  const target = params.get('target') || 'wan'
  let from = Number(params.get('from') || -600)
  const to = Number(params.get('to')) || clock
  if (from < 0) from += to
  const first = clock - 60 * 86400
  const step =
    [5, 30, 60, 120, 300, 600, 900, 1800, 3600, 7200, 14400, 21600, 43200, 86400].find(
      (x) => x * 165 >= to - from
    ) || 86400
  const series = []
  const rows = [...names.map(sampleDevice), ...['pppoe-wan', 'br-lan', 'eth0', 'eth1'].map(sampleLink)]
  for (const r of rows) {
    r.seen = clock
    r.down = 0
    r.up = 0
    r.recent = { up: 0, down: 0 }
  }
  const total = { up: 0, down: 0 }
  const recent = { up: 0, down: 0 }
  const gen = (t, n = 1) => Math.sin(t * n * 0.013) * 0.65 + Math.cos(t * 0.0028 * n) * 0.35
  for (let t = Math.max(from, first); t < Math.min(to, clock); t += step) {
    const end = Math.min(t + step, to, clock)
    const x = (t / step) % 10000
    const f = Math.max(0.1, 1.3 + gen(x, 13) + gen(x, 31) * 0.59 + Math.sin(x * 1.26) * 0.23)
    const g = Math.max(0.06, 1.15 + gen(x + 4, 18) + Math.cos(x * 1.04) * 0.19)
    let down = 0,
      up = 0
    for (let i = 0; i < rows.length; i++) {
      const w = weights[i] || 1.04
      const d = Math.round(6900000 * f * w * (1 + gen(x + i * 6, i + 1) * 0.22) * (end - t))
      const u = Math.round(1620000 * g * w * (1 + gen(x - i * 5, i + 5) * 0.4) * (end - t))
      const r = rows[i]
      r.down += d
      r.up += u
      r.recent = { down: Math.round((d * 5) / (end - t)), up: Math.round((u * 5) / (end - t)) }
      if (
        r.key === target ||
        (target === 'devices' && r.role === 'device') ||
        (target === 'wan' && r.name === 'pppoe-wan')
      ) {
        down += d
        up += u
      }
    }
    total.up += up
    total.down += down
    recent.down = Math.round((down * 5) / (end - t))
    recent.up = Math.round((up * 5) / (end - t))
    series.push([t, end, down, up, end - t])
  }
  return {
    router: 'WRTFlow 示例',
    wan: 'pppoe-wan',
    lan: 'br-lan',
    saved: clock - 140,
    diskBytes: 3123210,
    diskLimit: 16777216,
    days: 90,
    from,
    to,
    target,
    now: clock,
    first,
    last: clock,
    step,
    resolution: 5,
    covered: Math.max(0, Math.min(to, clock) - Math.max(from, first)),
    currentSeconds: 5,
    total,
    recent,
    series,
    rows
  }
}
export function preview() {
  return createServer(async (req, res) => {
    const url = new URL(req.url, 'http://localhost')
    res.setHeader('Cache-Control', 'no-store')
    if (url.pathname.endsWith('/data')) {
      res.setHeader('Content-Type', 'application/json')
      res.end(JSON.stringify(fixture(url.searchParams)))
    } else if (url.pathname.endsWith('/overview')) {
      res.setHeader('Content-Type', 'text/html; charset=utf-8')
      res.end('<p>本地预览仅提供示例流量。<a href="/">返回流量监测</a></p>')
    } else {
      res.setHeader('Content-Type', 'text/html; charset=utf-8')
      const html = await readFile('build/root/usr/share/wrtflow/index.html', 'utf8')
      res.end(
        html
          .replace('<title>流量监测', '<title>示例 · 流量监测')
          .replace(
            '<body>',
            '<body><div role="banner" style="font:500 13px system-ui;color:var(--muted);text-align:center;padding:8px 10px 0">本地预览使用示例数据</div>'
          )
      )
    }
  })
}
if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const port = +(process.env.PORT || 33481)
  preview().listen(port, '127.0.0.1', () => console.log('http://127.0.0.1:' + port + '/', process.pid))
}
