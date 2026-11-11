import { test } from 'node:test'
import assert from 'node:assert/strict'
import {
  getOverlayStack,
  isInOverlay,
  registerOverlay,
  registerOverlayBranch
} from './overlay-stack'

function node(document: Document, children: Node[] = []): HTMLElement {
  return {
    ownerDocument: document,
    contains: (target: Node) => children.includes(target)
  } as HTMLElement
}

test('tracks descendants and independent portal branches in their owning document', () => {
  const doc = {} as Document
  const other = {} as Document
  const parent = Symbol('parent')
  const child = Symbol('child')
  const target = node(doc)
  const branch = node(doc, [target])
  const removeBranch = registerOverlayBranch(doc, child, branch)
  const removeChild = registerOverlay(doc, { id: child, parentId: parent, surface: node(doc) })
  const removeParent = registerOverlay(doc, { id: parent, surface: node(doc) })
  assert.deepEqual(
    getOverlayStack(doc).map(item => item.id),
    [parent, child]
  )
  assert.equal(isInOverlay(doc, parent, target), true)
  assert.equal(isInOverlay(other, parent, target), false)
  removeBranch()
  removeBranch()
  assert.equal(isInOverlay(doc, parent, target), false)
  removeChild()
  removeParent()
  removeParent()
  assert.equal(getOverlayStack(doc).length, 0)
})

test('stale cleanup cannot remove a replacement and cross-document nodes are rejected', () => {
  const doc = {} as Document
  const other = {} as Document
  const id = Symbol('owner')
  const remove = registerOverlay(doc, { id, surface: node(doc) })
  assert.throws(() => registerOverlay(doc, { id, surface: node(doc) }))
  remove()
  const removeReplacement = registerOverlay(doc, { id, surface: node(doc) })
  remove()
  assert.equal(getOverlayStack(doc).length, 1)
  assert.throws(() => registerOverlayBranch(doc, id, node(other)))
  removeReplacement()
})
