export const DEFAULT_TIME_ZONE = 'Asia/Shanghai'

export function isValidIanaTimeZone(value: unknown): value is string {
  if (typeof value !== 'string' || !value.trim()) return false
  try {
    new Intl.DateTimeFormat('en-US', { timeZone: value.trim() }).format(0)
    return true
  } catch {
    return false
  }
}

export function normalizeIanaTimeZone(value: unknown, fallback = DEFAULT_TIME_ZONE): string {
  return isValidIanaTimeZone(value) ? value.trim() : fallback
}

export function resolveUserTimeZone(userTimeZone: unknown, workspaceTimeZone: unknown): string {
  const normalizedWorkspace = normalizeIanaTimeZone(workspaceTimeZone)
  return normalizeIanaTimeZone(userTimeZone, normalizedWorkspace)
}
