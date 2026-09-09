import type { ApiKey } from '../../../api/types'

import type { LegacyApiKey } from './legacyWorkspace'

export function toLegacyKey(k: ApiKey): LegacyApiKey {
  return {
    id: k.id,
    name: k.name,
    ownerName: k.owner_name ?? '',
    memberId: k.member_id,
    billing_type: k.billing_type,
    use: k.use ?? '',
    daySpendUsd: k.day_spend_usd,
    d7SpendUsd: k.d7_spend_usd,
    d30SpendUsd: k.d30_spend_usd,
    dayLimitUsd: k.day_limit_usd ?? undefined,
    d7LimitUsd: k.d7_limit_usd ?? undefined,
    d30LimitUsd: k.d30_limit_usd ?? undefined,
    status: k.status,
    requestPrefix: k.request_prefix,
    createdAt: k.created_at,
    lastUsedAt: k.last_used_at ?? undefined,
    autoCreated: k.auto_created,
    canRevealSecret: k.can_reveal
  }
}

export function matchesApiKeySearch(key: LegacyApiKey, query: string): boolean {
  const normalizedQuery = query.trim().toLowerCase()
  if (!normalizedQuery) return true

  return [key.name, key.ownerName, key.use, key.requestPrefix].some(field =>
    (field ?? '').toLowerCase().includes(normalizedQuery)
  )
}
