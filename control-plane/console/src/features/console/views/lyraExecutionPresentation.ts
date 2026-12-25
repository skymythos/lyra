import type { LlmRequestLog, LyraAttempt, LyraExecutionSummary } from '@/api/types'
import type { CopyFn } from '@/i18n/I18nProvider'
import { formatChatDuration, formatChatTimestamp } from '@/lib/chatTiming'
import { formatPercent } from '@/lib/formatCurrency'

export function executionStatus(
  status: string,
  copy: CopyFn
): { label: string; color: 'success' | 'danger' | 'warning' | 'subtle' } {
  switch (status.toLowerCase()) {
    case 'completed':
    case 'succeeded':
      return { label: copy('成功', 'Succeeded'), color: 'success' }
    case 'failed':
      return { label: copy('失败', 'Failed'), color: 'danger' }
    case 'degraded':
      return { label: copy('已降级', 'Degraded'), color: 'warning' }
    case 'cancelled':
      return { label: copy('已取消', 'Cancelled'), color: 'subtle' }
    case 'running':
      return { label: copy('执行中', 'Running'), color: 'subtle' }
    default:
      return { label: status, color: 'subtle' }
  }
}

export function attemptRole(role: LyraAttempt['role'], copy: CopyFn): string {
  switch (role) {
    case 'panel':
      return copy('生成候选', 'Candidate')
    case 'synthesizer':
      return copy('合成回答', 'Synthesis')
    case 'researcher':
      return copy('研究', 'Research')
    case 'analyst':
      return copy('分析', 'Analysis')
    case 'verifier':
      return copy('核验', 'Verification')
    case 'router':
      return copy('路由选择', 'Routing')
    case 'answer':
      return copy('直接回答', 'Answer')
    default:
      return role
  }
}

function timestampNanos(value: string | null | undefined): bigint | null {
  if (typeof value !== 'string') return null
  const match = /^(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2})(?:\.(\d{1,9}))?(Z|[+-]\d{2}:\d{2})$/.exec(
    value
  )
  if (!match) return null
  const localTime = Date.parse(`${match[1]}Z`)
  const milliseconds = Date.parse(`${match[1]}${match[3]}`)
  if (
    !Number.isFinite(localTime) ||
    !Number.isFinite(milliseconds) ||
    new Date(localTime).toISOString().slice(0, 19) !== match[1]
  ) {
    return null
  }
  return BigInt(milliseconds) * 1_000_000n + BigInt((match[2] ?? '').padEnd(9, '0'))
}

function isComposition(execution: LyraExecutionSummary): boolean {
  return (
    typeof execution.mode === 'string' &&
    ['composition', 'composition_v1'].includes(execution.mode.toLowerCase())
  )
}

export function canInspectCompositionTimeline(
  execution: LyraExecutionSummary,
  calls: LlmRequestLog[]
): boolean {
  return (
    isComposition(execution) &&
    calls.length === execution.attempt_count &&
    calls.every(call => call.lyra_execution_id === execution.execution_id) &&
    calls.some(
      ({ lyra_attempt: attempt }) =>
        attempt?.status === 'succeeded' &&
        (attempt.role === 'panel' || attempt.role === 'synthesizer')
    )
  )
}

export function compositionGraph(
  execution: LyraExecutionSummary,
  calls: LlmRequestLog[],
  total: number
): { candidates: LlmRequestLog[]; synthesis: LlmRequestLog } | null {
  if (
    !isComposition(execution) ||
    typeof execution.execution_id !== 'string' ||
    !execution.execution_id.trim() ||
    execution.attempt_count !== total ||
    calls.length !== total
  ) {
    return null
  }

  const identities = new Set<string>()
  const candidates: LlmRequestLog[] = []
  let lastCandidateEnd: bigint | null = null
  let synthesis: LlmRequestLog | null = null
  let synthesisStart: bigint | null = null

  for (const call of calls) {
    if (
      !call ||
      call.lyra_execution_id !== execution.execution_id ||
      typeof call.api_key_id !== 'string' ||
      !call.api_key_id.trim() ||
      typeof call.id !== 'string' ||
      !call.id.trim()
    ) {
      return null
    }
    const identity = JSON.stringify([call.api_key_id, call.id])
    if (identities.has(identity)) return null
    identities.add(identity)

    const attempt = call.lyra_attempt
    if (!attempt) return null
    const start = timestampNanos(attempt.started_at)
    const end = timestampNanos(attempt.ended_at)
    if (start == null || end == null || start > end) return null

    if (attempt.role === 'panel') {
      if (!['succeeded', 'failed', 'cancelled'].includes(attempt.status)) return null
      candidates.push(call)
      if (lastCandidateEnd == null || end > lastCandidateEnd) lastCandidateEnd = end
    } else if (attempt.role === 'synthesizer') {
      if (synthesis || attempt.status !== 'succeeded') return null
      synthesis = call
      synthesisStart = start
    } else {
      return null
    }
  }

  if (
    !synthesis ||
    synthesisStart == null ||
    lastCandidateEnd == null ||
    candidates.length > 4 ||
    !candidates.some(call => call.lyra_attempt?.status === 'succeeded') ||
    lastCandidateEnd > synthesisStart
  ) {
    return null
  }
  return { candidates, synthesis }
}

export function attemptTimeline(calls: { lyra_attempt?: LyraAttempt }[], total: number) {
  if (!calls.length || calls.length !== total) return null
  const reference = timestampNanos(calls[0].lyra_attempt?.started_at)
  if (reference == null) return null
  const intervals: { start: number; end: number; role: LyraAttempt['role'] }[] = []
  for (const { lyra_attempt: attempt } of calls) {
    if (!attempt) return null
    const start = timestampNanos(attempt.started_at)
    const end = timestampNanos(attempt.ended_at)
    if (start == null || end == null || end < start) return null
    intervals.push({
      start: Number(start - reference),
      end: Number(end - reference),
      role: attempt.role
    })
  }
  const origin = Math.min(...intervals.map(i => i.start))
  const span = Math.max(...intervals.map(i => i.end)) - origin
  if (!span) return null
  return intervals.map(({ start, end, role }, index) => ({
    start: (start - origin) / 1_000_000,
    end: (end - origin) / 1_000_000,
    left: ((start - origin) * 100) / span,
    width: ((end - start) * 100) / span,
    parallel: intervals.some(
      (other, j) =>
        j !== index &&
        role === other.role &&
        Math.max(start, other.start) < Math.min(end, other.end)
    )
  }))
}

export function executionMode(mode: string, copy: CopyFn, compact = false): string {
  switch (mode.toLowerCase()) {
    case 'auto_v1':
    case 'auto':
      return compact ? copy('自动', 'Auto') : copy('自动模式', 'Auto mode')
    case 'composition_v1':
    case 'composition':
      return compact ? copy('组合', 'Composition') : copy('组合模式', 'Composition mode')
    default:
      return mode
  }
}

export function executionTime(value: string | null, timeZone: string, withMillis = false): string {
  if (!value || !Number.isFinite(Date.parse(value))) return '—'
  const time = formatChatTimestamp(value, timeZone)
  if (!withMillis) return time
  return `${time}.${String(new Date(value).getMilliseconds()).padStart(3, '0')}`
}

export function executionDuration(start: string, end: string | null): string {
  if (!end) return '—'
  const duration = Date.parse(end) - Date.parse(start)
  return Number.isFinite(duration) && duration >= 0 ? formatChatDuration(duration) : '—'
}

export function tokenShare(value: number, total: number): string {
  if (total <= 0 || value < 0 || value > total) return '—'
  const percent = (value / total) * 100
  if (value > 0 && percent < 0.1) return '<0.1%'
  if (value < total && percent > 99.9) return '>99.9%'
  return formatPercent(percent)
}
