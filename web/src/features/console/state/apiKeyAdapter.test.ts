import assert from 'node:assert/strict'
import test from 'node:test'

import type { ApiKey } from '@/api/types'

import { toLegacyKey } from './apiKeyAdapter'

test('API Key adapter preserves supported spending limits', () => {
  const key: ApiKey = {
    id: 'key_1',
    workspace_id: 'ws_1',
    name: 'runtime',
    billing_type: 'credit_balance',
    day_spend_usd: 0,
    d7_spend_usd: 0,
    d30_spend_usd: 0,
    day_limit_usd: 10,
    d7_limit_usd: 70,
    d30_limit_usd: 300,
    status: 'active',
    request_prefix: 'sk-apg-test',
    created_at: '2026-07-25T00:00:00Z',
    auto_created: false
  }

  const adapted = toLegacyKey(key)
  assert.equal(adapted.dayLimitUsd, 10)
  assert.equal(adapted.d7LimitUsd, 70)
  assert.equal(adapted.d30LimitUsd, 300)
})
