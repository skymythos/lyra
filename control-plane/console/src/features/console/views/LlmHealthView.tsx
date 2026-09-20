import { useMemo, useState } from 'react'
import { useQuery } from '@tanstack/react-query'

import { apikeyList } from '@/api/endpoints/apikey'
import { observability, type ObservabilityRange } from '@/api/endpoints/observability'
import { platformModels, workspaceSupplyProviders } from '@/api/endpoints/workspaceSupply'
import {
  InteractiveTrendChart,
  type TrendChartPoint,
  type TrendChartSeries
} from '@/components/common/InteractiveTrendChart'
import { Button } from '@/components/ui/button'
import {
  MessageBar,
  MessageBarBody,
  Table,
  TableBody,
  TableCell,
  TableHeader,
  TableHeaderCell,
  TableRow,
  Text
} from '@/components/ui/display'
import { Checkbox, Field } from '@/components/ui/forms'
import { Dropdown, Option } from '@/components/ui/select'
import { tokens } from '@/components/ui/tokens'
import { DateTimeRangePicker } from '@/features/console/components/DateTimeRangePicker'
import {
  resolveDateTimeRangeForRequest,
  resolveDateTimeRangePreset
} from '@/features/console/components/dateTimeRange'
import { KpiCard } from '@/features/console/components/KpiCard'
import { ConsolePanel } from '@/features/console/components/ConsolePanel'
import { ConsolePageHeader, ConsoleSection } from '@/features/console/layout/ConsoleLayout'
import { useI18n } from '@/i18n/I18nProvider'
import { TablePager } from '@/features/console/components/TablePager'
import { isMetricsNotConfigured, shouldRetryMetrics } from '@/lib/metricsQuery'
import { DEFAULT_MONITORING_TIME_RANGE, monitoringQueryOptions } from '@/lib/monitoringRefresh'
import { niceTrendMax } from '@/lib/trendPresentation'
import { usePlatform } from '@/state/PlatformContext'

type TokenSeriesKey =
  | 'total_tokens'
  | 'input_tokens'
  | 'cached_input_tokens'
  | 'cache_write_5m_tokens'
  | 'cache_write_1h_tokens'
  | 'output_tokens'
  | 'reasoning_tokens'

const TOKEN_SERIES: Array<{ key: TokenSeriesKey; zh: string; en: string; color: string }> = [
  { key: 'total_tokens', zh: '总 Token', en: 'Total tokens', color: tokens.colorBrandForeground1 },
  { key: 'input_tokens', zh: '输入', en: 'Input', color: tokens.colorPaletteBlueForeground2 },
  {
    key: 'cached_input_tokens',
    zh: '缓存读取',
    en: 'Cached input',
    color: tokens.colorPaletteTealForeground2
  },
  {
    key: 'cache_write_5m_tokens',
    zh: '缓存写入 5 分钟',
    en: 'Cache write 5m',
    color: tokens.colorPaletteYellowForeground2
  },
  {
    key: 'cache_write_1h_tokens',
    zh: '缓存写入 1 小时',
    en: 'Cache write 1h',
    color: tokens.colorPaletteDarkOrangeForeground2
  },
  { key: 'output_tokens', zh: '输出', en: 'Output', color: tokens.colorPaletteGreenForeground2 },
  {
    key: 'reasoning_tokens',
    zh: '推理',
    en: 'Reasoning',
    color: tokens.colorPalettePurpleForeground2
  }
]

const LATENCY_SERIES: Array<{
  key: 'p50_ms' | 'p95_ms' | 'p99_ms'
  zh: string
  en: string
  color: string
}> = [
  { key: 'p50_ms', zh: 'P50', en: 'P50', color: tokens.colorPaletteBlueForeground2 },
  { key: 'p95_ms', zh: 'P95', en: 'P95', color: tokens.colorPaletteYellowForeground2 },
  { key: 'p99_ms', zh: 'P99', en: 'P99', color: tokens.colorPaletteRedForeground1 }
]

function formatNumber(value: number | null | undefined) {
  return value == null ? '—' : new Intl.NumberFormat(undefined, { maximumFractionDigits: 2 }).format(value)
}

function formatPercent(value: number | null | undefined) {
  return value == null ? '—' : `${value.toFixed(1)}%`
}

function peak(values: number[]) {
  return values.length ? Math.max(...values) : null
}

function trendPoint(
  ts: string,
  values: Record<string, number | null>,
  copy: (zh: string, en: string) => string
): TrendChartPoint {
  const date = new Date(ts)
  const xLabel = Number.isNaN(date.getTime())
    ? ts
    : new Intl.DateTimeFormat(undefined, { hour: '2-digit', minute: '2-digit' }).format(date)
  const title = Number.isNaN(date.getTime())
    ? ts
    : new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' }).format(date)
  return {
    key: ts,
    xLabel,
    title,
    values,
    details: [{ label: copy('时间', 'Time'), value: title }]
  }
}

function TrendPanel({
  title,
  points,
  series,
  suffix = ''
}: {
  title: string
  points: TrendChartPoint[]
  series: TrendChartSeries[]
  suffix?: string
}) {
  const { copy } = useI18n()
  const max = niceTrendMax(
    points.flatMap(point => series.map(item => point.values[item.key] ?? null))
  )
  const ticks = [0, 0.25, 0.5, 0.75, 1].map(ratio => max * ratio)
  return (
    <ConsolePanel>
      <Text size={300} weight="semibold">
        {title}
      </Text>
      {points.some(point => series.some(item => point.values[item.key] != null)) ? (
        <div style={{ marginTop: 12 }}>
          <InteractiveTrendChart
            ariaLabel={title}
            colors={{
              background: tokens.colorNeutralBackground1,
              border: tokens.colorNeutralStroke1,
              focus: tokens.colorBrandForeground1,
              grid: tokens.colorNeutralStroke2,
              muted: tokens.colorNeutralForeground3,
              text: tokens.colorNeutralForeground1
            }}
            formatTick={value => `${formatNumber(value)}${suffix}`}
            formatValue={value => `${formatNumber(value)}${suffix}`}
            height={220}
            keyboardHint={copy(
              '使用左右方向键查看采样点。',
              'Use the left and right arrow keys to inspect samples.'
            )}
            maxValue={max}
            points={points}
            series={series}
            unavailableLabel={copy('暂无数据', 'No data')}
            yAxisWidth={64}
            yTicks={ticks}
          />
        </div>
      ) : (
        <Text
          size={200}
          style={{ color: tokens.colorNeutralForeground3, display: 'block', marginTop: 16 }}>
          {copy('当前筛选范围没有观测数据。', 'No observations are available for this filter.')}
        </Text>
      )}
    </ConsolePanel>
  )
}

export default function LlmHealthView() {
  const { copy } = useI18n()
  const { isAdmin } = usePlatform()
  const [timeRange, setTimeRange] = useState(() =>
    resolveDateTimeRangePreset(DEFAULT_MONITORING_TIME_RANGE)
  )
  const [apiKeyId, setApiKeyId] = useState('')
  const [providerId, setProviderId] = useState('')
  // Client-side pagination styled after workspace/api-keys.
  const [healthPage, setHealthPage] = useState(1)
  const [healthPageSize, setHealthPageSize] = useState(20)
  const [model, setModel] = useState('')
  const [visibleTokenSeries, setVisibleTokenSeries] = useState<TokenSeriesKey[]>(['total_tokens'])
  const range = timeRange
  const queryRange: ObservabilityRange =
    range.preset === '1h' || range.preset === '1d' || range.preset === '7d'
      ? range.preset
      : 'custom'
  const keys = useQuery({
    queryKey: ['apikey/list', 'observability-options'],
    queryFn: () => apikeyList({ page: 1, page_size: 100 }),
    enabled: isAdmin
  })
  const providers = useQuery({
    queryKey: ['workspace/providers', 'observability-options'],
    queryFn: () => workspaceSupplyProviders(),
    enabled: isAdmin
  })
  const models = useQuery({
    queryKey: ['platform/models', 'observability-options'],
    queryFn: () => platformModels(),
    enabled: isAdmin
  })
  const modelOptions = useMemo(() => {
    return (models.data?.items ?? []).filter(
      item => !providerId || item.providers.some(provider => provider.id === providerId)
    )
  }, [models.data?.items, providerId])
  const query = useQuery({
    queryKey: [
      'usage/observability',
      apiKeyId,
      providerId,
      model,
      queryRange,
      queryRange === 'custom' ? range.from : null,
      queryRange === 'custom' ? range.to : null
    ],
    queryFn: ({ signal }) => {
      const currentRange = resolveDateTimeRangeForRequest(timeRange)
      return observability({
        api_key_id: apiKeyId || undefined,
        provider_id: providerId.trim() || undefined,
        model: model.trim() || undefined,
        range: queryRange,
        from: currentRange.from,
        to: currentRange.to,
        signal
      })
    },
    enabled: isAdmin,
    ...monitoringQueryOptions(timeRange.preset !== 'custom'),
    retry: shouldRetryMetrics,
    // Stop polling when monitoring is not configured: isMetricsNotConfigured(state.state.error) ? false
    refetchInterval: state =>
      isMetricsNotConfigured(state.state.error)
        ? false
        : monitoringQueryOptions(true).refetchInterval
  })
  const data = query.data
  const selectedKey = keys.data?.items.find(key => key.id === apiKeyId)
  const selectedProvider = providers.data?.items.find(provider => provider.id === providerId)
  const selectedModel = modelOptions.find(item => item.id === model)
  const activeTokenSeries: TrendChartSeries[] = TOKEN_SERIES.filter(item =>
    visibleTokenSeries.includes(item.key)
  ).map(item => ({
    key: item.key,
    label: copy(item.zh, item.en),
    color: item.color,
    dashed: item.key !== 'total_tokens'
  }))
  const tokenPoints =
    data?.tokens.points.map(point =>
      trendPoint(
        point.ts,
        {
          total_tokens: point.total_tokens,
          input_tokens: point.input_tokens,
          cached_input_tokens: point.cached_input_tokens,
          cache_write_5m_tokens: point.cache_write_5m_tokens,
          cache_write_1h_tokens: point.cache_write_1h_tokens,
          output_tokens: point.output_tokens,
          reasoning_tokens: point.reasoning_tokens
        },
        copy
      )
    ) ?? []
  const runtimePoints =
    data?.runtime.points.map(point =>
      trendPoint(point.ts, { rpm: point.rpm, tpm: point.tpm, concurrency: point.concurrency }, copy)
    ) ?? []
  const latencyPoints =
    data?.latency.points.map(point =>
      trendPoint(
        point.ts,
        { p50_ms: point.p50_ms, p95_ms: point.p95_ms, p99_ms: point.p99_ms },
        copy
      )
    ) ?? []
  const requestCount = data?.providers.reduce((sum, row) => sum + row.requests, 0)
  const successfulRequests = data?.providers.reduce((sum, row) => sum + row.successful_requests, 0)
  const successRate = requestCount ? ((successfulRequests ?? 0) / requestCount) * 100 : null
  const tokenTrendMax = niceTrendMax(
    tokenPoints.flatMap(point => activeTokenSeries.map(series => point.values[series.key] ?? null))
  )
  const peakRpm = data ? peak(data.runtime.points.map(point => point.rpm)) : null
  const peakTpm = data ? peak(data.runtime.points.map(point => point.tpm)) : null
  const peakConcurrency = data ? peak(data.runtime.points.map(point => point.concurrency)) : null

  const changeProvider = (nextProviderId: string) => {
    setProviderId(nextProviderId)
    setModel(current =>
      nextProviderId &&
      !models.data?.items.some(item => item.id === current && item.providers.some(provider => provider.id === nextProviderId))
        ? ''
        : current
    )
  }
  const clearFilters = () => {
    setApiKeyId('')
    setProviderId('')
    setModel('')
    setTimeRange(resolveDateTimeRangePreset(DEFAULT_MONITORING_TIME_RANGE))
  }
  const toggleTokenSeries = (key: TokenSeriesKey, checked: boolean) => {
    setVisibleTokenSeries(current =>
      checked
        ? [...current.filter(item => item !== key), key]
        : current.filter(item => item !== key)
    )
  }

  if (!isAdmin)
    return (
      <>
        <ConsolePageHeader title={copy('接口健康', 'API Health')} />
        <ConsoleSection>
          <MessageBar intent="warning">
            <MessageBarBody>
              {copy(
                '接口健康仅对平台管理员开放。',
                'API health is available to platform administrators only.'
              )}
            </MessageBarBody>
          </MessageBar>
        </ConsoleSection>
      </>
    )

  return (
    <>
      <ConsolePageHeader title={copy('接口健康', 'API Health')} />
      <ConsoleSection>
        <ConsolePanel>
          <div className="grid items-end gap-3 md:grid-cols-2 xl:grid-cols-[minmax(0,1fr)_minmax(0,1fr)_minmax(0,1fr)_minmax(0,1fr)_auto]">
            <Field label="API Key">
              <Dropdown
                className="w-full"
                selectedOptions={[apiKeyId || 'all']}
                value={
                  selectedKey
                    ? `${selectedKey.owner_name ?? selectedKey.name} · ${selectedKey.request_prefix}`
                    : copy('全部 API Key', 'All API keys')
                }
                onOptionSelect={(_, detail) =>
                  setApiKeyId(detail.optionValue === 'all' ? '' : String(detail.optionValue ?? ''))
                }>
                <Option value="all">{copy('全部 API Key', 'All API keys')}</Option>
                {(keys.data?.items ?? []).map(key => (
                  <Option
                    key={key.id}
                    value={key.id}
                    text={`${key.owner_name ?? key.name} · ${key.request_prefix}`}>
                    {key.owner_name ?? key.name} · {key.request_prefix}
                  </Option>
                ))}
              </Dropdown>
            </Field>
            <Field label={copy('供应商', 'Provider')}>
              <Dropdown
                className="w-full"
                selectedOptions={[providerId || 'all']}
                value={selectedProvider?.name ?? copy('全部供应商', 'All providers')}
                onOptionSelect={(_, detail) =>
                  changeProvider(
                    detail.optionValue === 'all' ? '' : String(detail.optionValue ?? '')
                  )
                }>
                <Option value="all">{copy('全部供应商', 'All providers')}</Option>
                {(providers.data?.items ?? []).map(provider => (
                  <Option key={provider.id} value={provider.id} text={provider.name}>
                    {provider.name}
                  </Option>
                ))}
              </Dropdown>
            </Field>
            <Field label={copy('模型', 'Model')}>
              <Dropdown
                className="w-full"
                disabled={models.isLoading}
                selectedOptions={[model || 'all']}
                value={selectedModel?.id ?? copy('全部模型', 'All models')}
                onOptionSelect={(_, detail) =>
                  setModel(detail.optionValue === 'all' ? '' : String(detail.optionValue ?? ''))
                }>
                <Option value="all">{copy('全部模型', 'All models')}</Option>
                {modelOptions.map(item => (
                  <Option
                    key={item.id}
                    value={item.id}
                    text={item.id}>
                    {item.id}
                  </Option>
                ))}
              </Dropdown>
            </Field>
            <Field label={copy('时间范围', 'Time range')}>
              <DateTimeRangePicker maxDurationDays={7} value={timeRange} onChange={setTimeRange} />
            </Field>
            <Button appearance="secondary" onClick={clearFilters}>
              {copy('清除筛选', 'Clear filters')}
            </Button>
          </div>
        </ConsolePanel>
        <div className="mt-4">
        {query.isLoading && !data ? (
          <Text>{copy('正在加载接口健康数据…', 'Loading API health data…')}</Text>
        ) : query.isError ? (
          <MessageBar intent="error">
            <MessageBarBody>
              {isMetricsNotConfigured(query.error)
                ? copy(
                    '监控尚未接入，暂时没有模拟数据可替代。',
                    'Monitoring is not connected; no simulated data is shown.'
                  )
                : copy(
                    '健康数据暂不可用，请稍后重试。',
                    'Health data is unavailable. Please try again shortly.'
                  )}
              <Button
                appearance="secondary"
                size="small"
                onClick={() => void query.refetch()}
                style={{ marginLeft: 12 }}>
                {copy('重试', 'Retry')}
              </Button>
            </MessageBarBody>
          </MessageBar>
        ) : data ? (
          <div className="workspace-canvas">
            <div className="workspace-metrics">
              <KpiCard
                label={copy('Token 总量', 'Total tokens')}
                value={formatNumber(data.tokens.totals.total_tokens)}
              />
              <KpiCard label={copy('请求数', 'Requests')} value={formatNumber(requestCount)} />
              <KpiCard label={copy('成功率', 'Success rate')} value={formatPercent(successRate)} />
              <KpiCard label={copy('峰值 RPM', 'Peak RPM')} value={formatNumber(peakRpm)} />
              <KpiCard label={copy('峰值 TPM', 'Peak TPM')} value={formatNumber(peakTpm)} />
              <KpiCard
                label={copy('峰值并发', 'Peak concurrency')}
                value={formatNumber(peakConcurrency)}
              />
              <KpiCard
                label={copy('缓存命中率', 'Cache hit rate')}
                value={formatPercent(data.cache.average_hit_rate_percent)}
              />
            </div>
            <ConsolePanel>
              <Text size={300} weight="semibold">
                {copy('Token 趋势', 'Token trend')}
              </Text>
              <div
                aria-label={copy('选择 Token 序列', 'Choose token series')}
                style={{ display: 'flex', flexWrap: 'wrap', gap: '2px 14px', marginTop: 12 }}>
                {TOKEN_SERIES.map(item => (
                  <Checkbox
                    key={item.key}
                    checked={visibleTokenSeries.includes(item.key)}
                    label={copy(item.zh, item.en)}
                    onChange={(_event, detail) =>
                      toggleTokenSeries(item.key, detail.checked === true)
                    }
                  />
                ))}
              </div>
              {tokenPoints.length && activeTokenSeries.length && data.tokens.data_status !== 'empty' ? (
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
                    formatTick={formatNumber}
                    formatValue={formatNumber}
                    height={220}
                    keyboardHint={copy(
                      '使用左右方向键查看各 Token 类型。',
                      'Use the left and right arrow keys to inspect each token type.'
                    )}
                    maxValue={tokenTrendMax}
                    points={tokenPoints}
                    series={activeTokenSeries}
                    unavailableLabel={copy('暂无数据', 'No data')}
                    yAxisWidth={64}
                    yTicks={[0, 0.25, 0.5, 0.75, 1].map(ratio => ratio * tokenTrendMax)}
                  />
                </div>
              ) : (
                <Text
                  size={200}
                  style={{
                    color: tokens.colorNeutralForeground3,
                    display: 'block',
                    marginTop: 16
                  }}>
                  {copy(
                    activeTokenSeries.length ? '当前筛选范围没有 Token 观测数据。' : '请选择需要查看的 Token 序列。',
                    activeTokenSeries.length ? 'No Token observations are available for this filter.' : 'Select a token series to display.'
                  )}
                </Text>
              )}
            </ConsolePanel>
            <div className="grid gap-4 xl:grid-cols-3">
              <TrendPanel title="RPM" points={data.runtime.data_status === 'empty' ? [] : runtimePoints} series={[{ key: 'rpm', label: 'RPM', color: tokens.colorBrandForeground1 }]} />
              <TrendPanel title="TPM" points={data.runtime.data_status === 'empty' ? [] : runtimePoints} series={[{ key: 'tpm', label: 'TPM', color: tokens.colorPaletteBlueForeground2 }]} />
              <TrendPanel title={copy('并发', 'Concurrency')} points={data.runtime.data_status === 'empty' ? [] : runtimePoints} series={[{ key: 'concurrency', label: copy('并发', 'Concurrency'), color: tokens.colorPalettePurpleForeground2 }]} />
            </div>
            <div>
              <TrendPanel
                title={copy('延迟 P50 / P95 / P99', 'Latency P50 / P95 / P99')}
                suffix=" ms"
                points={latencyPoints}
                series={LATENCY_SERIES.map(item => ({
                  key: item.key,
                  label: copy(item.zh, item.en),
                  color: item.color
                }))}
              />
            </div>
            <ConsolePanel>
              <Text size={300} weight="semibold">
                {copy('供应商健康', 'Provider health')}
              </Text>
              {data.providers.length ? (
                <>
                <Table className="mt-3 table-fixed">
                  <TableHeader>
                    <TableRow>
                      <TableHeaderCell className="w-[52%]">
                        {copy('供应商', 'Provider')}
                      </TableHeaderCell>
                      <TableHeaderCell className="w-[24%]">
                        {copy('请求数', 'Requests')}
                      </TableHeaderCell>
                      <TableHeaderCell className="w-[24%]">
                        {copy('成功率', 'Success rate')}
                      </TableHeaderCell>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {data.providers
                      .slice(
                        (Math.min(healthPage, Math.max(1, Math.ceil(data.providers.length / healthPageSize))) - 1) *
                          healthPageSize,
                        Math.min(healthPage, Math.max(1, Math.ceil(data.providers.length / healthPageSize))) *
                          healthPageSize
                      )
                      .map(row => (
                      <TableRow key={row.provider_id}>
                        <TableCell>
                          <Text weight="semibold">
                            {providers.data?.items.find(provider => provider.id === row.provider_id)
                              ?.name ?? row.provider_id}
                          </Text>
                        </TableCell>
                        <TableCell className="font-mono">{formatNumber(row.requests)}</TableCell>
                        <TableCell className="font-mono">
                          {formatPercent(row.success_rate_percent)}
                        </TableCell>
                      </TableRow>
                    ))}
                  </TableBody>
                </Table>
                <TablePager
                  page={Math.min(healthPage, Math.max(1, Math.ceil(data.providers.length / healthPageSize)))}
                  pageSize={healthPageSize}
                  pageSizeOptions={[10, 20]}
                  total={data.providers.length}
                  unitLabel={{ zh: '家供应商', en: 'providers' }}
                  onPage={setHealthPage}
                  onPageSize={setHealthPageSize}
                />
                </>
              ) : (
                <Text
                  size={200}
                  style={{
                    color: tokens.colorNeutralForeground3,
                    display: 'block',
                    marginTop: 12
                  }}>
                  {copy(
                    '当前筛选范围没有供应商观测。',
                    'No provider observations are available for this filter.'
                  )}
                </Text>
              )}
            </ConsolePanel>
          </div>
        ) : null}
        </div>
      </ConsoleSection>
    </>
  )
}
