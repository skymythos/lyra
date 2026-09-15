import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ArrowDown, ArrowUp, ArrowUpDown, Plus } from 'lucide-react'

import { memberList, memberSpendLimits, memberUpdate } from '@/api/endpoints/workspace'
import type { Member, MemberRole, MemberStatus } from '@/api/types'
import { Button } from '@/components/ui/button'
import { DataTableViewport } from '@/components/table/DataTable'
import {
  Badge,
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
import { Field } from '@/components/ui/forms'
import { SegmentedOption } from '@/components/ui/segmented'
import { tokens } from '@/components/ui/tokens'
import { ConsolePanel } from '@/features/console/components/ConsolePanel'
import { QueryFilterBar, type QueryFilterTag } from '@/features/console/components/QueryFilterBar'
import { TablePager } from '@/features/console/components/TablePager'
import { ConsolePageHeader, ConsoleSection } from '@/features/console/layout/ConsoleLayout'
import {
  readEnumQueryParam,
  readQueryParam,
  replaceManagedQueryParams
} from '@/features/console/state/queryFilterUrl'
import { useUrlFilterState } from '@/features/console/state/useUrlFilterState'
import { useI18n } from '@/i18n/I18nProvider'
import { formatUsd } from '@/lib/formatCurrency'
import { usePlatform } from '@/state/PlatformContext'
import { useAuth } from '@/state/AuthContext'
import MemberAccountDrawer from './MemberAccountDrawer'

function limitSummary(member: Member, copy: (zh: string, en: string) => string) {
  return <MemberLimits member={member} copy={copy} />
}

function MemberLimits({
  member,
  copy
}: {
  member: Member
  copy: (zh: string, en: string) => string
}) {
  const query = useQuery({
    queryKey: ['member/spend_limits', member.user_id],
    queryFn: () => memberSpendLimits({ user_id: member.user_id })
  })
  if (query.isLoading) return <Text size={200}>{copy('读取中…', 'Loading…')}</Text>
  if (query.isError || !query.data)
    return (
      <Text size={200} style={{ color: tokens.colorPaletteRedForeground1 }}>
        {copy('额度不可用', 'Limits unavailable')}
      </Text>
    )
  return (
    <Text size={200} className="font-mono">
      {query.data.periods
        .map(
          period =>
            `${period.period_days}d ${period.limit_usd == null ? '∞' : formatUsd(Number(period.limit_usd))}`
        )
        .join(' · ')}
    </Text>
  )
}

type MemberRoleFilter = 'all' | MemberRole
type MemberAccessFilter = 'all' | MemberStatus

interface MemberFilterState {
  query: string
  role: MemberRoleFilter
  accessStatus: MemberAccessFilter
}

function memberFiltersFromSearchParams(params: URLSearchParams): MemberFilterState {
  return {
    query: readQueryParam(params, 'q'),
    role: readEnumQueryParam(params, 'role', ['all', 'admin', 'member'], 'all'),
    accessStatus: readEnumQueryParam(
      params,
      'access_status',
      ['all', 'active', 'suspended'],
      'all'
    )
  }
}

export default function MembersView() {
  const { copy } = useI18n()
  const { isAdmin, loading } = usePlatform()
  const { user } = useAuth()
  const client = useQueryClient()
  const {
    applied: appliedFilters,
    draft: draftFilters,
    setDraft: setDraftFilters,
    setSearchParams
  } = useUrlFilterState(memberFiltersFromSearchParams)
  const [creating, setCreating] = useState(false)
  const [page, setPage] = useState(1)
  const [pageSize, setPageSize] = useState(20)
  const [editing, setEditing] = useState<Member | null>(null)
  const [spendSort, setSpendSort] = useState<'none' | 'asc' | 'desc'>('none')
  const appliedQuery = appliedFilters.query
  const appliedRole = appliedFilters.role
  const appliedAccessStatus = appliedFilters.accessStatus
  const hasFilters =
    Boolean(appliedQuery.trim()) || appliedRole !== 'all' || appliedAccessStatus !== 'all'
  const query = useQuery({
    queryKey: [
      'platform/members',
      page,
      pageSize,
      spendSort,
      appliedQuery,
      appliedRole,
      appliedAccessStatus
    ],
    queryFn: () =>
      memberList({
        q: appliedQuery.trim() || undefined,
        role: appliedRole === 'all' ? undefined : appliedRole,
        access_status: appliedAccessStatus === 'all' ? undefined : appliedAccessStatus,
        page,
        page_size: pageSize,
        sort: spendSort === 'none' ? undefined : 'month_spend_usd',
        order: spendSort === 'none' ? undefined : spendSort
      }),
    enabled: isAdmin
  })

  function applyMemberFilters(next: MemberFilterState = draftFilters) {
    const normalized: MemberFilterState = {
      query: next.query,
      role: next.role,
      accessStatus: next.accessStatus
    }
    setDraftFilters(normalized)
    setPage(1)
    setSearchParams(
      current =>
        replaceManagedQueryParams(
          current,
          {
            q: normalized.query.trim(),
            role: normalized.role,
            access_status: normalized.accessStatus
          },
          ['all']
        ),
      { replace: true }
    )
  }

  function restoreMemberStructuredDraft() {
    setDraftFilters(current => ({
      ...current,
      role: appliedRole,
      accessStatus: appliedAccessStatus
    }))
  }

  function removeMemberFilter(id: string) {
    applyMemberFilters({
      ...appliedFilters,
      role: id === 'role' ? 'all' : appliedRole,
      accessStatus: id === 'accessStatus' ? 'all' : appliedAccessStatus
    })
  }

  const memberFilterTags: QueryFilterTag[] = [
    ...(appliedRole !== 'all'
      ? [
          {
            id: 'role',
            label: copy('角色', 'Role'),
            value: appliedRole === 'admin' ? copy('管理员', 'Admin') : copy('成员', 'Member')
          }
        ]
      : []),
    ...(appliedAccessStatus !== 'all'
      ? [
          {
            id: 'accessStatus',
            label: copy('状态', 'Status'),
            value:
              appliedAccessStatus === 'active' ? copy('启用', 'Active') : copy('停用', 'Suspended')
          }
        ]
      : [])
  ]
  const statusToggle = useMutation({
    // Success and failure toasts fire inside the endpoint wrapper.
    mutationFn: (input: { user_id: string; access_status: Member['access_status'] }) =>
      memberUpdate(input),
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: ['platform/members'] })
    }
  })

  function isProtectedMember(member: Member) {
    return Boolean(member.is_platform_creator) || String(member.user_id) === String(user?.id)
  }

  if (loading) return <Text>{copy('正在读取权限…', 'Loading permissions…')}</Text>
  if (!isAdmin)
    return (
      <MessageBar intent="error">
        <MessageBarBody>
          {copy('只有管理员可以管理成员。', 'Only admins can manage members.')}
        </MessageBarBody>
      </MessageBar>
    )

  const members = query.data?.items ?? []
  return (
    <>
      <ConsolePageHeader
        title={copy('成员管理', 'Members')}
        actions={
          <Button appearance="primary" icon={<Plus />} onClick={() => setCreating(true)}>
            {copy('创建账户', 'Create account')}
          </Button>
        }
      />
      <ConsoleSection fillViewport>
        <div className="flex min-h-0 flex-1 flex-col gap-6">
          {query.isError ? (
            <MessageBar intent="error">
              <MessageBarBody>
                {copy(
                  '成员列表加载失败，请刷新后重试。',
                  'Could not load members. Refresh and try again.'
                )}
              </MessageBarBody>
            </MessageBar>
          ) : null}
          <QueryFilterBar
              appliedFiltersLabel={copy('已应用', 'Applied')}
              applyLabel={copy('应用筛选', 'Apply filters')}
              clearAllLabel={copy('清除全部', 'Clear all')}
              closeLabel={copy('关闭筛选', 'Close filters')}
              overflowFiltersLabel={copy('个更多筛选', 'more filters')}
              filterHeading={copy('高级筛选', 'Advanced filters')}
              filterLabel={copy('筛选', 'Filters')}
              loading={query.isFetching}
              resetLabel={copy('重置', 'Reset')}
              searchLabel={copy('查询', 'Search')}
              searchPlaceholder={copy('搜索成员名字', 'Search member name')}
              searchValue={draftFilters.query}
              tags={memberFilterTags}
              onApply={() => applyMemberFilters()}
              onCancelFilters={restoreMemberStructuredDraft}
              onClearAll={() =>
                applyMemberFilters({ query: '', role: 'all', accessStatus: 'all' })
              }
              onFilterOpen={restoreMemberStructuredDraft}
              onRemoveFilter={removeMemberFilter}
              onResetFilters={() =>
                setDraftFilters(current => ({
                  ...current,
                  role: 'all',
                  accessStatus: 'all'
                }))
              }
              onSearchValueChange={value =>
                setDraftFilters(current => ({ ...current, query: value }))
              }
              filterContent={
                <>
                  <Field label={copy('是否管理员', 'Admin')}>
                    <div
                      role="radiogroup"
                      aria-label={copy('是否管理员', 'Admin')}
                      className="flex w-full rounded-ui-md bg-ui-secondary p-0.5">
                      <SegmentedOption
                        value="all"
                        size="sm"
                        current={draftFilters.role}
                        label={copy('全部', 'All')}
                        onSelect={role =>
                          setDraftFilters(current => ({ ...current, role }))
                        }
                      />
                      <SegmentedOption
                        value="admin"
                        size="sm"
                        current={draftFilters.role}
                        label={copy('管理员', 'Admin')}
                        onSelect={role =>
                          setDraftFilters(current => ({ ...current, role }))
                        }
                      />
                      <SegmentedOption
                        value="member"
                        size="sm"
                        current={draftFilters.role}
                        label={copy('成员', 'Member')}
                        onSelect={role =>
                          setDraftFilters(current => ({ ...current, role }))
                        }
                      />
                    </div>
                  </Field>
                  <Field label={copy('启用状态', 'Status')}>
                    <div
                      role="radiogroup"
                      aria-label={copy('启用状态', 'Status')}
                      className="flex w-full rounded-ui-md bg-ui-secondary p-0.5">
                      <SegmentedOption
                        value="all"
                        size="sm"
                        current={draftFilters.accessStatus}
                        label={copy('全部', 'All')}
                        onSelect={accessStatus =>
                          setDraftFilters(current => ({ ...current, accessStatus }))
                        }
                      />
                      <SegmentedOption
                        value="active"
                        size="sm"
                        current={draftFilters.accessStatus}
                        label={copy('启用', 'Active')}
                        onSelect={accessStatus =>
                          setDraftFilters(current => ({ ...current, accessStatus }))
                        }
                      />
                      <SegmentedOption
                        value="suspended"
                        size="sm"
                        current={draftFilters.accessStatus}
                        label={copy('停用', 'Suspended')}
                        onSelect={accessStatus =>
                          setDraftFilters(current => ({ ...current, accessStatus }))
                        }
                      />
                    </div>
                  </Field>
                </>
              }
            />
          <ConsolePanel style={{ minHeight: 0, overflow: 'hidden', padding: 0 }}>
            <DataTableViewport aria-label={copy('成员列表', 'Member list')}>
              <Table className="table-fixed" style={{ minWidth: 940 }}>
                <TableHeader>
                  <TableRow>
                    <TableHeaderCell className="w-[24%]">{copy('成员', 'Member')}</TableHeaderCell>
                    <TableHeaderCell className="w-[10%]">{copy('角色', 'Role')}</TableHeaderCell>
                    <TableHeaderCell className="w-[12%]">{copy('状态', 'Status')}</TableHeaderCell>
                    <TableHeaderCell className="w-[14%]">
                      <button
                        type="button"
                        className="inline-flex items-center gap-1 text-left hover:opacity-80"
                        aria-label={copy(
                          spendSort === 'desc'
                            ? '本月金额降序，点击改为升序'
                            : spendSort === 'asc'
                              ? '本月金额升序，点击取消排序'
                              : '按本月金额排序',
                          spendSort === 'desc'
                            ? 'Monthly spend descending; click for ascending'
                            : spendSort === 'asc'
                              ? 'Monthly spend ascending; click to clear sorting'
                              : 'Sort by monthly spend'
                        )}
                        onClick={() => {
                          setSpendSort(current =>
                            current === 'none' ? 'desc' : current === 'desc' ? 'asc' : 'none'
                          )
                          setPage(1)
                        }}>
                        {copy('本月金额', 'Monthly spend')}
                        {spendSort === 'desc' ? (
                          <ArrowDown className="size-3.5" aria-hidden="true" />
                        ) : spendSort === 'asc' ? (
                          <ArrowUp className="size-3.5" aria-hidden="true" />
                        ) : (
                          <ArrowUpDown className="size-3.5 opacity-40" aria-hidden="true" />
                        )}
                      </button>
                    </TableHeaderCell>
                    <TableHeaderCell className="w-[22%]">
                      {copy('金额额度', 'Spending limits')}
                    </TableHeaderCell>
                    <TableHeaderCell className="w-[18%]">{copy('操作', 'Actions')}</TableHeaderCell>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {query.isLoading ? (
                    <TableRow>
                      <TableCell colSpan={6}>
                        <Text>{copy('正在加载…', 'Loading…')}</Text>
                      </TableCell>
                    </TableRow>
                  ) : members.length === 0 ? (
                    <TableRow>
                      <TableCell colSpan={6}>
                        <Text>
                          {hasFilters
                            ? copy('没有符合筛选条件的成员。', 'No members match these filters.')
                            : copy('暂无成员。', 'No members yet.')}
                        </Text>
                      </TableCell>
                    </TableRow>
                  ) : (
                    members.map(member => (
                      <TableRow key={member.user_id}>
                        <TableCell>
                          <Text weight="semibold">{member.name}</Text>
                          <Text
                            size={200}
                            style={{ color: tokens.colorNeutralForeground3, display: 'block' }}>
                            {member.email}
                          </Text>
                        </TableCell>
                        <TableCell>{member.role}</TableCell>
                        <TableCell>
                          <Badge
                            appearance="tint"
                            color={
                              member.access_status === 'active'
                                ? 'success'
                                : member.access_status === 'suspended'
                                  ? 'danger'
                                  : 'warning'
                            }>
                            {member.access_status === 'active'
                                ? copy('启用', 'Active')
                                : copy('停用', 'Suspended')}
                          </Badge>
                        </TableCell>
                        <TableCell className="font-mono">
                          {formatUsd(member.month_spend_usd)}
                        </TableCell>
                        <TableCell>{limitSummary(member, copy)}</TableCell>
                        <TableCell>
                          <div className="flex items-center gap-3">
                            <Button
                              variant="link"
                              size="small"
                              className="h-auto px-0 hover:no-underline hover:opacity-80"
                              disabled={
                                isProtectedMember(member) ||
                                (statusToggle.isPending &&
                                  statusToggle.variables?.user_id === member.user_id)
                              }
                              onClick={() =>
                                statusToggle.mutate({
                                  user_id: member.user_id,
                                  access_status:
                                    member.access_status === 'active' ? 'suspended' : 'active'
                                })
                              }>
                              {member.access_status === 'active'
                                ? copy('停用', 'Suspend')
                                : copy('启用', 'Enable')}
                            </Button>
                            <Button
                              variant="link"
                              size="small"
                              className="h-auto px-0 hover:no-underline hover:opacity-80"
                              onClick={() => setEditing(member)}>
                              {copy('编辑', 'Edit')}
                            </Button>
                          </div>
                        </TableCell>
                      </TableRow>
                    ))
                  )}
                </TableBody>
              </Table>
            </DataTableViewport>
            <TablePager
              page={page}
              pageSize={pageSize}
              total={query.data?.total ?? 0}
              unitLabel={{ zh: '位成员', en: 'members' }}
              onPage={setPage}
              onPageSize={setPageSize}
              onRefresh={() => void query.refetch()}
              isRefreshing={query.isFetching}
            />
          </ConsolePanel>
          {editing ? (
            <MemberAccountDrawer
              mode="edit"
              member={editing}
              onClose={() => setEditing(null)}
              onSaved={() => {
                setEditing(null)
                void client.invalidateQueries({ queryKey: ['platform/members'] })
                void client.invalidateQueries({ queryKey: ['member/spend_limits'] })
              }}
            />
          ) : null}
        </div>
      </ConsoleSection>
      {creating ? (
        <MemberAccountDrawer
          mode="create"
          onClose={() => setCreating(false)}
          onSaved={() => {
            setPage(1)
            void client.invalidateQueries({ queryKey: ['platform/members'] })
            void client.invalidateQueries({ queryKey: ['member/spend_limits'] })
            void client.invalidateQueries({ queryKey: ['platform/apikeys'] })
          }}
        />
      ) : null}
    </>
  )
}

