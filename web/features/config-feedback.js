// Only this response guarantees Apply ran. Never replay a write, even on timeout.
export async function saveConfig(ctx, module, data, expected) {
  try {
    return { next: await ctx.save(module, data, expected) }
  } catch (error) {
    if ((error?.code || error?.message) !== 'config_sync_uncertain') throw error
  }
  const warning = '设置已生效，但未能确认已写入磁盘，重启后请再检查。'
  if (!ctx.signal?.aborted && ctx.writable && !ctx.privacy) {
    try {
      const next = await ctx.config(module)
      const version = ctx.revision?.(module, next)
      // A concurrent writer may have superseded this edit. Only display the
      // freshly read, masked object, never bind a new revision to the draft.
      if (
        next &&
        typeof version === 'string' &&
        version &&
        version !== expected &&
        (module !== 'traffic' || next.revision === data.revision)
      )
        return { next, warning: warning + '已重新加载最新配置，确认无误后再操作。' }
    } catch {
      // The write was applied even if the subsequent read failed.
    }
  }
  return { warning: warning + '当前无法核对最新配置，已暂停修改，请重新加载。' }
}

export function showWarning(form, warning) {
  form.parentElement.querySelector('[data-sync-warning]')?.remove()
  if (!warning) return
  const note = document.createElement('p')
  note.dataset.syncWarning = ''
  note.setAttribute('role', 'alert')
  note.textContent = warning
  form.before(note)
}
