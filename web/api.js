// Keep management credentials in this page's memory. Nothing goes in the URL.
function endpoint(name) {
  return location.pathname.replace(/\/+$/, '') + '/' + name
}

async function exchange(path, payload, signal, token) {
  const controller = new AbortController()
  const cancel = () => controller.abort()
  if (signal?.aborted) cancel()
  signal?.addEventListener('abort', cancel, { once: true })
  const timer = setTimeout(cancel, path === 'manage' ? 16000 : 9000)
  try {
    const options = {
      credentials: 'same-origin',
      mode: 'same-origin',
      redirect: 'manual',
      cache: 'no-store',
      signal: controller.signal
    }
    if (payload) {
      const body = new URLSearchParams({ request: JSON.stringify(payload) })
      if (token) body.set('token', token)
      options.method = 'POST'
      options.body = body
    }
    const response = await fetch(endpoint(path), options)
    if (response.type === 'opaqueredirect' || response.redirected || response.status === 401)
      throw new Error('session')
    if (!response.headers.get('content-type')?.includes('application/json'))
      throw new Error(response.status === 403 ? 'session' : 'unavailable')
    const result = await response.json()
    if (result?.error && /^[a-z][a-z0-9_]{0,63}$/.test(result.error)) throw new Error(result.error)
    if (!response.ok || result?.version !== 1 || !Object.hasOwn(result, 'data'))
      throw new Error('unavailable')
    return result.data
  } finally {
    clearTimeout(timer)
    signal?.removeEventListener('abort', cancel)
  }
}

export function request(method, args = {}, signal) {
  return exchange('api', { version: 1, method, args }, signal)
}

export async function connect(signal) {
  const session = await exchange('session', null, signal)
  const writable = session?.writable === true && !!session.token
  const read = (method, args) => request(method, args, signal)
  const versions = new Map()
  const editors = new WeakMap()
  const pending = new Map()
  const revision = (module, config) => (config ? editors.get(config) : versions.get(module))
  async function editor(module, request) {
    const ticket = Symbol()
    pending.set(module, ticket)
    const result = await request
    if (ticket !== pending.get(module)) throw new Error('config_changed')
    if (!result?.config || typeof result.config !== 'object') throw new Error('unavailable')
    const version = result.revision
    versions.set(module, version)
    editors.set(result.config, version)
    return result.config
  }
  const write = async (method, args = {}) => {
    if (!writable) throw new Error('forbidden')
    if (
      method === 'integrations.confirmCleanup' ||
      ['quality.speedInstall', 'quality.speedServers', 'quality.speedRun', 'quality.speedCancel'].includes(
        method
      ) ||
      method.startsWith('alerts.') ||
      method.startsWith('storage.')
    ) {
      const version = revision(method.split('.')[0])
      if (version && !Object.hasOwn(args, 'revision')) args = { ...args, revision: version }
    }
    return exchange('manage', { version: 1, method, args }, signal, session.token)
  }
  return {
    writable,
    read,
    write,
    revision,
    config: (module) => editor(module, read('config.get', { module })),
    save: (module, config, expected = revision(module, config) ?? revision(module)) =>
      editor(module, write('config.set', { module, config, revision: expected }))
  }
}
