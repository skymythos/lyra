import { apiGet, apiPost } from '../client'
import type {
  ModelMetricsResponse,
  TokenTrend,
  TokenTrendRange,
  UsageGuards,
  UsagePoint,
  UsageRange,
  UsageSplitRow,
  UsageSummary
} from '../types'

type UsageScope = 'workspace' | 'self' | 'member'

export async function usageSummary(input: {
  workspace_id: string
  scope?: UsageScope
  member_id?: string
  range: UsageRange
  from?: string
  to?: string
}): Promise<UsageSummary> {
  return apiGet('/api/v1/usage/summary', input, { withWorkspace: false })
}

export async function usageTrend(input: {
  workspace_id: string
  scope?: UsageScope
  member_id?: string
  range: UsageRange
  from?: string
  to?: string
  bucket: 'hour' | 'day' | 'week'
  metric: 'cost_usd' | 'requests' | 'input_tokens' | 'output_tokens'
}): Promise<{ points: UsagePoint[]; unit: string }> {
  return apiGet('/api/v1/usage/trend', input, { withWorkspace: false })
}

export async function usageTokenTrend(input: {
  workspace_id: string
  scope?: UsageScope
  member_id?: string
  range: TokenTrendRange
  from?: string
  to?: string
  model?: string
  api_key_id?: string
}): Promise<TokenTrend> {
  return apiGet('/api/v1/usage/token_trend', input, { withWorkspace: false, cache: 'no-store' })
}

export async function usageSplit(input: {
  workspace_id: string
  scope?: UsageScope
  member_id?: string
  range: UsageRange
  from?: string
  to?: string
  group_by: 'member' | 'key' | 'model'
  top?: number
  q?: string
  page?: number
  page_size?: number
}): Promise<{
  rows: UsageSplitRow[]
  total_cost_usd: number
  total?: number
  page?: number
  page_size?: number
  has_next?: boolean
}> {
  return apiGet('/api/v1/usage/split', input, { withWorkspace: false })
}

export async function usageModelMetrics(input: {
  workspace_id: string
  range: UsageRange
}): Promise<ModelMetricsResponse> {
  return apiGet('/api/v1/usage/model_metrics', input, { withWorkspace: false })
}

export async function usageGuards(workspace_id: string): Promise<UsageGuards> {
  return apiGet('/api/v1/usage/guards', { workspace_id }, { withWorkspace: false })
}

export async function usageGuardsUpdate(input: {
  workspace_id: string
  monthly_budget_usd?: number | null
  premium_model_guard_enabled?: boolean
}): Promise<UsageGuards> {
  return apiPost('/api/v1/usage/guards/update', input, { withWorkspace: false })
}
