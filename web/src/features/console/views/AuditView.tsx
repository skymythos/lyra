import { ConsolePanel } from '@/features/console/components/ConsolePanel'
import './AuditView.styles.css'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Download, History, Settings2 } from 'lucide-react'
import { useMemo, useState } from 'react'

import { Badge, MessageBar, MessageBarBody, Table, TableBody, TableCell, TableHeader, TableHeaderCell, TableRow, Text } from '@/components/ui/display'
import { Button } from '@/components/ui/button'
import { Dialog, DialogActions, DialogBody, DialogContent, DialogSurface } from '@/components/ui/dialog'
import { Menu, MenuItem, MenuList, MenuPopover, MenuTrigger } from '@/components/ui/menu'
import { Dropdown, Option } from '@/components/ui/select'
import { Field, Switch } from '@/components/ui/forms'
import { tokens } from '@/components/ui/tokens'

import {
  auditExport,
  auditList,
  auditPolicyGet,
  auditPolicyUpdate,
  type AuditEntry,
  type AuditOutcome
} from '@/api/endpoints/audit'
import { memberList } from '@/api/endpoints/workspace'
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
import {
  dataTableClassName
} from '@/components/table/dataTableStyles'
import { DataFreshnessInfo } from '@/components/common/DataFreshnessInfo'
import { SkeletonBlock } from '@/components/common/PageSkeleton'
import {
  ConsolePageSkeleton,
  ConsoleTableSkeleton
} from '@/features/console/components/ConsoleLoadingSkeleton'
import { Toast } from '@/features/console/components/Toast'
import { ConsolePageHeader, ConsoleSection } from '@/features/console/layout/ConsoleLayout'
import {
  readEnumQueryParam,
  readQueryParam,
  replaceManagedQueryParams
} from '@/features/console/state/queryFilterUrl'
import { useUrlFilterState } from '@/features/console/state/useUrlFilterState'
import { useI18n } from '@/i18n/I18nProvider'
import { normalizeWorkspaceRole, workspacePermissions } from '@/lib/workspacePermissions'
import { useWorkspace } from '@/state/WorkspaceContext'

const RETENTION_OPTIONS = [1, 7, 14, 30]

const ACTION_OPTIONS = [
  'all',
  'account.update',
  'workspace.update',
  'member.invite',
  'member.update',
  'member.remove',
  'member.resend_invite',
  'apikey.create',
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
  'audit.policy.enable',
  'audit.policy.disable',
  'audit.policy.update'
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
    actorMemberId: readQueryParam(params, 'actor_member_id')
  }
}

async function listAllAuditFilterMembers(workspaceId: string) {
  const items: Member[] = []
  let page = 1

  while (true) {
    const result = await memberList({ workspace_id: workspaceId, page, page_size: 100 })
    items.push(...result.items)
    if (!result.has_next || result.items.length === 0) return items
    page += 1
  }
}

const useStyles = () => ({
  "page": "apigo-features-console-views-auditview-0-page",
  "headerActions": "apigo-features-console-views-auditview-1-headerActions",
  "headerFilter": "apigo-features-console-views-auditview-2-headerFilter",
  "headerManagementActions": "apigo-features-console-views-auditview-3-headerManagementActions",
  "tableCard": "apigo-features-console-views-auditview-4-tableCard",
  "tableViewport": "apigo-features-console-views-auditview-5-tableViewport",
  "table": "apigo-features-console-views-auditview-6-table",
  "headerCell": "apigo-features-console-views-auditview-7-headerCell",
  "row": "apigo-features-console-views-auditview-8-row",
  "mono": "apigo-features-console-views-auditview-9-mono",
  "action": "apigo-features-console-views-auditview-10-action",
  "empty": "apigo-features-console-views-auditview-11-empty",
  "detailGrid": "apigo-features-console-views-auditview-12-detailGrid",
  "detailValue": "apigo-features-console-views-auditview-13-detailValue",
  "json": "apigo-features-console-views-auditview-14-json"
} as const)

function actionLabel(action: string, copy: (zh: string, en: string) => string): string {
  const labels: Record<string, [string, string]> = {
    'account.update': ['更新个人信息', 'Updated profile'],
    'workspace.update': [
      '更新 Workspace / API Key 默认限流模板',
      'Updated workspace / API-key default limit template'
    ],
    'member.invite': ['邀请成员', 'Invited member'],
    'member.update': ['更新成员', 'Updated member'],
    'member.remove': ['移除成员', 'Removed member'],
    'member.resend_invite': ['重发成员邀请', 'Resent member invite'],
    'apikey.create': ['创建 API Key', 'Created API key'],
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
    'audit.policy.enable': ['开启操作记录', 'Enabled audit log'],
    'audit.policy.disable': ['关闭操作记录', 'Disabled audit log'],
    'audit.policy.update': ['更新保存策略', 'Updated retention policy']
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
  const { workspace, loading } = useWorkspace()
  const queryClient = useQueryClient()
  const {
    applied: urlFilters,
    draft: draftFilters,
    setDraft: setDraftFilters,
    setSearchParams
  } = useUrlFilterState(auditFiltersFromSearchParams)
  const [page, setPage] = useState(1)
  const [pageSize, setPageSize] = useState(20)
  const [exporting, setExporting] = useState<'csv' | 'xlsx' | null>(null)
  const [selected, setSelected] = useState<{ workspaceId: string; entry: AuditEntry } | null>(null)
  const [policyWorkspaceId, setPolicyWorkspaceId] = useState<string | null>(null)
  const [policyEnabled, setPolicyEnabled] = useState(true)
  const [retentionDays, setRetentionDays] = useState(7)
  const [scopeState, setScopeState] = useState<{
    workspaceId: string
    selection: AnalyticsScopeSelection
  }>({ workspaceId: '', selection: { scope: 'workspace', memberId: '' } })
  const [toast, setToast] = useState<{
    visible: boolean
    message: string
    tone: 'success' | 'info' | 'danger'
  }>({ visible: false, message: '', tone: 'success' })

  const permissions = workspace ? workspacePermissions(workspace) : null
  const workspaceId = workspace?.id ?? ''
  const scopeSelection: AnalyticsScopeSelection =
    scopeState.workspaceId === workspaceId
      ? scopeState.selection
      : { scope: permissions?.canViewTeamUsage ? 'workspace' : 'self', memberId: '' }
  const scopeQuery = analyticsScopeQuery(scopeSelection)
  const appliedFilters = useMemo(() => ({ ...urlFilters, actorMemberId: '' }), [urlFilters])
  const role = workspace ? normalizeWorkspaceRole(workspace.type, workspace.role) : null
  const canManagePolicy = Boolean(
    workspace &&
    ((workspace.type === 'personal' && role === 'owner') ||
      (workspace.type === 'enterprise' && role === 'admin'))
  )
  const membersQuery = useQuery({
    queryKey: ['member/list', workspace?.id, 'audit-filter-options'],
    queryFn: () => listAllAuditFilterMembers(workspace!.id),
    enabled: Boolean(workspace && permissions?.scope !== 'self'),
    staleTime: 60_000
  })

  const listQuery = useQuery({
    queryKey: [
      'audit/list',
      workspace?.id,
      permissions?.scope,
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
        workspace_id: workspace!.id,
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
    enabled: Boolean(workspace)
  })

  const policyQuery = useQuery({
    queryKey: ['audit/policy', workspace?.id],
    queryFn: () => auditPolicyGet(workspace!.id),
    enabled: Boolean(workspace)
  })

  const updatePolicy = useMutation({
    mutationFn: auditPolicyUpdate,
    onSuccess: async (policy, variables) => {
      queryClient.setQueryData(['audit/policy', variables.workspace_id], policy)
      await queryClient.invalidateQueries({ queryKey: ['audit/list', variables.workspace_id] })
      setPolicyWorkspaceId(null)
      setToast({
        visible: true,
        message: copy('操作记录策略已保存', 'Audit log policy saved'),
        tone: 'success'
      })
    },
    onError: error => {
      setToast({
        visible: true,
        message: error instanceof Error ? error.message : copy('保存失败', 'Save failed'),
        tone: 'danger'
      })
    }
  })

  const policyStatus = useMemo(() => {
    if (policyQuery.isError) return copy('不可用', 'Unavailable')
    if (!policyQuery.data) return copy('读取中', 'Loading')
    if (!policyQuery.data.enabled) return copy('已关闭', 'Disabled')
    return copy(
      `保存 ${policyQuery.data.retention_days} 天`,
      `${policyQuery.data.retention_days}-day retention`
    )
  }, [copy, policyQuery.data, policyQuery.isError])

  async function handleExport(format: 'csv' | 'xlsx') {
    if (!workspace) return
    setExporting(format)
    try {
      const requestRange = resolveDateTimeRangeForRequest(appliedFilters.timeRange)
      const result = await auditExport({
        workspace_id: workspace.id,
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
      setToast({
        visible: true,
        message: error instanceof Error ? error.message : copy('导出失败', 'Export failed'),
        tone: 'danger'
      })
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
            actor_member_id: normalized.actorMemberId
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

  if (loading || !workspace) {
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
      inline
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
            <Dropdown
              selectedOptions={[draftFilters.outcome]}
              value={
                draftFilters.outcome === 'all'
                  ? copy('全部结果', 'All outcomes')
                  : draftFilters.outcome === 'succeeded'
                    ? copy('成功', 'Success')
                    : draftFilters.outcome === 'denied'
                      ? copy('拒绝', 'Denied')
                      : copy('失败', 'Failed')
              }
              onOptionSelect={(_, data) =>
                setDraftFilters(current => ({
                  ...current,
                  outcome: data.optionValue as 'all' | AuditOutcome
                }))
              }>
              <Option value="all">{copy('全部结果', 'All outcomes')}</Option>
              <Option value="succeeded">{copy('成功', 'Success')}</Option>
              <Option value="failed">{copy('失败', 'Failed')}</Option>
              <Option value="denied">{copy('拒绝', 'Denied')}</Option>
            </Dropdown>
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
      <div className={styles.headerFilter}>{auditFilterBar}</div>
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
        {canManagePolicy ? (
          <Button
            appearance="secondary"
            icon={<Settings2 size={17} />}
            aria-label={copy('设置保存策略', 'Configure retention policy')}
            title={copy('设置保存策略', 'Configure retention policy')}
            onClick={() => {
              setPolicyEnabled(policyQuery.data?.enabled ?? true)
              setRetentionDays(policyQuery.data?.retention_days ?? 7)
              setPolicyWorkspaceId(workspace.id)
            }}>
            {copy('保存策略', 'Retention policy')}
          </Button>
        ) : null}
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
          titleAdornment={
            <>
              <DataFreshnessInfo kind="auditSnapshot" />
              {policyQuery.isLoading ? (
                <SkeletonBlock className="h-6 w-20 rounded-full" />
              ) : (
                <Badge appearance="tint" color={policyQuery.data?.enabled ? 'success' : 'subtle'}>
                  {policyStatus}
                </Badge>
              )}
            </>
          }
          actions={
            <div className="console-query-header-actions">
              <AnalyticsScopePicker
                canViewWorkspace={Boolean(permissions?.canViewTeamUsage)}
                members={membersQuery.data ?? []}
                selection={scopeSelection}
                onChange={selection => {
                  setScopeState({ workspaceId, selection })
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
        {policyQuery.data && !policyQuery.data.enabled ? (
          <MessageBar intent="warning">
            <MessageBarBody>
              {copy(
                '当前 Workspace 已停止记录新操作；已有记录会按关闭前的保存期限自然清理。',
                'New activity is no longer recorded; existing entries expire under the retention period set before disabling.'
              )}
            </MessageBarBody>
          </MessageBar>
        ) : null}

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
                  className={dataTableClassName(styles.table)}
                  aria-label={copy('操作记录', 'Audit Log')}>
                  <TableHeader>
                    <TableRow>
                      <TableHeaderCell className={styles.headerCell}>
                        {copy('时间', 'Time')}
                      </TableHeaderCell>
                      <TableHeaderCell className={styles.headerCell}>
                        {copy('操作人', 'Actor')}
                      </TableHeaderCell>
                      <TableHeaderCell className={styles.headerCell}>
                        {copy('动作', 'Action')}
                      </TableHeaderCell>
                      <TableHeaderCell className={styles.headerCell}>
                        {copy('对象', 'Target')}
                      </TableHeaderCell>
                      <TableHeaderCell className={styles.headerCell}>
                        {copy('结果', 'Outcome')}
                      </TableHeaderCell>
                      <TableHeaderCell className={styles.headerCell}>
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
                        onClick={() => setSelected({ workspaceId: workspace.id, entry })}
                        onKeyDown={event => {
                          if (event.key === 'Enter')
                            setSelected({ workspaceId: workspace.id, entry })
                        }}>
                        <TableCell className={styles.mono}>
                          {formatTime(entry.time, locale)}
                        </TableCell>
                        <TableCell>
                          <div style={{ display: 'flex', flexDirection: 'column' }}>
                            <Text weight="semibold">
                              {entry.actor_name || entry.actor_email || '—'}
                            </Text>
                            {entry.actor_name && entry.actor_email ? (
                              <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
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
        open={policyWorkspaceId === workspace.id}
        onOpenChange={(_, data) => !data.open && setPolicyWorkspaceId(null)}>
        <DialogSurface>
          <DialogBody>
            <DialogContent>
              <div style={{ display: 'flex', flexDirection: 'column', gap: 20 }}>
                <div>
                  <Text as="h2" size={500} weight="semibold">
                    {copy('操作记录保存策略', 'Audit log retention')}
                  </Text>
                  <Text as="p" style={{ color: tokens.colorNeutralForeground3 }}>
                    {copy(
                      '最长保存 30 天。关闭不会立即删除已有记录。',
                      'Retention is capped at 30 days. Disabling does not immediately delete existing entries.'
                    )}
                  </Text>
                </div>
                <Switch
                  checked={policyEnabled}
                  label={copy('记录新的管理操作', 'Record new management actions')}
                  onChange={(_, data) => setPolicyEnabled(data.checked)}
                />
                <Field label={copy('保存时长', 'Retention period')}>
                  <Dropdown
                    value={copy(`${retentionDays} 天`, `${retentionDays} days`)}
                    selectedOptions={[String(retentionDays)]}
                    disabled={!policyEnabled}
                    onOptionSelect={(_, data) => setRetentionDays(Number(data.optionValue))}>
                    {RETENTION_OPTIONS.map(days => (
                      <Option key={days} value={String(days)}>
                        {copy(`${days} 天`, `${days} days`)}
                      </Option>
                    ))}
                  </Dropdown>
                </Field>
              </div>
            </DialogContent>
            <DialogActions>
              <Button appearance="secondary" onClick={() => setPolicyWorkspaceId(null)}>
                {copy('取消', 'Cancel')}
              </Button>
              <Button
                appearance="primary"
                shape="circular"
                disabled={updatePolicy.isPending}
                onClick={() =>
                  updatePolicy.mutate({
                    workspace_id: policyWorkspaceId ?? workspace.id,
                    enabled: policyEnabled,
                    retention_days: policyEnabled
                      ? retentionDays
                      : (policyQuery.data?.retention_days ?? retentionDays)
                  })
                }>
                {updatePolicy.isPending ? copy('保存中…', 'Saving…') : copy('保存', 'Save')}
              </Button>
            </DialogActions>
          </DialogBody>
        </DialogSurface>
      </Dialog>

      <Dialog
        open={selected?.workspaceId === workspace.id}
        onOpenChange={(_, data) => !data.open && setSelected(null)}>
        <DialogSurface>
          <DialogBody>
            <DialogContent>
              {selected?.workspaceId === workspace.id ? (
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
                      {copy('安全摘要', 'Safe attributes')}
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
    </ConsoleSection>
  )
}
