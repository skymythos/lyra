export type ClipboardCopyResult =
  | {
      ok: true
      method: 'clipboard-api' | 'exec-command'
    }
  | {
      ok: false
      reason: 'unsupported' | 'blocked' | 'failed'
    }

function isClipboardPermissionError(error: unknown) {
  return (
    error instanceof DOMException &&
    (error.name === 'NotAllowedError' ||
      error.name === 'SecurityError' ||
      error.name === 'InvalidStateError')
  )
}

function fallbackCopyText(text: string): ClipboardCopyResult {
  if (typeof document === 'undefined' || typeof document.execCommand !== 'function') {
    return { ok: false, reason: 'unsupported' }
  }

  const activeElement =
    document.activeElement instanceof HTMLElement ? document.activeElement : null
  const textarea = document.createElement('textarea')

  textarea.value = text
  textarea.setAttribute('readonly', 'true')
  textarea.setAttribute('aria-hidden', 'true')
  textarea.style.position = 'fixed'
  textarea.style.top = '0'
  textarea.style.left = '-9999px'
  textarea.style.opacity = '0'
  textarea.style.pointerEvents = 'none'

  const container = activeElement?.closest('[role="dialog"]') ?? document.body
  container.appendChild(textarea)
  textarea.focus()
  textarea.select()
  textarea.setSelectionRange(0, textarea.value.length)

  try {
    if (document.execCommand('copy')) {
      activeElement?.focus()
      return { ok: true, method: 'exec-command' }
    }

    return { ok: false, reason: 'blocked' }
  } catch {
    return { ok: false, reason: 'failed' }
  } finally {
    textarea.remove()
    activeElement?.focus()
  }
}

export async function copyTextToClipboard(text: string): Promise<ClipboardCopyResult> {
  if (typeof window === 'undefined') {
    return { ok: false, reason: 'unsupported' }
  }

  try {
    if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text)
      return { ok: true, method: 'clipboard-api' }
    }
  } catch (error) {
    if (isClipboardPermissionError(error)) {
      const fallbackResult = fallbackCopyText(text)
      return fallbackResult.ok ? fallbackResult : { ok: false, reason: 'blocked' }
    }

    const fallbackResult = fallbackCopyText(text)
    return fallbackResult.ok ? fallbackResult : { ok: false, reason: 'failed' }
  }

  return fallbackCopyText(text)
}
