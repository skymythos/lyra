// Console endpoints: API keys, billing records, usage, and logs.
import { apiGet } from '../client'
import type { BillingUsageRecord, Paged } from '../types'

export * from './apikey'
export * from './usage'
export * from './llmHealth'

export async function billingRecords(input: {
  period: 'day' | 'month'
  from: string
  to: string
  page?: number
  page_size?: number
}): Promise<Paged<BillingUsageRecord>> {
  return apiGet('/api/v1/billing/records', input, {})
}

type LogListOptions = {
  page?: number
  page_size?: number
  scope?: 'instance' | 'self' | 'user'
}

type LogListFilters = {
  view?: 'grouped'
  user_id?: string
  q?: string
  status?: 'all' | 'ok' | 'fail'
  key_id?: string
  model?: string
  time?: '1h' | '24h' | '7d' | 'custom'
  from?: string
  to?: string
}

export async function logsList(
  input: LogListOptions & (LogListFilters | { view: 'lyra_calls'; execution_id: string }),
  signal?: AbortSignal
): Promise<Paged<import('../types').LlmRequestLog>> {
  return apiGet('/api/v1/logs/list', input, { signal })
}

export async function logsDetail(
  input: {
    scope?: 'instance' | 'self' | 'user'
    user_id?: string
    request_id: string
    key_id?: string
  },
  signal?: AbortSignal
): Promise<import('../types').LlmRequestLogDetail> {
  return apiGet('/api/v1/logs/detail', input, { signal })
}
