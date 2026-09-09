import './ConsoleInlineFilterBar.styles.css'
import { mergeClasses } from '@/components/ui/utils'
import type { ReactNode } from 'react'

const useStyles = () => ({
  "root": "apigo-features-console-components-consoleinlinefilterbar-0-root"
} as const)

export function ConsoleInlineFilterBar({
  ariaLabel,
  children,
  className
}: {
  ariaLabel: string
  children: ReactNode
  className?: string
}) {
  const styles = useStyles()

  return (
    <div
      aria-label={ariaLabel}
      className={mergeClasses(styles.root, className)}
      data-console-inline-filters="true"
      role="group">
      {children}
    </div>
  )
}
