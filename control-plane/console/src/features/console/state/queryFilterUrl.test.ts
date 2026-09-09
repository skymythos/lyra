import assert from 'node:assert/strict'
import test from 'node:test'

import { readEnumQueryParam, readQueryParam, replaceManagedQueryParams } from './queryFilterUrl'

test('query filter URL keeps unrelated navigation state while replacing managed filters', () => {
  const current = new URLSearchParams('policy_id=route_1&q=old&status=ok&model=claude-opus-4-8')

  const next = replaceManagedQueryParams(current, {
    q: 'request 123',
    status: undefined,
    model: 'gpt-5.5'
  })

  assert.equal(next.toString(), 'policy_id=route_1&q=request+123&model=gpt-5.5')
})

test('query filter URL readers trim text and reject unsupported enum values', () => {
  const params = new URLSearchParams('q=%20member%40example.com%20&status=unknown')

  assert.equal(readQueryParam(params, 'q'), 'member@example.com')
  assert.equal(readEnumQueryParam(params, 'status', ['all', 'ok', 'fail'], 'all'), 'all')
})

test('query filter URL removes blank managed values instead of leaving empty filters', () => {
  const current = new URLSearchParams('q=old&status=fail')
  const next = replaceManagedQueryParams(current, { q: '   ', status: 'all' }, ['all'])

  assert.equal(next.toString(), '')
})
