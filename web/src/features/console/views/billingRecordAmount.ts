import { formatUsd } from '../../../lib/formatCurrency'

// Platform daily-settlement amounts use numeric(38,18), so 18 fractional
// digits are enough to keep every supported non-zero sub-cent value visible.
const SUBCENT_USD_FORMATTER = new Intl.NumberFormat('en-US', {
  style: 'currency',
  currency: 'USD',
  minimumFractionDigits: 2,
  maximumFractionDigits: 18
})

export function formatBillingRecordUsd(value: number): string {
  if (value === 0) return formatUsd(0)
  if (Math.abs(value) >= 0.01) return formatUsd(value)
  return SUBCENT_USD_FORMATTER.format(value)
}
