import { useMemo, useState } from 'react'

import { Combobox, Option } from '@/components/ui/select'
import { Field, type FieldProps } from '@/components/ui/forms'

import { useI18n } from '@/i18n/I18nProvider'
import { normalizeIanaTimeZone } from '@/lib/timeZone'
import { formatTimeZoneOption, getTimeZoneOptions } from '@/lib/timeZoneOptions'

const MAX_VISIBLE_OPTIONS = 80

export function WorkspaceTimeZoneSelect({
  value,
  disabled = false,
  onChange,
  onSelectionValidityChange,
  label,
  hint
}: {
  value: string
  disabled?: boolean
  onChange: (timeZone: string) => void
  onSelectionValidityChange?: (isValid: boolean) => void
  label?: FieldProps['label']
  hint?: FieldProps['hint']
}) {
  const { copy, locale } = useI18n()
  const language = locale === 'zh' ? 'zh' : 'en'
  const normalizedValue = normalizeIanaTimeZone(value)
  const options = useMemo(() => getTimeZoneOptions(normalizedValue), [normalizedValue])
  const selectedLabel = useMemo(
    () => formatTimeZoneOption(normalizedValue, language),
    [language, normalizedValue]
  )
  const [queryState, setQueryState] = useState({
    selectedLabel,
    query: selectedLabel,
    selectionConfirmed: true
  })
  const query = queryState.selectedLabel === selectedLabel ? queryState.query : selectedLabel
  const selectionConfirmed =
    queryState.selectedLabel === selectedLabel ? queryState.selectionConfirmed : true

  const normalizedQuery = query.trim().toLocaleLowerCase()
  const isShowingSelectedValue = query === selectedLabel
  const filteredOptions = useMemo(() => {
    const matches = isShowingSelectedValue
      ? options
      : options.filter(timeZone => {
          const searchable = `${timeZone} ${formatTimeZoneOption(timeZone, language)}`
          return searchable.toLocaleLowerCase().includes(normalizedQuery)
        })
    return matches.slice(0, MAX_VISIBLE_OPTIONS)
  }, [isShowingSelectedValue, language, normalizedQuery, options])

  return (
    <Field
      label={label ?? copy('Workspace 默认时区', 'Workspace default time zone')}
      validationMessage={
        selectionConfirmed
          ? undefined
          : copy('请从下拉列表中选择一个时区。', 'Select a time zone from the list.')
      }
      validationState={selectionConfirmed ? 'none' : 'error'}
      hint={
        hint ??
        copy(
          '搜索城市或 IANA 时区，并从列表中选择；UTC 偏移按当前日期显示。',
          'Search for a city or IANA time zone and select it from the list. UTC offsets reflect today.'
        )
      }>
      <Combobox
        aria-label={copy('选择 Workspace 默认时区', 'Select workspace default time zone')}
        autoComplete="list"
        disabled={disabled}
        placeholder={copy('搜索城市或时区', 'Search city or time zone')}
        selectedOptions={[normalizedValue]}
        value={query}
        onChange={event => {
          setQueryState({
            selectedLabel,
            query: event.currentTarget.value,
            selectionConfirmed: false
          })
          onSelectionValidityChange?.(false)
        }}
        onOptionSelect={(_, data) => {
          if (!data.optionValue) return
          const nextLabel = formatTimeZoneOption(data.optionValue, language)
          onChange(data.optionValue)
          setQueryState({
            selectedLabel: nextLabel,
            query: nextLabel,
            selectionConfirmed: true
          })
          onSelectionValidityChange?.(true)
        }}>
        {filteredOptions.length > 0 ? (
          filteredOptions.map(timeZone => (
            <Option key={timeZone} text={formatTimeZoneOption(timeZone, language)} value={timeZone}>
              {formatTimeZoneOption(timeZone, language)}
            </Option>
          ))
        ) : (
          <Option disabled>{copy('未找到匹配的时区', 'No matching time zone found')}</Option>
        )}
      </Combobox>
    </Field>
  )
}
