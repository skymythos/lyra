import * as React from 'react'
import * as ProgressPrimitive from '@radix-ui/react-progress'
import { cn } from './utils'

export function ProgressBar({
  value,
  max = 1,
  className,
  thickness = 'medium',
  color = 'brand',
  shape,
  ...props
}: Omit<React.ComponentPropsWithoutRef<typeof ProgressPrimitive.Root>, 'max'> & {
  max?: number
  thickness?: 'medium' | 'large'
  color?: 'brand' | 'success' | 'warning' | 'error'
  shape?: 'rounded' | 'square'
}) {
  const percent = value == null ? undefined : Math.max(0, Math.min(100, (value / max) * 100))
  return (
    <ProgressPrimitive.Root
      data-slot="progress"
      className={cn(
        'ui-progress relative h-2 w-full overflow-hidden rounded-full bg-ui-primary/20',
        className
      )}
      value={value}
      max={max}
      data-thickness={thickness}
      data-color={color}
      data-shape={shape}
      {...props}>
      <ProgressPrimitive.Indicator
        data-slot="progress-indicator"
        className={cn(
          'ui-progress-indicator h-full w-full flex-1 bg-ui-primary transition-all',
          color === 'error' && 'bg-ui-destructive',
          color === 'success' && 'bg-[var(--colorStatusSuccessForeground1)]',
          color === 'warning' && 'bg-[var(--colorStatusWarningForeground1)]'
        )}
        style={{ transform: percent === undefined ? undefined : `translateX(-${100 - percent}%)` }}
      />
    </ProgressPrimitive.Root>
  )
}

export function Progress(props: Omit<React.ComponentProps<typeof ProgressBar>, 'max'>) {
  return <ProgressBar {...props} max={100} />
}
