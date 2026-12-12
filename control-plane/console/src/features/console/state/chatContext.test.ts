import assert from 'node:assert/strict'
import test from 'node:test'

import type { ChatAttachment, ChatSelection, ChatSupplyModel } from '../../../api/endpoints/chat'
import type { ChatMessage } from '../chat/ChatMessageList'
import {
  acceptsFile,
  buildChatHistory,
  chatCapabilities,
  filePickerAccept,
  MAX_MESSAGE_BYTES,
  type ChatCapabilities
} from '../chat/chatContext'
import { MAX_CHAT_TOTAL_BYTES } from '../chat/chatFiles'

const model = (slug: string, protocols: string[], modalities = ['text']): ChatSupplyModel => ({
  slug,
  name: slug,
  protocols,
  modalities
})
const selection: ChatSelection = { providerId: 'p1', modelSlug: 'gpt-5' }
const capabilities: ChatCapabilities = { efforts: [], image: true, pdf: true }
const attachment = (mime_type = 'image/png', size_bytes = 1): ChatAttachment => ({
  filename: 'file',
  mime_type,
  source_mime_type: mime_type,
  representation: mime_type === 'text/plain' ? 'extracted_text' : 'native',
  encoding: 'base64',
  size_bytes,
  data: 'YQ=='
})
type MessageWithAttachments = ChatMessage & {
  attachments?: ChatAttachment[]
  attachmentSource?: ChatSelection
}
const message = (
  content: string,
  overrides: Partial<MessageWithAttachments> = {}
): MessageWithAttachments => ({
  id: content,
  role: 'user',
  content,
  reasoning: '',
  status: 'done',
  ...overrides
})

test('reasoning profiles respect GPT-5 responses-only, Claude and restricted Gemini levels', () => {
  assert.deepEqual(chatCapabilities(model('gpt-5.2', ['openai_responses'])).efforts, [
    'low',
    'medium',
    'high'
  ])
  assert.deepEqual(chatCapabilities(model('claude-opus-4-6', ['anthropic_messages'])).efforts, [
    'low',
    'medium',
    'high'
  ])
  assert.deepEqual(
    chatCapabilities(model('gemini-3-pro-preview', ['gemini_generate_content'])).efforts,
    ['low', 'high']
  )
  assert.deepEqual(
    chatCapabilities(model('gemini-3.1-flash-lite-image', ['gemini_generate_content'])).efforts,
    ['high']
  )
})

test('Lyra and plain text models do not expose manual reasoning', () => {
  assert.deepEqual(chatCapabilities(model('lyra/auto', ['openai_responses'], ['image', 'file'])), {
    efforts: [],
    image: false,
    pdf: false
  })
  assert.deepEqual(chatCapabilities(model('ordinary', ['openai_chat_completions'])).efforts, [])
})

test('image and PDF attachment capabilities follow modalities independently', () => {
  const image = chatCapabilities(model('ordinary', [], ['text', 'image']))
  const pdf = chatCapabilities(model('ordinary', [], ['text', 'file']))
  assert.equal(acceptsFile(attachment('image/png'), image), true)
  assert.equal(acceptsFile(attachment('application/pdf'), image), false)
  assert.equal(acceptsFile(attachment('image/png'), pdf), false)
  assert.equal(acceptsFile(attachment('application/pdf'), pdf), true)
  assert.equal(acceptsFile(attachment('text/plain'), pdf), true)
  assert.equal(filePickerAccept(image).includes('.pdf'), false)
  assert.equal(filePickerAccept(pdf).includes('.png'), false)
})

test('history sends attachments only for the same model and provider', () => {
  const file = attachment()
  const result = buildChatHistory(
    [
      message('same', { attachments: [file], attachmentSource: selection }),
      message('other model', {
        attachments: [file],
        attachmentSource: { ...selection, modelSlug: 'other' }
      }),
      message('other provider', {
        attachments: [file],
        attachmentSource: { ...selection, providerId: 'p2' }
      }),
      message('unknown', { attachments: [file] })
    ],
    selection,
    capabilities,
    []
  )
  assert.deepEqual(result.history, [
    { role: 'user', content: 'same', attachments: [file] },
    { role: 'user', content: 'other model' },
    { role: 'user', content: 'other provider' },
    { role: 'user', content: 'unknown' }
  ])
  assert.equal(result.excludedFiles, 3)
})

test('history observes the total attachment budget including the current message', () => {
  const old = attachment('image/png', 2)
  const recent = attachment('image/png', 3)
  const current = attachment('image/png', MAX_CHAT_TOTAL_BYTES - 3)
  const result = buildChatHistory(
    [
      message('old', { attachments: [old], attachmentSource: selection }),
      message('recent', { attachments: [recent], attachmentSource: selection })
    ],
    selection,
    capabilities,
    [current]
  )
  assert.deepEqual(result.history, [
    { role: 'user', content: 'old' },
    { role: 'user', content: 'recent', attachments: [recent] }
  ])
  assert.equal(result.excludedFiles, 1)
})

test('history keeps at most the latest 20 eligible messages in chronological order', () => {
  const result = buildChatHistory(
    Array.from({ length: 25 }, (_, i) => message(String(i))),
    selection,
    capabilities,
    []
  )
  assert.deepEqual(
    result.history.map(item => item.content),
    Array.from({ length: 20 }, (_, i) => String(i + 5))
  )
})

test('history excludes cancelled, interrupted, streaming and errored assistant messages and reasoning', () => {
  const result = buildChatHistory(
    [
      message('question'),
      ...(['cancelled', 'interrupted', 'streaming', 'error'] as const).map(status =>
        message(status, { role: 'assistant', status, reasoning: 'secret' })
      ),
      message('answer', { role: 'assistant', reasoning: 'private reasoning' })
    ],
    selection,
    capabilities,
    []
  )
  assert.deepEqual(result.history, [
    { role: 'user', content: 'question' },
    { role: 'assistant', content: 'answer' }
  ])
  assert.equal('reasoning_content' in result.history[1], false)
})

test('attachment-only history is kept only when the file can be sent', () => {
  const file = attachment('application/pdf')
  const only = message('', { attachments: [file], attachmentSource: selection })
  assert.deepEqual(buildChatHistory([only], selection, capabilities, []).history, [
    { role: 'user', content: '', attachments: [file] }
  ])
  const result = buildChatHistory([only], selection, { ...capabilities, pdf: false }, [])
  assert.deepEqual(result.history, [])
  assert.equal(result.excludedFiles, 1)
})

test('history stops at text byte limits without omitting newer messages', () => {
  const result = buildChatHistory(
    [message('older'), message('a'.repeat(MAX_MESSAGE_BYTES + 1)), message('newer')],
    selection,
    capabilities,
    []
  )
  assert.deepEqual(result.history, [{ role: 'user', content: 'newer' }])
})

test('does not carry failed or cancelled uploads into the next prompt', () => {
  for (const status of ['error', 'cancelled', 'interrupted', 'streaming'] as const) {
    const result = buildChatHistory(
      [
        message('', { attachments: [attachment()], attachmentSource: selection }),
        message('', { role: 'assistant', status })
      ],
      selection,
      capabilities,
      []
    )
    assert.equal(result.excludedFiles, 1)
    assert.deepEqual(result.history, [])
  }
})

test('omits orphan replies when an attachment-only prompt changed channel', () => {
  const result = buildChatHistory(
    [
      message('first'),
      message('first reply', { role: 'assistant' }),
      message('', { attachments: [attachment()], attachmentSource: selection }),
      message('file summary', { role: 'assistant' })
    ],
    { ...selection, providerId: 'other' },
    capabilities,
    []
  )
  assert.deepEqual(
    result.history.map(item => item.content),
    ['first', 'first reply']
  )
})

test('Lyra accounts for Go JSON escaping and prioritizes new attachments', () => {
  const route = { providerId: '__lyra__', modelSlug: 'lyra/team' }
  const file = { ...attachment('text/plain', 750000), data: btoa('<'.repeat(750000)) }
  const plain = { ...file, data: btoa('x'.repeat(750000)) }
  const older = message('', { attachments: [file], attachmentSource: route })
  assert.equal(buildChatHistory([], route, capabilities, [file, file]).oversized, true)
  assert.equal(buildChatHistory([], route, capabilities, [plain, plain]).oversized, false)
  const result = buildChatHistory([older], route, capabilities, [file])
  assert.equal(result.excludedFiles, 1)
  assert.equal(result.oversized, false)
  assert.deepEqual(result.history, [])
  assert.equal(buildChatHistory([], selection, capabilities, [file, file]).oversized, false)
})

test('a channel with no protocols must not inherit another channel’s reasoning controls', () => {
  const catalog = {
    slug: 'gpt-5.4',
    family: 'OpenAI',
    api_protocols: ['openai_responses'],
    capabilities: ['reasoning'],
    supported_tools: [],
    modality_input: ['text'],
    supports_vision: false,
    supports_tools: false,
    context_window: 8192
  }
  const channel = model(catalog.slug, [])
  assert.deepEqual(chatCapabilities(channel, catalog).efforts, [])
  assert.deepEqual(chatCapabilities({ ...channel, protocols: undefined }, catalog).efforts, [
    'low',
    'medium',
    'high'
  ])
})
