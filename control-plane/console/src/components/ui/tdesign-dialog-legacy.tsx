import * as React from 'react'
import { cn } from './utils'
import { usePortalContainer } from './portal'
import * as DialogPrimitive from '@radix-ui/react-dialog'
import { OverlayBoundary } from './overlay-boundary'
import { X } from 'lucide-react'
import type { OpenChangeHandler } from './positioning'

const RestoreFocusContext = React.createContext<React.RefObject<HTMLElement | null> | null>(null)
const DialogVisibilityContext = React.createContext(true)
export function Dialog({
  children,
  open,
  defaultOpen,
  onOpenChange,
  modalType
}: {
  children: React.ReactNode
  open?: boolean
  defaultOpen?: boolean
  onOpenChange?: OpenChangeHandler
  modalType?: 'modal' | 'non-modal' | 'alert'
}) {
  const opener = React.useRef<HTMLElement | null>(null)
  const [localOpen, setLocalOpen] = React.useState(defaultOpen ?? false)
  return (
    <RestoreFocusContext.Provider value={opener}>
      <DialogVisibilityContext.Provider value={open ?? localOpen}>
        <DialogPrimitive.Root
          data-slot="dialog"
          open={open}
          defaultOpen={defaultOpen}
          modal={modalType !== 'non-modal'}
          onOpenChange={next => {
            setLocalOpen(next)
            onOpenChange?.(new Event('change'), { open: next })
          }}>
          {children}
        </DialogPrimitive.Root>
      </DialogVisibilityContext.Provider>
    </RestoreFocusContext.Provider>
  )
}
export function DialogSurface({
  className,
  children,
  onCloseAutoFocus,
  onOpenAutoFocus,
  layout = 'centered',
  ...props
}: React.ComponentPropsWithoutRef<typeof DialogPrimitive.Content> & {
  layout?: 'centered' | 'drawer'
}) {
  const opener = React.useContext(RestoreFocusContext)
  const visible = React.useContext(DialogVisibilityContext)
  const [overlayId] = React.useState(() => Symbol('dialog'))
  return (
    <DialogPrimitive.Portal container={usePortalContainer()}>
      <OverlayBoundary active={visible} id={overlayId}>
        <DialogPrimitive.Overlay
          data-slot="dialog-overlay"
          className="ui-dialog-overlay fixed inset-0 z-50 bg-black/50 data-[state=closed]:animate-out data-[state=closed]:fade-out-0 data-[state=open]:animate-in data-[state=open]:fade-in-0"
        />
        <DialogPrimitive.Content
          data-slot="dialog-content"
          aria-describedby={undefined}
          {...props}
          className={cn(
            'ui-dialog-surface fixed z-50 w-full border border-ui-border bg-ui-background text-ui-foreground shadow-lg outline-none duration-200 data-[state=closed]:animate-out data-[state=closed]:fade-out-0 data-[state=open]:animate-in data-[state=open]:fade-in-0',
            layout === 'centered'
              ? 'top-1/2 left-1/2 grid max-w-[calc(100%-2rem)] max-h-[calc(100dvh-2rem)] -translate-x-1/2 -translate-y-1/2 gap-4 overflow-auto rounded-ui-lg p-6 data-[state=closed]:zoom-out-95 data-[state=open]:zoom-in-95 sm:max-w-lg'
              : 'max-h-dvh max-w-none flex-col overflow-hidden rounded-none p-0 sm:max-w-none',
            className
          )}
          onOpenAutoFocus={event => {
            if (opener) opener.current = document.activeElement as HTMLElement
            onOpenAutoFocus?.(event)
          }}
          onCloseAutoFocus={event => {
            onCloseAutoFocus?.(event)
            if (!event.defaultPrevented && opener?.current?.isConnected) {
              event.preventDefault()
              opener.current.focus()
            }
          }}>
          {children}
        </DialogPrimitive.Content>
      </OverlayBoundary>
    </DialogPrimitive.Portal>
  )
}

export function DialogBody({ className, ...props }: React.HTMLAttributes<HTMLDivElement>) {
  return (
    <div
      data-slot="dialog-body"
      className={cn('ui-dialog-body flex min-h-0 flex-col gap-4', className)}
      {...props}
    />
  )
}
export function DialogTitle({
  className,
  action,
  children,
  ...props
}: React.ComponentPropsWithoutRef<typeof DialogPrimitive.Title> & { action?: React.ReactNode }) {
  return (
    <div
      data-slot="dialog-title-row"
      className="ui-dialog-title-row flex shrink-0 items-center justify-between gap-4">
      <DialogPrimitive.Title
        data-slot="dialog-title"
        className={cn('ui-dialog-title m-0 text-lg leading-6 font-semibold', className)}
        {...props}>
        {children}
      </DialogPrimitive.Title>
      {action}
    </div>
  )
}
export function DialogContent({ className, ...props }: React.HTMLAttributes<HTMLDivElement>) {
  return (
    <div
      data-slot="dialog-body-content"
      className={cn('ui-dialog-body-content min-h-0', className)}
      {...props}
    />
  )
}
export function DialogActions({
  className,
  position: _position,
  fluid: _fluid,
  ...props
}: React.HTMLAttributes<HTMLDivElement> & { position?: 'start' | 'end'; fluid?: boolean }) {
  return (
    <div
      data-slot="dialog-actions"
      className={cn('ui-dialog-actions flex flex-wrap justify-end gap-2', className)}
      {...props}
    />
  )
}
export function DialogTrigger(
  props: React.ComponentPropsWithoutRef<typeof DialogPrimitive.Trigger>
) {
  return <DialogPrimitive.Trigger data-slot="dialog-trigger" {...props} />
}
export function DialogClose(props: React.ComponentPropsWithoutRef<typeof DialogPrimitive.Close>) {
  return <DialogPrimitive.Close data-slot="dialog-close" {...props} />
}
export function DialogDescription({
  className,
  ...props
}: React.ComponentPropsWithoutRef<typeof DialogPrimitive.Description>) {
  return (
    <DialogPrimitive.Description
      data-slot="dialog-description"
      className={cn('text-sm text-ui-muted-foreground', className)}
      {...props}
    />
  )
}
export function DialogHeader({ className, ...props }: React.HTMLAttributes<HTMLDivElement>) {
  return (
    <div
      data-slot="dialog-header"
      className={cn('flex flex-col gap-2 text-center sm:text-left', className)}
      {...props}
    />
  )
}
export const DialogFooter = DialogActions
export function OverlayDrawer({
  open,
  onOpenChange,
  position = 'end',
  size = 'medium',
  className,
  children,
  modalType,
  ...props
}: React.HTMLAttributes<HTMLDivElement> & {
  open?: boolean
  onOpenChange?: OpenChangeHandler
  position?: 'start' | 'end' | 'bottom'
  size?: 'small' | 'medium' | 'large' | 'full'
  modalType?: 'modal' | 'non-modal' | 'alert'
}) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange} modalType={modalType}>
      <DialogSurface
        layout="drawer"
        {...props}
        className={cn(
          'ui-sheet fixed z-50 flex max-h-dvh max-w-none flex-col overflow-hidden rounded-none border-ui-border bg-ui-background p-0 text-ui-foreground shadow-lg outline-none duration-200 sm:max-w-none',
          position === 'start'
            ? 'inset-y-0 left-0 w-[min(37rem,100vw)] translate-x-0 translate-y-0 data-[state=closed]:slide-out-to-left data-[state=open]:slide-in-from-left'
            : position === 'bottom'
              ? 'inset-x-0 bottom-0 top-auto w-full max-h-[85dvh] translate-x-0 translate-y-0 data-[state=closed]:slide-out-to-bottom data-[state=open]:slide-in-from-bottom'
              : 'inset-y-0 right-0 w-[min(37rem,100vw)] translate-x-0 translate-y-0 data-[state=closed]:slide-out-to-right data-[state=open]:slide-in-from-right',
          size === 'small' && 'w-[20rem]',
          size === 'large' && 'w-[min(58.75rem,100vw)]',
          size === 'full' && 'w-screen',
          `ui-sheet-${position}`,
          `ui-sheet-${size}`,
          className
        )}>
        {children}
      </DialogSurface>
    </Dialog>
  )
}
export function DrawerHeader({ className, ...props }: React.HTMLAttributes<HTMLDivElement>) {
  return (
    <div
      data-slot="drawer-header"
      className={cn('ui-drawer-header shrink-0 p-6 pb-4', className)}
      {...props}
    />
  )
}
export const DrawerHeaderTitle = DialogTitle
export function DrawerBody({ className, ...props }: React.HTMLAttributes<HTMLDivElement>) {
  return (
    <div
      data-slot="drawer-body"
      className={cn(
        'ui-drawer-body min-h-0 flex-1 overflow-y-auto overscroll-contain px-6 pb-5',
        className
      )}
      {...props}
    />
  )
}
export function DrawerFooter({ className, ...props }: React.HTMLAttributes<HTMLDivElement>) {
  return (
    <div
      data-slot="drawer-footer"
      className={cn(
        'ui-drawer-footer flex shrink-0 items-center justify-end gap-2 px-6 py-4',
        className
      )}
      {...props}
    />
  )
}
export function Sheet({
  open,
  defaultOpen,
  onOpenChange,
  ...props
}: React.ComponentPropsWithoutRef<typeof DialogPrimitive.Root>) {
  const [localOpen, setLocalOpen] = React.useState(defaultOpen ?? false)
  return (
    <DialogVisibilityContext.Provider value={open ?? localOpen}>
      <DialogPrimitive.Root
        data-slot="sheet"
        {...props}
        open={open}
        defaultOpen={defaultOpen}
        onOpenChange={next => {
          setLocalOpen(next)
          onOpenChange?.(next)
        }}
      />
    </DialogVisibilityContext.Provider>
  )
}
export const SheetTrigger = DialogTrigger
export const SheetClose = DialogClose
export const SheetTitle = DialogTitle
export const SheetDescription = DialogDescription
export const SheetHeader = DrawerHeader
export const SheetFooter = DrawerFooter
export function SheetContent({
  side = 'right',
  children,
  ...props
}: React.ComponentPropsWithoutRef<typeof DialogPrimitive.Content> & {
  side?: 'left' | 'right' | 'bottom'
}) {
  return (
    <DialogSurface
      layout="drawer"
      className={cn(
        'ui-sheet fixed z-50 flex max-h-dvh max-w-none flex-col overflow-hidden rounded-none border-ui-border bg-ui-background p-6 text-ui-foreground shadow-lg outline-none duration-200 sm:max-w-none',
        side === 'left'
          ? 'inset-y-0 left-0 w-[min(37rem,100vw)] translate-x-0 translate-y-0 data-[state=closed]:slide-out-to-left data-[state=open]:slide-in-from-left'
          : side === 'bottom'
            ? 'inset-x-0 bottom-0 top-auto w-full max-h-[85dvh] translate-x-0 translate-y-0 data-[state=closed]:slide-out-to-bottom data-[state=open]:slide-in-from-bottom'
            : 'inset-y-0 right-0 w-[min(37rem,100vw)] translate-x-0 translate-y-0 data-[state=closed]:slide-out-to-right data-[state=open]:slide-in-from-right'
      )}
      {...props}>
      {children}
      <DialogPrimitive.Close
        data-slot="sheet-close"
        className="ui-sheet-close absolute top-4 right-4 rounded-ui-sm opacity-70 ring-offset-ui-background transition-opacity hover:opacity-100 focus-visible:ring-2 focus-visible:ring-ui-ring focus-visible:ring-offset-2 focus-visible:outline-none disabled:pointer-events-none data-[state=open]:bg-ui-accent data-[state=open]:text-ui-muted-foreground"
        aria-label="Close">
        <X size={20} />
      </DialogPrimitive.Close>
    </DialogSurface>
  )
}
