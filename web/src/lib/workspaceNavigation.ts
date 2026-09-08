import type { Workspace } from '../api/types'
import { workspacePermissions } from './workspacePermissions'

export type WorkspaceNavigationItemId =
  | 'overview'
  | 'api-keys'
  | 'providers'
  | 'models'
  | 'provider-ledger'
  | 'routing'
  | 'health'
  | 'usage'
  | 'logs'
  | 'audit'
  | 'company'
  | 'billing'
  | 'invitations'
  | 'profile'

export type WorkspaceNavigationGroupId =
  'workbench' | 'access' | 'monitoring' | 'enterprise' | 'account' | 'personal'

export interface WorkspaceNavigationGroupSpec {
  id: WorkspaceNavigationGroupId
  items: WorkspaceNavigationItemId[]
}

export function workspaceNavigationItemIsActive(
  item: { to: string },
  location: { pathname: string; hash: string }
): boolean {
  const itemPathname = item.to.split('#')[0]
  const routeMatches =
    location.pathname === itemPathname ||
    (itemPathname !== '/' && location.pathname.startsWith(`${itemPathname}/`))
  return routeMatches
}

export function workspaceNavigationGroups(
  workspace: Pick<Workspace, 'type' | 'role'>
): WorkspaceNavigationGroupSpec[] {
  const permissions = workspacePermissions(workspace)
  const accessItems: WorkspaceNavigationItemId[] = [
    'api-keys',
    'providers',
    'models',
    'provider-ledger'
  ]
  const monitoringItems: WorkspaceNavigationItemId[] = []

  if (permissions.canManageWorkspace) {
    accessItems.push('routing')
    monitoringItems.push('health')
  }
  monitoringItems.push('usage', 'logs', 'audit')

  const groups: WorkspaceNavigationGroupSpec[] = [
    { id: 'workbench', items: ['overview'] },
    { id: 'access', items: accessItems },
    { id: 'monitoring', items: monitoringItems }
  ]

  if (workspace.type === 'enterprise' && permissions.canManageWorkspace) {
    const enterpriseItems: WorkspaceNavigationItemId[] = ['company']
    if (permissions.canViewBilling) enterpriseItems.push('billing')
    groups.push({ id: 'enterprise', items: enterpriseItems })
  } else if (workspace.type === 'personal' && permissions.canViewBilling) {
    groups.push({ id: 'account', items: ['billing'] })
  }

  groups.push({ id: 'personal', items: ['invitations', 'profile'] })
  return groups
}
