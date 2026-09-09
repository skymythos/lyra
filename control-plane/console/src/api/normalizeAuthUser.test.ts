import assert from 'node:assert/strict'
import test from 'node:test'

import { normalizeAuthenticationResult, normalizeAuthUser } from './normalizeAuthUser'

test('normalizes a missing OAuth bindings list from an older Platform response', () => {
  const user = normalizeAuthUser({
    id: 'usr_1',
    name: 'User',
    email: 'user@example.com',
    avatar_url: null,
    locale: 'en-US',
    timezone: 'UTC',
    last_login_at: null,
    password_changed_at: null,
    default_workspace_id: 'ws_1',
    account_contact: '',
    billing_contact: '',
    is_profile_complete: true,
    has_password: true
  })

  assert.deepEqual(user.oauth_bindings, [])
  assert.equal(user.locale_confirmed, false)
  assert.equal(user.mfa_enabled, false)
  assert.equal(user.mfa_recovery_codes_remaining, 0)
})

test('preserves an explicitly confirmed locale', () => {
  const user = normalizeAuthUser({
    id: 'usr_1',
    name: 'User',
    email: 'user@example.com',
    avatar_url: null,
    locale: 'en-US',
    locale_confirmed: true,
    last_login_at: null,
    password_changed_at: null,
    default_workspace_id: 'ws_1',
    account_contact: '',
    billing_contact: '',
    is_profile_complete: true
  })
  assert.equal(user.locale_confirmed, true)
})

test('normalizes an MFA challenge without treating it as a token pair', () => {
  assert.deepEqual(
    normalizeAuthenticationResult({
      authentication_state: 'mfa_required',
      challenge_token: 'mfa_challenge',
      expires_in: 300
    }),
    {
      authentication_state: 'mfa_required',
      challenge_token: 'mfa_challenge',
      expires_in: 300
    }
  )
})

test('keeps rolling-compatible authenticated responses and MFA account state', () => {
  const result = normalizeAuthenticationResult({
    access_token: 'access',
    expires_in: 1800,
    user: {
      id: 'usr_1',
      name: 'User',
      email: 'user@example.com',
      avatar_url: null,
      locale: 'en-US',
      timezone: 'UTC',
      last_login_at: null,
      password_changed_at: null,
      default_workspace_id: 'ws_1',
      account_contact: '',
      billing_contact: '',
      is_profile_complete: true,
      has_password: true,
      mfa_enabled: true,
      mfa_recovery_codes_remaining: 7
    }
  })

  assert.equal(result.authentication_state, 'authenticated')
  if (result.authentication_state !== 'authenticated') return
  assert.equal(result.user.mfa_enabled, true)
  assert.equal(result.user.mfa_recovery_codes_remaining, 7)
})
