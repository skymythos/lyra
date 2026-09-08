export interface PriceTimeRangeFormatInput {
  startMinute: number
  endMinute: number
  timeZone: string
  locale: 'zh' | 'en'
}

const ALL_WEEKDAYS = [1, 2, 3, 4, 5, 6, 7] as const
const MONDAY_UTC = Date.UTC(2024, 0, 1)
const DAY_IN_MILLISECONDS = 24 * 60 * 60 * 1000

function normalizePriceWeekdays(weekdays: readonly number[]): number[] {
  return [
    ...new Set(weekdays.filter(day => Number.isInteger(day) && day >= 1 && day <= 7))
  ].sort((left, right) => left - right)
}

export function formatPriceWeekdays(weekdays: readonly number[], locale: 'zh' | 'en'): string {
  const normalized = normalizePriceWeekdays(weekdays)
  if (normalized.length === 0 || normalized.length === ALL_WEEKDAYS.length) {
    return locale === 'zh' ? '每天' : 'Every day'
  }

  const formatter = new Intl.DateTimeFormat(locale === 'zh' ? 'zh-CN' : 'en-US', {
    weekday: 'short',
    timeZone: 'UTC'
  })
  const weekdayName = (day: number) =>
    formatter.format(new Date(MONDAY_UTC + (day - 1) * DAY_IN_MILLISECONDS))
  const runs: number[][] = []
  normalized.forEach(day => {
    const currentRun = runs.at(-1)
    if (currentRun && currentRun[currentRun.length - 1] === day - 1) currentRun.push(day)
    else runs.push([day])
  })

  return runs
    .map(run => {
      const first = weekdayName(run[0])
      return run.length === 1 ? first : `${first}–${weekdayName(run[run.length - 1])}`
    })
    .join(locale === 'zh' ? '、' : ', ')
}

export interface PriceTimelineRange {
  rangeGroupId: string
  startMinute: number
  endMinute: number
}

export interface PriceWeekdayRange extends PriceTimelineRange {
  weekdays: readonly number[]
}

export interface PriceWeekdayGroup {
  key: string
  weekdays: number[]
  rangeIndexes: number[]
}

// A 24-hour bar only has an unambiguous meaning within one weekday schedule.
// Keep distinct weekday sets separate instead of visually stacking mutually
// exclusive prices on the same timeline. Labels describe concrete days rather
// than assuming a locale-independent definition of workdays or weekends.
export function groupPriceRangesByWeekdays(
  ranges: readonly PriceWeekdayRange[]
): PriceWeekdayGroup[] {
  const groups = new Map<string, PriceWeekdayGroup>()
  ranges.forEach((range, rangeIndex) => {
    const normalized = normalizePriceWeekdays(range.weekdays)
    const weekdays = normalized.length > 0 ? normalized : [...ALL_WEEKDAYS]
    const key = weekdays.join(',')
    const group = groups.get(key)
    if (group) group.rangeIndexes.push(rangeIndex)
    else groups.set(key, { key, weekdays, rangeIndexes: [rangeIndex] })
  })
  return [...groups.values()]
}

export interface PriceTimelineSegment {
  rangeGroupId: string
  rangeIndex: number
  segmentId: string
  startPercent: number
  widthPercent: number
}

const MINUTES_PER_DAY = 1440

const ZH_GENERIC_RANGE_NAME = /^时间段\s*(\d+)$/u
const EN_GENERIC_RANGE_NAME = /^time\s+range\s*(\d+)$/iu

const SEMANTIC_RANGE_NAMES = new Map<string, { zh: string; en: string }>([
  ['忙时', { zh: '忙时', en: 'Peak' }],
  ['忙时价格', { zh: '忙时', en: 'Peak' }],
  ['peak', { zh: '忙时', en: 'Peak' }],
  ['peak hours', { zh: '忙时', en: 'Peak' }],
  ['peak pricing', { zh: '忙时', en: 'Peak' }],
  ['闲时', { zh: '闲时', en: 'Off-peak' }],
  ['闲时价格', { zh: '闲时', en: 'Off-peak' }],
  ['off-peak', { zh: '闲时', en: 'Off-peak' }],
  ['off peak', { zh: '闲时', en: 'Off-peak' }],
  ['off-peak hours', { zh: '闲时', en: 'Off-peak' }],
  ['off peak hours', { zh: '闲时', en: 'Off-peak' }],
  ['off-peak pricing', { zh: '闲时', en: 'Off-peak' }]
])

// Resource Center supplies one authoritative name rather than localized
// variants. Translate its system-generated generic names and the small set of
// canonical pricing semantics shared across products. Other custom labels stay
// literal because Website has no authoritative translation for them.
export function formatPriceTimeRangeName(name: string, locale: 'zh' | 'en'): string {
  const normalized = name.trim()
  const semanticName = SEMANTIC_RANGE_NAMES.get(normalized.toLocaleLowerCase('en-US'))
  if (semanticName) return semanticName[locale]
  const genericNumber =
    ZH_GENERIC_RANGE_NAME.exec(normalized)?.[1] ?? EN_GENERIC_RANGE_NAME.exec(normalized)?.[1]
  if (!genericNumber) return normalized
  return locale === 'zh' ? `时间段${genericNumber}` : `Time range ${genericNumber}`
}

function formatMinute(minute: number): string {
  if (minute === 1440) return '24:00'
  return `${String(Math.floor(minute / 60)).padStart(2, '0')}:${String(minute % 60).padStart(2, '0')}`
}

function clampMinute(minute: number): number {
  return Math.min(MINUTES_PER_DAY, Math.max(0, minute))
}

function timelineSegment(
  rangeGroupId: string,
  rangeIndex: number,
  segmentIndex: number,
  startMinute: number,
  endMinute: number
): PriceTimelineSegment {
  return {
    rangeGroupId,
    rangeIndex,
    segmentId: `${rangeGroupId}-${segmentIndex}`,
    startPercent: (startMinute / MINUTES_PER_DAY) * 100,
    widthPercent: ((endMinute - startMinute) / MINUTES_PER_DAY) * 100
  }
}

// The timeline is only a visualization of the configured intervals. It never
// selects a live rate or fills gaps from the default price in the browser.
export function buildPriceTimelineSegments(
  ranges: readonly PriceTimelineRange[]
): PriceTimelineSegment[] {
  return ranges.flatMap((range, rangeIndex) => {
    const startMinute = clampMinute(range.startMinute)
    const endMinute = clampMinute(range.endMinute)
    if (startMinute === endMinute) return []
    if (startMinute < endMinute) {
      return [timelineSegment(range.rangeGroupId, rangeIndex, 0, startMinute, endMinute)]
    }
    return [
      timelineSegment(range.rangeGroupId, rangeIndex, 0, startMinute, MINUTES_PER_DAY),
      timelineSegment(range.rangeGroupId, rangeIndex, 1, 0, endMinute)
    ]
  })
}

// This only formats the server-selected display interval. Price selection and all
// fallback behavior stay on Platform, so the browser cannot re-rate a request.
export function formatPriceTimeRange({
  startMinute,
  endMinute,
  timeZone,
  locale
}: PriceTimeRangeFormatInput): string {
  const end =
    startMinute > endMinute
      ? `${locale === 'zh' ? '次日 ' : 'next day '}${formatMinute(endMinute)}`
      : formatMinute(endMinute)
  return `${formatMinute(startMinute)} – ${end} ${timeZone}`
}
