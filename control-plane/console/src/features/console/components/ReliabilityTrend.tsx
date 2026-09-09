import { tokens } from '@/components/ui/tokens'

import type { LlmHealthPoint } from '@/api/types'
import {
  InteractiveTrendChart,
  type TrendChartSeries
} from '@/components/common/InteractiveTrendChart'
import {
  clientTimeZone,
  formatTrendAxisTimestamp,
  formatTrendTimestamp
} from '@/lib/trendPresentation'

interface ReliabilityTrendProps {
  points: LlmHealthPoint[]
  locale: 'zh' | 'en'
}

export function ReliabilityTrend({
  points,
  locale
}: ReliabilityTrendProps) {
  const timeZone = clientTimeZone()
  const series: TrendChartSeries[] = [
    {
      key: 'success',
      label: locale === 'zh' ? '成功率' : 'Success rate',
      color: tokens.colorStatusSuccessForeground1
    }
  ]
  const chartPoints = points.map((point, index) => {
    const time = formatTrendTimestamp(point.ts, locale, timeZone)
    return {
      key: `${point.ts}-${index}`,
      xLabel: formatTrendAxisTimestamp(point.ts, locale, timeZone),
      title: time,
      values: {
        success: point.success_rate_percent
      },
      details: [
        { label: locale === 'zh' ? '时间' : 'Time', value: time },
        {
          label: locale === 'zh' ? '请求数' : 'Requests',
          value: point.requests.toLocaleString()
        },
        {
          label: locale === 'zh' ? '成功请求' : 'Successful',
          value: point.successful_requests.toLocaleString()
        }
      ]
    }
  })

  return (
    <div style={{ minWidth: 0 }}>
      <div style={{ display: 'flex', flexWrap: 'wrap', gap: 18, marginBottom: 8 }}>
        {series.map(item => (
          <span
            key={item.key}
            style={{
              alignItems: 'center',
              color: tokens.colorNeutralForeground2,
              display: 'inline-flex',
              fontSize: 12,
              gap: 7
            }}>
            <svg aria-hidden height="6" viewBox="0 0 18 6" width="18">
              <line
                stroke={item.color}
                strokeDasharray={item.dashed ? '5 3' : undefined}
                strokeLinecap="round"
                strokeWidth="3"
                x1="0"
                x2="18"
                y1="3"
                y2="3"
              />
            </svg>
            {item.label}
          </span>
        ))}
      </div>
      <InteractiveTrendChart
        ariaLabel={locale === 'zh' ? '成功率趋势' : 'Success rate trend'}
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
        height={Math.max(260, 112 + series.length * 20)}
        points={chartPoints}
        series={series}
        unavailableLabel={locale === 'zh' ? '无数据' : 'No data'}
      />
    </div>
  )
}
