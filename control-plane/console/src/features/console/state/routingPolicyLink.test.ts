import assert from 'node:assert/strict'
import test from 'node:test'

import {
  routingPolicyHref,
  routingPolicyIdFromSearch
} from './routingPolicyLink'

test('路由策略链接编码完整策略 ID', () => {
  assert.equal(
    routingPolicyHref('route_399dszk9hc/production'),
    '/workspace/routing?policy_id=route_399dszk9hc%2Fproduction'
  )
})

test('Routing 页面只接受非空策略 ID', () => {
  assert.equal(routingPolicyIdFromSearch('?policy_id=route_399dszk9hc'), 'route_399dszk9hc')
  assert.equal(routingPolicyIdFromSearch('?policy_id=%20%20'), null)
  assert.equal(routingPolicyIdFromSearch(''), null)
})
