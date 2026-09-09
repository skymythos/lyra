import * as React from 'react'
import { ChevronDown, ChevronLeft, ChevronRight } from 'lucide-react'
import { DayPicker, getDefaultClassNames, type DayButton } from 'react-day-picker'
import { zhCN, enUS } from 'react-day-picker/locale'
import { useI18n } from '@/i18n/I18nProvider'
import { cn } from './utils'
import './calendar.css'

/** shadcn Calendar DayPicker implementation, preserving arrow keys, month navigation, and localized accessibility text. */
export function Calendar({
  className,
  classNames,
  showOutsideDays = true,
  captionLayout = 'label',
  formatters,
  components,
  ...props
}: React.ComponentProps<typeof DayPicker>) {
  const { locale } = useI18n()
  const defaultClassNames = getDefaultClassNames()

  return (
    <DayPicker
      showOutsideDays={showOutsideDays}
      locale={locale === 'zh' ? zhCN : enUS}
      className={cn(
        'ui-calendar group/calendar w-fit max-w-full bg-ui-background p-3 text-ui-foreground [--cell-size:2rem] [[data-slot=popover-content]_&]:bg-transparent',
        className
      )}
      captionLayout={captionLayout}
      formatters={{
        formatMonthDropdown: date => date.toLocaleString('default', { month: 'short' }),
        ...formatters
      }}
      classNames={{
        root: cn('w-fit', defaultClassNames.root),
        months: cn('relative flex flex-col gap-4 md:flex-row', defaultClassNames.months),
        month: cn('flex w-full flex-col gap-4', defaultClassNames.month),
        nav: cn(
          'absolute inset-x-0 top-0 flex w-full items-center justify-between gap-1',
          defaultClassNames.nav
        ),
        button_previous: cn(
          'flex size-[var(--cell-size)] items-center justify-center rounded-ui-md p-0 text-ui-muted-foreground transition-colors hover:bg-ui-accent hover:text-ui-accent-foreground focus-visible:border-ui-ring focus-visible:ring-[3px] focus-visible:ring-ui-ring/50 focus-visible:outline-none aria-disabled:pointer-events-none aria-disabled:opacity-50',
          defaultClassNames.button_previous
        ),
        button_next: cn(
          'flex size-[var(--cell-size)] items-center justify-center rounded-ui-md p-0 text-ui-muted-foreground transition-colors hover:bg-ui-accent hover:text-ui-accent-foreground focus-visible:border-ui-ring focus-visible:ring-[3px] focus-visible:ring-ui-ring/50 focus-visible:outline-none aria-disabled:pointer-events-none aria-disabled:opacity-50',
          defaultClassNames.button_next
        ),
        month_caption: cn(
          'flex h-[var(--cell-size)] w-full items-center justify-center px-[var(--cell-size)]',
          defaultClassNames.month_caption
        ),
        dropdowns: cn(
          'flex h-[var(--cell-size)] w-full items-center justify-center gap-1.5 text-sm font-medium',
          defaultClassNames.dropdowns
        ),
        dropdown_root: cn(
          'relative rounded-ui-md border border-ui-input shadow-xs has-focus:border-ui-ring has-focus:ring-[3px] has-focus:ring-ui-ring/50',
          defaultClassNames.dropdown_root
        ),
        dropdown: cn('absolute inset-0 bg-ui-popover opacity-0', defaultClassNames.dropdown),
        caption_label: cn(
          'font-medium select-none',
          captionLayout === 'label'
            ? 'text-sm'
            : 'flex h-8 items-center gap-1 rounded-ui-md pr-1 pl-2 text-sm [&>svg]:size-3.5 [&>svg]:text-ui-muted-foreground',
          defaultClassNames.caption_label
        ),
        month_grid: cn('w-full border-collapse', defaultClassNames.month_grid),
        weekdays: cn('flex', defaultClassNames.weekdays),
        weekday: cn(
          'flex-1 rounded-ui-md text-[0.8rem] font-normal text-ui-muted-foreground select-none',
          defaultClassNames.weekday
        ),
        week: cn('mt-2 flex w-full', defaultClassNames.week),
        week_number_header: cn(
          'w-[var(--cell-size)] select-none',
          defaultClassNames.week_number_header
        ),
        week_number: cn(
          'text-[0.8rem] text-ui-muted-foreground select-none',
          defaultClassNames.week_number
        ),
        day: cn(
          'group/day relative aspect-square h-full w-full p-0 text-center select-none [&:last-child[data-selected=true]_button]:rounded-r-ui-md',
          props.showWeekNumber
            ? '[&:nth-child(2)[data-selected=true]_button]:rounded-l-ui-md'
            : '[&:first-child[data-selected=true]_button]:rounded-l-ui-md',
          defaultClassNames.day
        ),
        range_start: cn('rounded-l-ui-md bg-ui-accent', defaultClassNames.range_start),
        range_middle: cn('rounded-none', defaultClassNames.range_middle),
        range_end: cn('rounded-r-ui-md bg-ui-accent', defaultClassNames.range_end),
        today: cn(
          'rounded-ui-md bg-ui-accent text-ui-accent-foreground data-[selected=true]:rounded-none',
          defaultClassNames.today
        ),
        outside: cn(
          'text-ui-muted-foreground aria-selected:text-ui-muted-foreground',
          defaultClassNames.outside
        ),
        disabled: cn('text-ui-muted-foreground opacity-50', defaultClassNames.disabled),
        hidden: cn('invisible', defaultClassNames.hidden),
        ...classNames
      }}
      components={{
        Root: ({ className: rootClassName, rootRef, ...rootProps }) => (
          <div data-slot="calendar" ref={rootRef} className={cn(rootClassName)} {...rootProps} />
        ),
        Chevron: ({ className: chevronClassName, orientation, ...chevronProps }) => {
          if (orientation === 'left') {
            return <ChevronLeft className={cn('size-4', chevronClassName)} {...chevronProps} />
          }
          if (orientation === 'right') {
            return <ChevronRight className={cn('size-4', chevronClassName)} {...chevronProps} />
          }
          return <ChevronDown className={cn('size-4', chevronClassName)} {...chevronProps} />
        },
        DayButton: CalendarDayButton,
        WeekNumber: ({ children, ...weekNumberProps }) => (
          <td {...weekNumberProps}>
            <div className="flex size-[var(--cell-size)] items-center justify-center text-center">
              {children}
            </div>
          </td>
        ),
        ...components
      }}
      {...props}
    />
  )
}

export function CalendarDayButton({
  className,
  day,
  modifiers,
  ...props
}: React.ComponentProps<typeof DayButton>) {
  const defaultClassNames = getDefaultClassNames()
  const ref = React.useRef<HTMLButtonElement>(null)

  React.useEffect(() => {
    if (modifiers.focused) ref.current?.focus()
  }, [modifiers.focused])

  return (
    <button
      ref={ref}
      data-slot="calendar-day-button"
      data-day={day.date.toLocaleDateString()}
      data-selected-single={
        modifiers.selected &&
        !modifiers.range_start &&
        !modifiers.range_end &&
        !modifiers.range_middle
      }
      data-range-start={modifiers.range_start}
      data-range-end={modifiers.range_end}
      data-range-middle={modifiers.range_middle}
      className={cn(
        'flex aspect-square size-auto w-full min-w-[var(--cell-size)] flex-col items-center justify-center gap-1 rounded-ui-md leading-none font-normal transition-colors hover:bg-ui-accent hover:text-ui-accent-foreground focus-visible:relative focus-visible:z-10 focus-visible:border-ui-ring focus-visible:ring-[3px] focus-visible:ring-ui-ring/50 focus-visible:outline-none data-[range-end=true]:rounded-ui-md data-[range-end=true]:rounded-r-ui-md data-[range-end=true]:bg-ui-primary data-[range-end=true]:text-ui-primary-foreground data-[range-middle=true]:rounded-none data-[range-middle=true]:bg-ui-accent data-[range-middle=true]:text-ui-accent-foreground data-[range-start=true]:rounded-ui-md data-[range-start=true]:rounded-l-ui-md data-[range-start=true]:bg-ui-primary data-[range-start=true]:text-ui-primary-foreground data-[selected-single=true]:bg-ui-primary data-[selected-single=true]:text-ui-primary-foreground [&>span]:text-xs [&>span]:opacity-70',
        defaultClassNames.day,
        className
      )}
      {...props}
    />
  )
}
