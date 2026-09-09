import type { BillingExportPeriodType } from '@/api/types'

export interface BillingExportPeriodPreview {
  period: string
  rangeStartUtc: string
  rangeEndUtc: string
}

interface CalendarDate {
  year: number
  month: number
  day: number
}

function datePartsInTimeZone(date: Date, timeZone: string): CalendarDate {
  const parts = new Intl.DateTimeFormat('en-CA', {
    timeZone,
    year: 'numeric',
    month: '2-digit',
    day: '2-digit'
  }).formatToParts(date)
  const value = (type: Intl.DateTimeFormatPartTypes) =>
    Number(parts.find(part => part.type === type)?.value)
  return { year: value('year'), month: value('month'), day: value('day') }
}

function calendarDateToUtc(date: CalendarDate): Date {
  const instant = new Date(0)
  instant.setUTCHours(0, 0, 0, 0)
  instant.setUTCFullYear(date.year, date.month - 1, date.day)
  return instant
}

function calendarOrdinal(date: CalendarDate): number {
  return date.year * 10_000 + date.month * 100 + date.day
}

/** Find the first real instant belonging to an IANA civil date. */
function firstInstantOfCivilDate(date: CalendarDate, timeZone: string): Date {
  const target = calendarOrdinal(date)
  const approximate = calendarDateToUtc(date).getTime()
  let lower = approximate - 48 * 60 * 60 * 1_000
  let upper = approximate + 48 * 60 * 60 * 1_000
  const ordinalAt = (instant: number) =>
    calendarOrdinal(datePartsInTimeZone(new Date(instant), timeZone))

  if (ordinalAt(lower) >= target || ordinalAt(upper) < target) {
    throw new Error('Billing export period is outside the supported time-zone range')
  }

  // Local civil dates are ordered along the UTC timeline. Binary search the
  // first millisecond whose rendered date is the target date or later. This
  // correctly handles zones where midnight itself is skipped.
  while (lower + 1 < upper) {
    const middle = lower + Math.floor((upper - lower) / 2)
    if (ordinalAt(middle) >= target) upper = middle
    else lower = middle
  }

  if (ordinalAt(upper) !== target) {
    throw new Error('Billing export period does not exist in this time zone')
  }
  return new Date(upper)
}

function parsePeriod(type: BillingExportPeriodType, period: string): CalendarDate {
  const pattern =
    type === 'day'
      ? /^(\d{4})-(\d{2})-(\d{2})$/
      : type === 'month'
        ? /^(\d{4})-(\d{2})$/
        : /^(\d{4})$/
  const match = pattern.exec(period)
  if (!match) throw new Error('Invalid billing export period')

  const year = Number(match[1])
  const month = type === 'year' ? 1 : Number(match[2])
  const day = type === 'day' ? Number(match[3]) : 1
  const normalized = calendarDateToUtc({ year, month, day })
  if (
    normalized.getUTCFullYear() !== year ||
    normalized.getUTCMonth() + 1 !== month ||
    normalized.getUTCDate() !== day
  ) {
    throw new Error('Invalid billing export period')
  }
  return { year, month, day }
}

function addPeriod(start: CalendarDate, type: BillingExportPeriodType): CalendarDate {
  const date = calendarDateToUtc(start)
  if (type === 'day') date.setUTCDate(date.getUTCDate() + 1)
  if (type === 'month') date.setUTCMonth(date.getUTCMonth() + 1)
  if (type === 'year') date.setUTCFullYear(date.getUTCFullYear() + 1)
  return {
    year: date.getUTCFullYear(),
    month: date.getUTCMonth() + 1,
    day: date.getUTCDate()
  }
}

export function currentBillingExportPeriod(
  type: BillingExportPeriodType,
  timeZone: string,
  now = new Date()
): string {
  const { year, month, day } = datePartsInTimeZone(now, timeZone)
  const monthValue = String(month).padStart(2, '0')
  if (type === 'year') return String(year)
  if (type === 'month') return `${year}-${monthValue}`
  return `${year}-${monthValue}-${String(day).padStart(2, '0')}`
}

export function buildBillingExportPeriodPreview(
  type: BillingExportPeriodType,
  period: string,
  timeZone: string,
  now = new Date()
): BillingExportPeriodPreview {
  // Constructing the formatter is also the platform-native validation for an
  // IANA zone and prevents silently falling back to the host time zone.
  new Intl.DateTimeFormat('en-US', { timeZone }).format(now)
  const start = parsePeriod(type, period)
  if (period > currentBillingExportPeriod(type, timeZone, now)) {
    throw new Error('Future billing periods cannot be exported')
  }
  const end = addPeriod(start, type)
  return {
    period,
    rangeStartUtc: firstInstantOfCivilDate(start, timeZone).toISOString(),
    rangeEndUtc: firstInstantOfCivilDate(end, timeZone).toISOString()
  }
}
