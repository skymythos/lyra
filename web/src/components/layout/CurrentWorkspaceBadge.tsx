import './CurrentWorkspaceBadge.styles.css'
import { Badge } from '@/components/ui/display'
import { Building2, UserRound } from 'lucide-react'

import type { Workspace } from '../../api/types'
import { useI18n } from '../../i18n/I18nProvider'

import { currentWorkspaceBadgePresentation } from './currentWorkspacePresentation'

const useStyles = () =>
  ({
    root: 'apigo-components-layout-currentworkspacebadge-0-root',
    label: 'apigo-components-layout-currentworkspacebadge-1-label',
    consoleHeaderRoot: 'apigo-components-layout-currentworkspacebadge-2-consoleHeaderRoot'
  }) as const

export function CurrentWorkspaceBadge({
  workspace,
  variant = 'badge'
}: {
  workspace: Pick<Workspace, 'label' | 'type'> | null
  variant?: 'badge' | 'consoleHeader'
}) {
  const styles = useStyles()
  const { locale } = useI18n()
  const presentation = currentWorkspaceBadgePresentation(workspace, locale)
  if (!workspace || !presentation) return null

  const { type } = workspace
  const Icon = type === 'enterprise' ? Building2 : UserRound

  return (
    <Badge
      appearance="tint"
      aria-label={presentation.accessibleLabel}
      aria-live="polite"
      className={variant === 'consoleHeader' ? styles.consoleHeaderRoot : styles.root}
      color="brand"
      icon={variant === 'consoleHeader' ? undefined : <Icon aria-hidden="true" size={14} />}
      size={variant === 'consoleHeader' ? 'medium' : 'small'}
      title={`${presentation.displayLabel} · ${presentation.typeLabel}`}>
      <span className={styles.label}>{presentation.displayLabel}</span>
    </Badge>
  )
}
