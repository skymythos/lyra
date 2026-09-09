// Feature endpoints: routing / catalog / chat / notification / privacy
import { apiGet, apiPost } from '../client'
import type {
  AppNotification,
  CatalogModel,
  CatalogModelDetail,
  CatalogModelsList,
  CatalogModelPerformance,
  CatalogModelPerformanceSummary,
  CatalogModelPerformanceTokens,
  CatalogModelPerformanceTrends,
  ExportType,
  NewsList,
  NewsPost,
  Paged,
  PrivacyExport,
  RoutingAPIKeyScope,
  RoutingFallbackChain,
  RoutingPolicyMetrics,
  RoutingRule,
  RoutingStatus
} from '../types'

// ─── Routing ───────────────────────────────────────────────────────────
export async function routingPolicyList(
  input:
    | string
    | {
        workspace_id: string
        q?: string
        status?: RoutingStatus | 'all'
        page?: number
        page_size?: number
      }
): Promise<Paged<RoutingRule>> {
  const params = typeof input === 'string' ? { workspace_id: input } : input
  return apiGet('/api/v1/routing/policy/list', params, { withWorkspace: false })
}

export async function routingPolicyGet(input: {
  workspace_id: string
  policy_id: string
}): Promise<{ policy: RoutingRule | null }> {
  return apiGet('/api/v1/routing/policy/get', input, { withWorkspace: false })
}

export async function routingPolicyMetrics(input: {
  workspace_id: string
  policy_id: string
  range: '1h' | '1d' | '7d' | 'custom'
  from?: string
  to?: string
}): Promise<RoutingPolicyMetrics> {
  return apiGet('/api/v1/routing/policy/metrics', input, { withWorkspace: false })
}

export async function routingPolicyCreate(input: {
  workspace_id: string
  name: string
  status?: RoutingStatus
  api_key_scope: RoutingAPIKeyScope
  api_key_ids: string[]
  priority: number
  allowed_models: string[]
  fallback_mode: string
  fallback_chains?: RoutingFallbackChain[]
}): Promise<RoutingRule> {
  return apiPost('/api/v1/routing/policy/create', input, { withWorkspace: false })
}

export async function routingPolicyUpdate(input: {
  workspace_id: string
  policy_id: string
  name: string
  status?: RoutingStatus
  api_key_scope: RoutingAPIKeyScope
  api_key_ids: string[]
  priority: number
  allowed_models: string[]
  fallback_mode: string
  fallback_chains?: RoutingFallbackChain[]
}): Promise<RoutingRule> {
  return apiPost('/api/v1/routing/policy/update', input, { withWorkspace: false })
}

export async function routingPolicySetStatus(input: {
  workspace_id: string
  policy_id: string
  status: RoutingStatus
}): Promise<RoutingRule> {
  return apiPost('/api/v1/routing/policy/set_status', input, { withWorkspace: false })
}

export async function routingPolicyDelete(input: {
  workspace_id: string
  policy_id: string
}): Promise<{ ok: boolean }> {
  return apiPost('/api/v1/routing/policy/delete', input, { withWorkspace: false })
}

export async function routingPolicyBind(input: {
  workspace_id: string
  policy_id: string
  api_key_id: string
}): Promise<{ ok: boolean }> {
  return apiPost('/api/v1/routing/policy/bind', input, { withWorkspace: false })
}

export async function routingPolicyUnbind(input: {
  workspace_id: string
  policy_id: string
  api_key_id: string
}): Promise<{ ok: boolean }> {
  return apiPost('/api/v1/routing/policy/unbind', input, { withWorkspace: false })
}

// ─── Catalog ───────────────────────────────────────────────────────────
export interface ModelsListQuery extends Record<string, unknown> {
  family?: string
  protocol?: string
  capability?: string
  context?: number
  q?: string
  price_min?: number
  price_max?: number
  status?: string
  billing_unit?: string
  workspace_id?: string
}

export async function modelsList(query: ModelsListQuery = {}): Promise<CatalogModelsList> {
  return apiGet('/api/v1/models/list', query, {
    withWorkspace: false,
    cache: query.workspace_id ? 'no-store' : undefined
  })
}

export async function modelsSummary(): Promise<{ total: number }> {
  return apiGet('/api/v1/models/summary', {}, { withWorkspace: false })
}

export async function modelsDetail(query: {
  slug: string
  workspace_id?: string
  include_performance?: boolean
}): Promise<CatalogModelDetail> {
  return apiGet('/api/v1/models/detail', query, {
    withWorkspace: false,
    cache: query.workspace_id ? 'no-store' : undefined
  })
}

export async function modelsPerformance(query: {
  slug: string
  range?: '7d'
}): Promise<CatalogModelPerformance> {
  return apiGet('/api/v1/models/performance', query, { withWorkspace: false })
}

type ModelsPerformanceQuery = {
  slug: string
  range: '7d'
}

export async function modelsPerformanceSummary(
  query: ModelsPerformanceQuery
): Promise<CatalogModelPerformanceSummary> {
  return apiGet('/api/v1/models/performance/summary', query, { withWorkspace: false })
}

export async function modelsPerformanceTokens(
  query: ModelsPerformanceQuery
): Promise<CatalogModelPerformanceTokens> {
  return apiGet('/api/v1/models/performance/tokens', query, { withWorkspace: false })
}

export async function modelsPerformanceTrends(
  query: ModelsPerformanceQuery
): Promise<CatalogModelPerformanceTrends> {
  return apiGet('/api/v1/models/performance/trends', query, { withWorkspace: false })
}

export async function modelsTop(
  query: { limit?: number; window?: '7d' | '30d' | '90d' } = {}
): Promise<{ items: CatalogModel[] }> {
  return apiGet('/api/v1/models/top', query, { withWorkspace: false })
}

export async function modelsByApiKey(api_key: string): Promise<{
  api_key_prefix: string
  billing_type: string
  available_models: CatalogModel[]
  plan_context: { tier: string; monthly_credit_limit: number; credits_used: number }
}> {
  return apiPost(
    '/api/v1/models/by_api_key',
    { api_key },
    { withWorkspace: false, idempotent: false }
  )
}

// ─── News ─────────────────────────────────────────────────────────────
export async function newsList(
  query: { page?: number; page_size?: number; model_slug?: string } = {}
): Promise<NewsList> {
  return apiGet('/api/v1/news/list', query, { withWorkspace: false })
}

export async function newsGet(slug: string): Promise<NewsPost> {
  return apiGet('/api/v1/news/get', { slug }, { withWorkspace: false })
}

// ─── Notifications ─────────────────────────────────────────────────────
export async function notificationUnreadCount(): Promise<{ unread: number }> {
  return apiGet('/api/v1/notification/unread_count', {}, { withWorkspace: false })
}

export async function notificationList(
  input: { filter?: 'all' | 'unread'; page?: number; page_size?: number } = {}
): Promise<Paged<AppNotification>> {
  return apiGet('/api/v1/notification/list', input, { withWorkspace: false })
}

export async function notificationRead(
  notification_id: string
): Promise<{ ok: boolean; unread: number }> {
  return apiPost('/api/v1/notification/read', { notification_id }, { withWorkspace: false })
}

export async function notificationReadAll(): Promise<{ ok: boolean; marked: number }> {
  return apiPost('/api/v1/notification/read_all', {}, { withWorkspace: false })
}

// ─── Privacy ───────────────────────────────────────────────────────────
export async function privacyExportList(workspace_id: string): Promise<{ items: PrivacyExport[] }> {
  return apiGet('/api/v1/privacy/export/list', { workspace_id }, { withWorkspace: false })
}

export async function privacyExportCreate(input: {
  workspace_id: string
  type: ExportType
}): Promise<PrivacyExport> {
  return apiPost('/api/v1/privacy/export/create', input, { withWorkspace: false })
}

export async function privacyExportDownloadUrl(input: {
  workspace_id: string
  export_id: string
}): Promise<{ url: string; expires_at: string; sha256: string }> {
  return apiGet('/api/v1/privacy/export/download_url', input, { withWorkspace: false })
}
