import * as React from 'react'
import {
  OverlayOwnerProvider,
  getOverlayStack,
  getEscapeOwner,
  getPointerOwner,
  isInOverlay,
  registerOverlay,
  registerOverlayBranch,
  useOverlayOwner
} from './overlay-stack'

const pointerOwners = new WeakMap<Document, symbol>()
const transparentOverlays = new Set<symbol>()
export function canDismissOnDocument(id: symbol): boolean {
  const owner = pointerOwners.get(document)
  if (owner) return owner === id
  const stack = getOverlayStack(document)
  return !stack.length || stack[stack.length - 1].id === id
}

/** Registers a portalled surface without taking ownership of its events. */
export function OverlayBoundary({
  active,
  id,
  children
}: {
  active: boolean
  id: symbol
  children: React.ReactNode
}) {
  const parentId = useOverlayOwner()
  const [surface, setSurface] = React.useState<HTMLDivElement | null>(null)
  React.useEffect(() => {
    if (!active || !surface) return
    const document = surface.ownerDocument
    const remove = registerOverlay(document, { id, parentId, surface })
    const removeBranch = parentId ? registerOverlayBranch(document, parentId, surface) : undefined
    return () => {
      removeBranch?.()
      remove()
    }
  }, [active, surface, id, parentId])
  return (
    <OverlayOwnerProvider id={id}>
      <div ref={setSurface} data-overlay-surface="" style={{ display: 'contents' }}>
        {children}
      </div>
    </OverlayOwnerProvider>
  )
}

export function useOverlayDismissal(
  active: boolean,
  id: symbol,
  trigger: () => HTMLElement | null,
  dismiss: (reason: 'escape' | 'outside') => void,
  transparentOutside = false
) {
  const current = React.useRef({ trigger, dismiss })
  current.current = { trigger, dismiss }
  React.useEffect(() => {
    if (!active) return
    if (transparentOutside) transparentOverlays.add(id)
    const top = () => {
      const stack = getOverlayStack(document)
      return stack[stack.length - 1]
    }
    const key = (event: KeyboardEvent) => {
      if (event.key !== 'Escape' || getEscapeOwner(document, event) !== id) return
      event.preventDefault()
      event.stopPropagation()
      current.current.dismiss('escape')
    }
    const pointer = (event: PointerEvent) => {
      const entry = top()
      if (entry) {
        const owner =
          transparentOverlays.has(entry.id) && entry.parentId ? entry.parentId : entry.id
        pointerOwners.set(document, owner)
        const clear = () =>
          window.setTimeout(() => {
            if (pointerOwners.get(document) === owner) pointerOwners.delete(document)
          }, 0)
        window.addEventListener('click', clear, { capture: true, once: true })
        window.setTimeout(() => {
          window.removeEventListener('click', clear, true)
          if (pointerOwners.get(document) === owner) pointerOwners.delete(document)
        }, 1000)
      }
      if (getPointerOwner(document, event) !== id || !(event.target instanceof Node)) return
      const triggerNode = current.current.trigger()
      if (triggerNode?.contains(event.target) || isInOverlay(document, id, event.target)) return
      if (
        !transparentOutside &&
        (entry.parentId || triggerNode?.closest('[data-slot="dialog-content"]'))
      ) {
        event.preventDefault()
        event.stopPropagation()
        const target = event.target
        const suppress = (click: MouseEvent) => {
          if (click.target === target) {
            click.preventDefault()
            click.stopPropagation()
          }
        }
        window.addEventListener('click', suppress, { capture: true, once: true })
        window.setTimeout(() => window.removeEventListener('click', suppress, true), 1000)
      }
      current.current.dismiss('outside')
    }
    window.addEventListener('keydown', key, true)
    window.addEventListener('pointerdown', pointer, true)
    return () => {
      transparentOverlays.delete(id)
      window.removeEventListener('keydown', key, true)
      window.removeEventListener('pointerdown', pointer, true)
    }
  }, [active, id, transparentOutside])
}
