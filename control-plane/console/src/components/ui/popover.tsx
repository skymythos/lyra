import * as React from 'react'
import { cn } from './utils'
import { usePortalContainer } from './portal'
import * as PopoverPrimitive from '@radix-ui/react-popover'
import { Popup } from 'tdesign-react/cjs/popup/index.js'
import { openModalScope } from './modal-scope'
import { OverlayBoundary, canDismissOnDocument, useOverlayDismissal } from './overlay-boundary'
import {
  PositionContext,
  positionProps,
  type Position,
  type OpenChangeHandler
} from './positioning'

export function Popover({
  children,
  open,
  defaultOpen,
  onOpenChange,
  positioning,
  trapFocus
}: {
  children: React.ReactNode
  open?: boolean
  defaultOpen?: boolean
  onOpenChange?: OpenChangeHandler
  positioning?: Position
  trapFocus?: boolean
  withArrow?: boolean
  closeOnScroll?: boolean
}) {
  const parts = React.Children.toArray(children)
  const trigger = parts.find(part => React.isValidElement(part) && part.type === PopoverTrigger)
  const surface = parts.find(part => React.isValidElement(part) && part.type === PopoverSurface)
  const triggerOptions = React.isValidElement(trigger) ? Object.keys(trigger.props as object) : []
  const surfaceOptions = React.isValidElement(surface) ? Object.keys(surface.props as object) : []
  if (
    parts.length === 2 &&
    React.isValidElement(trigger) &&
    React.isValidElement(surface) &&
    triggerOptions.every(key => key === 'children' || key === 'disableButtonEnhancement') &&
    surfaceOptions.every(
      key =>
        key === 'children' ||
        key === 'className' ||
        key === 'style' ||
        key.startsWith('aria-') ||
        key.startsWith('data-')
    )
  ) {
    return (
      <SimplePopover
        trigger={trigger}
        surface={surface}
        open={open}
        defaultOpen={defaultOpen}
        onOpenChange={onOpenChange}
        positioning={positioning}
        trapFocus={trapFocus}
      />
    )
  }
  return (
    <PositionContext.Provider value={positioning}>
      <PopoverPrimitive.Root
        data-slot="popover"
        open={open}
        defaultOpen={defaultOpen}
        modal={trapFocus}
        onOpenChange={next => onOpenChange?.(new Event('change'), { open: next })}>
        {children}
      </PopoverPrimitive.Root>
    </PositionContext.Provider>
  )
}

function SimplePopover({
  trigger,
  surface,
  open,
  defaultOpen,
  onOpenChange,
  positioning,
  trapFocus
}: {
  trigger: React.ReactElement
  surface: React.ReactElement
  open?: boolean
  defaultOpen?: boolean
  onOpenChange?: OpenChangeHandler
  positioning?: Position
  trapFocus?: boolean
}) {
  const container = usePortalContainer()
  const [internalOpen, setInternalOpen] = React.useState(defaultOpen ?? false)
  const visible = open ?? internalOpen
  const visibleRef = React.useRef(visible)
  visibleRef.current = visible
  const [overlayId] = React.useState(() => Symbol('popover'))
  const triggerProps = trigger.props as React.ComponentProps<typeof PopoverTrigger>
  const surfaceProps = surface.props as React.ComponentProps<typeof PopoverSurface>
  const position = positionProps(positioning)
  const side = position.side
  const placement =
    position.align === 'center'
      ? side
      : `${side}-${side === 'left' || side === 'right' ? (position.align === 'start' ? 'top' : 'bottom') : position.align === 'start' ? 'left' : 'right'}`
  const id = React.useId()
  const previousFocus = React.useRef<HTMLElement | null>(null)
  const contentRef = React.useRef<HTMLDivElement>(null)
  const [contentNode, setContentNode] = React.useState<HTMLDivElement | null>(null)
  const setContentRef = React.useCallback(
    (content: HTMLDivElement | null) => {
      contentRef.current = content
      setContentNode(content)
      if (content && !trapFocus)
        setTimeout(() => {
          if (
            !content.isConnected ||
            (document.activeElement !== previousFocus.current &&
              document.activeElement !== document.body)
          )
            return
          const first = content.querySelector<HTMLElement>(
            'button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), a[href], [tabindex]:not([tabindex="-1"])'
          )
          ;(first ?? content).focus()
        }, 150)
    },
    [trapFocus]
  )
  React.useEffect(() => {
    if (!visible || !trapFocus || !contentNode) return
    let scope: ReturnType<typeof openModalScope> | undefined
    let frame = 0
    let cancelled = false
    const connect = () => {
      if (cancelled) return
      if (!contentNode.isConnected) {
        frame = requestAnimationFrame(connect)
        return
      }
      scope = openModalScope({ surface: contentNode, overlayId, opener: previousFocus.current })
      const focusWhenReady = () => {
        if (cancelled || contentNode.contains(document.activeElement)) return
        const first = contentNode.querySelector<HTMLElement>(
          'button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), a[href], [tabindex]:not([tabindex="-1"])'
        )
        const candidate = first ?? contentNode
        if (candidate.getClientRects().length) candidate.focus({ preventScroll: true })
        if (!contentNode.contains(document.activeElement))
          frame = requestAnimationFrame(focusWhenReady)
      }
      frame = requestAnimationFrame(focusWhenReady)
    }
    connect()
    return () => {
      cancelled = true
      cancelAnimationFrame(frame)
      scope?.close()
    }
  }, [visible, trapFocus, contentNode, overlayId])
  const change = (next: boolean, restoreFocus = false) => {
    if (next === visibleRef.current) return
    visibleRef.current = next
    if (next) previousFocus.current = document.activeElement as HTMLElement | null
    else if (restoreFocus && !trapFocus) previousFocus.current?.focus()
    if (open === undefined) setInternalOpen(next)
    onOpenChange?.(new Event('change'), { open: next })
  }
  useOverlayDismissal(
    visible,
    overlayId,
    () => previousFocus.current,
    reason => change(false, reason === 'escape')
  )
  const child = React.Children.only(triggerProps.children) as React.ReactElement<
    React.HTMLAttributes<HTMLElement>
  >
  const target = React.cloneElement(child, {
    'aria-expanded': visible,
    'aria-controls': visible ? id : undefined,
    'aria-haspopup': 'dialog'
  })
  return (
    <Popup
      visible={visible}
      destroyOnClose
      trigger="click"
      onVisibleChange={(next, context) => {
        if (!next && context.trigger === 'document' && !canDismissOnDocument(overlayId)) return
        change(next, context.trigger === 'keydown-esc')
      }}
      placement={placement as React.ComponentProps<typeof Popup>['placement']}
      attach={node => container ?? node?.closest('[data-slot="dialog-content"]') ?? document.body}
      popperOptions={{
        modifiers: [
          { name: 'offset', options: { offset: [position.alignOffset ?? 0, position.sideOffset] } }
        ]
      }}
      content={
        <OverlayBoundary active={visible} id={overlayId}>
          <div
            {...surfaceProps}
            ref={setContentRef}
            id={id}
            role="dialog"
            tabIndex={-1}
            data-slot="popover-content"
            style={
              {
                '--radix-popover-content-available-height': 'calc(100dvh - 1.5rem)',
                ...surfaceProps.style
              } as React.CSSProperties
            }
            className={cn(
              'ui-popover w-72 max-w-[calc(100vw-1.5rem)] overflow-auto rounded-ui-md border border-ui-border bg-ui-popover p-4 text-sm text-ui-popover-foreground shadow-md outline-none',
              surfaceProps.className
            )}>
            {surfaceProps.children}
          </div>
        </OverlayBoundary>
      }>
      {target}
    </Popup>
  )
}
export function PopoverTrigger({
  children,
  disableButtonEnhancement: _disableButtonEnhancement,
  ...props
}: React.ComponentPropsWithoutRef<typeof PopoverPrimitive.Trigger> & {
  disableButtonEnhancement?: boolean
}) {
  return (
    <PopoverPrimitive.Trigger data-slot="popover-trigger" asChild {...props}>
      {children}
    </PopoverPrimitive.Trigger>
  )
}
export function PopoverSurface({
  className,
  ...props
}: React.ComponentPropsWithoutRef<typeof PopoverPrimitive.Content>) {
  const position = React.useContext(PositionContext)
  return (
    <PopoverPrimitive.Portal container={usePortalContainer()}>
      <PopoverPrimitive.Content
        data-slot="popover-content"
        {...positionProps(position)}
        collisionPadding={
          typeof position === 'object' ? (position.overflowBoundaryPadding ?? 12) : 12
        }
        {...props}
        className={cn(
          'ui-popover z-50 w-72 max-w-[calc(100vw-1.5rem)] max-h-[var(--radix-popover-content-available-height)] origin-[var(--radix-popover-content-transform-origin)] overflow-auto rounded-ui-md border border-ui-border bg-ui-popover p-4 text-sm text-ui-popover-foreground shadow-md outline-none data-[side=bottom]:slide-in-from-top-2 data-[side=left]:slide-in-from-right-2 data-[side=right]:slide-in-from-left-2 data-[side=top]:slide-in-from-bottom-2 data-[state=closed]:animate-out data-[state=closed]:fade-out-0 data-[state=closed]:zoom-out-95 data-[state=open]:animate-in data-[state=open]:fade-in-0 data-[state=open]:zoom-in-95',
          className
        )}
      />
    </PopoverPrimitive.Portal>
  )
}
export const PopoverContent = PopoverSurface
