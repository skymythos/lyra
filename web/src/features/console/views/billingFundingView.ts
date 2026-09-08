import type { WorkspaceType } from '../../../api/types'
import type { LegacyBillingState } from '../state/billingAdapter'
import { formatUsd, formatUsdExact } from '../../../lib/formatCurrency'

export type BillingFundingMetricKey =
  'balance' | 'cash_balance' | 'credit' | 'available' | 'month_spend'

export interface BillingFundingMetric {
  key: BillingFundingMetricKey
  value: string
  detailValue?: string
}

type BillingFundingState = Pick<
  LegacyBillingState,
  | 'monthSpendUsd'
  | 'monthSpendUsdExact'
  | 'creditLimitUsd'
  | 'creditLimitUsdExact'
  | 'creditUsedUsd'
  | 'creditUsedUsdExact'
  | 'availableUsd'
  | 'availableUsdExact'
>

function formatOptionalUsd(amount: number | null, exact?: string): string {
  return formatUsdExact(exact) ?? (amount == null ? '—' : formatUsd(amount))
}

function hasPositiveCreditLimit(amount: number | null, exact?: string): boolean {
  if (exact != null) {
    if (formatUsdExact(exact) == null) return false
    const canonical = exact.trim()
    return !canonical.startsWith('-') && /[1-9]/.test(canonical)
  }
  return amount != null && amount > 0
}

export function billingFundingMetrics(
  workspaceType: WorkspaceType,
  billing: BillingFundingState,
  balanceDisplay: string
): BillingFundingMetric[] {
  const hasCredit =
    workspaceType === 'enterprise' &&
    hasPositiveCreditLimit(billing.creditLimitUsd, billing.creditLimitUsdExact)
  const balance: BillingFundingMetric = {
    key: hasCredit ? 'cash_balance' : 'balance',
    value: balanceDisplay
  }
  const monthSpend: BillingFundingMetric = {
    key: 'month_spend',
    value: formatUsdExact(billing.monthSpendUsdExact) ?? formatUsd(billing.monthSpendUsd)
  }

  if (!hasCredit) return [balance, monthSpend]

  return [
    balance,
    {
      key: 'credit',
      value: formatOptionalUsd(billing.creditLimitUsd, billing.creditLimitUsdExact),
      detailValue: formatOptionalUsd(billing.creditUsedUsd, billing.creditUsedUsdExact)
    },
    {
      key: 'available',
      value: formatOptionalUsd(billing.availableUsd, billing.availableUsdExact)
    },
    monthSpend
  ]
}
