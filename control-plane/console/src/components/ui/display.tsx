import * as React from 'react'
import { X } from 'lucide-react'
import { Loading } from 'tdesign-react'
import { cn } from './utils'
import { Card as ShadcnCard } from './card'
import { Badge as ShadcnBadge } from './badge'
import { Skeleton as ShadcnSkeleton } from './skeleton'

export interface TextProps extends React.HTMLAttributes<HTMLElement> {
  as?: 'span' | 'p' | 'div' | 'h1' | 'h2' | 'h3' | 'h4' | 'strong' | 'label'
  size?: 100 | 200 | 300 | 400 | 500 | 600 | 700 | 800 | 900 | 1000
  weight?: 'regular' | 'medium' | 'semibold' | 'bold'
  block?: boolean
  truncate?: boolean
  wrap?: boolean
  align?: 'start' | 'center' | 'end' | 'justify'
  font?: 'base' | 'numeric' | 'monospace'
}
export function Text({
  as: Component = 'span',
  size = 300,
  weight,
  block,
  truncate,
  wrap,
  align,
  font,
  className,
  style,
  ...props
}: TextProps) {
  return (
    <Component
      className={cn(
        'ui-text',
        block && 'block',
        truncate && 'truncate',
        wrap === false && 'whitespace-nowrap',
        className
      )}
      data-size={size}
      data-weight={weight}
      style={{
        textAlign: align,
        fontFamily: font === 'monospace' ? 'var(--font-mono)' : undefined,
        ...style
      }}
      {...props}
    />
  )
}
export function Card({
  className,
  appearance,
  orientation: _orientation,
  size: _size,
  ...props
}: React.ComponentPropsWithRef<'div'> & {
  appearance?: 'filled' | 'filled-alternative' | 'outline' | 'subtle'
  orientation?: 'horizontal' | 'vertical'
  size?: 'small' | 'medium' | 'large'
}) {
  return (
    <ShadcnCard
      className={cn(
        'ui-card px-6',
        appearance === 'subtle' && 'border-transparent bg-transparent shadow-none',
        className
      )}
      {...props}
    />
  )
}
export function Badge({
  className,
  appearance = 'filled',
  color = 'brand',
  size = 'medium',
  shape,
  icon,
  children,
  ...props
}: Omit<React.HTMLAttributes<HTMLSpanElement>, 'color'> & {
  appearance?: 'filled' | 'tint' | 'outline' | 'ghost'
  color?:
    'brand' | 'danger' | 'important' | 'informative' | 'severe' | 'subtle' | 'success' | 'warning'
  size?: 'tiny' | 'extra-small' | 'small' | 'medium' | 'large' | 'extra-large'
  shape?: 'rounded' | 'circular' | 'square'
  icon?: React.ReactNode
}) {
  return (
    <ShadcnBadge
      variant={
        appearance === 'outline'
          ? 'outline'
          : appearance === 'ghost'
            ? 'ghost'
            : color === 'subtle' || color === 'informative' || appearance === 'tint'
              ? 'secondary'
              : 'default'
      }
      className={cn(
        'ui-badge',
        color === 'success' &&
          'bg-[var(--colorStatusSuccessBackground1)] text-[var(--colorStatusSuccessForeground1)]',
        (color === 'danger' || color === 'severe') && 'bg-ui-destructive/10 text-ui-destructive',
        color === 'warning' &&
          'bg-[var(--colorStatusWarningBackground1)] text-[var(--colorStatusWarningForeground1)]',
        size === 'tiny' && 'size-1.5 min-w-0 p-0',
        shape === 'square' && 'rounded-none',
        className
      )}
      data-appearance={appearance}
      data-color={color}
      data-size={size}
      {...props}>
      {icon}
      {children}
    </ShadcnBadge>
  )
}
export function MessageBar({
  className,
  intent = 'info',
  shape: _shape,
  layout: _layout,
  ...props
}: React.HTMLAttributes<HTMLDivElement> & {
  intent?: 'info' | 'success' | 'warning' | 'error'
  shape?: 'rounded' | 'square'
  layout?: 'singleline' | 'multiline'
}) {
  return (
    <div
      role={intent === 'error' ? 'alert' : 'status'}
      className={cn(
        'ui-messagebar relative flex w-full items-start gap-3 rounded-ui-lg border border-ui-border bg-ui-card px-4 py-3 text-sm text-ui-card-foreground',
        intent === 'error' && 'text-ui-destructive',
        className
      )}
      data-intent={intent}
      {...props}
    />
  )
}
export function MessageBarBody({ className, ...props }: React.HTMLAttributes<HTMLDivElement>) {
  return (
    <div
      className={cn('ui-messagebar-body min-w-0 flex-1 text-sm leading-relaxed', className)}
      {...props}
    />
  )
}
export function MessageBarActions({ className, ...props }: React.HTMLAttributes<HTMLDivElement>) {
  return (
    <div className={cn('ui-messagebar-actions flex items-center gap-2', className)} {...props} />
  )
}
export function Spinner({
  label,
  size = 'medium',
  className,
  ...props
}: React.HTMLAttributes<HTMLDivElement> & {
  label?: React.ReactNode
  size?:
    'extra-tiny' | 'tiny' | 'extra-small' | 'small' | 'medium' | 'large' | 'extra-large' | 'huge'
}) {
  return (
    <div
      role="status"
      aria-live="polite"
      className={cn('ui-spinner', className)}
      data-size={size}
      {...props}>
      <Loading aria-hidden inheritColor size={size === 'large' || size === 'extra-large' || size === 'huge' ? 'large' : 'small'} />
      {label ? <span>{label}</span> : <span className="sr-only">Loading</span>}
    </div>
  )
}
export function Skeleton({ className, ...props }: React.HTMLAttributes<HTMLDivElement>) {
  return (
    <ShadcnSkeleton
      aria-hidden="true"
      className={cn('ui-skeleton min-h-3', className)}
      {...props}
    />
  )
}
export function Table({
  className,
  size,
  noNativeElements: _noNativeElements,
  sortable: _sortable,
  ...props
}: React.TableHTMLAttributes<HTMLTableElement> & {
  size?: 'extra-small' | 'small' | 'medium'
  noNativeElements?: boolean
  sortable?: boolean
}) {
  return (
    <table
      data-slot="table"
      className={cn('ui-table w-full caption-bottom text-sm text-ui-foreground', className)}
      data-size={size}
      {...props}
    />
  )
}
export function TableHeader(props: React.HTMLAttributes<HTMLTableSectionElement>) {
  return <thead data-slot="table-header" {...props} />
}
export function TableBody(props: React.HTMLAttributes<HTMLTableSectionElement>) {
  return <tbody data-slot="table-body" {...props} />
}
export function TableRow({
  className,
  appearance,
  ...props
}: React.HTMLAttributes<HTMLTableRowElement> & { appearance?: 'none' | 'neutral' | 'brand' }) {
  return (
    <tr
      data-slot="table-row"
      className={cn(
        'ui-table-row border-b border-ui-border transition-colors hover:bg-ui-muted/50 data-[state=selected]:bg-ui-muted',
        className
      )}
      data-appearance={appearance}
      {...props}
    />
  )
}
export function TableCell({ className, ...props }: React.TdHTMLAttributes<HTMLTableCellElement>) {
  return (
    <td
      data-slot="table-cell"
      className={cn('ui-table-cell p-2 align-middle [&:has([role=checkbox])]:pr-0', className)}
      {...props}
    />
  )
}
export function TableHeaderCell({
  className,
  sortDirection,
  children,
  ...props
}: React.ThHTMLAttributes<HTMLTableCellElement> & { sortDirection?: 'ascending' | 'descending' }) {
  return (
    <th
      scope="col"
      aria-sort={sortDirection}
      data-slot="table-head"
      className={cn(
        'ui-table-header-cell h-10 px-2 text-left align-middle font-medium whitespace-nowrap text-ui-foreground [&:has([role=checkbox])]:pr-0',
        className
      )}
      {...props}>
      {children}
    </th>
  )
}
export function TableCellLayout({
  className,
  media,
  description,
  children,
  ...props
}: React.HTMLAttributes<HTMLDivElement> & {
  media?: React.ReactNode
  description?: React.ReactNode
}) {
  return (
    <div className={cn('ui-table-cell-layout', className)} {...props}>
      {media}
      <div>
        {children}
        {description ? (
          <div className="ui-field-description text-xs text-ui-muted-foreground">{description}</div>
        ) : null}
      </div>
    </div>
  )
}
export function Link({
  className,
  inline: _inline,
  disabled,
  as = 'a',
  ...props
}: React.AnchorHTMLAttributes<HTMLAnchorElement> & {
  inline?: boolean
  disabled?: boolean
  as?: 'a' | 'button'
}) {
  return React.createElement(as, {
    className: cn('ui-link', className),
    'aria-disabled': disabled || undefined,
    type: as === 'button' ? 'button' : undefined,
    ...props
  })
}
const TagDismissContext = React.createContext<
  ((event: Event, data: { value: string }) => void) | undefined
>(undefined)
export function TagGroup({
  className,
  onDismiss,
  children,
  ...props
}: React.HTMLAttributes<HTMLDivElement> & {
  onDismiss?: (event: Event, data: { value: string }) => void
}) {
  return (
    <TagDismissContext.Provider value={onDismiss}>
      <div className={cn('ui-tag-group', className)} {...props}>
        {children}
      </div>
    </TagDismissContext.Provider>
  )
}
export function Tag({
  className,
  size: _size,
  shape: _shape,
  appearance: _appearance,
  dismissible,
  value = '',
  children,
  ...props
}: React.HTMLAttributes<HTMLSpanElement> & {
  size?: 'extra-small' | 'small' | 'medium'
  shape?: 'rounded' | 'circular'
  appearance?: 'filled' | 'outline' | 'brand'
  dismissible?: boolean
  value?: string
}) {
  const dismiss = React.useContext(TagDismissContext)
  return (
    <span className={cn('ui-tag', className)} {...props}>
      {children}
      {dismissible ? (
        <button
          type="button"
          className="ui-tag-dismiss"
          aria-label={typeof children === 'string' ? `Remove ${children}` : 'Remove filter'}
          onClick={event => {
            // Keep the dismiss click from triggering a clickable tag body.
            event.stopPropagation()
            dismiss?.(event.nativeEvent, { value })
          }}>
          <X size={12} />
        </button>
      ) : null}
    </span>
  )
}
export function Avatar({
  name = '',
  size = 32,
  color: _color,
  image,
  className,
  style,
  ...props
}: Omit<React.HTMLAttributes<HTMLSpanElement>, 'color'> & {
  name?: string
  size?: number
  color?: string
  image?: React.ImgHTMLAttributes<HTMLImageElement>
}) {
  return (
    <span
      className={cn('ui-avatar', className)}
      style={{ width: size, height: size, ...style }}
      role="img"
      aria-label={name}
      {...props}>
      {image ? (
        <img {...image} alt={name} />
      ) : (
        name
          .trim()
          .split(/\s+/)
          .slice(0, 2)
          .map(part => part.charAt(0).toUpperCase())
          .join('')
      )}
    </span>
  )
}
