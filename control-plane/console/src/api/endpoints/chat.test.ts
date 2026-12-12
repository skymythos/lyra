import assert from 'node:assert/strict'
import test from 'node:test'

import { addLyraChatGroup, LYRA_CHAT_GROUP, buildChatCatalogGroups, buildChatSupplyGroups, formatChatStreamError, initialChatSelection } from './chat'
import type { PlatformModel, WorkspaceSupplyModel, WorkspaceSupplyProvider } from './workspaceSupply'

function supplyProvider(
  id: string,
  name: string,
  extras: Partial<WorkspaceSupplyProvider> = {}
): WorkspaceSupplyProvider {
  return {
    id,
    name,
    protocol: 'openai',
    slug: name.toLowerCase().replace(/\s+/g, '-'),
    vendor: '',
    protocols: ['openai'],
    base_url: '',
    api_key_configured: true,
    enabled: true,
    available_balance: '0',
    created_at: '',
    updated_at: '',
    ...extras
  }
}

function supplyModel(
  slug: string,
  offers: Array<{ provider_id: string; enabled?: boolean; weight?: number }>,
  displayName = slug
): WorkspaceSupplyModel {
  return {
    id: slug,
    slug,
    display_name: displayName,
    employee_input_price: '0',
    employee_output_price: '0',
    employee_cached_input_price: '0',
    offers: offers.map((offer, index) => ({
      id: `${slug}-offer-${index}`,
      model_id: slug,
      provider_id: offer.provider_id,
      provider_name: '',
      protocols: [],
      upstream_model: slug,
      input_price: '0',
      output_price: '0',
      cached_input_price: '0',
      weight: offer.weight ?? 1,
      max_input_tokens: 0,
      max_output_tokens: 0,
      enabled: offer.enabled ?? true,
      created_at: '',
      updated_at: ''
    })),
    created_at: '',
    updated_at: ''
  }
}

test('lists every supply provider, then that provider’s offered models', () => {
  const groups = buildChatSupplyGroups(
    [
      supplyProvider('p1', 'KIMI'),
      supplyProvider('p2', 'Azure', { enabled: false }),
      supplyProvider('p3', 'Apigo')
    ],
    [
      supplyModel('k3', [{ provider_id: 'p1' }]),
      supplyModel('gpt-5', [{ provider_id: 'p1' }, { provider_id: 'p2' }]),
      supplyModel('claude-opus-4-6', [{ provider_id: 'p3' }], 'Claude Opus 4.6')
    ]
  )
  assert.deepEqual(
    groups.map(group => ({
      id: group.id,
      name: group.name,
      models: group.models.map(model => ({ slug: model.slug, name: model.name }))
    })),
    [
      {
        id: 'p1',
        name: 'KIMI',
        models: [
          { slug: 'k3', name: 'k3' },
          { slug: 'gpt-5', name: 'gpt-5' }
        ]
      },
      { id: 'p2', name: 'Azure', models: [] },
      {
        id: 'p3',
        name: 'Apigo',
        models: [{ slug: 'claude-opus-4-6', name: 'Claude Opus 4.6' }]
      }
    ]
  )
})

test('keeps the same slug under each offering provider for playground testing', () => {
  const groups = buildChatSupplyGroups(
    [supplyProvider('apigo', 'Apigo'), supplyProvider('ds2', 'DeepSeek 2')],
    [
      supplyModel('deepseek-v3', [
        { provider_id: 'apigo' },
        { provider_id: 'ds2' }
      ])
    ]
  )
  assert.deepEqual(
    groups.map(group => ({ id: group.id, name: group.name, slugs: group.models.map(model => model.slug) })),
    [
      { id: 'apigo', name: 'Apigo', slugs: ['deepseek-v3'] },
      { id: 'ds2', name: 'DeepSeek 2', slugs: ['deepseek-v3'] }
    ]
  )
})

test('uses the offer protocols when present and falls back to its provider when empty', () => {
  const provider = supplyProvider('p1', 'One', {
    protocols: ['openai_chat_completions', 'openai_responses']
  })
  const inherited = supplyModel('gpt-5', [{ provider_id: 'p1' }])
  const narrowed = supplyModel('gpt-5.2', [{ provider_id: 'p1' }])
  narrowed.offers[0].protocols = ['openai_responses']
  const [group] = buildChatSupplyGroups([provider], [inherited, narrowed])
  assert.deepEqual(group.models.map(model => model.protocols), [
    ['openai_chat_completions', 'openai_responses'],
    ['openai_responses']
  ])
})

test('member catalog groups use model-level protocols and modalities', () => {
  const model: PlatformModel = {
    id: 'gpt-5',
    model_id: '1',
    display_name: 'GPT-5',
    protocols: ['openai_responses'],
    modalities: ['text', 'image'],
    manufacturer: 'OpenAI',
    providers: [{ id: 'p1', name: 'One', enabled: true }],
    provider_count: 1,
    max_input_tokens: 0,
    max_output_tokens: 0,
    employee_input_price: '0',
    employee_output_price: '0',
    employee_cached_input_price: '0',
    enabled: true
  }
  assert.deepEqual(buildChatCatalogGroups([model])[0].models[0], {
    slug: 'gpt-5',
    name: 'GPT-5',
    manufacturer: 'OpenAI',
    modalities: ['text', 'image'],
    protocols: ['openai_responses']
  })
})

test('member catalog uses each provider protocol set and falls back only when absent', () => {
  const model: PlatformModel = {
    id: 'gpt-5', model_id: '1', display_name: '',
    protocols: ['openai_chat_completions', 'openai_responses'],
    providers: [
      { id: 'p1', name: 'One', enabled: true, protocols: ['openai_responses'] },
      { id: 'p2', name: 'Two', enabled: true, protocols: ['openai_chat_completions'] },
      { id: 'p3', name: 'Old', enabled: true },
      { id: 'p4', name: 'Empty', enabled: true, protocols: [] }
    ],
    provider_count: 4, max_input_tokens: 0, max_output_tokens: 0,
    employee_input_price: '0', employee_output_price: '0', employee_cached_input_price: '0', enabled: true
  }
  assert.deepEqual(buildChatCatalogGroups([model]).map(group => group.models[0].protocols), [
    ['openai_responses'], ['openai_chat_completions'],
    ['openai_chat_completions', 'openai_responses'], []
  ])
})

test('keeps disabled and keyless providers in the list without routing models', () => {
  const groups = buildChatSupplyGroups(
    [
      supplyProvider('ready', 'Ready'),
      supplyProvider('disabled', 'Disabled', { enabled: false }),
      supplyProvider('keyless', 'Keyless', { api_key_configured: false })
    ],
    [
      supplyModel('ready-model', [{ provider_id: 'ready' }]),
      supplyModel('disabled-offer', [{ provider_id: 'ready', enabled: false }]),
      supplyModel('zero-weight', [{ provider_id: 'ready', weight: 0 }]),
      supplyModel('on-disabled', [{ provider_id: 'disabled' }]),
      supplyModel('on-keyless', [{ provider_id: 'keyless' }])
    ]
  )
  assert.deepEqual(
    groups.map(group => ({ id: group.id, slugs: group.models.map(model => model.slug) })),
    [
      { id: 'ready', slugs: ['ready-model'] },
      { id: 'disabled', slugs: [] },
      { id: 'keyless', slugs: [] }
    ]
  )
})

test('initial selection prefers the default slug on the first offering provider', () => {
  const groups = buildChatSupplyGroups(
    [supplyProvider('p1', 'One'), supplyProvider('p2', 'Two')],
    [
      supplyModel('a', [{ provider_id: 'p1' }]),
      supplyModel('b', [{ provider_id: 'p1' }, { provider_id: 'p2' }])
    ]
  )
  assert.deepEqual(initialChatSelection(groups, 'b'), { providerId: 'p1', modelSlug: 'b' })
  assert.deepEqual(initialChatSelection(groups, 'missing'), { providerId: 'p1', modelSlug: 'a' })
  assert.equal(initialChatSelection([], 'b'), null)
})

test('chat stream errors show the supplier message under the bilingual title', () => {
  const copy = (zh: string, _en: string) => zh
  assert.equal(
    formatChatStreamError({ codeName: 'UPSTREAM_ERROR', debugMessage: 'invalid api key', upstreamStatus: 401 }, copy),
    '上游供应商错误 (HTTP 401)\ninvalid api key'
  )
  assert.equal(
    formatChatStreamError(
      { codeName: 'UPSTREAM_ERROR', debugMessage: 'chat service is temporarily unavailable' },
      copy
    ),
    '上游供应商错误'
  )
  assert.equal(
    formatChatStreamError({ codeName: 'MODEL_NOT_AVAILABLE', debugMessage: '' }, copy),
    '所选模型当前不可用'
  )
})


test('adds only authorized Lyra models to a provider-free chat group', () => {
  const common = { family: '', api_protocols: ['openai_chat_completions'], context_window: 0, supports_vision: false, supports_tools: false, capabilities: [], modality_input: [], supported_tools: [] }
  const groups = addLyraChatGroup([], [{ ...common, slug: 'lyra/team' }, { ...common, slug: 'ordinary' }])
  assert.deepEqual(groups.map(group => [group.id, group.models.map(model => model.slug)]), [[LYRA_CHAT_GROUP, ['lyra/team']]])
  assert.deepEqual(initialChatSelection(groups, 'lyra/team'), { providerId: LYRA_CHAT_GROUP, modelSlug: 'lyra/team' })
  assert.deepEqual(addLyraChatGroup([], []), [])
})

test('chat sends optional fields only when set, including attachment-only messages', async () => {
  const { chatMessageSend } = await import('./chat')
  const originalFetch = globalThis.fetch
  const bodies: unknown[] = []
  globalThis.fetch = async (_url, init) => {
    bodies.push(JSON.parse(String(init?.body)))
    return new Response('', { status: 200, headers: { 'Content-Type': 'text/event-stream' } })
  }
  const attachment = {
    filename: 'a.txt',
    mime_type: 'text/plain',
    source_mime_type: 'text/plain',
    representation: 'extracted_text' as const,
    encoding: 'base64' as const,
    size_bytes: 1,
    data: 'YQ=='
  }
  try {
    await chatMessageSend({ content: 'hello', model_slug: 'model', attachments: [] }, {})
    await chatMessageSend(
      {
        content: '',
        model_slug: 'model',
        reasoning_effort: 'high',
        attachments: [attachment],
        history: [{ role: 'user', content: '', attachments: [attachment] }]
      },
      {}
    )
  } finally {
    globalThis.fetch = originalFetch
  }
  assert.deepEqual(bodies, [
    { content: 'hello', model_slug: 'model' },
    {
      content: '',
      model_slug: 'model',
      reasoning_effort: 'high',
      attachments: [attachment],
      history: [{ role: 'user', content: '', attachments: [attachment] }]
    }
  ])
})

test('reads supported files as canonical native and UTF-8 attachments', async () => {
  const { readChatFiles } = await import('../../features/console/chat/chatFiles')
  const files = [
    new File([new Uint8Array([137, 80, 78, 71, 13, 10, 26, 10])], 'image.png', {
      type: 'image/png'
    }),
    new File(['你好'], 'notes.md', { type: 'text/markdown' }),
    new File(['%PDF-1.7'], 'a.pdf', { type: 'application/pdf' })
  ]
  const attachments = await readChatFiles(files, [], (_zh, en) => en)
  assert.deepEqual(
    attachments.map(item => [item.mime_type, item.representation, item.size_bytes]),
    [
      ['image/png', 'native', 8],
      ['text/plain', 'extracted_text', 6],
      ['application/pdf', 'native', 8]
    ]
  )
  assert.equal(Buffer.from(attachments[1].data, 'base64').toString('utf8'), '你好')
})

test('rejects invalid files and enforces attachment limits atomically', async () => {
  const { readChatFiles, MAX_CHAT_FILE_BYTES, MAX_CHAT_TOTAL_BYTES } =
    await import('../../features/console/chat/chatFiles')
  const copy = (_zh: string, en: string) => en
  const valid = new File(['hello'], 'ok.txt')
  for (const invalid of [
    new File([], 'empty.txt'),
    new File(['hello'], '../bad.txt'),
    new File(['hello'], 'bad.docx'),
    new File(['not png'], 'bad.png'),
    new File([new Uint8Array([0xff])], 'bad.txt'),
    new File([new Uint8Array([80, 75, 3, 4])], 'bad.txt'),
    new File(['text'], 'bad.txt', {
      type: 'application/vnd.openxmlformats-officedocument.wordprocessingml.document'
    }),
    new File([new Uint8Array(MAX_CHAT_FILE_BYTES + 1)], 'big.txt')
  ]) {
    await assert.rejects(readChatFiles([valid, invalid], [], copy))
  }
  await assert.rejects(readChatFiles(Array(5).fill(valid), [], copy), /4 files/)
  const existing = [
    {
      filename: 'old.txt',
      mime_type: 'text/plain',
      source_mime_type: 'text/plain',
      representation: 'extracted_text' as const,
      encoding: 'base64' as const,
      size_bytes: MAX_CHAT_TOTAL_BYTES - 4,
      data: ''
    }
  ]
  await assert.rejects(readChatFiles([valid], existing, copy), /12 MiB/)
  assert.equal(existing.length, 1)
})

test('accepts each native signature and exact file and total limits', async () => {
  const { readChatFiles, MAX_CHAT_FILE_BYTES, MAX_CHAT_TOTAL_BYTES } =
    await import('../../features/console/chat/chatFiles')
  const copy = (_zh: string, en: string) => en
  const files = [
    new File([new Uint8Array([255, 216, 255])], 'a.jpg'),
    new File(['GIF87a'], 'a.gif'),
    new File(['RIFF1234WEBP'], 'a.webp')
  ]
  assert.equal((await readChatFiles(files, [], copy)).length, 3)
  const large = new File([new Uint8Array(MAX_CHAT_FILE_BYTES).fill(97)], 'large.txt')
  const existing = [
    {
      filename: 'old',
      mime_type: 'text/plain',
      source_mime_type: 'text/plain',
      representation: 'extracted_text' as const,
      encoding: 'base64' as const,
      size_bytes: MAX_CHAT_TOTAL_BYTES - MAX_CHAT_FILE_BYTES,
      data: ''
    }
  ]
  const [item] = await readChatFiles([large], existing, copy)
  assert.equal(Buffer.from(item.data, 'base64').length, MAX_CHAT_FILE_BYTES)
})
