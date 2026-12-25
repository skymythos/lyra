import assert from 'node:assert/strict'
import test from 'node:test'
import { logsDetail, logsList } from './console'
import { lyraExecutions } from './lyra'

test('execution requests preserve defaults and send explicit pagination', async () => {
  const originalFetch = globalThis.fetch
  const requests: Array<{ url: string; init?: RequestInit }> = []
  globalThis.fetch = async (input, init) => {
    requests.push({ url: String(input), init })
    return Response.json({ code: 0, data: { items: [], total: 51, page: 2, page_size: 50 } })
  }
  try {
    const controller = new AbortController()
    const result = await lyraExecutions(controller.signal, { page: 2, page_size: 50 })
    await lyraExecutions()
    assert.equal(requests[0].url, '/api/v1/lyra/executions?page=2&page_size=50')
    assert.equal(requests[0].init?.signal, controller.signal)
    assert.equal(requests[0].init?.cache, 'no-store')
    assert.equal(requests[1].url, '/api/v1/lyra/executions')
    assert.equal(result.total, 51)
  } finally {
    globalThis.fetch = originalFetch
  }
})

test('grouped logs distinguish summaries, physical calls and key-scoped detail requests', async () => {
  const originalFetch = globalThis.fetch
  const requests: { url: URL; signal?: AbortSignal | null }[] = []
  const execution = { execution_id: 'exec/1', cost_usd: '0.00000000000018', total_tokens: 123 }
  const call = { id: 'child', api_key_id: 'key-1', lyra_execution_id: execution.execution_id }
  globalThis.fetch = async (input, init) => {
    const url = new URL(String(input), 'https://example.com')
    requests.push({ url, signal: init?.signal })
    const item =
      url.searchParams.get('view') === 'grouped'
        ? { id: 'parent', lyra_execution: execution }
        : call
    return Response.json({
      code: 0,
      data: url.pathname.endsWith('/detail') ? item : { items: [item], total: 1 }
    })
  }
  try {
    const { signal } = new AbortController()
    const list = await logsList(
      { view: 'grouped', scope: 'self', q: 'query', status: 'ok' },
      signal
    )
    assert.deepEqual(list.items[0].lyra_execution, execution)
    const calls = await logsList(
      {
        view: 'lyra_calls',
        scope: 'self',
        execution_id: execution.execution_id,
        page: 2,
        page_size: 10
      },
      signal
    )
    assert.equal(calls.items[0].lyra_execution, undefined)
    assert.equal(calls.items[0].lyra_execution_id, execution.execution_id)
    const details = await logsDetail({ request_id: call.id, key_id: call.api_key_id }, signal)
    assert.equal(details.id, call.id)
    assert.ok(requests.every(req => req.signal === signal))
    assert.deepEqual(
      requests.map(req => req.url.pathname + req.url.search),
      [
        '/api/v1/logs/list?view=grouped&scope=self&q=query&status=ok',
        '/api/v1/logs/list?view=lyra_calls&scope=self&execution_id=exec%2F1&page=2&page_size=10',
        '/api/v1/logs/detail?request_id=child&key_id=key-1'
      ]
    )
  } finally {
    globalThis.fetch = originalFetch
  }
})
