import { Dropdown, Option } from '@/components/ui/select'

import { useI18n } from '@/i18n/I18nProvider'

import type { AnalyticsScope, AnalyticsScopeSelection } from './analyticsScope'

interface ScopeMember {
  id: string
  name: string
  email: string
  status: string
}

export function AnalyticsScopePicker({
  canViewWorkspace,
  members,
  selection,
  onChange
}: {
  canViewWorkspace: boolean
  members: ScopeMember[]
  selection: AnalyticsScopeSelection
  onChange: (selection: AnalyticsScopeSelection) => void
}) {
  const { copy } = useI18n()
  if (!canViewWorkspace) return null

  const selectedValue =
    selection.scope === 'member' ? `member:${selection.memberId}` : selection.scope
  const selectedMember = members.find(member => member.id === selection.memberId)
  const value =
    selection.scope === 'workspace'
      ? copy('整个 Workspace', 'Entire workspace')
      : selection.scope === 'self'
        ? copy('我自己', 'Myself')
        : selectedMember?.name || selectedMember?.email || copy('选择成员', 'Choose member')

  return (
    <Dropdown
      aria-label={copy('选择数据范围', 'Choose data scope')}
      selectedOptions={[selectedValue]}
      value={value}
      onOptionSelect={(_, data) => {
        const next = String(data.optionValue ?? 'workspace')
        if (next.startsWith('member:')) {
          onChange({ scope: 'member', memberId: next.slice('member:'.length) })
          return
        }
        onChange({ scope: next as Exclude<AnalyticsScope, 'member'>, memberId: '' })
      }}>
      <Option value="workspace">{copy('整个 Workspace', 'Entire workspace')}</Option>
      <Option value="self">{copy('我自己', 'Myself')}</Option>
      {members
        .filter(member => member.status === 'active')
        .map(member => (
          <Option
            key={member.id}
            text={`${member.name || member.email}`}
            value={`member:${member.id}`}>
            {member.name || member.email}
          </Option>
        ))}
    </Dropdown>
  )
}
