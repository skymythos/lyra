import type { UsagePoint } from '../../../api/types'
import {
  clientTimeZone,
  formatTrendAxisTimestamp,
  formatTrendTimestamp
} from '../../../lib/trendPresentation'

export function usageSpendTrendPoints(
  points: UsagePoint[],
  locale: 'zh' | 'en',
  timeLabel: string,
  timeZone: string = clientTimeZone()
) {
  return points.map((point, index) => {
    const title = formatTrendTimestamp(point.ts, locale, timeZone)
    return {
      key: `${point.ts}-${index}`,
      title,
      xLabel: point.label?.trim() || formatTrendAxisTimestamp(point.ts, locale, timeZone),
      values: { spend: point.value },
      details: [{ label: timeLabel, value: title }]
    }
  })
}
