import * as React from 'react'
import { cn } from './utils'
import { X } from 'lucide-react'
import {
  ModalRoot,
  ModalSurface,
  ModalTitle,
  ModalDescription,
  ModalTrigger,
  ModalClose,
  type ModalSurfaceProps
} from './tdesign-modal-compat'
import type { OpenChangeHandler } from './positioning'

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
  return (
    <ModalRoot
      open={open}
      defaultOpen={defaultOpen}
      onOpenChange={onOpenChange}
      modal={modalType !== 'non-modal'}>
      {children}
    </ModalRoot>
  )
}
export function DialogSurface({
  layout = 'centered',
  ...props
}: ModalSurfaceProps & { layout?: 'centered' | 'drawer' }) {
  return <ModalSurface kind={layout === 'drawer' ? 'drawer' : 'dialog'} {...props} />
}
export function DialogTitle({
  action,
  ...props
}: React.ComponentProps<typeof ModalTitle> & { action?: React.ReactNode }) {
  return (
    <div
      data-slot="dialog-title-row"
      className="ui-dialog-title-row flex shrink-0 items-center justify-between gap-4">
      <ModalTitle
        data-slot="dialog-title"
        {...props}
        className={cn('ui-dialog-title m-0 text-lg leading-6 font-semibold', props.className)}
      />
      {action}
    </div>
  )
}
export const DialogDescription = ModalDescription
export const DialogTrigger = ModalTrigger
export const DialogClose = ModalClose
export function DialogBody({ className, ...props }: React.HTMLAttributes<HTMLDivElement>) {
  return (
    <div
      data-slot="dialog-body"
      className={cn('ui-dialog-body flex min-h-0 flex-col gap-4', className)}
      {...props}
    />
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
export function DrawerHeader({ className, ...props }: React.HTMLAttributes<HTMLDivElement>) {
  return (
    <div
      data-slot="drawer-header"
      className={cn('ui-drawer-header shrink-0 p-6 pb-4', className)}
      {...props}
    />
  )
}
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
export const DrawerHeaderTitle = DialogTitle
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
    <ModalRoot open={open} onOpenChange={onOpenChange} modal={modalType !== 'non-modal'}>
      <ModalSurface
        kind="drawer"
        drawerPosition={position === 'start' ? 'left' : position === 'bottom' ? 'bottom' : 'right'}
        drawerSize={
          size === 'small'
            ? '20rem'
            : size === 'large'
              ? 'min(58.75rem, 100vw)'
              : size === 'full'
                ? '100vw'
                : 'min(37rem, 100vw)'
        }
        {...props}
        className={cn('ui-sheet', `ui-sheet-${position}`, `ui-sheet-${size}`, className)}>
        {children}
      </ModalSurface>
    </ModalRoot>
  )
}
export function Sheet({
  children,
  open,
  defaultOpen,
  modal,
  onOpenChange
}: {
  children?: React.ReactNode
  open?: boolean
  defaultOpen?: boolean
  modal?: boolean
  onOpenChange?: (open: boolean) => void
}) {
  return (
    <ModalRoot
      open={open}
      defaultOpen={defaultOpen}
      modal={modal}
      onOpenChange={(_, data) => onOpenChange?.(data.open)}>
      {children}
    </ModalRoot>
  )
}
export const SheetTrigger = ModalTrigger
export const SheetClose = ModalClose
export const SheetTitle = ModalTitle
export const SheetDescription = ModalDescription
export const SheetHeader = DrawerHeader
export const SheetFooter = DrawerFooter
export function SheetContent({
  side = 'right',
  ...props
}: ModalSurfaceProps & { side?: 'left' | 'right' | 'bottom' }) {
  return (
    <ModalSurface
      kind="drawer"
      drawerPosition={side}
      {...props}
      className={cn(
        'ui-sheet',
        `ui-sheet-${side === 'left' ? 'start' : side === 'right' ? 'end' : 'bottom'}`,
        props.className
      )}>
      {props.children}
      <ModalClose className="ui-sheet-close absolute top-4 right-4" aria-label="Close">
        <X size={20} />
      </ModalClose>
    </ModalSurface>
  )
}
