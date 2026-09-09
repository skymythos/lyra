import { Badge, MessageBar, MessageBarBody, Spinner, Text } from '@/components/ui/display'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogActions,
  DialogBody,
  DialogContent,
  DialogSurface,
  DialogTitle
} from '@/components/ui/dialog'
import { tokens } from '@/components/ui/tokens'
import { useInfiniteQuery, useQuery, useQueryClient } from '@tanstack/react-query'
import { Building2, Check, Clock3, Mail, X } from 'lucide-react'
import { useEffect, useMemo, useState } from 'react'
import { useSearchParams } from 'react-router-dom'

import {
  memberAcceptInvite,
  memberMyInviteGet,
  memberMyInvites,
  memberRejectInvite
} from '@/api/endpoints/workspace'
import type { MyInvite, MyInviteStatus } from '@/api/types'
import { MemberRoleBadge } from '@/features/console/components/MemberRoleBadge'
import { ConsolePageSkeleton } from '@/features/console/components/ConsoleLoadingSkeleton'
import { Toast } from '@/features/console/components/Toast'
import { ConsolePageHeader, ConsoleSection } from '@/features/console/layout/ConsoleLayout'
import { useI18n } from '@/i18n/I18nProvider'
import { apigoCompactButtonLayoutClass } from '@/lib/button-shapes'
import { usePageMeta } from '@/lib/seo'
import { useAuth } from '@/state/AuthContext'
import { useWorkspace } from '@/state/WorkspaceContext'

const PAGE_SIZE = 20

function statusBadge(status: MyInviteStatus, copy: (zh: string, en: string) => string) {
  if (status === 'pending') {
    return (
      <Badge appearance="tint" color="warning">
        {copy('待接受', 'Pending')}
      </Badge>
    )
  }
  if (status === 'accepted') {
    return (
      <Badge appearance="tint" color="success">
        {copy('已接受', 'Accepted')}
      </Badge>
    )
  }
  if (status === 'expired') {
    return (
      <Badge appearance="tint" color="danger">
        {copy('已过期', 'Expired')}
      </Badge>
    )
  }
  if (status === 'rejected') {
    return <Badge appearance="tint">{copy('已拒绝', 'Declined')}</Badge>
  }
  return <Badge appearance="tint">{copy('已撤销', 'Revoked')}</Badge>
}

function formatDate(value: string | null, locale: string) {
  if (!value) return '—'
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return '—'
  return new Intl.DateTimeFormat(locale === 'zh' ? 'zh-CN' : 'en-US', {
    year: 'numeric',
    month: 'short',
    day: 'numeric'
  }).format(date)
}

interface InviteRowProps {
  invite: MyInvite
  focused: boolean
  accepting: boolean
  rejecting: boolean
  actionsDisabled: boolean
  onAccept: () => void
  onReject: () => void
}

function InviteRow({
  invite,
  focused,
  accepting,
  rejecting,
  actionsDisabled,
  onAccept,
  onReject
}: InviteRowProps) {
  const { copy, locale } = useI18n()
  const isPending = invite.status === 'pending'
  const inviterName = invite.inviter_name || copy('Workspace 管理员', 'Workspace admin')

  return (
    <article className={`my-invite-row${focused ? ' is-focused' : ''}`} data-invite-id={invite.id}>
      <div className="my-invite-identity">
        <span className="my-invite-mark" aria-hidden="true">
          {invite.workspace.label.slice(0, 1).toUpperCase()}
        </span>
        <div className="my-invite-copy">
          <div className="my-invite-title-line">
            <Text as="h3" size={400} weight="semibold">
              {invite.workspace.label}
            </Text>
          </div>
          <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
            {copy(`${inviterName} 邀请你加入`, `Invited by ${inviterName}`)}
          </Text>
        </div>
      </div>

      <div className="my-invite-meta">
        <div>
          <Text size={100} className="my-invite-label">
            {copy('角色', 'Role')}
          </Text>
          <MemberRoleBadge role={invite.role} />
        </div>
        <div>
          <Text size={100} className="my-invite-label">
            {copy('邀请时间', 'Invited')}
          </Text>
          <Text size={200}>{formatDate(invite.invited_at, locale)}</Text>
        </div>
        <div>
          <Text size={100} className="my-invite-label">
            {copy('有效期至', 'Expires')}
          </Text>
          <Text size={200}>{formatDate(invite.expires_at, locale)}</Text>
        </div>
      </div>

      {isPending ? (
        <div className="my-invite-actions">
          <Button
            appearance="secondary"
            aria-label={copy(
              `拒绝 ${invite.workspace.label} 的邀请`,
              `Decline invitation from ${invite.workspace.label}`
            )}
            className={apigoCompactButtonLayoutClass}
            disabled={actionsDisabled || accepting || rejecting}
            icon={rejecting ? <Spinner size="tiny" /> : <X className="h-4 w-4" />}
            onClick={onReject}>
            {rejecting ? copy('拒绝中…', 'Declining…') : copy('拒绝', 'Decline')}
          </Button>
          <Button
            appearance="primary"
            aria-label={copy(
              `接受 ${invite.workspace.label} 的邀请`,
              `Accept invitation from ${invite.workspace.label}`
            )}
            className={apigoCompactButtonLayoutClass}
            disabled={actionsDisabled || accepting || rejecting}
            icon={accepting ? <Spinner size="tiny" /> : <Check className="h-4 w-4" />}
            onClick={onAccept}>
            {accepting ? copy('加入中…', 'Joining…') : copy('接受并加入', 'Accept and join')}
          </Button>
        </div>
      ) : (
        <div className="my-invite-history-status">{statusBadge(invite.status, copy)}</div>
      )}
    </article>
  )
}

export default function InvitationsView() {
  const { copy } = useI18n()
  const { user } = useAuth()
  const { refreshAndSetActiveWorkspace } = useWorkspace()
  const queryClient = useQueryClient()
  const [searchParams, setSearchParams] = useSearchParams()
  const focusedToken = searchParams.get('token')?.trim() ?? ''
  const focusedInviteParam = searchParams.get('invite_id')?.trim() ?? ''
  const [acceptingInviteId, setAcceptingInviteId] = useState<string | null>(null)
  const [rejectingInviteId, setRejectingInviteId] = useState<string | null>(null)
  const [rejectTarget, setRejectTarget] = useState<MyInvite | null>(null)
  const [toast, setToast] = useState<{
    message: string
    visible: boolean
    tone: 'success' | 'danger' | 'info'
  }>({ message: '', visible: false, tone: 'success' })

  usePageMeta({
    title: copy('我的邀请 | ApiGo', 'My invitations | ApiGo'),
    description: copy(
      '查看并处理发给当前账户的 Workspace 邀请。',
      'Review workspace invitations sent to your account.'
    ),
    path: '/workspace/invitations'
  })

  const listQuery = useInfiniteQuery({
    queryKey: ['member/my_invites'],
    queryFn: ({ pageParam }) => memberMyInvites({ page: pageParam, page_size: PAGE_SIZE }),
    initialPageParam: 1,
    getNextPageParam: lastPage => (lastPage.has_next ? lastPage.page + 1 : undefined)
  })
  const focusedQuery = useQuery({
    queryKey: [
      'member/my_invite/get',
      focusedToken ? 'token' : 'id',
      focusedToken || focusedInviteParam
    ],
    queryFn: () =>
      focusedToken
        ? memberMyInviteGet({ invite_token: focusedToken })
        : memberMyInviteGet({ invite_id: focusedInviteParam }),
    enabled: Boolean(focusedToken || focusedInviteParam),
    retry: false
  })

  const invitations = useMemo(() => {
    const items = listQuery.data?.pages.flatMap(page => page.items) ?? []
    const focused = focusedQuery.data
    if (!focused || items.some(invite => invite.id === focused.id)) return items
    return [focused, ...items]
  }, [focusedQuery.data, listQuery.data?.pages])
  const focusedInviteId = focusedQuery.data?.id ?? (focusedInviteParam || null)
  const pending = invitations.filter(invite => invite.status === 'pending')
  const history = invitations.filter(invite => invite.status !== 'pending')
  const actionInProgress = acceptingInviteId != null || rejectingInviteId != null

  useEffect(() => {
    if (!focusedToken || !focusedQuery.data) return
    setSearchParams({ invite_id: focusedQuery.data.id }, { replace: true })
  }, [focusedQuery.data, focusedToken, setSearchParams])

  useEffect(() => {
    if (!focusedInviteId) return
    const row = document.querySelector<HTMLElement>(`[data-invite-id="${focusedInviteId}"]`)
    row?.scrollIntoView({ behavior: 'smooth', block: 'center' })
  }, [focusedInviteId])

  async function refreshInvitations() {
    await queryClient.invalidateQueries({ queryKey: ['member/my_invites'] })
  }

  async function acceptInvite(invite: MyInvite) {
    if (acceptingInviteId || rejectingInviteId) return
    setAcceptingInviteId(invite.id)
    try {
      const result = await memberAcceptInvite({ invite_id: invite.id })
      if (result.requires_login)
        throw new Error(
          copy('登录状态已失效，请重新登录。', 'Your session expired. Sign in again.')
        )
      const activated = await refreshAndSetActiveWorkspace(result.workspace.id)
      if (!activated)
        throw new Error(
          copy('Workspace 列表刷新失败，请稍后重试。', 'Unable to refresh the workspace list.')
        )
      await refreshInvitations()
      if (focusedInviteId === invite.id) setSearchParams({}, { replace: true })
      setToast({
        message: copy(`已加入 ${result.workspace.label}`, `Joined ${result.workspace.label}`),
        visible: true,
        tone: 'success'
      })
    } catch (cause) {
      await refreshInvitations()
      setToast({
        message: cause instanceof Error ? cause.message : String(cause),
        visible: true,
        tone: 'danger'
      })
    } finally {
      setAcceptingInviteId(null)
    }
  }

  async function rejectInvite(invite: MyInvite) {
    if (acceptingInviteId || rejectingInviteId) return
    setRejectTarget(null)
    setRejectingInviteId(invite.id)
    try {
      await memberRejectInvite({ invite_id: invite.id })
      await refreshInvitations()
      if (focusedInviteId === invite.id) setSearchParams({}, { replace: true })
      setToast({
        message: copy(
          `已拒绝 ${invite.workspace.label} 的邀请`,
          `Declined the invitation from ${invite.workspace.label}`
        ),
        visible: true,
        tone: 'info'
      })
    } catch (cause) {
      await refreshInvitations()
      setToast({
        message: cause instanceof Error ? cause.message : String(cause),
        visible: true,
        tone: 'danger'
      })
    } finally {
      setRejectingInviteId(null)
    }
  }

  const loading =
    listQuery.isLoading || (Boolean(focusedToken || focusedInviteParam) && focusedQuery.isLoading)

  return (
    <ConsoleSection
      header={
        <ConsolePageHeader
          title={copy('我的邀请', 'My invitations')}
          actions={
            <div className="my-invites-account">
              <Mail className="h-4 w-4" aria-hidden="true" />
              <span>
                <Text size={100}>{copy('当前账户', 'Current account')}</Text>
                <Text size={200} weight="semibold">
                  {user?.email ?? '—'}
                </Text>
              </span>
            </div>
          }
        />
      }>
      <div className="my-invites-page workspace-canvas">
        {focusedToken && focusedQuery.isError ? (
          <MessageBar intent="warning">
            <MessageBarBody>
              {copy(
                '邮件中的邀请已失效或不可用，你仍可以处理当前账户下的其他邀请。',
                'The email invitation is unavailable. You can still review other invitations for this account.'
              )}
            </MessageBarBody>
          </MessageBar>
        ) : null}

        {listQuery.isError ? (
          <MessageBar intent="error">
            <MessageBarBody>
              {copy(
                '邀请列表加载失败，请稍后重试。',
                'Unable to load invitations. Try again later.'
              )}
            </MessageBarBody>
          </MessageBar>
        ) : null}

        {loading ? (
          <ConsolePageSkeleton label={copy('正在加载邀请', 'Loading invitations')} variant="list" />
        ) : (
          <>
            <section aria-labelledby="pending-invitations-heading">
              <div className="my-invite-section-heading">
                <div>
                  <Text as="h2" id="pending-invitations-heading" size={500} weight="semibold">
                    {copy('待处理邀请', 'Pending invitations')}
                  </Text>
                  <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
                    {copy(
                      '接受后，Workspace 会立即加入你的账户。',
                      'Accepted workspaces appear in your account immediately.'
                    )}
                  </Text>
                </div>
                <Badge appearance="tint" color={pending.length > 0 ? 'brand' : 'subtle'}>
                  {pending.length}
                </Badge>
              </div>
              <div className="my-invite-list">
                {pending.length > 0 ? (
                  pending.map(invite => (
                    <InviteRow
                      key={invite.id}
                      invite={invite}
                      focused={focusedInviteId === invite.id}
                      accepting={acceptingInviteId === invite.id}
                      rejecting={rejectingInviteId === invite.id}
                      actionsDisabled={
                        actionInProgress &&
                        acceptingInviteId !== invite.id &&
                        rejectingInviteId !== invite.id
                      }
                      onAccept={() => void acceptInvite(invite)}
                      onReject={() => setRejectTarget(invite)}
                    />
                  ))
                ) : (
                  <div className="my-invite-empty">
                    <Check className="h-5 w-5" aria-hidden="true" />
                    <div>
                      <Text weight="semibold">
                        {copy('没有待处理邀请', 'No pending invitations')}
                      </Text>
                      <Text size={200}>
                        {copy('新的邀请会显示在这里。', 'New invitations will appear here.')}
                      </Text>
                    </div>
                  </div>
                )}
              </div>
            </section>

            <section aria-labelledby="invitation-history-heading">
              <div className="my-invite-section-heading">
                <div>
                  <Text as="h2" id="invitation-history-heading" size={500} weight="semibold">
                    {copy('历史记录', 'History')}
                  </Text>
                  <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
                    {copy(
                      '查看已处理、过期或撤销的邀请。',
                      'Review processed, expired or revoked invitations.'
                    )}
                  </Text>
                </div>
                <Clock3
                  className="h-4 w-4"
                  style={{ color: tokens.colorNeutralForeground3 }}
                  aria-hidden="true"
                />
              </div>
              <div className="my-invite-list">
                {history.length > 0 ? (
                  history.map(invite => (
                    <InviteRow
                      key={invite.id}
                      invite={invite}
                      focused={focusedInviteId === invite.id}
                      accepting={false}
                      rejecting={false}
                      actionsDisabled={false}
                      onAccept={() => undefined}
                      onReject={() => undefined}
                    />
                  ))
                ) : (
                  <div className="my-invite-empty">
                    <Building2 className="h-5 w-5" aria-hidden="true" />
                    <Text>{copy('暂无邀请历史。', 'No invitation history yet.')}</Text>
                  </div>
                )}
              </div>
            </section>
            {listQuery.hasNextPage ? (
              <div className="my-invites-load-more">
                <Button
                  appearance="secondary"
                  className={apigoCompactButtonLayoutClass}
                  disabled={listQuery.isFetchingNextPage}
                  icon={listQuery.isFetchingNextPage ? <Spinner size="tiny" /> : undefined}
                  onClick={() => void listQuery.fetchNextPage()}>
                  {listQuery.isFetchingNextPage
                    ? copy('加载中…', 'Loading…')
                    : copy('加载更多邀请', 'Load more invitations')}
                </Button>
              </div>
            ) : null}
          </>
        )}
      </div>

      <Dialog
        open={Boolean(rejectTarget)}
        onOpenChange={(_, data) => !data.open && setRejectTarget(null)}>
        <DialogSurface>
          <DialogBody>
            <DialogTitle>{copy('拒绝这份邀请？', 'Decline this invitation?')}</DialogTitle>
            <DialogContent>
              {copy(
                `拒绝后，你将不会加入 ${rejectTarget?.workspace.label ?? '该 Workspace'}。管理员可以稍后重新邀请你。`,
                `You will not join ${rejectTarget?.workspace.label ?? 'this workspace'}. An admin can invite you again later.`
              )}
            </DialogContent>
            <DialogActions>
              <Button
                appearance="secondary"
                className={apigoCompactButtonLayoutClass}
                onClick={() => setRejectTarget(null)}>
                {copy('取消', 'Cancel')}
              </Button>
              <Button
                appearance="primary"
                className={apigoCompactButtonLayoutClass}
                onClick={() => rejectTarget && void rejectInvite(rejectTarget)}>
                {copy('确认拒绝', 'Decline invitation')}
              </Button>
            </DialogActions>
          </DialogBody>
        </DialogSurface>
      </Dialog>

      <Toast
        message={toast.message}
        tone={toast.tone}
        visible={toast.visible}
        onDismiss={() => setToast(current => ({ ...current, visible: false }))}
      />
    </ConsoleSection>
  )
}
