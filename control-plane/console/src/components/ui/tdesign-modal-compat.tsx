import * as React from 'react'
import { Slot } from '@radix-ui/react-slot'
import { Dialog as TDialog } from 'tdesign-react/cjs/dialog/index.js'
import { Drawer as TDrawer } from 'tdesign-react/cjs/drawer/index.js'
import { openModalScope } from './modal-scope'
import { usePortalContainer } from './portal'
import './tdesign-modal-compat.css'
import { registerModalEscape } from './modal-escape'
import {
  getPointerOwner,
  getOverlayStack,
  isInOverlay,
  OverlayOwnerProvider,
  registerOverlay,
  useOverlayOwner
} from './overlay-stack'

interface ModalContextValue {
  open: boolean
  setOpen: (open: boolean, event: Event) => void
  modal: boolean
  titleId: string
  descriptionId: string | undefined
  defaultDescriptionId: string
  setTitleId: (id: string) => void
  setDescriptionId: (id: string | undefined) => void
}
const ModalContext = React.createContext<ModalContextValue | null>(null)
function useModal() {
  const value = React.useContext(ModalContext)
  if (!value) throw new Error('Modal components must be inside ModalRoot')
  return value
}
export function ModalRoot({
  children,
  open,
  defaultOpen = false,
  modal = true,
  onOpenChange
}: {
  children: React.ReactNode
  open?: boolean
  defaultOpen?: boolean
  modal?: boolean
  onOpenChange?: (event: Event, data: { open: boolean }) => void
}) {
  const [local, setLocal] = React.useState(defaultOpen)
  const defaultTitleId = React.useId(),
    defaultDescriptionId = React.useId()
  const [titleId, setTitleId] = React.useState(defaultTitleId)
  const [descriptionId, setDescriptionId] = React.useState<string | undefined>()
  const value = React.useMemo(
    () => ({
      open: open ?? local,
      modal,
      titleId,
      descriptionId,
      defaultDescriptionId,
      setTitleId,
      setDescriptionId,
      setOpen: (next: boolean, event: Event) => {
        if (open === undefined) setLocal(next)
        onOpenChange?.(event, { open: next })
      }
    }),
    [open, local, modal, titleId, descriptionId, defaultDescriptionId, onOpenChange]
  )
  return <ModalContext.Provider value={value}>{children}</ModalContext.Provider>
}
function Action({
  asChild,
  close,
  onClick,
  children,
  ...props
}: React.ButtonHTMLAttributes<HTMLButtonElement> & { asChild?: boolean; close?: boolean }) {
  const modal = useModal()
  const Component = asChild ? Slot : 'button'
  return (
    <Component
      {...props}
      type={props.type ?? 'button'}
      aria-haspopup={close ? undefined : 'dialog'}
      aria-expanded={close ? undefined : modal.open}
      aria-controls={close || !modal.open ? undefined : modal.titleId + '-surface'}
      onClick={event => {
        onClick?.(event)
        if (!event.defaultPrevented) modal.setOpen(!close, event.nativeEvent)
      }}>
      {children}
    </Component>
  )
}
export function ModalTrigger(
  props: React.ButtonHTMLAttributes<HTMLButtonElement> & { asChild?: boolean }
) {
  return <Action {...props} />
}
export function ModalClose(
  props: React.ButtonHTMLAttributes<HTMLButtonElement> & { asChild?: boolean }
) {
  return <Action {...props} close />
}
export function ModalTitle(props: React.HTMLAttributes<HTMLHeadingElement>) {
  const modal = useModal()
  React.useLayoutEffect(() => {
    if (props.id) modal.setTitleId(props.id)
  }, [props.id, modal.setTitleId])
  return <h2 {...props} id={props.id ?? modal.titleId} />
}
export function ModalDescription(props: React.HTMLAttributes<HTMLParagraphElement>) {
  const modal = useModal()
  React.useLayoutEffect(() => {
    const id = props.id ?? modal.defaultDescriptionId
    modal.setDescriptionId(id)
    return () => modal.setDescriptionId(undefined)
  }, [props.id, modal.defaultDescriptionId, modal.setDescriptionId])
  return <p {...props} id={props.id ?? modal.defaultDescriptionId} />
}
export interface ModalSurfaceProps extends React.HTMLAttributes<HTMLDivElement> {
  kind?: 'dialog' | 'drawer'
  drawerPosition?: 'left' | 'right' | 'bottom'
  drawerSize?: string
  onOpenAutoFocus?: (event: Event) => void
  onCloseAutoFocus?: (event: Event) => void
  onEscapeKeyDown?: (event: KeyboardEvent) => void
  onPointerDownOutside?: (event: CustomEvent<{ originalEvent: PointerEvent }>) => void
  onFocusOutside?: (event: CustomEvent<{ originalEvent: FocusEvent }>) => void
  onInteractOutside?: (event: CustomEvent<{ originalEvent: PointerEvent | FocusEvent }>) => void
}
function MountedSurface({
  children,
  kind = 'dialog',
  drawerPosition = 'right',
  drawerSize,
  onOpenAutoFocus,
  onCloseAutoFocus,
  onEscapeKeyDown,
  onPointerDownOutside,
  onFocusOutside,
  onInteractOutside,
  ...props
}: ModalSurfaceProps) {
  const modal = useModal()
  const [surface, setSurface] = React.useState<HTMLDivElement | null>(null)
  const [id] = React.useState(() => Symbol('modal'))
  const parentId = useOverlayOwner()
  const portalContainer = usePortalContainer()
  const current = React.useRef({
    modal,
    onOpenAutoFocus,
    onCloseAutoFocus,
    onEscapeKeyDown,
    onPointerDownOutside,
    onFocusOutside,
    onInteractOutside
  })
  current.current = {
    modal,
    onOpenAutoFocus,
    onCloseAutoFocus,
    onEscapeKeyDown,
    onPointerDownOutside,
    onFocusOutside,
    onInteractOutside
  }
  const opened = React.useRef(false)
  const openPrevented = React.useRef(false)
  const lifecycleOpener = React.useRef<HTMLElement | null>(null)
  const mounted = React.useRef(false)
  React.useInsertionEffect(() => {
    mounted.current = true
    return () => {
      mounted.current = false
    }
  }, [])
  React.useEffect(() => {
    if (!surface || !modal.open) return
    const enabledModal = modal.modal
    const doc = surface.ownerDocument
    if (!opened.current) lifecycleOpener.current = doc.activeElement as HTMLElement | null
    const opener = lifecycleOpener.current
    let interactedOutside = false
    const remove = registerOverlay(doc, { id, parentId, surface })
    let scope: ReturnType<typeof openModalScope> | undefined
    try {
      scope = current.current.modal.modal
        ? openModalScope({
            surface,
            opener,
            overlayId: id,
            onOpenAutoFocus: event => {
              if (!opened.current) {
                current.current.onOpenAutoFocus?.(event)
                openPrevented.current = event.defaultPrevented
              } else if (openPrevented.current) event.preventDefault()
            },
            onCloseAutoFocus: event => {
              if (current.current.modal.open && mounted.current) event.preventDefault()
              else current.current.onCloseAutoFocus?.(event)
            }
          })
        : undefined
    } catch (error) {
      remove()
      throw error
    }
    if (!enabledModal && !opened.current) {
      const event = new Event('openAutoFocus', { cancelable: true })
      current.current.onOpenAutoFocus?.(event)
      openPrevented.current = event.defaultPrevented
      if (!event.defaultPrevented) {
        const first = surface.querySelector<HTMLElement>(
          'button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), a[href], [tabindex]:not([tabindex="-1"])'
        )
        ;(first ?? surface).focus({ preventScroll: true })
      }
    }
    opened.current = true
    const unescape = registerModalEscape(doc, id, event => {
      current.current.onEscapeKeyDown?.(event)
      if (!event.defaultPrevented) current.current.modal.setOpen(false, event)
    })
    const pointer = (event: PointerEvent) => {
      if (
        getPointerOwner(doc, event) !== id ||
        !(event.target instanceof Node) ||
        isInOverlay(doc, id, event.target)
      )
        return
      interactedOutside = true
      if (parentId) {
        event.preventDefault()
        event.stopPropagation()
        const target = event.target
        const suppress = (click: MouseEvent) => {
          if (click.target === target) {
            click.preventDefault()
            click.stopPropagation()
          }
        }
        doc.defaultView?.addEventListener('click', suppress, { capture: true, once: true })
        doc.defaultView?.setTimeout(
          () => doc.defaultView?.removeEventListener('click', suppress, true),
          1000
        )
      }
      const outside = new CustomEvent('pointerDownOutside', {
        cancelable: true,
        detail: { originalEvent: event }
      })
      current.current.onPointerDownOutside?.(outside)
      current.current.onInteractOutside?.(outside)
      if (!outside.defaultPrevented) current.current.modal.setOpen(false, event)
    }
    const focus = (event: FocusEvent) => {
      if (
        current.current.modal.modal ||
        getOverlayStack(doc).at(-1)?.id !== id ||
        !(event.target instanceof Node) ||
        isInOverlay(doc, id, event.target)
      )
        return
      interactedOutside = true
      const outside = new CustomEvent('focusOutside', {
        cancelable: true,
        detail: { originalEvent: event }
      })
      current.current.onFocusOutside?.(outside)
      current.current.onInteractOutside?.(outside)
      if (!outside.defaultPrevented) current.current.modal.setOpen(false, event)
    }
    doc.defaultView?.addEventListener('focusin', focus, true)
    doc.defaultView?.addEventListener('pointerdown', pointer, true)
    return () => {
      if (!current.current.modal.open) {
        opened.current = false
        openPrevented.current = false
      }
      doc.defaultView?.removeEventListener('focusin', focus, true)
      doc.defaultView?.removeEventListener('pointerdown', pointer, true)
      unescape()
      if (scope) scope.close()
      else if (!current.current.modal.open) {
        const event = new Event('closeAutoFocus', { cancelable: true })
        current.current.onCloseAutoFocus?.(event)
        if (!event.defaultPrevented && !interactedOutside && opener?.isConnected)
          opener.focus({ preventScroll: true })
      }
      remove()
    }
  }, [id, parentId, surface, modal.open, modal.modal])
  const Wrapper: React.ElementType = kind === 'drawer' ? TDrawer : TDialog
  const maxWidth =
    props.style?.maxWidth ?? (props.className?.includes('sm:max-w-md') ? '28rem' : '32rem')
  const maxWidthCss = typeof maxWidth === 'number' ? `${maxWidth}px` : maxWidth
  const dialogWidth = props.style?.width ?? `min(${maxWidthCss}, calc(100vw - 2rem))`
  const cssLength = (value: string | number | undefined) =>
    typeof value === 'number' ? `${value}px` : value
  const width = cssLength(props.style?.width) ?? drawerSize
  const minWidth = cssLength(props.style?.minWidth)
  const maxWidthConstraint = cssLength(props.style?.maxWidth)
  const boundedWidth = width && maxWidthConstraint ? `min(${width}, ${maxWidthConstraint})` : width
  const drawerWidth = boundedWidth && minWidth ? `max(${minWidth}, ${boundedWidth})` : boundedWidth
  return (
    <Wrapper
      {...(kind === 'dialog'
        ? { mode: modal.modal ? ('modal' as const) : ('modeless' as const) }
        : {})}
      {...(kind === 'drawer'
        ? {
            placement: drawerPosition,
            size: drawerWidth ?? drawerSize,
            className: 'ui-modal-compat-drawer'
          }
        : { width: dialogWidth, className: 'ui-modal-compat-dialog', placement: 'center' })}
      attach={portalContainer ? () => portalContainer : undefined}
      visible={modal.open}
      destroyOnClose
      header={false}
      footer={false}
      closeBtn={false}
      showOverlay={modal.modal}
      closeOnEscKeydown={false}
      closeOnOverlayClick={false}
      preventScrollThrough={false}>
      <OverlayOwnerProvider id={id}>
        <div
          id={props.id ?? modal.titleId + '-surface'}
          data-slot="dialog-content"
          {...props}
          ref={setSurface}
          role="dialog"
          aria-modal={modal.modal || undefined}
          aria-labelledby={props['aria-labelledby'] ?? modal.titleId}
          aria-describedby={props['aria-describedby'] ?? modal.descriptionId}
          tabIndex={props.tabIndex ?? -1}>
          {children}
        </div>
      </OverlayOwnerProvider>
    </Wrapper>
  )
}
export function ModalSurface(props: ModalSurfaceProps) {
  const { open } = useModal()
  const [mounted, setMounted] = React.useState(open)
  React.useEffect(() => {
    if (open) {
      setMounted(true)
      return
    }
    const timer = window.setTimeout(() => setMounted(false), 350)
    return () => window.clearTimeout(timer)
  }, [open])
  return mounted || open ? <MountedSurface {...props} /> : null
}
