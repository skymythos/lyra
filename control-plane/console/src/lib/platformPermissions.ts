import type { MemberRole } from '@/api/types'

export interface PlatformPermissions {
  role: MemberRole
  scope: 'platform' | 'self'
  canManageWorkspace: boolean
  canCreateApiKeys: boolean
  canAssignApiKeys: boolean
  canViewTeamUsage: boolean
  canViewBilling: boolean
}

export function platformPermissions(input: { role: MemberRole }): PlatformPermissions {
  const admin = input.role === 'admin'
  return {
    role: input.role,
    scope: admin ? 'platform' : 'self',
    canManageWorkspace: admin,
    canCreateApiKeys: admin,
    canAssignApiKeys: admin,
    canViewTeamUsage: admin,
    canViewBilling: true
  }
}
