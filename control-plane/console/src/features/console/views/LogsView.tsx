import { ConsolePanel } from '@/features/console/components/ConsolePanel'
import './LogsView.styles.css'
import { Check, Copy } from 'lucide-react'
import { useQuery } from '@tanstack/react-query'
import { useMemo, useState } from 'react'

import { Badge, Table, TableBody, TableCell, TableHeader, TableHeaderCell, TableRow, Text } from '@/components/ui/display'
import { Button } from '@/components/ui/button'
import { Dropdown, Option } from '@/components/ui/select'
import { Field } from '@/components/ui/forms'
import { mergeClasses } from '@/components/ui/utils'
import { tokens } from '@/components/ui/tokens'

import * as apis from '@/api/endpoints/console'
import { FamilyModelPicker } from '@/components/models/FamilyModelPicker'
import { LlmRequestDetailDrawer } from '@/features/console/components/LlmRequestDetailDrawer'
import { AnalyticsScopePicker } from '@/features/console/components/AnalyticsScopePicker'
import {
  analyticsScopeQuery,
  type AnalyticsScopeSelection
} from '@/features/console/components/analyticsScope'
import { ConsoleTableSkeleton } from '@/features/console/components/ConsoleLoadingSkeleton'
import { QueryFilterBar, type QueryFilterTag } from '@/features/console/components/QueryFilterBar'
import { resolveDateTimeRangeFromUrl } from '@/features/console/components/dateTimeRange'
import { TablePager } from '@/features/console/components/TablePager'
import { DataFreshnessInfo } from '@/components/common/DataFreshnessInfo'
import { DataTableViewport } from '@/components/table/DataTable'
import {
  dataTableClassName
} from '@/components/table/dataTableStyles'
import { Toast } from '@/features/console/components/Toast'
import { ConsolePageHeader, ConsoleSection } from '@/features/console/layout/ConsoleLayout'
import { toLegacyLog, useWorkspace } from '@/features/console/state/legacyWorkspace'
import {
  readEnumQueryParam,
  readQueryParam,
  replaceManagedQueryParams
} from '@/features/console/state/queryFilterUrl'
import { useUrlFilterState } from '@/features/console/state/useUrlFilterState'
import { useCatalogModels } from '@/hooks/useCatalog'
import { useI18n } from '@/i18n/I18nProvider'
import { copyTextToClipboard } from '@/lib/clipboard'
import { formatBrowserDateTime } from '@/lib/dateTime'
import { formatNumber } from '@/lib/formatCurrency'
import { formatDetailedUsd, totalTokenCount } from '@/lib/llmRequestLogFormatting'
import {
  initialAppliedLogsFilters,
  logsFilterScope,
  logsListQueryInput,
  resolveLogsFilters,
  type LogsFilterDraft,
  type LogsFilterValidationError,
  type LogsStatusFilter
} from './logsQueryFilters'

const mono: React.CSSProperties = {
  fontVariantNumeric: 'tabular-nums',
  fontFamily: 'var(--font-mono)'
}

const useLogsTableStyles = () => ({
  "filterError": "apigo-features-console-views-logsview-0-filterError",
  "scrollViewport": "apigo-features-console-views-logsview-1-scrollViewport",
  "table": "apigo-features-console-views-logsview-2-table",
  "headerCell": "apigo-features-console-views-logsview-3-headerCell",
  "row": "apigo-features-console-views-logsview-4-row",
  "cell": "apigo-features-console-views-logsview-5-cell",
  "numeric": "apigo-features-console-views-logsview-6-numeric",
  "numericHeader": "apigo-features-console-views-logsview-7-numericHeader",
  "status": "apigo-features-console-views-logsview-8-status",
  "statusHeader": "apigo-features-console-views-logsview-9-statusHeader",
  "requestActions": "apigo-features-console-views-logsview-10-requestActions",
  "requestLink": "apigo-features-console-views-logsview-11-requestLink",
  "modelCellContent": "apigo-features-console-views-logsview-12-modelCellContent",
  "modelText": "apigo-features-console-views-logsview-13-modelText",
  "policyBadge": "apigo-features-console-views-logsview-14-policyBadge",
  "policyLink": "apigo-features-console-views-logsview-15-policyLink",
  "summaryValue": "apigo-features-console-views-logsview-16-summaryValue",
  "selectedSummary": "apigo-features-console-views-logsview-17-selectedSummary"
} as const)

function compactRequestId(id: string): string {
  if (id.length <= 22) return id
  return `${id.slice(0, 8)}…${id.slice(-8)}`
}

function logsDraftFromSearchParams(params: URLSearchParams): LogsFilterDraft {
  const requestedTime = readEnumQueryParam(params, 'range', ['1h', '1d', '7d', 'custom'], '7d')
  const from = readQueryParam(params, 'from')
  const to = readQueryParam(params, 'to')
  const timeRange = resolveDateTimeRangeFromUrl(requestedTime, from, to)

  return {
    query: readQueryParam(params, 'q'),
    status: readEnumQueryParam(params, 'status', ['all', 'ok', 'fail'], 'all'),
    memberId: readQueryParam(params, 'member_id'),
    keyId: readQueryParam(params, 'key_id'),
    model: readQueryParam(params, 'model'),
    time: timeRange.preset === '30d' ? 'custom' : timeRange.preset,
    from: timeRange.from,
    to: timeRange.to
  }
}

export default function LogsView() {
  const styles = useLogsTableStyles()
  const { copy } = useI18n()
  const { workspace, permissions } = useWorkspace()
  const modelsQuery = useCatalogModels()
  const {
    applied: urlFilters,
    draft: draftFilters,
    setDraft: setDraftFilters,
    setSearchParams
  } = useUrlFilterState(logsDraftFromSearchParams)
  const appliedFilters = useMemo(() => {
    const resolved = resolveLogsFilters(urlFilters)
    const filters = resolved.ok ? resolved.filters : initialAppliedLogsFilters
    return { ...filters, memberId: undefined }
  }, [urlFilters])
  const [queryRevision, setQueryRevision] = useState(0)
  const [filterError, setFilterError] = useState<LogsFilterValidationError | null>(null)
  const [selectedId, setSelectedId] = useState<string | null>(null)
  const [drawerId, setDrawerId] = useState<string | null>(null)
  const [toast, setToast] = useState<{ message: string; visible: boolean }>({
    message: '',
    visible: false
  })
  const [copied, setCopied] = useState<string | null>(null)
  const [pageSize, setPageSize] = useState(20)
  const [scopeState, setScopeState] = useState<{
    workspaceId: string
    selection: AnalyticsScopeSelection
  }>({ workspaceId: '', selection: { scope: 'workspace', memberId: '' } })
  const scopeSelection: AnalyticsScopeSelection =
    scopeState.workspaceId === workspace.id
      ? scopeState.selection
      : { scope: permissions.canViewTeamUsage ? 'workspace' : 'self', memberId: '' }
  const scopeQuery = analyticsScopeQuery(scopeSelection)

  const pageScope = `${workspace.id}:${logsFilterScope(appliedFilters, queryRevision)}`
  const [pageState, setPageState] = useState({ scope: pageScope, page: 1 })
  const page = pageState.scope === pageScope ? pageState.page : 1
  const setPage = (nextPage: number) => setPageState({ scope: pageScope, page: nextPage })
  const logsQuery = useQuery({
    queryKey: [
      'logs/list',
      workspace.id,
      permissions.scope,
      scopeSelection,
      appliedFilters.query,
      appliedFilters.status,
      appliedFilters.memberId,
      appliedFilters.keyId,
      appliedFilters.model,
      appliedFilters.time,
      appliedFilters.from,
      appliedFilters.to,
      queryRevision,
      page,
      pageSize
    ],
    queryFn: () =>
      apis.logsList({
        ...logsListQueryInput(workspace.id, appliedFilters, page, pageSize),
        ...scopeQuery
      }),
    enabled: Boolean(workspace.id)
  })
  const pagedLogs = useMemo(
    () => (logsQuery.data?.items ?? []).map(toLegacyLog),
    [logsQuery.data?.items]
  )
  const filteredTotal = logsQuery.data?.total ?? 0
  const isInitialLoading = logsQuery.isLoading && logsQuery.data == null

  // Note: do NOT reset selectedId on drawer close — selection persists per spec.

  const detailQuery = useQuery({
    queryKey: ['logs/detail', workspace.id, scopeSelection, drawerId],
    queryFn: () =>
      apis.logsDetail({
        workspace_id: workspace.id,
        request_id: drawerId!,
        ...scopeQuery
      }),
    enabled: Boolean(drawerId)
  })

  function openLog(id: string) {
    setSelectedId(id)
    setDrawerId(id)
  }

  async function handleCopyId(id: string) {
    const result = await copyTextToClipboard(id)
    if (result.ok) {
      setCopied(id)
      window.setTimeout(() => setCopied(prev => (prev === id ? null : prev)), 1600)
    }
  }

  async function handleCopySnippet(text: string) {
    const result = await copyTextToClipboard(text)
    setToast({
      message: result.ok
        ? copy('请求示例已复制', 'Snippet copied')
        : copy('复制失败', 'Copy failed'),
      visible: true
    })
  }

  const statusOptions: LogsStatusFilter[] = ['all', 'ok', 'fail']
  const draftTimeRange = {
    preset: draftFilters.time,
    from: draftFilters.from,
    to: draftFilters.to
  }

  function applyFilters(nextDraft = draftFilters) {
    const result = resolveLogsFilters(nextDraft)
    if (!result.ok) {
      setFilterError(result.error)
      return
    }

    setFilterError(null)
    setDraftFilters(nextDraft)
    setQueryRevision(current => current + 1)
    setSearchParams(
      current =>
        replaceManagedQueryParams(
          current,
          {
            q: result.filters.query,
            status: result.filters.status,
            member_id: result.filters.memberId,
            key_id: result.filters.keyId,
            model: result.filters.model,
            range: result.filters.time,
            from: result.filters.from,
            to: result.filters.to
          },
          ['all', '7d']
        ),
      { replace: true }
    )
  }

  function filterErrorMessage(error: LogsFilterValidationError): string {
    if (error === 'custom_range_required') {
      return copy('请选择开始和结束时间。', 'Choose both a start and an end time.')
    }
    if (error === 'custom_range_invalid') {
      return copy('请输入有效的开始和结束时间。', 'Enter a valid start and end time.')
    }
    if (error === 'custom_range_order') {
      return copy('结束时间必须晚于开始时间。', 'The end time must be after the start time.')
    }
    return copy('自定义时间范围不能超过 30 天。', 'A custom range cannot exceed 30 days.')
  }

  const filterTags: QueryFilterTag[] = [
    ...(appliedFilters.status !== 'all'
      ? [
          {
            id: 'status',
            label: copy('状态', 'Status'),
            value: appliedFilters.status === 'ok' ? copy('成功', 'Success') : copy('失败', 'Failed')
          }
        ]
      : []),
    ...(appliedFilters.memberId
      ? [
          {
            id: 'memberId',
            label: copy('成员', 'Member'),
            value:
              workspace.members?.find(member => member.id === appliedFilters.memberId)?.name ??
              appliedFilters.memberId
          }
        ]
      : []),
    ...(appliedFilters.keyId
      ? [
          {
            id: 'keyId',
            label: 'API Key',
            value:
              workspace.apiKeys.find(key => key.id === appliedFilters.keyId)?.name ??
              appliedFilters.keyId
          }
        ]
      : []),
    ...(appliedFilters.model
      ? [
          {
            id: 'model',
            label: copy('模型', 'Model'),
            value: appliedFilters.model
          }
        ]
      : [])
  ]

  function appliedLogsDraft(): LogsFilterDraft {
    return {
      query: appliedFilters.query,
      status: appliedFilters.status,
      memberId: appliedFilters.memberId ?? '',
      keyId: appliedFilters.keyId ?? '',
      model: appliedFilters.model ?? '',
      time: appliedFilters.time,
      from: appliedFilters.from ?? draftFilters.from,
      to: appliedFilters.to ?? draftFilters.to
    }
  }

  function removeFilter(id: string) {
    const next = appliedLogsDraft()
    if (id === 'status') next.status = 'all'
    if (id === 'memberId') next.memberId = ''
    if (id === 'keyId') next.keyId = ''
    if (id === 'model') next.model = ''
    applyFilters(next)
  }

  function clearAllFilters() {
    applyFilters({
      ...draftFilters,
      query: '',
      status: 'all',
      memberId: '',
      keyId: '',
      model: ''
    })
  }

  function restoreStructuredDraftFilters() {
    setDraftFilters(current => ({
      ...current,
      status: appliedFilters.status,
      memberId: appliedFilters.memberId ?? '',
      keyId: appliedFilters.keyId ?? '',
      model: appliedFilters.model ?? ''
    }))
  }

  const filterBar = (
    <QueryFilterBar
      inline
      appliedFiltersLabel={copy('已应用', 'Applied')}
      applyLabel={copy('应用筛选', 'Apply filters')}
      clearAllLabel={copy('清除全部', 'Clear all')}
      closeLabel={copy('关闭筛选', 'Close filters')}
      overflowFiltersLabel={copy('个更多筛选', 'more filters')}
      filterHeading={copy('高级筛选', 'Advanced filters')}
      filterLabel={copy('筛选', 'Filters')}
      loading={logsQuery.isFetching}
      resetLabel={copy('重置', 'Reset')}
      searchLabel={copy('查询', 'Search')}
      searchPlaceholder={copy(
        '搜索请求 ID、成员、API Key 或模型',
        'Search request ID, member, API key or model'
      )}
      searchValue={draftFilters.query}
      tags={filterTags}
      timeRange={draftTimeRange}
      onApply={() => applyFilters()}
      onCancelFilters={restoreStructuredDraftFilters}
      onClearAll={clearAllFilters}
      onFilterOpen={restoreStructuredDraftFilters}
      onRemoveFilter={removeFilter}
      onResetFilters={() =>
        setDraftFilters(current => ({
          ...current,
          status: 'all',
          memberId: '',
          keyId: '',
          model: ''
        }))
      }
      onSearchValueChange={value => setDraftFilters(current => ({ ...current, query: value }))}
      onTimeRangeChange={value => {
        applyFilters({
          ...appliedLogsDraft(),
          time: value.preset === '30d' ? 'custom' : value.preset,
          from: value.from,
          to: value.to
        })
        setFilterError(null)
      }}
      filterContent={
        <>
          <Field label={copy('状态', 'Status')}>
            <Dropdown
              selectedOptions={[draftFilters.status]}
              value={
                draftFilters.status === 'all'
                  ? copy('全部状态', 'All statuses')
                  : draftFilters.status === 'ok'
                    ? copy('成功', 'Success')
                    : copy('失败', 'Failed')
              }
              onOptionSelect={(_, data) =>
                setDraftFilters(current => ({
                  ...current,
                  status: data.optionValue as LogsStatusFilter
                }))
              }>
              {statusOptions.map(option => (
                <Option key={option} value={option}>
                  {option === 'all'
                    ? copy('全部状态', 'All statuses')
                    : option === 'ok'
                      ? copy('成功', 'Success')
                      : copy('失败', 'Failed')}
                </Option>
              ))}
            </Dropdown>
          </Field>
          <Field label="API Key">
            <Dropdown
              selectedOptions={[draftFilters.keyId || 'all']}
              value={
                workspace.apiKeys.find(key => key.id === draftFilters.keyId)?.name ??
                copy('全部 API Key', 'All API keys')
              }
              onOptionSelect={(_, data) =>
                setDraftFilters(current => ({
                  ...current,
                  keyId: data.optionValue === 'all' ? '' : String(data.optionValue ?? '')
                }))
              }>
              <Option value="all">{copy('全部 API Key', 'All API keys')}</Option>
              {workspace.apiKeys.map(key => (
                <Option key={key.id} text={`${key.name} ${key.requestPrefix}`} value={key.id}>
                  {key.name} · {key.requestPrefix}
                </Option>
              ))}
            </Dropdown>
          </Field>
          <Field label={copy('模型', 'Model')}>
            <FamilyModelPicker
              allModelsLabel={copy('全部模型', 'All models')}
              ariaLabel={copy('选择模型筛选条件', 'Choose model filter')}
              error={modelsQuery.isError}
              errorLabel={copy('模型目录加载失败', 'Failed to load model catalog')}
              loading={modelsQuery.isLoading}
              loadingLabel={copy('正在加载模型目录', 'Loading model catalog')}
              models={modelsQuery.data ?? []}
              noModelsLabel={copy('模型目录为空', 'The model catalog is empty')}
              noResultsLabel={copy('没有匹配的模型', 'No matching models')}
              placeholder={copy('选择模型', 'Choose a model')}
              searchPlaceholder={copy('搜索模型家族或模型', 'Search family or model')}
              selection={{
                mode: 'single',
                value: draftFilters.model,
                onChange: model => setDraftFilters(current => ({ ...current, model }))
              }}
            />
          </Field>
        </>
      }
    />
  )

  return (
    <>
      <ConsolePageHeader
        inlineActions
        title={copy('调用日志', 'Call Logs')}
        titleAdornment={<DataFreshnessInfo kind="usageSnapshot" />}
        actions={
          <div className="console-query-header-actions">
            <AnalyticsScopePicker
              canViewWorkspace={permissions.canViewTeamUsage}
              members={workspace.members ?? []}
              selection={scopeSelection}
              onChange={selection => {
                setScopeState({ workspaceId: workspace.id, selection })
                setPage(1)
                setSelectedId(null)
                setDrawerId(null)
              }}
            />
            {filterBar}
          </div>
        }
      />
      <ConsoleSection fillViewport>
        <div style={{ display: 'flex', flex: '1 1 auto', flexDirection: 'column', minHeight: 0, gap: 16 }}>
          {filterError ? (
            <Text
              id="logs-custom-range-error"
              role="alert"
              size={200}
              className={styles.filterError}>
              {filterErrorMessage(filterError)}
            </Text>
          ) : null}

          <ConsolePanel style={{ display: 'flex', flex: '1 1 auto', flexDirection: 'column', minHeight: '280px', overflow: 'hidden', padding: 0 }}>
            <div
              style={{
                display: 'flex',
                alignItems: 'center',
                justifyContent: 'space-between',
                borderBottom: `1px solid ${tokens.colorNeutralStroke2}`,
                padding: '12px 20px'
              }}>
              <Text size={200} className={styles.summaryValue}>
                {copy('显示 ', 'Showing ')}
                {pagedLogs.length}
                {copy(` 条 / 共 ${filteredTotal} 条`, ` of ${filteredTotal}`)}
              </Text>
              {selectedId ? (
                <Text size={200} className={styles.selectedSummary} style={mono} title={selectedId}>
                  {copy('已选中', 'Selected')}: {selectedId}
                </Text>
              ) : null}
            </div>
            <DataTableViewport className={styles.scrollViewport}>
              <Table size="small" className={dataTableClassName(styles.table)}>
                <TableHeader>
                  <TableRow>
                    <TableHeaderCell className={styles.headerCell}>
                      {copy('时间', 'Time')}
                    </TableHeaderCell>
                    <TableHeaderCell className={styles.headerCell}>
                      {copy('请求 ID', 'Request ID')}
                    </TableHeaderCell>
                    <TableHeaderCell className={styles.headerCell}>
                      {copy('模型', 'Model')}
                    </TableHeaderCell>
                    <TableHeaderCell className={styles.headerCell}>
                      {copy('来源 IP', 'Source IP')}
                    </TableHeaderCell>
                    <TableHeaderCell className={styles.headerCell}>
                      {copy('请求类型', 'Request type')}
                    </TableHeaderCell>
                    <TableHeaderCell className={styles.headerCell}>
                      {copy('请求路径', 'Request path')}
                    </TableHeaderCell>
                    <TableHeaderCell className={styles.headerCell}>
                      <span className={styles.numericHeader}>
                        {copy('原价总花费', 'Original cost')}
                      </span>
                    </TableHeaderCell>
                    <TableHeaderCell className={styles.headerCell}>
                      <span className={styles.numericHeader}>
                        {copy('折后总花费', 'Discounted cost')}
                      </span>
                    </TableHeaderCell>
                    <TableHeaderCell className={styles.headerCell}>
                      {copy('成员', 'Member')}
                    </TableHeaderCell>
                    <TableHeaderCell className={styles.headerCell}>
                      {copy('API Key', 'API Key')}
                    </TableHeaderCell>
                    <TableHeaderCell className={styles.headerCell}>
                      <span className={styles.numericHeader}>{copy('耗时', 'Duration')}</span>
                    </TableHeaderCell>
                    <TableHeaderCell className={styles.headerCell}>
                      <span className={styles.numericHeader}>
                        {copy('Token 总量', 'Total tokens')}
                      </span>
                    </TableHeaderCell>
                    <TableHeaderCell className={styles.headerCell}>
                      <span className={styles.statusHeader}>{copy('状态', 'Status')}</span>
                    </TableHeaderCell>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {isInitialLoading ? (
                    <TableRow>
                      <TableCell colSpan={13} style={{ padding: 16 }}>
                        <ConsoleTableSkeleton
                          columns={5}
                          label={copy('正在加载调用日志', 'Loading call logs')}
                          rows={6}
                        />
                      </TableCell>
                    </TableRow>
                  ) : logsQuery.isError && logsQuery.data == null ? (
                    <TableRow>
                      <TableCell colSpan={13} style={{ padding: '40px 16px', textAlign: 'center' }}>
                        <Text style={{ color: tokens.colorPaletteRedForeground1 }}>
                          {copy('调用日志加载失败。', 'Could not load call logs.')}
                        </Text>
                        <Button
                          appearance="secondary"
                          size="small"
                          onClick={() => void logsQuery.refetch()}>
                          {copy('重试', 'Retry')}
                        </Button>
                      </TableCell>
                    </TableRow>
                  ) : (
                    pagedLogs.map(log => {
                      const isSelected = log.id === selectedId
                      return (
                        <TableRow
                          key={log.id}
                          aria-selected={isSelected}
                          appearance={isSelected ? 'brand' : 'none'}
                          className={styles.row}
                          style={{ cursor: 'pointer' }}
                          tabIndex={0}
                          aria-label={copy(
                            `查看请求 ${log.id} 详情`,
                            `View request ${log.id} details`
                          )}
                          onClick={() => openLog(log.id)}
                          onKeyDown={event => {
                            if (event.key === 'Enter' || event.key === ' ') {
                              event.preventDefault()
                              openLog(log.id)
                            }
                          }}>
                          <TableCell className={styles.cell} style={mono}>
                            {formatBrowserDateTime(log.time, { includeYear: false })}
                          </TableCell>
                          <TableCell className={styles.cell}>
                            <div className={styles.requestActions}>
                              <button
                                type="button"
                                aria-label={copy('打开请求详情', 'Open request detail')}
                                data-request-id={log.id}
                                className={styles.requestLink}
                                title={log.id}
                                onClick={event => {
                                  event.stopPropagation()
                                  openLog(log.id)
                                }}
                                onKeyDown={event => event.stopPropagation()}>
                                {compactRequestId(log.id)}
                              </button>
                              <Button
                                appearance="outline"
                                size="small"
                                aria-label={copy('复制请求 ID', 'Copy request ID')}
                                icon={
                                  copied === log.id ? (
                                    <Check
                                      className="h-3 w-3"
                                      style={{ color: tokens.colorStatusSuccessForeground1 }}
                                    />
                                  ) : (
                                    <Copy className="h-3 w-3" />
                                  )
                                }
                                onKeyDown={event => event.stopPropagation()}
                                onClick={event => {
                                  event.stopPropagation()
                                  void handleCopyId(log.id)
                                }}
                              />
                            </div>
                          </TableCell>
                          <TableCell className={styles.cell}>
                            <div className={styles.modelCellContent}>
                              <span className={styles.modelText} style={mono} title={log.model}>
                                {log.model}
                              </span>
                              {log.routeTrace ? (
                                <Badge
                                  appearance="tint"
                                  color="brand"
                                  size="small"
                                  className={styles.policyBadge}
                                  title={copy(
                                    '已命中路由策略，点击该行查看详情',
                                    'Routing policy matched; open the row for details'
                                  )}>
                                  {copy('策略', 'Policy')}
                                </Badge>
                              ) : null}
                            </div>
                          </TableCell>
                          <TableCell className={styles.cell} style={mono}>
                            {log.clientIp || '—'}
                          </TableCell>
                          <TableCell className={styles.cell}>
                            {log.isStream === null
                              ? copy('未知', 'Unknown')
                              : log.isStream
                                ? 'Stream'
                                : copy('非流式', 'Non-stream')}
                          </TableCell>
                          <TableCell
                            className={styles.cell}
                            style={mono}
                            title={log.requestPath ?? undefined}>
                            {log.requestPath ?? '—'}
                          </TableCell>
                          <TableCell
                            className={mergeClasses(styles.cell, styles.numeric)}
                            style={mono}
                            title={
                              log.originalCostUsd === null
                                ? copy('原价不可用', 'Original cost unavailable')
                                : undefined
                            }>
                            {log.originalCostUsd === null
                              ? '—'
                              : formatDetailedUsd(log.originalCostUsd, log.originalCostUsdExact)}
                          </TableCell>
                          <TableCell
                            className={mergeClasses(styles.cell, styles.numeric)}
                            style={mono}>
                            {formatDetailedUsd(log.discountedCostUsd, log.discountedCostUsdExact)}
                          </TableCell>
                          <TableCell className={styles.cell}>{log.memberName}</TableCell>
                          <TableCell className={styles.cell}>{log.apiKeyName}</TableCell>
                          <TableCell
                            className={mergeClasses(styles.cell, styles.numeric)}
                            style={mono}>
                            {log.durationMs} ms
                          </TableCell>
                          <TableCell
                            className={mergeClasses(styles.cell, styles.numeric)}
                            style={mono}>
                            {formatNumber(totalTokenCount(log.tokens))}
                          </TableCell>
                          <TableCell className={mergeClasses(styles.cell, styles.status)}>
                            <Badge appearance="tint" color={log.ok ? 'success' : 'danger'}>
                              {log.ok ? copy('成功', 'Success') : copy('失败', 'Failed')}
                            </Badge>
                          </TableCell>
                        </TableRow>
                      )
                    })
                  )}
                  {!isInitialLoading && !logsQuery.isError && filteredTotal === 0 ? (
                    <TableRow>
                      <TableCell
                        colSpan={13}
                        style={{
                          textAlign: 'center',
                          padding: '48px 16px',
                          color: tokens.colorNeutralForeground3
                        }}>
                        {copy(
                          '没有匹配的请求；试着放宽时间或状态。',
                          'No matching requests. Loosen the filters.'
                        )}
                      </TableCell>
                    </TableRow>
                  ) : null}
                </TableBody>
              </Table>
            </DataTableViewport>
            <TablePager
              page={page}
              pageSize={pageSize}
              total={filteredTotal}
              unitLabel={{ zh: '条请求', en: 'requests' }}
              onPage={setPage}
              onPageSize={setPageSize}
              onRefresh={() => void logsQuery.refetch()}
              isRefreshing={logsQuery.isFetching}
            />
          </ConsolePanel>
        </div>
      </ConsoleSection>

      <LlmRequestDetailDrawer
        open={Boolean(drawerId)}
        log={detailQuery.data ?? null}
        loading={detailQuery.isLoading}
        error={
          detailQuery.isError
            ? copy('请求详情加载失败，请重试。', 'Request detail failed to load. Please retry.')
            : null
        }
        onClose={() => setDrawerId(null)}
        onRetry={() => void detailQuery.refetch()}
        onCopySnippet={text => void handleCopySnippet(text)}
      />
      <Toast
        message={toast.message}
        visible={toast.visible}
        onDismiss={() => setToast({ ...toast, visible: false })}
      />
    </>
  )
}
