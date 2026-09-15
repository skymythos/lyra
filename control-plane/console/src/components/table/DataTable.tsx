import { useEffect, useRef, type CSSProperties, type ReactNode } from 'react'

import {
  handleTableCellMouseOver,
  syncTableCellOverflowWithin,
  type TableCellOverflowSyncOptions
} from './tableCellOverflow'

type DataTableViewportProps = {
  children: ReactNode
  className?: string
  style?: CSSProperties
}

const overflowSyncOptions: TableCellOverflowSyncOptions = {
  includeAriaLabel: true,
  includeTabindex: true
}

export function DataTableViewport({ children, className, style }: DataTableViewportProps) {
  const viewportRef = useRef<HTMLDivElement>(null)

  useEffect(() => {
    const viewport = viewportRef.current
    if (!viewport) return

    syncTableCellOverflowWithin(viewport, overflowSyncOptions)
    const observer = new ResizeObserver(() =>
      syncTableCellOverflowWithin(viewport, overflowSyncOptions)
    )
    observer.observe(viewport)
    return () => observer.disconnect()
  }, [children])

  return (
    <div
      ref={viewportRef}
      className={['data-table-viewport', className].filter(Boolean).join(' ')}
      style={style}
      onMouseOver={event => handleTableCellMouseOver(event, overflowSyncOptions)}>
      {children}
    </div>
  )
}
