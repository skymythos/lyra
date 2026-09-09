import type { ApiProtocol } from '@/content/apigoModels'

const PROTOCOL_ALIASES: Readonly<Record<string, ApiProtocol>> = {
  openai_chat_completions: 'chat.completions',
  openai_responses: 'responses',
  anthropic_messages: 'messages',
  gemini_generate_content: 'generateContent',
  openai_embeddings: 'embeddings',
  'chat.completions': 'chat.completions',
  responses: 'responses',
  messages: 'messages',
  generateContent: 'generateContent',
  embeddings: 'embeddings'
}

export function presentationProtocols(protocols: readonly string[]): ApiProtocol[] {
  const normalized = protocols
    .map(protocol => PROTOCOL_ALIASES[protocol])
    .filter((protocol): protocol is ApiProtocol => protocol !== undefined)
  return [...new Set(normalized)]
}
