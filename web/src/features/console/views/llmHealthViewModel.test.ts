import assert from 'node:assert/strict'
import test from 'node:test'

import {
  completeCacheTrendPoints,
  completeLlmHealthTrendPoints,
  displayRate,
} from './llmHealthViewModel'
import { formatTrendAxisTimestamp, formatTrendTimestamp } from '../../../lib/trendPresentation'

test('LLM health trends fill every missing bucket with zero through the exact range endpoint', () => {
  assert.deepEqual(
    completeLlmHealthTrendPoints({
      from: '2026-07-26T00:00:00Z',
      to: '2026-07-26T03:00:00Z',
      bucket_seconds: 3600,
      points: [
        {
          ts: '2026-07-26T01:00:00Z',
          requests: 10,
          successful_requests: 8,
          success_rate_percent: 80
        }
      ]
    }),
    [
      {
        ts: '2026-07-26T00:00:00.000Z',
        requests: 0,
        successful_requests: 0,
        success_rate_percent: 0
      },
      {
        ts: '2026-07-26T01:00:00Z',
        requests: 10,
        successful_requests: 8,
        success_rate_percent: 80
      },
      {
        ts: '2026-07-26T02:00:00.000Z',
        requests: 0,
        successful_requests: 0,
        success_rate_percent: 0
      },
      {
        ts: '2026-07-26T03:00:00.000Z',
        requests: 0,
        successful_requests: 0,
        success_rate_percent: 0
      }
    ]
  )
})

test('LLM health trends preserve 10-second and 10-minute response buckets', () => {
  const tenSecondPoints = completeLlmHealthTrendPoints({
    from: '2026-07-29T01:00:00Z',
    to: '2026-07-29T02:00:00Z',
    bucket_seconds: 10,
    points: []
  })
  const tenMinutePoints = completeLlmHealthTrendPoints({
    from: '2026-07-28T02:00:00Z',
    to: '2026-07-29T02:00:00Z',
    bucket_seconds: 600,
    points: []
  })

  assert.equal(tenSecondPoints.length, 361)
  assert.equal(Date.parse(tenSecondPoints[1].ts) - Date.parse(tenSecondPoints[0].ts), 10_000)
  assert.equal(tenMinutePoints.length, 145)
  assert.equal(Date.parse(tenMinutePoints[1].ts) - Date.parse(tenMinutePoints[0].ts), 600_000)
})

test('cache trends fill sparse buckets and retain a non-aligned exact endpoint', () => {
  assert.deepEqual(
    completeCacheTrendPoints({
      from: '2026-07-26T00:00:00Z',
      to: '2026-07-26T01:10:00Z',
      bucket_seconds: 3600,
      points: [{
        ts: '2026-07-26T01:00:00Z', cached_input_tokens: 20, prompt_tokens: 100,
        average_hit_rate_percent: 45, sampled_requests: 2
      }]
    }),
    [
      {
        ts: '2026-07-26T00:00:00.000Z',
        cached_input_tokens: 0,
        prompt_tokens: 0,
        average_hit_rate_percent: null,
        sampled_requests: 0
      },
      {
        ts: '2026-07-26T01:00:00Z',
        cached_input_tokens: 20,
        prompt_tokens: 100,
        average_hit_rate_percent: 45,
        sampled_requests: 2
      },
      {
        ts: '2026-07-26T01:10:00.000Z',
        cached_input_tokens: 0,
        prompt_tokens: 0,
        average_hit_rate_percent: null,
        sampled_requests: 0
      }
    ]
  )
})

test('LLM health empty rates are not presented as real zero percent', () => {
  assert.equal(displayRate(0, 0), '—')
  assert.equal(displayRate(10, 92.345), '92.3%')
})

test('LLM health timestamps are converted from UTC to the client IANA timezone', () => {
  const instant = '2026-07-22T12:00:00Z'
  assert.equal(formatTrendTimestamp(instant, 'en', 'Asia/Shanghai'), 'Jul 22, 08:00 PM')
  assert.equal(formatTrendTimestamp(instant, 'en', 'America/New_York'), 'Jul 22, 08:00 AM')
  assert.equal(formatTrendAxisTimestamp(instant, 'en', 'Asia/Shanghai'), '07/22, 20:00')
})
