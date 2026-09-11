import assert from 'node:assert/strict'
import test from 'node:test'

import { normalizeAccessSession, normalizeAuthUser, normalizeAuthenticationResult } from './normalizeAuthUser'

const user = {
  id: 'user-1', name: 'Ada', email: 'ada@example.com', avatar_url: null,
  locale: 'en-US' as const, last_login_at: null, password_changed_at: null
}

test('preserves the password account response', () => {
  assert.deepEqual(normalizeAuthUser(user), user)
})

test('normalizes the authenticated access session', () => {
  const session = { access_token: 'token', expires_in: 3600, user }
  assert.deepEqual(normalizeAccessSession(session), session)
  assert.deepEqual(normalizeAuthenticationResult(session), session)
})
