import { ApiError } from '@/api/errors'

export function isMetricsNotConfigured(error: unknown): boolean {
  return error instanceof ApiError && error.details.reason === 'metrics_not_configured'
}

export function shouldRetryMetrics(failureCount: number, error: unknown): boolean {
  if (isMetricsNotConfigured(error)) return false
  if (error instanceof ApiError && [40001, 40002, 40003, 40301, 40302].includes(error.code))
    return false
  return failureCount < 2
}
