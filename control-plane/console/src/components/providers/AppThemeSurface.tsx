import type { CSSProperties, ReactNode } from 'react'
import { cn } from '@/components/ui/utils'

/** The theme inherits document CSS variables; Radix Portal inherits the root theme automatically, with no runtime styling provider. */
export function AppThemeSurface({
  children,
  className,
  style
}: {
  children: ReactNode
  className?: string
  style?: CSSProperties
}) {
  return (
    <div className={cn('app-theme-surface', className)} style={style}>
      {children}
    </div>
  )
}
