import { useQuery } from '@tanstack/react-query'
import { Button } from '@/components/ui/button'
import { Card, Text } from '@/components/ui/display'
import { tokens } from '@/components/ui/tokens'
import { Activity, RefreshCcw } from 'lucide-react'
import { useMemo, useState } from 'react'

import { routingPolicyMetrics } from '@/api/endpoints/features'
import { DateTimeRangePicker } from '@/features/console/components/DateTimeRangePicker'
import {
  resolveDateTimeRangeForRequest,
  resolveDateTimeRangePreset,
  type DateTimeRangeValue
} from '@/features/console/components/dateTimeRange'
import { useI18n } from '@/i18n/I18nProvider'
import { getIntlLocale } from '@/i18n/locale'
import { DEFAULT_MONITORING_TIME_RANGE, monitoringQueryOptions } from '@/lib/monitoringRefresh'
import { InteractiveTrendChart } from '@/components/common/InteractiveTrendChart'
import { DataFreshnessInfo } from '@/components/common/DataFreshnessInfo'
import { SkeletonBlock, SkeletonLine } from '@/components/common/PageSkeleton'
import { RoutingSectionHeading } from './RoutingSectionHeading'

export function RoutingPolicyObservability({
  policyId,
  workspaceId
}: {
  policyId: string
  workspaceId: string
}) {
  const { copy, locale } = useI18n()
  const [timeRange, setTimeRange] = useState<DateTimeRangeValue>(() =>
    resolveDateTimeRangePreset(DEFAULT_MONITORING_TIME_RANGE)
  )
  const metricsQuery = useQuery({
    queryKey: [
      'routing/policy/metrics',
      workspaceId,
      policyId,
      timeRange.preset,
      timeRange.from,
      timeRange.to
    ],
    queryFn: () => {
      const range = resolveDateTimeRangeForRequest(timeRange)
      return routingPolicyMetrics({
        workspace_id: workspaceId,
        policy_id: policyId,
        range: range.preset === '30d' ? 'custom' : range.preset,
        ...(range.preset === 'custom' || range.preset === '30d'
          ? { from: range.from, to: range.to }
          : {})
      })
    },
    enabled: Boolean(workspaceId && policyId),
    ...monitoringQueryOptions(timeRange.preset !== 'custom')
  })
  const numberFormatter = useMemo(() => new Intl.NumberFormat(getIntlLocale(locale)), [locale])
  const pointFormatter = useMemo(
    () =>
      new Intl.DateTimeFormat(getIntlLocale(locale), {
        month: '2-digit',
        day: '2-digit',
        hour: '2-digit',
        minute: '2-digit'
      }),
    [locale]
  )
  const points = (metricsQuery.data?.points ?? []).map(point => {
    const date = new Date(point.ts)
    const title = pointFormatter.format(date)
    return {
      key: point.ts,
      title,
      xLabel: title,
      values: { hits: point.hits },
      details: [{ label: copy('时间', 'Time'), value: title }]
    }
  })
  const maximum = Math.max(1, ...points.map(point => point.values.hits))
  const yTicks = [0, Math.ceil(maximum / 2), maximum].filter(
    (value, index, values) => values.indexOf(value) === index
  )

  return (
    <section style={{ display: 'flex', flexDirection: 'column', gap: 16 }}>
      <div
        style={{
          alignItems: 'center',
          display: 'flex',
          flexWrap: 'wrap',
          gap: 12,
          justifyContent: 'space-between'
        }}>
        <RoutingSectionHeading
          icon={<Activity size={17} />}
          title={copy('观测命中', 'Observed matches')}
          titleAdornment={<DataFreshnessInfo kind="monitoringMetrics" />}
          description={copy(
            '运行观测的策略命中趋势，数据可能有短暂延迟。',
            'Observed policy-match trend; data may be briefly delayed.'
          )}
        />
        <DateTimeRangePicker maxDurationDays={7} value={timeRange} onChange={setTimeRange} />
      </div>

      <Card appearance="outline" style={{ minHeight: 292 }}>
        {metricsQuery.isPending ? (
          <div
            aria-busy="true"
            aria-label={copy('正在加载策略趋势', 'Loading policy trend')}
            style={{
              display: 'flex',
              flexDirection: 'column',
              gap: 16,
              justifyContent: 'space-between',
              minHeight: 250
            }}>
            <SkeletonLine className="w-36" />
            <SkeletonBlock className="h-44 w-full" />
          </div>
        ) : metricsQuery.isError ? (
          <div
            style={{
              alignItems: 'center',
              display: 'flex',
              flexDirection: 'column',
              gap: 12,
              justifyContent: 'center',
              minHeight: 250,
              textAlign: 'center'
            }}>
            <Text weight="semibold">
              {copy('暂时无法加载命中趋势', 'Policy trend unavailable')}
            </Text>
            <Button
              appearance="secondary"
              icon={<RefreshCcw size={16} />}
              onClick={() => metricsQuery.refetch()}>
              {copy('重试', 'Retry')}
            </Button>
          </div>
        ) : metricsQuery.data.data_status === 'empty' ? (
          <div
            style={{
              alignItems: 'center',
              display: 'flex',
              flexDirection: 'column',
              justifyContent: 'center',
              minHeight: 250,
              textAlign: 'center'
            }}>
            <Text weight="semibold">{copy('当前范围内尚未命中', 'No matches in this range')}</Text>
            <Text size={200} style={{ color: tokens.colorNeutralForeground3, marginTop: 6 }}>
              {copy('更换时间范围后再查看。', 'Choose another time range to check again.')}
            </Text>
          </div>
        ) : (
          <>
            <Text block size={200} style={{ color: tokens.colorNeutralForeground3 }}>
              {copy('观测请求', 'Observed requests')}
            </Text>
            <Text block size={600} weight="semibold" style={{ marginTop: 2 }}>
              {numberFormatter.format(metricsQuery.data.total_hits)}
            </Text>
            <div style={{ marginTop: 12 }}>
              <InteractiveTrendChart
                ariaLabel={copy('策略观测请求趋势', 'Observed routing policy trend')}
                formatValue={value => numberFormatter.format(value)}
                height={220}
                keyboardHint={copy(
                  '使用左右方向键查看每个时间点，按 Escape 关闭详情。',
                  'Use left and right arrow keys to inspect points, then Escape to close.'
                )}
                maxValue={maximum}
                points={points}
                series={[
                  {
                    key: 'hits',
                    label: copy('观测请求', 'Observed requests'),
                    color: tokens.colorBrandForeground1
                  }
                ]}
                unavailableLabel={copy('无数据', 'No data')}
                yTicks={yTicks}
                colors={{
                  background: tokens.colorNeutralBackground1,
                  border: tokens.colorNeutralStroke2,
                  focus: tokens.colorBrandForeground1,
                  grid: tokens.colorNeutralStroke3,
                  muted: tokens.colorNeutralForeground3,
                  text: tokens.colorNeutralForeground1
                }}
              />
            </div>
          </>
        )}
      </Card>
    </section>
  )
}
