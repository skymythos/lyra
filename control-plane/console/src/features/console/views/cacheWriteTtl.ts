import { isSupplyPrice } from './decisionValidation'
import type { WorkspaceSupplyOffer } from '@/api/endpoints/workspaceSupply'

export const cacheWriteTtls = ['5m', '1h', '30m', '12h'] as const
export type CacheWriteTtl = typeof cacheWriteTtls[number]
export type TtlPurchasePrices = Partial<Record<`cache_write_${CacheWriteTtl}_price`, string | null>>
export type TtlRetailPrices = Partial<Record<`employee_cache_write_${CacheWriteTtl}_price`, string | null>>

export function ttlRetailClearUnsafe(offers: WorkspaceSupplyOffer[], ttl: CacheWriteTtl): boolean {
  return offers.some(offer => {
    if (offer.cache_write_pricing_contract === undefined) return true
    if (offer.cache_write_pricing_contract === '' || offer.cache_write_pricing_contract === 'flat_total_v1') return false
    if (offer.cache_write_pricing_contract !== 'ttl_split_v1') return true
    const required = requiredCacheWriteTtls(offer.protocols ?? [])
    return required === null || required.includes(ttl)
  })
}

export function requiredCacheWriteTtls(protocols: readonly string[]): CacheWriteTtl[] | null {
  if (protocols.includes('openai_chat_completions')) return null
  const values: CacheWriteTtl[] = []
  if (protocols.includes('anthropic_messages')) values.push('5m', '1h')
  if (protocols.includes('openai_responses')) values.push('30m', '12h')
  return values.length ? values : null
}

export function ttlPricesValid(protocols: readonly string[], purchase: TtlPurchasePrices, retail: TtlRetailPrices): boolean {
  const required = requiredCacheWriteTtls(protocols)
  return required !== null && required.every(ttl => {
    const purchasePrice = purchase[`cache_write_${ttl}_price`]
    const retailPrice = retail[`employee_cache_write_${ttl}_price`]
    return purchasePrice != null && retailPrice != null && isSupplyPrice(purchasePrice) && isSupplyPrice(retailPrice)
  })
}
