import * as React from 'react'
import { cn } from './utils'
import { usePortalContainer } from './portal'
import * as TooltipPrimitive from '@radix-ui/react-tooltip'
import { positionProps, type Position } from './positioning'

export function Tooltip({
  children,
  content,
  relationship = 'description',
  positioning,
  showDelay = 350
}: {
  children: React.ReactElement
  content: React.ReactNode | { children?: React.ReactNode; className?: string }
  relationship?: 'label' | 'description' | 'inaccessible'
  positioning?: Position
  showDelay?: number
  hideDelay?: number
  withArrow?: boolean
}) {
  const slot =
    content &&
    typeof content === 'object' &&
    !React.isValidElement(content) &&
    'children' in content
      ? content
      : null
  const body = slot ? slot.children : (content as React.ReactNode)
  return (
    <TooltipPrimitive.Provider data-slot="tooltip-provider" delayDuration={showDelay}>
      <TooltipPrimitive.Root data-slot="tooltip">
        <TooltipPrimitive.Trigger data-slot="tooltip-trigger" asChild>
          {relationship === 'label' && typeof content === 'string'
            ? React.cloneElement(children as React.ReactElement<{ 'aria-label'?: string }>, {
                'aria-label': content
              })
            : children}
        </TooltipPrimitive.Trigger>
        <TooltipPrimitive.Portal container={usePortalContainer()}>
          <TooltipPrimitive.Content
            data-slot="tooltip-content"
            className={cn(
              'ui-tooltip z-50 w-fit max-w-[min(22.5rem,calc(100vw-1.5rem))] origin-[var(--radix-tooltip-content-transform-origin)] rounded-ui-md bg-ui-foreground px-3 py-1.5 text-xs text-balance text-ui-background shadow-md outline-none data-[side=bottom]:slide-in-from-top-2 data-[side=left]:slide-in-from-right-2 data-[side=right]:slide-in-from-left-2 data-[side=top]:slide-in-from-bottom-2 data-[state=closed]:animate-out data-[state=closed]:fade-out-0 data-[state=closed]:zoom-out-95 data-[state=open]:animate-in data-[state=open]:fade-in-0 data-[state=open]:zoom-in-95',
              slot?.className
            )}
            {...positionProps(positioning)}
            collisionPadding={12}>
            {body}
            <TooltipPrimitive.Arrow
              data-slot="tooltip-arrow"
              className="ui-tooltip-arrow z-50 size-2.5 translate-y-[calc(-50%_-_2px)] rotate-45 rounded-[2px] bg-ui-foreground fill-ui-foreground"
            />
          </TooltipPrimitive.Content>
        </TooltipPrimitive.Portal>
      </TooltipPrimitive.Root>
    </TooltipPrimitive.Provider>
  )
}
