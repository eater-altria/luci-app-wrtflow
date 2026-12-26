import test from 'node:test'
import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'

// Exercise the shipped LuCI validators with a minimal form host.
async function validators() {
  const src = await readFile('package/root/www/luci-static/resources/view/wrtflow/settings.js', 'utf8')
  const fields = {}
  class Map {
    section() {
      return {
        option(_, name) {
          return (fields[name] = { value() {} })
        }
      }
    }
    render() {
      return Promise.resolve({ appendChild() {} })
    }
  }
  const view = Function(
    'view',
    'form',
    '_',
    'E',
    'L',
    src
  )(
    { extend: (v) => v },
    { Map },
    (s) => s,
    () => ({}),
    { url: (path) => path }
  )
  await view.render()
  return fields
}

test('history and mount validators count UTF-8 bytes and reject ambiguous paths', async () => {
  const { history, mount, wan } = await validators()
  const atLimit = '/mnt/' + '测'.repeat(75) + 'ab/wrtflow'
  const overLimit = atLimit.replace('ab', 'abc')
  assert.equal(Buffer.byteLength(atLimit), 240)
  assert.equal(history.validate('', atLimit), true)
  for (const path of [
    overLimit,
    '/tmp/' + '测'.repeat(80) + '/wrtflow',
    '/mnt/./wrtflow',
    '/tmp//wrtflow',
    '/usr/lib/../wrtflow',
    '/tmp/a\\b/wrtflow',
    '/etc/other',
    '/mnt/line\nbreak/wrtflow'
  ]) {
    assert.notEqual(history.validate('', path), true, path)
  }
  history.formvalue = () => atLimit
  assert.equal(mount.validate('', atLimit), true)
  history.formvalue = () => overLimit
  assert.notEqual(mount.validate('', overLimit), true)
  assert.notEqual(mount.validate('', '/mnt/测'), true)
  assert.equal(mount.validate('', ''), true)
  assert.equal(wan.validate('', 'wan_2'), true)
  assert.notEqual(wan.validate('', 'not valid'), true)
})
