// Feature endpoints: routing, catalog, and chat
import { apiGet, apiPost } from '../client'
import type {
  CatalogModel,
  CatalogModelDetail,
  CatalogModelsList,
  CatalogModelPerformance,
  CatalogModelPerformanceSummary,
  CatalogModelPerformanceTokens,
  CatalogModelPerformanceTrends,
  Paged,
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
        q?: string
        status?: RoutingStatus | 'all'
        page?: number
        page_size?: number
      }
): Promise<Paged<RoutingRule>> {
  const params = typeof input === 'string' ? {} : input
  return apiGet('/api/v1/routing/policy/list', params, {  })
}

export async function routingPolicyGet(input: {
  policy_id: string
}): Promise<{ policy: RoutingRule | null }> {
  return apiGet('/api/v1/routing/policy/get', input, {  })
}

export async function routingPolicyMetrics(input: {
  policy_id: string
  range: '1h' | '1d' | '7d' | 'custom'
  from?: string
  to?: string
}): Promise<RoutingPolicyMetrics> {
  return apiGet('/api/v1/routing/policy/metrics', input, {  })
}

export async function routingPolicyCreate(input: {
  name: string
  status?: RoutingStatus
  api_key_scope: RoutingAPIKeyScope
  api_key_ids: string[]
  priority: number
  allowed_models: string[]
  fallback_mode: string
  fallback_chains?: RoutingFallbackChain[]
}): Promise<RoutingRule> {
  return apiPost('/api/v1/routing/policy/create', input, {  })
}

export async function routingPolicyUpdate(input: {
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
  return apiPost('/api/v1/routing/policy/update', input, {  })
}

export async function routingPolicySetStatus(input: {
  policy_id: string
  status: RoutingStatus
}): Promise<RoutingRule> {
  return apiPost('/api/v1/routing/policy/set_status', input, {  })
}

export async function routingPolicyDelete(input: {
  policy_id: string
}): Promise<{ ok: boolean }> {
  return apiPost('/api/v1/routing/policy/delete', input, {  })
}

export async function routingPolicyBind(input: {
  policy_id: string
  api_key_id: string
}): Promise<{ ok: boolean }> {
  return apiPost('/api/v1/routing/policy/bind', input, {  })
}

export async function routingPolicyUnbind(input: {
  policy_id: string
  api_key_id: string
}): Promise<{ ok: boolean }> {
  return apiPost('/api/v1/routing/policy/unbind', input, {  })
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
}

export async function modelsList(query: ModelsListQuery = {}): Promise<CatalogModelsList> {
  return apiGet('/api/v1/models/list', query, {
        cache: undefined
  })
}

export async function modelsSummary(): Promise<{ total: number }> {
  return apiGet('/api/v1/models/summary', {}, {  })
}

export async function modelsDetail(query: {
  slug: string
  include_performance?: boolean
}): Promise<CatalogModelDetail> {
  return apiGet('/api/v1/models/detail', query, {
        cache: undefined
  })
}

export async function modelsPerformance(query: {
  slug: string
  range?: '7d'
}): Promise<CatalogModelPerformance> {
  return apiGet('/api/v1/models/performance', query, {  })
}

type ModelsPerformanceQuery = {
  slug: string
  range: '7d'
}

export async function modelsPerformanceSummary(
  query: ModelsPerformanceQuery
): Promise<CatalogModelPerformanceSummary> {
  return apiGet('/api/v1/models/performance/summary', query, {  })
}

export async function modelsPerformanceTokens(
  query: ModelsPerformanceQuery
): Promise<CatalogModelPerformanceTokens> {
  return apiGet('/api/v1/models/performance/tokens', query, {  })
}

export async function modelsPerformanceTrends(
  query: ModelsPerformanceQuery
): Promise<CatalogModelPerformanceTrends> {
  return apiGet('/api/v1/models/performance/trends', query, {  })
}

export async function modelsTop(
  query: { limit?: number; window?: '7d' | '30d' | '90d' } = {}
): Promise<{ items: CatalogModel[] }> {
  return apiGet('/api/v1/models/top', query, {  })
}
