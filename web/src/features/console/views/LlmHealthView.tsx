import './LlmHealthView.styles.css'
import { ArrowClockwise20Regular, Info16Regular, Warning16Regular } from '@/components/ui/icons'
import { useQuery } from '@tanstack/react-query'
import { useState } from 'react'
import { Button } from '@/components/ui/button'
import { MessageBar, MessageBarBody, Spinner, Text } from '@/components/ui/display'
import { Tooltip } from '@/components/ui/tooltip'
import { mergeClasses } from '@/components/ui/utils'
import { tokens } from '@/components/ui/tokens'

import * as apis from '@/api/endpoints/console'
import { isMetricsNotConfigured, shouldRetryMetrics } from '@/lib/metricsQuery'
import { CacheHitTrend } from '@/components/common/CacheHitTrend'
import { DataFreshnessInfo } from '@/components/common/DataFreshnessInfo'
import { SkeletonBlock, SkeletonLine } from '@/components/common/PageSkeleton'
import { FamilyModelPicker } from '@/components/models/FamilyModelPicker'
import { DateTimeRangePicker } from '@/features/console/components/DateTimeRangePicker'
import {
  resolveDateTimeRangeForRequest,
  resolveDateTimeRangePreset
} from '@/features/console/components/dateTimeRange'
import { DEFAULT_MONITORING_TIME_RANGE, monitoringQueryOptions } from '@/lib/monitoringRefresh'
import { KpiCard } from '@/features/console/components/KpiCard'
import { ConsoleInlineFilterBar } from '@/features/console/components/ConsoleInlineFilterBar'
import { ConsolePanel } from '@/features/console/components/ConsolePanel'
import { ReliabilityTrend } from '@/features/console/components/ReliabilityTrend'
import { ConsolePageHeader, ConsoleSection } from '@/features/console/layout/ConsoleLayout'
import { useI18n } from '@/i18n/I18nProvider'
import { useCatalogModels } from '@/hooks/useCatalog'
import { formatNumber } from '@/lib/formatCurrency'
import { cacheHitRatePercent } from '@/lib/cacheHitRate'
import { useWorkspace } from '@/state/WorkspaceContext'
import type { CacheTokenPoint, LlmCacheHealth } from '@/api/types'

import {
  completeCacheTrendPoints,
  completeLlmHealthTrendPoints,
  displayRate,
  healthModelScope
} from './llmHealthViewModel'
import { llmHealthRangeQuery } from './llmHealthQuery'

const useFilterStyles = () =>
  ({
    control: 'apigo-features-console-views-llmhealthview-0-control',
    model: 'apigo-features-console-views-llmhealthview-1-model',
    time: 'apigo-features-console-views-llmhealthview-2-time',
    freshness: 'apigo-features-console-views-llmhealthview-3-freshness'
  }) as const

function HealthSkeleton({ label }: { label: string }) {
  return (
    <div aria-label={label} className="workspace-canvas">
      <div className="workspace-trend-cell space-y-3">
        <SkeletonLine className="w-1/3" />
        <SkeletonBlock className="h-10 w-full" />
      </div>
      <div className="workspace-metrics">
        {[0, 1, 2, 3].map(item => (
          <div className="workspace-metric space-y-3" key={item}>
            <SkeletonLine className="w-1/2" />
            <SkeletonBlock className="h-10 w-2/3" />
          </div>
        ))}
      </div>
      <div className="workspace-trend-cell space-y-4">
        <SkeletonLine className="w-1/4" />
        <SkeletonBlock className="h-60 w-full" />
      </div>
    </div>
  )
}

type CacheTrendCardProps = {
  cacheError: boolean
  cacheLoading: boolean
  cacheMetrics?: LlmCacheHealth
  cacheTrendPoints: CacheTokenPoint[]
  copy: (zh: string, en: string) => string
  locale: 'zh' | 'en'
  modelScopeLabel: string
  onRetry: () => void
  rangeLabel: string
}

function CacheTrendCard({
  cacheError,
  cacheLoading,
  cacheMetrics,
  cacheTrendPoints,
  copy,
  locale,
  modelScopeLabel,
  onRetry,
  rangeLabel
}: CacheTrendCardProps) {
  return (
    <ConsolePanel>
      <div
        style={{
          display: 'flex',
          alignItems: 'flex-end',
          justifyContent: 'space-between',
          gap: 16,
          marginBottom: 12,
          flexWrap: 'wrap'
        }}>
        <div style={{ display: 'flex', alignItems: 'center', gap: 4, minWidth: 0 }}>
          <Text size={400} weight="semibold">
            {copy('平均请求缓存命中率趋势', 'Average request cache hit rate trend')}
          </Text>
          <Tooltip
            content={copy(
              '每个完整 usage 请求先计算缓存读取 Token ÷ 完整 Prompt Token，再对有效请求等权平均；按实际响应模型归因。',
              'Each complete usage request computes cached input tokens ÷ complete prompt tokens, then sampled requests are averaged equally and attributed to the final response model.'
            )}
            relationship="description"
            withArrow>
            <Button
              aria-label={copy('缓存命中率计算说明', 'How cache hit rate is calculated')}
              appearance="subtle"
              icon={<Info16Regular />}
              shape="circular"
              size="small"
              style={{ minWidth: 20, width: 20, height: 20, padding: 0, flexShrink: 0 }}
            />
          </Tooltip>
        </div>
        <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
          {rangeLabel} · {modelScopeLabel}
        </Text>
      </div>
      {cacheLoading && !cacheMetrics ? (
        <div
          style={{
            display: 'grid',
            minHeight: 220,
            placeItems: 'center',
            color: tokens.colorNeutralForeground3,
            textAlign: 'center'
          }}>
          <Spinner size="small" label={copy('正在加载缓存数据', 'Loading cache data')} />
        </div>
      ) : cacheError ? (
        <div
          style={{
            display: 'grid',
            minHeight: 220,
            placeItems: 'center',
            color: tokens.colorNeutralForeground3,
            textAlign: 'center'
          }}>
          <div
            style={{
              display: 'flex',
              flexDirection: 'column',
              alignItems: 'center',
              gap: 12
            }}>
            <span>
              {copy(
                '缓存命中率数据暂时不可用。',
                'Cache hit rate data is temporarily unavailable.'
              )}
            </span>
            <Button
              appearance="secondary"
              icon={<ArrowClockwise20Regular />}
              size="small"
              onClick={onRetry}>
              {copy('重试缓存', 'Retry cache')}
            </Button>
          </div>
        </div>
      ) : cacheMetrics?.data_status === 'unavailable' ? (
        <div
          style={{
            display: 'grid',
            minHeight: 220,
            placeItems: 'center',
            color: tokens.colorNeutralForeground3,
            textAlign: 'center'
          }}>
          {copy('缓存命中率数据暂时不可用。', 'Cache hit rate data is temporarily unavailable.')}
        </div>
      ) : cacheMetrics?.points.some(point => point.sampled_requests > 0) ? (
        <CacheHitTrend locale={locale} points={cacheTrendPoints} />
      ) : (
        <div
          style={{
            display: 'grid',
            minHeight: 220,
            placeItems: 'center',
            color: tokens.colorNeutralForeground3,
            textAlign: 'center'
          }}>
          {copy(
            '当前范围没有可计算平均缓存命中率的有效请求。',
            'No sampled requests are available for an average cache hit rate in this range.'
          )}
        </div>
      )}
      {cacheMetrics?.data_status === 'partial' ? (
        <Tooltip
          content={copy(
            '当前时间范围内部分请求的 usage 不完整，本趋势仅供参考。',
            'Some requests have incomplete usage in this time range, so the trend is for reference only.'
          )}
          relationship="description"
          withArrow>
          <Button
            aria-label={copy('缓存数据完整性说明', 'About partial cache data')}
            appearance="subtle"
            icon={<Warning16Regular />}
            size="small"
            style={{
              color: tokens.colorStatusWarningForeground1,
              marginTop: tokens.spacingVerticalXS
            }}>
            {copy('部分数据', 'Partial data')}
          </Button>
        </Tooltip>
      ) : null}
    </ConsolePanel>
  )
}

export default function LlmHealthView() {
  const styles = useFilterStyles()
  const { copy } = useI18n()
  const locale = copy('zh', 'en') as 'zh' | 'en'
  const { workspace, loading } = useWorkspace()
  const [timeRange, setTimeRange] = useState(() =>
    resolveDateTimeRangePreset(DEFAULT_MONITORING_TIME_RANGE)
  )
  const [selectedModel, setSelectedModel] = useState('')
  const modelsQuery = useCatalogModels()
  const workspaceId = workspace?.id ?? ''
  const model = healthModelScope(selectedModel)
  const pollingOptions = monitoringQueryOptions(timeRange.preset !== 'custom')
  const requestScope = () => {
    const requestRange = resolveDateTimeRangeForRequest(timeRange)
    return {
      workspace_id: workspaceId,
      ...llmHealthRangeQuery(requestRange),
      model
    }
  }
  const healthQuery = useQuery({
    queryKey: [
      'usage/llm_health',
      workspaceId,
      timeRange.preset,
      timeRange.from,
      timeRange.to,
      model
    ],
    queryFn: ({ signal }) => apis.usageLlmHealth(requestScope(), { signal }),
    enabled: Boolean(workspaceId),
    ...pollingOptions,
    retry: shouldRetryMetrics,
    refetchInterval: query =>
      isMetricsNotConfigured(query.state.error) ? false : pollingOptions.refetchInterval,
    refetchOnWindowFocus: query =>
      !isMetricsNotConfigured(query.state.error) && pollingOptions.refetchOnWindowFocus === 'always'
  })
  const health = healthQuery.data
  const rangeLabel =
    timeRange.preset === '1h'
      ? copy('最近 1 小时', 'Last 1 hour')
      : timeRange.preset === '1d'
        ? copy('最近 1 天', 'Last 1 day')
        : timeRange.preset === '7d'
          ? copy('最近 7 天', 'Last 7 days')
          : copy('自定义范围', 'Custom range')
  const modelScopeLabel = selectedModel || copy('全部模型', 'All models')
  const cacheMetrics = health ? apis.toLlmCacheHealth(health) : undefined
  const cacheRate = cacheMetrics ? cacheHitRatePercent(cacheMetrics) : null
  const reliabilityTrendPoints = health ? completeLlmHealthTrendPoints(health) : []
  const cacheTrendPoints = cacheMetrics
    ? completeCacheTrendPoints({
        from: cacheMetrics.from,
        to: cacheMetrics.to,
        bucket_seconds: cacheMetrics.bucket_seconds,
        points: cacheMetrics.points
      })
    : []
  const isInitialLoading = loading || (healthQuery.isLoading && !health)

  return (
    <>
      <ConsolePageHeader
        inlineActions
        title={copy('LLM 接口健康', 'LLM API health')}
        titleAdornment={<DataFreshnessInfo kind="realtimeMetrics" />}
        actions={
          <ConsoleInlineFilterBar ariaLabel={copy('接口健康筛选', 'API health filters')}>
            <FamilyModelPicker
              allModelsLabel={copy('全部模型', 'All models')}
              ariaLabel={copy('选择模型范围', 'Choose model scope')}
              className={mergeClasses(styles.control, styles.model)}
              error={modelsQuery.isError}
              errorLabel={copy('模型目录加载失败', 'Failed to load model catalog')}
              loading={modelsQuery.isLoading}
              loadingLabel={copy('正在加载模型目录', 'Loading model catalog')}
              models={modelsQuery.data ?? []}
              noModelsLabel={copy('模型目录为空', 'The model catalog is empty')}
              noResultsLabel={copy('没有匹配的模型', 'No matching models')}
              placeholder={copy('全部模型', 'All models')}
              searchPlaceholder={copy('搜索模型家族或模型', 'Search family or model')}
              selection={{ mode: 'single', value: selectedModel, onChange: setSelectedModel }}
            />
            <div className={styles.time}>
              <DateTimeRangePicker maxDurationDays={7} value={timeRange} onChange={setTimeRange} />
            </div>
            {healthQuery.isFetching && !isInitialLoading ? (
              <Spinner size="tiny" label={copy('更新中', 'Updating')} />
            ) : null}
            <Text className={styles.freshness} size={200}>
              {isMetricsNotConfigured(healthQuery.error)
                ? copy('监控尚未接入', 'Monitoring not connected')
                : copy('每 5 秒更新', 'Updates every 5 seconds')}
            </Text>
          </ConsoleInlineFilterBar>
        }
      />
      <ConsoleSection>
        <div className="workspace-canvas">
          {isInitialLoading ? (
            <HealthSkeleton label={copy('正在加载接口健康数据', 'Loading API health data')} />
          ) : healthQuery.isError ? (
            <MessageBar intent="error">
              <MessageBarBody>
                <div
                  style={{
                    display: 'flex',
                    alignItems: 'center',
                    justifyContent: 'space-between',
                    gap: 16,
                    flexWrap: 'wrap'
                  }}>
                  <span>
                    {isMetricsNotConfigured(healthQuery.error)
                      ? copy(
                          '尚未接入监控数据源，暂时无法提供接口健康数据。',
                          'A monitoring data source has not been connected, so API health data is unavailable.'
                        )
                      : copy(
                          '健康数据暂时不可用，请稍后重试。',
                          'Health data is temporarily unavailable. Please try again.'
                        )}
                  </span>
                  <Button
                    appearance="secondary"
                    icon={<ArrowClockwise20Regular />}
                    size="small"
                    onClick={() => void healthQuery.refetch()}>
                    {copy('重试', 'Retry')}
                  </Button>
                </div>
              </MessageBarBody>
            </MessageBar>
          ) : health ? (
            <div className="workspace-canvas">
              <div className="workspace-metrics">
                <KpiCard
                  label={copy('请求数', 'Requests')}
                  value={formatNumber(health.requests)}
                  hint={rangeLabel}
                />
                <KpiCard
                  label={copy('成功率', 'Success rate')}
                  value={displayRate(health.requests, health.success_rate_percent)}
                  hint={copy(
                    `${formatNumber(health.successful_requests)} 次成功`,
                    `${formatNumber(health.successful_requests)} successful`
                  )}
                  tone="success"
                />
                <KpiCard
                  label={copy('平均请求缓存命中率', 'Average request cache hit rate')}
                  value={cacheRate === null ? '—' : `${cacheRate.toFixed(1)}%`}
                  hint={
                    healthQuery.isLoading && !cacheMetrics
                      ? copy('正在加载缓存数据', 'Loading cache data')
                      : healthQuery.isError
                        ? copy('缓存数据暂时不可用', 'Cache data is temporarily unavailable')
                        : cacheMetrics?.data_status === 'partial'
                          ? copy(
                              `${formatNumber(cacheMetrics.sampled_requests)} 个有效请求 · 部分采集`,
                              `${formatNumber(cacheMetrics.sampled_requests)} sampled requests · partial`
                            )
                          : copy(
                              `${formatNumber(cacheMetrics?.sampled_requests ?? 0)} 个有效请求`,
                              `${formatNumber(cacheMetrics?.sampled_requests ?? 0)} sampled requests`
                            )
                  }
                />
              </div>
              <ConsolePanel>
                <div
                  style={{
                    display: 'flex',
                    alignItems: 'baseline',
                    justifyContent: 'space-between',
                    gap: 12,
                    marginBottom: 12
                  }}>
                  <Text size={400} weight="semibold">
                    {copy('成功率趋势', 'Success rate trend')}
                  </Text>
                  <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
                    {rangeLabel} · {modelScopeLabel}
                  </Text>
                </div>
                {health.points.some(point => point.requests > 0) ? (
                  <ReliabilityTrend locale={locale} points={reliabilityTrendPoints} />
                ) : (
                  <div
                    style={{
                      display: 'grid',
                      minHeight: 220,
                      placeItems: 'center',
                      color: tokens.colorNeutralForeground3
                    }}>
                    {copy('当前范围还没有请求数据。', 'No requests in this range yet.')}
                  </div>
                )}
              </ConsolePanel>
            </div>
          ) : null}
          {!loading && !isMetricsNotConfigured(healthQuery.error) ? (
            <CacheTrendCard
              cacheError={healthQuery.isError}
              cacheLoading={healthQuery.isLoading}
              cacheMetrics={cacheMetrics}
              cacheTrendPoints={cacheTrendPoints}
              copy={copy}
              locale={locale}
              modelScopeLabel={modelScopeLabel}
              onRetry={() => void healthQuery.refetch()}
              rangeLabel={rangeLabel}
            />
          ) : null}
        </div>
      </ConsoleSection>
    </>
  )
}
