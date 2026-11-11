import * as React from 'react'
import { Popup } from 'tdesign-react/cjs/popup/index.js'
import { OverlayBoundary, useOverlayDismissal } from './overlay-boundary'
import { cn } from './utils'
import { usePortalContainer } from './portal'
import { positionProps, type Position } from './positioning'

type TriggerProps = React.HTMLAttributes<HTMLElement>

export function Tooltip({
  children,
  content,
  relationship = 'description',
  positioning,
  showDelay = 350,
  hideDelay = 150,
  withArrow = true
}: {
  children: React.ReactElement
  content: React.ReactNode | { children?: React.ReactNode; className?: string }
  relationship?: 'label' | 'description' | 'inaccessible'
  positioning?: Position
  showDelay?: number
  hideDelay?: number
  withArrow?: boolean
}) {
  const slot =
    content &&
    typeof content === 'object' &&
    !React.isValidElement(content) &&
    'children' in content
      ? content
      : null
  const body = slot ? slot.children : (content as React.ReactNode)
  const container = usePortalContainer()
  const id = React.useId()
  const [visible, setVisible] = React.useState(false)
  const [overlayId] = React.useState(() => Symbol('tooltip'))
  const triggerNode = React.useRef<HTMLElement | null>(null)
  const timer = React.useRef<ReturnType<typeof setTimeout> | undefined>(undefined)
  const focused = React.useRef(false)
  const hovered = React.useRef(false)
  const dismissed = React.useRef(false)
  const trigger = children as React.ReactElement<TriggerProps>
  const position = positionProps(positioning)
  const side = position.side
  const placement =
    position.align === 'center'
      ? side
      : `${side}-${side === 'left' || side === 'right' ? (position.align === 'start' ? 'top' : 'bottom') : position.align === 'start' ? 'left' : 'right'}`
  function schedule(next: boolean, delay: number) {
    clearTimeout(timer.current)
    timer.current = setTimeout(() => {
      if (!focused.current && !hovered.current) dismissed.current = false
      setVisible(!dismissed.current && (next || focused.current || hovered.current))
    }, delay)
  }
  React.useEffect(() => () => clearTimeout(timer.current), [])
  useOverlayDismissal(
    visible,
    overlayId,
    () => triggerNode.current,
    () => {
      clearTimeout(timer.current)
      dismissed.current = true
      hovered.current = false
      setVisible(false)
    },
    true
  )
  const target = React.cloneElement(trigger, {
    'aria-label':
      relationship === 'label' && typeof content === 'string'
        ? content
        : trigger.props['aria-label'],
    'aria-describedby':
      relationship === 'description' && visible
        ? [trigger.props['aria-describedby'], id].filter(Boolean).join(' ')
        : trigger.props['aria-describedby'],
    onMouseEnter: event => {
      trigger.props.onMouseEnter?.(event)
      triggerNode.current = event.currentTarget
      hovered.current = true
      if (!event.defaultPrevented) schedule(true, showDelay)
    },
    onMouseLeave: event => {
      trigger.props.onMouseLeave?.(event)
      hovered.current = false
      if (!event.defaultPrevented) schedule(false, hideDelay)
    },
    onFocus: event => {
      trigger.props.onFocus?.(event)
      triggerNode.current = event.currentTarget
      focused.current = true
      if (!event.defaultPrevented) schedule(true, showDelay)
    },
    onBlur: event => {
      trigger.props.onBlur?.(event)
      focused.current = false
      if (!event.defaultPrevented) schedule(false, hideDelay)
    },
    onContextMenu: event => {
      trigger.props.onContextMenu?.(event)
      event.stopPropagation()
    }
  })
  return (
    <Popup
      visible={visible}
      trigger="context-menu"
      placement={placement as React.ComponentProps<typeof Popup>['placement']}
      showArrow={withArrow}
      attach={triggerNode =>
        container ?? triggerNode?.closest('[data-slot="dialog-content"]') ?? document.body
      }
      popperOptions={{
        modifiers: [
          { name: 'offset', options: { offset: [position.alignOffset ?? 0, position.sideOffset] } }
        ]
      }}
      content={
        <OverlayBoundary active={visible} id={overlayId}>
          <div
            id={id}
            role={relationship === 'inaccessible' ? undefined : 'tooltip'}
            data-slot="tooltip-content"
            onMouseEnter={() => {
              hovered.current = true
              schedule(true, 0)
            }}
            onMouseLeave={() => {
              hovered.current = false
              schedule(false, hideDelay)
            }}
            className={cn(
              'ui-tooltip max-w-[min(22.5rem,calc(100vw-1.5rem))] text-xs text-balance',
              slot?.className
            )}>
            {body}
          </div>
        </OverlayBoundary>
      }>
      {target}
    </Popup>
  )
}
