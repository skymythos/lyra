import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import vm from 'node:vm'

for (const variant of ['cjs', 'es', 'lib', 'esm']) {
  let source = readFileSync(new URL(`../node_modules/tdesign-react/${variant}/dialog/hooks/useDialogEsc.js`, import.meta.url), 'utf8')
  source = source.replace(/import \{ useRef, useCallback, useEffect \} from 'react';/, 'const { useRef, useCallback, useEffect } = React;')
    .replace(/export \{ useDialogEsc as default \};/, '')
  source += '\n;globalThis.fixture = { useDialogEsc, dialogStack };'
  let effect
  const ref = { current: false }
  const React = {
    useRef: () => ref,
    useCallback: callback => callback,
    useEffect: callback => { effect = callback }
  }
  const context = { React, exports: {}, require: () => React }
  vm.runInNewContext(source, context)
  const { useDialogEsc, dialogStack } = context.fixture
  const dialog = { current: { focus() { throw new Error('unexpected focus') } } }
  useDialogEsc(true, dialog).activateDialog()
  assert.equal(dialogStack.length, 1, `${variant}: activation`)
  // Reuse the hook ref as React does across a visible=false render.
  useDialogEsc(false, dialog)
  effect()
  assert.equal(dialogStack.length, 0, `${variant}: visible=false cleanup`)
  useDialogEsc(true, dialog).activateDialog()
  assert.equal(dialogStack.length, 1, `${variant}: reopening`)
  dialog.current = null
  effect()()
  assert.equal(dialogStack.length, 0, `${variant}: unmount cleanup`)
}
console.log('TDesign Dialog stack cleanup passed for cjs/es/lib/esm')
