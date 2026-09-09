import assert from 'node:assert/strict'
import test from 'node:test'

import {
  changeRoutingAPIKeyScope,
  filterRoutingAPIKeys,
  routingAssignmentPayload,
  toggleRoutingAPIKey
} from './routingPolicyAssignment'

test('API key search matches name, prefix, and owner', () => {
  const keys = [
    { id: 'a', name: 'console-chat', requestPrefix: 'sk-apg-abcd', ownerName: 'Alice' },
    { id: 'b', name: 'batch', requestPrefix: 'sk-apg-efgh', ownerName: 'Bob' }
  ]

  assert.deepEqual(
    filterRoutingAPIKeys(keys, 'console').map(key => key.id),
    ['a']
  )
  assert.deepEqual(
    filterRoutingAPIKeys(keys, 'EFGH').map(key => key.id),
    ['b']
  )
  assert.deepEqual(
    filterRoutingAPIKeys(keys, 'alice').map(key => key.id),
    ['a']
  )
})

test('all scope is dynamic and never serializes the current key snapshot', () => {
  const state = changeRoutingAPIKeyScope(
    { scope: 'selected', selectedApiKeyIds: ['key_a', 'key_b'] },
    'all'
  )

  assert.deepEqual(state, { scope: 'all', selectedApiKeyIds: [] })
  assert.deepEqual(routingAssignmentPayload(state, 250), {
    api_key_scope: 'all',
    api_key_ids: [],
    priority: 250
  })
})

test('selected scope supports stable multi-select without duplicates', () => {
  let state = changeRoutingAPIKeyScope({ scope: 'all', selectedApiKeyIds: [] }, 'selected')
  state = toggleRoutingAPIKey(state, 'key_b')
  state = toggleRoutingAPIKey(state, 'key_a')
  state = toggleRoutingAPIKey(state, 'key_b')
  state = toggleRoutingAPIKey(state, 'key_b')

  assert.deepEqual(state, { scope: 'selected', selectedApiKeyIds: ['key_a', 'key_b'] })
  assert.deepEqual(routingAssignmentPayload(state, 100), {
    api_key_scope: 'selected',
    api_key_ids: ['key_a', 'key_b'],
    priority: 100
  })
})
