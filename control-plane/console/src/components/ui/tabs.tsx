import * as React from 'react'
import * as TabsPrimitive from '@radix-ui/react-tabs'
import { Tabs as TDesignTabs } from 'tdesign-react/cjs/tabs/index.js'
import { cva, type VariantProps } from 'class-variance-authority'
import { cn } from './utils'

function Tabs({
  className,
  orientation = 'horizontal',
  ...props
}: React.ComponentProps<typeof TabsPrimitive.Root>) {
  return (
    <TabsPrimitive.Root
      data-slot="tabs"
      data-orientation={orientation}
      orientation={orientation}
      className={cn('group/tabs flex gap-2 data-[orientation=horizontal]:flex-col', className)}
      {...props}
    />
  )
}

export const tabsListVariants = cva(
  'ui-tabs-list group/tabs-list inline-flex w-fit max-w-full items-center justify-center rounded-ui-lg p-[3px] text-ui-muted-foreground group-data-[orientation=horizontal]/tabs:h-9 group-data-[orientation=vertical]/tabs:h-fit group-data-[orientation=vertical]/tabs:flex-col data-[variant=line]:rounded-none',
  {
    variants: {
      variant: {
        default: 'bg-ui-muted',
        line: 'gap-1 bg-transparent'
      }
    },
    defaultVariants: {
      variant: 'default'
    }
  }
)

function TabsList({
  className,
  variant = 'default',
  ...props
}: React.ComponentProps<typeof TabsPrimitive.List> & VariantProps<typeof tabsListVariants>) {
  return (
    <TabsPrimitive.List
      data-slot="tabs-list"
      data-variant={variant}
      className={cn(tabsListVariants({ variant }), className)}
      {...props}
    />
  )
}

const tabsTriggerClassName =
  'ui-tab relative inline-flex h-[calc(100%-1px)] flex-1 items-center justify-center gap-1.5 rounded-ui-md border border-transparent px-2 py-1 text-sm font-medium whitespace-nowrap text-ui-foreground/60 transition-all group-data-[orientation=vertical]/tabs:w-full group-data-[orientation=vertical]/tabs:justify-start hover:text-ui-foreground focus-visible:border-ui-ring focus-visible:ring-[3px] focus-visible:ring-ui-ring/50 focus-visible:outline-1 focus-visible:outline-ui-ring disabled:pointer-events-none disabled:opacity-50 group-data-[variant=default]/tabs-list:data-[state=active]:shadow-sm group-data-[variant=line]/tabs-list:data-[state=active]:shadow-none dark:text-ui-muted-foreground dark:hover:text-ui-foreground [&_svg]:pointer-events-none [&_svg]:shrink-0 [&_svg:not([class*="size-"])]:size-4 group-data-[variant=line]/tabs-list:bg-transparent group-data-[variant=line]/tabs-list:data-[state=active]:bg-transparent dark:group-data-[variant=line]/tabs-list:data-[state=active]:border-transparent dark:group-data-[variant=line]/tabs-list:data-[state=active]:bg-transparent data-[state=active]:bg-ui-background data-[state=active]:text-ui-foreground dark:data-[state=active]:border-ui-input dark:data-[state=active]:bg-ui-input/30 dark:data-[state=active]:text-ui-foreground after:absolute after:bg-ui-foreground after:opacity-0 after:transition-opacity group-data-[orientation=horizontal]/tabs:after:inset-x-0 group-data-[orientation=horizontal]/tabs:after:bottom-[-5px] group-data-[orientation=horizontal]/tabs:after:h-0.5 group-data-[orientation=vertical]/tabs:after:inset-y-0 group-data-[orientation=vertical]/tabs:after:-right-1 group-data-[orientation=vertical]/tabs:after:w-0.5 group-data-[variant=line]/tabs-list:data-[state=active]:after:opacity-100'

function TabsTrigger({ className, ...props }: React.ComponentProps<typeof TabsPrimitive.Trigger>) {
  return (
    <TabsPrimitive.Trigger
      data-slot="tabs-trigger"
      className={cn(tabsTriggerClassName, className)}
      {...props}
    />
  )
}

function TabsContent({ className, ...props }: React.ComponentProps<typeof TabsPrimitive.Content>) {
  return (
    <TabsPrimitive.Content
      data-slot="tabs-content"
      className={cn('flex-1 outline-none', className)}
      {...props}
    />
  )
}

export type SelectTabEvent = Event
export interface SelectTabData {
  value: string | number
}

export function TabList({
  selectedValue,
  defaultSelectedValue,
  onTabSelect,
  className,
  children,
  appearance,
  size,
  vertical,
  ...props
}: React.HTMLAttributes<HTMLDivElement> & {
  selectedValue?: string | number
  defaultSelectedValue?: string | number
  onTabSelect?: (event: SelectTabEvent, data: SelectTabData) => void
  appearance?: 'transparent' | 'subtle'
  size?: 'small' | 'medium' | 'large'
  vertical?: boolean
}) {
  const elements = React.Children.toArray(children)
  if (
    elements.length &&
    elements.every(
      element =>
        React.isValidElement(element) &&
        element.type === Tab &&
        Object.keys(element.props as object).every(key =>
          ['value', 'icon', 'children', 'className', 'disabled'].includes(key)
        )
    )
  ) {
    return (
      <SimpleTabList
        elements={elements as React.ReactElement<React.ComponentProps<typeof Tab>>[]}
        selectedValue={selectedValue}
        defaultSelectedValue={defaultSelectedValue}
        onTabSelect={onTabSelect}
        className={className}
        appearance={appearance}
        size={size}
        vertical={vertical}
        {...props}
      />
    )
  }
  const orientation = vertical ? 'vertical' : 'horizontal'
  const variant = appearance === 'transparent' ? 'line' : 'default'

  return (
    <TabsPrimitive.Root
      data-slot="tabs"
      data-orientation={orientation}
      value={selectedValue === undefined ? undefined : String(selectedValue)}
      defaultValue={defaultSelectedValue === undefined ? undefined : String(defaultSelectedValue)}
      onValueChange={value => onTabSelect?.(new Event('change'), { value })}
      orientation={orientation}
      className="group/tabs flex gap-2 data-[orientation=horizontal]:flex-col">
      <TabsPrimitive.List
        data-slot="tabs-list"
        data-variant={variant}
        data-size={size}
        className={cn(
          tabsListVariants({ variant }),
          size === 'small' && 'h-8 [&_[data-slot=tab]]:h-6 [&_[data-slot=tab]]:py-0',
          size === 'large' && 'h-10 [&_[data-slot=tab]]:px-3',
          className
        )}
        {...props}>
        {children}
      </TabsPrimitive.List>
    </TabsPrimitive.Root>
  )
}

function SimpleTabList({
  elements,
  selectedValue,
  defaultSelectedValue,
  onTabSelect,
  className,
  appearance,
  size,
  vertical,
  ...props
}: React.HTMLAttributes<HTMLDivElement> & {
  elements: React.ReactElement<React.ComponentProps<typeof Tab>>[]
  selectedValue?: string | number
  defaultSelectedValue?: string | number
  onTabSelect?: (event: SelectTabEvent, data: SelectTabData) => void
  appearance?: 'transparent' | 'subtle'
  size?: 'small' | 'medium' | 'large'
  vertical?: boolean
}) {
  const [internal, setInternal] = React.useState(
    defaultSelectedValue === undefined ? undefined : String(defaultSelectedValue)
  )
  const selected = selectedValue === undefined ? internal : String(selectedValue)
  const ref = React.useRef<HTMLDivElement>(null)
  const select = (value: string) => {
    if (value === selected) return
    if (selectedValue === undefined) setInternal(value)
    onTabSelect?.(new Event('change'), { value })
  }
  const tabs = elements.map(element => {
    const { value, icon, children, className: tabClassName, disabled } = element.props
    const tabValue = String(value)
    return {
      value: tabValue,
      disabled,
      label: (
        <button
          type="button"
          role="tab"
          aria-selected={selected === tabValue}
          data-state={selected === tabValue ? 'active' : 'inactive'}
          disabled={disabled}
          tabIndex={
            selected === tabValue ||
            (selected === undefined && element === elements.find(item => !item.props.disabled))
              ? 0
              : -1
          }
          className={cn(tabsTriggerClassName, tabClassName)}
          onClick={event => {
            event.stopPropagation()
            select(tabValue)
          }}
          onKeyDown={event => {
            const previous = vertical ? 'ArrowUp' : 'ArrowLeft'
            const next = vertical ? 'ArrowDown' : 'ArrowRight'
            if (![previous, next, 'Home', 'End'].includes(event.key)) return
            event.preventDefault()
            const enabled = elements.filter(item => !item.props.disabled)
            const current = enabled.findIndex(item => String(item.props.value) === tabValue)
            const index =
              event.key === 'Home'
                ? 0
                : event.key === 'End'
                  ? enabled.length - 1
                  : (current + (event.key === next ? 1 : -1) + enabled.length) % enabled.length
            const nextValue = String(enabled[index].props.value)
            select(nextValue)
            ref.current
              ?.querySelectorAll<HTMLButtonElement>('[role="tab"]')
              [elements.indexOf(enabled[index])]?.focus()
          }}>
          {icon}
          {children}
        </button>
      )
    }
  })
  return (
    <div
      {...props}
      ref={ref}
      role="tablist"
      aria-orientation={vertical ? 'vertical' : 'horizontal'}
      className={className}>
      <TDesignTabs
        value={selected}
        list={tabs}
        placement={vertical ? 'left' : 'top'}
        size={size === 'large' ? 'large' : 'medium'}
        theme={appearance === 'subtle' ? 'card' : 'normal'}
        onChange={value => select(String(value))}
      />
    </div>
  )
}

export function Tab({
  value,
  icon,
  children,
  className,
  ...props
}: Omit<React.ComponentPropsWithoutRef<typeof TabsPrimitive.Trigger>, 'value'> & {
  value: string | number
  icon?: React.ReactNode
}) {
  return (
    <TabsPrimitive.Trigger
      data-slot="tab"
      value={String(value)}
      className={cn(tabsTriggerClassName, className)}
      {...props}>
      {icon}
      {children}
    </TabsPrimitive.Trigger>
  )
}

export { Tabs, TabsList, TabsTrigger, TabsContent }
