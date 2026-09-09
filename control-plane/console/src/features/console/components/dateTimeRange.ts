export type DateTimeRangePreset = '1h' | '1d' | '7d' | '30d' | 'custom'

export type DateTimeRangeValue = {
  preset: DateTimeRangePreset
  from: string
  to: string
}

export type DateTimeRangeValidationError =
  'required' | 'invalid' | 'order' | 'future' | 'too_long' | null

const PRESET_DURATION_MS: Record<Exclude<DateTimeRangePreset, 'custom'>, number> = {
  '1h': 60 * 60 * 1000,
  '1d': 24 * 60 * 60 * 1000,
  '7d': 7 * 24 * 60 * 60 * 1000,
  '30d': 30 * 24 * 60 * 60 * 1000
}

export function resolveDateTimeRangePreset(
  preset: Exclude<DateTimeRangePreset, 'custom'>,
  now = new Date()
): DateTimeRangeValue {
  const end = new Date(now)
  end.setMilliseconds(0)
  return {
    preset,
    from: new Date(end.getTime() - PRESET_DURATION_MS[preset]).toISOString(),
    to: end.toISOString()
  }
}

export function resolveDateTimeRangeForRequest(
  value: DateTimeRangeValue,
  now = new Date()
): DateTimeRangeValue {
  return value.preset === 'custom' ? value : resolveDateTimeRangePreset(value.preset, now)
}

export function resolveDateTimeRangeFromUrl(
  preset: DateTimeRangePreset,
  from: string,
  to: string
): DateTimeRangeValue {
  const fromDate = new Date(from)
  const toDate = new Date(to)
  if (
    from &&
    to &&
    !Number.isNaN(fromDate.getTime()) &&
    !Number.isNaN(toDate.getTime()) &&
    toDate.getTime() > fromDate.getTime()
  ) {
    return {
      preset,
      from: fromDate.toISOString(),
      to: toDate.toISOString()
    }
  }

  return resolveDateTimeRangePreset(preset === 'custom' ? '7d' : preset)
}

export function validateDateTimeRange(
  from: Date | null,
  to: Date | null,
  maxDurationMs = 30 * 24 * 60 * 60 * 1000,
  now = new Date()
): DateTimeRangeValidationError {
  if (!from || !to) return 'required'
  if (Number.isNaN(from.getTime()) || Number.isNaN(to.getTime())) return 'invalid'
  if (to.getTime() <= from.getTime()) return 'order'
  if (to.getTime() > now.getTime()) return 'future'
  if (to.getTime() - from.getTime() > maxDurationMs) return 'too_long'
  return null
}

export function dateTimeRangeBucket(value: DateTimeRangeValue): 'hour' | 'day' {
  const duration = new Date(value.to).getTime() - new Date(value.from).getTime()
  return duration <= 48 * 60 * 60 * 1000 ? 'hour' : 'day'
}

export function toDateTimeRangeValue(
  from: Date,
  to: Date,
  preset: DateTimeRangePreset = 'custom'
): DateTimeRangeValue {
  return { preset, from: from.toISOString(), to: to.toISOString() }
}
