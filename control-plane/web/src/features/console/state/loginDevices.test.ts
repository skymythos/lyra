import assert from 'node:assert/strict'
import test from 'node:test'
import { normalizeLoginDevices } from './loginDevices'

test('normalizeLoginDevices preserves the five records bounded by Platform', () => {
  const items = Array.from({ length: 5 }, (_, index) => ({
    device: `Device ${index}`,
    browser: 'Chrome',
    ip: '203.0.113.*',
    last_login_at: `2026-07-2${index + 1}T00:00:00Z`,
    is_current: index === 0
  }))
  assert.equal(normalizeLoginDevices({ items, limit: 5 }).length, 5)
})

test('normalizeLoginDevices keeps unknown labels explicit', () => {
  assert.deepEqual(
    normalizeLoginDevices({
      items: [{ device: '', browser: '', last_login_at: '2026-07-26T00:00:00Z', is_current: true }],
      limit: 5
    })[0],
    {
      device: 'Unknown device',
      browser: 'Unknown browser',
      ip: '',
      last_login_at: '2026-07-26T00:00:00Z',
      is_current: true
    }
  )
})
