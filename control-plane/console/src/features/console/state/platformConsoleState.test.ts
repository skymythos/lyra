import assert from 'node:assert/strict'
import test from 'node:test'

import { consoleSessionState, toLegacyLog } from './platformConsoleState'

test('console queries become ready for an authenticated user with loaded platform settings', () => {
  assert.deepEqual(
    consoleSessionState({ userId: 'user-admin', settingsReady: true, loading: false }),
    { ready: true, sessionKey: 'user-admin' }
  )
})

test('console queries stay disabled until both identity and platform settings are ready', () => {
  assert.deepEqual(consoleSessionState({ userId: null, settingsReady: true, loading: false }), {
    ready: false,
    sessionKey: null
  })
  assert.deepEqual(
    consoleSessionState({ userId: 'user-admin', settingsReady: false, loading: false }),
    { ready: false, sessionKey: null }
  )
  assert.deepEqual(
    consoleSessionState({ userId: 'user-admin', settingsReady: true, loading: true }),
    { ready: false, sessionKey: null }
  )
})

test('console cache boundary follows the authenticated user identity', () => {
  const first = consoleSessionState({ userId: 'user-a', settingsReady: true, loading: false })
  const second = consoleSessionState({ userId: 'user-b', settingsReady: true, loading: false })

  assert.equal(first.ready, true)
  assert.equal(second.ready, true)
  assert.notEqual(first.sessionKey, second.sessionKey)
})

test('request logs project the API user name field into the member column', () => {
  const projected = toLegacyLog({
    id: 'request-1',
    time: '2026-09-12T00:00:00Z',
    user_name: 'Ada',
    user_id: 'user-a',
    api_key_name: 'default',
    api_key_id: 'key-a',
    model: 'model-a',
    response_model: null,
    client_ip: null,
    is_stream: false,
    request_path: '/v1/messages',
    route_trace: null,
    first_token_ms: 10,
    duration_ms: 20,
    original_cost_usd: 0.001,
    cost_usd: 0.0031,
    ok: true,
    error_code: null,
    is_fallback: false,
    tokens: { input: 1, output: 1, cached: 0, reasoning: 0 }
  })

  assert.equal(projected.memberName, 'Ada')
})
