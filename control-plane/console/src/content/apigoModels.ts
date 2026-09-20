import type { BillingUnit } from '@/api/types'

export type ModelCapability =
  | 'text'
  | 'reasoning'
  | 'vision'
  | 'audio'
  | 'video'
  | 'tools'
  | 'json'
  | 'long-context'
  | 'embedding'
  | 'cached'

/**
 * API protocols expressed as the actual endpoint shape. Models surface one or
 * more of these through the ApiGo gateway:
 *   chat.completions  — OpenAI /v1/chat/completions
 *   responses         — OpenAI /v1/responses (newer stateful API)
 *   messages          — Anthropic /v1/messages
 *   generateContent   — Google Gemini /v1beta/models/{m}:generateContent
 *   embeddings        — /v1/embeddings
 */
export type ApiProtocol =
  'chat.completions' | 'responses' | 'messages' | 'generateContent' | 'embeddings'

export type ModelFamily = string

const MODEL_FAMILY_PRESENTATION_ALIASES: Readonly<Record<string, string>> = {
  'Zhipu AI': 'Zhipu',
  ZhipuAI: 'Zhipu',
  Doubao: 'ByteDance',
  Apigo: 'ApiGo',
  APIGO: 'ApiGo'
}

export function resolveModelFamilyPresentationKey(family: ModelFamily): ModelFamily {
  return MODEL_FAMILY_PRESENTATION_ALIASES[family] ?? family
}

export type ProviderType =
  | 'OpenAI'
  | 'Azure OpenAI'
  | 'Anthropic'
  | 'AWS Bedrock'
  | 'Vertex AI'
  | 'Aliyun Bailian'
  | 'Volcengine Ark'
  | 'DeepSeek'
  | 'Moonshot'
  | 'ZhipuAI'
  | 'MiniMax'
  | 'Grok'
  | 'Other'

export type ModelStatus = 'live' | 'preview' | 'beta'

export interface PriceItem {
  id: string
  label: { zh: string; en: string }
  description: { zh: string; en: string }
  price: number
  unit: string // '/1M', '/1K req', etc.
}

export interface ModelPricingHeadline {
  inputUsdPer1M: number
  outputUsdPer1M: number
  cachedInputUsdPer1M?: number
  baseInputUsdPer1M?: number
  baseOutputUsdPer1M?: number
}

// Unlike the model-level headline used by the catalog table, a time-range
// headline must preserve the API's omitted fields. An omitted rate is unknown,
// never a browser-invented free ($0) rate.
export interface TimeRangePricingHeadline {
  inputUsdPer1M?: number
  outputUsdPer1M?: number
  cachedInputUsdPer1M?: number
  baseInputUsdPer1M?: number
  baseOutputUsdPer1M?: number
}

export interface TimeRangePrice {
  rangeGroupId: string
  name: string
  weekdays: number[]
  startMinute: number
  endMinute: number
  // A matched time range is a complete replacement price. Its absent fields
  // remain absent here; callers must not merge in the default.
  pricing: TimeRangePricingHeadline
  priceItems: PriceItem[]
}

export interface ApigoModel {
  slug: string
  family: ModelFamily
  protocols: ApiProtocol[]
  providerTypes: ProviderType[]
  tagline: { zh: string; en: string }
  description: string
  contextWindow: number
  billingUnit: BillingUnit
  pricing: ModelPricingHeadline
  priceItems: PriceItem[]
  timeRangePrices?: TimeRangePrice[]
  pricingTimeZone?: string
  capabilities: ModelCapability[]
  modalityInput: string[]
  modalityOutput: string[]
  status: ModelStatus
}

export function modelDetailPath(slug: string): string {
  return `/models/${encodeURIComponent(slug)}`
}

export const API_PROTOCOLS: ApiProtocol[] = [
  'chat.completions',
  'responses',
  'messages',
  'generateContent',
  'embeddings'
]

export const PROVIDER_TYPES: ProviderType[] = [
  'OpenAI',
  'Azure OpenAI',
  'Anthropic',
  'AWS Bedrock',
  'Vertex AI',
  'Aliyun Bailian',
  'Volcengine Ark',
  'DeepSeek',
  'Moonshot',
  'ZhipuAI',
  'MiniMax',
  'Grok',
  'Other'
]

export const CONTEXT_STEPS = [
  { id: 'any', label: 'Any', min: 0 },
  { id: '16k', label: '16K', min: 16_000 },
  { id: '64k', label: '64K', min: 64_000 },
  { id: '128k', label: '128K', min: 128_000 },
  { id: '256k', label: '256K', min: 256_000 },
  { id: '1m', label: '1M', min: 1_000_000 }
] as const

export type ContextStepId = (typeof CONTEXT_STEPS)[number]['id']

export function getCapabilityLabel(
  capability: ModelCapability,
  locale: 'zh' | 'en' = 'zh'
): string {
  const labels: Record<ModelCapability, { zh: string; en: string }> = {
    text: { zh: '文本', en: 'Text' },
    reasoning: { zh: '推理', en: 'Reasoning' },
    vision: { zh: '视觉', en: 'Vision' },
    audio: { zh: '音频', en: 'Audio' },
    video: { zh: '视频', en: 'Video' },
    tools: { zh: '工具调用', en: 'Tool use' },
    json: { zh: 'JSON 模式', en: 'JSON mode' },
    'long-context': { zh: '长上下文', en: 'Long context' },
    embedding: { zh: '嵌入', en: 'Embedding' },
    cached: { zh: '缓存', en: 'Cache' }
  }
  return labels[capability][locale]
}

export function formatContextWindow(tokens: number): string {
  if (tokens >= 1_000_000) return `${(tokens / 1_000_000).toFixed(0)}M`
  if (tokens >= 1_000) return `${(tokens / 1000).toFixed(0)}K`
  return `${tokens}`
}

// ───── logo & colour lookup ────────────────────────────────────────────

export const FAMILY_LOGO: Record<ModelFamily, string | null> = {
  OpenAI: '/images/llm/openai.svg',
  Anthropic: '/images/llm/anthropic.svg',
  Google: '/images/llm/gemini-color.svg',
  DeepSeek: '/images/llm/deepseek-color.svg',
  Qwen: '/images/llm/qwen-color.svg',
  Alibaba: '/images/llm/qwen-color.svg',
  Zhipu: '/images/llm/zai.svg',
  xAI: '/images/llm/grok.svg',
  Moonshot: '/images/llm/kimi.svg',
  MiniMax: '/images/llm/minimax-color.svg',
  ByteDance: '/images/llm/doubao-color.svg',
  ApiGo: '/images/llm/vohu.png'
}

export const PROVIDER_LOGO: Partial<Record<ProviderType, string | null>> = {
  OpenAI: '/images/llm/openai.svg',
  'Azure OpenAI': null,
  Anthropic: '/images/llm/anthropic.svg',
  'AWS Bedrock': null,
  'Vertex AI': null,
  'Aliyun Bailian': null,
  'Volcengine Ark': null,
  DeepSeek: '/images/llm/deepseek-color.svg',
  Moonshot: '/images/llm/kimi.svg',
  ZhipuAI: '/images/llm/zai.svg',
  MiniMax: '/images/llm/minimax-color.svg',
  Grok: '/images/llm/grok.svg',
  Other: null
}

export const PROTOCOL_BRAND: Record<ApiProtocol, string | null> = {
  'chat.completions': '/images/llm/openai.svg',
  responses: '/images/llm/openai.svg',
  messages: '/images/llm/anthropic.svg',
  generateContent: '/images/llm/gemini-color.svg',
  embeddings: null
}

export const PROVIDER_DOT: Record<ProviderType, string> = {
  OpenAI: '#10A37F',
  'Azure OpenAI': '#0078D4',
  Anthropic: '#D97757',
  'AWS Bedrock': '#FF9900',
  'Vertex AI': '#4285F4',
  'Aliyun Bailian': '#FF6A00',
  'Volcengine Ark': '#1A73E8',
  DeepSeek: '#4D6BFE',
  Moonshot: '#2F3036',
  ZhipuAI: '#3859FF',
  MiniMax: '#F23F5D',
  Grok: '#111111',
  Other: '#9CA3AF'
}

export const PROTOCOL_LABEL: Record<ApiProtocol, string> = {
  'chat.completions': 'OpenAI-compatible',
  responses: 'OpenAI · Responses',
  messages: 'Anthropic Messages',
  generateContent: 'Gemini generateContent',
  embeddings: 'Embeddings API'
}
