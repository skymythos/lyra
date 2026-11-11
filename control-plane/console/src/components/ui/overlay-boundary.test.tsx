import { test } from 'node:test'
import assert from 'node:assert/strict'
import { canDismissOnDocument } from './overlay-boundary'
import { registerOverlay } from './overlay-stack'

test('only the top registered overlay may react to a document dismissal', () => {
  const document = {} as Document
  const surface = { ownerDocument: document } as HTMLElement
  const parent = Symbol('parent')
  const child = Symbol('child')
  Object.defineProperty(globalThis, 'document', { value: document, configurable: true })
  const removeParent = registerOverlay(document, { id: parent, surface })
  const removeChild = registerOverlay(document, { id: child, parentId: parent, surface })
  try {
    assert.equal(canDismissOnDocument(parent), false)
    assert.equal(canDismissOnDocument(child), true)
    removeChild()
    assert.equal(canDismissOnDocument(parent), true)
  } finally {
    removeChild()
    removeParent()
    Reflect.deleteProperty(globalThis, 'document')
  }
})
