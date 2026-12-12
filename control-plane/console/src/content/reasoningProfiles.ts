import type { ChatReasoningEffort } from '@/api/endpoints/chat'
import type { ApigoModel } from '@/content/apigoModels'
import { presentationProtocols } from './modelProtocols'

const STANDARD_EFFORTS: ChatReasoningEffort[] = ['low', 'medium', 'high']

type ReasoningModelIdentity = Pick<ApigoModel, 'slug' | 'family' | 'protocols'>

interface ChatReasoningModelIdentity {
  slug: string
  family: string
  api_protocols?: string[] | null
  capabilities?: string[] | null
}

export function reasoningEffortsForModelIdentity(
  model: ReasoningModelIdentity
): ChatReasoningEffort[] {
  const slug = model.slug.toLowerCase()
  const family = model.family.toLowerCase()
  const protocols = new Set(model.protocols)

  if (
    family === 'openai' &&
    (protocols.has('chat.completions') || protocols.has('responses')) &&
    /^gpt-5(?:[.-]|$)/.test(slug) &&
    !slug.includes('image')
  ) {
    return STANDARD_EFFORTS
  }

  if (
    family === 'anthropic' &&
    protocols.has('messages') &&
    slug.startsWith('claude-')
  ) {
    return STANDARD_EFFORTS
  }

  if (
    family === 'google' &&
    protocols.has('generateContent') &&
    /^gemini-(?:2\.5|3(?:\.|-|$))/.test(slug)
  ) {
    if (slug.includes('3.1-flash-lite-image')) return ['high']
    if (slug.includes('3-pro-preview')) return ['low', 'high']
    return STANDARD_EFFORTS
  }

  return []
}

export function supportedReasoningEfforts(model: ApigoModel | undefined): ChatReasoningEffort[] {
  if (!model?.capabilities.includes('reasoning')) return []
  return reasoningEffortsForModelIdentity(model)
}

export function chatReasoningEfforts(
  model: ChatReasoningModelIdentity | undefined
): ChatReasoningEffort[] {
  if (!model) return []
  const efforts = reasoningEffortsForModelIdentity({
    slug: model.slug,
    family: model.family as ApigoModel['family'],
    protocols: presentationProtocols(model.api_protocols ?? [])
  })
  if (efforts.length === 0 || model.family.toLowerCase() !== 'anthropic') return efforts
  if (model.capabilities?.includes('reasoning')) return efforts

  const slug = model.slug.toLowerCase()
  const knownConfigurableClaude =
    /^claude-(?:opus|sonnet|haiku)-(?:4(?:[.-]|$)|[5-9](?:[.-]|$))/.test(slug) ||
    /^claude-fable-[5-9](?:[.-]|$)/.test(slug)
  return knownConfigurableClaude ? efforts : []
}
