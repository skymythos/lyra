import type { ComponentProps } from 'react'

import './ConsolePanel.css'

/** Workspace single-layer card section; internal metrics and trends use dividers and flat content. */
export function ConsolePanel({ className = '', ...props }: ComponentProps<'div'>) {
  return <div className={`workspace-panel ${className}`.trim()} {...props} />
}
