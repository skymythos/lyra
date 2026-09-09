import { useEffect, useRef, type CSSProperties, type MouseEvent, type ReactNode } from 'react'

type DataTableViewportProps = {
  children: ReactNode
  className?: string
  style?: CSSProperties
}

function syncOverflowTitle(event: MouseEvent<HTMLDivElement>) {
  const target = event.target
  if (!(target instanceof Element)) return

  const cell = target.closest<HTMLTableCellElement>('th, td')
  if (!cell || !event.currentTarget.contains(cell)) return

  const candidates = [cell, ...Array.from(cell.querySelectorAll<HTMLElement>('*'))]
  const isOverflowing = candidates.some(node => node.scrollWidth > node.clientWidth + 1)
  if (!isOverflowing) {
    if (cell.dataset.autoOverflowTitle === 'true') {
      cell.removeAttribute('title')
      delete cell.dataset.autoOverflowTitle
    }
    return
  }

  if (!cell.hasAttribute('title')) {
    const fullText = cell.innerText.trim().replace(/\s+/g, ' ')
    if (fullText) {
      cell.title = fullText
      cell.dataset.autoOverflowTitle = 'true'
    }
  }
}

export function DataTableViewport({ children, className, style }: DataTableViewportProps) {
  const viewportRef = useRef<HTMLDivElement>(null)

  useEffect(() => {
    const viewport = viewportRef.current
    if (!viewport) return

    const syncCells = () => {
      viewport.querySelectorAll<HTMLTableCellElement>('th, td').forEach(cell => {
        const candidates = [cell, ...Array.from(cell.querySelectorAll<HTMLElement>('*'))]
        const isOverflowing = candidates.some(node => node.scrollWidth > node.clientWidth + 1)
        if (!isOverflowing) {
          if (cell.dataset.autoOverflowTitle === 'true') {
            cell.removeAttribute('title')
            delete cell.dataset.autoOverflowTitle
          }
          if (cell.dataset.autoOverflowLabel === 'true') {
            cell.removeAttribute('aria-label')
            delete cell.dataset.autoOverflowLabel
          }
          if (cell.dataset.autoOverflowTabindex === 'true') {
            cell.removeAttribute('tabindex')
            delete cell.dataset.autoOverflowTabindex
          }
          return
        }
        const fullText = cell.innerText.trim().replace(/\s+/g, ' ')
        if (!fullText) return
        if (!cell.hasAttribute('title')) {
          cell.title = fullText
          cell.dataset.autoOverflowTitle = 'true'
        }
        cell.setAttribute('aria-label', fullText)
        cell.dataset.autoOverflowLabel = 'true'
        if (!cell.querySelector('button, a, input, select, textarea, [tabindex]')) {
          cell.tabIndex = 0
          cell.dataset.autoOverflowTabindex = 'true'
        }
      })
    }

    syncCells()
    const observer = new ResizeObserver(syncCells)
    observer.observe(viewport)
    return () => observer.disconnect()
  }, [children])

  return (
    <div
      ref={viewportRef}
      className={['data-table-viewport', className].filter(Boolean).join(' ')}
      style={style}
      onMouseOver={syncOverflowTitle}>
      {children}
    </div>
  )
}
