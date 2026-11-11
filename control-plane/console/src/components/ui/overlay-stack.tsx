import * as React from 'react'

export type OverlayId = symbol

export interface OverlayRegistration {
  id: OverlayId
  parentId?: OverlayId
  surface: HTMLElement
}

interface OverlayEntry extends OverlayRegistration {
  token: symbol
}

const stacks = new WeakMap<Document, Map<OverlayId, OverlayEntry>>()
const branches = new WeakMap<Document, Map<OverlayId, Map<symbol, HTMLElement>>>()
const pointerEventOwners = new WeakMap<PointerEvent, OverlayId | undefined>()

/** Keeps pointer dismissal ownership stable even when a layer closes synchronously. */
export function getPointerOwner(document: Document, event: PointerEvent): OverlayId | undefined {
  if (!pointerEventOwners.has(event)) pointerEventOwners.set(event, getOverlayStack(document).at(-1)?.id)
  return pointerEventOwners.get(event)
}

const keyOwners = new WeakMap<KeyboardEvent, OverlayId | undefined>()

/** Keeps one top-layer decision for the lifetime of a keyboard event. */
export function getEscapeOwner(document: Document, event: KeyboardEvent): OverlayId | undefined {
  if (!keyOwners.has(event)) keyOwners.set(event, getOverlayStack(document).at(-1)?.id)
  return keyOwners.get(event)
}

const listeners = new WeakMap<Document, Set<() => void>>()

function changed(document: Document) {
  for (const listener of listeners.get(document) ?? []) listener()
}

export function subscribeOverlayChanges(document: Document, listener: () => void): () => void {
  let entries = listeners.get(document)
  if (!entries) { entries = new Set(); listeners.set(document, entries) }
  entries.add(listener)
  return () => { entries.delete(listener) }
}

export function getOverlayRoots(document: Document, owner: OverlayId): HTMLElement[] {
  const stack = stacks.get(document)
  if (!stack?.has(owner)) return []
  const roots = new Set<HTMLElement>()
  for (const entry of stack.values()) {
    let current: OverlayEntry | undefined = entry
    const visited = new Set<OverlayId>()
    while (current && !visited.has(current.id)) {
      if (current.id === owner) {
        roots.add(entry.surface)
        for (const root of branches.get(document)?.get(entry.id)?.values() ?? []) roots.add(root)
        break
      }
      visited.add(current.id)
      current = current.parentId ? stack.get(current.parentId) : undefined
    }
  }
  return [...roots]
}

const OverlayOwnerContext = React.createContext<OverlayId | undefined>(undefined)

/** Registers ownership only; event handling and focus management remain with the caller. */
export function registerOverlay(document: Document, registration: OverlayRegistration): () => void {
  if (registration.surface.ownerDocument !== document)
    throw new Error('Overlay surface belongs to another document')
  let stack = stacks.get(document)
  if (!stack) {
    stack = new Map()
    stacks.set(document, stack)
  }
  if (stack.has(registration.id)) throw new Error('Overlay is already registered')
  const token = Symbol('overlay registration')
  stack.set(registration.id, { ...registration, token })
  changed(document)
  return () => {
    if (stack.get(registration.id)?.token === token) { stack.delete(registration.id); changed(document) }
  }
}

/** Registers a portalled root, including before its owner is mounted. */
export function registerOverlayBranch(
  document: Document,
  owner: OverlayId,
  root: HTMLElement
): () => void {
  if (root.ownerDocument !== document) throw new Error('Overlay branch belongs to another document')
  let owners = branches.get(document)
  if (!owners) {
    owners = new Map()
    branches.set(document, owners)
  }
  let roots = owners.get(owner)
  if (!roots) {
    roots = new Map()
    owners.set(owner, roots)
  }
  const token = Symbol('overlay branch')
  roots.set(token, root)
  changed(document)
  return () => {
    roots.delete(token)
    if (!roots.size && owners.get(owner) === roots) owners.delete(owner)
    changed(document)
  }
}

/** Returns parents before descendants; siblings retain registration order. */
export function getOverlayStack(document: Document): readonly OverlayRegistration[] {
  const stack = stacks.get(document)
  if (!stack) return []
  const ordered: OverlayRegistration[] = []
  const visited = new Set<OverlayId>()
  const visit = (entry: OverlayEntry) => {
    if (visited.has(entry.id)) return
    visited.add(entry.id)
    const parent = entry.parentId && stack.get(entry.parentId)
    if (parent) visit(parent)
    ordered.push({ id: entry.id, parentId: entry.parentId, surface: entry.surface })
  }
  for (const entry of stack.values()) visit(entry)
  return ordered
}

/** Includes the owner's surface, branches, and registered descendants. */
export function isInOverlay(document: Document, owner: OverlayId, target: Node): boolean {
  const stack = stacks.get(document)
  if (!stack?.has(owner) || target.ownerDocument !== document) return false
  for (const entry of stack.values()) {
    let current: OverlayEntry | undefined = entry
    const visited = new Set<OverlayId>()
    while (current && !visited.has(current.id)) {
      if (current.id === owner) {
        if (entry.surface.contains(target)) return true
        for (const root of branches.get(document)?.get(entry.id)?.values() ?? [])
          if (root.contains(target)) return true
        break
      }
      visited.add(current.id)
      current = current.parentId ? stack.get(current.parentId) : undefined
    }
  }
  return false
}

export function OverlayOwnerProvider({
  id,
  children
}: {
  id: OverlayId
  children: React.ReactNode
}) {
  return <OverlayOwnerContext.Provider value={id}>{children}</OverlayOwnerContext.Provider>
}

export function useOverlayOwner(): OverlayId | undefined {
  return React.useContext(OverlayOwnerContext)
}
