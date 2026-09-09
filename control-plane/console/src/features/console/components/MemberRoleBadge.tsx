import { Badge } from '@/components/ui/display'

import type { MemberRole } from '@/api/types'
import { useI18n } from '@/i18n/I18nProvider'

export function MemberRoleBadge({ role }: { role: MemberRole }) {
  const { copy } = useI18n()
  const color = role === 'owner' || role === 'admin' ? 'brand' : role === 'manager' ? 'warning' : 'informative'
  const label = role === 'owner'
    ? copy('所有者', 'OWNER')
    : role === 'admin'
      ? 'ADMIN'
      : role === 'manager'
        ? 'MANAGER'
        : 'MEMBER'
  return (
    <Badge appearance='tint' color={color}>
      {label}
    </Badge>
  )
}
