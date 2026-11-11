import { getEscapeOwner, type OverlayId } from './overlay-stack'

/** Prevents an Escape intended for the top modal from reaching lower overlays. */
export function registerModalEscape(
  document: Document,
  id: OverlayId,
  onEscape?: (event: KeyboardEvent) => void
): () => void {
  const handler = (event: KeyboardEvent) => {
    if (event.key !== 'Escape' || getEscapeOwner(document, event) !== id) return
    onEscape?.(event)
    event.preventDefault()
    event.stopPropagation()
  }
  document.defaultView?.addEventListener('keydown', handler, true)
  return () => document.defaultView?.removeEventListener('keydown', handler, true)
}
