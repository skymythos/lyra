import assert from 'node:assert/strict'
import test from 'node:test'

import {
  appendSearchBeforeHash,
  legacySecurityRedirect,
  oauthLinkCompletionPath,
  PROFILE_ACCOUNT_LINKING_PATH,
  PROFILE_PATH,
  PROFILE_SECURITY_PATH
} from './profileSecurityRoute'

test('profile security has one canonical anchored path', () => {
  assert.equal(PROFILE_PATH, '/workspace/profile')
  assert.equal(PROFILE_SECURITY_PATH, '/workspace/profile#security')
  assert.equal(PROFILE_ACCOUNT_LINKING_PATH, '/workspace/profile#account-linking')
})

test('legacy security route preserves OAuth completion query parameters', () => {
  assert.equal(
    legacySecurityRedirect('?oauth=linked&provider=google'),
    '/workspace/profile?oauth=linked&provider=google#security'
  )
})

test('OAuth completion query is inserted before the account linking hash', () => {
  const query = new URLSearchParams({ oauth: 'linked', provider: 'github' })
  assert.equal(
    oauthLinkCompletionPath(PROFILE_PATH, query),
    '/workspace/profile?oauth=linked&provider=github#account-linking'
  )
})

test('other OAuth link destinations keep their original path', () => {
  const query = new URLSearchParams({ oauth: 'linked', provider: 'google' })
  assert.equal(
    oauthLinkCompletionPath('/workspace/company', query),
    '/workspace/company?oauth=linked&provider=google'
  )
  assert.equal(
    appendSearchBeforeHash(PROFILE_SECURITY_PATH, query),
    '/workspace/profile?oauth=linked&provider=google#security'
  )
})
