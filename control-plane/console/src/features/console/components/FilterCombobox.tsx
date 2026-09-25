import { useMemo, useState } from 'react'

import { Combobox, Option } from '@/components/ui/select'

export interface FilterComboboxOption {
  id: string
  label: string
  // Extra text the keyword search also matches, e.g. an API key prefix.
  keywords?: string
}

/**
 * Single-select picker for filter panels: shows the applied selection as the
 * input value and narrows the option list as the user types. An empty value
 * means "all options".
 */
export default function FilterCombobox({
  options,
  value,
  onChange,
  allLabel,
  searchPlaceholder,
  noMatchLabel,
  disabled
}: {
  options: readonly FilterComboboxOption[]
  value: string
  onChange: (next: string) => void
  allLabel: string
  searchPlaceholder: string
  noMatchLabel: string
  disabled?: boolean
}) {
  // An empty input means "all options"; a selection renders as its label.
  const selectedLabel = value ? (options.find(option => option.id === value)?.label ?? value) : ''
  // The query resyncs whenever the applied selection changes externally
  // (apply / reset / clear-all), so stale typed text never masks the state.
  const [queryState, setQueryState] = useState({ selectedLabel, query: selectedLabel })
  const query = queryState.selectedLabel === selectedLabel ? queryState.query : selectedLabel

  const normalizedQuery = query.trim().toLocaleLowerCase()
  const isShowingSelectedValue = query === selectedLabel
  const filteredOptions = useMemo(
    () =>
      isShowingSelectedValue
        ? options
        : options.filter(option =>
            `${option.label} ${option.keywords ?? ''}`
              .toLocaleLowerCase()
              .includes(normalizedQuery)
          ),
    [isShowingSelectedValue, options, normalizedQuery]
  )
  const allVisible =
    isShowingSelectedValue || allLabel.toLocaleLowerCase().includes(normalizedQuery)

  return (
    <Combobox
      autoComplete="off"
      className="w-full"
      disabled={disabled}
      placeholder={value ? searchPlaceholder : allLabel}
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
          ? (options.find(option => option.id === next)?.label ?? next)
          : allLabel
        onChange(next)
        setQueryState({ selectedLabel: nextLabel, query: nextLabel })
      }}>
      {allVisible ? <Option value="all">{allLabel}</Option> : null}
      {filteredOptions.map(option => (
        <Option key={option.id} value={option.id} text={option.label}>
          {option.label}
        </Option>
      ))}
      {!allVisible && filteredOptions.length === 0 ? <Option disabled>{noMatchLabel}</Option> : null}
    </Combobox>
  )
}
