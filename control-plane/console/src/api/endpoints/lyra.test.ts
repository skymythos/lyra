import assert from 'node:assert/strict'
import test from 'node:test'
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
