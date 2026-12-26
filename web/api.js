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
  const write = async (method, args = {}) => {
    if (!writable) throw new Error('forbidden')
    return exchange('manage', { version: 1, method, args }, signal, session.token)
  }
  return {
    writable,
    read,
    write,
    config: async (module) => (await read('config.get', { module })).config,
    save: async (module, config) => (await write('config.set', { module, config })).config
  }
}
