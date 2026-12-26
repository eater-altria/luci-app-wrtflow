import { readdir, readFile, writeFile, mkdir, cp, copyFile, rm } from 'node:fs/promises'
import { createHash } from 'node:crypto'
import { build, transform } from 'esbuild'
import { views } from '../web/views.js'

const root = 'build/root'
const read = (path) => readFile(path, 'utf8')
const web = 'build/root/usr/share/wrtflow'
const controller = root + '/usr/share/ucode/luci/controller/admin/wrtflow.uc'
const icons =
  `bell settings maximize minimize sliders-horizontal plus minus rotate-ccw image file-json activity gauge monitor-smartphone ethernet-port globe network router cpu link menu info
arrow-up-left arrow-up-right chevron-left chevron-right chevron-down chevrons-up-down
panel-left pause play refresh-cw share calendar-days search arrow-down-wide-narrow x
chart-line download arrow-down arrow-up arrow-down-circle arrow-up-circle arrow-up-down
circle-check triangle-alert server hard-drive laptop monitor smartphone tablet tv wifi
box watch speaker headphones gamepad-2 cctv lightbulb printer radio cloud shield-check
chart-pie chart-no-axes-combined circle-dashed clock-3 check database external-link
circle-arrow-down circle-arrow-up arrow-left circle-help cable columns-2 server-cog`
    .trim()
    .split(/\s+/)
const symbols = await Promise.all(
  icons.map(async (name) => {
    const svg = await read('node_modules/lucide-static/icons/' + name + '.svg')
    return (
      '<symbol id="icon-' +
      name +
      '" viewBox="0 0 24 24">' +
      svg.match(/<svg[^>]*>([\s\S]+)<\/svg>/)[1].replace(/\s+/g, ' ') +
      '</symbol>'
    )
  })
)
const license = (await read('node_modules/lucide-static/LICENSE')).replaceAll('--', '—')
const sprite =
  '<!-- Lucide\n' +
  license +
  '-->\n<svg class="sprite" aria-hidden="true" xmlns="http://www.w3.org/2000/svg"><defs>' +
  symbols.join('') +
  '</defs></svg>'
const files = await readdir('web/features').catch((err) => {
  if (err.code === 'ENOENT') return []
  throw err
})
const modules = views.map(([view]) => view + '.js').filter((file) => files.includes(file))
const registry = modules
  .map((file) => `export {mount as ${file.slice(0, -3)}} from './features/${file}'`)
  .join('\n')
const styles = await Promise.all(
  modules
    .map((file) => file.replace(/\.js$/, '.css'))
    .filter((file) => files.includes(file))
    .map((file) => read('web/features/' + file))
)
const js = (
  await build({
    entryPoints: ['web/app.js'],
    bundle: true,
    plugins: [
      {
        name: 'features',
        setup(builder) {
          builder.onResolve({ filter: /^wrtflow:features$/ }, () => ({
            path: 'features',
            namespace: 'registry'
          }))
          builder.onLoad({ filter: /.*/, namespace: 'registry' }, () => ({
            contents: registry || 'export {}',
            resolveDir: process.cwd() + '/web'
          }))
        }
      }
    ],
    minify: true,
    write: false,
    format: 'iife',
    target: ['safari16', 'chrome105', 'firefox110']
  })
).outputFiles[0].text.trim()
const css = (
  await transform(
    [await read('web/style.css'), ...styles, await read('web/chart-interactions.css')].join('\n'),
    {
      loader: 'css',
      minify: true,
      target: ['safari16', 'chrome105', 'firefox110']
    }
  )
).code
const hash = createHash('sha256').update(js).digest('base64')
if (/<\/script/i.test(js)) throw new Error('Embedded script terminator')
const html = (await read('web/index.html'))
  .replace('/*__CSS__*/', () => css)
  .replace('<!--__ICONS__-->', () => sprite)
  .replace('/*__JS__*/', () => js)
await rm(root, { recursive: true, force: true })
await cp('package/root', root, { recursive: true })
await mkdir(web, { recursive: true })
await writeFile(web + '/index.html', html)
await writeFile(controller, (await read(controller)).replace('__SCRIPT_HASH__', hash))
await mkdir(root + '/usr/sbin', { recursive: true })
try {
  await copyFile('build/wrtflow', root + '/usr/sbin/wrtflow')
} catch (e) {
  if (e.code !== 'ENOENT') throw e
}
console.log('Dashboard', Buffer.byteLength(html), 'bytes')
