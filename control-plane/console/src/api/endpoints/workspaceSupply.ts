import { apiGet, apiPost, resolveToast, type ToastControl } from '../client'

export type ProviderProtocolFamily = 'openai' | 'anthropic' | 'gemini' | 'typesafe'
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
  created_at: string
  updated_at: string
}

export interface WorkspaceSupplyModel {
  id: string
  slug: string
  display_name: string
  /** Operator-declared context window in tokens; 0/missing means "follow offers". */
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
  /** Supported input modalities. Older backends omit this field; treat missing as ['text']. */
  modalities?: string[]
  /** Null inherits available native protocols; an empty list exposes none. */
  exposed_protocols?: string[] | null
  /** Original model manufacturer; empty means unidentified. */
  manufacturer?: string
  manufacturer_source?: string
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
}, toast?: ToastControl) {
  return apiPost<WorkspaceSupplyProvider>('/api/v1/supply/providers/upsert', input, {
    toast: resolveToast(toast, { success: { zh: '供应商已保存', en: 'Provider saved' } })
  })
}

/** Administrator-only reveal of a provider's stored upstream credential. */
export function workspaceSupplyProviderKey(input: { provider_id: string; signal?: AbortSignal }) {
  return apiGet<{ api_key: string }>(
    '/api/v1/supply/providers/key',
    { provider_id: input.provider_id },
    { cache: 'no-store', signal: input.signal }
  )
}

/** Built-in provider preset served by GET /api/v1/supply/provider-templates. */
export interface SupplyProviderTemplate {
  key: string
  name: string
  icon: string
  /** Site-relative logo path (e.g. /vendors/openai.svg) from the template yaml. */
  logo?: string
  /** Localized description keyed by 'zh-CN' / 'en-US'. */
  description: Record<string, string>
  base_urls: ProviderBaseURLs
  key_hint?: string
  docs_url?: string
  /** First-party presets whose /models serves inline prices: the create drawer fetches the catalog automatically once the key is filled. */
  catalog_auto_fetch?: boolean
  /** Declares the upstream balance endpoint; templates without it render no refresh button on the balance field. */
  balance_query?: { path: string; style: string; currency?: string }
}

export function workspaceSupplyProviderTemplates(signal?: AbortSignal) {
  return apiGet<{ templates: SupplyProviderTemplate[] }>(
    '/api/v1/supply/provider-templates',
    {},
    { cache: 'no-store', signal }
  )
}

/** Upstream balance answered by the template-declared probe endpoint. */
export interface WorkspaceSupplyBalanceProbe {
  available: boolean
  currency: string
  total: string
  /** Non-chosen currency entries, e.g. a CNY balance beside a USD one. */
  alternatives: Array<{ currency: string; total: string }>
}

/**
 * Queries the upstream balance for a saved provider (provider_id) or for
 * draft credentials (vendor + base_url + api_key) before anything persists.
 * Callers own the result and error presentation.
 */
export function workspaceSupplyBalanceProbe(input: {
  provider_id?: string
  vendor?: string
  base_url?: string
  api_key?: string
}) {
  return apiPost<WorkspaceSupplyBalanceProbe>(
    '/api/v1/supply/providers/balance-probe',
    input,
    { idempotent: false }
  )
}

export function workspaceSupplyCreditProvider(input: {
  provider_id: string
  amount: string
  idempotency_key: string
}, toast?: ToastControl) {
  return apiPost<WorkspaceSupplyLedgerEntry>('/api/v1/supply/providers/credit', input, {
    idempotent: false,
    toast: resolveToast(toast, { success: { zh: '充值成功', en: 'Balance credited' } })
  })
}

/**
 * Sets the provider's recorded balance to the exact upstream amount. The
 * server computes the signed delta atomically, so callers pass the exact
 * decimal string from the probe and never a client-rounded difference.
 */
export function workspaceSupplyAdjustProvider(input: {
  provider_id: string
  target_balance: string
  idempotency_key: string
}, toast?: ToastControl) {
  return apiPost<WorkspaceSupplyLedgerEntry>('/api/v1/supply/providers/adjust', input, {
    idempotent: false,
    toast: resolveToast(toast, { success: { zh: '余额已同步', en: 'Balance synced' } })
  })
}

export function workspaceSupplyDeleteProvider(id: string, toast?: ToastControl) {
  return apiPost<{ deleted: boolean }>('/api/v1/supply/providers/delete', { id }, {
    toast: resolveToast(toast, { success: { zh: '供应商已删除', en: 'Provider deleted' } })
  })
}

export function workspaceSupplyUpsertModel(input: {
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
  /** Manual manufacturer override; empty keeps the stored value. */
  manufacturer?: string
}, toast?: ToastControl) {
  return apiPost<WorkspaceSupplyModel>('/api/v1/supply/models/upsert', input, {
    toast: resolveToast(toast, { success: { zh: '模型已保存', en: 'Model saved' } })
  })
}

export function workspaceSupplyDeleteModel(id: string, toast?: ToastControl) {
  return apiPost<{ deleted: boolean }>('/api/v1/supply/models/delete', { id }, {
    toast: resolveToast(toast, { success: { zh: '模型已删除', en: 'Model deleted' } })
  })
}

export function workspaceSupplyUpsertOffer(input: {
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
  /**
   * Operator-narrowed endpoint shapes for this model. The backend intersects
   * the list with the full set derived from the provider's base URLs; omit or
   * send empty to serve every protocol the configured endpoints support.
   */
  protocols?: string[]
}, toast?: ToastControl) {
  return apiPost<WorkspaceSupplyOffer>('/api/v1/supply/model-offers/upsert', input, {
    toast: resolveToast(toast, { success: { zh: '报价已保存', en: 'Offer saved' } })
  })
}

export function workspaceSupplyDeleteOffer(id: string, toast?: ToastControl) {
  return apiPost<{ deleted: boolean }>('/api/v1/supply/model-offers/delete', { id }, {
    toast: resolveToast(toast, { success: { zh: '报价已删除', en: 'Offer deleted' } })
  })
}

/** Dedicated enable/disable path: flips a quote's status without resending pricing or routing fields. */
export function workspaceSupplySetOfferEnabled(
  input: { id: string; enabled: boolean },
  toast?: ToastControl
) {
  return apiPost<WorkspaceSupplyOffer>('/api/v1/supply/model-offers/status', input, {
    toast: resolveToast(toast, {
      success: input.enabled
        ? { zh: '报价已启用', en: 'Offer enabled' }
        : { zh: '报价已停用', en: 'Offer disabled' }
    })
  })
}

/** Safe member-visible catalog projection. It intentionally excludes offers and procurement data. */
export interface PlatformModel {
  /** Stable logical invocation ID. */
  id: string
  /** Numeric logical model record ID for administrator mutations. */
  model_id: string
  display_name: string
  protocols: string[]
  /** Operator-declared context window in tokens; 0/missing means "follow offers". */
  context_window?: number | null
  /** Supported input modalities. Older backends omit this field; treat missing as ['text']. */
  modalities?: string[]
  /** Original model manufacturer ("who made it"); empty means unidentified. */
  manufacturer?: string
  /** How the manufacturer was set: prefix/rule (inferred) or manual. */
  manufacturer_source?: string
  providers: Array<{ id: string; name: string; enabled: boolean; protocols?: string[] }>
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

/** One manufacturer dictionary entry served by the backend config. */
export interface ManufacturerInfo {
  key: string
  logo: string
}

export function supplyManufacturers(signal?: AbortSignal) {
  return apiGet<{ manufacturers: ManufacturerInfo[] }>(
    '/api/v1/supply/manufacturers',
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
  /** Inferred manufacturer so the import drawer can badge rows up front. */
  manufacturer?: string
  manufacturer_source?: string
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
// yet, so the backend probes the first filled base-URL family directly with
// that family's native contract (api_key is optional; when blank the probe
// goes out without Authorization).
export function workspaceSupplyCatalogPreview(baseUrls: Record<string, string>, apiKey: string) {
  return apiPost<{ models: ProviderCatalogModel[] }>(
    '/api/v1/supply/providers/catalog-preview',
    { base_urls: baseUrls, api_key: apiKey },
    {
      cache: 'no-store'
    }
  )
}

export interface ProviderCatalogImportModel {
  /** Existing logical model binding. Omit when model_slug creates a new one. */
  model_id?: string
  /** Create-or-reuse a logical model by slug inside the import transaction. */
  model_slug?: string
  /** Display name for slug-created models; defaults to the slug. */
  model_display_name?: string
  model_modalities?: string[]
  employee_input_price?: string
  employee_output_price?: string
  employee_cached_input_price?: string
  employee_cache_write_price?: string | null
  employee_cache_write_flat_price?: string | null
  employee_cache_write_5m_price?: string | null
  employee_cache_write_1h_price?: string | null
  employee_cache_write_30m_price?: string | null
  employee_cache_write_12h_price?: string | null
  upstream_model: string
  /**
   * Optional operator-narrowed protocol subset for this offer. The backend
   * intersects it with the set derived from the provider's configured base
   * URLs; omit or send empty to serve every protocol the endpoints support.
   */
  protocols?: string[]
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
  max_input_tokens: number
  max_output_tokens: number
  weight: number
  enabled: boolean
}

export function workspaceSupplyImportProviderCatalog(input: {
  provider_id: string
  models: ProviderCatalogImportModel[]
}, toast?: ToastControl) {
  return apiPost<{ items: WorkspaceSupplyModel[] }>('/api/v1/supply/providers/import', input, {
    toast: resolveToast(toast, { success: { zh: '模型导入完成', en: 'Models imported' } })
  })
}
