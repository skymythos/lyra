import { apiDownload, apiGet } from '../client'
import type { Paged } from '../types'

export type AuditOutcome = 'succeeded' | 'failed' | 'denied'

export interface AuditEntry {
  id: string
  time: string
  actor_name: string
  actor_email: string
  actor_user_id: string
  actor_role: string
  action: string
  target_type: string
  target_id: string
  target_name: string
  outcome: AuditOutcome
  business_code: number
  trace_id: string
  source_ip: string
  user_agent: string
  attributes: Record<string, unknown>
}

export type AuditRange = '1h' | '1d' | '7d' | 'custom'

export async function auditList(input: {
  scope?: 'instance' | 'self' | 'user'
  user_id?: string
  q?: string
  action?: string
  outcome?: 'all' | AuditOutcome
  range?: AuditRange
  from?: string
  to?: string
  page?: number
  page_size?: number
  actor_user_id?: string
}): Promise<Paged<AuditEntry>> {
  return apiGet('/api/v1/audit/list', input, {})
}

export async function auditExport(input: {
  scope?: 'instance' | 'self' | 'user'
  user_id?: string
  format: 'csv' | 'xlsx'
  q?: string
  action?: string
  outcome?: 'all' | AuditOutcome
  range?: AuditRange
  from?: string
  to?: string
  actor_user_id?: string
}): Promise<{ blob: Blob; filename: string }> {
  return apiDownload('/api/v1/audit/export', input, {})
}
