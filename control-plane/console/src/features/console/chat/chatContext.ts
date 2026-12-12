import type {
  ChatAttachment,
  ChatHistoryMessage,
  ChatModel,
  ChatReasoningEffort,
  ChatSelection,
  ChatSupplyModel
} from '@/api/endpoints/chat'
import { chatReasoningEfforts } from '@/content/reasoningProfiles'
import { normalizeModalities } from '../views/modelModalities'
import type { ChatMessage } from './ChatMessageList'
import { CHAT_FILE_ACCEPT, MAX_CHAT_TOTAL_BYTES } from './chatFiles'

export interface ChatCapabilities {
  efforts: ChatReasoningEffort[]
  image: boolean
  pdf: boolean
}

export function chatCapabilities(model?: ChatSupplyModel, catalog?: ChatModel): ChatCapabilities {
  if (!model || model.slug.startsWith('lyra/')) return { efforts: [], image: false, pdf: false }
  const slug = model.slug.split('/').at(-1) ?? model.slug
  const vendor = model.manufacturer || catalog?.family || ''
  const family = /^gpt-5(?:[.-]|$)/i.test(slug)
    ? 'OpenAI'
    : /^claude-/i.test(slug)
      ? 'Anthropic'
      : /^gemini-/i.test(slug)
        ? 'Google'
        : vendor
  const protocols = model.protocols ?? catalog?.api_protocols
  const modalities = normalizeModalities(
    model.modalities?.length ? model.modalities : catalog?.modality_input
  )
  const efforts = chatReasoningEfforts({
    slug,
    family,
    api_protocols: protocols,
    capabilities: catalog?.capabilities
  })
  return {
    efforts,
    image:
      modalities.includes('image') || (!model.modalities?.length && !!catalog?.supports_vision),
    pdf: modalities.includes('file')
  }
}

export function acceptsFile(file: ChatAttachment, capabilities: ChatCapabilities): boolean {
  if (file.representation === 'extracted_text') return true
  return file.mime_type === 'application/pdf' ? capabilities.pdf : capabilities.image
}

export function filePickerAccept(capabilities: ChatCapabilities) {
  return CHAT_FILE_ACCEPT.split(',')
    .filter(ext => {
      if (ext === '.pdf') return capabilities.pdf
      if (['.png', '.jpeg', '.jpg', '.gif', '.webp'].includes(ext)) return capabilities.image
      return true
    })
    .join(',')
}

export const MAX_MESSAGE_BYTES = 256 * 1024
const MAX_HISTORY_BYTES = 512 * 1024
const HISTORY_LIMIT = 20
const encoder = new TextEncoder()

// Lyra limits the whole serialized gateway request to 8 MiB, including JSON
// escaping. Leave space for the model, message wrappers and routing fields.
const LYRA_TEXT_BUDGET = 8 * 1024 * 1024 - 64 * 1024
const fileWireBytes = new WeakMap<ChatAttachment, number>()

function jsonTextBytes(text: string) {
  // Match the additional escaping applied by Go's encoding/json.
  return encoder.encode(JSON.stringify(text).replace(/[<>&\u2028\u2029]/g, '......')).length
}

function lyraFileBytes(file: ChatAttachment): number {
  if (file.representation !== 'extracted_text') return 0
  const cached = fileWireBytes.get(file)
  if (cached !== undefined) return cached
  // Already validated UTF-8. Count the extra escape bytes in-place to avoid
  // allocating another full (potentially 6x larger) string per attachment.
  const raw = atob(file.data)
  let size = raw.length + 2
  for (let i = 0; i < raw.length && size <= LYRA_TEXT_BUDGET; i++) {
    const char = raw[i]
    if (char === '<' || char === '>' || char === '&') size += 5
    else if (char === '"' || char === '\\' || char === '\n' || char === '\r' || char === '\t')
      size++
    else if (
      char === '\xe2' &&
      raw[i + 1] === '\x80' &&
      (raw[i + 2] === '\xa8' || raw[i + 2] === '\xa9')
    )
      size += 3
  }
  fileWireBytes.set(file, size)
  return size
}

export function buildChatHistory(
  messages: ChatMessage[],
  selection: ChatSelection,
  capabilities: ChatCapabilities,
  current: ChatAttachment[],
  prompt = ''
) {
  const lyra = selection.modelSlug.startsWith('lyra/')
  let wireRemaining = lyra
    ? LYRA_TEXT_BUDGET -
      jsonTextBytes(prompt) -
      current.reduce((n, file) => n + lyraFileBytes(file), 0)
    : Infinity
  const oversized = wireRemaining < 0
  let remaining = MAX_CHAT_TOTAL_BYTES - current.reduce((n, item) => n + item.size_bytes, 0)
  let textRemaining = MAX_HISTORY_BYTES
  const history: ChatHistoryMessage[] = []
  let excludedFiles = 0
  for (let i = messages.length - 1; i >= 0 && history.length < HISTORY_LIMIT; i--) {
    const message = messages[i]
    if (message.role === 'assistant' && message.status !== 'done') continue
    const bytes = encoder.encode(message.content).length
    if (bytes > MAX_MESSAGE_BYTES || bytes > textRemaining) break
    const wireText = lyra ? jsonTextBytes(message.content) : 0
    if (wireText > wireRemaining) {
      excludedFiles += message.attachments?.length ?? 0
      break
    }
    const source = message.attachmentSource
    const files = message.role === 'user' ? (message.attachments ?? []) : []
    const size = files.reduce((sum, file) => sum + file.size_bytes, 0)
    const next = messages[i + 1]
    const eligible =
      files.length > 0 &&
      !(next?.role === 'assistant' && next.status !== 'done') &&
      size <= remaining &&
      source?.providerId === selection.providerId &&
      source.modelSlug === selection.modelSlug &&
      files.every(file => acceptsFile(file, capabilities))
    const wireFiles = lyra && eligible ? files.reduce((n, file) => n + lyraFileBytes(file), 0) : 0
    const includeFiles = eligible && wireText + wireFiles <= wireRemaining
    if (includeFiles) {
      remaining -= size
      wireRemaining -= wireFiles
    } else excludedFiles += files.length
    if (!message.content && !includeFiles) {
      // Do not forward a reply without its only prompt when a file was omitted.
      if (files.length && next?.role === 'assistant' && next.status === 'done') history.pop()
      continue
    }
    textRemaining -= bytes
    wireRemaining -= wireText
    history.push({
      role: message.role,
      content: message.content,
      ...(includeFiles ? { attachments: files } : {})
    })
  }
  while (history.at(-1)?.role === 'assistant') history.pop()
  return { history: history.reverse(), excludedFiles, oversized }
}
