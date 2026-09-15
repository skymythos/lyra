import { apiGet, apiPost, resolveToast, type ToastControl } from '../client'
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

type UsageScope = 'instance' | 'self' | 'user'

export async function usageSummary(input: {
  scope?: UsageScope
  user_id?: string
  range: UsageRange
  from?: string
  to?: string
}): Promise<UsageSummary> {
  return apiGet('/api/v1/usage/summary', input, {})
}

export async function usageTrend(input: {
  scope?: UsageScope
  user_id?: string
  range: UsageRange
  from?: string
  to?: string
  bucket: 'hour' | 'day' | 'week'
  metric: 'cost_usd' | 'requests' | 'input_tokens' | 'output_tokens'
}): Promise<{ points: UsagePoint[]; unit: string }> {
  return apiGet('/api/v1/usage/trend', input, {})
}

export async function usageTokenTrend(input: {
  scope?: UsageScope
  user_id?: string
  range: TokenTrendRange
  from?: string
  to?: string
  model?: string
  api_key_id?: string
}): Promise<TokenTrend> {
  return apiGet('/api/v1/usage/token_trend', input, { cache: 'no-store' })
}

export async function usageSplit(input: {
  scope?: UsageScope
  user_id?: string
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
  return apiGet('/api/v1/usage/split', input, {})
}

export async function usageModelMetrics(input: {
  range: UsageRange
}): Promise<ModelMetricsResponse> {
  return apiGet('/api/v1/usage/model_metrics', input, {})
}

export async function usageGuards(): Promise<UsageGuards> {
  return apiGet('/api/v1/usage/guards', {})
}

export async function usageGuardsUpdate(input: {
  monthly_budget_usd?: number | null
  premium_model_guard_enabled?: boolean
}, toast?: ToastControl): Promise<UsageGuards> {
  return apiPost('/api/v1/usage/guards/update', input, {
    toast: resolveToast(toast, { success: { zh: '设置已保存', en: 'Settings saved' } })
  })
}
