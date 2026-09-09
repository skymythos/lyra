import assert from 'node:assert/strict'
import test from 'node:test'

import { toLegacyBilling } from './billingAdapter'

test('billing adapter preserves an unknown estimated-days value', () => {
  const billing = toLegacyBilling(
    {
      workspace_id: 'ws_test',
      balance_usd: 200,
      month_spend_usd: 12,
      balance_alert_usd: 100,
      estimated_days_left: null,
      currency: 'USD'
    },
    null,
    null
  )

  assert.equal(billing.estimatedDaysLeft, null)
})

test('billing adapter preserves a real zero-day estimate', () => {
  const billing = toLegacyBilling(
    {
      workspace_id: 'ws_test',
      balance_usd: 2,
      month_spend_usd: 12,
      balance_alert_usd: 100,
      estimated_days_left: 0,
      currency: 'USD'
    },
    null,
    null
  )

  assert.equal(billing.estimatedDaysLeft, 0)
})

test('billing adapter preserves Platform effective alert cadence and default source', () => {
  const billing = toLegacyBilling(
    {
      workspace_id: 'ws_test',
      balance_usd: 2,
      month_spend_usd: 12,
      balance_alert_usd: 100,
      balance_alert_notification_interval_hours: 24,
      balance_alert_notification_max_count: 3,
      balance_alert_notification_interval_uses_platform_default: true,
      balance_alert_notification_max_count_uses_platform_default: true,
      estimated_days_left: 0,
      currency: 'USD'
    },
    null,
    null
  )

  assert.equal(billing.balanceAlertNotificationIntervalHours, 24)
  assert.equal(billing.balanceAlertNotificationMaxCount, 3)
  assert.equal(billing.balanceAlertNotificationIntervalUsesPlatformDefault, true)
  assert.equal(billing.balanceAlertNotificationMaxCountUsesPlatformDefault, true)
})

test('billing adapter preserves Platform authoritative enterprise credit projections', () => {
  const billing = toLegacyBilling(
    {
      workspace_id: 'ws_enterprise',
      balance_usd: -12.125,
      balance_usd_exact: '-12.125',
      month_spend_usd: 24,
      credit_limit_usd: 100.25,
      credit_limit_usd_exact: '100.25',
      credit_used_usd: 12.125,
      credit_used_usd_exact: '12.125',
      available_usd: 88.125,
      available_usd_exact: '88.125',
      balance_alert_usd: 10,
      estimated_days_left: 20,
      currency: 'USD'
    },
    null,
    null
  )

  assert.deepEqual(
    {
      creditLimitUsd: billing.creditLimitUsd,
      creditLimitUsdExact: billing.creditLimitUsdExact,
      creditUsedUsd: billing.creditUsedUsd,
      creditUsedUsdExact: billing.creditUsedUsdExact,
      availableUsd: billing.availableUsd,
      availableUsdExact: billing.availableUsdExact
    },
    {
      creditLimitUsd: 100.25,
      creditLimitUsdExact: '100.25',
      creditUsedUsd: 12.125,
      creditUsedUsdExact: '12.125',
      availableUsd: 88.125,
      availableUsdExact: '88.125'
    }
  )
})
