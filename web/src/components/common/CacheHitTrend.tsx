import { tokens } from '@/components/ui/tokens'

import type { CacheTokenPoint } from '@/api/types'
import {
  clientTimeZone,
  formatTrendAxisTimestamp,
  formatTrendTimestamp
} from '@/lib/trendPresentation'
import { cacheHitTrendPoints } from '@/lib/cacheHitRate'

import { InteractiveTrendChart, type TrendChartSeries } from './InteractiveTrendChart'

interface CacheHitTrendProps {
  points: CacheTokenPoint[]
  locale: 'zh' | 'en'
}

export function CacheHitTrend({ points, locale }: CacheHitTrendProps) {
  const timeZone = clientTimeZone()
  const series: TrendChartSeries[] = [
    {
      key: 'cache',
      label: locale === 'zh' ? '平均请求缓存命中率' : 'Average request cache hit rate',
      color: tokens.colorBrandForeground1
    }
  ]
  const chartPoints = cacheHitTrendPoints(points).map((point, index) => {
    const time = formatTrendTimestamp(point.ts, locale, timeZone)
    return {
      key: `${point.ts}-${index}`,
      xLabel: formatTrendAxisTimestamp(point.ts, locale, timeZone),
      title: time,
      values: { cache: point.ratePercent },
      details: [
        { label: locale === 'zh' ? '时间' : 'Time', value: time },
        {
          label: locale === 'zh' ? '有效请求数' : 'Sampled requests',
          value: point.sampledRequests.toLocaleString()
        }
      ]
    }
  })

  return (
    <div style={{ minWidth: 0 }}>
      <div
        style={{
          alignItems: 'center',
          color: tokens.colorNeutralForeground2,
          display: 'inline-flex',
          fontSize: 12,
          gap: 7,
          marginBottom: 8
        }}>
        <span
          aria-hidden
          style={{
            background: tokens.colorBrandForeground1,
            borderRadius: 99,
            height: 3,
            width: 18
          }}
        />
        {series[0].label}
      </div>
      <InteractiveTrendChart
        ariaLabel={locale === 'zh' ? '平均请求缓存命中率趋势' : 'Average request cache hit rate trend'}
        colors={{
          background: tokens.colorNeutralBackground1,
          border: tokens.colorNeutralStroke1,
          focus: tokens.colorBrandForeground1,
          grid: tokens.colorNeutralStroke2,
          muted: tokens.colorNeutralForeground3,
          text: tokens.colorNeutralForeground1
        }}
        keyboardHint={
          locale === 'zh'
            ? '使用左右方向键查看各时间点'
            : 'Use the left and right arrow keys to inspect each time point'
        }
        points={chartPoints}
        series={series}
        unavailableLabel={locale === 'zh' ? '无有效请求' : 'No sampled requests'}
      />
    </div>
  )
}
