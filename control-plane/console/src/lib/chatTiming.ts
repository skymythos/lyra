import { normalizeIanaTimeZone } from './timeZone'

export interface ChatResponseTiming {
  firstTokenAt?: string
  firstTokenLatencyMs?: number
  completedAt?: string
  totalLatencyMs?: number
}

export interface ChatTimingPayload {
  first_token_at?: unknown
  first_token_latency_ms?: unknown
  completed_at?: unknown
  total_latency_ms?: unknown
}

function validTimestamp(value: unknown): string | undefined {
  return typeof value === 'string' && value !== '' && Number.isFinite(Date.parse(value))
    ? value
    : undefined
}

function validDuration(value: unknown): number | undefined {
  return typeof value === 'number' && Number.isFinite(value) && value >= 0 ? value : undefined
}

export function normalizeChatTimingPayload(payload: ChatTimingPayload): ChatResponseTiming | null {
  const timing: ChatResponseTiming = {}
  const firstTokenAt = validTimestamp(payload.first_token_at)
  const firstTokenLatencyMs = validDuration(payload.first_token_latency_ms)
  const completedAt = validTimestamp(payload.completed_at)
  const totalLatencyMs = validDuration(payload.total_latency_ms)
  if (firstTokenAt !== undefined) timing.firstTokenAt = firstTokenAt
  if (firstTokenLatencyMs !== undefined) timing.firstTokenLatencyMs = firstTokenLatencyMs
  if (completedAt !== undefined) timing.completedAt = completedAt
  if (totalLatencyMs !== undefined) timing.totalLatencyMs = totalLatencyMs
  return Object.keys(timing).length > 0 ? timing : null
}

export function mergeChatResponseTiming(
  current: ChatResponseTiming | null,
  next: ChatResponseTiming
): ChatResponseTiming {
  return { ...current, ...next }
}

export function isValidChatResponseTiming(value: unknown): value is ChatResponseTiming {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return false
  const timing = value as Record<string, unknown>
  return (
    [
      timing.firstTokenAt,
      timing.firstTokenLatencyMs,
      timing.completedAt,
      timing.totalLatencyMs
    ].some(field => field !== undefined) &&
    (timing.firstTokenAt === undefined || validTimestamp(timing.firstTokenAt) !== undefined) &&
    (timing.firstTokenLatencyMs === undefined ||
      validDuration(timing.firstTokenLatencyMs) !== undefined) &&
    (timing.completedAt === undefined || validTimestamp(timing.completedAt) !== undefined) &&
    (timing.totalLatencyMs === undefined || validDuration(timing.totalLatencyMs) !== undefined)
  )
}

export function formatChatTimestamp(value: string, timeZone: string): string {
  const formatter = new Intl.DateTimeFormat('en-CA', {
    timeZone: normalizeIanaTimeZone(timeZone),
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
    hourCycle: 'h23'
  })
  const parts = Object.fromEntries(
    formatter
      .formatToParts(new Date(value))
      .filter(part => part.type !== 'literal')
      .map(part => [part.type, part.value])
  )
  return `${parts.year}-${parts.month}-${parts.day} ${parts.hour}:${parts.minute}:${parts.second}`
}

export function formatChatDuration(milliseconds: number): string {
  if (milliseconds < 1000) return `${Math.round(milliseconds)} ms`
  if (milliseconds < 10_000) return `${(milliseconds / 1000).toFixed(2)} s`
  if (milliseconds < 60_000) return `${(milliseconds / 1000).toFixed(1)} s`
  const minutes = Math.floor(milliseconds / 60_000)
  const seconds = ((milliseconds % 60_000) / 1000).toFixed(1)
  return `${minutes}m ${seconds}s`
}
