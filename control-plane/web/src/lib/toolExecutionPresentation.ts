import type { ManagedToolExecution, ManagedToolFacts } from '@/api/types'

export interface ToolExecutionRow extends ManagedToolExecution {
  tool_type: string
}

export function toolExecutionRows(facts: ManagedToolFacts | null): ToolExecutionRow[] {
  return (facts?.entries ?? []).flatMap(entry =>
    (entry.executions ?? []).map(execution => ({
      tool_type: entry.tool_type,
      sequence: execution.sequence,
      status: execution.status,
      started_at: execution.started_at,
      duration_ms: execution.duration_ms,
      ...(execution.result_count === undefined ? {} : { result_count: execution.result_count }),
      ...(execution.error_code ? { error_code: execution.error_code } : {})
    }))
  )
}

export function toolAttemptCount(facts: ManagedToolFacts | null): number {
  const rows = toolExecutionRows(facts)
  if (rows.length > 0) {
    return rows.filter(row => row.status === 'succeeded' || row.status === 'failed').length
  }
  return (facts?.entries ?? [])
    .flatMap(entry => entry.provider_attempts ?? [])
    .reduce((sum, attempt) => sum + attempt.attempted_count, 0)
}

export function toolSucceededCount(facts: ManagedToolFacts | null): number {
  const rows = toolExecutionRows(facts)
  if (rows.length > 0) return rows.filter(row => row.status === 'succeeded').length
  return (facts?.entries ?? [])
    .flatMap(entry => entry.provider_attempts ?? [])
    .reduce((sum, attempt) => sum + attempt.succeeded_count, 0)
}

export function formatToolExecutionMetadataJson(facts: ManagedToolFacts | null): string {
  if (!facts || toolExecutionRows(facts).length === 0) return ''
  return JSON.stringify(
    {
      version: facts.version,
      entries: facts.entries.map(entry => ({
        tool_type: entry.tool_type,
        model_call_count: entry.model_call_count,
        executions: (entry.executions ?? []).map(execution => ({
          sequence: execution.sequence,
          status: execution.status,
          started_at: execution.started_at,
          duration_ms: execution.duration_ms,
          ...(execution.result_count === undefined ? {} : { result_count: execution.result_count }),
          ...(execution.error_code ? { error_code: execution.error_code } : {})
        }))
      }))
    },
    null,
    2
  )
}
