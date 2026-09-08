import * as React from 'react'
import { cn } from './utils'
import { usePortalContainer } from './portal'
import * as MenuPrimitive from '@radix-ui/react-dropdown-menu'
import { Check } from 'lucide-react'
import {
  PositionContext,
  positionProps,
  type Position,
  type OpenChangeHandler
} from './positioning'

interface CheckedChangeData {
  name: string
  checkedItems: string[]
}
const MenuCheckContext = React.createContext<{
  checkedValues: Record<string, string[]>
  onCheckedValueChange?: (event: Event, data: CheckedChangeData) => void
}>({ checkedValues: {} })
export function Menu({
  children,
  open,
  defaultOpen,
  onOpenChange,
  positioning,
  checkedValues = {},
  onCheckedValueChange
}: {
  children: React.ReactNode
  open?: boolean
  defaultOpen?: boolean
  onOpenChange?: OpenChangeHandler
  positioning?: Position
  checkedValues?: Record<string, string[]>
  onCheckedValueChange?: (event: Event, data: CheckedChangeData) => void
}) {
  return (
    <PositionContext.Provider value={positioning}>
      <MenuCheckContext.Provider value={{ checkedValues, onCheckedValueChange }}>
        <MenuPrimitive.Root
          data-slot="menu"
          open={open}
          defaultOpen={defaultOpen}
          onOpenChange={next => onOpenChange?.(new Event('change'), { open: next })}>
          {children}
        </MenuPrimitive.Root>
      </MenuCheckContext.Provider>
    </PositionContext.Provider>
  )
}
export function MenuTrigger({
  children,
  disableButtonEnhancement: _disableButtonEnhancement,
  ...props
}: React.ComponentPropsWithoutRef<typeof MenuPrimitive.Trigger> & {
  disableButtonEnhancement?: boolean
}) {
  return (
    <MenuPrimitive.Trigger data-slot="menu-trigger" asChild {...props}>
      {children}
    </MenuPrimitive.Trigger>
  )
}
export function MenuPopover({
  className,
  ...props
}: React.ComponentPropsWithoutRef<typeof MenuPrimitive.Content>) {
  const position = React.useContext(PositionContext)
  return (
    <MenuPrimitive.Portal container={usePortalContainer()}>
      <MenuPrimitive.Content
        data-slot="menu-content"
        {...positionProps(position)}
        collisionPadding={12}
        {...props}
        className={cn(
          'ui-menu z-50 max-h-[var(--radix-dropdown-menu-content-available-height)] min-w-32 max-w-[calc(100vw-1.5rem)] origin-[var(--radix-dropdown-menu-content-transform-origin)] overflow-x-hidden overflow-y-auto rounded-ui-md border border-ui-border bg-ui-popover p-1 text-sm text-ui-popover-foreground shadow-md outline-none data-[side=bottom]:slide-in-from-top-2 data-[side=left]:slide-in-from-right-2 data-[side=right]:slide-in-from-left-2 data-[side=top]:slide-in-from-bottom-2 data-[state=closed]:animate-out data-[state=closed]:fade-out-0 data-[state=closed]:zoom-out-95 data-[state=open]:animate-in data-[state=open]:fade-in-0 data-[state=open]:zoom-in-95',
          className
        )}
      />
    </MenuPrimitive.Portal>
  )
}
export function MenuList({ className, ...props }: React.HTMLAttributes<HTMLDivElement>) {
  return (
    <div data-slot="menu-list" className={cn('ui-menu-list flex flex-col', className)} {...props} />
  )
}
export function MenuItem({
  icon,
  secondaryContent,
  className,
  children,
  ...props
}: React.ComponentPropsWithoutRef<typeof MenuPrimitive.Item> & {
  icon?: React.ReactNode
  secondaryContent?: React.ReactNode
}) {
  return (
    <MenuPrimitive.Item
      data-slot="menu-item"
      className={cn(
        'ui-menu-item relative flex cursor-default items-center gap-2 rounded-ui-sm px-2 py-1.5 text-sm outline-none select-none focus:bg-ui-accent focus:text-ui-accent-foreground data-[highlighted]:bg-ui-accent data-[highlighted]:text-ui-accent-foreground data-[disabled]:pointer-events-none data-[disabled]:opacity-50 [&_svg]:pointer-events-none [&_svg]:size-4 [&_svg]:shrink-0 [&_svg]:text-ui-muted-foreground',
        className
      )}
      {...props}>
      {icon ? (
        <span
          data-slot="menu-icon"
          className="ui-menu-icon inline-flex size-5 shrink-0 items-center justify-center">
          {icon}
        </span>
      ) : null}
      <span data-slot="menu-label" className="ui-menu-label min-w-0 flex-1">
        {children}
      </span>
      {secondaryContent}
    </MenuPrimitive.Item>
  )
}
export function MenuItemRadio({
  name,
  value,
  icon,
  secondaryContent,
  className,
  children,
  ...props
}: Omit<React.ComponentPropsWithoutRef<typeof MenuPrimitive.RadioItem>, 'value'> & {
  name: string
  value: string
  icon?: React.ReactNode
  secondaryContent?: React.ReactNode
}) {
  const { checkedValues, onCheckedValueChange } = React.useContext(MenuCheckContext)
  return (
    <MenuPrimitive.RadioGroup
      data-slot="menu-radio-group"
      value={checkedValues[name]?.[0]}
      onValueChange={next =>
        onCheckedValueChange?.(new Event('change'), { name, checkedItems: [next] })
      }>
      <MenuPrimitive.RadioItem
        data-slot="menu-radio-item"
        value={value}
        className={cn(
          'ui-menu-item relative flex cursor-default items-center gap-2 rounded-ui-sm py-1.5 pr-2 pl-8 text-sm outline-none select-none focus:bg-ui-accent focus:text-ui-accent-foreground data-[highlighted]:bg-ui-accent data-[highlighted]:text-ui-accent-foreground data-[disabled]:pointer-events-none data-[disabled]:opacity-50 [&_svg]:pointer-events-none [&_svg]:size-4 [&_svg]:shrink-0',
          className
        )}
        {...props}>
        <span
          data-slot="menu-item-indicator"
          className="ui-menu-indicator pointer-events-none absolute left-2 flex size-3.5 items-center justify-center">
          <MenuPrimitive.ItemIndicator>
            <Check size={14} />
          </MenuPrimitive.ItemIndicator>
        </span>
        {icon ? (
          <span
            data-slot="menu-icon"
            className="ui-menu-icon inline-flex size-5 shrink-0 items-center justify-center">
            {icon}
          </span>
        ) : null}
        <span data-slot="menu-label" className="ui-menu-label min-w-0 flex-1">
          {children}
        </span>
        {secondaryContent ? (
          <span
            data-slot="menu-secondary"
            className="ui-menu-secondary ml-auto text-xs text-ui-muted-foreground">
            {secondaryContent}
          </span>
        ) : null}
      </MenuPrimitive.RadioItem>
    </MenuPrimitive.RadioGroup>
  )
}
export function MenuGroup(props: React.ComponentPropsWithoutRef<typeof MenuPrimitive.Group>) {
  return <MenuPrimitive.Group data-slot="menu-group" {...props} />
}
export function MenuGroupHeader({
  className,
  ...props
}: React.ComponentPropsWithoutRef<typeof MenuPrimitive.Label>) {
  return (
    <MenuPrimitive.Label
      data-slot="menu-label"
      className={cn(
        'ui-menu-label-heading px-2 py-1.5 text-sm font-medium text-ui-muted-foreground',
        className
      )}
      {...props}
    />
  )
}
export function MenuDivider({
  className,
  ...props
}: React.ComponentPropsWithoutRef<typeof MenuPrimitive.Separator>) {
  return (
    <MenuPrimitive.Separator
      data-slot="menu-separator"
      className={cn('ui-menu-divider -mx-1 my-1 h-px bg-ui-border', className)}
      {...props}
    />
  )
}
