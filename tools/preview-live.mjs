// Development-only bridge to a test build of the real WRTFlow service.
// The TCP endpoint is bound exclusively to loopback. The fixture has no
// network collector or delivery workers. It cannot edit the host configuration.
import { spawn, execFileSync } from 'node:child_process'
import { randomBytes } from 'node:crypto'
import { once } from 'node:events'
import { mkdirSync } from 'node:fs'
import { mkdtemp, readFile, rm } from 'node:fs/promises'
import { createServer } from 'node:http'
import { createConnection } from 'node:net'
import { join, resolve } from 'node:path'
import { pathToFileURL } from 'node:url'

export function buildFixture() {
  mkdirSync('.work', { recursive: true })
  const bin = resolve('.work/browser-fixture')
  execFileSync('go', ['test', '-c', '-tags', 'wrtflow_preview', '-o', bin, './daemon'], {
    env: { ...process.env, GOTOOLCHAIN: 'local', GOPROXY: 'off' },
    stdio: 'inherit'
  })
  return bin
}

function invoke(socket, q) {
  return new Promise((resolve, reject) => {
    const client = createConnection(socket)
    let buffer = ''
    client.setEncoding('utf8')
    client.setTimeout(15000, () => client.destroy(new Error('timeout')))
    client.once('error', reject)
    client.once('connect', () => client.write(JSON.stringify(q) + '\n'))
    client.on('data', (chunk) => {
      buffer += chunk
    })
    client.once('end', () => {
      try {
        resolve(JSON.parse(buffer))
      } catch {
        reject(new Error('invalid response'))
      }
    })
  })
}

export async function livePreview({
  count = 80,
  port = 0,
  writable = true,
  bin = buildFixture(),
  banner = false
} = {}) {
  const html = await readFile('build/root/usr/share/wrtflow/index.html', 'utf8')
  const dir = await mkdtemp('/tmp/wf-preview-')
  const child = spawn(bin, ['-test.run', '^TestBrowserFixture$', '-test.timeout', '0'], {
    env: { ...process.env, WRTFLOW_PREVIEW_DIR: dir, WRTFLOW_PREVIEW_COUNT: String(count) },
    stdio: ['pipe', 'pipe', 'inherit']
  })
  const exit = once(child, 'close').catch(() => {})
  let server
  const stop = async () => {
    if (server?.listening) {
      server.close()
      server.closeAllConnections()
    }
    child.stdin.end()
    const timer = setTimeout(() => child.kill(), 20000)
    try {
      await exit
    } finally {
      clearTimeout(timer)
      await rm(dir, { recursive: true, force: true })
    }
  }
  const token = randomBytes(24).toString('hex')
  let base = ''
  try {
    await new Promise((ok, fail) => {
      const timer = setTimeout(() => fail(new Error('preview startup timed out')), 60000)
      let log = ''
      child.once('exit', () => {
        clearTimeout(timer)
        fail(new Error('preview exited ' + log.slice(0, 500)))
      })
      child.once('error', fail)
      child.stdout.on('data', (chunk) => {
        log += chunk.toString()
        if (log.includes('WRTFLOW_PREVIEW_READY')) {
          clearTimeout(timer)
          ok()
        }
      })
    })
    server = createServer(async (req, res) => {
      res.setHeader('Cache-Control', 'no-store')
      res.setHeader('X-Content-Type-Options', 'nosniff')
      res.setHeader('X-Frame-Options', 'DENY')
      res.setHeader('Content-Type', 'application/json')
      const error = (code = 400) => {
        res.statusCode = code
        res.end(JSON.stringify({ version: 1, error: code === 403 ? 'forbidden' : 'unavailable' }))
      }
      if ('http://' + req.headers.host !== base || (req.headers.origin && req.headers.origin !== base))
        return error(403)
      try {
        const url = new URL(req.url, base)
        const endpoint = url.pathname.split('/').at(-1)
        if (endpoint === 'session')
          return res.end(JSON.stringify({ version: 1, data: { writable, token: writable ? token : null } }))
        let q
        if (endpoint === 'data') {
          const args = {
            target: url.searchParams.get('target') || 'wan',
            from: Number(url.searchParams.get('from') || -600),
            to: Number(url.searchParams.get('to') || 0)
          }
          q = { version: 1, method: 'history.dashboard', args }
        } else if (endpoint === 'api' || endpoint === 'manage') {
          if (req.method !== 'POST') return error(400)
          let body = ''
          req.setEncoding('utf8')
          for await (const chunk of req) {
            body += chunk
            if (body.length > 256 * 1024) return error(413)
          }
          const params = new URLSearchParams(body)
          q = JSON.parse(params.get('request'))
          if (endpoint === 'manage') {
            if (!writable || params.get('token') !== token || req.headers.origin !== base) return error(403)
            if (
              ![
                'config.set',
                'devices.update',
                'devices.split',
                'devices.merge',
                'alerts.ack',
                'alerts.mute',
                'storage.backup',
                'storage.maintain',
                'storage.restore',
                'storage.delete'
              ].includes(q.method)
            )
              return error(403)
            if (q.method === 'config.set') {
              if (
                !Object.hasOwn(q.args, 'module') ||
                !Object.hasOwn(q.args, 'config') ||
                Object.keys(q.args).some((k) => !['module', 'config', 'revision'].includes(k))
              )
                return error(403)
              if (
                q.args.module === 'storage' &&
                Object.keys(q.args.config).some(
                  (k) =>
                    !['days', 'limitMiB', 'backupHours', 'backupCount'].includes(k) &&
                    !(
                      k === 'backupDir' &&
                      [join(dir, 'alpha', 'wrtflow'), join(dir, 'beta', 'wrtflow')].includes(
                        q.args.config[k]
                      )
                    ) &&
                    q.args.config[k] !== ''
                )
              )
                return error(403)
            }
          }
        } else {
          if (!['/', '/cgi-bin/luci/admin/status/wrtflow'].includes(url.pathname)) return error(404)
          res.setHeader('Content-Type', 'text/html; charset=utf-8')
          res.setHeader(
            'Content-Security-Policy',
            "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'"
          )
          return res.end(
            banner
              ? html
                  .replace('<title>', '<title>演示 · ')
                  .replace(
                    '<body>',
                    '<body><div role="banner" style="padding:8px;text-align:center;color:var(--muted)">本机演示使用合成采样，设置和数据在退出后清除</div>'
                  )
              : html
          )
        }
        const result = await invoke(join(dir, endpoint === 'manage' ? 'write.sock' : 'read.sock'), q)
        res.end(JSON.stringify(endpoint === 'data' ? result.data || result : result))
      } catch {
        error(503)
      }
    })
    server.listen(port, '127.0.0.1')
    await once(server, 'listening')
    base = 'http://127.0.0.1:' + server.address().port
    return { base, stop, dir }
  } catch (err) {
    await stop()
    throw err
  }
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const { base, stop } = await livePreview({
    port: Number(process.env.PORT || 33481),
    count: Number(process.env.DEVICES || 80),
    banner: true
  })
  console.log(base)
  for (const signal of ['SIGINT', 'SIGTERM']) process.once(signal, () => void stop())
}
