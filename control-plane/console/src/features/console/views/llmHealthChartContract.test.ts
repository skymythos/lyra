import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'

const source = readFileSync(new URL('./LlmHealthView.tsx', import.meta.url), 'utf8')

test('API Health consumes unified observability without a workspace selector', () => {
  assert.match(source, /'usage\/observability'/)
  assert.match(source, /observability\(\{/)
  assert.match(source, /api_key_id: apiKeyId \|\| undefined/)
  assert.match(source, /provider_id: providerId\.trim\(\) \|\| undefined/)
  assert.match(source, /model: model\.trim\(\) \|\| undefined/)
  assert.doesNotMatch(source, /workspace_id/)
})

test('API Health leaves unavailable metrics explicit and stops polling', () => {
  assert.match(source, /监控尚未接入，暂时没有模拟数据可替代/)
  assert.match(source, /retry: shouldRetryMetrics/)
  assert.match(source, /isMetricsNotConfigured\(state\.state\.error\) \? false/)
})

test('API Health is observation-only', () => {
  assert.match(source, /Token 总量/)
  assert.match(source, /RPM/)
  assert.match(source, /TPM/)
  assert.match(source, /Concurrency/)
  assert.match(source, /P99/)
  assert.doesNotMatch(source, /limit_usd|rate limit|限流配置/)
})
