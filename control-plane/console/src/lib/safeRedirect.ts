const DEFAULT_REDIRECT = '/workspace/overview'
const SAFE_ORIGIN = 'https://redirect.invalid'
function hasControlCharacter(value: string): boolean {
  return [...value].some(character => {
    const code = character.charCodeAt(0)
    return code <= 0x1f || code === 0x7f
  })
}

export function safeRedirectOrNull(value: string | null | undefined): string | null {
  if (value == null) return null
  if (
    !value ||
    !value.startsWith('/') ||
    value.startsWith('//') ||
    value.includes('\\') ||
    value.includes('..') ||
    hasControlCharacter(value)
  ) {
    return null
  }

  try {
    const url = new URL(value, SAFE_ORIGIN)
    if (url.origin !== SAFE_ORIGIN) return null
    return `${url.pathname}${url.search}${url.hash}`
  } catch {
    return null
  }
}

export function normalizeSafeRedirect(
  value: string | null | undefined,
  fallback = DEFAULT_REDIRECT
): string {
  return safeRedirectOrNull(value) ?? safeRedirectOrNull(fallback) ?? DEFAULT_REDIRECT
}
