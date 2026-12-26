export function featureHost(container, connect, report, beginDeviceWrite) {
  let active
  function dispose() {
    const page = active
    active = null
    if (!page) return
    page.ctx.writable = false
    page.ctx.data = null
    page.controller.abort()
    // Revoke the editor and cancel reads immediately. An already dispatched
    // device mutation still needs its acknowledgement, even across remounts.
    if (!page.writes) page.transport?.abort()
    page.reader?.abort()
    page.root.remove()
    page.callbacks.clear()
    try {
      page.cleanup?.()
    } catch (err) {
      report(err)
    }
  }
  async function update(mount, context, { read, preempt = true } = {}) {
    if (!mount) return
    if (active && active.ctx.privacy !== context.privacy) dispose()
    if (active) {
      const page = active
      // Keep periodic refreshes serialized. For an explicit analytics range
      // change, cancel only the reads, leaving the editor and mount signal intact.
      const interrupt =
        preempt &&
        page.reader &&
        page.callbacks.size &&
        (page.ctx.from !== context.from ||
          page.ctx.to !== context.to ||
          page.ctx.historyRevision !== context.historyRevision)
      if (interrupt) {
        page.reader.abort()
        page.reader = new AbortController()
      }
      page.pending = context
      const previous = interrupt ? Promise.resolve() : page.ready
      page.ready = previous.then(async () => {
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
      transport: beginDeviceWrite ? new AbortController() : null,
      writes: 0,
      reader: read ? new AbortController() : null,
      callbacks: new Set(),
      root,
      ctx: { ...context }
    })
    const { signal } = page.controller
    container.replaceChildren(root)
    page.ready = (async () => {
      try {
        const api = await connect(page.transport?.signal ?? signal)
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
            // Standalone hosts may provide only connect(). In that case the
            // request can still be superseded even if transport cancellation is unavailable.
            if (method === 'read' && args[0] === 'analytics.report') page.reader ??= new AbortController()
            const reading = method === 'read' && page.reader?.signal
            const finish =
              method === 'write' && args[0]?.startsWith('devices.') && beginDeviceWrite
                ? beginDeviceWrite(args[1])
                : null
            if (finish) page.writes++
            let error, response
            try {
              response =
                reading && read ? await read(args[0], args[1], reading) : await api[method](...args)
            } catch (err) {
              error = err
              if ((active === page || finish) && err?.message === 'session') report(err)
              throw err
            } finally {
              if (finish) {
                page.writes--
                if (!page.writes && signal.aborted) page.transport.abort()
                finish(signal.aborted, error)
              }
            }
            if (reading?.aborted) throw reading.reason
            if (signal.aborted) throw signal.reason
            return response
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
  function setPaused(paused) {
    if (!active) return
    active.ctx.paused = paused
    if (active.pending) active.pending.paused = paused
  }
  return { dispose, update, setPaused }
}
