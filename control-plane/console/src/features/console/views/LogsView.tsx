import { ConsolePanel } from '@/features/console/components/ConsolePanel'
import './LogsView.styles.css'
import { Check, Copy } from 'lucide-react'
import { useQuery } from '@tanstack/react-query'
import { useMemo, useState } from 'react'

import { Badge, Text } from '@/components/ui/display'
import { Button } from '@/components/ui/button'
import { Radio, Table as TDesignTable } from 'tdesign-react'
import MemberFilterCombobox from '@/features/console/components/MemberFilterCombobox'
import { Field } from '@/components/ui/forms'
import { tokens } from '@/components/ui/tokens'

import * as apis from '@/api/endpoints/console'
import type { LlmRequestLog, LyraExecutionSummary } from '@/api/types'
import { FamilyModelPicker } from '@/components/models/FamilyModelPicker'
import { LlmRequestDetailDrawer } from '@/features/console/components/LlmRequestDetailDrawer'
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
import { Toast } from '@/features/console/components/Toast'
import { ErrorDialog } from '@/components/ui/ErrorDialog'
import { ConsolePageHeader, ConsoleSection } from '@/features/console/layout/ConsoleLayout'
import {
  type ConsoleStateValue,
  useConsoleState
} from '@/features/console/state/platformConsoleState'
import {
  readEnumQueryParam,
  readQueryParam,
  replaceManagedQueryParams
} from '@/features/console/state/queryFilterUrl'
import { useUrlFilterState } from '@/features/console/state/useUrlFilterState'
import { useCatalogModels } from '@/hooks/useCatalog'
import { useI18n } from '@/i18n/I18nProvider'
import { formatChatDuration } from '@/lib/chatTiming'
import { copyTextToClipboard } from '@/lib/clipboard'
import { formatBrowserDateTime } from '@/lib/dateTime'
import { formatNumber } from '@/lib/formatCurrency'
import { compactRequestId, formatDetailedUsd, totalTokenCount } from '@/lib/llmRequestLogFormatting'
import {
  initialAppliedLogsFilters,
  logsFilterScope,
  logsListQueryInput,
  resolveLogsFilters,
  type LogsFilterDraft,
  type LogsFilterValidationError
} from './logsQueryFilters'
import { ExecutionStatus, LyraExecutionDrawer } from './LyraExecutionDrawer'
import { useLogDetail } from './useLogDetail'
import { attemptRole, executionDuration, executionMode } from './lyraExecutionPresentation'

const mono: React.CSSProperties = {
  fontVariantNumeric: 'tabular-nums',
  fontFamily: 'var(--font-mono)'
}

const useLogsTableStyles = () =>
  ({
    filterError: 'apigo-features-console-views-logsview-0-filterError',
    scrollViewport: 'apigo-features-console-views-logsview-1-scrollViewport',
    table: 'apigo-features-console-views-logsview-2-table',
    headerCell: 'apigo-features-console-views-logsview-3-headerCell',
    row: 'apigo-features-console-views-logsview-4-row',
    cell: 'apigo-features-console-views-logsview-5-cell',
    requestActions: 'apigo-features-console-views-logsview-10-requestActions',
    requestLink: 'apigo-features-console-views-logsview-11-requestLink',
    modelCellContent: 'apigo-features-console-views-logsview-12-modelCellContent',
    modelText: 'apigo-features-console-views-logsview-13-modelText',
    policyBadge: 'apigo-features-console-views-logsview-14-policyBadge',
    summaryValue: 'apigo-features-console-views-logsview-16-summaryValue',
    selectedSummary: 'apigo-features-console-views-logsview-17-selectedSummary'
  }) as const

function logRow(log: LlmRequestLog) {
  const key = log.lyra_execution
    ? `execution:${log.lyra_execution.execution_id}`
    : `request:${log.api_key_id}:${log.time}:${log.id}`
  return { ...log, key }
}

function logsDraftFromSearchParams(params: URLSearchParams): LogsFilterDraft {
  const requestedTime = readEnumQueryParam(params, 'range', ['1h', '1d', '7d', 'custom'], '7d')
  const from = readQueryParam(params, 'from')
  const to = readQueryParam(params, 'to')
  const timeRange = resolveDateTimeRangeFromUrl(requestedTime, from, to)

  return {
    query: readQueryParam(params, 'q'),
    status: readEnumQueryParam(params, 'status', ['all', 'ok', 'fail'], 'all'),
    userId: readQueryParam(params, 'user_id'),
    model: readQueryParam(params, 'model'),
    time: timeRange.preset === '30d' ? 'custom' : timeRange.preset,
    from: timeRange.from,
    to: timeRange.to
  }
}

export default function LogsView() {
  const state = useConsoleState()
  return <LogsContent key={`${state.sessionKey}:${state.permissions.scope}`} state={state} />
}

function LogsContent({ state }: { state: ConsoleStateValue }) {
  const styles = useLogsTableStyles()
  const { copy } = useI18n()
  const { platform, permissions, ready, sessionKey } = state
  const modelsQuery = useCatalogModels()
  const {
    applied: urlFilters,
    draft: draftFilters,
    setDraft: setDraftFilters,
    setSearchParams
  } = useUrlFilterState(logsDraftFromSearchParams)
  const appliedFilters = useMemo(() => {
    const resolved = resolveLogsFilters(urlFilters)
    return resolved.ok ? resolved.filters : initialAppliedLogsFilters
  }, [urlFilters])
  const [queryRevision, setQueryRevision] = useState(0)
  const [filterError, setFilterError] = useState<LogsFilterValidationError | null>(null)
  const [selection, setSelection] = useState<{ key: string; id: string } | null>(null)
  const [execution, setExecution] = useState<LyraExecutionSummary | null>(null)
  const [request, setRequest] = useState<Pick<
    LlmRequestLog,
    'id' | 'api_key_id' | 'lyra_attempt'
  > | null>(null)
  const [toast, setToast] = useState<{ message: string; visible: boolean }>({
    message: '',
    visible: false
  })
  const [opError, setOpError] = useState('')
  const [copied, setCopied] = useState<string | null>(null)
  const [pageSize, setPageSize] = useState(20)
  const scopeSelection: AnalyticsScopeSelection = {
    scope: permissions.canViewTeamUsage ? 'instance' : 'self',
    userId: ''
  }
  const scopeQuery = analyticsScopeQuery(scopeSelection)

  const pageScope = `${sessionKey}:${logsFilterScope(appliedFilters, queryRevision)}`
  const [pageState, setPageState] = useState({ scope: pageScope, page: 1 })
  const page = pageState.scope === pageScope ? pageState.page : 1
  const setPage = (nextPage: number) => setPageState({ scope: pageScope, page: nextPage })
  const logsQuery = useQuery({
    queryKey: [
      'logs/list',
      'grouped',
      sessionKey,
      permissions.scope,
      scopeSelection,
      appliedFilters.query,
      appliedFilters.status,
      appliedFilters.userId,
      appliedFilters.model,
      appliedFilters.time,
      appliedFilters.from,
      appliedFilters.to,
      queryRevision,
      page,
      pageSize
    ],
    queryFn: ({ signal }) =>
      apis.logsList(
        {
          view: 'grouped',
          ...scopeQuery,
          ...logsListQueryInput(appliedFilters, page, pageSize)
        },
        signal
      ),
    enabled: ready
  })
  const pagedLogs = useMemo(
    () => (logsQuery.data?.items ?? []).map(logRow),
    [logsQuery.data?.items]
  )
  const filteredTotal = logsQuery.data?.total ?? 0
  const isInitialLoading = logsQuery.isLoading && logsQuery.data == null

  // Note: do NOT reset selection on drawer close — selection persists per spec.

  const detailQuery = useLogDetail(sessionKey, scopeSelection.scope, ready ? request : null)

  function openRequest({ id, api_key_id, lyra_attempt }: LlmRequestLog) {
    setRequest({ id, api_key_id, lyra_attempt })
  }

  function openLog(row: ReturnType<typeof logRow>) {
    setSelection({ key: row.key, id: row.id })
    setExecution(row.lyra_execution ?? null)
    if (!row.lyra_execution) openRequest(row)
  }

  async function handleCopyId({ id, key }: ReturnType<typeof logRow>) {
    const result = await copyTextToClipboard(id)
    if (result.ok) {
      setCopied(key)
      window.setTimeout(() => setCopied(prev => (prev === key ? null : prev)), 1600)
    }
  }

  async function handleCopySnippet(text: string) {
    const result = await copyTextToClipboard(text)
    if (result.ok) {
      setToast({
        message: copy('请求示例已复制', 'Snippet copied'),
        visible: true
      })
    } else {
      setOpError(copy('复制失败', 'Copy failed'))
    }
  }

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
            user_id: result.filters.userId,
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

  const statusLabels = {
    all: copy('全部', 'All'),
    ok: copy('成功或降级', 'Success or degraded'),
    fail: copy('失败或取消', 'Failed or cancelled')
  }
  const filterTags: QueryFilterTag[] = [
    ...(appliedFilters.status !== 'all'
      ? [
          {
            id: 'status',
            label: copy('状态', 'Status'),
            value: statusLabels[appliedFilters.status]
          }
        ]
      : []),
    ...(appliedFilters.userId
      ? [
          {
            id: 'userId',
            label: copy('成员', 'Member'),
            value:
              platform.members?.find(member => member.id === appliedFilters.userId)?.name ??
              appliedFilters.userId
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
      userId: appliedFilters.userId ?? '',
      model: appliedFilters.model ?? '',
      time: appliedFilters.time,
      from: appliedFilters.from ?? draftFilters.from,
      to: appliedFilters.to ?? draftFilters.to
    }
  }

  function removeFilter(id: string) {
    const next = appliedLogsDraft()
    if (id === 'status') next.status = 'all'
    if (id === 'userId') next.userId = ''
    if (id === 'model') next.model = ''
    applyFilters(next)
  }

  function clearAllFilters() {
    applyFilters({
      ...draftFilters,
      query: '',
      status: 'all',
      userId: '',
      model: ''
    })
  }

  function restoreStructuredDraftFilters() {
    setDraftFilters(current => ({
      ...current,
      status: appliedFilters.status,
      userId: appliedFilters.userId ?? '',
      model: appliedFilters.model ?? ''
    }))
  }

  const filterBar = (
    <QueryFilterBar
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
        '搜索请求或执行 ID、成员或模型',
        'Search request or execution ID, member or model'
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
          userId: '',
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
          {permissions.canViewTeamUsage ? (
            <Field label={copy('成员', 'Member')}>
              <MemberFilterCombobox
                members={(platform.members ?? []).map(member => ({
                  id: member.id,
                  label: member.name || member.email
                }))}
                value={draftFilters.userId}
                onChange={userId => setDraftFilters(current => ({ ...current, userId }))}
                copy={copy}
              />
            </Field>
          ) : null}
          <Field label={copy('状态', 'Status')}>
            <div role="group" aria-label={copy('状态', 'Status')}>
              <Radio.Group
                name="logsview-status"
                theme="button"
                variant="default-filled"
                value={draftFilters.status}
                options={Object.entries(statusLabels).map(([value, label]) => ({ label, value }))}
                onChange={value => {
                  if (value === 'all' || value === 'ok' || value === 'fail') {
                    setDraftFilters(current => ({ ...current, status: value }))
                  }
                }}
              />
            </div>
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
      />
      <ConsoleSection fillViewport>
        <div
          style={{
            display: 'flex',
            flex: '1 1 auto',
            flexDirection: 'column',
            minHeight: 0,
            gap: 16
          }}>
          {filterBar}
          {filterError ? (
            <Text
              id="logs-custom-range-error"
              role="alert"
              size={200}
              className={styles.filterError}>
              {filterErrorMessage(filterError)}
            </Text>
          ) : null}

          <ConsolePanel
            style={{
              display: 'flex',
              flex: '1 1 auto',
              flexDirection: 'column',
              minHeight: '280px',
              gap: 0,
              overflow: 'hidden',
              padding: 0
            }}>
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
              {selection ? (
                <Text
                  size={200}
                  className={styles.selectedSummary}
                  style={mono}
                  title={selection.id}>
                  {copy('已选中', 'Selected')} {selection.id}
                </Text>
              ) : null}
            </div>
            <DataTableViewport
              className={styles.scrollViewport}
              aria-label={copy('调用日志', 'Call logs')}>
              <div
                role="region"
                aria-label={copy('调用日志', 'Call logs')}
                ref={node => {
                  node
                    ?.querySelector('table')
                    ?.setAttribute('aria-label', copy('调用日志', 'Call logs'))
                }}>
                <TDesignTable<ReturnType<typeof logRow>>
                  className={`${styles.table} [&_th]:text-ui-muted-foreground! [&_th]:whitespace-nowrap! [&_td]:py-2.5! [&_tr>:first-child]:pl-5!`}
                  size="small"
                  rowKey="key"
                  tableLayout="fixed"
                  data={
                    isInitialLoading || (logsQuery.isError && logsQuery.data == null)
                      ? []
                      : pagedLogs
                  }
                  empty={
                    isInitialLoading ? (
                      <ConsoleTableSkeleton
                        columns={5}
                        label={copy('正在加载调用日志', 'Loading call logs')}
                        rows={6}
                      />
                    ) : logsQuery.isError && logsQuery.data == null ? (
                      <div>
                        <Text style={{ color: tokens.colorPaletteRedForeground1 }}>
                          {copy('调用日志加载失败。', 'Could not load call logs.')}
                        </Text>
                        <Button
                          appearance="secondary"
                          size="small"
                          onClick={() => void logsQuery.refetch()}>
                          {copy('重试', 'Retry')}
                        </Button>
                      </div>
                    ) : (
                      copy(
                        '没有匹配的请求；试着放宽时间或状态。',
                        'No matching requests. Loosen the filters.'
                      )
                    )
                  }
                  rowClassName={() => styles.row}
                  rowAttributes={({ row }) => ({
                    'aria-selected': String(row.key === selection?.key)
                  })}
                  onRowClick={({ row }) => openLog(row)}
                  columns={[
                    {
                      colKey: 'model',
                      title: copy('模型', 'Model'),
                      width: 252,
                      cell: ({ row }) => (
                        <div className={styles.modelCellContent}>
                          <button
                            type="button"
                            className={`${styles.modelText} cursor-pointer font-medium hover:text-ui-primary-text`}
                            title={row.model}
                            aria-haspopup="dialog"
                            onClick={event => {
                              event.stopPropagation()
                              openLog(row)
                            }}>
                            {row.model}
                          </button>
                          {row.lyra_execution ? (
                            <Badge
                              appearance="tint"
                              color="brand"
                              size="small"
                              className="shrink-0 bg-ui-primary/15 text-ui-primary-text">
                              {executionMode(row.lyra_execution.mode, copy, true)}
                            </Badge>
                          ) : row.route_trace ? (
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
                      )
                    },
                    {
                      colKey: 'status',
                      title: copy('状态', 'Status'),
                      width: 112,
                      cell: ({ row }) => (
                        <ExecutionStatus
                          status={row.lyra_execution?.status ?? (row.ok ? 'completed' : 'failed')}
                        />
                      )
                    },
                    {
                      colKey: 'time',
                      title: copy('时间', 'Time'),
                      width: 122,
                      cell: ({ row }) => (
                        <span className="tabular-nums" title={row.time}>
                          {formatBrowserDateTime(row.time, { includeYear: false })}
                        </span>
                      )
                    },
                    {
                      colKey: 'duration_ms',
                      title: copy('耗时', 'Duration'),
                      width: 100,
                      align: 'right',
                      cell: ({ row }) => (
                        <span
                          className="tabular-nums"
                          title={row.lyra_execution ? undefined : `${row.duration_ms} ms`}>
                          {row.lyra_execution
                            ? executionDuration(
                                row.lyra_execution.started_at,
                                row.lyra_execution.finished_at
                              )
                            : formatChatDuration(row.duration_ms)}
                        </span>
                      )
                    },
                    {
                      colKey: 'tokens',
                      title: copy('Token 总量', 'Total tokens'),
                      width: 116,
                      align: 'right',
                      cell: ({ row }) => (
                        <span className="tabular-nums">
                          {formatNumber(
                            row.lyra_execution?.total_tokens ?? totalTokenCount(row.tokens)
                          )}
                        </span>
                      )
                    },
                    {
                      colKey: 'cost_usd',
                      title: copy('总花费', 'Cost'),
                      width: 132,
                      align: 'right',
                      cell: ({ row }) => (
                        <span className="tabular-nums">
                          {formatDetailedUsd(
                            row.cost_usd,
                            row.lyra_execution?.cost_usd ?? row.cost_usd_exact
                          )}
                        </span>
                      )
                    },
                    {
                      colKey: 'id',
                      title: copy('请求 ID', 'Request ID'),
                      width: 228,
                      className: 'pl-6!',
                      thClassName: 'pl-6!',
                      cell: ({ row }) => (
                        <div className={styles.requestActions}>
                          <button
                            type="button"
                            aria-label={
                              row.lyra_execution
                                ? copy('打开执行详情', 'Open execution details')
                                : copy('打开请求详情', 'Open request detail')
                            }
                            aria-haspopup="dialog"
                            data-request-id={row.id}
                            className={styles.requestLink}
                            title={row.id}
                            onClick={event => {
                              event.stopPropagation()
                              openLog(row)
                            }}
                            onKeyDown={event => event.stopPropagation()}>
                            {compactRequestId(row.id)}
                          </button>
                          <Button
                            appearance="subtle"
                            size="small"
                            aria-label={copy('复制请求 ID', 'Copy request ID')}
                            icon={
                              copied === row.key ? (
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
                              void handleCopyId(row)
                            }}
                          />
                        </div>
                      )
                    },
                    { colKey: 'user_name', title: copy('成员', 'Member'), width: 136 },
                    { colKey: 'api_key_name', title: copy('API Key', 'API Key'), width: 144 },
                    {
                      colKey: 'client_ip',
                      title: copy('来源 IP', 'Source IP'),
                      width: 146,
                      cell: ({ row }) => <span style={mono}>{row.client_ip || '—'}</span>
                    },
                    {
                      colKey: 'is_stream',
                      title: copy('请求类型', 'Request type'),
                      width: 120,
                      cell: ({ row }) =>
                        row.lyra_execution
                          ? '—'
                          : row.is_stream === null
                            ? copy('未知', 'Unknown')
                            : row.is_stream
                              ? 'Stream'
                              : copy('非流式', 'Non-stream')
                    },
                    {
                      colKey: 'request_path',
                      title: copy('请求路径', 'Request path'),
                      width: 220,
                      cell: ({ row }) => (
                        <span style={mono} title={row.request_path ?? undefined}>
                          {row.request_path ?? '—'}
                        </span>
                      )
                    }
                  ]}
                />
              </div>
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

      <LyraExecutionDrawer
        execution={execution}
        sessionKey={sessionKey}
        scope={scopeSelection.scope}
        onOpenRequest={openRequest}
        onClose={() => setExecution(null)}
      />
      <LlmRequestDetailDrawer
        open={Boolean(request)}
        roleLabel={request?.lyra_attempt && attemptRole(request.lyra_attempt.role, copy)}
        lyraAttemptStatus={request?.lyra_attempt?.status}
        log={detailQuery.data ?? null}
        loading={detailQuery.isLoading}
        error={
          detailQuery.isError
            ? copy('请求详情加载失败，请重试。', 'Request detail failed to load. Please retry.')
            : null
        }
        onClose={() => setRequest(null)}
        onRetry={() => void detailQuery.refetch()}
        onCopySnippet={text => void handleCopySnippet(text)}
      />
      <Toast
        message={toast.message}
        visible={toast.visible}
        onDismiss={() => setToast({ ...toast, visible: false })}
      />
      <ErrorDialog error={opError || null} onClose={() => setOpError('')} />
    </>
  )
}
