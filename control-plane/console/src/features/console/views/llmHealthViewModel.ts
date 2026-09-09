import type { CacheTokenPoint, LlmHealth, LlmHealthPoint } from '@/api/types'

interface TrendRangeInput<T> {
  from: string
  to: string
  bucket_seconds: number
  points: T[]
}

const MAX_TREND_BUCKETS = 4096

function validTimestamp(value: string): number | null {
  const timestamp = new Date(value).getTime()
  return Number.isFinite(timestamp) ? timestamp : null
}

function sortedValidPoints<T extends { ts: string }>(points: T[]): T[] {
  return points
    .map(point => ({ point, timestamp: validTimestamp(point.ts) }))
    .filter((item): item is { point: T; timestamp: number } => item.timestamp !== null)
    .sort((a, b) => a.timestamp - b.timestamp)
    .map(item => item.point)
}

function completeTrendPoints<T extends { ts: string }>(
  input: TrendRangeInput<T>,
  emptyPoint: (timestamp: string) => T
): T[] {
  const from = validTimestamp(input.from)
  const to = validTimestamp(input.to)
  const bucketMilliseconds = input.bucket_seconds * 1000

  if (
    from === null ||
    to === null ||
    to < from ||
    !Number.isSafeInteger(bucketMilliseconds) ||
    bucketMilliseconds <= 0
  ) {
    return sortedValidPoints(input.points)
  }

  const steps = Math.ceil((to - from) / bucketMilliseconds)
  if (steps > MAX_TREND_BUCKETS) return sortedValidPoints(input.points)

  const pointsByTimestamp = new Map<number, T>()
  for (const point of input.points) {
    const timestamp = validTimestamp(point.ts)
    if (timestamp !== null && timestamp >= from && timestamp <= to) {
      pointsByTimestamp.set(timestamp, point)
    }
  }

  return Array.from({ length: steps + 1 }, (_, index) => {
    const timestamp = index === steps ? to : from + index * bucketMilliseconds
    return pointsByTimestamp.get(timestamp) ?? emptyPoint(new Date(timestamp).toISOString())
  })
}

export function completeLlmHealthTrendPoints(
  input: Pick<LlmHealth, 'from' | 'to' | 'bucket_seconds' | 'points'>
): LlmHealthPoint[] {
  return completeTrendPoints(input, ts => ({
    ts,
    requests: 0,
    successful_requests: 0,
    success_rate_percent: 0
  })).map(point => ({
    ...point,
    success_rate_percent: point.success_rate_percent ?? 0
  }))
}

export function completeCacheTrendPoints(
  input: TrendRangeInput<CacheTokenPoint>
): CacheTokenPoint[] {
  return completeTrendPoints(input, ts => ({
    ts,
    cached_input_tokens: 0,
    prompt_tokens: 0,
    average_hit_rate_percent: null,
    sampled_requests: 0
  }))
}

export function displayRate(requests: number, rate: number): string {
  return requests > 0 && Number.isFinite(rate) ? `${rate.toFixed(1)}%` : '—'
}

export function healthModelScope(model: string): string | undefined {
  return model.trim() || undefined
}
