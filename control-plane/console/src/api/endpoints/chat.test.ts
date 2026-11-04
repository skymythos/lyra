import assert from 'node:assert/strict'
import test from 'node:test'

import { addLyraChatGroup, LYRA_CHAT_GROUP, buildChatSupplyGroups, formatChatStreamError, initialChatSelection } from './chat'
import type { WorkspaceSupplyModel, WorkspaceSupplyProvider } from './workspaceSupply'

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
