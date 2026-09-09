export type NotificationCadenceField = 'interval' | 'max_count'

export type NotificationCadenceDraftResult =
  | {
      ok: true
      intervalHours: number | null
      maxCount: number | null
    }
  | {
      ok: false
      field: NotificationCadenceField
      reason: 'not_integer' | 'out_of_range'
    }

function parseOptionalInteger(
  value: string,
  field: NotificationCadenceField,
  max: number
):
  | { ok: true; value: number | null }
  | { ok: false; field: NotificationCadenceField; reason: 'not_integer' | 'out_of_range' } {
  const normalized = value.trim()
  if (!normalized) return { ok: true, value: null }
  if (!/^\d+$/.test(normalized)) return { ok: false, field, reason: 'not_integer' }
  const parsed = Number(normalized)
  if (!Number.isSafeInteger(parsed)) return { ok: false, field, reason: 'not_integer' }
  if (parsed < 1 || parsed > max) return { ok: false, field, reason: 'out_of_range' }
  return { ok: true, value: parsed }
}

export function parseNotificationCadenceDraft(input: {
  intervalHours: string
  maxCount: string
}): NotificationCadenceDraftResult {
  const interval = parseOptionalInteger(input.intervalHours, 'interval', 168)
  if (!interval.ok) return interval
  const maxCount = parseOptionalInteger(input.maxCount, 'max_count', 30)
  if (!maxCount.ok) return maxCount
  return {
    ok: true,
    intervalHours: interval.value,
    maxCount: maxCount.value
  }
}
