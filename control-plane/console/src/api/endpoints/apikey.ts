import { apiGet, apiPost } from '../client'
import type { ApiKey, ApiKeyStatus, LlmRequestLog, Paged, SpendLimits } from '../types'

export interface ApiKeyLimitsInput {
  day_limit_usd?: number | null
  d7_limit_usd?: number | null
  d30_limit_usd?: number | null
}

export interface ApiKeyAvailableModel {
  id: string
  protocols: string[]
}

export async function apikeyList(input: {
  q?: string
  status?: 'all' | ApiKeyStatus
  owned_only?: boolean
  page?: number
  page_size?: number
}): Promise<Paged<ApiKey>> {
  return apiGet('/api/v1/apikey/list', input, {})
}

/** Returns the caller's single fixed key. The server derives platform scope from the session. */
export async function apikeyPersonal(): Promise<{ key: ApiKey }> {
  return apiGet('/api/v1/apikey/personal', {}, { cache: 'no-store' })
}

export async function apikeyGet(input: { key_id: string }): Promise<{ key: ApiKey }> {
  const result = await apiGet<{ key: ApiKey; full_secret?: unknown }>(
    '/api/v1/apikey/get',
    input,
    {}
  )
  return { key: result.key }
}

export async function apikeyReveal(input: { key_id: string }): Promise<{ full_secret: string }> {
  return apiPost('/api/v1/apikey/reveal', input, {
    idempotent: false,
    cache: 'no-store'
  })
}

export async function apikeyCreate(input: {
  name: string
  use?: string
  user_id?: string
  limits?: ApiKeyLimitsInput
}): Promise<{ key: ApiKey; full_secret?: string }> {
  return apiPost('/api/v1/apikey/create', input, {})
}

export async function apikeyUpdateLimits(input: {
  key_id: string
  limits: ApiKeyLimitsInput
}): Promise<ApiKey> {
  return apiPost('/api/v1/apikey/update_limits', input, {})
}

export async function apikeySpendLimits(input: { apikey_id: string }): Promise<SpendLimits> {
  return apiGet('/api/v1/apikey/spend_limits', input, {})
}

export async function apikeySetStatus(input: {
  key_id: string
  status: ApiKeyStatus
}): Promise<ApiKey> {
  return apiPost('/api/v1/apikey/set_status', input, {})
}

/** Reads the latest calls for one key. Platform scope is resolved server-side. */
export async function apikeyRecentLogs(input: {
  key_id: string
  scope?: 'workspace' | 'self'
  page?: number
  page_size?: number
}): Promise<Paged<LlmRequestLog>> {
  return apiGet(
    '/api/v1/logs/list',
    {
      key_id: input.key_id,
      scope: input.scope,
      time: '7d',
      page: input.page ?? 1,
      page_size: input.page_size ?? 5
    },
    { cache: 'no-store' }
  )
}

/** Lists models permitted for a fixed key without exposing provider credentials or pricing. */
export async function apikeyModels(input: {
  key_id: string
}): Promise<{ items: ApiKeyAvailableModel[] }> {
  return apiGet('/api/v1/apikey/models', input, { cache: 'no-store' })
}

export async function apikeyRotate(input: {
  key_id: string
}): Promise<{ key: ApiKey; full_secret?: string; old_secret_expires_at: string }> {
  return apiPost('/api/v1/apikey/rotate', input, {})
}

export async function apikeyDelete(input: {
  key_id: string
}): Promise<{ ok: boolean; name_reusable_at: string }> {
  return apiPost('/api/v1/apikey/delete', input, {})
}
