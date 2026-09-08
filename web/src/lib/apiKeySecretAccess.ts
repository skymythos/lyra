import type { WorkspaceType } from '@/api/types'

// Platform is authoritative. The personal fallback preserves availability
// while Platform and Website roll independently; enterprise fails closed.
export function canRevealAPIKeySecret(
  workspaceType: WorkspaceType,
  capability: boolean | undefined
): boolean {
  if (typeof capability === 'boolean') return capability
  return workspaceType === 'personal'
}
