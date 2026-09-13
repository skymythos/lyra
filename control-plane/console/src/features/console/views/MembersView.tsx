import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Plus } from 'lucide-react'

import { ApiError, errorMessage } from '@/api/errors'
import { memberList, memberSpendLimits, memberUpdate } from '@/api/endpoints/workspace'
import type { Member } from '@/api/types'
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
import { tokens } from '@/components/ui/tokens'
import { ConsolePanel } from '@/features/console/components/ConsolePanel'
import { TablePager } from '@/features/console/components/TablePager'
import { ConsolePageHeader, ConsoleSection } from '@/features/console/layout/ConsoleLayout'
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

export default function MembersView() {
  const { copy, locale } = useI18n()
  const { isAdmin, loading } = usePlatform()
  const { user } = useAuth()
  const client = useQueryClient()
  const [creating, setCreating] = useState(false)
  const [page, setPage] = useState(1)
  const [pageSize, setPageSize] = useState(20)
  const [editing, setEditing] = useState<Member | null>(null)
  const [actionError, setActionError] = useState('')
  const query = useQuery({
    queryKey: ['platform/members', page, pageSize],
    queryFn: () => memberList({ page, page_size: pageSize }),
    enabled: isAdmin
  })
  const statusToggle = useMutation({
    mutationFn: memberUpdate,
    onSuccess: () => {
      setActionError('')
      void client.invalidateQueries({ queryKey: ['platform/members'] })
    },
    onError: caught => {
      setActionError(
        caught instanceof ApiError
          ? errorMessage(caught.code, locale === 'zh' ? 'zh-CN' : 'en-US')
          : copy('状态更新失败，请重试。', 'Could not update the status. Try again.')
      )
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
        <div className="flex min-h-0 flex-col gap-4">
          <p className="text-sm text-ui-muted-foreground">
            {copy(
              '管理员创建账户并将初始密码交给员工；员工登录后可自行修改密码。',
              'Admins create accounts and share the initial password with employees, who can change it after signing in.'
            )}
          </p>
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
          {actionError ? (
            <MessageBar intent="error">
              <MessageBarBody>{actionError}</MessageBarBody>
            </MessageBar>
          ) : null}
          <ConsolePanel style={{ minHeight: 0, overflow: 'hidden', padding: 0 }}>
            <DataTableViewport aria-label={copy('成员列表', 'Member list')}>
              <Table style={{ minWidth: 940 }}>
                <TableHeader>
                  <TableRow>
                    <TableHeaderCell>{copy('成员', 'Member')}</TableHeaderCell>
                    <TableHeaderCell>{copy('角色', 'Role')}</TableHeaderCell>
                    <TableHeaderCell>{copy('状态', 'Status')}</TableHeaderCell>
                    <TableHeaderCell>{copy('本月金额', 'Monthly spend')}</TableHeaderCell>
                    <TableHeaderCell>{copy('金额额度', 'Spending limits')}</TableHeaderCell>
                    <TableHeaderCell>{copy('操作', 'Actions')}</TableHeaderCell>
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
                        <Text>{copy('暂无成员。', 'No members yet.')}</Text>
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
                              style={{
                                color:
                                  member.access_status === 'active'
                                    ? tokens.colorPaletteRedForeground1
                                    : tokens.colorPaletteGreenForeground1
                              }}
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

