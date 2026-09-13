import assert from 'node:assert/strict'
import test from 'node:test'

import { resolveAuthCardMode } from './bootstrap-mode'

test('a platform without any administrator renders the setup card', () => {
  assert.equal(resolveAuthCardMode(true), 'setup')
})

test('an initialized platform renders the login card', () => {
  assert.equal(resolveAuthCardMode(false), 'login')
})
