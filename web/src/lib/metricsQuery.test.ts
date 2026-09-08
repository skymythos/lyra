import assert from 'node:assert/strict'
import test from 'node:test'
import { ApiError } from '../api/errors'
import { isMetricsNotConfigured, shouldRetryMetrics } from './metricsQuery'

test('unconfigured metrics stop retries without treating network faults as configuration errors', () => {
  const missing = new ApiError(50201, 'unavailable', { reason: 'metrics_not_configured' })
  assert.equal(isMetricsNotConfigured(missing), true)
  assert.equal(shouldRetryMetrics(0, missing), false)
  assert.equal(isMetricsNotConfigured(new Error('network failure')), false)
})

test('transient metrics faults have a bounded retry budget and auth errors never retry', () => {
  const fault = new ApiError(50201, 'upstream timeout')
  assert.deepEqual(
    [0, 1, 2, 10].map(count => shouldRetryMetrics(count, fault)),
    [true, true, false, false]
  )
  for (const code of [40001, 40002, 40003, 40301, 40302])
    assert.equal(shouldRetryMetrics(0, new ApiError(code, 'denied')), false)
})
