import * as React from 'react'
import { cn } from './utils'
import { usePortalContainer } from './portal'
import * as PopoverPrimitive from '@radix-ui/react-popover'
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
