import { test } from 'node:test'
import assert from 'node:assert/strict'
import React from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { Dropdown, Option } from './select'
test('dropdown server markup retains label and selected value', () => {
  const html = renderToStaticMarkup(
    React.createElement(
      Dropdown,
      { 'aria-label': 'Choose', selectedOptions: ['a'] },
      React.createElement(Option, { value: 'a' }, 'Alpha')
    )
  )
  assert.match(html, /role="combobox"/)
  assert.match(html, /Alpha/)
  assert.match(html, /aria-label="Choose"/)
})
