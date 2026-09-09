// Adapts the platform catalog API shape (CatalogModel) into the rich ApigoModel
// shape the public model pages render. The platform is the source of truth; this
// preserves Platform family and derives only protocols, provider types and
// capabilities that the API doesn't model 1:1.
import type { CatalogModel } from '@/api/types'
import {
  resolveModelFamilyPresentationKey,
  type ApiProtocol,
  type ApigoModel,
  type ModelCapability,
  type ModelPricingHeadline,
  type ModelStatus,
  type PriceItem,
  type ProviderType,
  type TimeRangePricingHeadline
} from './apigoModels'
import { presentationProtocols } from './modelProtocols'
import { reasoningEffortsForModelIdentity } from './reasoningProfiles'

const FAMILY_PROVIDER_TYPE: Record<string, ProviderType> = {
  OpenAI: 'OpenAI',
  Anthropic: 'Anthropic',
  Google: 'Vertex AI',
  DeepSeek: 'DeepSeek',
  Alibaba: 'Aliyun Bailian',
  Zhipu: 'ZhipuAI',
  xAI: 'Grok',
  Moonshot: 'Moonshot',
  MiniMax: 'MiniMax',
  ByteDance: 'Volcengine Ark'
}

function deriveProtocols(endpoints: string[] | undefined): ApiProtocol[] {
  const out = new Set<ApiProtocol>()
  for (const e of endpoints ?? []) {
    if (e.includes('chat/completions')) out.add('chat.completions')
    else if (e.includes('responses')) out.add('responses')
    else if (e.includes('messages')) out.add('messages')
    else if (e.includes('generateContent')) out.add('generateContent')
    else if (e.includes('embeddings')) out.add('embeddings')
  }
  return [...out]
}

function modelProtocols(model: CatalogModel): ApiProtocol[] {
  if (model.api_protocols !== undefined) return presentationProtocols(model.api_protocols)
  return deriveProtocols(model.endpoints)
}

const CAPABILITY_SET: ReadonlySet<string> = new Set<ModelCapability>([
  'text',
  'reasoning',
  'vision',
  'audio',
  'video',
  'tools',
  'json',
  'long-context',
  'embedding',
  'cached'
])

function deriveCapabilities(m: CatalogModel): ModelCapability[] {
  const caps = new Set<ModelCapability>()
  // Explicit tags that happen to be capability values.
  for (const t of m.tags ?? []) {
    const lc = t.toLowerCase()
    if (CAPABILITY_SET.has(lc)) caps.add(lc as ModelCapability)
  }
  for (const c of m.capabilities ?? []) {
    if (CAPABILITY_SET.has(c)) caps.add(c as ModelCapability)
  }
  // The live catalog currently exposes configurable thinking through its
  // billing breakdown even when the top-level capabilities array is empty.
  // Treat that explicit price dimension as a capability signal so Chat can
  // offer the unified reasoning control for Claude and Gemini models.
  const protocols = modelProtocols(m)
  if (
    (m.price_items ?? []).some(
      item => item.id === 'thoughts' || item.tags?.some(tag => tag.toLowerCase() === 'reasoning')
    ) &&
    reasoningEffortsForModelIdentity({
      slug: m.slug,
      family: m.family,
      protocols
    }).length > 0
  ) {
    caps.add('reasoning')
  }
  // Derived from modality / context / endpoints.
  if (m.modality_output?.includes('text')) caps.add('text')
  if (m.modality_input?.includes('image')) caps.add('vision')
  if (m.modality_input?.includes('audio') || m.modality_output?.includes('audio')) caps.add('audio')
  if (m.modality_output?.includes('video')) caps.add('video')
  if ((m.context_window ?? 0) >= 200_000) caps.add('long-context')
  if (protocols.includes('embeddings')) caps.add('embedding')
  if ((m.pricing_headline?.cached_input_usd_per_1m ?? 0) > 0) caps.add('cached')
  return [...caps]
}

const PRICE_LABELS: Record<string, { zh: string; en: string }> = {
  input: { zh: '输入 Tokens', en: 'Input tokens' },
  output: { zh: '输出 Tokens', en: 'Output tokens' },
  cache_read: { zh: '缓存命中', en: 'Cache read' },
  cached_input: { zh: '缓存输入', en: 'Cached input' },
  cache_write: { zh: '缓存写入', en: 'Cache write' },
  cache_write_above_threshold: {
    zh: '缓存写入（长上下文）',
    en: 'Cache write (long context)'
  },
  cache_write_5m: { zh: '缓存写入(5m)', en: 'Cache write (5m)' },
  cache_write_1h: { zh: '缓存写入(1h)', en: 'Cache write (1h)' },
  input_audio: { zh: '音频输入', en: 'Audio input' },
  output_audio: { zh: '音频输出', en: 'Audio output' },
  thoughts: { zh: '推理 Tokens', en: 'Reasoning tokens' },
  image: { zh: '图片', en: 'Image' }
}

function mapPriceItems(items: CatalogModel['price_items']): PriceItem[] {
  return (items ?? []).map(it => ({
    id: it.id,
    label: it.label ?? PRICE_LABELS[it.id] ?? { zh: it.id, en: it.id },
    description: it.description ?? { zh: '', en: '' },
    price: it.price,
    unit: it.unit
  }))
}

function mapPricingHeadline(headline: CatalogModel['pricing_headline']): ModelPricingHeadline {
  const baseInput = headline?.input_usd_per_1m ?? 0
  const baseOutput = headline?.output_usd_per_1m ?? 0
  const discount = headline?.discount_off_percent ?? 0
  return {
    inputUsdPer1M: headline?.effective_input_usd_per_1m ?? baseInput,
    outputUsdPer1M: headline?.effective_output_usd_per_1m ?? baseOutput,
    cachedInputUsdPer1M:
      headline?.effective_cached_input_usd_per_1m ?? headline?.cached_input_usd_per_1m,
    baseInputUsdPer1M: baseInput,
    baseOutputUsdPer1M: baseOutput,
    discountOffPercent: discount > 0 ? discount : undefined
  }
}

function mapTimeRangePricingHeadline(
  headline: CatalogModel['pricing_headline']
): TimeRangePricingHeadline {
  const out: TimeRangePricingHeadline = {}
  if (headline.effective_input_usd_per_1m !== undefined) {
    out.inputUsdPer1M = headline.effective_input_usd_per_1m
  } else if (headline.input_usd_per_1m !== undefined) {
    out.inputUsdPer1M = headline.input_usd_per_1m
  }
  if (headline.effective_output_usd_per_1m !== undefined) {
    out.outputUsdPer1M = headline.effective_output_usd_per_1m
  } else if (headline.output_usd_per_1m !== undefined) {
    out.outputUsdPer1M = headline.output_usd_per_1m
  }
  if (headline.effective_cached_input_usd_per_1m !== undefined) {
    out.cachedInputUsdPer1M = headline.effective_cached_input_usd_per_1m
  } else if (headline.cached_input_usd_per_1m !== undefined) {
    out.cachedInputUsdPer1M = headline.cached_input_usd_per_1m
  }
  if (headline.input_usd_per_1m !== undefined) out.baseInputUsdPer1M = headline.input_usd_per_1m
  if (headline.output_usd_per_1m !== undefined) out.baseOutputUsdPer1M = headline.output_usd_per_1m
  if ((headline.discount_off_percent ?? 0) > 0)
    out.discountOffPercent = headline.discount_off_percent
  return out
}

function normalizeStatus(s: string): ModelStatus {
  if (s === 'preview' || s === 'beta') return s
  return 'live'
}

/** toApigoModel maps a platform CatalogModel into the page-facing ApigoModel. */
export function toApigoModel(m: CatalogModel): ApigoModel {
  const description = m.description ?? ''
  const tagline = description ? description.split(/[.。\n]/)[0].slice(0, 80) : (m.name ?? m.slug)
  const timeRangePrices = m.display_time_range_prices ?? m.time_range_prices ?? []
  return {
    slug: m.slug,
    family: m.family,
    protocols: modelProtocols(m),
    providerTypes: [FAMILY_PROVIDER_TYPE[resolveModelFamilyPresentationKey(m.family)] ?? 'Other'],
    tagline: { zh: tagline, en: tagline },
    description,
    contextWindow: m.context_window ?? 0,
    billingUnit: m.billing_unit,
    pricing: mapPricingHeadline(m.pricing_headline),
    priceItems: mapPriceItems(m.price_items),
    pricingTimeZone: m.display_time_zone ?? m.time_zone,
    timeRangePrices: timeRangePrices.map(range => ({
      rangeGroupId: range.range_group_id,
      name: range.name,
      weekdays: range.weekdays ?? [],
      startMinute: range.start_minute,
      endMinute: range.end_minute,
      // Do not merge the model-level price into this object: a matched range
      // replaces it as a whole, including its threshold pricing.
      pricing: mapTimeRangePricingHeadline(range.pricing_headline),
      priceItems: mapPriceItems(range.price_items)
    })),
    capabilities: deriveCapabilities(m),
    modalityInput: m.modality_input ?? [],
    modalityOutput: m.modality_output ?? [],
    status: normalizeStatus(m.status)
  }
}
