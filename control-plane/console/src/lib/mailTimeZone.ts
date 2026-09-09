export function browserMailTimeZone(
  candidate = Intl.DateTimeFormat().resolvedOptions().timeZone
): string {
  const timezone = candidate.trim()
  if (!timezone || timezone === 'Local') return 'UTC'
  try {
    new Intl.DateTimeFormat('en', { timeZone: timezone }).format()
    return timezone
  } catch {
    return 'UTC'
  }
}
