import { ConsolePanel } from '@/features/console/components/ConsolePanel'
import './AuditView.styles.css'
import { useQuery } from '@tanstack/react-query'
import { Download, History } from 'lucide-react'
import { useMemo, useState } from 'react'

import {
  Badge,
  Table,
  TableBody,
  TableCell,
  TableHeader,
  TableHeaderCell,
  TableRow,
  Text
} from '@/components/ui/display'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogActions,
  DialogBody,
  DialogContent,
  DialogSurface
} from '@/components/ui/dialog'
import { Dropdown, Option } from '@/components/ui/select'
import { SegmentedOption } from '@/components/ui/segmented'
import { Field } from '@/components/ui/forms'
import { Menu, MenuItem, MenuList, MenuPopover, MenuTrigger } from '@/components/ui/menu'
import { tokens } from '@/components/ui/tokens'

import {
  auditExport,
  auditList,
  type AuditEntry,
  type AuditOutcome
} from '@/api/endpoints/audit'
import { memberList } from '@/api/endpoints/workspace'
import { requestErrorMessage } from '@/api/errors'
import type { Member } from '@/api/types'
import { QueryFilterBar, type QueryFilterTag } from '@/features/console/components/QueryFilterBar'
import { AnalyticsScopePicker } from '@/features/console/components/AnalyticsScopePicker'
import {
  analyticsScopeQuery,
  type AnalyticsScopeSelection
} from '@/features/console/components/analyticsScope'
import {
  resolveDateTimeRangeForRequest,
  resolveDateTimeRangeFromUrl,
  type DateTimeRangeValue
} from '@/features/console/components/dateTimeRange'
import { TablePager } from '@/features/console/components/TablePager'
import { DataTableViewport } from '@/components/table/DataTable'
import { dataTableClassName } from '@/components/table/dataTableStyles'
import {
  ConsolePageSkeleton,
  ConsoleTableSkeleton
} from '@/features/console/components/ConsoleLoadingSkeleton'
import { Toast } from '@/features/console/components/Toast'
import { ErrorDialog } from '@/components/ui/ErrorDialog'
import { ConsolePageHeader, ConsoleSection } from '@/features/console/layout/ConsoleLayout'
import {
  readEnumQueryParam,
  readQueryParam,
  replaceManagedQueryParams
} from '@/features/console/state/queryFilterUrl'
import { useUrlFilterState } from '@/features/console/state/useUrlFilterState'
import { useI18n } from '@/i18n/I18nProvider'
import { useConsoleState } from '@/features/console/state/platformConsoleState'

const ACTION_OPTIONS = [
  'all',
  'account.update',
  'account.locale.update',
  'platform.settings.update',
  'member.create',
  'member.update',
  'member.remove',
  'apikey.create',
  'apikey.reassign',
  'apikey.update_limits',
  'apikey.set_status',
  'apikey.rotate',
  'apikey.delete',
  'routing.policy.create',
  'routing.policy.update',
  'routing.policy.set_status',
  'routing.policy.delete',
  'routing.policy.bind',
  'routing.policy.unbind',
  'project.create',
  'project.update',
  'project.set_status',
  'project.member.bind',
  'project.member.unbind',
  'project.apikey.create',
] as const

interface AuditFilterState {
  query: string
  timeRange: DateTimeRangeValue
  outcome: 'all' | AuditOutcome
  action: string
  actorMemberId: string
}

function auditFiltersFromSearchParams(params: URLSearchParams): AuditFilterState {
  const preset = readEnumQueryParam(params, 'range', ['1h', '1d', '7d', 'custom'], '7d')
  const from = readQueryParam(params, 'from')
  const to = readQueryParam(params, 'to')
  const action = readQueryParam(params, 'action')

  return {
    query: readQueryParam(params, 'q'),
    timeRange: resolveDateTimeRangeFromUrl(preset, from, to),
    outcome: readEnumQueryParam(params, 'outcome', ['all', 'succeeded', 'failed', 'denied'], 'all'),
    action: ACTION_OPTIONS.includes(action as (typeof ACTION_OPTIONS)[number]) ? action : 'all',
    actorMemberId: readQueryParam(params, 'actor_user_id')
  }
}

async function listAllAuditFilterMembers() {
  const items: Member[] = []
  let page = 1

  while (true) {
    const result = await memberList({ page, page_size: 100 })
    items.push(...result.items)
    if (!result.has_next || result.items.length === 0) return items
    page += 1
  }
}

const useStyles = () =>
  ({
    page: 'apigo-features-console-views-auditview-0-page',
    headerActions: 'apigo-features-console-views-auditview-1-headerActions',
    headerFilter: 'apigo-features-console-views-auditview-2-headerFilter',
    headerManagementActions: 'apigo-features-console-views-auditview-3-headerManagementActions',
    tableCard: 'apigo-features-console-views-auditview-4-tableCard',
    tableViewport: 'apigo-features-console-views-auditview-5-tableViewport',
    table: 'apigo-features-console-views-auditview-6-table',
    headerCell: 'apigo-features-console-views-auditview-7-headerCell',
    row: 'apigo-features-console-views-auditview-8-row',
    mono: 'apigo-features-console-views-auditview-9-mono',
    action: 'apigo-features-console-views-auditview-10-action',
    empty: 'apigo-features-console-views-auditview-11-empty',
    detailGrid: 'apigo-features-console-views-auditview-12-detailGrid',
    detailValue: 'apigo-features-console-views-auditview-13-detailValue',
    json: 'apigo-features-console-views-auditview-14-json'
  }) as const

function actionLabel(action: string, copy: (zh: string, en: string) => string): string {
  const labels: Record<string, [string, string]> = {
    'account.update': ['更新个人信息', 'Updated profile'],
    'account.locale.update': ['更新语言偏好', 'Updated language preference'],
    'platform.settings.update': ['更新平台设置', 'Updated platform settings'],
    'member.create': ['创建成员', 'Created member'],
    'member.update': ['更新成员', 'Updated member'],
    'member.remove': ['移除成员', 'Removed member'],
    'apikey.create': ['创建 API Key', 'Created API key'],
    'apikey.reassign': ['重新分配 API Key', 'Reassigned API key'],
    'apikey.update_limits': ['更新 API Key 限额', 'Updated API key limits'],
    'apikey.set_status': ['更新 API Key 状态', 'Updated API key status'],
    'apikey.rotate': ['轮换 API Key', 'Rotated API key'],
    'apikey.delete': ['删除 API Key', 'Deleted API key'],
    'routing.policy.create': ['创建路由策略', 'Created routing policy'],
    'routing.policy.update': ['更新路由策略', 'Updated routing policy'],
    'routing.policy.set_status': ['更新路由策略状态', 'Updated routing policy status'],
    'routing.policy.delete': ['删除路由策略', 'Deleted routing policy'],
    'routing.policy.bind': ['绑定路由策略', 'Bound routing policy'],
    'routing.policy.unbind': ['解绑路由策略', 'Unbound routing policy'],
    'project.create': ['创建项目', 'Created project'],
    'project.update': ['更新项目', 'Updated project'],
    'project.set_status': ['更新项目状态', 'Updated project status'],
    'project.member.bind': ['项目添加成员', 'Added member to project'],
    'project.member.unbind': ['项目移除成员', 'Removed member from project'],
    'project.apikey.create': ['创建项目 API Key', 'Created project API key'],
  }
  const label = labels[action]
  return label ? copy(label[0], label[1]) : action
}

function formatTime(value: string, locale: string): string {
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return value
  return new Intl.DateTimeFormat(locale, {
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit'
  }).format(date)
}

function outcomeBadge(outcome: AuditOutcome, copy: (zh: string, en: string) => string) {
  if (outcome === 'succeeded') return <Badge color="success">{copy('成功', 'Success')}</Badge>
  if (outcome === 'denied') return <Badge color="warning">{copy('拒绝', 'Denied')}</Badge>
  return <Badge color="danger">{copy('失败', 'Failed')}</Badge>
}

export default function AuditView() {
  const styles = useStyles()
  const { copy, locale } = useI18n()
  const { permissions, loading, ready, sessionKey } = useConsoleState()
  const {
    applied: urlFilters,
    draft: draftFilters,
    setDraft: setDraftFilters,
    setSearchParams
  } = useUrlFilterState(auditFiltersFromSearchParams)
  const [page, setPage] = useState(1)
  const [pageSize, setPageSize] = useState(20)
  const [exporting, setExporting] = useState<'csv' | 'xlsx' | null>(null)
  const [selected, setSelected] = useState<{
    platformScope: string | null
    entry: AuditEntry
  } | null>(null)
  const [scopeState, setScopeState] = useState<{
    platformScope: string | null
    selection: AnalyticsScopeSelection
  }>({ platformScope: '', selection: { scope: 'instance', userId: '' } })
  const [toast, setToast] = useState<{
    visible: boolean
    message: string
    tone: 'success' | 'info' | 'danger'
  }>({ visible: false, message: '', tone: 'success' })
  const [opError, setOpError] = useState('')

  const platformScope = sessionKey
  const scopeSelection: AnalyticsScopeSelection =
    scopeState.platformScope === platformScope
      ? scopeState.selection
      : { scope: permissions.canViewTeamUsage ? 'instance' : 'self', userId: '' }
  const scopeQuery = analyticsScopeQuery(scopeSelection)
  const appliedFilters = useMemo(() => ({ ...urlFilters, actorMemberId: '' }), [urlFilters])
  const membersQuery = useQuery({
    queryKey: ['member/list', sessionKey, 'audit-filter-options'],
    queryFn: () => listAllAuditFilterMembers(),
    enabled: ready && permissions.scope !== 'self'
  })

  const listQuery = useQuery({
    queryKey: [
      'audit/list',
      sessionKey,
      permissions.scope,
      scopeSelection,
      page,
      pageSize,
      appliedFilters.query,
      appliedFilters.timeRange.preset,
      appliedFilters.timeRange.from,
      appliedFilters.timeRange.to,
      appliedFilters.outcome,
      appliedFilters.action,
      appliedFilters.actorMemberId
    ],
    queryFn: () => {
      const requestRange = resolveDateTimeRangeForRequest(appliedFilters.timeRange)
      return auditList({
        ...scopeQuery,
        q: appliedFilters.query || undefined,
        range: 'custom',
        from: requestRange.from,
        to: requestRange.to,
        outcome: appliedFilters.outcome,
        action: appliedFilters.action === 'all' ? undefined : appliedFilters.action,
        page,
        page_size: pageSize
      })
    },
    enabled: ready
  })

  async function handleExport(format: 'csv' | 'xlsx') {
    if (!ready) return
    setExporting(format)
    try {
      const requestRange = resolveDateTimeRangeForRequest(appliedFilters.timeRange)
      const result = await auditExport({
        ...scopeQuery,
        format,
        q: appliedFilters.query || undefined,
        range: 'custom',
        from: requestRange.from,
        to: requestRange.to,
        outcome: appliedFilters.outcome,
        action: appliedFilters.action === 'all' ? undefined : appliedFilters.action
      })
      const url = URL.createObjectURL(result.blob)
      const link = document.createElement('a')
      link.href = url
      link.download = result.filename
      document.body.appendChild(link)
      link.click()
      link.remove()
      URL.revokeObjectURL(url)
      setToast({
        visible: true,
        message: copy('操作记录已导出', 'Audit log exported'),
        tone: 'success'
      })
    } catch (error) {
      setOpError(
        requestErrorMessage(error, locale === 'zh' ? 'zh-CN' : 'en-US', copy('导出失败', 'Export failed'))
      )
    } finally {
      setExporting(null)
    }
  }

  function applyAuditFilters(next = draftFilters) {
    const normalized = { ...next, actorMemberId: '' }
    setPage(1)
    setDraftFilters(normalized)
    setSearchParams(
      current =>
        replaceManagedQueryParams(
          current,
          {
            q: normalized.query,
            range: normalized.timeRange.preset,
            from: normalized.timeRange.from,
            to: normalized.timeRange.to,
            outcome: normalized.outcome,
            action: normalized.action,
            actor_user_id: normalized.actorMemberId
          },
          ['all', '7d']
        ),
      { replace: true }
    )
  }

  const auditFilterTags: QueryFilterTag[] = [
    ...(appliedFilters.outcome !== 'all'
      ? [
          {
            id: 'outcome',
            label: copy('结果', 'Outcome'),
            value:
              appliedFilters.outcome === 'succeeded'
                ? copy('成功', 'Success')
                : appliedFilters.outcome === 'denied'
                  ? copy('拒绝', 'Denied')
                  : copy('失败', 'Failed')
          }
        ]
      : []),
    ...(appliedFilters.action !== 'all'
      ? [
          {
            id: 'action',
            label: copy('动作', 'Action'),
            value: actionLabel(appliedFilters.action, copy)
          }
        ]
      : []),
    ...(appliedFilters.actorMemberId
      ? [
          {
            id: 'actorMemberId',
            label: copy('操作人', 'Actor'),
            value:
              membersQuery.data?.find(member => member.id === appliedFilters.actorMemberId)?.name ??
              appliedFilters.actorMemberId
          }
        ]
      : [])
  ]

  function removeAuditFilter(id: string) {
    const next = { ...appliedFilters }
    if (id === 'outcome') next.outcome = 'all'
    if (id === 'action') next.action = 'all'
    if (id === 'actorMemberId') next.actorMemberId = ''
    applyAuditFilters(next)
  }

  function clearAuditFilters() {
    applyAuditFilters({
      ...draftFilters,
      query: '',
      outcome: 'all',
      action: 'all',
      actorMemberId: ''
    })
  }

  function restoreAuditStructuredDraft() {
    setDraftFilters(current => ({
      ...current,
      outcome: appliedFilters.outcome,
      action: appliedFilters.action,
      actorMemberId: appliedFilters.actorMemberId
    }))
  }

  if (loading || !ready) {
    return (
      <ConsoleSection
        fillViewport
        header={<ConsolePageHeader title={copy('操作记录', 'Audit Log')} />}>
        <ConsolePageSkeleton
          label={copy('正在加载操作记录', 'Loading audit log')}
          variant="table"
        />
      </ConsoleSection>
    )
  }

  const data = listQuery.data
  const auditFilterBar = (
    <QueryFilterBar
      appliedFiltersLabel={copy('已应用', 'Applied')}
      applyLabel={copy('应用筛选', 'Apply filters')}
      clearAllLabel={copy('清除全部', 'Clear all')}
      closeLabel={copy('关闭筛选', 'Close filters')}
      overflowFiltersLabel={copy('个更多筛选', 'more filters')}
      filterHeading={copy('高级筛选', 'Advanced filters')}
      filterLabel={copy('筛选', 'Filters')}
      loading={listQuery.isFetching}
      resetLabel={copy('重置', 'Reset')}
      searchLabel={copy('查询', 'Search')}
      searchPlaceholder={copy(
        '搜索成员、动作、对象或 Trace ID',
        'Search member, action, target or trace ID'
      )}
      searchValue={draftFilters.query}
      tags={auditFilterTags}
      timeRange={draftFilters.timeRange}
      onApply={() => applyAuditFilters()}
      onCancelFilters={restoreAuditStructuredDraft}
      onClearAll={clearAuditFilters}
      onFilterOpen={restoreAuditStructuredDraft}
      onRemoveFilter={removeAuditFilter}
      onResetFilters={() =>
        setDraftFilters(current => ({
          ...current,
          outcome: 'all',
          action: 'all',
          actorMemberId: ''
        }))
      }
      onSearchValueChange={value => setDraftFilters(current => ({ ...current, query: value }))}
      onTimeRangeChange={value => applyAuditFilters({ ...appliedFilters, timeRange: value })}
      filterContent={
        <>
          <Field label={copy('结果', 'Outcome')}>
            <div
              role="radiogroup"
              aria-label={copy('结果', 'Outcome')}
              className="flex w-full rounded-ui-md bg-ui-secondary p-0.5">
              <SegmentedOption
                value="all"
                size="sm"
                current={draftFilters.outcome}
                label={copy('全部', 'All')}
                onSelect={outcome => setDraftFilters(current => ({ ...current, outcome }))}
              />
              <SegmentedOption
                value="succeeded"
                size="sm"
                current={draftFilters.outcome}
                label={copy('成功', 'Success')}
                onSelect={outcome => setDraftFilters(current => ({ ...current, outcome }))}
              />
              <SegmentedOption
                value="failed"
                size="sm"
                current={draftFilters.outcome}
                label={copy('失败', 'Failed')}
                onSelect={outcome => setDraftFilters(current => ({ ...current, outcome }))}
              />
              <SegmentedOption
                value="denied"
                size="sm"
                current={draftFilters.outcome}
                label={copy('拒绝', 'Denied')}
                onSelect={outcome => setDraftFilters(current => ({ ...current, outcome }))}
              />
            </div>
          </Field>
          <Field label={copy('动作', 'Action')}>
            <Dropdown
              selectedOptions={[draftFilters.action]}
              value={
                draftFilters.action === 'all'
                  ? copy('全部动作', 'All actions')
                  : actionLabel(draftFilters.action, copy)
              }
              onOptionSelect={(_, data) =>
                setDraftFilters(current => ({
                  ...current,
                  action: String(data.optionValue ?? 'all')
                }))
              }>
              {ACTION_OPTIONS.map(value => (
                <Option key={value} value={value}>
                  {value === 'all' ? copy('全部动作', 'All actions') : actionLabel(value, copy)}
                </Option>
              ))}
            </Dropdown>
          </Field>
        </>
      }
    />
  )
  const headerActions = (
    <div className={styles.headerActions}>
      <div className={styles.headerManagementActions}>
        <Menu>
          <MenuTrigger disableButtonEnhancement>
            <Button
              appearance="secondary"
              icon={<Download size={17} />}
              aria-label={copy('批量导出操作记录', 'Export audit log')}
              title={copy('批量导出操作记录', 'Export audit log')}
              disabled={exporting !== null}>
              {exporting ? copy('导出中…', 'Exporting…') : copy('批量导出', 'Export')}
            </Button>
          </MenuTrigger>
          <MenuPopover>
            <MenuList>
              <MenuItem onClick={() => void handleExport('csv')}>CSV (.csv)</MenuItem>
              <MenuItem onClick={() => void handleExport('xlsx')}>Excel (.xlsx)</MenuItem>
            </MenuList>
          </MenuPopover>
        </Menu>
      </div>
    </div>
  )

  return (
    <ConsoleSection
      fillViewport
      header={
        <ConsolePageHeader
          inlineActions
          title={copy('操作记录', 'Audit Log')}
          actions={
            <div className="console-query-header-actions">
              <AnalyticsScopePicker
                canViewWorkspace={permissions.canViewTeamUsage}
                members={membersQuery.data ?? []}
                selection={scopeSelection}
                onChange={selection => {
                  setScopeState({ platformScope, selection })
                  setPage(1)
                  setSelected(null)
                }}
              />
              {headerActions}
            </div>
          }
        />
      }>
      <div className={styles.page}>
        {auditFilterBar}

        <ConsolePanel className={styles.tableCard}>
          {listQuery.isLoading && listQuery.data == null ? (
            <div style={{ padding: 16 }}>
              <ConsoleTableSkeleton
                columns={5}
                label={copy('正在读取操作记录', 'Loading activity')}
                rows={6}
              />
            </div>
          ) : listQuery.isError ? (
            <div className={styles.empty}>
              <Text weight="semibold">{copy('操作记录加载失败', 'Could not load activity')}</Text>
              <Button appearance="secondary" onClick={() => listQuery.refetch()}>
                {copy('重试', 'Retry')}
              </Button>
            </div>
          ) : data?.items.length ? (
            <>
              <DataTableViewport className={styles.tableViewport}>
                <Table
                  className={dataTableClassName(`table-fixed ${styles.table}`)}
                  aria-label={copy('操作记录', 'Audit Log')}>
                  <TableHeader>
                    <TableRow>
                      <TableHeaderCell className={`w-[15%] ${styles.headerCell}`}>
                        {copy('时间', 'Time')}
                      </TableHeaderCell>
                      <TableHeaderCell className={`w-[20%] ${styles.headerCell}`}>
                        {copy('操作人', 'Actor')}
                      </TableHeaderCell>
                      <TableHeaderCell className={`w-[18%] ${styles.headerCell}`}>
                        {copy('动作', 'Action')}
                      </TableHeaderCell>
                      <TableHeaderCell className={`w-[25%] ${styles.headerCell}`}>
                        {copy('对象', 'Target')}
                      </TableHeaderCell>
                      <TableHeaderCell className={`w-[8%] ${styles.headerCell}`}>
                        {copy('结果', 'Outcome')}
                      </TableHeaderCell>
                      <TableHeaderCell className={`w-[14%] ${styles.headerCell}`}>
                        {copy('来源 IP', 'Source IP')}
                      </TableHeaderCell>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {data.items.map(entry => (
                      <TableRow
                        key={entry.id}
                        className={styles.row}
                        tabIndex={0}
                        onClick={() => setSelected({ platformScope: sessionKey, entry })}
                        onKeyDown={event => {
                          if (event.key === 'Enter')
                            setSelected({ platformScope: sessionKey, entry })
                        }}>
                        <TableCell className={styles.mono}>
                          {formatTime(entry.time, locale)}
                        </TableCell>
                        <TableCell>
                          <div className="flex min-w-0 flex-col">
                            <Text weight="semibold" className="truncate">
                              {entry.actor_name || entry.actor_email || '—'}
                            </Text>
                            {entry.actor_name && entry.actor_email ? (
                              <Text
                                size={200}
                                className="truncate"
                                style={{ color: tokens.colorNeutralForeground3 }}>
                                {entry.actor_email}
                              </Text>
                            ) : null}
                          </div>
                        </TableCell>
                        <TableCell className={styles.action}>
                          {actionLabel(entry.action, copy)}
                        </TableCell>
                        <TableCell>
                          {entry.target_name || entry.target_id || entry.target_type || '—'}
                        </TableCell>
                        <TableCell>{outcomeBadge(entry.outcome, copy)}</TableCell>
                        <TableCell className={styles.mono}>{entry.source_ip || '—'}</TableCell>
                      </TableRow>
                    ))}
                  </TableBody>
                </Table>
              </DataTableViewport>
              <TablePager
                page={data.page}
                pageSize={pageSize}
                total={data.total}
                onPage={setPage}
                onPageSize={setPageSize}
                onRefresh={() => void listQuery.refetch()}
                isRefreshing={listQuery.isFetching}
                unitLabel={{ zh: '条记录', en: 'events' }}
              />
            </>
          ) : (
            <div className={styles.empty}>
              <History aria-hidden size={28} />
              <Text weight="semibold">
                {copy('当前筛选范围没有操作记录', 'No activity matches these filters')}
              </Text>
              <Text size={200}>{copy('修改筛选条件后再试。', 'Try adjusting the filters.')}</Text>
            </div>
          )}
        </ConsolePanel>
      </div>

      <Dialog
        open={selected?.platformScope === sessionKey}
        onOpenChange={(_, data) => !data.open && setSelected(null)}>
        <DialogSurface>
          <DialogBody>
            <DialogContent>
              {selected?.platformScope === sessionKey ? (
                <div style={{ display: 'flex', flexDirection: 'column', gap: 18 }}>
                  <Text as="h2" size={500} weight="semibold">
                    {actionLabel(selected.entry.action, copy)}
                  </Text>
                  <div className={styles.detailGrid}>
                    <Text>{copy('时间', 'Time')}</Text>
                    <Text className={styles.detailValue}>
                      {formatTime(selected.entry.time, locale)}
                    </Text>
                    <Text>{copy('操作人', 'Actor')}</Text>
                    <Text className={styles.detailValue}>
                      {selected.entry.actor_name || selected.entry.actor_email || '—'}
                    </Text>
                    <Text>{copy('角色', 'Role')}</Text>
                    <Text className={styles.detailValue}>
                      {selected.entry.actor_role.toUpperCase()}
                    </Text>
                    <Text>{copy('结果', 'Outcome')}</Text>
                    <div>{outcomeBadge(selected.entry.outcome, copy)}</div>
                    <Text>Trace ID</Text>
                    <Text className={styles.detailValue}>{selected.entry.trace_id || '—'}</Text>
                    <Text>{copy('来源 IP', 'Source IP')}</Text>
                    <Text className={styles.detailValue}>{selected.entry.source_ip || '—'}</Text>
                    <Text>User-Agent</Text>
                    <Text className={styles.detailValue}>{selected.entry.user_agent || '—'}</Text>
                  </div>
                  <div>
                    <Text as="h3" weight="semibold">
                      {copy('请求参数（已脱敏）', 'Request parameters (sanitized)')}
                    </Text>
                    <pre className={styles.json}>
                      {JSON.stringify(selected.entry.attributes ?? {}, null, 2)}
                    </pre>
                  </div>
                </div>
              ) : null}
            </DialogContent>
            <DialogActions>
              <Button appearance="secondary" onClick={() => setSelected(null)}>
                {copy('关闭', 'Close')}
              </Button>
            </DialogActions>
          </DialogBody>
        </DialogSurface>
      </Dialog>

      <Toast
        message={toast.message}
        visible={toast.visible}
        tone={toast.tone}
        onDismiss={() => setToast(current => ({ ...current, visible: false }))}
      />
      <ErrorDialog error={opError || null} onClose={() => setOpError('')} />
    </ConsoleSection>
  )
}
