import type { WorkspaceSupplyOffer } from '@/api/endpoints/workspaceSupply'

/** Matches the non-negative decimal subset accepted by the supply API. */
export function isSupplyPrice(value: string): boolean {
  return value.length <= 128 && /^(?:0|[1-9]\d*)(?:\.\d+)?$/.test(value)
}

export function flatRetailClearIssue(offers: WorkspaceSupplyOffer[], draft: string | null | undefined): 'required' | 'unknown' | null {
  if (draft !== null) return null
  if (offers.some(offer => offer.cache_write_pricing_contract === 'flat_total_v1')) return 'required'
  if (offers.some(offer => offer.cache_write_pricing_contract === undefined)) return 'unknown'
  return null
}

export function flatRetailEdit(value: string | null | undefined, touched: boolean): string | null | undefined {
  return touched ? value : undefined
}

export function decisionModelIssue(input: {
  offers: WorkspaceSupplyOffer[]
  modalities: string[]
  outputPrice: string
  cacheWritePrice: string | null | undefined
}): 'text' | 'output' | 'write' | null {
  const protocols = input.offers.flatMap(offer => offer.protocols ?? [])
  if (!protocols.some(protocol => protocol === 'openai_decisions' || protocol === 'typesafe_systemone')) return null
  if (!input.modalities.includes('text')) return 'text'
  if (!/^0(?:\.0+)?$/.test(input.outputPrice)) return 'output'
  if (protocols.includes('openai_decisions') && input.cacheWritePrice == null) return 'write'
  return null
}
