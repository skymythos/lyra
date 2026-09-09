import { ProgressBar as SharedProgressBar } from '@/components/ui/progress'

interface ProgressBarProps {
  percent: number
  label: string
  valueText?: string
  tone?: 'accent' | 'success' | 'warn' | 'danger'
  className?: string
}

const TONE_COLOR: Record<
  NonNullable<ProgressBarProps['tone']>,
  'brand' | 'success' | 'warning' | 'error'
> = {
  accent: 'brand',
  success: 'success',
  warn: 'warning',
  danger: 'error'
}

export function ProgressBar({
  percent,
  label,
  valueText,
  tone = 'accent',
  className
}: ProgressBarProps) {
  const clamped = Math.max(0, Math.min(100, percent))
  const accessibleValue = valueText ?? `${Math.round(clamped)}%`

  return (
    <SharedProgressBar
      aria-label={label}
      aria-valuetext={accessibleValue}
      className={className}
      color={TONE_COLOR[tone]}
      thickness="large"
      title={`${label} · ${accessibleValue}`}
      value={clamped / 100}
    />
  )
}
