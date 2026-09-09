import type { Workspace, WorkspaceType } from '@/api/types'
import type { Locale } from '@/i18n/I18nProvider'
import { normalizeWorkspaceRole } from '../../lib/workspacePermissions'

const WORKSPACE_TYPE_LABELS: Record<WorkspaceType, Record<Locale, string>> = {
  personal: {
    zh: '个人 Workspace',
    en: 'Personal Workspace'
  },
  enterprise: {
    zh: '企业 Workspace',
    en: 'Enterprise Workspace'
  }
}

const WORKSPACE_GROUP_LABELS: Record<WorkspaceType, Record<Locale, string>> = {
  personal: {
    zh: '个人',
    en: 'Personal'
  },
  enterprise: {
    zh: '企业组织',
    en: 'Organizations'
  }
}

const WORKSPACE_TYPE_ORDER: WorkspaceType[] = ['personal', 'enterprise']

const DEFAULT_PERSONAL_WORKSPACE_LABELS = new Set([
  '个人空间',
  'Personal',
  'Personal Workspace'
])

export function workspaceDisplayLabel(
  workspace: Pick<Workspace, 'label' | 'type'>,
  locale: Locale
) {
  if (
    workspace.type === 'personal' &&
    DEFAULT_PERSONAL_WORKSPACE_LABELS.has(workspace.label.trim())
  ) {
    return locale === 'zh' ? '个人空间' : 'Personal'
  }
  return workspace.label
}

export function workspaceSwitcherSecondaryLabel(
  workspace: Pick<Workspace, 'type'>,
  locale: Locale
) {
  if (workspace.type === 'personal') return null
  return locale === 'zh' ? '企业空间' : 'Enterprise'
}

export function workspaceSidebarSecondaryLabel(
  workspace: Pick<Workspace, 'type' | 'role'>,
  locale: Locale
) {
  if (workspace.type === 'personal') {
    return locale === 'zh' ? 'Personal · 仅本人' : 'Personal · Only you'
  }

  const role = normalizeWorkspaceRole(workspace.type, workspace.role)
  const roleLabel =
    locale === 'zh'
      ? { admin: '管理员', manager: '管理员', member: '成员', owner: '管理员' }[role]
      : { admin: 'Admin', manager: 'Manager', member: 'Member', owner: 'Admin' }[role]
  return `Enterprise · ${roleLabel}`
}

export function workspaceGroupLabel(type: WorkspaceType, locale: Locale) {
  return WORKSPACE_GROUP_LABELS[type][locale]
}

export function groupWorkspacesByType<T extends Pick<Workspace, 'type'>>(
  workspaces: readonly T[]
) {
  return WORKSPACE_TYPE_ORDER.map(type => ({
    type,
    workspaces: workspaces.filter(workspace => workspace.type === type)
  })).filter(group => group.workspaces.length > 0)
}

export function currentWorkspaceBadgePresentation(
  workspace: Pick<Workspace, 'label' | 'type'> | null,
  locale: Locale
) {
  if (!workspace) return null

  const typeLabel = WORKSPACE_TYPE_LABELS[workspace.type][locale]
  const displayLabel = workspaceDisplayLabel(workspace, locale)
  return {
    displayLabel,
    typeLabel,
    accessibleLabel:
      locale === 'zh'
        ? `当前 Workspace：${displayLabel}，${typeLabel}`
        : `Current workspace: ${displayLabel}, ${typeLabel}`
  }
}
