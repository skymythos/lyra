import assert from 'node:assert/strict'
import test from 'node:test'

import type { AuthUser } from '@/api/types'

import { accountHasPassword, canUnlinkProvider, providerBinding } from './loginMethods'

function user(overrides: Partial<AuthUser> = {}): AuthUser {
  return {
    id: 'u_1',
    name: 'User',
    email: 'user@example.com',
    avatar_url: null,
    locale: 'zh-CN',
    timezone: 'Asia/Shanghai',
    last_login_at: null,
    password_changed_at: null,
    default_workspace_id: 'ws_1',
    account_contact: '',
    billing_contact: '',
    is_profile_complete: true,
    oauth_bindings: [],
    ...overrides
  }
}

test('missing has_password is treated as configured during rolling deployment', () => {
  assert.equal(accountHasPassword(user()), true)
  assert.equal(accountHasPassword(user({ has_password: false })), false)
})

test('last OAuth-only login method cannot be unlinked', () => {
  const google = {
    provider: 'google' as const,
    provider_email: 'user@gmail.com',
    provider_email_verified: true,
    bound_at: '2026-07-23T00:00:00Z'
  }
  const oauthOnly = user({ has_password: false, oauth_bindings: [google] })
  assert.equal(canUnlinkProvider(oauthOnly, 'google'), false)

  const withPassword = user({ has_password: true, oauth_bindings: [google] })
  assert.equal(canUnlinkProvider(withPassword, 'google'), true)
})

test('provider binding exposes the read-only provider email snapshot', () => {
  const github = {
    provider: 'github' as const,
    provider_email: 'octo@example.com',
    provider_email_verified: true,
    bound_at: '2026-07-23T00:00:00Z'
  }
  assert.equal(
    providerBinding(user({ oauth_bindings: [github] }), 'github')?.provider_email,
    'octo@example.com'
  )
})
