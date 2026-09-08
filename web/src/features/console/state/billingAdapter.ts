import type { BillingBalance, PaymentMethod, Subscription } from '@/api/types'

export interface LegacyBillingState {
  balanceUsd: number
  balanceUsdExact?: string
  monthSpendUsd: number
  monthSpendUsdExact?: string
  creditLimitUsd: number | null
  creditLimitUsdExact?: string
  creditUsedUsd: number | null
  creditUsedUsdExact?: string
  availableUsd: number | null
  availableUsdExact?: string
  balanceAlertUsd: number
  balanceAlertNotificationIntervalHours: number | null
  balanceAlertNotificationMaxCount: number | null
  balanceAlertNotificationIntervalUsesPlatformDefault: boolean
  balanceAlertNotificationMaxCountUsesPlatformDefault: boolean
  estimatedDaysLeft: number | null
  defaultCardLast4: string
  billingEmail: string
  taxId: string
}

export function toLegacyBilling(
  billing: BillingBalance,
  subscription: Subscription | null,
  paymentMethod: PaymentMethod | null
): LegacyBillingState {
  void subscription
  return {
    balanceUsd: billing.balance_usd,
    balanceUsdExact: billing.balance_usd_exact,
    monthSpendUsd: billing.month_spend_usd,
    monthSpendUsdExact: billing.month_spend_usd_exact,
    creditLimitUsd: billing.credit_limit_usd ?? null,
    creditLimitUsdExact: billing.credit_limit_usd_exact,
    creditUsedUsd: billing.credit_used_usd ?? null,
    creditUsedUsdExact: billing.credit_used_usd_exact,
    availableUsd: billing.available_usd ?? null,
    availableUsdExact: billing.available_usd_exact,
    balanceAlertUsd: billing.balance_alert_usd,
    balanceAlertNotificationIntervalHours:
      billing.balance_alert_notification_interval_hours ?? null,
    balanceAlertNotificationMaxCount: billing.balance_alert_notification_max_count ?? null,
    balanceAlertNotificationIntervalUsesPlatformDefault:
      billing.balance_alert_notification_interval_uses_platform_default ?? false,
    balanceAlertNotificationMaxCountUsesPlatformDefault:
      billing.balance_alert_notification_max_count_uses_platform_default ?? false,
    estimatedDaysLeft: billing.estimated_days_left,
    defaultCardLast4: paymentMethod?.default_card?.last4 ?? '',
    billingEmail: paymentMethod?.billing_email ?? '',
    taxId: paymentMethod?.tax_id ?? ''
  }
}
