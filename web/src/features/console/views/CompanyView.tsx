import {
  Building2,
  ChartNoAxesColumnIncreasing,
  ClipboardCopy,
  Globe2,
  LockKeyhole,
  Mail,
  MoreHorizontal,
  Power,
  Pencil,
  RotateCw,
  Save,
  Search,
  Trash2,
  UserPlus,
  X
} from 'lucide-react'
import { useEffect, useMemo, useRef, useState, type FormEvent } from 'react'
import { useQuery } from '@tanstack/react-query'
import { useLocation } from 'react-router-dom'

import { Badge, Text } from '@/components/ui/display'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogActions,
  DialogBody,
  DialogContent,
  DialogSurface,
  DialogTitle
} from '@/components/ui/dialog'
import {
  Menu,
  MenuDivider,
  MenuItem,
  MenuList,
  MenuPopover,
  MenuTrigger
} from '@/components/ui/menu'
import { Dropdown, Option } from '@/components/ui/select'
import { Field, Input } from '@/components/ui/forms'
import { tokens } from '@/components/ui/tokens'

import { MemberRoleBadge } from '@/features/console/components/MemberRoleBadge'
import { ConsoleTableSkeleton } from '@/features/console/components/ConsoleLoadingSkeleton'
import { ConsolePanel } from '@/features/console/components/ConsolePanel'
import { TablePager } from '@/features/console/components/TablePager'
import { ConsolePageHeader, ConsoleSection } from '@/features/console/layout/ConsoleLayout'
import { Toast } from '@/features/console/components/Toast'
import { WorkspaceTimeZoneSelect } from '@/features/console/components/WorkspaceTimeZoneSelect'
import type { Member } from '@/api/types'
import { toLegacyMember, useWorkspace } from '@/features/console/state/legacyWorkspace'
import type { LegacyMember } from '@/features/console/state/legacyWorkspace'
import { useWorkspace as useNewWorkspace } from '@/state/WorkspaceContext'
import { useI18n } from '@/i18n/I18nProvider'
import { apigoCompactButtonLayoutClass } from '@/lib/button-shapes'
import { copyTextToClipboard } from '@/lib/clipboard'
import { formatUsd, formatUsdExact } from '@/lib/formatCurrency'
import { normalizeIanaTimeZone } from '@/lib/timeZone'
import { ApiError, ErrorCode } from '@/api/errors'
import { memberList, memberSpendLimits, memberSpendLimitsUpdate } from '@/api/endpoints/workspace'

import './CompanyView.styles.css'

type MemberAction = 'activate' | 'suspend' | 'remove'

interface MemberActionSelection {
  action: MemberAction
  member: LegacyMember
}

const mono: React.CSSProperties = {
  fontVariantNumeric: 'tabular-nums',
  fontFamily: tokens.fontFamilyMonospace
}

function formatLimit(value: string | null): string {
  return value == null ? '∞' : (formatUsdExact(value) ?? value)
}

function formatAmount(value: string | null): string {
  return value == null ? '—' : (formatUsdExact(value) ?? value)
}

function formatLimitTimestamp(value: string | null, timeZone: string): string {
  if (!value) return '—'
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return '—'
  return new Intl.DateTimeFormat(undefined, {
    dateStyle: 'medium',
    timeStyle: 'short',
    timeZone
  }).format(date)
}

function MemberFixedPeriodLimits({
  workspaceId,
  memberId,
  canEdit,
  enabled,
  timeZone
}: {
  workspaceId: string
  memberId: string
  canEdit: boolean
  enabled: boolean
  timeZone: string
}) {
  const { copy } = useI18n()
  const [editorOpen, setEditorOpen] = useState(false)
  const [dayLimit, setDayLimit] = useState('')
  const [d7Limit, setD7Limit] = useState('')
  const [d30Limit, setD30Limit] = useState('')
  const [saving, setSaving] = useState(false)
  const [saveError, setSaveError] = useState<string | null>(null)
  const query = useQuery({
    queryKey: ['member/spend_limits', workspaceId, memberId],
    queryFn: () => memberSpendLimits({ workspace_id: workspaceId, member_id: memberId }),
    enabled: Boolean(workspaceId && memberId && enabled)
  })
  function openEditor() {
    const periods = new Map(query.data?.periods.map(period => [period.period_days, period]))
    setDayLimit(periods.get(1)?.limit_usd ?? '')
    setD7Limit(periods.get(7)?.limit_usd ?? '')
    setD30Limit(periods.get(30)?.limit_usd ?? '')
    setSaveError(null)
    setEditorOpen(true)
  }

  function parseLimit(value: string): string | null | 'invalid' {
    const normalized = value.trim()
    if (!normalized) return null
    return /^(?:0|[1-9]\d*)(?:\.\d+)?$/.test(normalized) ? normalized : 'invalid'
  }

  async function save() {
    const day = parseLimit(dayLimit)
    const d7 = parseLimit(d7Limit)
    const d30 = parseLimit(d30Limit)
    if (day === 'invalid' || d7 === 'invalid' || d30 === 'invalid') {
      setSaveError(
        copy(
          '请输入非负美元金额；留空表示无限。',
          'Enter a non-negative USD amount; leave blank for unlimited.'
        )
      )
      return
    }
    setSaving(true)
    setSaveError(null)
    try {
      await memberSpendLimitsUpdate({
        workspace_id: workspaceId,
        member_id: memberId,
        day_limit_usd: day,
        d7_limit_usd: d7,
        d30_limit_usd: d30
      })
      await query.refetch()
      setEditorOpen(false)
    } catch (cause) {
      setSaveError(cause instanceof Error ? cause.message : String(cause))
    } finally {
      setSaving(false)
    }
  }

  return (
    <>
      <div className="company-member-limit-cell">
        {!enabled ? <Text size={100}>—</Text> : null}
        {enabled && query.isLoading ? (
          <Text size={100}>{copy('正在读取额度…', 'Loading limits…')}</Text>
        ) : null}
        {enabled && (query.isError || !query.data) ? (
          <Text size={100}>{copy('额度暂不可用', 'Limits unavailable')}</Text>
        ) : null}
        {query.data?.periods.length ? (
          <div
            className="company-member-limit-summary"
            aria-label={copy('固定周期额度', 'Fixed-period limits')}>
            {query.data.periods.map(period => (
              <span key={period.period_days}>
                <strong>{period.period_days}d</strong> {formatLimit(period.limit_usd)}
              </span>
            ))}
          </div>
        ) : null}
        {canEdit && enabled ? (
          <Button
            appearance="subtle"
            size="small"
            icon={<Pencil className="h-3.5 w-3.5" />}
            onClick={openEditor}>
            {copy('编辑额度', 'Edit limits')}
          </Button>
        ) : null}
      </div>
      <Dialog
        open={editorOpen}
        onOpenChange={(_, data) => !data.open && !saving && setEditorOpen(false)}>
        <DialogSurface style={{ maxWidth: 480 }}>
          <DialogBody>
            <DialogTitle>{copy('固定周期消费额度', 'Fixed-period spending limits')}</DialogTitle>
            <DialogContent>
              <Text
                as="p"
                size={200}
                style={{ margin: '0 0 16px', color: tokens.colorNeutralForeground3 }}>
                {copy(
                  '周期从首次生效时间开始固定分段。留空为无限，0 禁止正费用请求。',
                  'Periods are fixed from the initial anchor. Blank is unlimited; 0 blocks positive-cost requests.'
                )}
              </Text>
              <div style={{ display: 'grid', gap: 12 }}>
                <Field label={copy('1 天额度（USD）', '1-day limit (USD)')}>
                  <Input
                    value={dayLimit}
                    onChange={(_, data) => setDayLimit(data.value)}
                    input={{ inputMode: 'decimal' }}
                  />
                </Field>
                <Field label={copy('7 天额度（USD）', '7-day limit (USD)')}>
                  <Input
                    value={d7Limit}
                    onChange={(_, data) => setD7Limit(data.value)}
                    input={{ inputMode: 'decimal' }}
                  />
                </Field>
                <Field label={copy('30 天额度（USD）', '30-day limit (USD)')}>
                  <Input
                    value={d30Limit}
                    onChange={(_, data) => setD30Limit(data.value)}
                    input={{ inputMode: 'decimal' }}
                  />
                </Field>
                {saveError ? (
                  <Text size={200} style={{ color: tokens.colorPaletteRedForeground1 }}>
                    {saveError}
                  </Text>
                ) : null}
              </div>
              {query.data?.limits_anchor ? (
                <Text
                  as="p"
                  size={200}
                  style={{ margin: '20px 0 10px', color: tokens.colorNeutralForeground3 }}>
                  {copy('额度生效时间：', 'Limit anchor: ')}
                  {formatLimitTimestamp(query.data.limits_anchor, timeZone)}
                </Text>
              ) : null}
              {query.data?.periods.length ? (
                <div className="company-member-limit-detail-grid">
                  {query.data.periods.map(period => (
                    <section className="company-member-limit-detail-card" key={period.period_days}>
                      <Text size={200} weight="semibold">
                        {copy(`${period.period_days} 天`, `${period.period_days} days`)}
                      </Text>
                      <Text size={100} style={{ color: tokens.colorNeutralForeground3 }}>
                        {copy('上限', 'Limit')} {formatLimit(period.limit_usd)}
                      </Text>
                      <Text size={100} style={{ color: tokens.colorNeutralForeground3 }}>
                        {copy('已用', 'Used')} {formatAmount(period.spent_usd)} ·{' '}
                        {copy('预留', 'Reserved')} {formatAmount(period.reserved_usd)}
                      </Text>
                      <Text size={100} style={{ color: tokens.colorNeutralForeground3 }}>
                        {copy('剩余', 'Remaining')} {formatLimit(period.remaining_usd)}
                      </Text>
                      <Text size={100} style={{ color: tokens.colorNeutralForeground3 }}>
                        {copy('下次重置', 'Resets')}{' '}
                        {formatLimitTimestamp(period.resets_at, timeZone)}
                      </Text>
                    </section>
                  ))}
                </div>
              ) : null}
            </DialogContent>
            <DialogActions>
              <Button appearance="secondary" disabled={saving} onClick={() => setEditorOpen(false)}>
                {copy('取消', 'Cancel')}
              </Button>
              <Button appearance="primary" disabled={saving} onClick={() => void save()}>
                {saving ? copy('保存中…', 'Saving…') : copy('保存额度', 'Save limits')}
              </Button>
            </DialogActions>
          </DialogBody>
        </DialogSurface>
      </Dialog>
    </>
  )
}

function MemberActionDialog({
  selection,
  onClose,
  onConfirm
}: {
  selection: MemberActionSelection | null
  onClose: () => void
  onConfirm: (selection: MemberActionSelection) => Promise<void>
}) {
  const { copy } = useI18n()
  const [submitting, setSubmitting] = useState(false)
  const [error, setError] = useState<string | null>(null)

  if (!selection) return null
  const selectedAction = selection
  const { action, member } = selectedAction
  const removingInvite = action === 'remove' && member.status === 'invited'
  const title =
    action === 'suspend'
      ? copy('停用成员', 'Suspend member')
      : action === 'activate'
        ? copy('启用成员', 'Activate member')
        : removingInvite
          ? copy('移除邀请', 'Remove invitation')
          : copy('移除成员', 'Remove member')
  const description =
    action === 'suspend'
      ? copy(
          `停用 ${member.email} 后，其 Workspace 访问权限和所有启用中的 API Key 会立即失效；重新启用成员不会自动恢复这些 Key。`,
          `Suspend ${member.email}? Workspace access and all active API keys will stop immediately. Reactivating the member will not restore those keys.`
        )
      : action === 'activate'
        ? copy(
            `重新启用 ${member.email} 的 Workspace 访问权限？此前停用的 API Key 仍需单独启用。`,
            `Reactivate workspace access for ${member.email}? Previously disabled API keys must still be enabled separately.`
          )
        : removingInvite
          ? copy(
              `移除 ${member.email} 的待处理邀请？需要重新邀请后才能加入 Workspace。`,
              `Remove the pending invitation for ${member.email}? They must be invited again to join the workspace.`
            )
          : copy(
              `移除 ${member.email} 后，其 Workspace 访问权限和所有启用中的 API Key 会立即失效；需要重新邀请后才能再次加入。`,
              `Remove ${member.email}? Workspace access and all active API keys will stop immediately. They must be invited again to rejoin.`
            )

  function close() {
    if (submitting) return
    setError(null)
    onClose()
  }

  async function confirm() {
    setSubmitting(true)
    setError(null)
    try {
      await onConfirm(selectedAction)
      onClose()
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : String(cause))
    } finally {
      setSubmitting(false)
    }
  }

  const destructive = action !== 'activate'

  return (
    <Dialog
      open
      onOpenChange={(_, data) => {
        if (!data.open) close()
      }}>
      <DialogSurface style={{ maxWidth: 480 }}>
        <DialogBody>
          <DialogTitle
            style={destructive ? { color: tokens.colorPaletteRedForeground1 } : undefined}>
            {title}
          </DialogTitle>
          <DialogContent>
            <Text as="p" size={300} style={{ margin: 0 }}>
              {description}
            </Text>
            {error ? (
              <Text
                as="p"
                size={200}
                style={{ margin: '12px 0 0', color: tokens.colorPaletteRedForeground1 }}>
                {copy(`操作失败：${error}`, `Action failed: ${error}`)}
              </Text>
            ) : null}
          </DialogContent>
          <DialogActions>
            <Button appearance="secondary" disabled={submitting} onClick={close}>
              {copy('取消', 'Cancel')}
            </Button>
            <Button
              appearance="primary"
              disabled={submitting}
              icon={
                action === 'remove' ? <Trash2 className="h-4 w-4" /> : <Power className="h-4 w-4" />
              }
              style={
                destructive
                  ? {
                      backgroundColor: tokens.colorPaletteRedBackground3,
                      color: tokens.colorNeutralForegroundOnBrand
                    }
                  : undefined
              }
              onClick={() => void confirm()}>
              {submitting
                ? copy('处理中…', 'Working…')
                : action === 'suspend'
                  ? copy('确认停用', 'Suspend')
                  : action === 'activate'
                    ? copy('确认启用', 'Activate')
                    : removingInvite
                      ? copy('确认移除邀请', 'Remove invitation')
                      : copy('确认移除成员', 'Remove member')}
            </Button>
          </DialogActions>
        </DialogBody>
      </DialogSurface>
    </Dialog>
  )
}

function InfoRow({ label, value }: { label: string; value: React.ReactNode }) {
  return (
    <div
      style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 12 }}>
      <Text size={300} style={{ color: tokens.colorNeutralForeground3 }}>
        {label}
      </Text>
      <span style={{ textAlign: 'right' }}>{value}</span>
    </div>
  )
}

function formatInviteDate(value?: string) {
  if (!value) return null
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return null
  return date.toLocaleDateString(undefined, { year: 'numeric', month: 'short', day: 'numeric' })
}

function MemberInviteState({ member }: { member: LegacyMember }) {
  const { copy } = useI18n()
  const lastSent = formatInviteDate(member.inviteLastSentAt)
  const expires = formatInviteDate(member.inviteExpiresAt)

  if (member.inviteStatus === 'accepted') {
    const joined = formatInviteDate(member.joinedAt)
    return (
      <div className="company-member-status">
        <Badge appearance="tint" color="success">
          {copy('已接受', 'Accepted')}
        </Badge>
        {joined ? <Text size={100}>{copy(`${joined} 加入`, `Joined ${joined}`)}</Text> : null}
      </div>
    )
  }
  if (member.inviteStatus === 'expired') {
    return (
      <div className="company-member-status">
        <Badge appearance="tint" color="danger">
          {copy('已过期', 'Expired')}
        </Badge>
        {expires ? <Text size={100}>{copy(`${expires} 到期`, `Expired ${expires}`)}</Text> : null}
      </div>
    )
  }
  if (member.inviteStatus === 'revoked') {
    return (
      <div className="company-member-status">
        <Badge appearance="tint">{copy('已撤销', 'Revoked')}</Badge>
      </div>
    )
  }
  if (member.inviteStatus === 'rejected') {
    return (
      <div className="company-member-status">
        <Badge appearance="tint">{copy('已拒绝', 'Declined')}</Badge>
      </div>
    )
  }
  if (member.inviteStatus === 'suspended') {
    return (
      <div className="company-member-status">
        <Badge appearance="tint">{copy('已停用', 'Suspended')}</Badge>
      </div>
    )
  }
  return (
    <div className="company-member-status">
      <Badge appearance="tint" color="warning">
        {copy('待接受', 'Pending')}
      </Badge>
      {lastSent ? (
        <Text size={100}>
          {member.inviteResendCount > 0
            ? copy(`${lastSent} 重发`, `Resent ${lastSent}`)
            : copy(`${lastSent} 发送`, `Sent ${lastSent}`)}
        </Text>
      ) : null}
    </div>
  )
}

interface InviteForm {
  email: string
  name: string
  role: 'manager' | 'member'
}

function InviteDialog({
  open,
  onClose,
  onSubmit
}: {
  open: boolean
  onClose: () => void
  onSubmit: (form: InviteForm) => void | Promise<void>
}) {
  const { copy } = useI18n()
  const [form, setForm] = useState<InviteForm>({ email: '', name: '', role: 'member' })
  const [error, setError] = useState<string | null>(null)

  function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!form.email.trim()) {
      setError(copy('请填写邮箱', 'Email is required'))
      return
    }
    if (!/^[^@\s]+@[^@\s]+\.[^@\s]+$/.test(form.email.trim())) {
      setError(copy('邮箱格式不正确', 'Invalid email format'))
      return
    }
    setError(null)
    onSubmit(form)
    setForm({ email: '', name: '', role: 'member' })
  }

  const roleLabel = (role: Member['role']) => (role === 'manager' ? 'MANAGER' : 'MEMBER')

  return (
    <Dialog
      open={open}
      onOpenChange={(_event, data) => {
        if (!data.open) onClose()
      }}>
      <DialogSurface className="company-invite-dialog">
        <form className="company-invite-form" onSubmit={handleSubmit}>
          <DialogBody className="company-invite-body">
            <DialogTitle
              action={
                <Button
                  appearance="subtle"
                  aria-label={copy('关闭邀请弹窗', 'Close invite dialog')}
                  className="company-invite-close"
                  icon={<X className="h-4 w-4" />}
                  size="small"
                  type="button"
                  onClick={onClose}
                />
              }>
              {copy('邀请成员', 'Invite member')}
            </DialogTitle>
            <DialogContent className="company-invite-content">
              <Text as="p" size={200} className="company-invite-description">
                {copy(
                  '被邀请人将通过邮件激活账号，加入当前 Workspace。',
                  'The invitee receives an activation email and joins this workspace.'
                )}
              </Text>
              <div className="company-invite-fields">
                <Field label={copy('邮箱', 'Email')} required>
                  <Input
                    autoComplete="off"
                    autoFocus
                    placeholder="member@apigo.ai"
                    type="email"
                    value={form.email}
                    onChange={(_event, data) => setForm(prev => ({ ...prev, email: data.value }))}
                  />
                </Field>
                <Field label={copy('显示名（可选）', 'Display name (optional)')}>
                  <Input
                    placeholder={copy('成员姓名', 'Member name')}
                    type="text"
                    value={form.name}
                    onChange={(_event, data) => setForm(prev => ({ ...prev, name: data.value }))}
                  />
                </Field>
                <Field label={copy('角色', 'Role')}>
                  <Dropdown
                    value={roleLabel(form.role)}
                    selectedOptions={[form.role]}
                    onOptionSelect={(_event, data) =>
                      setForm(prev => ({
                        ...prev,
                        role: (data.optionValue as 'manager' | 'member') ?? 'member'
                      }))
                    }>
                    <Option value="member">{copy('成员', 'Member')}</Option>
                    <Option value="manager">MANAGER</Option>
                  </Dropdown>
                </Field>
              </div>
              {error ? (
                <Text role="alert" size={200} style={{ color: tokens.colorPaletteRedForeground1 }}>
                  {error}
                </Text>
              ) : null}
            </DialogContent>
            <DialogActions className="company-invite-actions">
              <Button
                appearance="secondary"
                className={`${apigoCompactButtonLayoutClass} company-invite-cancel`}
                type="button"
                onClick={onClose}>
                {copy('取消', 'Cancel')}
              </Button>
              <Button
                appearance="primary"
                className={`${apigoCompactButtonLayoutClass} company-invite-submit`}
                type="submit"
                icon={<Mail className="h-4 w-4" />}>
                {copy('发送邀请', 'Send invite')}
              </Button>
            </DialogActions>
          </DialogBody>
        </form>
      </DialogSurface>
    </Dialog>
  )
}

export default function CompanyView() {
  const { copy } = useI18n()
  const location = useLocation()
  const {
    workspace,
    currentUserRole,
    isCurrentUserAdmin,
    addMember,
    resendInvite,
    updateMemberRole,
    setMemberStatus,
    removeMember,
    refreshWorkspace
  } = useWorkspace()
  const { refetch } = useNewWorkspace()

  const [companyName, setCompanyName] = useState(workspace.label)
  const [companyTimeZone, setCompanyTimeZone] = useState(normalizeIanaTimeZone(workspace.timeZone))
  const [timeZoneSelectionValid, setTimeZoneSelectionValid] = useState(true)
  const [saving, setSaving] = useState(false)
  const activeWorkspaceIdRef = useRef(workspace.id)
  const saveOperationRef = useRef(0)
  const [inviteOpen, setInviteOpen] = useState(false)
  const [toast, setToast] = useState<{
    message: string
    visible: boolean
    tone?: 'success' | 'info' | 'danger'
    duration?: number
  }>({ message: '', visible: false })
  const [resendingMemberId, setResendingMemberId] = useState<string | null>(null)
  const [updatingMemberId, setUpdatingMemberId] = useState<string | null>(null)
  const [memberAction, setMemberAction] = useState<MemberActionSelection | null>(null)
  const [memberQuery, setMemberQuery] = useState('')
  const [memberPageState, setMemberPageState] = useState({ workspaceId: workspace.id, page: 1 })
  const [memberPageSize, setMemberPageSize] = useState(20)
  const memberPage = memberPageState.workspaceId === workspace.id ? memberPageState.page : 1
  const setMemberPage = (page: number) => setMemberPageState({ workspaceId: workspace.id, page })

  const members = useMemo(() => workspace.members ?? [], [workspace.members])
  const memberCount = members.length
  const adminCount = useMemo(
    () =>
      members.filter(m => m.role === 'owner' || m.role === 'admin' || m.role === 'manager').length,
    [members]
  )
  const pendingInviteCount = useMemo(
    () => members.filter(m => m.inviteStatus === 'pending' || m.inviteStatus === 'expired').length,
    [members]
  )
  const canManageMembers = currentUserRole === 'admin' || currentUserRole === 'manager'
  const canAllocateLimits = currentUserRole === 'admin' || currentUserRole === 'owner'
  const activeMemberCount = useMemo(
    () => members.filter(member => member.status === 'active').length,
    [members]
  )
  const membersQuery = useQuery({
    queryKey: ['member/list', workspace.id, memberQuery.trim(), memberPage, memberPageSize],
    queryFn: () =>
      memberList({
        workspace_id: workspace.id,
        q: memberQuery.trim() || undefined,
        page: memberPage,
        page_size: memberPageSize
      }),
    enabled: canManageMembers && workspace.type === 'enterprise' && Boolean(workspace.id)
  })
  const pagedMembers = useMemo(
    () => (membersQuery.data?.items ?? []).map(toLegacyMember),
    [membersQuery.data?.items]
  )
  const filteredMemberTotal = membersQuery.data?.total ?? 0

  useEffect(() => {
    activeWorkspaceIdRef.current = workspace.id
    saveOperationRef.current += 1
    setSaving(false)
    setTimeZoneSelectionValid(true)
  }, [workspace.id])

  useEffect(() => {
    setCompanyName(workspace.label)
  }, [workspace.id, workspace.label])

  useEffect(() => {
    setCompanyTimeZone(normalizeIanaTimeZone(workspace.timeZone))
    setTimeZoneSelectionValid(true)
  }, [workspace.id, workspace.timeZone])

  useEffect(() => {
    if (!canManageMembers || location.hash !== '#company-members') return
    const frame = window.requestAnimationFrame(() => {
      document.getElementById('company-members')?.scrollIntoView({ block: 'start' })
    })
    return () => window.cancelAnimationFrame(frame)
  }, [canManageMembers, location.hash])

  if (workspace.type !== 'enterprise') {
    return (
      <>
        <ConsolePageHeader title={copy('企业信息', 'Company')} />
        <ConsoleSection>
          <ConsolePanel>
            <Text size={300}>
              {copy(
                '当前为个人空间，切换到企业 Workspace 后可管理企业信息。',
                'This is a personal workspace. Switch to an enterprise workspace to manage company info.'
              )}
            </Text>
          </ConsolePanel>
        </ConsoleSection>
      </>
    )
  }

  async function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!companyName.trim()) {
      setToast({ message: copy('请填写企业名称', 'Company name is required'), visible: true })
      return
    }
    if (!timeZoneSelectionValid) {
      setToast({
        message: copy('请从下拉列表中选择时区', 'Select a time zone from the list'),
        visible: true
      })
      return
    }
    setSaving(true)
    const submittedWorkspaceId = workspace.id
    const operationId = ++saveOperationRef.current
    const isCurrentOperation = () =>
      activeWorkspaceIdRef.current === submittedWorkspaceId &&
      saveOperationRef.current === operationId
    try {
      const changed =
        companyName.trim() !== workspace.label ||
        companyTimeZone !== normalizeIanaTimeZone(workspace.timeZone)
      if (changed) {
        const { workspaceUpdate } = await import('@/api/endpoints/workspace')
        await workspaceUpdate({
          workspace_id: workspace.id,
          label: companyName.trim(),
          timezone: companyTimeZone
        })
      }
      if (changed) await refetch()
      if (!isCurrentOperation()) return
      setToast({ message: copy('企业信息已保存', 'Company info saved'), visible: true })
    } catch (e) {
      if (!isCurrentOperation()) return
      const msg = e instanceof Error ? e.message : String(e)
      setToast({ message: copy(`保存失败：${msg}`, `Save failed: ${msg}`), visible: true })
    } finally {
      if (isCurrentOperation()) setSaving(false)
    }
  }

  async function handleCopyRoster() {
    const roster = members
      .map(
        member =>
          `${member.name} <${member.email}> · ${member.role} · ${formatUsd(member.monthSpendUsd)} · ${member.status}`
      )
      .join('\n')
    const result = await copyTextToClipboard(
      [
        `Members · ${workspace.label}`,
        `${members.length} members · ${activeMemberCount} active`,
        '',
        roster || '—'
      ].join('\n')
    )
    setToast({
      message: result.ok
        ? copy('成员名单已复制到剪贴板', 'Member roster copied to clipboard')
        : copy('复制失败，请手动选中复制', 'Copy failed; select text manually'),
      visible: true,
      tone: result.ok ? 'success' : 'danger'
    })
  }

  async function handleResendInvite(member: { id: string; email: string }) {
    setResendingMemberId(member.id)
    try {
      await resendInvite(member.id)
      setToast({
        message: copy(
          `邀请邮件正在发送至 ${member.email}`,
          `The invitation email is being sent to ${member.email}`
        ),
        visible: true,
        tone: 'success'
      })
    } catch (error) {
      refreshWorkspace()
      const apiError = error instanceof ApiError ? error : null
      const nextAvailable = apiError?.details.next_available_at
      const retryAt = typeof nextAvailable === 'string' ? formatInviteDate(nextAvailable) : null
      const isMailFailure =
        apiError?.code === ErrorCode.UPSTREAM_ERROR &&
        (apiError.details.reason === 'mail_delivery_failed' ||
          apiError.details.reason === 'mail_not_configured')
      const message = isMailFailure
        ? copy(
            `邮件仍未发送至 ${member.email}。请联系管理员检查邮件服务配置。`,
            `No email was sent to ${member.email}. Ask an administrator to check the email service configuration.`
          )
        : apiError?.code === ErrorCode.RATE_LIMITED
          ? copy(
              retryAt
                ? `重发次数已达上限，请在 ${retryAt} 后重试。`
                : '重发次数已达上限，请稍后再试。',
              retryAt
                ? `Resend limit reached. Try again after ${retryAt}.`
                : 'Resend limit reached. Try again later.'
            )
          : copy(
              `重发失败：${error instanceof Error ? error.message : '请刷新成员状态后重试'}`,
              `Resend failed: ${error instanceof Error ? error.message : 'refresh the member status and try again'}`
            )
      setToast({
        message,
        visible: true,
        tone: 'danger',
        duration: 8000
      })
    } finally {
      setResendingMemberId(null)
    }
  }

  async function handleRoleChange(member: LegacyMember, role: 'admin' | 'manager' | 'member') {
    if (member.roleLocked || member.isWorkspaceCreator || member.role === role) return
    setUpdatingMemberId(member.id)
    try {
      await updateMemberRole(member.id, role)
      await membersQuery.refetch()
      setToast({
        message: copy(
          `已将 ${member.email} 调整为 ${role.toUpperCase()}`,
          `${member.email} is now ${role.toUpperCase()}`
        ),
        visible: true,
        tone: 'success'
      })
    } catch (error) {
      setToast({
        message: copy(
          `角色更新失败：${error instanceof Error ? error.message : '请稍后重试'}`,
          `Role update failed: ${error instanceof Error ? error.message : 'try again later'}`
        ),
        visible: true,
        tone: 'danger'
      })
    } finally {
      setUpdatingMemberId(null)
    }
  }

  async function handleMemberAction(selection: MemberActionSelection) {
    const { action, member } = selection
    if (action === 'remove') {
      const result = await removeMember(member.id)
      await membersQuery.refetch()
      setToast({
        message:
          member.status === 'invited'
            ? copy(`已移除 ${member.email} 的邀请。`, `Invitation for ${member.email} removed.`)
            : copy(
                `已移除 ${member.email}，并停用 ${result.revokedKeyCount} 把 API Key。`,
                `${member.email} removed; ${result.revokedKeyCount} API key(s) disabled.`
              ),
        visible: true,
        tone: 'success'
      })
      return
    }

    const status = action === 'activate' ? 'active' : 'suspended'
    await setMemberStatus(member.id, status)
    await membersQuery.refetch()
    setToast({
      message:
        status === 'active'
          ? copy(
              `已重新启用 ${member.email}；此前停用的 API Key 不会自动恢复。`,
              `${member.email} reactivated; previously disabled API keys remain disabled.`
            )
          : copy(
              `已停用 ${member.email} 及其启用中的 API Key。`,
              `${member.email} and their active API keys were suspended.`
            ),
      visible: true,
      tone: 'success'
    })
  }

  return (
    <>
      <ConsolePageHeader
        actions={
          canManageMembers ? (
            <Button
              appearance="primary"
              icon={<UserPlus className="h-4 w-4" />}
              onClick={() => setInviteOpen(true)}>
              {copy('邀请成员', 'Invite member')}
            </Button>
          ) : undefined
        }
        title={copy('企业信息', 'Company')}
      />
      <ConsoleSection>
        <div className="workspace-canvas">
          <div
            className="company-overview-grid"
            style={{
              display: 'grid',
              alignItems: 'stretch',
              gap: 24,
              gridTemplateColumns: 'minmax(0, 1.4fr) minmax(0, 1fr)'
            }}>
            <form
              className="company-profile-form"
              style={{ display: 'flex', minWidth: 0 }}
              onSubmit={handleSubmit}>
              <ConsolePanel
                className="company-profile-card"
                style={{ display: 'flex', flex: '1 1 auto', flexDirection: 'column' }}>
                <span style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
                  <Building2 className="h-4 w-4" style={{ color: tokens.colorBrandForeground1 }} />
                  <Text size={300} weight="semibold">
                    {copy('企业基本信息', 'Company profile')}
                  </Text>
                </span>
                <div style={{ display: 'flex', flexDirection: 'column', gap: 16, marginTop: 12 }}>
                  <Field
                    label={copy('企业名称', 'Company name')}
                    hint={copy(
                      '作为企业 Workspace 的显示名称。',
                      'Shown as the enterprise workspace name.'
                    )}>
                    <Input
                      value={companyName}
                      disabled={!isCurrentUserAdmin}
                      onChange={(_, d) => setCompanyName(d.value)}
                    />
                  </Field>
                  <div
                    style={{
                      borderTop: `1px solid ${tokens.colorNeutralStroke2}`,
                      paddingTop: 16
                    }}>
                    <span
                      style={{
                        display: 'flex',
                        alignItems: 'center',
                        gap: 8,
                        marginBottom: 12
                      }}>
                      <Globe2
                        className="h-4 w-4"
                        aria-hidden
                        style={{ color: tokens.colorBrandForeground1 }}
                      />
                      <Text size={200} weight="semibold">
                        {copy('财务周期时区', 'Financial cycle time zone')}
                      </Text>
                    </span>
                    <WorkspaceTimeZoneSelect
                      value={companyTimeZone}
                      disabled={!isCurrentUserAdmin}
                      onChange={setCompanyTimeZone}
                      onSelectionValidityChange={setTimeZoneSelectionValid}
                      hint={copy(
                        '账单和消费记录按所选时区显示和导出；固定 1、7、30 天额度不受时区变更影响。',
                        'Billing and usage records use this time zone for display and export. Fixed 1-, 7-, and 30-day limits are unaffected by time-zone changes.'
                      )}
                    />
                  </div>
                </div>
                <div
                  className="company-profile-actions"
                  style={{
                    display: 'flex',
                    justifyContent: isCurrentUserAdmin ? 'flex-end' : 'flex-start',
                    marginTop: 'auto',
                    paddingTop: 24
                  }}>
                  {isCurrentUserAdmin ? (
                    <Button
                      appearance="primary"
                      type="submit"
                      disabled={
                        saving ||
                        !timeZoneSelectionValid ||
                        (companyName.trim() === workspace.label &&
                          companyTimeZone === normalizeIanaTimeZone(workspace.timeZone))
                      }
                      icon={<Save className="h-4 w-4" />}>
                      {copy('保存', 'Save')}
                    </Button>
                  ) : (
                    <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
                      {copy('仅企业管理员可编辑。', 'Only enterprise admins can edit.')}
                    </Text>
                  )}
                </div>
              </ConsolePanel>
            </form>

            <ConsolePanel
              className="company-overview-card"
              style={{ display: 'flex', flexDirection: 'column' }}>
              <span style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
                <ChartNoAxesColumnIncreasing
                  className="h-4 w-4"
                  style={{ color: tokens.colorBrandForeground1 }}
                />
                <Text size={300} weight="semibold">
                  {copy('概况', 'Overview')}
                </Text>
              </span>
              <div style={{ display: 'flex', flexDirection: 'column', gap: 12, marginTop: 16 }}>
                <InfoRow
                  label={copy('类型', 'Type')}
                  value={
                    <Badge appearance="tint" color="brand">
                      {copy('企业空间', 'Enterprise')}
                    </Badge>
                  }
                />
                <InfoRow
                  label={copy('成员数', 'Members')}
                  value={<Text weight="semibold">{memberCount}</Text>}
                />
                <InfoRow
                  label={copy('管理角色数', 'Management roles')}
                  value={<Text weight="semibold">{adminCount}</Text>}
                />
                <InfoRow
                  label={copy('已加入', 'Active')}
                  value={<Text weight="semibold">{activeMemberCount}</Text>}
                />
                <InfoRow
                  label={copy('待处理邀请', 'Invites requiring action')}
                  value={<Text weight="semibold">{pendingInviteCount}</Text>}
                />
              </div>
            </ConsolePanel>
          </div>

          {canManageMembers ? (
            <ConsolePanel
              id="company-members"
              style={{
                display: 'flex',
                flexDirection: 'column',
                gap: 0,
                scrollMarginTop: 112
              }}>
              <div
                className="company-member-toolbar"
                style={{
                  padding: '16px 20px',
                  borderBottom: `1px solid ${tokens.colorNeutralStroke2}`
                }}>
                <Text size={300} weight="semibold">
                  {copy('成员名单', 'Member roster')}
                </Text>
                <div className="company-member-toolbar-actions">
                  <Input
                    className="company-member-toolbar-search"
                    contentBefore={<Search className="h-4 w-4" />}
                    placeholder={copy('搜索姓名 / 邮箱 / 角色', 'Search name / email / role')}
                    type="search"
                    value={memberQuery}
                    onChange={(_event, data) => {
                      setMemberPage(1)
                      setMemberQuery(data.value)
                    }}
                  />
                  <Button
                    appearance="secondary"
                    size="small"
                    icon={<ClipboardCopy className="h-4 w-4" />}
                    onClick={() => void handleCopyRoster()}>
                    {copy('复制名单', 'Copy roster')}
                  </Button>
                  <Button
                    appearance="primary"
                    size="small"
                    icon={<UserPlus className="h-4 w-4" />}
                    onClick={() => setInviteOpen(true)}>
                    {copy('邀请成员', 'Invite member')}
                  </Button>
                </div>
              </div>
              <div style={{ display: 'flex', flexDirection: 'column' }}>
                {membersQuery.isLoading && membersQuery.data == null ? (
                  <div style={{ padding: 16 }}>
                    <ConsoleTableSkeleton
                      columns={4}
                      label={copy('正在加载成员名单', 'Loading member roster')}
                      rows={6}
                    />
                  </div>
                ) : membersQuery.isError && membersQuery.data == null ? (
                  <div style={{ padding: '40px 20px', textAlign: 'center' }}>
                    <Text style={{ color: tokens.colorPaletteRedForeground1 }}>
                      {copy('成员名单加载失败。', 'Could not load the member roster.')}
                    </Text>
                    <Button
                      appearance="secondary"
                      size="small"
                      onClick={() => void membersQuery.refetch()}>
                      {copy('重试', 'Retry')}
                    </Button>
                  </div>
                ) : (
                  pagedMembers.map(member => (
                    <div
                      key={member.id}
                      className="company-member-row"
                      style={{
                        display: 'grid',
                        gap: 12,
                        gridTemplateColumns:
                          'minmax(220px, 1.35fr) minmax(130px, .7fr) minmax(100px, .5fr) minmax(210px, 1fr) minmax(120px, .65fr)',
                        alignItems: 'center',
                        padding: '14px 20px',
                        borderTop: `1px solid ${tokens.colorNeutralStroke2}`
                      }}>
                      <div style={{ display: 'flex', alignItems: 'center', gap: 12 }}>
                        <span
                          style={{
                            display: 'inline-flex',
                            height: 36,
                            width: 36,
                            alignItems: 'center',
                            justifyContent: 'center',
                            borderRadius: tokens.borderRadiusMedium,
                            background: tokens.colorBrandBackground2,
                            color: tokens.colorBrandForeground1,
                            fontWeight: 700,
                            fontSize: 13
                          }}>
                          {member.name.slice(0, 1)}
                        </span>
                        <div className="company-member-identity">
                          <Text as="p" size={300} weight="semibold" style={{ margin: 0 }}>
                            {member.name}
                          </Text>
                          <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
                            {member.email}
                          </Text>
                        </div>
                      </div>
                      <div className="company-member-role">
                        {member.roleLocked || member.isWorkspaceCreator ? (
                          <div
                            style={{
                              display: 'flex',
                              flexDirection: 'column',
                              alignItems: 'flex-start',
                              gap: 5
                            }}>
                            <MemberRoleBadge role={member.role} />
                            <Text
                              size={100}
                              style={{
                                display: 'inline-flex',
                                alignItems: 'center',
                                gap: 4,
                                color: tokens.colorNeutralForeground3
                              }}>
                              <LockKeyhole className="h-3 w-3" aria-hidden />
                              {copy(
                                'Workspace 创建者 · 角色不可修改',
                                'Workspace creator · role locked'
                              )}
                            </Text>
                          </div>
                        ) : currentUserRole !== 'admin' && member.role === 'admin' ? (
                          <div
                            style={{
                              display: 'flex',
                              flexDirection: 'column',
                              alignItems: 'flex-start',
                              gap: 5
                            }}>
                            <MemberRoleBadge role={member.role} />
                            <Text size={100} style={{ color: tokens.colorNeutralForeground3 }}>
                              {copy('仅 ADMIN 可修改', 'Only ADMIN can change this role')}
                            </Text>
                          </div>
                        ) : (
                          <Dropdown
                            aria-label={copy(
                              `修改 ${member.email} 的角色`,
                              `Change role for ${member.email}`
                            )}
                            disabled={updatingMemberId != null || member.status !== 'active'}
                            selectedOptions={[member.role]}
                            style={{ minWidth: 0, width: '100%' }}
                            value={member.role.toUpperCase()}
                            onOptionSelect={(_event, data) => {
                              const role = data.optionValue as
                                'admin' | 'manager' | 'member' | undefined
                              if (role) void handleRoleChange(member, role)
                            }}>
                            {currentUserRole === 'admin' ? (
                              <Option value="admin">ADMIN</Option>
                            ) : null}
                            <Option value="manager">MANAGER</Option>
                            <Option value="member">MEMBER</Option>
                          </Dropdown>
                        )}
                      </div>
                      <div style={{ display: 'flex', flexDirection: 'column', gap: 2 }}>
                        <Text size={100} style={{ color: tokens.colorNeutralForeground3 }}>
                          {copy('本月消费', 'Month spend')}
                        </Text>
                        <Text size={200} style={mono}>
                          {formatUsd(member.monthSpendUsd)}
                        </Text>
                      </div>
                      <div style={{ minWidth: 0 }}>
                        <MemberFixedPeriodLimits
                          workspaceId={workspace.id}
                          memberId={member.id}
                          canEdit={canAllocateLimits}
                          enabled={member.status === 'active'}
                          timeZone={workspace.timeZone}
                        />
                      </div>
                      <div className="company-member-invite-actions">
                        <MemberInviteState member={member} />
                        {member.inviteStatus === 'pending' ||
                        member.inviteStatus === 'expired' ||
                        member.inviteStatus === 'rejected' ? (
                          <Button
                            appearance="subtle"
                            size="small"
                            icon={<RotateCw className="h-4 w-4" />}
                            disabled={resendingMemberId != null}
                            onClick={() => void handleResendInvite(member)}>
                            {resendingMemberId === member.id
                              ? copy('发送中…', 'Sending…')
                              : copy('重发邀请', 'Resend')}
                          </Button>
                        ) : null}
                        {!member.roleLocked &&
                        !member.isWorkspaceCreator &&
                        (currentUserRole === 'admin' || member.role !== 'admin') ? (
                          <Menu positioning={{ align: 'end', position: 'below' }}>
                            <MenuTrigger disableButtonEnhancement>
                              <Button
                                appearance="subtle"
                                aria-label={copy(
                                  `${member.email} 的更多操作`,
                                  `More actions for ${member.email}`
                                )}
                                icon={<MoreHorizontal className="h-4 w-4" />}
                                size="small"
                              />
                            </MenuTrigger>
                            <MenuPopover>
                              <MenuList>
                                {member.status === 'active' ? (
                                  <MenuItem
                                    icon={<Power className="h-4 w-4" />}
                                    onClick={() => setMemberAction({ action: 'suspend', member })}>
                                    {copy('停用成员', 'Suspend member')}
                                  </MenuItem>
                                ) : member.status === 'suspended' ? (
                                  <MenuItem
                                    icon={<Power className="h-4 w-4" />}
                                    onClick={() => setMemberAction({ action: 'activate', member })}>
                                    {copy('启用成员', 'Activate member')}
                                  </MenuItem>
                                ) : null}
                                {member.status === 'invited' ? null : <MenuDivider />}
                                <MenuItem
                                  icon={<Trash2 className="h-4 w-4" />}
                                  style={{ color: tokens.colorPaletteRedForeground1 }}
                                  onClick={() => setMemberAction({ action: 'remove', member })}>
                                  {member.status === 'invited'
                                    ? copy('移除邀请', 'Remove invitation')
                                    : copy('移除成员', 'Remove member')}
                                </MenuItem>
                              </MenuList>
                            </MenuPopover>
                          </Menu>
                        ) : null}
                      </div>
                    </div>
                  ))
                )}
                {!membersQuery.isLoading && !membersQuery.isError && filteredMemberTotal === 0 ? (
                  <div
                    style={{
                      padding: '40px 20px',
                      textAlign: 'center',
                      borderTop: `1px solid ${tokens.colorNeutralStroke2}`
                    }}>
                    <Text size={300} style={{ color: tokens.colorNeutralForeground3 }}>
                      {members.length === 0
                        ? copy(
                            '还没有成员，点击「邀请成员」开始。',
                            'No members yet — use Invite member to start.'
                          )
                        : copy(
                            '没有匹配的成员，请更换关键词。',
                            'No matching members — try a different keyword.'
                          )}
                    </Text>
                  </div>
                ) : null}
              </div>
              <TablePager
                page={memberPage}
                pageSize={memberPageSize}
                total={filteredMemberTotal}
                unitLabel={{ zh: '位成员', en: 'members' }}
                onPage={setMemberPage}
                onPageSize={setMemberPageSize}
                onRefresh={() => void membersQuery.refetch()}
                isRefreshing={membersQuery.isFetching}
              />
            </ConsolePanel>
          ) : null}
        </div>
      </ConsoleSection>

      <InviteDialog
        open={inviteOpen}
        onClose={() => setInviteOpen(false)}
        onSubmit={async form => {
          const next = await addMember({ email: form.email, name: form.name, role: form.role })
          await membersQuery.refetch()
          setInviteOpen(false)
          if (next) {
            setToast({
              message: next.emailSent
                ? copy(
                    `邀请邮件正在发送至 ${form.email}；成员接受后将自动生成不可删除的 default API Key。`,
                    `The invitation email is being sent to ${form.email}; an undeletable default API key will be created after acceptance.`
                  )
                : copy(
                    `邀请已创建，但邮件发送请求未能提交。请稍后重发给 ${form.email}。`,
                    `The invitation was created, but its email request could not be submitted. Retry it later for ${form.email}.`
                  ),
              visible: true,
              tone: next.emailSent ? 'success' : 'danger',
              duration: next.emailSent ? 2200 : 8000
            })
          }
        }}
      />
      <MemberActionDialog
        selection={memberAction}
        onClose={() => setMemberAction(null)}
        onConfirm={handleMemberAction}
      />
      <Toast
        message={toast.message}
        visible={toast.visible}
        tone={toast.tone}
        duration={toast.duration}
        onDismiss={() => setToast({ ...toast, visible: false })}
      />
    </>
  )
}
