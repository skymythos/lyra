import assert from 'node:assert/strict'
import test from 'node:test'

import { toLlmCacheHealth } from './llmHealth'
import type { LlmHealth } from '../types'

test('projects the cache returned by LLM health without a second endpoint request', () => {
  const health: LlmHealth = {
    requests: 12,
    successful_requests: 11,
    success_rate_percent: 91.67,
    points: [],
    range: '1h',
    from: '2026-09-08T00:00:00Z',
    to: '2026-09-08T01:00:00Z',
    bucket_seconds: 10,
    data_status: 'complete',
    sampled_at: '2026-09-08T01:00:01Z',
    cache: {
      data_status: 'partial',
      cached_input_tokens: 100,
      prompt_tokens: 200,
      average_hit_rate_percent: 50,
      sampled_requests: 8,
      points: []
    }
  }

  assert.deepEqual(toLlmCacheHealth(health), {
    ...health.cache,
    range: health.range,
    from: health.from,
    to: health.to,
    bucket_seconds: health.bucket_seconds,
    sampled_at: health.sampled_at
  })
})
