export function featureHost(container, connect, report) {
  let active
  function dispose() {
    const page = active
    active = null
    if (!page) return
    page.controller.abort()
    page.root.remove()
    page.callbacks.clear()
    page.cleanup?.()
  }
  async function update(mount, context) {
    if (!mount) return
    if (active) {
      const page = active
      Object.assign(page.ctx, context)
      await page.ready
      for (const fn of page.callbacks) {
        if (active !== page) return
        try {
          await fn()
        } catch (err) {
          if (active === page) report(err)
        }
      }
      return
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
          signal,
          refresh(fn) {
            page.callbacks.add(fn)
            return () => page.callbacks.delete(fn)
          }
        })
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
