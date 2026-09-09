import assert from 'node:assert/strict'
import test from 'node:test'

import { toAPIKeyDefaultLimitTemplateInput } from './apiKeyDefaultLimitTemplate'

test('default template only sends supported spending limits', () => {
  assert.deepEqual(
    toAPIKeyDefaultLimitTemplateInput({
      dayLimitUsd: 10,
      d30LimitUsd: 300
    }),
    {
      day_limit_usd: 10,
      d7_limit_usd: null,
      d30_limit_usd: 300
    }
  )
})
