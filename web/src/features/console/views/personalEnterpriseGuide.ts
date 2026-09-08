interface GuideWorkspace {
  id: string
  type: 'personal' | 'enterprise'
  label: string
}

export type PersonalEnterpriseGuide =
  { kind: 'apply' } | { kind: 'switch'; workspaceId: string; workspaceLabel: string }

export function resolvePersonalEnterpriseGuide(
  activeWorkspaceType: GuideWorkspace['type'],
  workspaces: GuideWorkspace[]
): PersonalEnterpriseGuide | null {
  if (activeWorkspaceType !== 'personal') return null

  const enterpriseWorkspace = workspaces.find(candidate => candidate.type === 'enterprise')
  if (!enterpriseWorkspace) return { kind: 'apply' }

  return {
    kind: 'switch',
    workspaceId: enterpriseWorkspace.id,
    workspaceLabel: enterpriseWorkspace.label
  }
}
