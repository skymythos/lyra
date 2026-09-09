import { apiGet, apiPost } from '../client'
import type { ApiKey, ApiKeyStatus, BillingType, Paged, SpendLimits } from '../types'

export interface ApiKeyLimitsInput {
  day_limit_usd?: number | null
  d7_limit_usd?: number | null
  d30_limit_usd?: number | null
}

export async function apikeyList(input: {
  workspace_id: string
  q?: string
  status?: 'all' | ApiKeyStatus
  billing_type?: 'all' | BillingType
  owned_only?: boolean
  page?: number
  page_size?: number
}): Promise<Paged<ApiKey>> {
  return apiGet('/api/v1/apikey/list', input, { withWorkspace: false })
}

export async function apikeyGet(input: {
  workspace_id: string
  key_id: string
}): Promise<{ key: ApiKey }> {
  const result = await apiGet<{ key: ApiKey; full_secret?: unknown }>('/api/v1/apikey/get', input, {
    withWorkspace: false
  })
  return { key: result.key }
}

export async function apikeyReveal(input: {
  workspace_id: string
  key_id: string
}): Promise<{ full_secret: string }> {
  return apiPost('/api/v1/apikey/reveal', input, {
    withWorkspace: false,
    idempotent: false,
    cache: 'no-store'
  })
}

export async function apikeyCreate(input: {
  workspace_id: string
  name: string
  use?: string
  billing_type: BillingType
  member_id?: string
  owner_kind?: 'member' | 'workspace'
  limits?: ApiKeyLimitsInput
}): Promise<{ key: ApiKey; full_secret?: string }> {
  return apiPost('/api/v1/apikey/create', input, { withWorkspace: false })
}

export async function apikeyUpdateLimits(input: {
  workspace_id: string
  key_id: string
  limits: ApiKeyLimitsInput
}): Promise<ApiKey> {
  return apiPost('/api/v1/apikey/update_limits', input, { withWorkspace: false })
}

export async function apikeySpendLimits(input: {
  workspace_id: string
  apikey_id: string
}): Promise<SpendLimits> {
  return apiGet('/api/v1/apikey/spend_limits', input, { withWorkspace: false })
}

export async function apikeySetStatus(input: {
  workspace_id: string
  key_id: string
  status: ApiKeyStatus
}): Promise<ApiKey> {
  return apiPost('/api/v1/apikey/set_status', input, { withWorkspace: false })
}

export async function apikeyRotate(input: {
  workspace_id: string
  key_id: string
}): Promise<{ key: ApiKey; full_secret?: string; old_secret_expires_at: string }> {
  return apiPost('/api/v1/apikey/rotate', input, { withWorkspace: false })
}

export async function apikeyDelete(input: {
  workspace_id: string
  key_id: string
}): Promise<{ ok: boolean; name_reusable_at: string }> {
  return apiPost('/api/v1/apikey/delete', input, { withWorkspace: false })
}
