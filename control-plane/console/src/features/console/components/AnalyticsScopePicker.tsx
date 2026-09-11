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

  const selectedValue = selection.scope === 'user' ? `user:${selection.userId}` : selection.scope
  const selectedMember = members.find(member => member.id === selection.userId)
  const value =
    selection.scope === 'instance'
      ? copy('整个实例', 'Entire instance')
      : selection.scope === 'self'
        ? copy('我自己', 'Myself')
        : selectedMember?.name || selectedMember?.email || copy('选择用户', 'Choose user')

  return (
    <Dropdown
      aria-label={copy('选择数据范围', 'Choose data scope')}
      selectedOptions={[selectedValue]}
      value={value}
      onOptionSelect={(_, data) => {
        const next = String(data.optionValue ?? 'instance')
        if (next.startsWith('user:')) {
          onChange({ scope: 'user', userId: next.slice('user:'.length) })
          return
        }
        onChange({ scope: next as Exclude<AnalyticsScope, 'user'>, userId: '' })
      }}>
      <Option value="instance">{copy('整个实例', 'Entire instance')}</Option>
      <Option value="self">{copy('我自己', 'Myself')}</Option>
      {members
        .filter(member => member.status === 'active')
        .map(member => (
          <Option
            key={member.id}
            text={`${member.name || member.email}`}
            value={`user:${member.id}`}>
            {member.name || member.email}
          </Option>
        ))}
    </Dropdown>
  )
}
