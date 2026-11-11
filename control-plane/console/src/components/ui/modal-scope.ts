import { getOverlayRoots, subscribeOverlayChanges, type OverlayId } from './overlay-stack'

export interface ModalScopeOptions {
  overlayId?: OverlayId
  surface: HTMLElement
  opener?: HTMLElement | null
  onOpenAutoFocus?: (event: Event) => void
  onCloseAutoFocus?: (event: Event) => void
}

export interface ModalScopeHandle {
  addBranch: (root: HTMLElement) => () => void
  close: () => void
}

interface Scope extends ModalScopeOptions {
  opener: HTMLElement | null
  branches: Map<HTMLElement, number>
  lastFocused: HTMLElement | null
  addedTabIndex: boolean
  protectedOpener: HTMLElement | null
}

interface BackgroundState {
  inert: string | null
  ariaHidden: string | null
}

const managers = new WeakMap<Document, ModalManager>()
const focusableSelector =
  'a[href], area[href], button, input, select, textarea, iframe, [tabindex], [contenteditable="true"]'

class ModalManager {
  private scopes: Scope[] = []
  private backgrounds = new Map<HTMLElement, BackgroundState>()
  private observer: MutationObserver | null = null
  private overflowX = { value: '', priority: '' }
  private overflowY = { value: '', priority: '' }
  private redirecting = false
  private protectedOpeners = new Map<HTMLElement, { count: number; value: string; priority: string }>()

  constructor(private readonly document: Document) {}

  private top() {
    return this.scopes[this.scopes.length - 1]
  }
  private roots(scope: Scope) {
    return [scope.surface, ...scope.branches.keys()].filter(root => root.isConnected)
  }
  private contains(scope: Scope, node: Node | null) {
    return !!node && this.roots(scope).some(root => root.contains(node))
  }
  private candidates(scope: Scope) {
    const result = new Set<HTMLElement>()
    for (const root of this.roots(scope)) {
      if (root.matches(focusableSelector)) result.add(root)
      root.querySelectorAll<HTMLElement>(focusableSelector).forEach(item => result.add(item))
    }
    const visible = [...result].filter(
      item =>
        item.tabIndex >= 0 &&
        !item.matches(':disabled') &&
        !item.closest('[inert], [hidden]') &&
        item.getClientRects().length > 0 &&
        this.document.defaultView?.getComputedStyle(item).visibility !== 'hidden'
    )
    const candidates = visible.filter(item => {
      if (item.tagName !== 'INPUT') return true
      const input = item as HTMLInputElement
      if (input.type !== 'radio' || !input.name) return true
      const group = visible.filter(
        other =>
          other.tagName === 'INPUT' &&
          (other as HTMLInputElement).type === 'radio' &&
          (other as HTMLInputElement).name === input.name &&
          (other as HTMLInputElement).form === input.form
      ) as HTMLInputElement[]
      return input === (group.find(radio => radio.checked) ?? group[0])
    })
    return candidates.sort((a, b) => {
      const aOrder = a.tabIndex > 0 ? a.tabIndex : Number.MAX_SAFE_INTEGER
      const bOrder = b.tabIndex > 0 ? b.tabIndex : Number.MAX_SAFE_INTEGER
      return aOrder - bOrder || (a === b ? 0 : a.compareDocumentPosition(b) & 4 ? -1 : 1)
    })
  }
  private releaseOpener(scope: Scope) {
    const node = scope.protectedOpener
    if (!node) return
    const saved = this.protectedOpeners.get(node)
    if (saved && --saved.count === 0) {
      if (saved.value) node.style.setProperty('pointer-events', saved.value, saved.priority)
      else node.style.removeProperty('pointer-events')
      this.protectedOpeners.delete(node)
    }
    scope.protectedOpener = null
    this.refreshBackground()
  }
  private focus(scope: Scope, target?: HTMLElement | null) {
    const candidate =
      target &&
      target.isConnected &&
      this.contains(scope, target) &&
      !target.matches(':disabled') &&
      !target.closest('[inert], [hidden]') &&
      target.getClientRects().length > 0
        ? target
        : (this.candidates(scope)[0] ?? scope.surface)
    if (candidate === scope.surface && !candidate.hasAttribute('tabindex')) {
      candidate.setAttribute('tabindex', '-1')
      scope.addedTabIndex = true
    }
    this.redirecting = true
    try {
      candidate.focus({ preventScroll: true })
      if (this.document.activeElement === candidate) {
        scope.lastFocused = candidate
        this.releaseOpener(scope)
      }
    } finally {
      this.redirecting = false
    }
  }
  private onFocus = (event: FocusEvent) => {
    const scope = this.top()
    if (!scope || this.redirecting) return
    const target = event.target as HTMLElement | null
    if (this.contains(scope, target)) {
      scope.lastFocused = target
      this.releaseOpener(scope)
    }
    else this.focus(scope, scope.lastFocused)
  }
  private onActivation = (event: Event) => {
    const opener = this.top()?.protectedOpener
    if (!opener || !(event.target instanceof Node) || !opener.contains(event.target)) return
    if (event instanceof KeyboardEvent) {
      const target = event.target as HTMLElement
      const editable = target.isContentEditable || target.matches('input, textarea, select')
      if (event.key === 'Tab' || event.key === 'Escape') return
      if (!editable && event.key !== 'Enter' && event.key !== ' ') return
    }
    event.preventDefault()
    event.stopPropagation()
  }
  private onKey = (event: KeyboardEvent) => {
    if (event.key !== 'Tab' || event.defaultPrevented) return
    const scope = this.top()
    if (!scope) return
    const list = this.candidates(scope)
    if (!list.length) {
      event.preventDefault()
      this.focus(scope)
      return
    }
    const index = list.indexOf(this.document.activeElement as HTMLElement)
    if (
      index < 0 ||
      (event.shiftKey && index === 0) ||
      (!event.shiftKey && index === list.length - 1)
    ) {
      event.preventDefault()
      this.focus(scope, event.shiftKey ? list[list.length - 1] : list[0])
    }
  }
  private restoreBackground() {
    for (const [node, prior] of this.backgrounds) {
      if (prior.inert === null) node.removeAttribute('inert')
      else node.setAttribute('inert', prior.inert)
      if (prior.ariaHidden === null) node.removeAttribute('aria-hidden')
      else node.setAttribute('aria-hidden', prior.ariaHidden)
    }
    this.backgrounds.clear()
  }
  private refreshBackground() {
    this.restoreBackground()
    const scope = this.top()
    if (!scope) return
    const roots = this.roots(scope)
    if (scope.protectedOpener?.isConnected) roots.push(scope.protectedOpener)
    if (!roots.length) return
    const visit = (parent: Element) => {
      for (const child of Array.from(parent.children)) {
        const HTMLElementClass = this.document.defaultView?.HTMLElement
        if (
          !HTMLElementClass ||
          !(child instanceof HTMLElementClass) ||
          ['SCRIPT', 'STYLE', 'LINK'].includes(child.tagName)
        )
          continue
        if (roots.some(root => root === child || root.contains(child))) continue
        if (roots.some(root => child.contains(root))) {
          visit(child)
          continue
        }
        this.backgrounds.set(child, {
          inert: child.getAttribute('inert'),
          ariaHidden: child.getAttribute('aria-hidden')
        })
        child.setAttribute('inert', '')
        child.setAttribute('aria-hidden', 'true')
      }
    }
    visit(this.document.body)
  }
  private releaseIfEmpty() {
    if (this.scopes.length) return
    this.observer?.disconnect()
    this.observer = null
    this.document.removeEventListener('focusin', this.onFocus, true)
    this.document.removeEventListener('keydown', this.onKey, true)
    this.document.removeEventListener('keydown', this.onActivation, true)
    this.document.removeEventListener('keyup', this.onActivation, true)
    this.document.removeEventListener('click', this.onActivation, true)
    for (const type of ['beforeinput', 'paste', 'cut', 'drop', 'compositionstart', 'compositionupdate'])
      this.document.removeEventListener(type, this.onActivation, true)
    const style = this.document.body.style
    style.removeProperty('overflow')
    for (const [property, saved] of [
      ['overflow-x', this.overflowX],
      ['overflow-y', this.overflowY]
    ] as const) {
      if (saved.value) style.setProperty(property, saved.value, saved.priority)
      else style.removeProperty(property)
    }
    managers.delete(this.document)
  }
  open(options: ModalScopeOptions): ModalScopeHandle {
    if (options.surface.ownerDocument !== this.document || !options.surface.isConnected)
      throw new Error('Modal surface must be connected to its document')
    const scope: Scope = {
      ...options,
      opener: options.opener === undefined ? this.document.activeElement as HTMLElement | null : options.opener,
      branches: new Map(),
      lastFocused: null,
      addedTabIndex: false,
      protectedOpener: null
    }
    if (!this.scopes.length) {
      const Observer = this.document.defaultView?.MutationObserver
      if (!Observer) throw new Error('Modal scope requires a browser document')
      const style = this.document.body.style
      this.overflowX = {
        value: style.getPropertyValue('overflow-x'),
        priority: style.getPropertyPriority('overflow-x')
      }
      this.overflowY = {
        value: style.getPropertyValue('overflow-y'),
        priority: style.getPropertyPriority('overflow-y')
      }
      this.document.body.style.setProperty('overflow', 'hidden')
      this.document.addEventListener('focusin', this.onFocus, true)
      this.document.addEventListener('keydown', this.onActivation, true)
      this.document.addEventListener('keyup', this.onActivation, true)
      this.document.addEventListener('click', this.onActivation, true)
      for (const type of ['beforeinput', 'paste', 'cut', 'drop', 'compositionstart', 'compositionupdate'])
        this.document.addEventListener(type, this.onActivation, true)
      this.document.addEventListener('keydown', this.onKey, true)
      this.observer = new Observer(records => {
        const active = this.top()
        const focused = active?.lastFocused
        const focusWasRemoved =
          !!active &&
          !!focused &&
          records.some(record =>
            Array.from(record.removedNodes).some(node => node === focused || node.contains(focused))
          )
        this.refreshBackground()
        if (
          active &&
          this.top() === active &&
          active.surface.isConnected &&
          focusWasRemoved &&
          !this.contains(active, this.document.activeElement)
        )
          this.focus(active, focused)
      })
      this.observer.observe(this.document.body, { childList: true, subtree: true })
    }
    let closed = false
    const overlayBranches = new Map<HTMLElement, () => void>()
    const syncBranches = () => {
      const hadFocus = this.contains(scope, this.document.activeElement)
      const roots = new Set(options.overlayId ? getOverlayRoots(this.document, options.overlayId) : [])
      roots.delete(scope.surface)
      for (const [root, remove] of overlayBranches) {
        if (!roots.has(root)) { overlayBranches.delete(root); remove() }
      }
      for (const root of roots) {
        if (!overlayBranches.has(root)) {
          scope.branches.set(root, (scope.branches.get(root) ?? 0) + 1)
          overlayBranches.set(root, () => {
            const count = scope.branches.get(root) ?? 0
            if (count <= 1) scope.branches.delete(root)
            else scope.branches.set(root, count - 1)
          })
        }
      }
      this.refreshBackground()
      if (hadFocus && this.top() === scope && !this.contains(scope, this.document.activeElement))
        this.focus(scope, scope.lastFocused)
    }
    const unsubscribe = options.overlayId ? subscribeOverlayChanges(this.document, syncBranches) : undefined
    this.scopes.push(scope)
    const opening = new Event('openAutoFocus', { cancelable: true })
    try {
      options.onOpenAutoFocus?.(opening)
      if (opening.defaultPrevented && scope.opener?.isConnected && scope.opener !== this.document.body && scope.opener !== this.document.documentElement && this.document.activeElement === scope.opener) {
        scope.protectedOpener = scope.opener
        const previous = this.protectedOpeners.get(scope.opener)
        if (previous) previous.count++
        else this.protectedOpeners.set(scope.opener, {
          count: 1,
          value: scope.opener.style.getPropertyValue('pointer-events'),
          priority: scope.opener.style.getPropertyPriority('pointer-events')
        })
        scope.opener.style.setProperty('pointer-events', 'none', 'important')
      }
      if (options.overlayId) syncBranches()
      else this.refreshBackground()
      if (!opening.defaultPrevented && this.top() === scope) this.focus(scope)
    } catch (error) {
      unsubscribe?.()
      this.releaseOpener(scope)
      this.scopes.splice(this.scopes.indexOf(scope), 1)
      if (scope.addedTabIndex && scope.surface.getAttribute('tabindex') === '-1')
        scope.surface.removeAttribute('tabindex')
      this.refreshBackground()
      this.releaseIfEmpty()
      const parent = this.top()
      if (parent) this.focus(parent, scope.opener)
      else if (scope.opener?.isConnected) scope.opener.focus({ preventScroll: true })
      throw error
    }
    return {
      addBranch: root => {
        if (closed) throw new Error('Modal scope is closed')
        if (root.ownerDocument !== this.document)
          throw new Error('Modal branch belongs to another document')
        scope.branches.set(root, (scope.branches.get(root) ?? 0) + 1)
        this.refreshBackground()
        let removed = false
        return () => {
          if (!removed) {
            removed = true
            const count = scope.branches.get(root) ?? 0
            if (count <= 1) scope.branches.delete(root)
            else scope.branches.set(root, count - 1)
            this.refreshBackground()
            if (this.top() === scope && !this.contains(scope, this.document.activeElement))
              this.focus(scope, scope.lastFocused)
          }
        }
      },
      close: () => {
        if (closed) return
        closed = true
        unsubscribe?.()
        this.releaseOpener(scope)
        overlayBranches.clear()
        const wasTop = this.top() === scope
        for (const later of this.scopes.slice(this.scopes.indexOf(scope) + 1)) {
          if (
            later.opener &&
            (scope.surface.contains(later.opener) ||
              [...scope.branches.keys()].some(root => root.contains(later.opener)))
          )
            later.opener = scope.opener
        }
        this.scopes.splice(this.scopes.indexOf(scope), 1)
        if (scope.addedTabIndex && scope.surface.getAttribute('tabindex') === '-1')
          scope.surface.removeAttribute('tabindex')
        this.refreshBackground()
        this.releaseIfEmpty()
        const expectedTop = this.top()
        const closing = new Event('closeAutoFocus', { cancelable: true })
        options.onCloseAutoFocus?.(closing)
        if (
          wasTop &&
          !closing.defaultPrevented &&
          this.top() === expectedTop &&
          (expectedTop || !managers.has(this.document))
        ) {
          const parent = this.top()
          if (parent) this.focus(parent, scope.opener)
          else if (scope.opener?.isConnected) scope.opener.focus({ preventScroll: true })
        }
      }
    }
  }
}

/** An isolated modal focus and background scope; no production component uses it yet. */
export function openModalScope(options: ModalScopeOptions): ModalScopeHandle {
  const document = options.surface.ownerDocument
  let manager = managers.get(document)
  if (!manager) {
    manager = new ModalManager(document)
    managers.set(document, manager)
  }
  return manager.open(options)
}
