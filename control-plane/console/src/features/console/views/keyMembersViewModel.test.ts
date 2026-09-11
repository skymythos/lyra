import assert from 'node:assert/strict'
import test from 'node:test'

import {
  editorValuesToLimitPayload,
  fixedKeyPolicy,
  limitsToEditorValues
} from './keyMembersViewModel'

test('unmodified member limits retain their server values', () => {
  const values = limitsToEditorValues({
    limits_anchor: '2026-09-11T00:00:00Z',
    periods: [
      {
        period_days: 1,
        limit_usd: '12.50',
        spent_usd: '0',
        reserved_usd: '0',
        remaining_usd: '12.50',
        period_started_at: null,
        resets_at: null
      },
      {
        period_days: 7,
        limit_usd: '50',
        spent_usd: '0',
        reserved_usd: '0',
        remaining_usd: '50',
        period_started_at: null,
        resets_at: null
      },
      {
        period_days: 30,
        limit_usd: '100',
        spent_usd: '0',
        reserved_usd: '0',
        remaining_usd: '100',
        period_started_at: null,
        resets_at: null
      }
    ]
  })
  assert.deepEqual(editorValuesToLimitPayload(values), {
    day_limit_usd: '12.50',
    d7_limit_usd: '50',
    d30_limit_usd: '100'
  })
})

test('only an intentional blank turns a member limit into unlimited', () => {
  assert.deepEqual(editorValuesToLimitPayload({ day: '', week: '50', month: '100' }), {
    day_limit_usd: null,
    d7_limit_usd: '50',
    d30_limit_usd: '100'
  })
})

test('fixed key policy never exposes lifecycle writes and reveal is owner-only', () => {
  assert.deepEqual(fixedKeyPolicy(false, true), {
    canReveal: false,
    canEditLimits: true,
    canSetStatus: true,
    canCreate: false,
    canDelete: false,
    canRotate: false
  })
  assert.deepEqual(fixedKeyPolicy(true, false), {
    canReveal: true,
    canEditLimits: false,
    canSetStatus: false,
    canCreate: false,
    canDelete: false,
    canRotate: false
  })
})
