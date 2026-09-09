import { useQuery } from '@tanstack/react-query'
import { useState } from 'react'

import { Badge, MessageBar, MessageBarBody, Text } from '@/components/ui/display'
import { Checkbox } from '@/components/ui/forms'
import { tokens } from '@/components/ui/tokens'

import { usageTokenTrend } from '@/api/endpoints/console'
import { isMetricsNotConfigured, shouldRetryMetrics } from '@/lib/metricsQuery'
import { ConsoleDrawerSkeleton } from '@/features/console/components/ConsoleLoadingSkeleton'
import type { TokenTrend, TokenTrendRange } from '@/api/types'
import {
  InteractiveTrendChart,
  type TrendChartSeries
} from '@/components/common/InteractiveTrendChart'
import { useI18n } from '@/i18n/I18nProvider'
import { trendMonitoringQueryOptions } from '@/lib/monitoringRefresh'
import { niceTrendMax } from '@/lib/trendPresentation'

import {
  formatTokenCount,
  TOKEN_TREND_SERIES,
  tokenTrendPoints,
  type TokenTrendSeriesKey
} from './tokenTrendPresentation'

const SERIES_COLORS: Record<TokenTrendSeriesKey, string> = {
  total_tokens: tokens.colorBrandForeground1,
  input_tokens: tokens.colorPaletteBlueForeground2,
  cached_input_tokens: tokens.colorPaletteTealForeground2,
  cache_write_5m_tokens: tokens.colorPaletteYellowForeground2,
  cache_write_1h_tokens: tokens.colorPaletteDarkOrangeForeground2,
  output_tokens: tokens.colorPaletteGreenForeground2,
  reasoning_tokens: tokens.colorPalettePurpleForeground2
}

const DEFAULT_VISIBLE: TokenTrendSeriesKey[] = ['total_tokens']

function statusBadge(status: TokenTrend['data_status'], copy: (zh: string, en: string) => string) {
  if (status === 'complete') return null
  if (status === 'partial') {
    return <Badge color="warning">{copy('部分数据', 'Partial data')}</Badge>
  }
  if (status === 'empty') return <Badge appearance="tint">{copy('暂无数据', 'No data')}</Badge>
  return <Badge color="danger">{copy('暂不可用', 'Unavailable')}</Badge>
}

function trendSeries(
  visible: TokenTrendSeriesKey[],
  copy: (zh: string, en: string) => string
): TrendChartSeries[] {
  return TOKEN_TREND_SERIES.filter(item => visible.includes(item.key)).map(item => ({
    key: item.key,
    label: copy(item.zh, item.en),
    color: SERIES_COLORS[item.key],
    dashed: item.key !== 'total_tokens'
  }))
}

export function TokenTrendPanel({
  workspaceId,
  range,
  from,
  to,
  apiKeyId,
  model,
  title,
  scopeLabel,
  analyticsScope,
  memberId
}: {
  workspaceId: string
  range: TokenTrendRange
  from?: string
  to?: string
  apiKeyId?: string
  model?: string
  title?: string
  scopeLabel?: string
  analyticsScope?: 'workspace' | 'self' | 'member'
  memberId?: string
}) {
  const { copy } = useI18n()
  const [visible, setVisible] = useState<TokenTrendSeriesKey[]>(DEFAULT_VISIBLE)
  const pollingOptions = trendMonitoringQueryOptions(range)
  const query = useQuery({
    queryKey: [
      'usage/token_trend',
      workspaceId,
      analyticsScope,
      memberId,
      range,
      from,
      to,
      model ?? '',
      apiKeyId ?? ''
    ],
    queryFn: () =>
      usageTokenTrend({
        workspace_id: workspaceId,
        scope: analyticsScope,
        member_id: memberId,
        range,
        from,
        to,
        model: model || undefined,
        api_key_id: apiKeyId || undefined
      }),
    enabled: Boolean(workspaceId),
    staleTime: 10_000,
    ...pollingOptions,
    retry: shouldRetryMetrics,
    refetchInterval: current =>
      isMetricsNotConfigured(current.state.error) ? false : pollingOptions.refetchInterval,
    refetchOnWindowFocus: current =>
      !isMetricsNotConfigured(current.state.error) &&
      pollingOptions.refetchOnWindowFocus === 'always'
  })
  const data = query.data
  const points = tokenTrendPoints(
    data?.points ?? [],
    copy('zh', 'en') as 'zh' | 'en',
    copy('时间', 'Time')
  )
  const activeSeries = trendSeries(visible, copy)
  const maxValue = niceTrendMax(
    points.flatMap(point =>
      activeSeries.map(series => point.values[series.key as TokenTrendSeriesKey] ?? null)
    )
  )
  const ticks = [0, 0.25, 0.5, 0.75, 1].map(ratio => maxValue * ratio)

  const toggleSeries = (key: TokenTrendSeriesKey, checked: boolean) => {
    if (key === 'total_tokens') return
    setVisible(current => {
      const withoutKey = current.filter(item => item !== key)
      return checked ? [...withoutKey, key] : withoutKey
    })
  }

  return (
    <section aria-label={title ?? copy('Token 趋势', 'Token trend')} style={{ minWidth: 0 }}>
      <div
        style={{
          alignItems: 'center',
          display: 'flex',
          flexWrap: 'wrap',
          gap: 8,
          justifyContent: 'space-between'
        }}>
        <div style={{ alignItems: 'center', display: 'flex', flexWrap: 'wrap', gap: 8 }}>
          <Text size={300} weight="semibold">
            {title ?? copy('Token 趋势', 'Token trend')}
          </Text>
          {data ? statusBadge(data.data_status, copy) : null}
        </div>
        {scopeLabel ? (
          <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
            {scopeLabel}
          </Text>
        ) : null}
      </div>

      {query.isLoading && !data ? (
        <ConsoleDrawerSkeleton label={copy('正在加载 Token 趋势', 'Loading token trend')} />
      ) : query.isError || data?.data_status === 'unavailable' ? (
        <MessageBar intent="error" style={{ marginTop: 16 }}>
          <MessageBarBody>
            {isMetricsNotConfigured(query.error)
              ? copy(
                  '尚未接入监控数据源，暂时无法提供 Token 趋势。',
                  'A monitoring data source has not been connected, so Token trends are unavailable.'
                )
              : copy(
                  'Token 趋势暂不可用，请稍后重试。',
                  'Token trend is unavailable. Please try again shortly.'
                )}
          </MessageBarBody>
        </MessageBar>
      ) : data?.data_status === 'empty' || points.length === 0 ? (
        <div
          style={{
            color: tokens.colorNeutralForeground3,
            display: 'grid',
            height: 192,
            placeItems: 'center'
          }}>
          {copy(
            '当前范围内没有可用的 Token 趋势数据。',
            'No token trend data is available in this range.'
          )}
        </div>
      ) : (
        <>
          {data?.data_status === 'partial' ? (
            <Text
              as="p"
              size={200}
              style={{ color: tokens.colorNeutralForeground3, lineHeight: 1.5 }}>
              {copy(
                '部分观测未完整采集，图表仅显示已获得的 Token 数据。',
                'Some observations were not collected completely. The chart shows only available token data.'
              )}
            </Text>
          ) : null}
          <div
            aria-label={copy('选择 Token 序列', 'Choose token series')}
            style={{ display: 'flex', flexWrap: 'wrap', gap: '2px 14px', marginTop: 12 }}>
            {TOKEN_TREND_SERIES.map(item => (
              <Checkbox
                key={item.key}
                checked={visible.includes(item.key)}
                disabled={item.key === 'total_tokens'}
                label={copy(item.zh, item.en)}
                onChange={(_event, detail) => toggleSeries(item.key, detail.checked === true)}
              />
            ))}
          </div>
          <div style={{ marginTop: 12 }}>
            <InteractiveTrendChart
              ariaLabel={copy('Token 使用趋势', 'Token usage trend')}
              colors={{
                background: tokens.colorNeutralBackground1,
                border: tokens.colorNeutralStroke1,
                focus: tokens.colorBrandForeground1,
                grid: tokens.colorNeutralStroke2,
                muted: tokens.colorNeutralForeground3,
                text: tokens.colorNeutralForeground1
              }}
              formatTick={formatTokenCount}
              formatValue={formatTokenCount}
              height={220}
              keyboardHint={copy(
                '使用左右方向键查看各 Token 类型。',
                'Use the left and right arrow keys to inspect each token type.'
              )}
              maxValue={maxValue}
              points={points}
              series={activeSeries}
              unavailableLabel={copy('暂无数据', 'No data')}
              yAxisWidth={64}
              yTicks={ticks}
            />
          </div>
        </>
      )}
    </section>
  )
}
