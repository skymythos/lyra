import { useMemo, useState } from 'react'

import { Combobox, Option } from '@/components/ui/select'
import type { CopyFn } from '@/i18n/I18nProvider'

export interface MemberFilterOption {
  id: string
  label: string
}

/**
 * Member picker for filter panels: shows the applied selection as the input
 * value and filters the option list as the user types. An empty string value
 * means "all members".
 */
export default function MemberFilterCombobox({
  members,
  value,
  onChange,
  copy,
  disabled
}: {
  members: readonly MemberFilterOption[]
  value: string
  onChange: (memberId: string) => void
  copy: CopyFn
  disabled?: boolean
}) {
  const allLabel = copy('全部成员', 'All members')
  // An empty input means "all members"; a selected member renders as its name.
  const selectedLabel = value
    ? (members.find(member => member.id === value)?.label ?? value)
    : ''
  // The query resyncs whenever the applied selection changes externally
  // (apply / reset / clear-all), so stale typed text never masks the state.
  const [queryState, setQueryState] = useState({ selectedLabel, query: selectedLabel })
  const query = queryState.selectedLabel === selectedLabel ? queryState.query : selectedLabel

  const normalizedQuery = query.trim().toLocaleLowerCase()
  const isShowingSelectedValue = query === selectedLabel
  const filteredMembers = useMemo(
    () =>
      isShowingSelectedValue
        ? members
        : members.filter(member => member.label.toLocaleLowerCase().includes(normalizedQuery)),
    [isShowingSelectedValue, members, normalizedQuery]
  )
  const allVisible =
    isShowingSelectedValue || allLabel.toLocaleLowerCase().includes(normalizedQuery)

  return (
    <Combobox
      autoComplete="off"
      className="w-full"
      disabled={disabled}
      placeholder={value ? copy('输入以筛选成员', 'Type to filter members') : allLabel}
      selectedOptions={[value || 'all']}
      value={query}
      onChange={event => setQueryState({ selectedLabel, query: event.currentTarget.value })}
      onOpenChange={(_, data) => {
        // Discard uncommitted typed text so the input always mirrors the filter.
        if (!data.open) setQueryState({ selectedLabel, query: selectedLabel })
      }}
      onOptionSelect={(_, data) => {
        const next = data.optionValue === 'all' ? '' : String(data.optionValue ?? '')
        const nextLabel = next
          ? (members.find(member => member.id === next)?.label ?? next)
          : allLabel
        onChange(next)
        setQueryState({ selectedLabel: nextLabel, query: nextLabel })
      }}>
      {allVisible ? <Option value="all">{allLabel}</Option> : null}
      {filteredMembers.map(member => (
        <Option key={member.id} value={member.id} text={member.label}>
          {member.label}
        </Option>
      ))}
      {!allVisible && filteredMembers.length === 0 ? (
        <Option disabled>{copy('未找到匹配的成员', 'No matching member')}</Option>
      ) : null}
    </Combobox>
  )
}
