import type { MemberRole, Workspace, WorkspaceType } from '@/api/types'

export type EnterpriseRole = 'admin' | 'manager' | 'member'

export interface WorkspacePermissions {
  role: MemberRole
  scope: 'workspace' | 'self'
  canManageWorkspace: boolean
  canCreateApiKeys: boolean
  canAssignApiKeys: boolean
  canTopUp: boolean
  canViewTeamUsage: boolean
  canViewBilling: boolean
}

export function normalizeWorkspaceRole(type: WorkspaceType, role: MemberRole): MemberRole {
  // Older enterprise workspaces exposed their creator as `owner`. Keep that
  // value readable during rollout, but never send it back to the API.
  if (type === 'enterprise' && role === 'owner') return 'admin'
  return role
}

export function workspacePermissions(
  workspace: Pick<Workspace, 'type' | 'role'>
): WorkspacePermissions {
  const role = normalizeWorkspaceRole(workspace.type, workspace.role)
  const personalOwner = workspace.type === 'personal' && role === 'owner'
  const enterpriseManager =
    workspace.type === 'enterprise' && (role === 'admin' || role === 'manager')
  const enterpriseAdmin = workspace.type === 'enterprise' && role === 'admin'
  const selfScoped = workspace.type === 'enterprise' && role === 'member'

  return {
    role,
    scope: selfScoped ? 'self' : 'workspace',
    canManageWorkspace: personalOwner || enterpriseManager,
    canCreateApiKeys: personalOwner || enterpriseAdmin,
    canAssignApiKeys: enterpriseAdmin,
    canTopUp: personalOwner || enterpriseAdmin,
    canViewTeamUsage: personalOwner || enterpriseManager,
    canViewBilling: personalOwner || enterpriseManager
  }
}
