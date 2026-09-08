// Workspace + Member endpoints — Spec §2 + §3
import { apiGet, apiPost } from '../client'
import type { KeyLimits, Member, MyInvite, Paged, SpendLimits, Workspace } from '../types'
import { normalizeWorkspaceRole } from '@/lib/workspacePermissions'
import { normalizeIanaTimeZone } from '@/lib/timeZone'

type WorkspacePayload = Omit<Workspace, 'timezone'> & { timezone?: string | null }

export function normalizeWorkspace(workspace: WorkspacePayload): Workspace {
  return {
    ...workspace,
    timezone: normalizeIanaTimeZone(workspace.timezone),
    role: normalizeWorkspaceRole(workspace.type, workspace.role)
  }
}

// ─── Workspace ─────────────────────────────────────────────────────────
export async function workspaceList(): Promise<{ items: Workspace[] }> {
  const result = await apiGet<{ items: WorkspacePayload[] }>(
    '/api/v1/workspace/list',
    {},
    { withWorkspace: false }
  )
  return { items: result.items.map(normalizeWorkspace) }
}

export async function workspaceGet(workspace_id: string): Promise<Workspace> {
  return normalizeWorkspace(
    await apiGet<WorkspacePayload>(
      '/api/v1/workspace/get',
      { workspace_id },
      { withWorkspace: false }
    )
  )
}

export async function workspaceUpdate(input: {
  workspace_id: string
  label?: string
  timezone?: string
  api_key_default_limits?: KeyLimits
  settings?: { premium_model_guard_enabled?: boolean }
}): Promise<Workspace> {
  return normalizeWorkspace(
    await apiPost<WorkspacePayload>('/api/v1/workspace/update', input, {
      withWorkspace: false
    })
  )
}

export async function workspaceCreate(input: {
  label: string
  type: 'enterprise'
}): Promise<Workspace> {
  return normalizeWorkspace(
    await apiPost<WorkspacePayload>('/api/v1/workspace/create', input, {
      withWorkspace: false
    })
  )
}

// ─── Member ────────────────────────────────────────────────────────────
export async function memberList(input: {
  workspace_id: string
  q?: string
  status?: 'all' | 'active' | 'invited' | 'suspended'
  page?: number
  page_size?: number
}): Promise<Paged<Member>> {
  return apiGet('/api/v1/member/list', input, { withWorkspace: false })
}

export async function memberInvite(input: {
  workspace_id: string
  email: string
  name?: string
  role: 'manager' | 'member'
}): Promise<{ member: Member; email_queued: boolean }> {
  return apiPost('/api/v1/member/invite', input, { withWorkspace: false })
}

export async function memberUpdate(input: {
  workspace_id: string
  member_id: string
  role?: 'admin' | 'manager' | 'member'
  status?: Member['status']
}): Promise<Member> {
  return apiPost('/api/v1/member/update', input, { withWorkspace: false })
}

export async function memberSpendLimits(input: {
  workspace_id: string
  member_id: string
}): Promise<SpendLimits> {
  return apiGet('/api/v1/member/spend_limits', input, { withWorkspace: false })
}

export async function memberSpendLimitsUpdate(input: {
  workspace_id: string
  member_id: string
  day_limit_usd: string | null
  d7_limit_usd: string | null
  d30_limit_usd: string | null
}): Promise<SpendLimits> {
  return apiPost('/api/v1/member/spend_limits', input, { withWorkspace: false })
}

export async function memberRemove(input: {
  workspace_id: string
  member_id: string
}): Promise<{ ok: boolean; revoked_key_count: number }> {
  return apiPost('/api/v1/member/remove', input, { withWorkspace: false })
}

export async function memberResendInvite(input: {
  workspace_id: string
  member_id: string
}): Promise<{ queued: boolean; expires_at: string }> {
  return apiPost('/api/v1/member/resend_invite', input, { withWorkspace: false })
}

export async function memberMyInvites(
  input: {
    page?: number
    page_size?: number
  } = {}
): Promise<Paged<MyInvite>> {
  return apiGet('/api/v1/member/my_invites', input, { withWorkspace: false })
}

export async function memberMyInviteGet(
  input: { invite_id: string; invite_token?: never } | { invite_token: string; invite_id?: never }
): Promise<MyInvite> {
  return apiGet('/api/v1/member/my_invite/get', input, { withWorkspace: false })
}

export type AcceptInviteResult =
  | { requires_login: true; workspace?: never; member?: never }
  | { requires_login: false; workspace: Workspace; member: Member }

export async function memberAcceptInvite(
  input: { invite_id: string; invite_token?: never } | { invite_token: string; invite_id?: never }
): Promise<AcceptInviteResult> {
  return apiPost('/api/v1/member/accept_invite', input, { withWorkspace: false })
}

export async function memberRejectInvite(input: { invite_id: string }): Promise<MyInvite> {
  return apiPost('/api/v1/member/my_invite/reject', input, { withWorkspace: false })
}
