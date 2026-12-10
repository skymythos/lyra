import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import React from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { Field, Checkbox, Switch, Textarea } from './forms'

const source = readFileSync(new URL('./forms.tsx', import.meta.url), 'utf8')

test('checkbox forwards both onCheckedChange and onChange so neither API is shadowed', () => {
  // onCheckedChange must be destructured out of props; otherwise the internal
  // handler below shadows the caller's prop spread onto the Radix root.
  const checkbox = source.split('export function Checkbox({')[1].split('export function')[0]
  const signature = source.split('export function Checkbox({')[1].split('}: CheckboxProps)')[0]
  assert.match(signature, /onCheckedChange,/)
  // Both callbacks fire from the single Radix handler.
  assert.match(checkbox, /onCheckedChange\?\.\(next\)/)
  assert.match(
    checkbox,
    /onChange\?\.\(new Event\('change'\), \{ checked: next === 'indeterminate' \? 'mixed' : next \}\)/
  )
})

test('field label targets an anonymous switch and preserves its accessibility attributes', () => {
  const html = renderToStaticMarkup(
    React.createElement(
      Field,
      { label: 'Enabled', hint: 'Hint', validationState: 'error' },
      React.createElement(Switch, {
        'aria-describedby': 'extra',
        'aria-label': 'Custom',
        'aria-invalid': true
      })
    )
  )
  const id = html.match(/<label[^>]*for="([^"]+)"/)?.[1]
  assert.ok(id)
  assert.match(html, new RegExp(`role="switch"[^>]*id="${id}"|id="${id}"[^>]*role="switch"`))
  assert.match(html, /aria-label="Custom"/)
  assert.match(html, /aria-describedby="[^"]*description extra"/)
  assert.match(html, /aria-invalid="true"/)
})

test('checkbox group retains unique ids and does not inherit required', () => {
  const html = renderToStaticMarkup(
    React.createElement(
      Field,
      { label: 'Group', required: true },
      React.createElement(
        'div',
        null,
        React.createElement(Checkbox, { label: 'One' }),
        React.createElement(Checkbox, { label: 'Two' })
      )
    )
  )
  const ids = [...html.matchAll(/<button[^>]*id="([^"]+)"/g)].map(match => match[1])
  assert.equal(ids.length, 2)
  assert.equal(new Set(ids).size, 2)
  assert.doesNotMatch(html, /aria-required="true"/)
})

test('field label targets explicit checkbox id', () => {
  const html = renderToStaticMarkup(
    React.createElement(Field, { label: 'Accept' }, React.createElement(Checkbox, { id: 'accept' }))
  )
  assert.match(html, /<label[^>]*for="accept"/)
  assert.match(html, /id="accept"/)
})

test('textarea keeps its field association and native validation attributes', () => {
  const html = renderToStaticMarkup(
    React.createElement(Field, { label: 'Description', hint: 'Hint', required: true, validationState: 'error' }, React.createElement(Textarea, { name: 'description', rows: 3 }))
  )
  const id = html.match(/<label[^>]*for="([^"]+)"/)?.[1]
  assert.ok(id)
  assert.match(html, new RegExp(`<textarea[^>]*id="${id}"`))
  assert.match(html, /<textarea[^>]*required/)
  assert.match(html, /<textarea[^>]*aria-invalid="true"/)
  assert.match(html, /t-is-error/)
  assert.match(html, /t-textarea/)
})

test('checkbox and switch anchor hidden form inputs within a relative wrapper', () => {
  for (const element of [
    React.createElement(Checkbox, { name: 'cb', label: 'Model' }),
    React.createElement(Switch, { name: 'sw', label: 'Enabled' })
  ]) {
    const html = renderToStaticMarkup(element)
    assert.match(html, /class="[^"]*\brelative\b/)
    assert.match(html, /position:\s*absolute;[^"]*top:\s*0;[^"]*left:\s*0/)
  }
})
