import * as React from 'react'
import * as ProgressPrimitive from '@radix-ui/react-progress'
import { Progress as TDesignProgress } from 'tdesign-react'
import { cn } from './utils'

export function ProgressBar({
  value,
  max = 1,
  className,
  thickness = 'medium',
  color = 'brand',
  shape,
  asChild,
  getValueLabel,
  ...props
}: Omit<React.ComponentPropsWithoutRef<typeof ProgressPrimitive.Root>, 'max'> & {
  max?: number
  thickness?: 'medium' | 'large'
  color?: 'brand' | 'success' | 'warning' | 'error'
  shape?: 'rounded' | 'square'
}) {
  const normalizedMax = Number.isFinite(max) && max > 0 ? max : 1
  const validValue = value != null && value >= 0 && value <= normalizedMax ? value : undefined
  const percent = validValue === undefined ? 0 : (validValue / normalizedMax) * 100
  const status = color === 'brand' ? undefined : color
  if (asChild) {
    return (
      <ProgressPrimitive.Root
        {...props}
        asChild
        value={value}
        max={max}
        getValueLabel={getValueLabel}
        data-slot="progress"
        data-thickness={thickness}
        data-color={color}
        data-shape={shape}
        className={cn(
          'ui-progress relative h-2 w-full overflow-hidden rounded-full bg-ui-primary/20',
          className
        )}>
        <ProgressPrimitive.Indicator
          data-slot="progress-indicator"
          className={cn(
            'ui-progress-indicator h-full w-full flex-1 bg-ui-primary transition-all',
            color === 'error' && 'bg-ui-destructive',
            color === 'success' && 'bg-[var(--colorStatusSuccessForeground1)]',
            color === 'warning' && 'bg-[var(--colorStatusWarningForeground1)]'
          )}
          style={{
            transform: validValue === undefined ? undefined : `translateX(-${100 - percent}%)`
          }}
        />
      </ProgressPrimitive.Root>
    )
  }
  return (
    <div
      {...props}
      data-slot="progress"
      data-state={validValue === undefined ? 'indeterminate' : validValue === normalizedMax ? 'complete' : 'loading'}
      data-thickness={thickness}
      data-color={color}
      data-shape={shape}
      role="progressbar"
      aria-valuemin={0}
      aria-valuemax={normalizedMax}
      aria-valuenow={validValue}
      aria-valuetext={
        validValue === undefined ? undefined : getValueLabel?.(validValue, normalizedMax)
      }
      className={cn('ui-progress w-full', className)}>
      <TDesignProgress
        percentage={percent}
        label={false}
        status={status}
        strokeWidth={thickness === 'large' ? 12 : 8}
      />
    </div>
  )
}

export function Progress(props: Omit<React.ComponentProps<typeof ProgressBar>, 'max'>) {
  return <ProgressBar {...props} max={100} />
}
