export function featureHost(container, connect, report) {
  let active
  function dispose() {
    const page = active
    active = null
    if (!page) return
    page.ctx.writable = false
    page.ctx.data = null
    page.controller.abort()
    page.root.remove()
    page.callbacks.clear()
    try {
      page.cleanup?.()
    } catch (err) {
      report(err)
    }
  }
  async function update(mount, context) {
    if (!mount) return
    if (active) {
      const page = active
      // Serialize overlapping range changes and skip superseded queued work.
      page.pending = context
      page.ready = page.ready.then(async () => {
        if (active !== page || page.pending !== context) return
        Object.assign(page.ctx, context)
        for (const fn of [...page.callbacks]) {
          if (active !== page || page.pending !== context) return
          try {
            await fn()
          } catch (err) {
            if (active === page && (page.pending === context || err?.message === 'session')) report(err)
          }
        }
      })
      return page.ready
    }
    const root = document.createElement('div')
    const page = (active = {
      controller: new AbortController(),
      callbacks: new Set(),
      root,
      ctx: { ...context }
    })
    const { signal } = page.controller
    container.replaceChildren(root)
    page.ready = (async () => {
      try {
        const api = await connect(signal)
        if (signal.aborted) return
        Object.assign(page.ctx, api, {
          writable: !context.privacy && api.writable === true,
          signal,
          refresh(fn) {
            page.callbacks.add(fn)
            return () => page.callbacks.delete(fn)
          }
        })
        // A feature may catch an API rejection and show a local error. Session loss
        // must still invalidate the entire shell before control returns to it.
        for (const method of ['read', 'write', 'config', 'save']) {
          if (typeof api[method] !== 'function') continue
          page.ctx[method] = async (...args) => {
            if (signal.aborted) throw signal.reason
            if ((method === 'write' || method === 'save') && !page.ctx.writable)
              throw new Error('forbidden')
            try {
              return await api[method](...args)
            } catch (err) {
              if (active === page && err?.message === 'session') report(err)
              throw err
            }
          }
        }
        const cleanup = await mount(root, page.ctx)
        if (typeof cleanup === 'function') {
          if (signal.aborted) cleanup()
          else page.cleanup = cleanup
        }
      } catch (err) {
        if (active === page) {
          dispose()
          report(err)
        }
      }
    })()
    await page.ready
  }
  return { dispose, update }
}
