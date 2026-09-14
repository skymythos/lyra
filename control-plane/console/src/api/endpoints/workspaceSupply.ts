import { apiGet, apiPost } from '../client'

export type ProviderProtocolFamily = 'openai' | 'anthropic' | 'gemini'
export type ProviderBaseURLs = Partial<Record<ProviderProtocolFamily, string>>

/** IDs and decimal amounts are strings because the supply API must not lose precision in JavaScript. */
export interface WorkspaceSupplyProvider {
  id: string
  name: string
  protocol: ProviderProtocolFamily
  base_urls?: ProviderBaseURLs
  slug: string
  vendor: string
  protocols: string[]
  base_url: string
  api_key_configured: boolean
  enabled: boolean
  // Optional operator-facing reason the provider is out of routing (mock/demo
  // only; the real API does not populate this yet).
  status_reason?: 'manual' | 'zero_balance' | 'key_missing' | null
  available_balance: string
  created_at: string
  updated_at: string
}

export interface WorkspaceSupplyOffer {
  id: string
  model_id: string
  provider_id: string
  provider_name: string
  protocols: string[]
  upstream_model: string
  input_price: string
  output_price: string
  cached_input_price: string
  weight: number
  max_input_tokens: number
  max_output_tokens: number
  enabled: boolean
  created_at: string
  updated_at: string
}

export interface WorkspaceSupplyModel {
  id: string
  slug: string
  display_name: string
  employee_input_price: string
  employee_output_price: string
  employee_cached_input_price: string
  /** Supported input modalities. Older backends omit this field; treat missing as ['text']. */
  modalities?: string[]
  offers: WorkspaceSupplyOffer[]
  created_at: string
  updated_at: string
}

export interface WorkspaceSupplyLedgerEntry {
  id: string
  provider_id: string
  kind: string
  amount: string
  balance_after: string
  settled_cost: string
  idempotency_key: string
  reservation_id: string
  created_at: string
}

export function workspaceSupplyProviders(signal?: AbortSignal) {
  return apiGet<{ items: WorkspaceSupplyProvider[] }>(
    '/api/v1/supply/providers',
    {},
    { cache: 'no-store', signal }
  )
}

export function workspaceSupplyModels(signal?: AbortSignal) {
  return apiGet<{ items: WorkspaceSupplyModel[] }>(
    '/api/v1/supply/models',
    {},
    { cache: 'no-store', signal }
  )
}

export function workspaceSupplyLedger(input: { provider_id: string; signal?: AbortSignal }) {
  return apiGet<{ items: WorkspaceSupplyLedgerEntry[] }>(
    '/api/v1/supply/providers/ledger',
    { provider_id: input.provider_id },
    { cache: 'no-store', signal: input.signal }
  )
}

export function workspaceSupplyUpsertProvider(input: {
  id?: string
  name: string
  slug: string
  vendor?: string
  base_urls: ProviderBaseURLs
  api_key?: string
  enabled: boolean
}) {
  return apiPost<WorkspaceSupplyProvider>('/api/v1/supply/providers/upsert', input, {})
}

/** Built-in provider preset served by GET /api/v1/supply/provider-templates. */
export interface SupplyProviderTemplate {
  key: string
  name: string
  icon: string
  /** Localized description keyed by 'zh-CN' / 'en-US'. */
  description: Record<string, string>
  base_urls: ProviderBaseURLs
  key_hint?: string
  docs_url?: string
}

export function workspaceSupplyProviderTemplates(signal?: AbortSignal) {
  return apiGet<{ templates: SupplyProviderTemplate[] }>(
    '/api/v1/supply/provider-templates',
    {},
    { cache: 'no-store', signal }
  )
}

export function workspaceSupplyCreditProvider(input: {
  provider_id: string
  amount: string
  idempotency_key: string
}) {
  return apiPost<WorkspaceSupplyLedgerEntry>('/api/v1/supply/providers/credit', input, {
    idempotent: false
  })
}

export function workspaceSupplyDeleteProvider(id: string) {
  return apiPost<{ deleted: boolean }>('/api/v1/supply/providers/delete', { id }, {})
}

export function workspaceSupplyUpsertModel(input: {
  id?: string
  slug: string
  display_name: string
  employee_input_price: string
  employee_output_price: string
  employee_cached_input_price: string
  modalities?: string[]
}) {
  return apiPost<WorkspaceSupplyModel>('/api/v1/supply/models/upsert', input, {})
}

export function workspaceSupplyDeleteModel(id: string) {
  return apiPost<{ deleted: boolean }>('/api/v1/supply/models/delete', { id }, {})
}

export function workspaceSupplyUpsertOffer(input: {
  id?: string
  model_id: string
  provider_id: string
  upstream_model: string
  input_price: string
  output_price: string
  cached_input_price: string
  weight: number
  max_input_tokens: number
  max_output_tokens: number
  enabled: boolean
}) {
  return apiPost<WorkspaceSupplyOffer>('/api/v1/supply/model-offers/upsert', input, {})
}

export function workspaceSupplyDeleteOffer(id: string) {
  return apiPost<{ deleted: boolean }>('/api/v1/supply/model-offers/delete', { id }, {})
}

/** Dedicated enable/disable path: flips a quote's status without resending pricing or routing fields. */
export function workspaceSupplySetOfferEnabled(input: { id: string; enabled: boolean }) {
  return apiPost<WorkspaceSupplyOffer>('/api/v1/supply/model-offers/status', input, {})
}

/** Safe member-visible catalog projection. It intentionally excludes offers and procurement data. */
export interface PlatformModel {
  /** Stable logical invocation ID. */
  id: string
  /** Numeric logical model record ID for administrator mutations. */
  model_id: string
  display_name: string
  protocols: string[]
  /** Supported input modalities. Older backends omit this field; treat missing as ['text']. */
  modalities?: string[]
  providers: Array<{ id: string; name: string; enabled: boolean }>
  provider_count: number
  max_input_tokens: number
  max_output_tokens: number
  employee_input_price: string
  employee_output_price: string
  employee_cached_input_price: string
  enabled: boolean
}

export function platformModels(signal?: AbortSignal) {
  return apiGet<{ items: PlatformModel[] }>(
    '/api/v1/platform/models',
    {},
    {
      cache: 'no-store',
      signal
    }
  )
}

export interface ProviderCatalogModel {
  id: string
  name: string
  protocols: string[]
  context_window?: number | null
  input_price?: string | null
  output_price?: string | null
  cached_input_price?: string | null
  raw_pricing?: unknown
}

export function workspaceSupplyProviderCatalog(provider_id: string) {
  return apiPost<{ models: ProviderCatalogModel[] }>(
    '/api/v1/supply/providers/catalog',
    { provider_id },
    {
      cache: 'no-store'
    }
  )
}

// Catalog preview for the create-provider drawer: the provider does not exist
// yet, so the backend probes the given OpenAI base URL directly (api_key is
// optional; when blank the probe goes out without Authorization).
export function workspaceSupplyCatalogPreview(baseUrl: string, apiKey: string) {
  return apiPost<{ models: ProviderCatalogModel[] }>(
    '/api/v1/supply/providers/catalog-preview',
    { base_url: baseUrl, api_key: apiKey },
    {
      cache: 'no-store'
    }
  )
}

export interface ProviderCatalogImportModel {
  model_id: string
  upstream_model: string
  input_price: string
  output_price: string
  cached_input_price: string
  max_input_tokens: number
  max_output_tokens: number
  weight: number
  enabled: boolean
}

export function workspaceSupplyResetModelAffinity(input: { key_id: string; model_id: string }) {
  return apiPost<{ reset: boolean }>('/api/v1/supply/model-affinities/reset', input, {})
}

export function workspaceSupplyImportProviderCatalog(input: {
  provider_id: string
  models: ProviderCatalogImportModel[]
}) {
  return apiPost<{ items: WorkspaceSupplyModel[] }>('/api/v1/supply/providers/import', input, {})
}
