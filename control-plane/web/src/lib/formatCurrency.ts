const USD_FORMATTER = new Intl.NumberFormat('en-US', {
  style: 'currency',
  currency: 'USD',
  minimumFractionDigits: 2,
  maximumFractionDigits: 2
})

const USD_COMPACT_FORMATTER = new Intl.NumberFormat('en-US', {
  style: 'currency',
  currency: 'USD',
  minimumFractionDigits: 0,
  maximumFractionDigits: 0
})

const USD_PRECISE_FORMATTER = new Intl.NumberFormat('en-US', {
  style: 'currency',
  currency: 'USD',
  minimumFractionDigits: 4,
  maximumFractionDigits: 4
})

export function formatUsd(value: number): string {
  return USD_FORMATTER.format(value)
}

export function formatUsdInteger(value: number): string {
  return USD_COMPACT_FORMATTER.format(value)
}

export function formatUsdPrecise(value: number): string {
  return USD_PRECISE_FORMATTER.format(value)
}

// Formats a canonical decimal string without converting it to a JavaScript
// number, so usage charges retain every digit supplied by the billing service.
export function formatUsdExact(value?: string | null): string | null {
  const match = value?.trim().match(/^([+-]?)(\d+)(?:\.(\d+))?$/)
  if (!match) return null

  const integer = match[2].replace(/^0+(?=\d)/, '')
  const significantFraction = (match[3] ?? '').replace(/0+$/, '')
  const fraction = significantFraction.padEnd(2, '0')
  const isZero = integer === '0' && !/[1-9]/.test(significantFraction)
  const sign = match[1] === '-' && !isZero ? '-' : ''
  const groupedInteger = integer.replace(/\B(?=(\d{3})+(?!\d))/g, ',')

  return `${sign}$${groupedInteger}.${fraction}`
}

const NUMBER_FORMATTER = new Intl.NumberFormat('en-US')

export function formatNumber(value: number): string {
  return NUMBER_FORMATTER.format(value)
}

export function formatPercent(value: number, fractionDigits: number = 1): string {
  return `${value.toFixed(fractionDigits)}%`
}
