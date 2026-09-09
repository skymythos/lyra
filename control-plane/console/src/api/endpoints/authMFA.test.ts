import assert from 'node:assert/strict'
import { afterEach, beforeEach, test } from 'node:test'

import { clearAuthToken, getAccessToken, setAuthToken } from '../client'
import {
  accountUpdateLocale,
  login,
  logout,
  oauthCallback,
  register,
  verifyMFAChallenge
} from './auth'
import { activateEnterprise } from './enterprise'

class MemoryStorage {
  private readonly values = new Map<string, string>()

  getItem(key: string) {
    return this.values.get(key) ?? null
  }
  removeItem(key: string) {
    this.values.delete(key)
  }
  setItem(key: string, value: string) {
    this.values.set(key, value)
  }
}

const originalFetch = globalThis.fetch
const originalWindow = globalThis.window

function response(data: unknown) {
  return Response.json({ code: 0, data })
}

beforeEach(() => {
  const events = new EventTarget()
  Object.defineProperty(globalThis, 'window', {
    configurable: true,
    value: {
      localStorage: new MemoryStorage(),
      addEventListener: events.addEventListener.bind(events),
      removeEventListener: events.removeEventListener.bind(events),
      dispatchEvent: events.dispatchEvent.bind(events)
    }
  })
})

afterEach(() => {
  clearAuthToken()
  globalThis.fetch = originalFetch
  Object.defineProperty(globalThis, 'window', { configurable: true, value: originalWindow })
})

test('password, OAuth and enterprise challenges never persist an authenticated token', async () => {
  const challenge = {
    authentication_state: 'mfa_required',
    challenge_token: 'challenge-secret',
    expires_in: 300
  }
  const credentials: Array<RequestCredentials | undefined> = []
  const transports: Array<string | null> = []
  globalThis.fetch = async (_input, init) => {
    credentials.push(init?.credentials)
    transports.push(new Headers(init?.headers).get('X-Auth-Transport'))
    return response(challenge)
  }

  for (const authenticate of [
    () => login({ email: 'user@example.com', password: 'password123' }),
    () => oauthCallback({ provider: 'google', code: 'code', state: 'state' }),
    () =>
      activateEnterprise({
        invite_code: 'invite',
        email: 'user@example.com',
        code: '123456',
        company_name: 'Example',
        locale: 'en-US'
      })
  ]) {
    setAuthToken('stale-access', 1800)
    const result = await authenticate()
    assert.equal(result.authentication_state, 'mfa_required')
    assert.equal(getAccessToken(), null)
  }
  assert.deepEqual(credentials, ['include', 'include', 'include'])
  assert.deepEqual(transports, ['cookie', 'cookie', 'cookie'])
})

test('MFA verification persists tokens only after a successful verification response', async () => {
  let credentials: RequestCredentials | undefined
  let transport: string | null = null
  globalThis.fetch = async (_input, init) => {
    credentials = init?.credentials
    transport = new Headers(init?.headers).get('X-Auth-Transport')
    return response({
      access_token: 'verified-access',
      expires_in: 1800,
      user: {
        id: 'usr_1',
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
        has_password: true,
        mfa_enabled: true,
        mfa_recovery_codes_remaining: 8,
        oauth_bindings: []
      }
    })
  }

  assert.equal(getAccessToken(), null)
  await verifyMFAChallenge({ challenge_token: 'challenge-secret', code: '123456' })
  assert.equal(getAccessToken(), 'verified-access')
  assert.equal(credentials, 'include')
  assert.equal(transport, 'cookie')
  assert.equal(window.localStorage.getItem('apigo.auth.token'), null)
})

test('registration creates and logout revokes only the HttpOnly-cookie session', async () => {
  const requests: Array<{ url: string; init: RequestInit | undefined }> = []
  globalThis.fetch = async (input, init) => {
    const url = String(input)
    requests.push({ url, init })
    if (url.endsWith('/api/v1/auth/logout')) return response({ ok: true })
    return response({
      access_token: 'registered-access',
      expires_in: 1800,
      user: {
        id: 'usr_1',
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
        oauth_bindings: []
      }
    })
  }

  await register({
    name: 'User',
    email: 'user@example.com',
    password: 'password123',
    code: '123456',
    agree_terms: true,
    locale: 'en-US'
  })
  assert.equal(getAccessToken(), 'registered-access')
  await logout()

  assert.equal(getAccessToken(), null)
  assert.deepEqual(
    requests.map(request => request.init?.credentials),
    ['include', 'include']
  )
  assert.deepEqual(
    requests.map(request => new Headers(request.init?.headers).get('X-Auth-Transport')),
    ['cookie', 'cookie']
  )
  assert.equal(
    requests.some(request => String(request.init?.body).includes('refresh_token')),
    false
  )
})

test('explicit locale updates use the authenticated account endpoint', async () => {
  let requestBody: Record<string, unknown> | null = null
  globalThis.fetch = async (_input, init) => {
    requestBody = JSON.parse(String(init?.body)) as Record<string, unknown>
    return response({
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
      is_profile_complete: true,
      oauth_bindings: []
    })
  }

  setAuthToken('access', 1800)
  const user = await accountUpdateLocale('en-US')
  assert.deepEqual(requestBody, { locale: 'en-US' })
  assert.equal(user.locale_confirmed, true)
})
