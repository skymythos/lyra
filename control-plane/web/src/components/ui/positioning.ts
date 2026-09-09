import * as React from 'react'

export type OpenChangeHandler = (event: Event, data: { open: boolean }) => void
export interface Positioning {
  position?: 'above' | 'below' | 'before' | 'after'
  align?: 'start' | 'center' | 'end'
  offset?: number | { mainAxis?: number; crossAxis?: number }
  autoSize?: boolean | string
  coverTarget?: boolean
  flipBoundary?: unknown
  overflowBoundaryPadding?: number
}
export type Position =
  | Positioning
  | 'above'
  | 'below'
  | 'above-start'
  | 'above-end'
  | 'below-start'
  | 'below-end'
  | 'after'
  | 'before'
  | 'after-top'
  | 'before-top'
export function positionProps(position?: Position) {
  const data: Positioning | undefined =
    typeof position === 'string'
      ? {
          position: position.split('-')[0] as Positioning['position'],
          align: position.endsWith('-top')
            ? 'start'
            : ((position.split('-')[1] ?? 'center') as Positioning['align'])
        }
      : position
  const sides = { above: 'top', below: 'bottom', before: 'left', after: 'right' } as const
  return {
    side: sides[(data?.position ?? 'below') as keyof typeof sides],
    align: (data?.align ?? 'start') as 'start' | 'center' | 'end',
    sideOffset: typeof data?.offset === 'number' ? data.offset : (data?.offset?.mainAxis ?? 6),
    alignOffset: typeof data?.offset === 'object' ? data.offset.crossAxis : undefined
  }
}
export const PositionContext = React.createContext<Position | undefined>(undefined)
