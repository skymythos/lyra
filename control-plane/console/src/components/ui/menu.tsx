import * as React from 'react'
import { cn } from './utils'
import { usePortalContainer } from './portal'
import * as MenuPrimitive from '@radix-ui/react-dropdown-menu'
import { Popup } from 'tdesign-react/cjs/popup/index.js'
import { OverlayBoundary, canDismissOnDocument, useOverlayDismissal } from './overlay-boundary'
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
const SimpleMenuContext = React.createContext<{
  close: () => void
  checkedValues: Record<string, string[]>
  onCheckedValueChange?: (event: Event, data: CheckedChangeData) => void
} | null>(null)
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
  const parts = React.Children.toArray(children)
  const trigger = parts.find(part => React.isValidElement(part) && part.type === MenuTrigger)
  const popover = parts.find(part => React.isValidElement(part) && part.type === MenuPopover)
  const popoverChildren = React.isValidElement(popover)
    ? React.Children.toArray((popover.props as { children?: React.ReactNode }).children)
    : []
  const list = popoverChildren.find(child => React.isValidElement(child) && child.type === MenuList)
  const simpleStructure =
    popoverChildren.length === 1 &&
    React.isValidElement(popoverChildren[0]) &&
    popoverChildren[0].type === MenuList
  const accountStructure =
    popoverChildren.length === 3 &&
    React.isValidElement(popoverChildren[0]) &&
    popoverChildren[0].type === 'div' &&
    Object.keys(popoverChildren[0].props as object).every(
      key => key === 'children' || key === 'className'
    ) &&
    React.isValidElement(popoverChildren[1]) &&
    popoverChildren[1].type === MenuDivider &&
    React.isValidElement(popoverChildren[2]) &&
    popoverChildren[2].type === MenuList
  const items = React.isValidElement(list)
    ? React.Children.toArray((list.props as { children?: React.ReactNode }).children)
    : []
  if (
    parts.length === 2 &&
    React.isValidElement(trigger) &&
    React.isValidElement(popover) &&
    Object.keys(trigger.props as object).every(key =>
      ['children', 'asChild', 'disableButtonEnhancement'].includes(key)
    ) &&
    Object.keys(popover.props as object).every(key => key === 'children' || key === 'className') &&
    (simpleStructure || accountStructure) &&
    React.isValidElement(list) &&
    popoverChildren.filter(child => React.isValidElement(child) && child.type === MenuList)
      .length === 1 &&
    items.every(
      item =>
        React.isValidElement(item) &&
        (item.type === MenuItem || item.type === MenuItemRadio || item.type === MenuDivider) &&
        Object.keys(item.props as object).every(key =>
          [
            'children',
            'icon',
            'secondaryContent',
            'onClick',
            'onSelect',
            'disabled',
            'className',
            'style',
            'name',
            'value'
          ].includes(key)
        )
    )
  ) {
    return (
      <SimpleMenu
        trigger={trigger}
        popover={popover}
        open={open}
        defaultOpen={defaultOpen}
        onOpenChange={onOpenChange}
        positioning={positioning}
        checkedValues={checkedValues}
        onCheckedValueChange={onCheckedValueChange}
      />
    )
  }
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
function SimpleMenu({
  trigger,
  popover,
  open,
  defaultOpen,
  onOpenChange,
  positioning,
  checkedValues,
  onCheckedValueChange
}: {
  trigger: React.ReactElement
  popover: React.ReactElement
  open?: boolean
  defaultOpen?: boolean
  onOpenChange?: OpenChangeHandler
  positioning?: Position
  checkedValues: Record<string, string[]>
  onCheckedValueChange?: (event: Event, data: CheckedChangeData) => void
}) {
  const container = usePortalContainer()
  const [internal, setInternal] = React.useState(defaultOpen ?? false)
  const visible = open ?? internal
  const menuId = React.useId()
  const visibleRef = React.useRef(visible)
  visibleRef.current = visible
  const [overlayId] = React.useState(() => Symbol('menu'))
  const contentRef = React.useRef<HTMLDivElement>(null)
  const focusLast = React.useRef(false)
  const setContentRef = React.useCallback((node: HTMLDivElement | null) => {
    contentRef.current = node
    if (node)
      setTimeout(() => {
        if (
          node.isConnected &&
          (document.activeElement === document.body ||
            document.activeElement === triggerRef.current)
        ) {
          const items = node.querySelectorAll<HTMLElement>(
            ':is([role="menuitem"],[role="menuitemradio"]):not([aria-disabled="true"])'
          )
          items[focusLast.current ? items.length - 1 : 0]?.focus()
        }
      }, 150)
  }, [])
  const triggerRef = React.useRef<HTMLElement | null>(null)
  const search = React.useRef('')
  const searchTimer = React.useRef<ReturnType<typeof setTimeout> | undefined>(undefined)
  const position = positionProps(positioning)
  const side = position.side
  const placement =
    position.align === 'center'
      ? side
      : `${side}-${side === 'left' || side === 'right' ? (position.align === 'start' ? 'top' : 'bottom') : position.align === 'start' ? 'left' : 'right'}`
  const change = (next: boolean, restore = false) => {
    if (next === visibleRef.current) return
    visibleRef.current = next
    if (next) triggerRef.current = document.activeElement as HTMLElement | null
    if (open === undefined) setInternal(next)
    onOpenChange?.(new Event('change'), { open: next })
    if (!next && restore)
      setTimeout(() => {
        if (!document.activeElement || document.activeElement === document.body)
          triggerRef.current?.focus()
      }, 0)
  }
  useOverlayDismissal(
    visible,
    overlayId,
    () => triggerRef.current,
    reason => change(false, reason === 'escape')
  )
  React.useEffect(() => () => clearTimeout(searchTimer.current), [])
  const triggerChild = React.Children.only(
    (trigger.props as { children: React.ReactNode }).children
  ) as React.ReactElement<React.HTMLAttributes<HTMLElement>>
  const target = React.cloneElement(triggerChild, {
    id: triggerChild.props.id ?? `${menuId}-trigger`,
    'aria-haspopup': 'menu',
    'aria-expanded': visible,
    'aria-controls': visible ? menuId : undefined,
    onKeyDown: event => {
      triggerChild.props.onKeyDown?.(event)
      if (!event.defaultPrevented && (event.key === 'ArrowDown' || event.key === 'ArrowUp')) {
        event.preventDefault()
        focusLast.current = event.key === 'ArrowUp'
        change(true)
      }
    }
  })
  const content = (popover.props as { children?: React.ReactNode }).children
  return (
    <SimpleMenuContext.Provider
      value={{ close: () => change(false, true), checkedValues, onCheckedValueChange }}>
      <Popup
        visible={visible}
        destroyOnClose
        trigger="click"
        onVisibleChange={(next, context) => {
          if (!next && context.trigger === 'document' && !canDismissOnDocument(overlayId)) return
          if (next) focusLast.current = false
          change(next)
        }}
        placement={placement as React.ComponentProps<typeof Popup>['placement']}
        attach={node => container ?? node?.closest('[data-slot="dialog-content"]') ?? document.body}
        popperOptions={{
          modifiers: [
            {
              name: 'offset',
              options: { offset: [position.alignOffset ?? 0, position.sideOffset] }
            }
          ]
        }}
        content={
          <OverlayBoundary active={visible} id={overlayId}>
            <div
              role="menu"
              id={menuId}
              aria-labelledby={triggerChild.props.id ?? `${menuId}-trigger`}
              ref={setContentRef}
              className={cn(
                'ui-menu min-w-32 max-w-[calc(100vw-1.5rem)] rounded-ui-md border border-ui-border bg-ui-popover p-1 text-sm text-ui-popover-foreground shadow-md',
                (popover.props as { className?: string }).className
              )}
              onKeyDown={event => {
                const items = Array.from(
                  contentRef.current?.querySelectorAll<HTMLElement>(
                    ':is([role="menuitem"],[role="menuitemradio"]):not([aria-disabled="true"])'
                  ) ?? []
                )
                if (!items.length) return
                if (
                  event.key.length === 1 &&
                  event.key !== ' ' &&
                  !event.ctrlKey &&
                  !event.metaKey &&
                  !event.altKey
                ) {
                  search.current += event.key.toLocaleLowerCase()
                  clearTimeout(searchTimer.current)
                  searchTimer.current = setTimeout(() => {
                    search.current = ''
                  }, 700)
                  const repeated = [...search.current].every(
                    character => character === search.current[0]
                  )
                  const query = repeated ? search.current[0] : search.current
                  const current = items.indexOf(document.activeElement as HTMLElement)
                  const ordered = repeated
                    ? [...items.slice(current + 1), ...items.slice(0, current + 1)]
                    : items
                  const match = ordered.find(item =>
                    item.textContent?.trim().toLocaleLowerCase().startsWith(query)
                  )
                  match?.focus()
                  return
                }
                if (!['ArrowDown', 'ArrowUp', 'Home', 'End'].includes(event.key)) return
                event.preventDefault()
                const current = items.indexOf(document.activeElement as HTMLElement)
                const index =
                  event.key === 'Home'
                    ? 0
                    : event.key === 'End'
                      ? items.length - 1
                      : (current + (event.key === 'ArrowDown' ? 1 : -1) + items.length) %
                        items.length
                items[index].focus()
              }}>
              {content}
            </div>
          </OverlayBoundary>
        }>
        {target}
      </Popup>
    </SimpleMenuContext.Provider>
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
  const simple = React.useContext(SimpleMenuContext)
  if (simple) {
    const { disabled, onSelect, onClick, ...domProps } = props
    return (
      <div
        {...domProps}
        role="menuitem"
        tabIndex={-1}
        aria-disabled={disabled || undefined}
        data-slot="menu-item"
        className={cn(
          'ui-menu-item flex cursor-default items-center gap-2 rounded-ui-sm px-2 py-1.5 text-sm outline-none focus:bg-ui-accent focus:text-ui-accent-foreground [&_svg]:pointer-events-none [&_svg]:size-4 [&_svg]:shrink-0 [&_svg]:text-ui-muted-foreground',
          disabled && 'opacity-50',
          className
        )}
        onMouseMove={event => {
          if (!disabled) event.currentTarget.focus()
        }}
        onClick={event => {
          if (disabled) return
          onClick?.(event)
          if (event.defaultPrevented) return
          const selection = new Event('select', { cancelable: true })
          onSelect?.(selection)
          if (!selection.defaultPrevented) simple.close()
        }}
        onKeyDown={event => {
          domProps.onKeyDown?.(event)
          if (!event.defaultPrevented && (event.key === 'Enter' || event.key === ' ')) {
            event.preventDefault()
            event.currentTarget.click()
          }
        }}>
        {icon ? (
          <span
            data-slot="menu-icon"
            className="ui-menu-icon inline-flex size-5 shrink-0 items-center justify-center">
            {icon}
          </span>
        ) : null}
        <span className="min-w-0 flex-1">{children}</span>
        {secondaryContent}
      </div>
    )
  }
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
  const simple = React.useContext(SimpleMenuContext)
  if (simple) {
    const checked = simple.checkedValues[name]?.includes(value) ?? false
    const { disabled, onClick, onSelect, ...domProps } = props
    return (
      <div
        {...domProps}
        role="menuitemradio"
        aria-checked={checked}
        aria-disabled={disabled || undefined}
        tabIndex={-1}
        data-slot="menu-radio-item"
        className={cn(
          'ui-menu-item relative flex cursor-default items-center gap-2 rounded-ui-sm py-1.5 pr-2 pl-8 text-sm outline-none select-none focus:bg-ui-accent focus:text-ui-accent-foreground [&_svg]:pointer-events-none [&_svg]:size-4 [&_svg]:shrink-0',
          disabled && 'opacity-50',
          className
        )}
        onMouseMove={event => {
          if (!disabled) event.currentTarget.focus()
        }}
        onClick={event => {
          if (disabled) return
          onClick?.(event)
          if (event.defaultPrevented) return
          const selection = new Event('select', { cancelable: true })
          onSelect?.(selection)
          if (selection.defaultPrevented) return
          if (!checked)
            simple.onCheckedValueChange?.(new Event('change'), { name, checkedItems: [value] })
          simple.close()
        }}
        onKeyDown={event => {
          domProps.onKeyDown?.(event)
          if (!event.defaultPrevented && (event.key === 'Enter' || event.key === ' ')) {
            event.preventDefault()
            event.currentTarget.click()
          }
        }}>
        <span
          data-slot="menu-item-indicator"
          className="ui-menu-indicator pointer-events-none absolute left-2 flex size-3.5 items-center justify-center">
          {checked ? <Check size={14} /> : null}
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
      </div>
    )
  }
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
  const simple = React.useContext(SimpleMenuContext)
  if (simple)
    return (
      <div
        {...props}
        role="separator"
        data-slot="menu-separator"
        className={cn('ui-menu-divider -mx-1 my-1 h-px bg-ui-border', className)}
      />
    )
  return (
    <MenuPrimitive.Separator
      data-slot="menu-separator"
      className={cn('ui-menu-divider -mx-1 my-1 h-px bg-ui-border', className)}
      {...props}
    />
  )
}
