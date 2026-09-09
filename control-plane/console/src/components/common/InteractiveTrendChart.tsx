import { useEffect, useId, useRef, useState } from 'react'

import {
  formatTrendPercent,
  isolatedTrendIndexes,
  nearestTrendIndex,
  smoothTrendPath,
  trendTickIndexes
} from './trendChartModel'

export interface TrendChartSeries {
  key: string
  label: string
  color: string
  dashed?: boolean
}

export interface TrendChartPoint {
  key: string
  xLabel: string
  title: string
  values: Record<string, number | null>
  details: Array<{ label: string; value: string }>
}

interface InteractiveTrendChartProps {
  ariaLabel: string
  points: TrendChartPoint[]
  series: TrendChartSeries[]
  unavailableLabel: string
  keyboardHint: string
  formatValue?: (value: number) => string
  formatTick?: (value: number) => string
  minValue?: number
  maxValue?: number
  yTicks?: number[]
  yAxisWidth?: number
  height?: number
  colors: {
    background: string
    border: string
    grid: string
    muted: string
    text: string
    focus: string
  }
}

const HEIGHT = 260
const PAD_LEFT = 44
const PAD_RIGHT = 18
const PAD_TOP = 18
const PAD_BOTTOM = 44

export function InteractiveTrendChart({
  ariaLabel,
  points,
  series,
  unavailableLabel,
  keyboardHint,
  formatValue = formatTrendPercent,
  formatTick = formatValue,
  minValue = 0,
  maxValue = 100,
  yTicks = [0, 25, 50, 75, 100],
  yAxisWidth = PAD_LEFT,
  height = HEIGHT,
  colors
}: InteractiveTrendChartProps) {
  const tableId = useId()
  const tooltipId = useId()
  const containerRef = useRef<HTMLDivElement>(null)
  const [width, setWidth] = useState(760)
  const [activeIndex, setActiveIndex] = useState<number | null>(null)

  useEffect(() => {
    const node = containerRef.current
    if (!node || typeof ResizeObserver === 'undefined') return
    const updateWidth = (nextWidth: number) => setWidth(Math.max(320, Math.round(nextWidth)))
    updateWidth(node.getBoundingClientRect().width)
    const observer = new ResizeObserver(entries => {
      const nextWidth = entries[0]?.contentRect.width
      if (nextWidth) updateWidth(nextWidth)
    })
    observer.observe(node)
    return () => observer.disconnect()
  }, [])

  const plotWidth = width - yAxisWidth - PAD_RIGHT
  const plotHeight = height - PAD_TOP - PAD_BOTTOM
  const axisMin = Number.isFinite(minValue) ? minValue : 0
  const axisMax = Number.isFinite(maxValue) && maxValue > axisMin ? maxValue : axisMin + 1
  const xForIndex = (index: number) =>
    yAxisWidth + (points.length <= 1 ? plotWidth / 2 : (index / (points.length - 1)) * plotWidth)
  const yForValue = (value: number) =>
    PAD_TOP +
    plotHeight -
    ((Math.min(axisMax, Math.max(axisMin, value)) - axisMin) / (axisMax - axisMin)) * plotHeight
  const plottedSeries = series.map(item => {
    const values = points.map(point => point.values[item.key])
    return {
      ...item,
      isolatedIndexes: isolatedTrendIndexes(values),
      path: smoothTrendPath(
        values.map((value, index) => ({
          x: xForIndex(index),
          y: value === null ? null : yForValue(value ?? 0)
        }))
      )
    }
  })
  const tickIndexes = trendTickIndexes(points.length, width < 560 ? 2 : 5)
  const activePoint = activeIndex === null ? null : points[activeIndex]
  const activeX = activeIndex === null ? null : xForIndex(activeIndex)

  const moveActive = (delta: number) => {
    if (points.length === 0) return
    setActiveIndex(current => Math.min(points.length - 1, Math.max(0, (current ?? 0) + delta)))
  }

  return (
    <div
      ref={containerRef}
      aria-describedby={activePoint ? tooltipId : undefined}
      aria-label={`${ariaLabel}. ${keyboardHint}`}
      onBlur={event => {
        if (!event.currentTarget.contains(event.relatedTarget)) setActiveIndex(null)
      }}
      onFocus={() => setActiveIndex(current => current ?? 0)}
      onKeyDown={event => {
        if (event.key === 'ArrowLeft') {
          event.preventDefault()
          moveActive(-1)
        } else if (event.key === 'ArrowRight') {
          event.preventDefault()
          moveActive(1)
        } else if (event.key === 'Escape') {
          setActiveIndex(null)
        }
      }}
      role="group"
      style={{
        minWidth: 0,
        outline: 'none',
        overflow: 'hidden',
        position: 'relative',
        width: '100%'
      }}
      tabIndex={0}>
      <table id={tableId} className="sr-only">
        <caption>{ariaLabel}</caption>
        <thead>
          <tr>
            <th scope="col">{points[0]?.details[0]?.label ?? 'Time'}</th>
            {series.map(item => (
              <th key={item.key} scope="col">
                {item.label}
              </th>
            ))}
            {points[0]?.details.slice(1).map(item => (
              <th key={item.label} scope="col">
                {item.label}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {points.map(point => (
            <tr key={point.key}>
              <th scope="row">{point.title}</th>
              {series.map(item => (
                <td key={item.key}>
                  {point.values[item.key] === null
                    ? unavailableLabel
                    : formatValue(point.values[item.key] ?? 0)}
                </td>
              ))}
              {point.details.slice(1).map(item => (
                <td key={item.label}>{item.value}</td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>

      <svg
        aria-hidden="true"
        height={height}
        onPointerLeave={() => setActiveIndex(null)}
        onPointerMove={event => {
          if (points.length === 0) return
          const bounds = event.currentTarget.getBoundingClientRect()
          const pointerX = ((event.clientX - bounds.left) / bounds.width) * width
          setActiveIndex(nearestTrendIndex(pointerX, points.length, yAxisWidth, width - PAD_RIGHT))
        }}
        style={{ display: 'block', height, width: '100%' }}
        viewBox={`0 0 ${width} ${height}`}>
        {yTicks.map(value => {
          const y = yForValue(value)
          return (
            <g key={value}>
              <line
                stroke={colors.grid}
                strokeDasharray="3 5"
                x1={yAxisWidth}
                x2={width - PAD_RIGHT}
                y1={y}
                y2={y}
              />
              <text
                dominantBaseline="middle"
                fill={colors.muted}
                fontSize="10"
                textAnchor="end"
                x={yAxisWidth - 8}
                y={y}>
                {formatTick(value)}
              </text>
            </g>
          )
        })}

        {tickIndexes.map((index, tickPosition) => {
          const x = xForIndex(index)
          const anchor =
            tickPosition === 0
              ? 'start'
              : tickPosition === tickIndexes.length - 1
                ? 'end'
                : 'middle'
          return (
            <g key={points[index]?.key ?? index}>
              <line
                stroke={colors.border}
                x1={x}
                x2={x}
                y1={height - PAD_BOTTOM}
                y2={height - PAD_BOTTOM + 5}
              />
              <text fill={colors.muted} fontSize="10" textAnchor={anchor} x={x} y={height - 16}>
                {points[index]?.xLabel}
              </text>
            </g>
          )
        })}

        {plottedSeries.map(item => (
          <path
            key={item.key}
            d={item.path}
            fill="none"
            stroke={item.color}
            strokeDasharray={item.dashed ? '6 5' : undefined}
            strokeLinecap="round"
            strokeLinejoin="round"
            strokeWidth="3"
          />
        ))}

        {plottedSeries.flatMap(item =>
          item.isolatedIndexes.map(index => {
            const value = points[index]?.values[item.key]
            return value == null ? null : (
              <circle
                key={`${item.key}-${points[index]?.key ?? index}`}
                cx={xForIndex(index)}
                cy={yForValue(value)}
                fill={colors.background}
                r="4"
                stroke={item.color}
                strokeWidth="3"
              />
            )
          })
        )}

        {activePoint && activeX !== null ? (
          <>
            <line
              stroke={colors.focus}
              strokeDasharray="3 4"
              x1={activeX}
              x2={activeX}
              y1={PAD_TOP}
              y2={height - PAD_BOTTOM}
            />
            {series.map(item => {
              const value = activePoint.values[item.key]
              return value === null ? null : (
                <circle
                  key={item.key}
                  cx={activeX}
                  cy={yForValue(value)}
                  fill={colors.background}
                  r="5"
                  stroke={item.color}
                  strokeWidth="3"
                />
              )
            })}
          </>
        ) : null}
      </svg>

      {activePoint && activeX !== null ? (
        <div
          id={tooltipId}
          aria-live="polite"
          role="tooltip"
          style={{
            background: colors.background,
            border: `1px solid ${colors.border}`,
            borderRadius: 6,
            boxShadow: '0 8px 24px rgba(0, 0, 0, 0.16)',
            color: colors.text,
            left: `${(activeX / width) * 100}%`,
            maxWidth: 260,
            minWidth: 190,
            padding: '10px 12px',
            pointerEvents: 'none',
            position: 'absolute',
            top: 8,
            transform: activeX / width > 0.62 ? 'translateX(-100%)' : 'translateX(8px)',
            zIndex: 2
          }}>
          <div style={{ fontSize: 12, fontWeight: 600, marginBottom: 7 }}>{activePoint.title}</div>
          {series.map(item => {
            const value = activePoint.values[item.key]
            return (
              <div
                key={item.key}
                style={{
                  alignItems: 'center',
                  display: 'flex',
                  fontSize: 12,
                  gap: 8,
                  justifyContent: 'space-between',
                  marginTop: 4
                }}>
                <span style={{ alignItems: 'center', display: 'inline-flex', gap: 6 }}>
                  <span
                    aria-hidden
                    style={{
                      background: item.color,
                      borderRadius: 99,
                      height: 3,
                      width: 14
                    }}
                  />
                  {item.label}
                </span>
                <strong>{value === null ? unavailableLabel : formatValue(value)}</strong>
              </div>
            )
          })}
          {activePoint.details.slice(1).map(item => (
            <div
              key={item.label}
              style={{
                color: colors.muted,
                display: 'flex',
                fontSize: 11,
                gap: 12,
                justifyContent: 'space-between',
                marginTop: 5
              }}>
              <span>{item.label}</span>
              <span>{item.value}</span>
            </div>
          ))}
        </div>
      ) : null}
    </div>
  )
}
