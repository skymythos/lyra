import { DEFAULT_TIME_ZONE, normalizeIanaTimeZone } from './timeZone'

export type BrowserDateTimeFormatOptions = {
  includeYear?: boolean
  timeZone?: string
}

let displayTimeZoneResolver: (() => string | null | undefined) | null = null

function browserTimeZone(): string {
  return Intl.DateTimeFormat().resolvedOptions().timeZone || DEFAULT_TIME_ZONE
}

export function setDisplayTimeZoneResolver(
  resolver: (() => string | null | undefined) | null
): void {
  displayTimeZoneResolver = resolver
}

export function displayTimeZone(): string {
  return normalizeIanaTimeZone(displayTimeZoneResolver?.(), browserTimeZone())
}

function partValue(parts: Intl.DateTimeFormatPart[], type: Intl.DateTimeFormatPartTypes): string {
  return parts.find(part => part.type === type)?.value ?? ''
}

export function formatBrowserDateTime(
  value: string,
  { includeYear = true, timeZone = displayTimeZone() }: BrowserDateTimeFormatOptions = {}
): string {
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return value

  const parts = new Intl.DateTimeFormat('en-CA', {
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    hourCycle: 'h23',
    timeZone
  }).formatToParts(date)
  const year = partValue(parts, 'year')
  const month = partValue(parts, 'month')
  const day = partValue(parts, 'day')
  const hour = partValue(parts, 'hour')
  const minute = partValue(parts, 'minute')
  const datePart = includeYear ? `${year}-${month}-${day}` : `${month}-${day}`

  return `${datePart} ${hour}:${minute}`
}

export function formatBrowserDate(
  value: string,
  { timeZone = displayTimeZone() }: Pick<BrowserDateTimeFormatOptions, 'timeZone'> = {}
): string {
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return value

  const parts = new Intl.DateTimeFormat('en-CA', {
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    timeZone
  }).formatToParts(date)

  return `${partValue(parts, 'year')}-${partValue(parts, 'month')}-${partValue(parts, 'day')}`
}
