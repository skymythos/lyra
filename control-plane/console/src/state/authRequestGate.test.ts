import assert from 'node:assert/strict'
import test from 'node:test'

import { createLatestRequestGate } from './authRequestGate'

test('an explicit auth state update invalidates an older account refresh', () => {
  const gate = createLatestRequestGate()
  const bootstrapRequest = gate.start()

  gate.invalidate()

  assert.equal(gate.isCurrent(bootstrapRequest), false)
})

test('only the latest account refresh can update auth state', () => {
  const gate = createLatestRequestGate()
  const olderRequest = gate.start()
  const latestRequest = gate.start()

  assert.equal(gate.isCurrent(olderRequest), false)
  assert.equal(gate.isCurrent(latestRequest), true)
})

test('logout completion invalidates a refresh started while remote logout was pending', () => {
  const gate = createLatestRequestGate()
  gate.invalidate()
  const refreshDuringLogout = gate.start()

  gate.invalidate()

  assert.equal(gate.isCurrent(refreshDuringLogout), false)
})
