import { apiGet, apiSse } from '../client'
import { ApiError, ErrorCode, errorCopy, errorCopyByName, type BilingualCopy } from '../errors'
import type { PlatformModel, WorkspaceSupplyModel, WorkspaceSupplyProvider } from './workspaceSupply'

/** Model the signed-in user is authorized to chat with (GET /api/v1/chat/model/list). */
export interface ChatModel {
  slug: string
  family: string
  api_protocols: string[]
  context_window: number
  supports_vision: boolean
  supports_tools: boolean
  capabilities: string[]
  modality_input: string[]
  supported_tools: string[]
}

export interface ChatModelList {
  items: ChatModel[]
  default_slug: string
}

export function chatModelList(signal?: AbortSignal) {
  return apiGet<ChatModelList>('/api/v1/chat/model/list', {}, { cache: 'no-store', signal })
}

export interface ChatSupplyModel {
  modalities?: string[]
  protocols?: string[]
  slug: string
  name: string
  /** Logical model's original manufacturer; empty/missing means unidentified. */
  manufacturer?: string
}

export interface ChatProviderGroup {
  id: string
  name: string
  models: ChatSupplyModel[]
}

/**
 * Build the chat playground cascade from the same supply APIs as
 * /workspace/providers: every provider, then that provider's offered models.
 * Disabled/keyless providers stay in the list with an empty model column
 * because routing still requires an enabled keyed supplier.
 */
export function buildChatSupplyGroups(
  providers: WorkspaceSupplyProvider[],
  models: WorkspaceSupplyModel[]
): ChatProviderGroup[] {
  const modelsByProvider = new Map<string, ChatSupplyModel[]>()
  const providersById = new Map(providers.map(provider => [provider.id, provider]))
  for (const model of models) {
    const name = (model.display_name ?? '').trim() || model.slug
    const placed = new Set<string>()
    for (const offer of model.offers) {
      if (!offer.enabled || offer.weight <= 0 || placed.has(offer.provider_id)) continue
      placed.add(offer.provider_id)
      const list = modelsByProvider.get(offer.provider_id) ?? []
      list.push({
        slug: model.slug,
        name,
        manufacturer: model.manufacturer ?? '',
        modalities: model.modalities,
        protocols: offer.protocols?.length
          ? offer.protocols
          : providersById.get(offer.provider_id)?.protocols
      })
      modelsByProvider.set(offer.provider_id, list)
    }
  }
  return providers.map(provider => ({
    id: provider.id,
    name: provider.name,
    models:
      provider.enabled && provider.api_key_configured
        ? (modelsByProvider.get(provider.id) ?? [])
        : []
  }))
}

/**
 * Member-visible cascade built from /platform/models: the supply endpoints
 * behind buildChatSupplyGroups require the administrator role, so regular
 * accounts group the same picker from the public catalog projection. The
 * manufacturer field keeps the maker view working for members too.
 */
export function buildChatCatalogGroups(models: PlatformModel[]): ChatProviderGroup[] {
  const modelsByProvider = new Map<string, ChatSupplyModel[]>()
  for (const model of models) {
    const name = (model.display_name ?? '').trim() || model.id
    for (const provider of model.providers) {
      if (!provider.enabled) continue
      const list = modelsByProvider.get(provider.id) ?? []
      if (!list.some(item => item.slug === model.id)) {
        list.push({
          slug: model.id,
          name,
          manufacturer: model.manufacturer ?? '',
          modalities: model.modalities,
          protocols: provider.protocols ?? model.protocols
        })
      }
      modelsByProvider.set(provider.id, list)
    }
  }
  return [...modelsByProvider.entries()].map(([id, groupModels]) => ({
    id,
    name: groupModels.length ? providerNameOf(models, id) || id : id,
    models: groupModels
  }))
}

function providerNameOf(models: PlatformModel[], providerId: string): string | null {
  for (const model of models) {
    const provider = model.providers.find(item => item.id === providerId && item.enabled)
    if (provider) return provider.name
  }
  return null
}

export const LYRA_CHAT_GROUP = '__lyra__'

/** Add authorized Lyra models without inventing a supply provider. */
export function addLyraChatGroup(groups: ChatProviderGroup[], models: ChatModel[]): ChatProviderGroup[] {
  const lyra = models.filter(model => model.slug.startsWith('lyra/'))
  return lyra.length ? [...groups, { id: LYRA_CHAT_GROUP, name: 'Lyra', models: lyra.map(model => ({ slug: model.slug, name: model.slug, manufacturer: 'Lyra' })) }] : groups
}

export interface ChatSelection {
  providerId: string
  modelSlug: string
}

/** Pick the initial cascade selection: the default model's first offering provider. */
export function initialChatSelection(
  groups: ChatProviderGroup[],
  defaultSlug: string
): ChatSelection | null {
  if (defaultSlug) {
    for (const group of groups) {
      if (group.models.some(model => model.slug === defaultSlug)) {
        return { providerId: group.id, modelSlug: defaultSlug }
      }
    }
  }
  for (const group of groups) {
    if (group.models.length) return { providerId: group.id, modelSlug: group.models[0].slug }
  }
  return null
}

// ─── SSE message send ──────────────────────────────────────────────────
export interface ChatAttachment {
  filename: string
  mime_type: string
  source_mime_type: string
  representation: 'native' | 'extracted_text'
  encoding: 'base64'
  size_bytes: number
  data: string
}

export type ChatReasoningEffort = 'low' | 'medium' | 'high'

export interface ChatHistoryMessage {
  role: 'user' | 'assistant'
  content: string
  attachments?: ChatAttachment[]
}

export interface ChatMessageSendInput {
  content: string
  model_slug: string
  provider_id?: string
  history?: ChatHistoryMessage[]
  system_prompt?: string
  api_key_id?: string
  reasoning_effort?: ChatReasoningEffort
  attachments?: ChatAttachment[]
}

export interface ChatUsageEvent {
  tokens_input?: number
  tokens_output?: number
  tokens_reasoning?: number
  request_id?: string
  model?: string
}

export interface ChatStreamHandlers {
  onMeta?: (data: { request_id?: string; model?: string }) => void
  onChunk?: (delta: string) => void
  onReasoning?: (delta: string) => void
  onUsage?: (usage: ChatUsageEvent) => void
  onFinish?: (data: { finish_reason?: string }) => void
  /** SSE `error` event or a transport failure; not invoked for caller aborts. */
  onStreamError?: (error: ChatStreamError) => void
  /** Invoked exactly once when the stream ends, including after an abort. */
  onClose?: () => void
}

export interface ChatStreamError {
  /** Numeric API code for transport-level failures. */
  apiCode?: number
  /** Backend enum label (apierr.Code.String) carried by SSE `error` events. */
  codeName?: string
  /** Sanitized upstream or platform error text from the SSE payload. */
  debugMessage: string
  /** Provider HTTP status when the playground relay reached the supplier. */
  upstreamStatus?: number
}

const genericChatDebugMessages = new Set([
  'chat service is temporarily unavailable',
  'upstream stream failed',
  'chat stream error'
])

/** Title plus the supplier's returned message, when the server included one. */
export function formatChatStreamError(streamError: ChatStreamError, copy: BilingualCopy): string {
  const title =
    streamError.apiCode != null
      ? errorCopy(streamError.apiCode, copy)
      : streamError.codeName
        ? errorCopyByName(streamError.codeName, copy)
        : errorCopy(ErrorCode.INTERNAL_ERROR, copy)
  const heading =
    streamError.upstreamStatus && streamError.upstreamStatus > 0
      ? `${title} (HTTP ${streamError.upstreamStatus})`
      : title
  const detail = streamError.debugMessage.trim()
  if (!detail || genericChatDebugMessages.has(detail) || detail === title) {
    return heading
  }
  return `${heading}\n${detail}`
}

function chatStreamError(error: unknown): ChatStreamError {
  if (error instanceof ApiError) {
    return { apiCode: error.code, debugMessage: error.message }
  }
  return { debugMessage: error instanceof Error ? error.message : String(error) }
}

export async function chatMessageSend(
  input: ChatMessageSendInput,
  handlers: ChatStreamHandlers,
  signal?: AbortSignal
): Promise<void> {
  const body: Record<string, unknown> = {
    content: input.content,
    model_slug: input.model_slug
  }
  if (input.api_key_id) body.api_key_id = input.api_key_id
  if (input.provider_id) body.provider_id = input.provider_id
  if (input.history?.length) body.history = input.history
  if (input.system_prompt) body.system_prompt = input.system_prompt
  if (input.reasoning_effort) body.reasoning_effort = input.reasoning_effort
  if (input.attachments?.length) body.attachments = input.attachments

  try {
    await apiSse(
      '/api/v1/chat/message/send',
      body,
      {
        onEvent: ({ event, data }) => {
          const payload = (data ?? {}) as Record<string, unknown>
          switch (event) {
            case 'meta':
              handlers.onMeta?.(payload)
              break
            case 'chunk':
              handlers.onChunk?.(typeof payload.delta === 'string' ? payload.delta : '')
              break
            case 'reasoning':
              handlers.onReasoning?.(typeof payload.delta === 'string' ? payload.delta : '')
              break
            case 'usage':
              handlers.onUsage?.(payload)
              break
            case 'done':
              handlers.onFinish?.(payload)
              break
            case 'error':
              handlers.onStreamError?.({
                codeName: typeof payload.code === 'string' ? payload.code : undefined,
                debugMessage:
                  typeof payload.message === 'string' && payload.message
                    ? payload.message
                    : 'chat stream error',
                upstreamStatus:
                  typeof payload.upstream_status === 'number' ? payload.upstream_status : undefined
              })
              break
          }
        },
        onError: error => {
          if (signal?.aborted) return
          handlers.onStreamError?.(chatStreamError(error))
        }
      },
      { signal, idempotent: false }
    )
  } catch (error) {
    // Aborting mid-read rejects the SSE reader; that path is a user cancel.
    if (!signal?.aborted) handlers.onStreamError?.(chatStreamError(error))
  } finally {
    handlers.onClose?.()
  }
}
