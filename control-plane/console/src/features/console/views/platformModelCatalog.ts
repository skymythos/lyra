import type { PlatformModel } from '@/api/endpoints/workspaceSupply'
import { normalizeModalities } from './modelModalities'

/** Declared context window wins; otherwise fall back to the offers' input limit. */
export function effectiveContextWindow(model: PlatformModel): number {
  return model.context_window && model.context_window > 0
    ? model.context_window
    : model.max_input_tokens
}

export const protocolNames: Record<string, string> = {
  openai_chat_completions: 'chat.completions',
  openai_responses: 'responses',
  openai_embeddings: 'embeddings',
  anthropic_messages: 'messages',
  gemini_generate_content: 'generateContent'
}

export type PriceKey =
  'employee_input_price' | 'employee_output_price' | 'employee_cached_input_price'
export type CatalogSort = 'id' | PriceKey

export function compareDecimal(a: string, b: string): number {
  const parts = (value: string) => {
    const [whole, fraction = ''] = value.split('.')
    return [whole.replace(/^0+(?=\d)/, ''), fraction] as const
  }
  const [ai, af] = parts(a)
  const [bi, bf] = parts(b)
  if (ai.length !== bi.length) return ai.length - bi.length
  if (ai !== bi) return ai < bi ? -1 : 1
  const size = Math.max(af.length, bf.length)
  const left = af.padEnd(size, '0')
  const right = bf.padEnd(size, '0')
  return left === right ? 0 : left < right ? -1 : 1
}

export function priceLabel(value: string): string {
  if (!/^\d+(\.\d+)?$/.test(value)) return '—'
  const [whole, fraction = ''] = value.split('.')
  return `$${whole}.${fraction.replace(/0+$/, '').padEnd(2, '0')}`
}

export function filterCatalog(
  models: PlatformModel[],
  filters: {
    search: string
    providers: string[]
    protocols: string[]
    modalities: string[]
    minInput: number
    sort: CatalogSort
    descending: boolean
  }
): PlatformModel[] {
  const term = filters.search.trim().toLowerCase()
  return models
    .filter(
      model =>
        (!term ||
          [
            model.id,
            model.display_name,
            ...model.providers.map(provider => provider.name),
            ...model.protocols.map(protocol => protocolNames[protocol] ?? protocol)
          ].some(
            v => v.toLowerCase().includes(term)
          )) &&
        (!filters.providers.length || model.providers.some(provider => filters.providers.includes(provider.id))) &&
        (!filters.protocols.length || model.protocols.some(protocol => filters.protocols.includes(protocol))) &&
        (!filters.modalities.length ||
          normalizeModalities(model.modalities).some(modality => filters.modalities.includes(modality))) &&
        (!filters.minInput || effectiveContextWindow(model) >= filters.minInput)
    )
    .sort((a, b) => {
      const result =
        filters.sort === 'id'
          ? a.id.localeCompare(b.id)
          : compareDecimal(a[filters.sort], b[filters.sort])
      return (filters.descending ? -1 : 1) * result || a.id.localeCompare(b.id)
    })
}
