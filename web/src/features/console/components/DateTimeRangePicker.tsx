import './DateTimeRangePicker.styles.css'
import { CalendarIcon, ChevronDown } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { Calendar } from '@/components/ui/calendar'
import { Field, Input } from '@/components/ui/forms'
import { Popover, PopoverSurface, PopoverTrigger } from '@/components/ui/popover'
import { Text } from '@/components/ui/display'
import { tokens } from '@/components/ui/tokens'
import { useId, useMemo, useState } from 'react'

import { useI18n } from '@/i18n/I18nProvider'

import {
  type DateTimeRangePreset,
  type DateTimeRangeValidationError,
  type DateTimeRangeValue,
  resolveDateTimeRangeForRequest,
  resolveDateTimeRangePreset,
  toDateTimeRangeValue,
  validateDateTimeRange
} from './dateTimeRange'

const DEFAULT_PRESETS: Exclude<DateTimeRangePreset, 'custom'>[] = ['1h', '1d', '7d']

const useStyles = () =>
  ({
    surface: 'apigo-features-console-components-datetimerangepicker-0-surface',
    layout: 'apigo-features-console-components-datetimerangepicker-1-layout',
    presets: 'apigo-features-console-components-datetimerangepicker-2-presets',
    presetButton: 'apigo-features-console-components-datetimerangepicker-3-presetButton',
    customPanel: 'apigo-features-console-components-datetimerangepicker-4-customPanel',
    rangeGrid: 'apigo-features-console-components-datetimerangepicker-5-rangeGrid',
    dateTimeFields: 'apigo-features-console-components-datetimerangepicker-6-dateTimeFields',
    footer: 'apigo-features-console-components-datetimerangepicker-7-footer',
    error: 'apigo-features-console-components-datetimerangepicker-8-error',
    trigger: 'apigo-features-console-components-datetimerangepicker-9-trigger',
    triggerLabel: 'apigo-features-console-components-datetimerangepicker-10-triggerLabel'
  }) as const

function dateWithDatePart(base: Date, date: Date): Date {
  const next = new Date(base)
  next.setFullYear(date.getFullYear(), date.getMonth(), date.getDate())
  return next
}

function timeInputValue(date: Date | null) {
  if (!date || Number.isNaN(date.getTime())) return ''
  return [date.getHours(), date.getMinutes(), date.getSeconds()]
    .map(value => String(value).padStart(2, '0'))
    .join(':')
}

function timeFromInput(value: string) {
  const [hours, minutes, seconds = 0] = value.split(':').map(Number)
  return Number.isInteger(hours) && Number.isInteger(minutes) && Number.isInteger(seconds)
    ? new Date(1970, 0, 1, hours, minutes, seconds)
    : null
}

function dateWithTimePart(base: Date, time: Date): Date {
  const next = new Date(base)
  next.setHours(time.getHours(), time.getMinutes(), time.getSeconds(), 0)
  return next
}

function presetLabel(
  preset: DateTimeRangePreset,
  copy: (zh: string, en: string) => string
): string {
  if (preset === '1h') return copy('最近 1 小时', 'Last 1 hour')
  if (preset === '1d') return copy('最近 1 天', 'Last 1 day')
  if (preset === '7d') return copy('最近 7 天', 'Last 7 days')
  if (preset === '30d') return copy('最近 30 天', 'Last 30 days')
  return copy('自定义', 'Custom')
}

function errorLabel(
  error: DateTimeRangeValidationError,
  maxDurationDays: number,
  copy: (zh: string, en: string) => string
): string {
  if (error === 'required') return copy('请选择完整的开始和结束时间。', 'Choose both times.')
  if (error === 'invalid') return copy('日期或时间无效。', 'The date or time is invalid.')
  if (error === 'order') return copy('结束时间必须晚于开始时间。', 'End must be after start.')
  if (error === 'future') return copy('结束时间不能晚于当前时间。', 'End cannot be later than now.')
  return copy(
    `时间范围不能超过 ${maxDurationDays} 天。`,
    `The time range cannot exceed ${maxDurationDays} days.`
  )
}

export function DateTimeRangePicker({
  value,
  onChange,
  disabled = false,
  maxDurationDays = 30,
  presets = DEFAULT_PRESETS,
  allowCustom = true
}: {
  value: DateTimeRangeValue
  onChange: (value: DateTimeRangeValue) => void
  disabled?: boolean
  maxDurationDays?: number
  presets?: Exclude<DateTimeRangePreset, 'custom'>[]
  allowCustom?: boolean
}) {
  const styles = useStyles()
  const { copy, locale } = useI18n()
  const errorId = useId()
  const [open, setOpen] = useState(false)
  const [showCustom, setShowCustom] = useState(value.preset === 'custom')
  const [from, setFrom] = useState<Date | null>(() => new Date(value.from))
  const [to, setTo] = useState<Date | null>(() => new Date(value.to))
  const [error, setError] = useState<DateTimeRangeValidationError>(null)
  const rangeFormatter = useMemo(
    () =>
      new Intl.DateTimeFormat(locale === 'zh' ? 'zh-CN' : 'en-US', {
        month: '2-digit',
        day: '2-digit',
        hour: '2-digit',
        minute: '2-digit',
        second: '2-digit'
      }),
    [locale]
  )

  function openPicker(nextOpen: boolean) {
    if (nextOpen) {
      const draftValue = resolveDateTimeRangeForRequest(value)
      setFrom(new Date(draftValue.from))
      setTo(new Date(draftValue.to))
      setShowCustom(allowCustom && value.preset === 'custom')
      setError(null)
    }
    setOpen(nextOpen)
  }

  function choosePreset(preset: Exclude<DateTimeRangePreset, 'custom'>) {
    onChange(resolveDateTimeRangePreset(preset))
    setOpen(false)
  }

  function applyCustom() {
    const validationError = validateDateTimeRange(from, to, maxDurationDays * 24 * 60 * 60 * 1000)
    if (validationError) {
      setError(validationError)
      return
    }
    onChange(toDateTimeRangeValue(from!, to!))
    setOpen(false)
  }

  const triggerText =
    value.preset === 'custom'
      ? `${rangeFormatter.format(new Date(value.from))} – ${rangeFormatter.format(new Date(value.to))}`
      : presetLabel(value.preset, copy)

  return (
    <Popover
      open={open}
      positioning="below-end"
      trapFocus
      onOpenChange={(_event, data) => openPicker(data.open)}>
      <PopoverTrigger disableButtonEnhancement>
        <Button
          aria-label={copy('选择时间范围', 'Choose time range')}
          className={styles.trigger}
          disabled={disabled}
          icon={<CalendarIcon size={18} />}
          iconPosition="before"
          type="button">
          <span className={styles.triggerLabel}>{triggerText}</span>
          <ChevronDown aria-hidden size={16} />
        </Button>
      </PopoverTrigger>
      <PopoverSurface
        aria-label={copy('时间范围', 'Time range')}
        className={styles.surface}
        style={showCustom ? undefined : { width: 180 }}>
        <div
          className={styles.layout}
          style={showCustom ? undefined : { gridTemplateColumns: '1fr' }}>
          <div
            aria-label={copy('快捷时间范围', 'Quick time ranges')}
            className={styles.presets}
            role="group">
            {presets.map(preset => (
              <Button
                key={preset}
                appearance={value.preset === preset && !showCustom ? 'primary' : 'subtle'}
                aria-pressed={value.preset === preset && !showCustom}
                className={styles.presetButton}
                type="button"
                onClick={() => choosePreset(preset)}>
                {presetLabel(preset, copy)}
              </Button>
            ))}
            {allowCustom ? (
              <Button
                appearance={showCustom ? 'primary' : 'subtle'}
                aria-pressed={showCustom}
                className={styles.presetButton}
                type="button"
                onClick={() => {
                  setShowCustom(true)
                  setError(null)
                }}>
                {copy('自定义', 'Custom')}
              </Button>
            ) : null}
          </div>
          {showCustom ? (
            <div className={styles.customPanel}>
              <Text as="h3" size={400} weight="semibold">
                {copy('自定义日期和时间', 'Custom date and time')}
              </Text>
              <div className={styles.rangeGrid}>
                <div className={styles.dateTimeFields}>
                  <Field label={copy('开始日期', 'Start date')}>
                    <Calendar
                      aria-label={copy('开始日期', 'Start date')}
                      aria-describedby={error ? errorId : undefined}
                      aria-invalid={Boolean(error)}
                      disabled={to ? { after: to } : undefined}
                      mode="single"
                      selected={from ?? undefined}
                      onSelect={(date: Date | undefined) => {
                        if (!date) return
                        setFrom(current => dateWithDatePart(current ?? date, date))
                        setError(null)
                      }}
                    />
                  </Field>
                  <Field label={copy('开始时间', 'Start time')}>
                    <Input
                      aria-describedby={error ? errorId : undefined}
                      aria-invalid={Boolean(error)}
                      step="1"
                      type="time"
                      value={timeInputValue(from)}
                      onChange={event => {
                        const time = timeFromInput(event.target.value)
                        if (!time) return
                        setFrom(current => dateWithTimePart(current ?? time, time))
                        setError(null)
                      }}
                    />
                  </Field>
                </div>
                <div className={styles.dateTimeFields}>
                  <Field label={copy('结束日期', 'End date')}>
                    <Calendar
                      aria-label={copy('结束日期', 'End date')}
                      aria-describedby={error ? errorId : undefined}
                      aria-invalid={Boolean(error)}
                      disabled={from ? { before: from, after: new Date() } : { after: new Date() }}
                      mode="single"
                      selected={to ?? undefined}
                      onSelect={(date: Date | undefined) => {
                        if (!date) return
                        setTo(current => dateWithDatePart(current ?? date, date))
                        setError(null)
                      }}
                    />
                  </Field>
                  <Field label={copy('结束时间', 'End time')}>
                    <Input
                      aria-describedby={error ? errorId : undefined}
                      aria-invalid={Boolean(error)}
                      step="1"
                      type="time"
                      value={timeInputValue(to)}
                      onChange={event => {
                        const time = timeFromInput(event.target.value)
                        if (!time) return
                        setTo(current => dateWithTimePart(current ?? time, time))
                        setError(null)
                      }}
                    />
                  </Field>
                </div>
              </div>
              {error ? (
                <Text id={errorId} aria-live="polite" className={styles.error} size={200}>
                  {errorLabel(error, maxDurationDays, copy)}
                </Text>
              ) : null}
              <div className={styles.footer}>
                <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
                  {copy('时区', 'Time zone')}:{' '}
                  {Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'}
                </Text>
                <div style={{ display: 'flex', gap: tokens.spacingHorizontalS }}>
                  <Button type="button" onClick={() => setOpen(false)}>
                    {copy('取消', 'Cancel')}
                  </Button>
                  <Button appearance="primary" type="button" onClick={applyCustom}>
                    {copy('确定', 'Apply')}
                  </Button>
                </div>
              </div>
            </div>
          ) : null}
        </div>
      </PopoverSurface>
    </Popover>
  )
}
