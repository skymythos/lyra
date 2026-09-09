export const DEFAULT_MONITORING_TIME_RANGE = '1d' as const
export const MONITORING_REFRESH_INTERVAL_MS = 5_000

type MonitoringQueryOptions = {
  refetchInterval: number | false
  refetchIntervalInBackground: false
  refetchOnWindowFocus: 'always' | false
}

export function monitoringQueryOptions(isRollingWindow = true): MonitoringQueryOptions {
  return {
    refetchInterval: isRollingWindow ? MONITORING_REFRESH_INTERVAL_MS : false,
    refetchIntervalInBackground: false,
    refetchOnWindowFocus: isRollingWindow ? ('always' as const) : false
  }
}

const TREND_REFRESH_INTERVAL_MS = {
  '1h': 10_000,
  '1d': 60_000,
  '7d': 300_000,
  '30d': 900_000
} as const

export function trendMonitoringQueryOptions(
  range: keyof typeof TREND_REFRESH_INTERVAL_MS | 'custom'
): MonitoringQueryOptions {
  if (range === 'custom') return monitoringQueryOptions(false)
  return {
    refetchInterval: TREND_REFRESH_INTERVAL_MS[range],
    refetchIntervalInBackground: false,
    refetchOnWindowFocus: 'always'
  }
}
