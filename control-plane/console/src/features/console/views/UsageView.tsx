import './UsageView.styles.css'
import {
  ArrowClockwise20Regular,
  ArrowReset20Regular,
  Search20Regular
} from '@/components/ui/icons'
import { useQuery } from '@tanstack/react-query'
import { useState } from 'react'
import { useNavigate } from 'react-router-dom'

import { Badge, MessageBar, MessageBarBody, Spinner, Table, TableBody, TableCell, TableCellLayout, TableHeader, TableHeaderCell, TableRow, Text } from '@/components/ui/display'
import { Tab, TabList } from '@/components/ui/tabs'
import { Button } from '@/components/ui/button'
import { Dropdown, Option } from '@/components/ui/select'
import { Input } from '@/components/ui/forms'
import { mergeClasses } from '@/components/ui/utils'
import { tokens } from '@/components/ui/tokens'

import * as apis from '@/api/endpoints/console'
import type { UsageSplitRow } from '@/api/types'
import { InteractiveTrendChart } from '@/components/common/InteractiveTrendChart'
import { SkeletonBlock, SkeletonLine } from '@/components/common/PageSkeleton'
import { DataFreshnessInfo } from '@/components/common/DataFreshnessInfo'
import { DataTableViewport } from '@/components/table/DataTable'
import { dataTableClassName } from '@/components/table/dataTableStyles'
import { FamilyModelPicker } from '@/components/models/FamilyModelPicker'
import { KpiCard } from '@/features/console/components/KpiCard'
import { ConsoleInlineFilterBar } from '@/features/console/components/ConsoleInlineFilterBar'
import { ConsolePanel } from '@/features/console/components/ConsolePanel'
import { AnalyticsScopePicker } from '@/features/console/components/AnalyticsScopePicker'
import {
  analyticsScopeQuery,
  type AnalyticsScopeSelection
} from '@/features/console/components/analyticsScope'
import { listAllAnalyticsMembers } from '@/features/console/components/analyticsMembers'
import { DateTimeRangePicker } from '@/features/console/components/DateTimeRangePicker'
import {
  dateTimeRangeBucket,
  resolveDateTimeRangeForRequest,
  resolveDateTimeRangePreset,
  type DateTimeRangeValue
} from '@/features/console/components/dateTimeRange'
import { ProgressBar } from '@/features/console/components/ProgressBar'
import { TablePager } from '@/features/console/components/TablePager'
import { TokenTrendPanel } from '@/features/console/components/TokenTrendPanel'
import { ConsolePageHeader, ConsoleSection } from '@/features/console/layout/ConsoleLayout'
import { useI18n } from '@/i18n/I18nProvider'
import { useCatalogModels } from '@/hooks/useCatalog'
import { formatNumber, formatPercent, formatUsd, formatUsdPrecise } from '@/lib/formatCurrency'
import { niceTrendMax } from '@/lib/trendPresentation'
import { workspacePermissions } from '@/lib/workspacePermissions'
import { useWorkspace } from '@/state/WorkspaceContext'

import { budgetMonitoringView } from './usageBudgetState'
import { usageCacheMetric } from './usageCacheMetric'
import {
  DEFAULT_USAGE_FILTERS,
  tokenTrendRequestForTimeRange,
  type UsageGroup
} from './usageFilterState'
import { usageSplitQuery } from './usageQueryState'
import { usageSpendTrendPoints } from './usageTrendPresentation'

type Group = UsageGroup

// The legacy monthly budget is not an administrator-enforced quota contract.
const legacyBudgetMonitoringAvailable = false

const GROUP_LABEL: Record<Group, { zh: string; en: string }> = {
  member: { zh: '按成员', en: 'By member' },
  key: { zh: '按 API Key', en: 'By API key' },
  model: { zh: '按模型', en: 'By model' }
}

const useUsageFilterStyles = () => ({
  "groupTabs": "apigo-features-console-views-usageview-0-groupTabs",
  "headerControl": "apigo-features-console-views-usageview-1-headerControl",
  "search": "apigo-features-console-views-usageview-2-search",
  "model": "apigo-features-console-views-usageview-3-model",
  "apiKey": "apigo-features-console-views-usageview-4-apiKey",
  "timeRange": "apigo-features-console-views-usageview-5-timeRange",
  "action": "apigo-features-console-views-usageview-6-action",
  "resetLabel": "apigo-features-console-views-usageview-7-resetLabel",
  "resetAction": "apigo-features-console-views-usageview-8-resetAction"
} as const)

function UsageFilterBar({
  apiKeyId,
  apiKeys,
  apiKeysLoading,
  canViewTeamUsage,
  copy,
  effectiveGroup,
  isRefreshing,
  lang,
  modelDraft,
  models,
  modelsError,
  modelsLoading,
  query,
  timeRange,
  onApiKeyChange,
  onApplyModel,
  onGroupChange,
  onModelDraftChange,
  onQueryChange,
  onReset,
  onTimeRangeChange
}: {
  apiKeyId: string
  apiKeys: Array<{ id: string; name: string }>
  apiKeysLoading: boolean
  canViewTeamUsage: boolean
  copy: (zh: string, en: string) => string
  effectiveGroup: Group
  isRefreshing: boolean
  lang: 'zh' | 'en'
  modelDraft: string
  models: Array<{ family: string; name?: string; slug: string }>
  modelsError: boolean
  modelsLoading: boolean
  query: string
  timeRange: DateTimeRangeValue
  onApiKeyChange: (value: string) => void
  onApplyModel: () => void
  onGroupChange: (value: Group) => void
  onModelDraftChange: (value: string) => void
  onQueryChange: (value: string) => void
  onReset: () => void
  onTimeRangeChange: (value: DateTimeRangeValue) => void
}) {
  const styles = useUsageFilterStyles()
  const selectedApiKeyName = apiKeyId
    ? (apiKeys.find(key => key.id === apiKeyId)?.name ??
      copy('已删除的 API Key', 'Deleted API key'))
    : copy('全部 API Key', 'All API keys')

  return (
    <ConsoleInlineFilterBar ariaLabel={copy('用量筛选', 'Usage filters')}>
      <div className={styles.groupTabs}>
        <TabList
          size="small"
          selectedValue={effectiveGroup}
          onTabSelect={(_event, data) => onGroupChange(data.value as Group)}>
          {(['model', 'key', 'member'] as Group[])
            .filter(option => option !== 'member' || canViewTeamUsage)
            .map(option => (
              <Tab key={option} value={option}>
                {GROUP_LABEL[option][lang]}
              </Tab>
            ))}
        </TabList>
      </div>
      <Input
        aria-label={copy('搜索当前分组', 'Search current group')}
        className={mergeClasses(styles.headerControl, styles.search)}
        contentBefore={<Search20Regular />}
        placeholder={copy(
          `搜索${GROUP_LABEL[effectiveGroup].zh}数据`,
          `Search ${GROUP_LABEL[effectiveGroup].en.toLowerCase()} data`
        )}
        type="search"
        value={query}
        onChange={(_event, data) => onQueryChange(data.value)}
      />
      <FamilyModelPicker
        allModelsLabel={copy('全部模型', 'All models')}
        ariaLabel={copy('按模型筛选 Token 趋势', 'Filter token trend by model')}
        className={mergeClasses(styles.headerControl, styles.model)}
        error={modelsError}
        errorLabel={copy('模型目录加载失败', 'Failed to load model catalog')}
        loading={modelsLoading}
        loadingLabel={copy('正在加载模型目录', 'Loading model catalog')}
        models={models}
        noModelsLabel={copy('模型目录为空', 'The model catalog is empty')}
        noResultsLabel={copy('没有匹配的模型', 'No matching models')}
        placeholder={copy('Token 模型', 'Token model')}
        searchPlaceholder={copy('搜索模型家族或模型', 'Search family or model')}
        selection={{
          mode: 'single',
          value: modelDraft,
          onChange: onModelDraftChange
        }}
      />
      <Dropdown
        aria-label={copy('按 API Key 筛选 Token 趋势', 'Filter token trend by API key')}
        className={mergeClasses(styles.headerControl, styles.apiKey)}
        disabled={apiKeysLoading}
        selectedOptions={apiKeyId ? [apiKeyId] : ['all']}
        value={selectedApiKeyName}
        onOptionSelect={(_event, data) =>
          onApiKeyChange(data.optionValue === 'all' ? '' : (data.optionValue ?? ''))
        }>
        <Option value="all">{copy('全部 API Key', 'All API keys')}</Option>
        {apiKeys.map(key => (
          <Option key={key.id} value={key.id} text={key.name}>
            {key.name}
          </Option>
        ))}
      </Dropdown>
      <div className={styles.timeRange}>
        <DateTimeRangePicker
          allowCustom
          presets={['1h', '1d', '7d', '30d']}
          value={timeRange}
          onChange={onTimeRangeChange}
        />
      </div>
      <Button
        appearance="primary"
        className={mergeClasses(styles.headerControl, styles.action)}
        onClick={onApplyModel}>
        {copy('应用筛选', 'Apply filters')}
      </Button>
      <Button
        appearance="secondary"
        aria-label={copy('重置筛选', 'Reset filters')}
        className={mergeClasses(styles.headerControl, styles.action, styles.resetAction)}
        icon={<ArrowReset20Regular />}
        onClick={onReset}>
        <span className={styles.resetLabel}>{copy('重置筛选', 'Reset filters')}</span>
      </Button>
      {isRefreshing ? <Spinner size="tiny" label={copy('更新中', 'Updating')} /> : null}
    </ConsoleInlineFilterBar>
  )
}

const mono: React.CSSProperties = {
  fontFamily: tokens.fontFamilyMonospace,
  fontVariantNumeric: 'tabular-nums'
}

function normalizedPercent(value: number): number {
  if (!Number.isFinite(value)) return 0
  return Math.min(100, Math.max(0, value))
}

function ShareCell({ percent, label }: { percent: number; label: string }) {
  const safePercent = normalizedPercent(percent)
  return (
    <div
      style={{
        display: 'grid',
        gridTemplateColumns: '42px minmax(72px, 1fr)',
        alignItems: 'center',
        gap: 10
      }}>
      <Text size={200} style={mono}>
        {formatPercent(safePercent, 0)}
      </Text>
      <ProgressBar label={label} percent={safePercent} valueText={formatPercent(safePercent, 0)} />
    </div>
  )
}

function UsageViewSkeleton({ label }: { label: string }) {
  return (
    <div aria-label={label} className="workspace-canvas">
      <div className="workspace-metrics">
        {[0, 1, 2, 3].map(item => (
          <div className="workspace-metric space-y-4" key={item}>
            <SkeletonLine className="w-1/2" />
            <SkeletonBlock className="h-9 w-3/4" />
          </div>
        ))}
      </div>
      <div className="workspace-trend-cell space-y-4">
        <SkeletonLine className="w-1/3" />
        <SkeletonBlock className="h-44 w-full" />
      </div>
      <div className="workspace-trend-cell space-y-4">
        <SkeletonLine className="w-1/4" />
        {[0, 1, 2, 3].map(item => (
          <SkeletonLine key={item} className="w-full" />
        ))}
      </div>
    </div>
  )
}

function EmptyTableRow({
  hasQuery,
  colSpan,
  copy
}: {
  hasQuery: boolean
  colSpan: number
  copy: (zh: string, en: string) => string
}) {
  return (
    <TableRow>
      <TableCell
        colSpan={colSpan}
        style={{
          paddingTop: 48,
          paddingBottom: 48,
          textAlign: 'center',
          color: tokens.colorNeutralForeground3
        }}>
        {hasQuery
          ? copy('没有符合搜索条件的数据。', 'No data matches your search.')
          : copy('当前范围内还没有用量数据。', 'No usage data in this range yet.')}
      </TableCell>
    </TableRow>
  )
}

function SplitTable({
  rows,
  group,
  query,
  copy,
  lang
}: {
  rows: UsageSplitRow[]
  group: Group
  query: string
  copy: (zh: string, en: string) => string
  lang: 'zh' | 'en'
}) {
  const showCacheMetrics = group === 'model'
  return (
    <Table
      size="small"
      className={dataTableClassName()}
      style={{ width: '100%', minWidth: showCacheMetrics ? 1020 : 900 }}>
      <TableHeader>
        <TableRow>
          <TableHeaderCell>{GROUP_LABEL[group][lang]}</TableHeaderCell>
          <TableHeaderCell>{copy('请求', 'Requests')}</TableHeaderCell>
          <TableHeaderCell>{copy('输入 Token', 'Input tokens')}</TableHeaderCell>
          <TableHeaderCell>{copy('输出 Token', 'Output tokens')}</TableHeaderCell>
          {showCacheMetrics ? (
            <TableHeaderCell>{copy('缓存命中率', 'Cache hit rate')}</TableHeaderCell>
          ) : null}
          <TableHeaderCell>{copy('费用', 'Cost')}</TableHeaderCell>
          <TableHeaderCell>{copy('占比', 'Share')}</TableHeaderCell>
        </TableRow>
      </TableHeader>
      <TableBody>
        {rows.map(row => {
          const cacheMetric = usageCacheMetric(row, lang)
          return (
            <TableRow key={row.id}>
              <TableCell>
                <TableCellLayout description={row.subtitle || undefined}>
                  {row.label}
                </TableCellLayout>
              </TableCell>
              <TableCell style={mono}>{formatNumber(row.requests)}</TableCell>
              <TableCell style={mono}>{formatNumber(row.input_tokens ?? 0)}</TableCell>
              <TableCell style={mono}>{formatNumber(row.output_tokens ?? 0)}</TableCell>
              {showCacheMetrics ? (
                <TableCell>
                  <TableCellLayout description={cacheMetric.description}>
                    <span style={mono}>{cacheMetric.value}</span>
                  </TableCellLayout>
                </TableCell>
              ) : null}
              <TableCell style={{ ...mono, color: tokens.colorNeutralForeground1 }}>
                {formatUsd(row.cost_usd)}
              </TableCell>
              <TableCell>
                <ShareCell
                  label={copy(`${row.label} 费用占比`, `${row.label} cost share`)}
                  percent={row.share_pct}
                />
              </TableCell>
            </TableRow>
          )
        })}
        {rows.length === 0 ? (
          <EmptyTableRow
            hasQuery={Boolean(query.trim())}
            colSpan={showCacheMetrics ? 7 : 6}
            copy={copy}
          />
        ) : null}
      </TableBody>
    </Table>
  )
}

export default function UsageView() {
  const { copy } = useI18n()
  const { workspace, loading: workspaceLoading } = useWorkspace()
  const modelsQuery = useCatalogModels()
  const navigate = useNavigate()
  const [query, setQuery] = useState<string>(DEFAULT_USAGE_FILTERS.query)
  const [timeRange, setTimeRange] = useState(() =>
    resolveDateTimeRangePreset(DEFAULT_USAGE_FILTERS.timeRangePreset)
  )
  const [group, setGroup] = useState<Group>(DEFAULT_USAGE_FILTERS.group)
  const [page, setPage] = useState(1)
  const [pageSize, setPageSize] = useState(20)
  const [tokenModelDraft, setTokenModelDraft] = useState<string>(DEFAULT_USAGE_FILTERS.model)
  const [tokenModel, setTokenModel] = useState<string>(DEFAULT_USAGE_FILTERS.model)
  const [tokenApiKeyId, setTokenApiKeyId] = useState<string>(DEFAULT_USAGE_FILTERS.apiKeyId)
  const [scopeState, setScopeState] = useState<{
    workspaceId: string
    selection: AnalyticsScopeSelection
  }>({ workspaceId: '', selection: { scope: 'workspace', memberId: '' } })

  const lang = copy('zh', 'en') as 'zh' | 'en'
  const workspaceId = workspace?.id ?? ''
  const permissions = workspace
    ? workspacePermissions(workspace)
    : workspacePermissions({ type: 'personal', role: 'owner' })
  const scopeSelection: AnalyticsScopeSelection =
    scopeState.workspaceId === workspaceId
      ? scopeState.selection
      : { scope: permissions.canViewTeamUsage ? 'workspace' : 'self', memberId: '' }
  const scopeQuery = analyticsScopeQuery(scopeSelection)
  const scopeMembersQuery = useQuery({
    queryKey: ['member/list', workspaceId, 'analytics-scope-options'],
    queryFn: () => listAllAnalyticsMembers(workspaceId),
    enabled: Boolean(workspaceId) && permissions.canViewTeamUsage,
    staleTime: 60_000
  })
  const effectiveGroup: Group =
    (!permissions.canViewTeamUsage || scopeSelection.scope !== 'workspace') && group === 'member'
      ? 'model'
      : group

  const summaryQuery = useQuery({
    queryKey: ['usage/summary', workspaceId, scopeSelection, timeRange.from, timeRange.to],
    queryFn: () => {
      const requestRange = resolveDateTimeRangeForRequest(timeRange)
      return apis.usageSummary({
        workspace_id: workspaceId,
        ...scopeQuery,
        range: 'custom',
        from: requestRange.from,
        to: requestRange.to
      })
    },
    enabled: Boolean(workspaceId)
  })
  const trendQuery = useQuery({
    queryKey: [
      'usage/trend',
      workspaceId,
      scopeSelection,
      timeRange.from,
      timeRange.to,
      'cost_usd'
    ],
    queryFn: () => {
      const requestRange = resolveDateTimeRangeForRequest(timeRange)
      return apis.usageTrend({
        workspace_id: workspaceId,
        ...scopeQuery,
        range: 'custom',
        from: requestRange.from,
        to: requestRange.to,
        bucket: dateTimeRangeBucket(requestRange),
        metric: 'cost_usd'
      })
    },
    enabled: Boolean(workspaceId)
  })
  const splitQuery = useQuery({
    queryKey: [
      'usage/split',
      workspaceId,
      scopeSelection,
      timeRange.from,
      timeRange.to,
      effectiveGroup,
      query.trim(),
      page,
      pageSize
    ],
    queryFn: () => {
      const requestRange = resolveDateTimeRangeForRequest(timeRange)
      return apis.usageSplit({
        ...usageSplitQuery({
          workspaceId,
          range: 'custom',
          from: requestRange.from,
          to: requestRange.to,
          group: effectiveGroup,
          query,
          page,
          pageSize
        }),
        ...scopeQuery
      })
    },
    enabled: Boolean(workspaceId)
  })
  const guardsQuery = useQuery({
    queryKey: ['usage/guards', workspaceId],
    queryFn: () => apis.usageGuards(workspaceId),
    enabled: legacyBudgetMonitoringAvailable && Boolean(workspaceId) && permissions.canManageWorkspace
  })
  const tokenApiKeysQuery = useQuery({
    queryKey: ['apikey/list', workspaceId, 'token-trend-options'],
    queryFn: () =>
      apis.apikeyList({ workspace_id: workspaceId, page: 1, page_size: 100, status: 'all' }),
    enabled: Boolean(workspaceId)
  })

  const criticalQueries = [summaryQuery, trendQuery, splitQuery]
  const isInitialLoading =
    workspaceLoading || criticalQueries.some(item => item.isLoading && item.data == null)
  const failedQuery = criticalQueries.find(item => item.isError)
  const isRefreshing = criticalQueries.some(item => item.isFetching) && !isInitialLoading
  const trendData = usageSpendTrendPoints(trendQuery.data?.points ?? [], lang, copy('时间', 'Time'))
  const trendMax = niceTrendMax(trendData.map(point => point.values.spend))
  const trendTicks = [0, 0.25, 0.5, 0.75, 1].map(ratio => trendMax * ratio)
  const trendUnit = trendQuery.data?.unit ?? 'USD'
  const budget = budgetMonitoringView(guardsQuery.data)
  const tokenTrendRequest = tokenTrendRequestForTimeRange(timeRange)

  const retry = () => {
    void summaryQuery.refetch()
    void trendQuery.refetch()
    void splitQuery.refetch()
  }

  const resetUsageFilters = () => {
    setGroup(DEFAULT_USAGE_FILTERS.group)
    setQuery(DEFAULT_USAGE_FILTERS.query)
    setTokenModelDraft(DEFAULT_USAGE_FILTERS.model)
    setTokenModel(DEFAULT_USAGE_FILTERS.model)
    setTokenApiKeyId(DEFAULT_USAGE_FILTERS.apiKeyId)
    setTimeRange(resolveDateTimeRangePreset(DEFAULT_USAGE_FILTERS.timeRangePreset))
    setPage(1)
  }

  return (
    <>
      <ConsolePageHeader
        inlineActions
        title={copy('用量统计', 'Usage')}
        titleAdornment={<DataFreshnessInfo kind="usageDashboard" />}
        actions={
          <div style={{ display: 'flex', alignItems: 'center', gap: 8, minWidth: 0 }}>
            <AnalyticsScopePicker
              canViewWorkspace={permissions.canViewTeamUsage}
              members={scopeMembersQuery.data ?? []}
              selection={scopeSelection}
              onChange={selection => {
                setScopeState({ workspaceId, selection })
                setGroup(current =>
                  selection.scope !== 'workspace' && current === 'member' ? 'model' : current
                )
                setTokenApiKeyId('')
                setPage(1)
              }}
            />
            <UsageFilterBar
              apiKeyId={tokenApiKeyId}
              apiKeys={
                scopeSelection.scope === 'workspace' ? (tokenApiKeysQuery.data?.items ?? []) : []
              }
              apiKeysLoading={tokenApiKeysQuery.isLoading}
              canViewTeamUsage={
                permissions.canViewTeamUsage && scopeSelection.scope === 'workspace'
              }
              copy={copy}
              effectiveGroup={effectiveGroup}
              isRefreshing={isRefreshing}
              lang={lang}
              modelDraft={tokenModelDraft}
              models={modelsQuery.data ?? []}
              modelsError={modelsQuery.isError}
              modelsLoading={modelsQuery.isLoading}
              query={query}
              timeRange={timeRange}
              onApiKeyChange={setTokenApiKeyId}
              onApplyModel={() => setTokenModel(tokenModelDraft.trim())}
              onGroupChange={value => {
                setGroup(value)
                setQuery('')
                setPage(1)
              }}
              onModelDraftChange={setTokenModelDraft}
              onQueryChange={value => {
                setQuery(value)
                setPage(1)
              }}
              onReset={resetUsageFilters}
              onTimeRangeChange={value => {
                setTimeRange(value)
                setPage(1)
              }}
            />
          </div>
        }
      />
      <ConsoleSection>
        {isInitialLoading ? (
          <UsageViewSkeleton label={copy('正在加载用量数据', 'Loading usage data')} />
        ) : failedQuery ? (
          <MessageBar intent="error">
            <MessageBarBody>
              <div
                style={{
                  display: 'flex',
                  alignItems: 'center',
                  justifyContent: 'space-between',
                  gap: 16
                }}>
                <span>
                  {copy(
                    '用量数据加载失败，请稍后重试。',
                    'Usage data failed to load. Please try again.'
                  )}
                  {failedQuery.error instanceof Error ? ` ${failedQuery.error.message}` : ''}
                </span>
                <Button appearance="secondary" size="small" onClick={retry}>
                  {copy('重试', 'Retry')}
                </Button>
              </div>
            </MessageBarBody>
          </MessageBar>
        ) : (
          <div className="workspace-canvas">
            <div className="workspace-metrics">
              <KpiCard
                label={copy('请求数', 'Requests')}
                value={formatNumber(summaryQuery.data?.requests ?? 0)}
              />
              <KpiCard
                label={copy('输入 Token', 'Input tokens')}
                value={formatNumber(summaryQuery.data?.input_tokens ?? 0)}
              />
              <KpiCard
                label={copy('输出 Token', 'Output tokens')}
                value={formatNumber(summaryQuery.data?.output_tokens ?? 0)}
              />
              <KpiCard
                label={copy('总费用', 'Total cost')}
                value={formatUsd(summaryQuery.data?.cost_usd ?? 0)}
              />
            </div>

            {legacyBudgetMonitoringAvailable && permissions.canManageWorkspace ? (
              <ConsolePanel>
                <div
                  style={{
                    display: 'flex',
                    alignItems: 'flex-start',
                    justifyContent: 'space-between',
                    flexWrap: 'wrap',
                    gap: 16
                  }}>
                  <div style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
                    <Text size={300} weight="semibold">
                      {copy('月度消费预算', 'Monthly spend budget')}
                    </Text>
                    <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
                      {copy(
                        '本页只读展示预算与通知进度；设置由账单页面统一管理。',
                        'This page shows budget and notification progress as read-only. Manage settings from Billing.'
                      )}
                    </Text>
                  </div>
                  <Button
                    appearance="secondary"
                    disabled={guardsQuery.isLoading}
                    onClick={() => navigate('/workspace/billing#budget-monitoring')}>
                    {copy('管理消费预算', 'Manage spend budget')}
                  </Button>
                </div>

                {guardsQuery.isError ? (
                  <MessageBar intent="error" style={{ marginTop: 16 }}>
                    <MessageBarBody>
                      {copy(
                        '月度消费预算暂时无法加载，不影响其他用量数据。',
                        'The monthly spend budget is unavailable. Other usage data is unaffected.'
                      )}
                      <Button
                        appearance="transparent"
                        size="small"
                        onClick={() => void guardsQuery.refetch()}>
                        {copy('重试', 'Retry')}
                      </Button>
                    </MessageBarBody>
                  </MessageBar>
                ) : guardsQuery.isLoading ? (
                  <div
                    aria-busy="true"
                    aria-label={copy('正在加载月度消费预算', 'Loading monthly spend budget')}
                    className="workspace-metrics workspace-metrics--three mt-4">
                    {[0, 1, 2].map(item => (
                      <div className="workspace-metric space-y-3" key={item}>
                        <SkeletonLine className="w-1/2" />
                        <SkeletonBlock className="h-7 w-3/4" />
                      </div>
                    ))}
                  </div>
                ) : (
                  <div
                    style={{
                      display: 'flex',
                      flexDirection: 'column',
                      gap: 12,
                      marginTop: 18
                    }}>
                    <div
                      style={{
                        display: 'flex',
                        flexWrap: 'wrap',
                        alignItems: 'baseline',
                        gap: 8
                      }}>
                      <Text size={500} weight="semibold" style={mono}>
                        {formatUsd(guardsQuery.data?.month_spend_usd ?? 0)}
                      </Text>
                      {budget.configured ? (
                        <Text size={300} style={{ color: tokens.colorNeutralForeground3 }}>
                          {copy(
                            `/ ${formatUsd(guardsQuery.data!.monthly_budget_usd!)}，剩余 ${formatUsd(budget.remaining)}`,
                            `/ ${formatUsd(guardsQuery.data!.monthly_budget_usd!)} · ${formatUsd(budget.remaining)} remaining`
                          )}
                        </Text>
                      ) : (
                        <Badge appearance="tint" color="subtle">
                          {copy('未设置消费预算', 'No spend budget set')}
                        </Badge>
                      )}
                    </div>
                    {budget.configured ? (
                      <>
                        <ProgressBar
                          label={copy('月度消费预算使用进度', 'Monthly spend budget usage')}
                          percent={budget.percent}
                          tone={budget.notificationStage === 'below_80' ? 'accent' : 'warn'}
                          valueText={formatPercent(budget.percent, 0)}
                        />
                        <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
                          {budget.notificationStage === 'reached_100'
                            ? copy(
                                '已达到 100% 预算通知档位。',
                                'The 100% budget notification level has been reached.'
                              )
                            : budget.notificationStage === 'reached_80'
                              ? copy(
                                  '已达到 80% 预算通知档位。',
                                  'The 80% budget notification level has been reached.'
                                )
                              : copy(
                                  '本月消费达到预算的 80% 和 100% 时分别通知一次。',
                                  'One notification is sent at 80% and another at 100% of the monthly budget.'
                                )}
                        </Text>
                        <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
                          {budget.estimatedDays == null
                            ? copy(
                                '当前数据不足以预测预算耗尽时间。',
                                'Not enough data to estimate budget exhaustion.'
                              )
                            : budget.estimatedDays === 0
                              ? copy('本月预算已达到。', 'The monthly budget has been reached.')
                              : copy(
                                  `按最近消费速度，预计 ${budget.estimatedDays} 天后达到预算。`,
                                  `At the recent spend rate, the budget is estimated to be reached in ${budget.estimatedDays} days.`
                                )}
                        </Text>
                      </>
                    ) : null}
                  </div>
                )}
              </ConsolePanel>
            ) : null}

            <ConsolePanel>
              <div
                style={{
                  display: 'flex',
                  alignItems: 'center',
                  justifyContent: 'space-between',
                  gap: 16
                }}>
                <Text size={300} weight="semibold">
                  {copy('消费趋势', 'Spend trend')}
                </Text>
                <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
                  {timeRange.preset === '1h'
                    ? copy('最近 1 小时', 'Last 1 hour')
                    : timeRange.preset === '1d'
                      ? copy('最近 1 天', 'Last 1 day')
                      : timeRange.preset === '7d'
                        ? copy('最近 7 天', 'Last 7 days')
                        : copy('自定义范围', 'Custom range')}
                </Text>
              </div>
              <div style={{ marginTop: 16 }}>
                {trendData.length > 0 ? (
                  <InteractiveTrendChart
                    ariaLabel={copy(`消费金额趋势 · ${trendUnit}`, `Spend trend · ${trendUnit}`)}
                    colors={{
                      background: tokens.colorNeutralBackground1,
                      border: tokens.colorNeutralStroke1,
                      focus: tokens.colorBrandForeground1,
                      grid: tokens.colorNeutralStroke2,
                      muted: tokens.colorNeutralForeground3,
                      text: tokens.colorNeutralForeground1
                    }}
                    formatTick={formatUsdPrecise}
                    formatValue={formatUsdPrecise}
                    height={220}
                    keyboardHint={copy(
                      '使用左右方向键查看消费金额',
                      'Use the left and right arrow keys to inspect spend'
                    )}
                    maxValue={trendMax}
                    points={trendData}
                    series={[
                      {
                        key: 'spend',
                        label: copy(`消费金额 · ${trendUnit}`, `Spend · ${trendUnit}`),
                        color: tokens.colorBrandForeground1
                      }
                    ]}
                    unavailableLabel={copy('暂无数据', 'No data')}
                    yAxisWidth={56}
                    yTicks={trendTicks}
                  />
                ) : (
                  <div
                    style={{
                      display: 'grid',
                      placeItems: 'center',
                      height: 192,
                      color: tokens.colorNeutralForeground3
                    }}>
                    {copy('当前范围内没有趋势数据。', 'No trend data in this range.')}
                  </div>
                )}
              </div>
            </ConsolePanel>

            <ConsolePanel>
              <TokenTrendPanel
                analyticsScope={scopeSelection.scope}
                memberId={scopeSelection.scope === 'member' ? scopeSelection.memberId : undefined}
                apiKeyId={tokenApiKeyId || undefined}
                model={tokenModel || undefined}
                from={tokenTrendRequest.from}
                scopeLabel={
                  tokenApiKeyId
                    ? copy('API Key 范围', 'API key scope')
                    : tokenModel
                      ? copy('模型范围', 'Model scope')
                      : copy('Workspace 范围', 'Workspace scope')
                }
                range={tokenTrendRequest.range}
                title={copy('Token 趋势', 'Token trend')}
                to={tokenTrendRequest.to}
                workspaceId={workspaceId}
              />
            </ConsolePanel>

            <ConsolePanel style={{ maxWidth: '100%' }}>
              <div
                style={{
                  display: 'flex',
                  flexWrap: 'wrap',
                  alignItems: 'flex-end',
                  justifyContent: 'space-between',
                  gap: 16
                }}>
                <div style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
                  <Text size={300} weight="semibold">
                    {copy('费用归因', 'Cost attribution')}
                  </Text>
                  <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
                    {copy(
                      '按成员、API Key 或模型查看请求、Token、费用和占比。',
                      'Review requests, tokens, cost and share by member, API key or model.'
                    )}
                  </Text>
                </div>
                <div style={{ alignItems: 'center', display: 'flex', flexWrap: 'wrap', gap: 8 }}>
                  <Text size={200} style={{ ...mono, color: tokens.colorNeutralForeground2 }}>
                    {copy('范围总费用', 'Scope cost')}{' '}
                    {formatUsd(splitQuery.data?.total_cost_usd ?? 0)}
                  </Text>
                  <Button
                    appearance="subtle"
                    aria-label={copy('刷新用量表格', 'Refresh usage table')}
                    disabled={splitQuery.isFetching}
                    icon={<ArrowClockwise20Regular />}
                    size="small"
                    onClick={() => void splitQuery.refetch()}>
                    {copy('刷新', 'Refresh')}
                  </Button>
                </div>
              </div>

              <DataTableViewport style={{ marginTop: 18 }}>
                <SplitTable
                  rows={splitQuery.data?.rows ?? []}
                  group={effectiveGroup}
                  query={query}
                  copy={copy}
                  lang={lang}
                />
              </DataTableViewport>
              <TablePager
                page={page}
                pageSize={pageSize}
                total={splitQuery.data?.total ?? 0}
                onPage={setPage}
                onPageSize={setPageSize}
                onRefresh={() => void splitQuery.refetch()}
                isRefreshing={splitQuery.isFetching}
              />
            </ConsolePanel>
          </div>
        )}
      </ConsoleSection>
    </>
  )
}
