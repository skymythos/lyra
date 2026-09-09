import type { CacheTokenMetrics, CacheTokenPoint } from '@/api/types'

export interface CacheHitTrendPoint {
  ts: string
  ratePercent: number | null
  sampledRequests: number
}

function averagePercent(value: number | null, sampledRequests: number): number | null {
  if (
    value === null ||
    !Number.isFinite(value) ||
    value < 0 ||
    value > 100 ||
    !Number.isSafeInteger(sampledRequests) ||
    sampledRequests <= 0
  ) {
    return null
  }
  return value
}

export function cacheHitRatePercent(metrics: CacheTokenMetrics): number | null {
  if (metrics.data_status !== 'complete' && metrics.data_status !== 'partial') return null
  return averagePercent(metrics.average_hit_rate_percent, metrics.sampled_requests)
}

export function cacheHitTrendPoints(points: CacheTokenPoint[]): CacheHitTrendPoint[] {
  return points.map(point => ({
    ts: point.ts,
    ratePercent:
      point.average_hit_rate_percent === null && point.sampled_requests === 0
        ? 0
        : averagePercent(point.average_hit_rate_percent, point.sampled_requests),
    sampledRequests: point.sampled_requests
  }))
}
