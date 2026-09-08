export interface ModelCostShareItem {
  label: string
  costUsd: number
}

export interface ModelCostShareSegment extends ModelCostShareItem {
  sharePercent: number
  isOther: boolean
}

export function buildModelCostShareSegments(
  items: ModelCostShareItem[],
  totalCostUsd: number,
  otherLabel: string
): ModelCostShareSegment[] {
  const safeTotal = Math.max(0, totalCostUsd)
  const segments: ModelCostShareSegment[] = items.map(item => {
    const costUsd = Math.max(0, item.costUsd)
    return {
      ...item,
      costUsd,
      sharePercent: safeTotal > 0 ? (costUsd / safeTotal) * 100 : 0,
      isOther: false
    }
  })
  const visibleCost = segments.reduce((sum, item) => sum + item.costUsd, 0)
  const otherCost = Math.max(0, safeTotal - visibleCost)

  if (otherCost > 0) {
    segments.push({
      label: otherLabel,
      costUsd: otherCost,
      sharePercent: safeTotal > 0 ? (otherCost / safeTotal) * 100 : 0,
      isOther: true
    })
  }

  return segments
}

export function formatCostSharePercent(value: number): string {
  if (value > 0 && value < 0.1) return '<0.1%'
  return `${value.toFixed(1).replace(/\.0$/, '')}%`
}
