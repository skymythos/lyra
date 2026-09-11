import { useEffect, useState, type FormEvent } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Pencil, Plus, Power } from 'lucide-react'

import { ApiError, errorMessage } from '@/api/errors'
import {
  memberList,
  memberSpendLimits,
  memberSpendLimitsUpdate,
  memberUpdate
} from '@/api/endpoints/workspace'
import type { Member } from '@/api/types'
import { Button } from '@/components/ui/button'
import { DataTableViewport } from '@/components/table/DataTable'
import { Field, Input } from '@/components/ui/forms'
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
import CreateMemberDrawer from './CreateMemberDrawer'

import {
  editorValuesToLimitPayload,
  limitsToEditorValues,
  type LimitEditorValues
} from './keyMembersViewModel'

function visibleError(error: unknown, locale: 'zh' | 'en') {
  if (error instanceof ApiError)
    return error.message || errorMessage(error.code, locale === 'zh' ? 'zh-CN' : 'en-US')
  return error instanceof Error
    ? error.message
    : locale === 'zh'
      ? '操作失败，请重试。'
      : 'The action failed. Try again.'
}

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
  const { copy } = useI18n()
  const { isAdmin, loading } = usePlatform()
  const client = useQueryClient()
  const [creating, setCreating] = useState(false)
  const [page, setPage] = useState(1)
  const [pageSize, setPageSize] = useState(20)
  const [editing, setEditing] = useState<Member | null>(null)
  const query = useQuery({
    queryKey: ['platform/members', page, pageSize],
    queryFn: () => memberList({ page, page_size: pageSize }),
    enabled: isAdmin
  })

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
                    <TableHeaderCell />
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
                          <Button
                            appearance="subtle"
                            size="small"
                            icon={<Pencil className="h-4 w-4" />}
                            onClick={() => setEditing(member)}>
                            {copy('编辑', 'Edit')}
                          </Button>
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
            <MemberEditor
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
        <CreateMemberDrawer
          onClose={() => setCreating(false)}
          onCreated={() => {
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

function MemberEditor({
  member,
  onClose,
  onSaved
}: {
  member: Member
  onClose: () => void
  onSaved: () => void
}) {
  const { copy, locale } = useI18n()
  const { user } = useAuth()
  const limits = useQuery({
    queryKey: ['member/spend_limits', member.user_id],
    queryFn: () => memberSpendLimits({ user_id: member.user_id })
  })
  const [name, setName] = useState(member.name)
  const [email, setEmail] = useState(member.email)
  const [limitValues, setLimitValues] = useState<LimitEditorValues | null>(null)
  useEffect(() => {
    if (limits.data) setLimitValues(limitsToEditorValues(limits.data))
  }, [member.user_id, limits.data])
  const profile = useMutation({ mutationFn: memberUpdate, onSuccess: onSaved })
  const limitMutation = useMutation({ mutationFn: memberSpendLimitsUpdate, onSuccess: onSaved })
  const status = useMutation({ mutationFn: memberUpdate, onSuccess: onSaved })
  const isProtected =
    member.role === 'admin' &&
      member.user_id != null &&
      String(member.user_id) === String(user?.id)
  const canSetStatus = !isProtected && (member.access_status === 'active' || member.access_status === 'suspended')
  const limitsReady = Boolean(limitValues) && !limits.isError

  return (
    <ConsolePanel>
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <Text size={300} weight="semibold">
            {copy('编辑成员', 'Edit member')} · {member.name}
          </Text>
          <Text
            size={200}
            style={{ color: tokens.colorNeutralForeground3, display: 'block', marginTop: 4 }}>
            {copy(
              '更新成员资料、金额额度或访问状态。',
              'Update member details, spending limits or access status.'
            )}
          </Text>
        </div>
        <Button appearance="subtle" onClick={onClose}>
          {copy('关闭', 'Close')}
        </Button>
      </div>
      <form
        className="mt-4 grid gap-3 sm:grid-cols-3"
        onSubmit={(event: FormEvent<HTMLFormElement>) => {
          event.preventDefault()
          profile.mutate({ user_id: member.user_id, name, email })
        }}>
        <Field label={copy('姓名', 'Name')}>
          <Input value={name} onChange={(_, data) => setName(data.value)} />
        </Field>
        <Field label={copy('邮箱', 'Email')}>
          <Input type="email" value={email} onChange={(_, data) => setEmail(data.value)} />
        </Field>
        <div className="flex items-end">
          <Button appearance="primary" type="submit" disabled={!limitsReady || profile.isPending}>
            {profile.isPending ? copy('保存中…', 'Saving…') : copy('保存资料', 'Save profile')}
          </Button>
        </div>
      </form>
      {profile.isError ? (
        <Text
          role="alert"
          size={200}
          style={{ color: tokens.colorPaletteRedForeground1, display: 'block', marginTop: 12 }}>
          {visibleError(profile.error, locale)}
        </Text>
      ) : null}
      <div className="mt-5">
        <Text size={300} weight="semibold">
          {copy('金额额度', 'Spending limits')}
        </Text>
        {limits.isLoading ? (
          <Text size={200}>
            {copy(
              '正在读取现有额度；读取完成前不能保存。',
              'Reading current limits; saving is disabled until it completes.'
            )}
          </Text>
        ) : limits.isError || !limitValues ? (
          <Text role="alert" size={200} style={{ color: tokens.colorPaletteRedForeground1 }}>
            {copy(
              '无法读取现有额度；为避免意外改为无限，已禁止保存。',
              'Current limits could not be read; saving is disabled to avoid accidentally making them unlimited.'
            )}
          </Text>
        ) : (
          <form
            className="mt-3 grid gap-3 sm:grid-cols-4"
            onSubmit={(event: FormEvent<HTMLFormElement>) => {
              event.preventDefault()
              limitMutation.mutate({
                user_id: member.user_id,
                ...editorValuesToLimitPayload(limitValues)
              })
            }}>
            <Field label={copy('日额度 USD', 'Daily USD')}>
              <Input
                inputMode="decimal"
                value={limitValues.day}
                onChange={(_, data) =>
                  setLimitValues(current => (current ? { ...current, day: data.value } : current))
                }
              />
            </Field>
            <Field label={copy('7 日额度 USD', '7-day USD')}>
              <Input
                inputMode="decimal"
                value={limitValues.week}
                onChange={(_, data) =>
                  setLimitValues(current => (current ? { ...current, week: data.value } : current))
                }
              />
            </Field>
            <Field label={copy('30 日额度 USD', '30-day USD')}>
              <Input
                inputMode="decimal"
                value={limitValues.month}
                onChange={(_, data) =>
                  setLimitValues(current => (current ? { ...current, month: data.value } : current))
                }
              />
            </Field>
            <div className="flex items-end">
              <Button appearance="primary" type="submit" disabled={limitMutation.isPending}>
                {limitMutation.isPending
                  ? copy('保存中…', 'Saving…')
                  : copy('保存金额额度', 'Save limits')}
              </Button>
            </div>
          </form>
        )}
      </div>
      {limitMutation.isError ? (
        <Text
          role="alert"
          size={200}
          style={{ color: tokens.colorPaletteRedForeground1, display: 'block', marginTop: 12 }}>
          {visibleError(limitMutation.error, locale)}
        </Text>
      ) : null}
      <div className="mt-5 border-t pt-4">
        <Text size={300} weight="semibold">
          {copy('成员状态', 'Member status')}
        </Text>
        <Text
          size={200}
          style={{ color: tokens.colorNeutralForeground3, display: 'block', marginTop: 4 }}>
          {isProtected
            ? copy(
                '平台创建者和当前管理员本人不能在此停用。',
                'The platform creator and current admin cannot be suspended here.'
              )
            : copy(
                  '此操作只更新状态，不会修改姓名、邮箱或金额额度。',
                  'This action updates only status, not profile or limits.'
                )}
        </Text>
        <Button
          appearance="secondary"
          className="mt-3"
          icon={<Power className="h-4 w-4" />}
          disabled={!canSetStatus || status.isPending}
          onClick={() =>
            status.mutate({
              user_id: member.user_id,
              access_status: member.access_status === 'active' ? 'suspended' : 'active'
            })
          }>
          {status.isPending
            ? copy('更新中…', 'Updating…')
            : member.access_status === 'active'
              ? copy('停用成员', 'Suspend member')
              : copy('恢复成员', 'Restore member')}
        </Button>
        {status.isError ? (
          <Text
            role="alert"
            size={200}
            style={{ color: tokens.colorPaletteRedForeground1, display: 'block', marginTop: 12 }}>
            {visibleError(status.error, locale)}
          </Text>
        ) : null}
      </div>
    </ConsolePanel>
  )
}
