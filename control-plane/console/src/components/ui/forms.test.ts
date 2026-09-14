import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'

const source = readFileSync(new URL('./forms.tsx', import.meta.url), 'utf8')

test('checkbox forwards both onCheckedChange and onChange so neither API is shadowed', () => {
  // onCheckedChange must be destructured out of props; otherwise the internal
  // handler below shadows the caller's prop spread onto the Radix root.
  const checkbox = source.split('export function Checkbox({')[1].split('export function')[0]
  const signature = source.split('export function Checkbox({')[1].split('}: CheckboxProps)')[0]
  assert.match(signature, /onCheckedChange,/)
  // Both callbacks fire from the single Radix handler.
  assert.match(checkbox, /onCheckedChange\?\.\(next\)/)
  assert.match(checkbox, /onChange\?\.\(new Event\('change'\), \{ checked: next === 'indeterminate' \? 'mixed' : next \}\)/)
})
