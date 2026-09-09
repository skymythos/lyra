import { apiDownload, apiGet, apiPost } from '../client'
import type { Paged } from '../types'

export type AuditOutcome = 'succeeded' | 'failed' | 'denied'

export interface AuditEntry {
  id: string
  time: string
  actor_name: string
  actor_email: string
  actor_member_id: string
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

export interface AuditPolicy {
  enabled: boolean
  retention_days: number
  max_retention_days: number
  version: number
  updated_at?: string
}

export type AuditRange = '1h' | '1d' | '7d' | 'custom'

export async function auditList(input: {
  workspace_id: string
  scope?: 'workspace' | 'self' | 'member'
  member_id?: string
  q?: string
  action?: string
  outcome?: 'all' | AuditOutcome
  range?: AuditRange
  from?: string
  to?: string
  page?: number
  page_size?: number
  actor_member_id?: string
}): Promise<Paged<AuditEntry>> {
  return apiGet('/api/v1/audit/list', input, { withWorkspace: false })
}

export async function auditExport(input: {
  workspace_id: string
  scope?: 'workspace' | 'self' | 'member'
  member_id?: string
  format: 'csv' | 'xlsx'
  q?: string
  action?: string
  outcome?: 'all' | AuditOutcome
  range?: AuditRange
  from?: string
  to?: string
  actor_member_id?: string
}): Promise<{ blob: Blob; filename: string }> {
  return apiDownload('/api/v1/audit/export', input, { withWorkspace: false })
}

export async function auditPolicyGet(workspace_id: string): Promise<AuditPolicy> {
  return apiGet('/api/v1/audit/policy/get', { workspace_id }, { withWorkspace: false })
}

export async function auditPolicyUpdate(input: {
  workspace_id: string
  enabled: boolean
  retention_days: number
}): Promise<AuditPolicy> {
  return apiPost('/api/v1/audit/policy/update', input, { withWorkspace: false })
}
