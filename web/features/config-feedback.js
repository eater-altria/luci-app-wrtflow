// Only this response guarantees Apply ran. Never replay a write, even on timeout.
export async function saveConfig(ctx, module, data, expected) {
  try {
    return { next: await ctx.save(module, data, expected) }
  } catch (error) {
    if ((error?.code || error?.message) !== 'config_sync_uncertain') throw error
  }
  const warning = '设置已生效，但目录同步失败，持久化结果尚未确认。请在重启后核对。'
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
        return { next, warning: warning + '已重新读取当前设置，请核对后再操作。' }
    } catch {
      // The write was applied even if the subsequent read failed.
    }
  }
  return { warning: warning + '无法核对当前版本，已暂停写入，请重新读取设置。' }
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
