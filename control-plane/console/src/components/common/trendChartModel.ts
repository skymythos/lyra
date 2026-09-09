export interface TrendCoordinate {
  x: number
  y: number | null
}

export function smoothTrendPath(points: TrendCoordinate[]): string {
  let previous: TrendCoordinate | null = null
  const commands: string[] = []

  for (const point of points) {
    if (point.y === null) {
      previous = null
      continue
    }
    if (!previous || previous.y === null) {
      commands.push(`M ${point.x.toFixed(2)} ${point.y.toFixed(2)}`)
      previous = point
      continue
    }
    const middleX = (previous.x + point.x) / 2
    commands.push(
      `C ${middleX.toFixed(2)} ${previous.y.toFixed(2)}, ${middleX.toFixed(2)} ${point.y.toFixed(2)}, ${point.x.toFixed(2)} ${point.y.toFixed(2)}`
    )
    previous = point
  }

  return commands.join(' ')
}

export function trendTickIndexes(length: number, maximumTicks: number): number[] {
  if (length <= 0 || maximumTicks <= 0) return []
  if (length <= maximumTicks) return Array.from({ length }, (_, index) => index)

  const lastIndex = length - 1
  const indexes = Array.from({ length: maximumTicks }, (_, index) =>
    Math.round((index / (maximumTicks - 1)) * lastIndex)
  )
  return [...new Set(indexes)]
}

export function isolatedTrendIndexes(values: Array<number | null>): number[] {
  return values.flatMap((value, index) => {
    if (value === null) return []
    const previous = index > 0 ? values[index - 1] : null
    const next = index < values.length - 1 ? values[index + 1] : null
    return previous === null && next === null ? [index] : []
  })
}

export function nearestTrendIndex(
  pointerX: number,
  length: number,
  plotStart: number,
  plotEnd: number
): number {
  if (length <= 1 || plotEnd <= plotStart) return 0
  const ratio = Math.min(1, Math.max(0, (pointerX - plotStart) / (plotEnd - plotStart)))
  return Math.round(ratio * (length - 1))
}

export function formatTrendPercent(value: number): string {
  return `${value.toFixed(2).replace(/\.?0+$/, '')}%`
}
