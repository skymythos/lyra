import assert from 'node:assert/strict'
import test from 'node:test'
import { QueryClient } from '@tanstack/react-query'
import type {
  LlmRequestLog,
  LlmRequestLogDetail,
  LyraAttempt,
  LyraExecutionSummary,
  LyraRequestContent
} from '@/api/types'
import { totalTokenCount } from '@/lib/llmRequestLogFormatting'
import {
  candidateSource,
  contentCandidates,
  contentDeadline,
  lyraRequestSections
} from './lyraContentPresentation'
import { scheduleLogContentExpiry, withoutExpiredLyraContent } from './useLogDetail'
import {
  attemptRole,
  attemptTimeline,
  canInspectCompositionTimeline,
  compositionGraph,
  executionDuration,
  executionMode,
  executionStatus,
  executionTime,
  tokenShare
} from './lyraExecutionPresentation'

const zh = (chinese: string, _english: string) => chinese
const en = (_chinese: string, english: string) => english

test('child token totals include cache reads, writes and reasoning once', () => {
  const tokens = { input: 23, output: 5, cached: 7, reasoning: 10 }
  assert.equal(totalTokenCount({ ...tokens, cache_write: 8 }), 53)
  assert.equal(totalTokenCount({ ...tokens, cache_write_5m: 2, cache_write_1h: 3 }), 50)
})

function call(start: number, end: number, role: 'panel' | 'synthesizer' = 'panel') {
  return {
    lyra_attempt: {
      role,
      status: 'succeeded' as const,
      started_at: new Date(start).toISOString(),
      ended_at: new Date(end).toISOString()
    }
  }
}

const graphExecution: LyraExecutionSummary = {
  execution_id: 'execution-1',
  attempt_count: 2,
  model: 'lyra/team',
  mode: 'composition_v1',
  status: 'completed',
  started_at: '2026-12-22T23:04:05Z',
  finished_at: '2026-12-22T23:04:07Z',
  input_tokens: 0,
  output_tokens: 0,
  total_tokens: 0,
  cost_usd: '0'
}

function graphCall(
  id: string,
  role: LyraAttempt['role'],
  status: LyraAttempt['status'] = 'succeeded',
  startedAt = '2026-12-22T23:04:05Z',
  endedAt = '2026-12-22T23:04:06Z'
): LlmRequestLog {
  return {
    id,
    time: startedAt,
    user_name: 'user',
    user_id: 'user-1',
    api_key_name: 'key',
    api_key_id: 'key-1',
    model: 'same-model',
    response_model: null,
    client_ip: null,
    is_stream: false,
    request_path: null,
    route_trace: null,
    first_token_ms: 0,
    duration_ms: 0,
    original_cost_usd: null,
    cost_usd: 0,
    ok: status === 'succeeded',
    error_code: null,
    is_fallback: false,
    tokens: { input: 0, output: 0, cached: 0, reasoning: 0 },
    lyra_execution_id: 'execution-1',
    lyra_attempt: { role, status, started_at: startedAt, ended_at: endedAt }
  }
}

function graphFor(calls: LlmRequestLog[], execution: Partial<LyraExecutionSummary> = {}) {
  return compositionGraph(
    { ...graphExecution, attempt_count: calls.length, ...execution },
    calls,
    calls.length
  )
}

test('a sub-millisecond overlap still means the candidates ran in parallel', () => {
  const first = graphCall(
    'one',
    'panel',
    'succeeded',
    '2026-12-22T23:04:05.0001Z',
    '2026-12-22T23:04:05.1009Z'
  )
  const second = graphCall(
    'two',
    'panel',
    'succeeded',
    '2026-12-22T23:04:05.1002Z',
    '2026-12-22T23:04:05.200Z'
  )
  assert.deepEqual(
    attemptTimeline([second, first], 2)?.map(i => i.parallel),
    [true, true]
  )
})

test('composition graph preserves same-model candidate calls, outcomes and input order', () => {
  const first = graphCall('first', 'panel')
  const failed = graphCall('failed', 'panel', 'failed')
  const cancelled = graphCall('cancelled', 'panel', 'cancelled')
  const last = graphCall('last', 'panel')
  const synthesis = graphCall(
    'synthesis',
    'synthesizer',
    'succeeded',
    '2026-12-22T23:04:06Z',
    '2026-12-22T23:04:07Z'
  )
  const calls = [first, synthesis, failed, cancelled, last]
  const graph = graphFor(calls, { mode: 'COMPOSITION_V1', status: 'degraded' })
  assert.ok(graph)
  assert.deepEqual(graph.candidates, [first, failed, cancelled, last])
  assert.strictEqual(graph.candidates[0], first)
  assert.strictEqual(graph.candidates[1], failed)
  assert.strictEqual(graph.synthesis, synthesis)
  assert.ok(graphFor([first, synthesis], { mode: 'composition' }))
})

test('composition graph requires complete pagination and an eligible mode', () => {
  const candidate = graphCall('candidate', 'panel')
  const synthesis = graphCall('synthesis', 'synthesizer', 'succeeded', '2026-12-22T23:04:06Z')
  const calls = [candidate, synthesis]
  assert.equal(compositionGraph(graphExecution, calls, 3), null)
  assert.equal(compositionGraph({ ...graphExecution, attempt_count: 3 }, calls, 2), null)
  assert.equal(compositionGraph({ ...graphExecution, attempt_count: undefined }, calls, 2), null)
  assert.equal(graphFor(calls, { mode: 'auto_v1' }), null)
  assert.equal(graphFor(calls, { mode: 'future_mode' }), null)
  assert.equal(graphFor([]), null)
})

test('composition graph requires each call to have a unique key and request identity within the execution', () => {
  const candidate = graphCall('candidate', 'panel')
  const synthesis = graphCall('synthesis', 'synthesizer', 'succeeded', '2026-12-22T23:04:06Z')
  assert.equal(graphFor([candidate, { ...synthesis, id: candidate.id }]), null)
  assert.ok(graphFor([candidate, { ...synthesis, id: candidate.id, api_key_id: 'key-2' }]))
  assert.ok(
    graphFor([
      { ...candidate, id: 'b|c', api_key_id: 'a' },
      { ...synthesis, id: 'c', api_key_id: 'a|b' }
    ])
  )
  assert.equal(graphFor([{ ...candidate, lyra_execution_id: 'other' }, synthesis]), null)
  assert.equal(graphFor([{ ...candidate, lyra_execution_id: undefined }, synthesis]), null)
  assert.equal(graphFor([{ ...candidate, api_key_id: ' ' }, synthesis]), null)
  assert.equal(graphFor([{ ...candidate, id: '' }, synthesis]), null)
  assert.equal(graphFor([candidate, synthesis], { execution_id: '' }), null)
})

test('the timeline exposes successful synthesis without candidates and panels after a failed synthesis', () => {
  const synthesis = graphCall('only', 'synthesizer')
  const single = { ...graphExecution, attempt_count: 1 }
  assert.equal(graphFor([synthesis]), null)
  assert.ok(canInspectCompositionTimeline(single, [synthesis]))
  const failed = graphCall('failed', 'synthesizer', 'failed')
  assert.ok(
    canInspectCompositionTimeline({ ...graphExecution, status: 'failed' }, [
      graphCall('candidate', 'panel'),
      failed
    ])
  )
  assert.equal(canInspectCompositionTimeline(single, [failed]), false)
  assert.equal(canInspectCompositionTimeline(graphExecution, [synthesis]), false)
  assert.equal(canInspectCompositionTimeline({ ...single, mode: 'auto' }, [synthesis]), false)
  assert.equal(
    canInspectCompositionTimeline(single, [{ ...synthesis, lyra_execution_id: 'other' }]),
    false
  )
})

test('composition graph requires a successful synthesis and at least one successful terminal candidate', () => {
  const candidate = graphCall('candidate', 'panel')
  const synthesis = graphCall('synthesis', 'synthesizer', 'succeeded', '2026-12-22T23:04:06Z')
  assert.equal(graphFor([candidate]), null)
  assert.equal(graphFor([synthesis]), null)
  assert.equal(graphFor([candidate, synthesis, { ...synthesis, id: 'synthesis-2' }]), null)
  assert.equal(graphFor([candidate, graphCall('analyst', 'analyst'), synthesis]), null)
  assert.equal(graphFor([graphCall('failed', 'panel', 'failed'), synthesis]), null)
  assert.equal(graphFor([graphCall('running', 'panel', 'running'), synthesis]), null)
  assert.equal(graphFor([candidate, graphCall('failed', 'synthesizer', 'failed')]), null)
  assert.equal(graphFor([candidate, graphCall('cancelled', 'synthesizer', 'cancelled')]), null)
  assert.equal(graphFor([candidate, graphCall('running', 'synthesizer', 'running')]), null)
  const fiveCandidates = Array.from({ length: 5 }, (_, i) => graphCall(`candidate-${i}`, 'panel'))
  assert.equal(graphFor([...fiveCandidates, synthesis]), null)
})

test('composition graph compares RFC3339 timestamps at nanosecond precision across offsets', () => {
  const candidate = graphCall(
    'candidate',
    'panel',
    'succeeded',
    '2026-12-23T07:04:05.123456789+08:00',
    '2026-12-23T07:04:06.123456788+08:00'
  )
  const synthesis = graphCall(
    'synthesis',
    'synthesizer',
    'succeeded',
    '2026-12-22T23:04:06.123456789Z',
    '2026-12-22T23:04:06.123456790Z'
  )
  assert.ok(graphFor([candidate, synthesis]))
  assert.ok(
    graphFor([
      {
        ...candidate,
        lyra_attempt: {
          ...candidate.lyra_attempt!,
          ended_at: '2026-12-23T07:04:06.123456789+08:00'
        }
      },
      synthesis
    ])
  )
  assert.equal(
    graphFor([
      {
        ...candidate,
        lyra_attempt: {
          ...candidate.lyra_attempt!,
          ended_at: '2026-12-23T07:04:06.123456790+08:00'
        }
      },
      synthesis
    ]),
    null
  )
  assert.equal(
    graphFor([
      {
        ...candidate,
        lyra_attempt: {
          ...candidate.lyra_attempt!,
          started_at: '2026-12-23T07:04:05.123456790+08:00',
          ended_at: '2026-12-23T07:04:05.123456789+08:00'
        }
      },
      synthesis
    ]),
    null
  )
  const lateFailed = graphCall(
    'late-failed',
    'panel',
    'failed',
    '2026-12-22T23:04:05Z',
    '2026-12-22T23:04:06.123456790Z'
  )
  assert.equal(graphFor([candidate, lateFailed, synthesis]), null)
})

test('composition graph rejects missing, malformed or contradictory attempt timestamps', () => {
  const candidate = graphCall('candidate', 'panel')
  const synthesis = graphCall('synthesis', 'synthesizer', 'succeeded', '2026-12-22T23:04:06Z')
  assert.equal(graphFor([{ ...candidate, lyra_attempt: undefined }, synthesis]), null)
  for (const timestamp of [
    '',
    'not-a-time',
    '2026-02-30T23:04:05Z',
    '2026-12-22T23:04:05',
    '2026-12-22T23:04:05.1234567890Z',
    '2026-12-22T23:04:05+24:00'
  ]) {
    assert.equal(
      graphFor([
        {
          ...candidate,
          lyra_attempt: {
            ...candidate.lyra_attempt!,
            started_at: timestamp
          }
        },
        synthesis
      ]),
      null
    )
  }
  assert.equal(
    graphFor([
      {
        ...candidate,
        lyra_attempt: {
          ...candidate.lyra_attempt!,
          ended_at: null
        }
      },
      synthesis
    ]),
    null
  )
  assert.equal(
    graphFor([
      {
        ...candidate,
        lyra_attempt: {
          ...candidate.lyra_attempt!,
          ended_at: '2026-12-22T23:04:07Z'
        }
      },
      synthesis
    ]),
    null
  )
})

test('attempt intervals share an origin, preserve request order and show real overlaps only', () => {
  const calls = [call(120, 160), call(100, 150), call(160, 200, 'synthesizer')]
  assert.deepEqual(attemptTimeline(calls, 3), [
    { start: 20, end: 60, left: 20, width: 40, parallel: true },
    { start: 0, end: 50, left: 0, width: 50, parallel: true },
    { start: 60, end: 100, left: 60, width: 40, parallel: false }
  ])
  assert.equal(attemptTimeline([call(100, 110), call(110, 120)], 2)?.[0].parallel, false)
  assert.equal(
    attemptTimeline([call(100, 110), call(105, 120, 'synthesizer')], 2)?.[0].parallel,
    false
  )
})

test('omits the timeline when the page does not contain a full, valid set of intervals', () => {
  assert.equal(attemptTimeline([call(0, 1)], 2), null)
  assert.equal(attemptTimeline([call(0, 1), {}], 2), null)
  assert.equal(attemptTimeline([call(10, 1)], 1), null)
  assert.equal(attemptTimeline([call(10, 10)], 1), null)
  assert.equal(
    attemptTimeline([{ lyra_attempt: { ...call(0, 1).lyra_attempt, ended_at: null } }], 1),
    null
  )
})

test('attempt labels describe the recorded role independently of model, position and outcome', () => {
  assert.equal(attemptRole('panel', zh), '生成候选')
  assert.equal(attemptRole('synthesizer', en), 'Synthesis')
  assert.equal(attemptRole('analyst', zh), '分析')
  assert.equal(attemptRole('verifier', zh), '核验')
  assert.equal(attemptRole('researcher', en), 'Research')
  assert.equal(attemptRole('router', zh), '路由选择')
  assert.equal(attemptRole('answer', zh), '直接回答')
  assert.equal(executionStatus('running', zh).label, '执行中')
})

test('token shares distinguish tiny nonzero counts from empty and complete shares', () => {
  assert.equal(tokenShare(0, 0), '—')
  assert.equal(tokenShare(0, 5000), '0.0%')
  assert.equal(tokenShare(1, 5000), '<0.1%')
  assert.equal(tokenShare(4200, 5060), '83.0%')
  assert.equal(tokenShare(4999, 5000), '>99.9%')
  assert.equal(tokenShare(5000, 5000), '100.0%')
})

test('execution statuses show localized labels and semantic colors', () => {
  const cases = [
    ['completed', '成功', 'Succeeded', 'success'],
    ['succeeded', '成功', 'Succeeded', 'success'],
    ['failed', '失败', 'Failed', 'danger'],
    ['degraded', '已降级', 'Degraded', 'warning'],
    ['cancelled', '已取消', 'Cancelled', 'subtle']
  ] as const

  for (const [status, chinese, english, color] of cases) {
    assert.deepEqual(executionStatus(status, zh), { label: chinese, color })
    assert.deepEqual(executionStatus(status.toUpperCase(), en), { label: english, color })
  }
  assert.deepEqual(executionStatus('Future_Status', en), {
    label: 'Future_Status',
    color: 'subtle'
  })
  assert.deepEqual(executionStatus('', zh), { label: '', color: 'subtle' })
})

test('execution modes localize known aliases case-insensitively and retain unknown values', () => {
  for (const mode of ['auto', 'AUTO_V1']) {
    assert.equal(executionMode(mode, zh), '自动模式')
    assert.equal(executionMode(mode, en), 'Auto mode')
    assert.equal(executionMode(mode, zh, true), '自动')
    assert.equal(executionMode(mode, en, true), 'Auto')
  }
  for (const mode of ['composition', 'Composition_V1']) {
    assert.equal(executionMode(mode, zh), '组合模式')
    assert.equal(executionMode(mode, en), 'Composition mode')
    assert.equal(executionMode(mode, zh, true), '组合')
    assert.equal(executionMode(mode, en, true), 'Composition')
  }
  assert.equal(executionMode('Future_Mode', en), 'Future_Mode')
  assert.equal(executionMode('', zh), '')
})

test('execution times include seconds in the requested time zone', () => {
  const timestamp = '2026-12-22T23:04:05.678Z'
  assert.equal(executionTime(timestamp, 'UTC'), '2026-12-22 23:04:05')
  assert.equal(executionTime(timestamp, 'Asia/Shanghai'), '2026-12-23 07:04:05')
  assert.equal(executionTime('2026-12-22T23:04:05Z', 'UTC', true), '2026-12-22 23:04:05.000')
  assert.equal(executionTime('2026-12-22T23:04:05.4Z', 'UTC', true), '2026-12-22 23:04:05.400')
  assert.equal(executionTime(null, 'UTC'), '—')
  assert.equal(executionTime('', 'UTC'), '—')
  assert.equal(executionTime('not-a-date', 'UTC'), '—')
})

test('execution durations format nonnegative elapsed time and reject incomplete or invalid intervals', () => {
  const start = '2026-12-22T23:04:05.000Z'
  assert.equal(executionDuration(start, start), '0 ms')
  assert.equal(executionDuration(start, '2026-12-22T23:04:05.500Z'), '500 ms')
  assert.equal(executionDuration(start, '2026-12-22T23:04:06.250Z'), '1.25 s')
  assert.equal(executionDuration(start, '2026-12-22T23:05:06.000Z'), '1m 1.0s')
  assert.equal(executionDuration(start, null), '—')
  assert.equal(executionDuration(start, ''), '—')
  assert.equal(executionDuration('', start), '—')
  assert.equal(executionDuration('not-a-date', start), '—')
  assert.equal(executionDuration(start, 'not-a-date'), '—')
  assert.equal(executionDuration(start, '2026-12-22T23:04:04.999Z'), '—')
})

function lyraContent(requestJson: string): LyraRequestContent {
  return {
    request: JSON.parse(requestJson),
    request_json: requestJson,
    output: '<script>text only</script>',
    redacted: true,
    expires_at: '2099-01-01T00:00:00Z'
  }
}

test('Responses instructions include system and developer input messages in their original order', () => {
  const sections = lyraRequestSections(
    lyraContent(
      '{"instructions":"one","input":[{"role":"system","content":"two"},{"role":"developer","content":"three"},{"role":"user","content":"four"}]}'
    )
  )
  assert.match(sections.instructions!.display, /one.*two.*three/s)
  assert.doesNotMatch(sections.instructions!.display, /four/)
  assert.match(sections.input.display, /four/)
})

test('request sections preserve exact JSON, including large numbers and independent review messages', () => {
  const json =
    '{"instructions":"Keep it short","input":"{\\"input\\":\\"question\\"}","limit":90071992547409931234}'
  const original = '{"input":"original question","seed":90071992547409931234}'
  const sections = lyraRequestSections({
    ...lyraContent(json),
    original_request: JSON.parse(original),
    original_request_json: original
  })
  assert.equal(sections.instructions?.display, 'Keep it short')
  assert.equal(sections.input.display, '{"input":"question"}')
  assert.equal(sections.request.copy, json)
  assert.match(sections.request.display, /90071992547409931234/)
  assert.equal(sections.original?.copy, original)
  assert.match(sections.original!.display, /90071992547409931234/)
  assert.equal(sections.originalExact, true)

  const chat =
    '{"messages":[{"role":"system","content":"system"},{"role":"user","content":"review"},{"role":"user","content":"question","seed":90071992547409931234}]}'
  const chatSections = lyraRequestSections(lyraContent(chat))
  assert.match(chatSections.instructions!.display, /system/)
  assert.match(chatSections.input.display, /review/)
  assert.match(chatSections.input.display, /question/)
  assert.match(chatSections.input.display, /90071992547409931234/)
  assert.equal(
    chatSections.input.copy,
    '[{"role":"system","content":"system"},{"role":"user","content":"review"},{"role":"user","content":"question","seed":90071992547409931234}]'
  )

  const anthropic = lyraRequestSections(
    lyraContent(
      '{"system":[{"type":"text","text":"rules"}],"messages":[{"role":"user","content":"hello"}]}'
    )
  )
  assert.match(anthropic.instructions!.display, /rules/)
  assert.match(anthropic.input.display, /hello/)
  const fallback = lyraRequestSections({
    ...lyraContent('{}'),
    original_request: { input: 'question' }
  })
  assert.match(fallback.original!.display, /question/)
  assert.equal(fallback.originalExact, false)
})

test('candidate links require the same API key and request ID', () => {
  const selected = graphCall('synthesis', 'synthesizer')
  const otherKey = { ...graphCall('same-id', 'panel'), api_key_id: 'key-2' }
  const right = graphCall('same-id', 'panel')
  const candidate = { request_id: 'same-id', model: 'model', output: 'answer' }
  assert.equal(candidateSource(candidate, selected, [otherKey]), undefined)
  assert.strictEqual(candidateSource(candidate, selected, [otherKey, right]), right)
  const content = lyraContent('{}')
  content.candidates = [candidate, null as unknown as typeof candidate]
  assert.deepEqual(contentCandidates(content), [candidate])
})

test('expired or invalid content is removed without changing billing', () => {
  const billing = { mode: 'lyra_settlement' }
  const content = { ...lyraContent('{}'), expires_at: '2026-01-01T00:00:01Z' }
  const detail = { billing, lyra_content: content } as unknown as LlmRequestLogDetail
  assert.strictEqual(withoutExpiredLyraContent(detail, Date.parse('2026-01-01T00:00:00Z')), detail)
  const expired = withoutExpiredLyraContent(detail, Date.parse('2026-01-01T00:00:01Z'))!
  assert.equal(expired.lyra_content, undefined)
  assert.strictEqual(expired.billing, billing)
  assert.equal(contentDeadline({ ...content, request_json: '{bad json' }), null)
  assert.equal(contentDeadline({ ...content, expires_at: 'invalid' }), null)
  assert.equal(
    withoutExpiredLyraContent({ ...detail, lyra_content: null }, Date.now())?.lyra_content,
    null
  )
})

test('the query cache removes expired content and keeps a refreshed snapshot until its own deadline', async () => {
  const client = new QueryClient()
  const key = ['logs/detail', 'expiry-test']
  const billing = { mode: 'lyra_settlement' }
  const detail = {
    billing,
    lyra_content: { ...lyraContent('{}'), expires_at: new Date(Date.now() + 40).toISOString() }
  } as unknown as LlmRequestLogDetail
  client.setQueryData(key, detail)
  const stop = scheduleLogContentExpiry(client, key)
  try {
    client.setQueryData(key, {
      ...detail,
      lyra_content: {
        ...detail.lyra_content!,
        expires_at: new Date(Date.now() + 140).toISOString()
      }
    })
    await new Promise(resolve => setTimeout(resolve, 80))
    assert.ok(client.getQueryData<LlmRequestLogDetail>(key)?.lyra_content)
    await new Promise(resolve => setTimeout(resolve, 100))
    const cached = client.getQueryData<LlmRequestLogDetail>(key)!
    assert.equal(cached.lyra_content, undefined)
    assert.deepEqual(cached.billing, billing)
  } finally {
    stop()
    client.clear()
  }
})
