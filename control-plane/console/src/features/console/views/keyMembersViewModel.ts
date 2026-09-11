import type { SpendLimits } from '@/api/types'

export interface LimitEditorValues {
  day: string
  week: string
  month: string
}

export function limitsToEditorValues(limits: SpendLimits): LimitEditorValues {
  const byDays = new Map(limits.periods.map(period => [period.period_days, period.limit_usd]))
  return {
    day: byDays.get(1) ?? '',
    week: byDays.get(7) ?? '',
    month: byDays.get(30) ?? ''
  }
}

export function editorValuesToLimitPayload(values: LimitEditorValues): {
  day_limit_usd: string | null
  d7_limit_usd: string | null
  d30_limit_usd: string | null
} {
  return {
    day_limit_usd: values.day.trim() || null,
    d7_limit_usd: values.week.trim() || null,
    d30_limit_usd: values.month.trim() || null
  }
}

export function fixedKeyPolicy(canReveal: boolean | undefined, isAdmin: boolean) {
  return {
    canReveal: canReveal === true,
    canEditLimits: isAdmin,
    canSetStatus: isAdmin,
    canCreate: false,
    canDelete: false,
    canRotate: false
  }
}
