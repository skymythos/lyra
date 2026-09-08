import { displayTimeZone } from './dateTime'

export function clientTimeZone(): string {
  return displayTimeZone()
}

export function formatTrendTimestamp(
  value: string,
  locale: 'zh' | 'en',
  timeZone: string = clientTimeZone()
): string {
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return value
  return new Intl.DateTimeFormat(locale === 'zh' ? 'zh-CN' : 'en-US', {
    month: 'short',
    day: 'numeric',
    hour: '2-digit',
    minute: '2-digit',
    timeZone
  }).format(date)
}

export function formatTrendAxisTimestamp(
  value: string,
  locale: 'zh' | 'en',
  timeZone: string = clientTimeZone()
): string {
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return value
  return new Intl.DateTimeFormat(locale === 'zh' ? 'zh-CN' : 'en-US', {
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    hour12: false,
    timeZone
  }).format(date)
}

export function niceTrendMax(values: Array<number | null>, fixedMax?: number) {
  if (fixedMax != null) return fixedMax
  const highest = Math.max(0, ...values.map(value => value ?? 0))
  if (highest <= 0) return 1
  const exponent = 10 ** Math.floor(Math.log10(highest))
  const normalized = highest / exponent
  const ceiling = normalized <= 1 ? 1 : normalized <= 2 ? 2 : normalized <= 5 ? 5 : 10
  return ceiling * exponent
}
