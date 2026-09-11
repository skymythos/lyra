export function canNavigateWorkspace(role: 'admin' | 'member'): boolean { return role === 'admin' }
export function workspaceNavigationItemIsActive(item: { to: string }, location: { pathname: string }): boolean {
  return location.pathname === item.to || location.pathname.startsWith(`${item.to}/`)
}
