import { apiGet, apiPost, resolveToast, type ToastControl } from '../client'
import type { ApiKey, ApiKeyScopeType, ApiKeyStatus, LlmRequestLog, Paged, SpendLimits } from '../types'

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
  scope_type?: 'all' | ApiKeyScopeType
  user_id?: string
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

/**
 * Reveals a plaintext secret the caller already owns. Silent by default:
 * the drawer shows the secret inline and toasts would only obscure it.
 */
export async function apikeyReveal(
  input: { key_id: string },
  toast: ToastControl = false
): Promise<{ full_secret: string }> {
  return apiPost('/api/v1/apikey/reveal', input, {
    idempotent: false,
    cache: 'no-store',
    toast: resolveToast(toast, { success: { zh: '密钥已显示', en: 'API key revealed' } })
  })
}

export async function apikeyCreate(input: {
  name: string
  use?: string
  user_id?: string
  limits?: ApiKeyLimitsInput
}, toast?: ToastControl): Promise<{ key: ApiKey; full_secret?: string }> {
  return apiPost('/api/v1/apikey/create', input, {
    toast: resolveToast(toast, { success: { zh: 'API Key 已创建', en: 'API key created' } })
  })
}

/** Soft-deletes any existing personal key for the member and issues a replacement. */
export async function apikeyReassign(input: {
  user_id: string
}, toast?: ToastControl): Promise<{ key: ApiKey; full_secret?: string }> {
  return apiPost('/api/v1/apikey/reassign', input, {
    toast: resolveToast(toast, { success: { zh: '个人 API Key 已重新分配', en: 'Personal API key reassigned' } })
  })
}

export async function apikeyUpdateLimits(input: {
  key_id: string
  limits: ApiKeyLimitsInput
}, toast?: ToastControl): Promise<ApiKey> {
  return apiPost('/api/v1/apikey/update_limits', input, {
    toast: resolveToast(toast, { success: { zh: '限额已更新', en: 'Limits updated' } })
  })
}

export async function apikeySpendLimits(input: { apikey_id: string }): Promise<SpendLimits> {
  return apiGet('/api/v1/apikey/spend_limits', input, {})
}

export async function apikeySetStatus(input: {
  key_id: string
  status: ApiKeyStatus
}, toast?: ToastControl): Promise<ApiKey> {
  return apiPost('/api/v1/apikey/set_status', input, {
    toast: resolveToast(toast, {
      success:
        input.status === 'active'
          ? { zh: '密钥已启用', en: 'API key enabled' }
          : { zh: '密钥已停用', en: 'API key disabled' }
    })
  })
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
}, toast?: ToastControl): Promise<{ key: ApiKey; full_secret?: string; old_secret_expires_at: string }> {
  return apiPost('/api/v1/apikey/rotate', input, {
    toast: resolveToast(toast, { success: { zh: '密钥已轮换', en: 'API key rotated' } })
  })
}

export async function apikeyDelete(input: {
  key_id: string
}, toast?: ToastControl): Promise<{ ok: boolean; name_reusable_at: string }> {
  return apiPost('/api/v1/apikey/delete', input, {
    toast: resolveToast(toast, { success: { zh: '密钥已删除', en: 'API key deleted' } })
  })
}
