import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'

const here = new URL('.', import.meta.url)
const read = (name: string) => readFileSync(new URL(name, here), 'utf8')

test('workspace and API key adapters omit removed runtime quota contracts', () => {
  const source = [read('workspace.ts'), read('apikey.ts'), read('usage.ts'), read('../types.ts')].join('\n')
  for (const forbidden of [
    'workspace/rate_limits/get',
    'quota/runtime',
    'capacity_alert',
    'usage/quota_trend',
    'rpm_limit',
    'tpm_limit',
    'concurrency_limit'
  ]) {
    assert.equal(source.includes(forbidden), false, `must not expose ${forbidden}`)
  }
  assert.match(read('usage.ts'), /usage\/guards/)
  assert.match(read('apikey.ts'), /day_limit_usd/)
  assert.match(read('apikey.ts'), /d7_limit_usd/)
  assert.match(read('apikey.ts'), /d30_limit_usd/)
})

test('LLM health uses the one supported endpoint and its embedded cache field', () => {
  const source = read('llmHealth.ts')
  assert.match(source, /\/api\/v1\/usage\/llm_health/)
  assert.match(source, /health\.cache/)
  assert.doesNotMatch(source, /usage\/llm_cache/)
})
