import assert from 'node:assert/strict'
import test from 'node:test'

import { resolveWorkspaceBalance } from './workspaceBalance'

test('Overview 余额使用 Billing 实时快照及其精确金额', () => {
  const balance = resolveWorkspaceBalance(true, {
    workspaceBalanceUsd: 10,
    billingBalanceUsd: 12.3456,
    billingBalanceUsdExact: '12.345600'
  })

  assert.deepEqual(balance, {
    amountUsd: 12.3456,
    display: '$12.3456'
  })
})

test('无账单权限时不泄露 Workspace 余额', () => {
  const balance = resolveWorkspaceBalance(false, {
    workspaceBalanceUsd: 10,
    billingBalanceUsd: 12.3456,
    billingBalanceUsdExact: '12.345600'
  })

  assert.deepEqual(balance, {
    amountUsd: 0,
    display: '$0.00'
  })
})
