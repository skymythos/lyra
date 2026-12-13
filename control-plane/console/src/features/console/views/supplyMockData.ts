// Pure-frontend mock layer for the supply management console.
// It mirrors every function of '@/api/endpoints/workspaceSupply' with the
// same signatures, backed by an in-memory store plus small artificial
// latency, so SupplyView can be tuned without a running control plane.
// Flip USE_SUPPLY_MOCK to false (in SupplyView.tsx it selects between this
// module and the real API module) to reconnect the real backend.

import type { AuthUser } from '@/api/types'
import type { PlatformSettings } from '@/api/endpoints/platform'
import type {
  ProviderBaseURLs,
  ProviderCatalogImportModel,
  ProviderCatalogModel,
  SupplyProviderTemplate,
  WorkspaceSupplyLedgerEntry,
  WorkspaceSupplyModel,
  WorkspaceSupplyOffer,
  WorkspaceSupplyProvider
} from '@/api/endpoints/workspaceSupply'

export const USE_SUPPLY_MOCK = false

export const MOCK_USER: AuthUser = {
  id: 'mock-user-admin',
  name: 'Mock Admin',
  email: 'mock-admin@example.com',
  avatar_url: null,
  locale: 'zh-CN',
  locale_confirmed: false,
  timezone: 'Asia/Shanghai',
  last_login_at: null,
  password_changed_at: null
}

export const MOCK_PLATFORM_SETTINGS: PlatformSettings = {
  label: 'Mock Workspace',
  timezone: 'Asia/Shanghai'
}

/** Field-level uniqueness conflict, mirroring the backend 409 the form renders inline. */
export class MockConflictError extends Error {
  field: 'name' | 'slug'
  constructor(field: 'name' | 'slug', message: string) {
    super(message)
    this.name = 'MockConflictError'
    this.field = field
  }
}

// ─── Seed data ────────────────────────────────────────────────────────────

const now = Date.now()
const iso = (offsetMs: number) => new Date(now + offsetMs).toISOString()
const HOUR = 3_600_000

function seedProviders(): WorkspaceSupplyProvider[] {
  return [
    {
      id: 'mock-p-apigo',
      name: 'APIGO 聚合商',
      protocol: 'openai',
      base_urls: {
        openai: 'https://api.apigo.ai',
        anthropic: 'https://api.apigo.ai',
        gemini: 'https://api.apigo.ai'
      },
      slug: 'apigo',
      vendor: 'apigo',
      protocols: ['openai_chat_completions', 'openai_responses', 'anthropic_messages', 'gemini_generate_content'],
      base_url: 'https://api.apigo.ai',
      api_key_configured: true,
      enabled: true,
      available_balance: '1284.5000',
      created_at: iso(-90 * 24 * HOUR),
      updated_at: iso(-2 * HOUR)
    },
    {
      id: 'mock-p-openai',
      name: 'OpenAI 直连',
      protocol: 'openai',
      base_urls: { openai: 'https://api.openai.com/v1' },
      slug: 'openai-direct',
      vendor: 'openai',
      protocols: ['openai_chat_completions'],
      base_url: 'https://api.openai.com/v1',
      api_key_configured: true,
      enabled: true,
      // Below the $10 warning threshold on purpose so the list shows the badge.
      available_balance: '6.4200',
      created_at: iso(-60 * 24 * HOUR),
      updated_at: iso(-5 * HOUR)
    },
    {
      id: 'mock-p-gemini',
      name: 'Gemini 直连',
      protocol: 'gemini',
      base_urls: { gemini: 'https://generativelanguage.googleapis.com/v1beta' },
      slug: 'gemini-direct',
      vendor: 'google',
      protocols: ['gemini_generate_content'],
      base_url: 'https://generativelanguage.googleapis.com/v1beta',
      api_key_configured: false,
      enabled: false,
      available_balance: '320.0000',
      created_at: iso(-30 * 24 * HOUR),
      updated_at: iso(-26 * HOUR)
    }
  ]
}

interface OfferSeed {
  id: string
  provider_id: string
  upstream_model: string
  protocols: string[]
  input_price: string
  output_price: string
  cached_input_price: string
  weight: number
  max_input_tokens: number
  max_output_tokens: number
  enabled: boolean
}

function offer(modelId: string, seed: OfferSeed): WorkspaceSupplyOffer {
  const provider = store.providers.find(item => item.id === seed.provider_id)
  return {
    id: seed.id,
    model_id: modelId,
    provider_id: seed.provider_id,
    provider_name: provider?.name ?? seed.provider_id,
    protocols: seed.protocols,
    upstream_model: seed.upstream_model,
    input_price: seed.input_price,
    output_price: seed.output_price,
    cached_input_price: seed.cached_input_price,
    weight: seed.weight,
    max_input_tokens: seed.max_input_tokens,
    max_output_tokens: seed.max_output_tokens,
    enabled: seed.enabled,
    created_at: iso(-20 * 24 * HOUR),
    updated_at: iso(-3 * HOUR)
  }
}

function seedModels(): WorkspaceSupplyModel[] {
  const base = {
    created_at: iso(-20 * 24 * HOUR),
    updated_at: iso(-3 * HOUR)
  }
  return [
    {
      id: 'mock-m-gpt-4o',
      slug: 'gpt-4o',
      display_name: 'GPT-4o',
      employee_input_price: '3.0000',
      employee_output_price: '12.0000',
      employee_cached_input_price: '1.5000',
      ...base,
      offers: [
        offer('mock-m-gpt-4o', {
          id: 'mock-o-gpt4o-apigo',
          provider_id: 'mock-p-apigo',
          upstream_model: 'gpt-4o',
          protocols: ['openai_chat_completions'],
          input_price: '2.5000',
          output_price: '10.0000',
          cached_input_price: '1.2500',
          weight: 100,
          max_input_tokens: 128000,
          max_output_tokens: 16384,
          enabled: true
        }),
        offer('mock-m-gpt-4o', {
          id: 'mock-o-gpt4o-openai',
          provider_id: 'mock-p-openai',
          upstream_model: 'gpt-4o-2024-11-20',
          protocols: ['openai_chat_completions'],
          input_price: '2.7500',
          output_price: '11.0000',
          cached_input_price: '1.3750',
          weight: 60,
          max_input_tokens: 128000,
          max_output_tokens: 16384,
          enabled: true
        })
      ]
    },
    {
      id: 'mock-m-gpt-4o-mini',
      slug: 'gpt-4o-mini',
      display_name: 'GPT-4o mini',
      employee_input_price: '0.2000',
      employee_output_price: '0.8000',
      employee_cached_input_price: '0.1000',
      ...base,
      offers: [
        offer('mock-m-gpt-4o-mini', {
          id: 'mock-o-mini-apigo',
          provider_id: 'mock-p-apigo',
          upstream_model: 'gpt-4o-mini',
          protocols: ['openai_chat_completions'],
          input_price: '0.1500',
          output_price: '0.6000',
          cached_input_price: '0.0750',
          weight: 100,
          max_input_tokens: 128000,
          max_output_tokens: 16384,
          enabled: true
        }),
        offer('mock-m-gpt-4o-mini', {
          id: 'mock-o-mini-openai',
          provider_id: 'mock-p-openai',
          upstream_model: 'gpt-4o-mini-2024-07-18',
          protocols: ['openai_chat_completions'],
          input_price: '0.1650',
          output_price: '0.6600',
          cached_input_price: '0.0825',
          weight: 40,
          max_input_tokens: 128000,
          max_output_tokens: 16384,
          // Disabled on purpose so the list shows a paused offer.
          enabled: false
        })
      ]
    },
    {
      id: 'mock-m-claude-sonnet',
      slug: 'claude-sonnet-4.5',
      display_name: 'Claude Sonnet 4.5',
      employee_input_price: '3.6000',
      employee_output_price: '18.0000',
      employee_cached_input_price: '0.3600',
      ...base,
      offers: [
        offer('mock-m-claude-sonnet', {
          id: 'mock-o-claude-apigo',
          provider_id: 'mock-p-apigo',
          upstream_model: 'claude-sonnet-4-5-20250929',
          protocols: ['anthropic_messages'],
          input_price: '3.0000',
          output_price: '15.0000',
          cached_input_price: '0.3000',
          weight: 100,
          max_input_tokens: 200000,
          max_output_tokens: 64000,
          enabled: true
        })
      ]
    },
    {
      id: 'mock-m-gemini-pro',
      slug: 'gemini-2.5-pro',
      display_name: 'Gemini 2.5 Pro',
      employee_input_price: '1.5000',
      employee_output_price: '12.0000',
      employee_cached_input_price: '0.3750',
      ...base,
      offers: [
        offer('mock-m-gemini-pro', {
          id: 'mock-o-gemini-gemini',
          provider_id: 'mock-p-gemini',
          upstream_model: 'gemini-2.5-pro',
          protocols: ['gemini_generate_content'],
          input_price: '1.2500',
          output_price: '10.0000',
          cached_input_price: '0.3125',
          weight: 100,
          max_input_tokens: 1048576,
          max_output_tokens: 65536,
          enabled: true
        })
      ]
    },
    {
      id: 'mock-m-gpt-5',
      slug: 'gpt-5',
      display_name: 'GPT-5',
      employee_input_price: '1.5000',
      employee_output_price: '12.0000',
      employee_cached_input_price: '0.1500',
      ...base,
      offers: [
        offer('mock-m-gpt-5', {
          id: 'mock-o-gpt5-apigo',
          provider_id: 'mock-p-apigo',
          upstream_model: 'gpt-5',
          protocols: ['openai_chat_completions'],
          input_price: '1.2500',
          output_price: '10.0000',
          cached_input_price: '0.1250',
          weight: 100,
          max_input_tokens: 272000,
          max_output_tokens: 128000,
          enabled: true
        }),
        offer('mock-m-gpt-5', {
          id: 'mock-o-gpt5-openai',
          provider_id: 'mock-p-openai',
          upstream_model: 'gpt-5-2025-08-07',
          protocols: ['openai_chat_completions'],
          input_price: '1.3750',
          output_price: '11.0000',
          cached_input_price: '0.1375',
          weight: 80,
          max_input_tokens: 272000,
          max_output_tokens: 128000,
          enabled: true
        }),
        // A permanently failing offer on purpose (upstream model contains
        // "deprecated") so the connectivity-test drawer can demo failures.
        offer('mock-m-gpt-5', {
          id: 'mock-o-gpt5-openai-deprecated',
          provider_id: 'mock-p-openai',
          upstream_model: 'gpt-5-deprecated-2025-01',
          protocols: ['openai_chat_completions'],
          input_price: '1.1000',
          output_price: '9.0000',
          cached_input_price: '0.1100',
          weight: 20,
          max_input_tokens: 272000,
          max_output_tokens: 128000,
          enabled: true
        })
      ]
    },
    {
      // No offers on purpose: zero-supply models render greyed and sink.
      id: 'mock-m-deepseek',
      slug: 'deepseek-chat',
      display_name: 'DeepSeek Chat',
      employee_input_price: '0.3000',
      employee_output_price: '0.6000',
      employee_cached_input_price: '0.0300',
      ...base,
      offers: []
    }
  ]
}

function seedLedger(): WorkspaceSupplyLedgerEntry[] {
  const rows: Array<{
    id: string
    provider_id: string
    kind: string
    amount: string
    balance_after: string
    settled_cost?: string
    at: number
  }> = [
    // APIGO aggregator history, newest first.
    { id: 'mock-l-a1', provider_id: 'mock-p-apigo', kind: 'settle', amount: '0.0000', balance_after: '1284.5000', settled_cost: '15.5000', at: -2 * HOUR },
    { id: 'mock-l-a2', provider_id: 'mock-p-apigo', kind: 'reserve', amount: '-16.2000', balance_after: '1284.3000', at: -3 * HOUR },
    { id: 'mock-l-a3', provider_id: 'mock-p-apigo', kind: 'release', amount: '0.7000', balance_after: '1300.5000', settled_cost: '0.0000', at: -4 * HOUR },
    { id: 'mock-l-a4', provider_id: 'mock-p-apigo', kind: 'reserve', amount: '-0.7000', balance_after: '1299.8000', at: -5 * HOUR },
    { id: 'mock-l-a5', provider_id: 'mock-p-apigo', kind: 'credit', amount: '500.0000', balance_after: '1300.5000', at: -26 * HOUR },
    { id: 'mock-l-a6', provider_id: 'mock-p-apigo', kind: 'settle', amount: '0.0000', balance_after: '800.5000', settled_cost: '42.3000', at: -30 * HOUR },
    { id: 'mock-l-a7', provider_id: 'mock-p-apigo', kind: 'reserve', amount: '-43.0000', balance_after: '800.5000', at: -31 * HOUR },
    { id: 'mock-l-a8', provider_id: 'mock-p-apigo', kind: 'credit', amount: '800.0000', balance_after: '843.5000', at: -3 * 24 * HOUR },
    { id: 'mock-l-a9', provider_id: 'mock-p-apigo', kind: 'settle', amount: '0.0000', balance_after: '43.5000', settled_cost: '56.5000', at: -5 * 24 * HOUR },
    { id: 'mock-l-a10', provider_id: 'mock-p-apigo', kind: 'reserve', amount: '-60.0000', balance_after: '43.5000', at: -6 * 24 * HOUR },
    { id: 'mock-l-a11', provider_id: 'mock-p-apigo', kind: 'credit', amount: '100.0000', balance_after: '103.5000', at: -8 * 24 * HOUR },
    { id: 'mock-l-a12', provider_id: 'mock-p-apigo', kind: 'settle', amount: '0.0000', balance_after: '3.5000', settled_cost: '96.5000', at: -12 * 24 * HOUR },
    { id: 'mock-l-a13', provider_id: 'mock-p-apigo', kind: 'credit', amount: '1000.0000', balance_after: '100.0000', at: -30 * 24 * HOUR },
    // OpenAI direct history.
    { id: 'mock-l-o1', provider_id: 'mock-p-openai', kind: 'settle', amount: '0.0000', balance_after: '6.4200', settled_cost: '3.5800', at: -5 * HOUR },
    { id: 'mock-l-o2', provider_id: 'mock-p-openai', kind: 'reserve', amount: '-4.0000', balance_after: '6.4200', at: -6 * HOUR },
    { id: 'mock-l-o3', provider_id: 'mock-p-openai', kind: 'credit', amount: '10.0000', balance_after: '10.4200', at: -2 * 24 * HOUR },
    { id: 'mock-l-o4', provider_id: 'mock-p-openai', kind: 'settle', amount: '0.0000', balance_after: '0.4200', settled_cost: '19.5800', at: -4 * 24 * HOUR },
    { id: 'mock-l-o5', provider_id: 'mock-p-openai', kind: 'credit', amount: '20.0000', balance_after: '20.0000', at: -10 * 24 * HOUR },
    // Gemini direct history.
    { id: 'mock-l-g1', provider_id: 'mock-p-gemini', kind: 'credit', amount: '320.0000', balance_after: '320.0000', at: -26 * HOUR }
  ]
  return rows.map(row => ({
    id: row.id,
    provider_id: row.provider_id,
    kind: row.kind,
    amount: row.amount,
    balance_after: row.balance_after,
    settled_cost: row.settled_cost ?? '',
    idempotency_key: '',
    reservation_id: '',
    created_at: iso(row.at)
  }))
}

function seedCatalogs(): Record<string, ProviderCatalogModel[]> {
  return {
    'mock-p-apigo': [
      {
        id: 'gpt-4o',
        name: 'GPT-4o',
        protocols: ['openai_chat_completions'],
        context_window: 128000,
        input_price: '2.5000',
        output_price: '10.0000',
        cached_input_price: '1.2500'
      },
      {
        id: 'gpt-4o-mini',
        name: 'GPT-4o mini',
        protocols: ['openai_chat_completions'],
        context_window: 128000,
        input_price: '0.1500',
        output_price: '0.6000',
        cached_input_price: '0.0750'
      },
      {
        id: 'claude-opus-4.1',
        name: 'Claude Opus 4.1',
        protocols: ['anthropic_messages'],
        context_window: 200000,
        input_price: '15.0000',
        output_price: '75.0000',
        cached_input_price: '1.5000'
      },
      {
        id: 'o4-mini',
        name: 'o4-mini',
        protocols: ['openai_chat_completions'],
        context_window: 200000,
        input_price: '1.1000',
        output_price: '4.4000',
        cached_input_price: '0.2750'
      },
      {
        id: 'text-embedding-3-large',
        name: 'Text Embedding 3 Large',
        protocols: [],
        context_window: 8191,
        input_price: '0.1300',
        output_price: null,
        cached_input_price: null
      }
    ],
    'mock-p-openai': [
      {
        id: 'gpt-5.1',
        name: 'GPT-5.1',
        protocols: ['openai_chat_completions'],
        context_window: 400000,
        input_price: '1.7500',
        output_price: '14.0000',
        cached_input_price: '0.1750'
      },
      {
        id: 'gpt-4o',
        name: 'GPT-4o',
        protocols: ['openai_chat_completions'],
        context_window: 128000,
        input_price: '2.7500',
        output_price: '11.0000',
        cached_input_price: '1.3750'
      },
      {
        id: 'gpt-5-pro',
        name: 'GPT-5 Pro',
        protocols: ['openai_chat_completions'],
        context_window: 400000,
        input_price: '15.0000',
        output_price: '120.0000',
        cached_input_price: null
      }
    ],
    'mock-p-gemini': [
      {
        id: 'gemini-2.5-flash',
        name: 'Gemini 2.5 Flash',
        protocols: ['gemini_generate_content'],
        context_window: 1048576,
        input_price: '0.3000',
        output_price: '2.5000',
        cached_input_price: '0.0750'
      },
      {
        id: 'gemini-2.5-pro',
        name: 'Gemini 2.5 Pro',
        protocols: ['gemini_generate_content'],
        context_window: 1048576,
        input_price: '1.2500',
        output_price: '10.0000',
        cached_input_price: '0.3125'
      }
    ]
  }
}

// ─── In-memory store ──────────────────────────────────────────────────────

const store = {
  providers: seedProviders(),
  models: [] as WorkspaceSupplyModel[],
  ledger: seedLedger(),
  catalogs: seedCatalogs(),
  // Plaintext keys exist only in the mock so the provider dialog can demo
  // the reveal/copy row; the real backend never returns a configured key.
  apiKeys: {
    'mock-p-apigo': 'sk-apigo-demo-4f8c2e1a9b7d3f6051e8a7c2b4d6f809',
    'mock-p-openai': 'sk-openai-demo-7a3b9c1d5e2f4806b1d3a5c7e9f2b4d6'
  } as Record<string, string>,
  sequence: 0
}
store.models = seedModels()

function nextId(prefix: string): string {
  store.sequence += 1
  return `${prefix}-${store.sequence}-${Math.random().toString(36).slice(2, 8)}`
}

function delay(ms = 280): Promise<void> {
  return new Promise(resolve => setTimeout(resolve, ms))
}

function clone<T>(value: T): T {
  return JSON.parse(JSON.stringify(value)) as T
}

function findProvider(providerId: string): WorkspaceSupplyProvider {
  const provider = store.providers.find(item => item.id === providerId)
  if (!provider) throw new Error(`Mock provider ${providerId} not found`)
  return provider
}

function findModel(modelId: string): WorkspaceSupplyModel {
  const model = store.models.find(item => item.id === modelId)
  if (!model) throw new Error(`Mock model ${modelId} not found`)
  return model
}

function addDecimal(left: string, right: string): string {
  return (Number(left) + Number(right)).toFixed(4)
}

// ─── API surface mirroring workspaceSupply.ts ─────────────────────────────

export async function workspaceSupplyProviders(_signal?: AbortSignal) {
  await delay()
  return { items: clone(store.providers) }
}

// Mock preset catalog so the template picker can be exercised without a
// backend; mirrors GET /api/v1/supply/provider-templates.
export async function workspaceSupplyProviderTemplates(_signal?: AbortSignal) {
  await delay(120)
  const templates: SupplyProviderTemplate[] = [
    {
      key: 'apigo',
      name: 'Apigo',
      icon: 'apigo',
      description: {
        'zh-CN': '接入 Apigo 官方渠道，自动同步全部模型与价格。',
        'en-US': 'Connect to the official Apigo channel and auto-sync all models and prices.'
      },
      base_urls: {
        openai: 'https://api.apigo.ai',
        anthropic: 'https://api.apigo.ai/anthropic',
        gemini: 'https://api.apigo.ai'
      },
      key_hint: 'sk-apg-...',
      docs_url: 'https://www.apigo.ai/docs/',
      catalog_auto_fetch: true
    },
    {
      key: 'openai',
      name: 'OpenAI',
      icon: 'openai',
      description: {
        'zh-CN': 'OpenAI 官方接口，GPT 系列模型。',
        'en-US': 'Official OpenAI API for the GPT model family.'
      },
      base_urls: { openai: 'https://api.openai.com/v1' },
      key_hint: 'sk-...',
      docs_url: 'https://platform.openai.com/api-keys'
    },
    {
      key: 'deepseek',
      name: 'DeepSeek',
      icon: 'deepseek',
      description: {
        'zh-CN': 'DeepSeek 官方接口，兼容 OpenAI 协议。',
        'en-US': 'Official DeepSeek API, compatible with the OpenAI protocol.'
      },
      base_urls: { openai: 'https://api.deepseek.com' }
    }
  ]
  return { templates }
}

export async function workspaceSupplyModels(_signal?: AbortSignal) {
  await delay()
  return { items: clone(store.models.map(model => ({...model,
    employee_cache_write_price: model.employee_cache_write_price ?? null, employee_cache_write_flat_price: model.employee_cache_write_flat_price ?? null,
    employee_cache_write_5m_price: model.employee_cache_write_5m_price ?? null,
    employee_cache_write_1h_price: model.employee_cache_write_1h_price ?? null,
    employee_cache_write_30m_price: model.employee_cache_write_30m_price ?? null,
    employee_cache_write_12h_price: model.employee_cache_write_12h_price ?? null,

    offers: model.offers.map(offer => ({...offer, cache_write_price: offer.cache_write_price ?? null, cache_write_flat_price: offer.cache_write_flat_price ?? null, cache_write_5m_price: offer.cache_write_5m_price ?? null, cache_write_1h_price: offer.cache_write_1h_price ?? null, cache_write_30m_price: offer.cache_write_30m_price ?? null, cache_write_12h_price: offer.cache_write_12h_price ?? null, cache_write_pricing_contract: offer.cache_write_pricing_contract ?? '', max_billable_input_tokens: offer.max_billable_input_tokens ?? null}))
  }))) }
}

export async function workspaceSupplyLedger(input: { provider_id: string; signal?: AbortSignal }) {
  await delay(200)
  const items = store.ledger
    .filter(entry => entry.provider_id === input.provider_id)
    .sort((left, right) => Date.parse(right.created_at) - Date.parse(left.created_at))
  return { items: clone(items) }
}

// Protocol identifier offered by each Base URL family; shared by provider
// upserts and the create-drawer catalog lookup.
const PROTOCOL_BY_FAMILY: Record<string, string> = {
  openai: 'openai_chat_completions',
  anthropic: 'anthropic_messages',
  gemini: 'gemini_generate_content',
  typesafe: 'typesafe_systemone'
}

// Mirrors the backend SupplyProtocolsForBaseURLs / DeriveOfferProtocols: an
// offer serves every protocol of the provider's configured Base URL families,
// narrowed to embeddings when the upstream model name says so.
const PROTOCOLS_BY_FAMILY: Record<string, string[]> = {
  openai: ['openai_chat_completions', 'openai_responses', 'openai_embeddings'],
  anthropic: ['anthropic_messages'],
  gemini: ['gemini_generate_content'],
  typesafe: ['typesafe_systemone']
}
function deriveMockOfferProtocols(
  provider: WorkspaceSupplyProvider,
  upstreamModel: string,
  selected: string[] = []
): string[] {
  const configured = Object.entries(provider.base_urls ?? {})
    .filter(([, url]) => Boolean(url))
    .flatMap(([family]) => PROTOCOLS_BY_FAMILY[family] ?? [])
  // Legacy rows carry a single protocol/base_url pair instead of base_urls.
  const protocols = configured.length > 0 ? configured : [...provider.protocols]
  if (selected.length === 0 && /embedding/i.test(upstreamModel) && protocols.includes('openai_embeddings')) {
    return ['openai_embeddings']
  }
  return protocols
}

export async function workspaceSupplyUpsertProvider(input: {
  id?: string
  name: string
  slug: string
  vendor?: string
  base_urls: ProviderBaseURLs
  api_key?: string
  enabled: boolean
}) {
  await delay(320)
  const nameHit = store.providers.find(
    item => item.id !== input.id && item.name.trim().toLowerCase() === input.name.trim().toLowerCase()
  )
  if (nameHit) throw new MockConflictError('name', `Provider name "${input.name}" already exists`)
  const slugHit = store.providers.find(item => item.id !== input.id && item.slug === input.slug)
  if (slugHit) throw new MockConflictError('slug', `Provider slug "${input.slug}" already exists`)

  const protocols = Object.entries(input.base_urls)
    .filter(([, url]) => Boolean(url))
    .flatMap(([family]) => PROTOCOLS_BY_FAMILY[family] ?? [family])
  const existing = input.id ? findProvider(input.id) : undefined
  if (existing) {
    existing.name = input.name
    existing.slug = input.slug
    existing.vendor = input.vendor?.trim() || 'custom'
    existing.base_urls = { ...input.base_urls }
    existing.protocol = (Object.keys(input.base_urls)[0] as WorkspaceSupplyProvider['protocol']) ?? existing.protocol
    existing.base_url = Object.values(input.base_urls).find(Boolean) ?? existing.base_url
    existing.protocols = protocols
    existing.enabled = input.enabled
    if (input.api_key) {
      existing.api_key_configured = true
      store.apiKeys[existing.id] = input.api_key
    }
    existing.updated_at = new Date().toISOString()
    store.models.forEach(model =>
      model.offers.forEach(offer => {
        if (offer.provider_id === existing.id) offer.provider_name = existing.name
      })
    )
    return clone(existing)
  }
  if (!input.api_key) throw new Error('API key is required for a new provider')
  const created: WorkspaceSupplyProvider = {
    id: nextId('mock-p'),
    name: input.name,
    protocol: (Object.keys(input.base_urls)[0] as WorkspaceSupplyProvider['protocol']) ?? 'openai',
    base_urls: { ...input.base_urls },
    slug: input.slug,
    vendor: input.vendor?.trim() || 'custom',
    protocols,
    base_url: Object.values(input.base_urls).find(Boolean) ?? '',
    api_key_configured: true,
    enabled: input.enabled,
    available_balance: '0.0000',
    created_at: new Date().toISOString(),
    updated_at: new Date().toISOString()
  }
  store.providers.push(created)
  if (input.api_key) store.apiKeys[created.id] = input.api_key
  return clone(created)
}

// Mirrors GET /api/v1/supply/providers/key so the dialog can reveal/copy the
// stored key in mock mode too.
export async function workspaceSupplyProviderKey(input: { provider_id: string; signal?: AbortSignal }) {
  await delay(150)
  findProvider(input.provider_id)
  return { api_key: store.apiKeys[input.provider_id] ?? '' }
}

// Mock-only hard delete: the real API has no delete-offer route, so the live
// path falls back to disabling the offer instead.
export async function workspaceSupplyDeleteOffer(input: { id: string }) {
  await delay(240)
  for (const model of store.models) {
    const index = model.offers.findIndex(offer => offer.id === input.id)
    if (index >= 0) {
      model.offers.splice(index, 1)
      model.updated_at = new Date().toISOString()
      return { removed: true }
    }
  }
  throw new Error(`Mock offer ${input.id} not found`)
}

// Mock counterpart of the dedicated enable/disable route.
export async function workspaceSupplySetOfferEnabled(input: { id: string; enabled: boolean }) {
  await delay(180)
  for (const model of store.models) {
    const offer = model.offers.find(item => item.id === input.id)
    if (offer) {
      offer.enabled = input.enabled
      offer.updated_at = new Date().toISOString()
      return clone(offer)
    }
  }
  throw new Error(`Mock offer ${input.id} not found`)
}

// Mock-only: deep-copy a provider (optionally with its offers). The copy
// starts with zero balance and no API key so the operator re-enters secrets.
export async function workspaceSupplyDuplicateProvider(input: {
  id: string
  name: string
  copy_offers: boolean
}) {
  await delay(350)
  const source = findProvider(input.id)
  const nameHit = store.providers.find(
    item => item.name.trim().toLowerCase() === input.name.trim().toLowerCase()
  )
  if (nameHit) throw new MockConflictError('name', `Provider name "${input.name}" already exists`)
  const slugBase =
    input.name
      .toLowerCase()
      .replace(/[^a-z0-9]+/g, '-')
      .replace(/^-+|-+$/g, '') || 'provider'
  let slug = slugBase
  let index = 2
  while (store.providers.some(item => item.slug === slug)) {
    slug = `${slugBase}-${index}`
    index += 1
  }
  const created: WorkspaceSupplyProvider = {
    ...clone(source),
    id: nextId('mock-p'),
    name: input.name,
    slug,
    api_key_configured: false,
    available_balance: '0.0000',
    created_at: new Date().toISOString(),
    updated_at: new Date().toISOString()
  }
  store.providers.push(created)
  if (input.copy_offers) {
    store.models.forEach(model => {
      const copies = model.offers
        .filter(offer => offer.provider_id === source.id)
        .map(offer => ({
          ...clone(offer),
          id: nextId('mock-o'),
          provider_id: created.id,
          provider_name: created.name,
          created_at: new Date().toISOString(),
          updated_at: new Date().toISOString()
        }))
      model.offers.push(...copies)
    })
  }
  return clone(created)
}

// Mock-only: regenerate a random balance to demo the click-to-refresh flow.
export async function workspaceSupplyRefreshBalance(input: { provider_id: string }) {
  await delay(400)
  const provider = findProvider(input.provider_id)
  provider.available_balance = (Math.random() * 2000).toFixed(4)
  provider.updated_at = new Date().toISOString()
  return clone(provider)
}

export interface MockOfferTestResult {
  ok: boolean
  latency_ms?: number
  error?: string
  error_detail?: string
}

// Mock-only connectivity test with deterministic, demoable rules: a disabled
// provider or a zero balance fails every offer; an upstream model containing
// "deprecated" always fails; everything else succeeds with a stable pseudo
// latency derived from the offer id.
export async function workspaceSupplyTestOffer(input: {
  offer_id: string
}): Promise<MockOfferTestResult> {
  await delay(300)
  for (const model of store.models) {
    const offer = model.offers.find(item => item.id === input.offer_id)
    if (!offer) continue
    const provider = findProvider(offer.provider_id)
    if (!provider.enabled) {
      return {
        ok: false,
        error: 'provider_disabled',
        error_detail: `Provider "${provider.name}" is disabled; its offers are out of routing.`
      }
    }
    if (Number(provider.available_balance) <= 0) {
      return {
        ok: false,
        error: 'zero_balance',
        error_detail: `Provider "${provider.name}" has a zero balance; top up before serving traffic.`
      }
    }
    if (offer.upstream_model.includes('deprecated')) {
      return {
        ok: false,
        error: 'model_not_found',
        error_detail: `Upstream returned 404: model "${offer.upstream_model}" was deprecated and removed from the provider catalog.`
      }
    }
    let hash = 0
    for (const char of offer.id) hash = (hash * 31 + char.charCodeAt(0)) % 100000
    return { ok: true, latency_ms: 80 + (hash % 320) }
  }
  throw new Error(`Mock offer ${input.offer_id} not found`)
}

export async function workspaceSupplyCreditProvider(input: {
  provider_id: string
  amount: string
  idempotency_key: string
}) {
  await delay(320)
  const provider = findProvider(input.provider_id)
  provider.available_balance = addDecimal(provider.available_balance, input.amount)
  provider.updated_at = new Date().toISOString()
  const entry: WorkspaceSupplyLedgerEntry = {
    id: nextId('mock-l'),
    provider_id: provider.id,
    kind: 'credit',
    amount: Number(input.amount).toFixed(4),
    balance_after: provider.available_balance,
    settled_cost: '',
    idempotency_key: input.idempotency_key,
    reservation_id: '',
    created_at: new Date().toISOString()
  }
  store.ledger.push(entry)
  return clone(entry)
}

export async function workspaceSupplyUpsertModel(input: {
  id?: string
  slug: string
  display_name: string
  context_window?: number
  employee_input_price: string
  employee_output_price: string
  employee_cached_input_price: string
  employee_cache_write_price?: string | null
  employee_cache_write_flat_price?: string | null
  employee_cache_write_5m_price?: string | null
  employee_cache_write_1h_price?: string | null
  employee_cache_write_30m_price?: string | null
  employee_cache_write_12h_price?: string | null
  modalities?: string[]
  exposed_protocols?: string[] | null
}) {
  await delay(300)
  const existing = input.id ? findModel(input.id) : undefined
  if (existing) {
    existing.display_name = input.display_name
    existing.context_window = input.context_window ?? 0
    existing.employee_input_price = input.employee_input_price
    existing.employee_output_price = input.employee_output_price
    existing.employee_cached_input_price = input.employee_cached_input_price
    if (input.employee_cache_write_price !== undefined) existing.employee_cache_write_price = input.employee_cache_write_price
    if (input.employee_cache_write_flat_price !== undefined) existing.employee_cache_write_flat_price = input.employee_cache_write_flat_price
    if (input.employee_cache_write_5m_price !== undefined) existing.employee_cache_write_5m_price = input.employee_cache_write_5m_price
    if (input.employee_cache_write_1h_price !== undefined) existing.employee_cache_write_1h_price = input.employee_cache_write_1h_price
    if (input.employee_cache_write_30m_price !== undefined) existing.employee_cache_write_30m_price = input.employee_cache_write_30m_price
    if (input.employee_cache_write_12h_price !== undefined) existing.employee_cache_write_12h_price = input.employee_cache_write_12h_price
    existing.modalities = input.modalities
    if (input.exposed_protocols !== undefined) existing.exposed_protocols = input.exposed_protocols
    existing.updated_at = new Date().toISOString()
    return clone(existing)
  }
  const created: WorkspaceSupplyModel = {
    id: nextId('mock-m'),
    slug: input.slug,
    display_name: input.display_name,
    context_window: input.context_window ?? 0,
    employee_input_price: input.employee_input_price,
    employee_output_price: input.employee_output_price,
    employee_cached_input_price: input.employee_cached_input_price,
    employee_cache_write_price: input.employee_cache_write_price ?? null,
    employee_cache_write_flat_price: input.employee_cache_write_flat_price ?? null,
    employee_cache_write_5m_price: input.employee_cache_write_5m_price ?? null,
    employee_cache_write_1h_price: input.employee_cache_write_1h_price ?? null,
    employee_cache_write_30m_price: input.employee_cache_write_30m_price ?? null,
    employee_cache_write_12h_price: input.employee_cache_write_12h_price ?? null,
    modalities: input.modalities,
    exposed_protocols: input.exposed_protocols ?? null,
    offers: [],
    created_at: new Date().toISOString(),
    updated_at: new Date().toISOString()
  }
  store.models.push(created)
  return clone(created)
}

export async function workspaceSupplyUpsertOffer(input: {
  id?: string
  model_id: string
  provider_id: string
  upstream_model: string
  input_price: string
  output_price: string
  cached_input_price: string
  cache_write_price?: string | null
  cache_write_flat_price?: string | null
  cache_write_5m_price?: string | null
  cache_write_1h_price?: string | null
  cache_write_30m_price?: string | null
  cache_write_12h_price?: string | null
  cache_write_pricing_contract?: string
  max_billable_input_tokens?: number | null
  weight: number
  max_input_tokens: number
  max_output_tokens: number
  enabled: boolean
  protocols?: string[]
}) {
  await delay(300)
  // Weight 999 is a deliberate mock failure so the UI can demonstrate
  // optimistic-update rollback for inline edits; it is far outside any
  // value an operator would type by accident.
  if (input.weight === 999) {
    throw new Error('Mock save failed: weight 999 is the reserved demo trigger for optimistic rollback')
  }
  const model = findModel(input.model_id)
  const provider = findProvider(input.provider_id)
  // The full set derives from the provider's configured Base URLs; a
  // non-empty client selection narrows it, mirroring the real usecase.
  const derived = deriveMockOfferProtocols(provider, input.upstream_model, input.protocols)
  if (provider.base_urls?.openai && input.protocols?.includes('openai_decisions')) derived.push('openai_decisions')
  const protocols =
    input.protocols && input.protocols.length > 0
      ? derived.filter(protocol => input.protocols!.includes(protocol))
      : derived
  const existing = input.id ? model.offers.find(item => item.id === input.id) : undefined
  if (existing) {
    Object.assign(existing, {
      upstream_model: input.upstream_model,
      protocols,
      input_price: input.input_price,
      output_price: input.output_price,
      cached_input_price: input.cached_input_price,
      ...(input.cache_write_price !== undefined ? {cache_write_price:input.cache_write_price} : {}),
      ...(input.cache_write_flat_price !== undefined ? {cache_write_flat_price:input.cache_write_flat_price} : {}),
      ...(input.cache_write_5m_price !== undefined ? {cache_write_5m_price:input.cache_write_5m_price} : {}),
      ...(input.cache_write_1h_price !== undefined ? {cache_write_1h_price:input.cache_write_1h_price} : {}),
      ...(input.cache_write_30m_price !== undefined ? {cache_write_30m_price:input.cache_write_30m_price} : {}),
      ...(input.cache_write_12h_price !== undefined ? {cache_write_12h_price:input.cache_write_12h_price} : {}),
      ...(input.cache_write_pricing_contract !== undefined ? {cache_write_pricing_contract:input.cache_write_pricing_contract} : {}),
      max_billable_input_tokens: input.max_billable_input_tokens ?? null,
      weight: input.weight,
      max_input_tokens: input.max_input_tokens,
      max_output_tokens: input.max_output_tokens,
      enabled: input.enabled,
      updated_at: new Date().toISOString()
    })
    return clone(existing)
  }
  const created: WorkspaceSupplyOffer = {
    id: nextId('mock-o'),
    model_id: model.id,
    provider_id: provider.id,
    provider_name: provider.name,
    protocols,
    upstream_model: input.upstream_model,
    input_price: input.input_price,
    output_price: input.output_price,
    cached_input_price: input.cached_input_price,
    cache_write_price: input.cache_write_price ?? null,
    cache_write_flat_price: input.cache_write_flat_price ?? null,
    cache_write_5m_price: input.cache_write_5m_price ?? null,
    cache_write_1h_price: input.cache_write_1h_price ?? null,
    cache_write_30m_price: input.cache_write_30m_price ?? null,
    cache_write_12h_price: input.cache_write_12h_price ?? null,
    cache_write_pricing_contract: input.cache_write_pricing_contract ?? '',
    max_billable_input_tokens: input.max_billable_input_tokens ?? null,
    weight: input.weight,
    max_input_tokens: input.max_input_tokens,
    max_output_tokens: input.max_output_tokens,
    enabled: input.enabled,
    created_at: new Date().toISOString(),
    updated_at: new Date().toISOString()
  }
  model.offers.push(created)
  model.updated_at = new Date().toISOString()
  return clone(created)
}

// Providers created at runtime have no seeded catalog; the mock upstream then
// offers a generic catalog derived from the provider's configured protocols,
// so the create-provider → import-models loop works end to end.
const DEFAULT_CATALOG_BY_PROTOCOL: Record<string, ProviderCatalogModel[]> = {
  openai_chat_completions: [
    {
      id: 'gpt-4o',
      name: 'GPT-4o',
      protocols: ['openai_chat_completions'],
      context_window: 128000,
      input_price: '2.5000',
      output_price: '10.0000',
      cached_input_price: '1.2500'
    },
    {
      id: 'gpt-4o-mini',
      name: 'GPT-4o mini',
      protocols: ['openai_chat_completions'],
      context_window: 128000,
      input_price: '0.1500',
      output_price: '0.6000',
      cached_input_price: '0.0750'
    },
    {
      id: 'o4-mini',
      name: 'o4-mini',
      protocols: ['openai_chat_completions'],
      context_window: 200000,
      input_price: '1.1000',
      output_price: '4.4000',
      cached_input_price: '0.2750'
    }
  ],
  anthropic_messages: [
    {
      id: 'claude-sonnet-4.5',
      name: 'Claude Sonnet 4.5',
      protocols: ['anthropic_messages'],
      context_window: 200000,
      input_price: '3.0000',
      output_price: '15.0000',
      cached_input_price: '0.3000'
    },
    {
      id: 'claude-opus-4.1',
      name: 'Claude Opus 4.1',
      protocols: ['anthropic_messages'],
      context_window: 200000,
      input_price: '15.0000',
      output_price: '75.0000',
      cached_input_price: '1.5000'
    }
  ],
  gemini_generate_content: [
    {
      id: 'gemini-2.5-pro',
      name: 'Gemini 2.5 Pro',
      protocols: ['gemini_generate_content'],
      context_window: 1048576,
      input_price: '1.2500',
      output_price: '10.0000',
      cached_input_price: '0.3125'
    },
    {
      id: 'gemini-2.5-flash',
      name: 'Gemini 2.5 Flash',
      protocols: ['gemini_generate_content'],
      context_window: 1048576,
      input_price: '0.3000',
      output_price: '2.5000',
      cached_input_price: '0.0750'
    }
  ]
}

export async function workspaceSupplyProviderCatalog(provider_id: string) {
  const provider = findProvider(provider_id)
  // A slower call on purpose: step one of the wizard shows a fetch state.
  await delay(650)
  const seeded = store.catalogs[provider_id]
  const models =
    seeded ??
    provider.protocols.flatMap(protocol => DEFAULT_CATALOG_BY_PROTOCOL[protocol] ?? [])
  return { models: clone(models) }
}

// Mock-only variant for the create-provider drawer: the provider does not
// exist yet, so the candidate models derive from the protocol families of the
// Base URLs the operator has typed into the draft.
export async function workspaceSupplyCatalogByProtocols(families: string[]) {
  await delay(650)
  const models = families.flatMap(
    family => DEFAULT_CATALOG_BY_PROTOCOL[PROTOCOL_BY_FAMILY[family] ?? ''] ?? []
  )
  return { models: clone(models) }
}

export async function workspaceSupplyImportProviderCatalog(input: {
  provider_id: string
  models: ProviderCatalogImportModel[]
}) {
  await delay(450)
  const provider = findProvider(input.provider_id)
  const touched = new Map<string, WorkspaceSupplyModel>()
  for (const item of input.models) {
    let model: WorkspaceSupplyModel
    if (item.model_id) {
      model = findModel(item.model_id)
    } else if (item.model_slug) {
      // Create-or-reuse by slug, mirroring the backend import transaction.
      const slug = item.model_slug
      const existing = store.models.find(candidate => candidate.slug === slug)
      if (existing) {
        model = existing
      } else {
        model = {
          id: nextId('mock-m'),
          slug,
          display_name: item.model_display_name || slug,
          employee_input_price: item.employee_input_price ?? item.input_price ?? '0',
          employee_output_price: item.employee_output_price ?? item.output_price ?? '0',
          employee_cached_input_price: item.employee_cached_input_price ?? item.cached_input_price ?? '0',
          employee_cache_write_price: item.employee_cache_write_price === undefined ? item.cache_write_price ?? null : item.employee_cache_write_price,
          employee_cache_write_flat_price: item.employee_cache_write_flat_price ?? null,
          employee_cache_write_5m_price: item.employee_cache_write_5m_price ?? null,
          employee_cache_write_1h_price: item.employee_cache_write_1h_price ?? null,
          employee_cache_write_30m_price: item.employee_cache_write_30m_price ?? null,
          employee_cache_write_12h_price: item.employee_cache_write_12h_price ?? null,
          modalities: item.model_modalities ?? ['text'],
          offers: [],
          created_at: new Date().toISOString(),
          updated_at: new Date().toISOString()
        }
        store.models.push(model)
      }
    } else {
      throw new Error('model_id or model_slug is required')
    }
    // The full set derives from the provider's configured Base URLs; a
    // non-empty per-entry selection narrows it, mirroring the real usecase.
    const derived = deriveMockOfferProtocols(provider, item.upstream_model, item.protocols)
    if (provider.base_urls?.openai && item.protocols?.includes('openai_decisions')) derived.push('openai_decisions')
    model.offers.push({
      id: nextId('mock-o'),
      model_id: model.id,
      provider_id: provider.id,
      provider_name: provider.name,
      protocols:
        item.protocols && item.protocols.length > 0
          ? derived.filter(protocol => item.protocols!.includes(protocol))
          : derived,
      upstream_model: item.upstream_model,
      input_price: item.input_price,
      output_price: item.output_price,
      cached_input_price: item.cached_input_price,
      cache_write_price: item.cache_write_price ?? null,
      cache_write_flat_price: item.cache_write_flat_price ?? null,
      cache_write_5m_price: item.cache_write_5m_price ?? null,
      cache_write_1h_price: item.cache_write_1h_price ?? null,
      cache_write_30m_price: item.cache_write_30m_price ?? null,
      cache_write_12h_price: item.cache_write_12h_price ?? null,
      cache_write_pricing_contract: item.cache_write_pricing_contract ?? '',
      max_billable_input_tokens: item.max_billable_input_tokens ?? null,
      weight: item.weight,
      max_input_tokens: item.max_input_tokens,
      max_output_tokens: item.max_output_tokens,
      enabled: item.enabled,
      created_at: new Date().toISOString(),
      updated_at: new Date().toISOString()
    })
    model.updated_at = new Date().toISOString()
    touched.set(model.id, model)
  }
  return { items: clone([...touched.values()]) }
}
