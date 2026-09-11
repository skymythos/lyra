import { Badge } from '@/components/ui/display'

import type { MemberRole } from '@/api/types'

export function MemberRoleBadge({ role }: { role: MemberRole }) {
  const color = role === 'admin' ? 'brand' : 'informative'
  const label = role === 'admin' ? 'ADMIN' : 'MEMBER'
  return (
    <Badge appearance="tint" color={color}>
      {label}
    </Badge>
  )
}
