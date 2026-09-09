export const boundedDataTableViewportStyle = {
  position: 'relative',
  maxHeight: 'min(68vh, 680px)',
  overflowX: 'auto',
  overflowY: 'auto'
} as const

export const viewportFillingTablePageStyle = {
  display: 'flex',
  flex: '1 1 auto',
  flexDirection: 'column',
  minHeight: 0
} as const

export const viewportFillingTableCardStyle = {
  display: 'flex',
  flex: '1 1 auto',
  flexDirection: 'column',
  minHeight: '280px',
  overflow: 'hidden'
} as const

export const viewportFillingDataTableStyle = {
  ...boundedDataTableViewportStyle,
  flex: '1 1 auto',
  maxHeight: 'none',
  minHeight: '200px'
} as const

export const stickyDataTableHeaderStyle = {
  position: 'sticky',
  top: 0,
  zIndex: 3
} as const

export function dataTableClassName(className?: string) {
  return ['data-table', className].filter(Boolean).join(' ')
}
