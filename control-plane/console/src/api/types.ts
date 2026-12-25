// Shared TypeScript types for the API layer. Mirrors platform spec v2.

// ─── Envelope ──────────────────────────────────────────────────────────
export interface Envelope<T> {
  code: number
  message: string
  data: T | null
}

export interface Paged<T> {
  items: T[]
  total: number
  page: number
  page_size: number
  has_next: boolean
}

// ─── Auth / Account ────────────────────────────────────────────────────
export type UserLocale = 'zh-CN' | 'en-US'
export interface AuthUser {
  id: string
  name: string
  email: string
  avatar_url: string | null
  locale: UserLocale
  locale_confirmed?: boolean
  timezone?: string | null
  last_login_at: string | null
  password_changed_at: string | null
}

export interface AccessSession {
  access_token: string
  expires_in: number
  user: AuthUser
}

export type AuthenticationResult = AccessSession

// ─── Platform members ───────────────────────────────────────────────────
export type MemberRole = 'admin' | 'member'
export type MemberStatus = 'active' | 'suspended'

export interface KeyLimits {
  day_limit_usd?: number | null
  d7_limit_usd?: number | null
  d30_limit_usd?: number | null
}

export interface Member {
  user_id: string
  id: string
  name: string
  email: string
  avatar_url?: string | null
  role: MemberRole
  status: MemberStatus
  access_status: MemberStatus
  account_status?: 'active' | 'closing' | 'closed'
  month_spend_usd: number
  joined_at: string | null
  last_active_at: string | null
  removed_at?: string | null
  is_platform_creator?: boolean
  spend_limits?: SpendLimits
}

// ─── API Keys ──────────────────────────────────────────────────────────
export type ApiKeyStatus = 'active' | 'disabled'
export type ApiKeyScopeType = 'user' | 'project'

// ─── Projects ──────────────────────────────────────────────────────────
export type ProjectStatus = 'active' | 'disabled'

export interface ProjectMember {
  user_id: string
  name: string
  email: string
  avatar_url?: string | null
  joined_at: string
}

export interface Project {
  id: string
  name: string
  description: string
  status: ProjectStatus
  created_at: string
  updated_at: string
  members: ProjectMember[]
  has_key: boolean
  key?: ProjectKeyRef
}

export interface ProjectKeyRef {
  id: string
  request_prefix: string
  status: ApiKeyStatus
}

export interface ApiKey {
  id: string
  scope_type: ApiKeyScopeType
  user_id: string
  project_id?: string
  name: string
  owner_name?: string
  use?: string
  day_spend_usd: number
  d7_spend_usd: number
  d30_spend_usd: number
  day_limit_usd: number | null
  d7_limit_usd: number | null
  d30_limit_usd: number | null
  day_remaining_usd: number | null
  d7_remaining_usd: number | null
  d30_remaining_usd: number | null
  status: ApiKeyStatus
  request_prefix: string
  created_at: string
  last_used_at?: string | null
  auto_created: boolean
  can_reveal?: boolean
  limits_anchor?: string | null
}

export interface SpendLimitPeriod {
  period_days: 1 | 7 | 30
  limit_usd: string | null
  spent_usd: string | null
  reserved_usd: string | null
  remaining_usd: string | null
  period_started_at: string | null
  resets_at: string | null
}

export interface SpendLimits {
  periods: SpendLimitPeriod[]
  limits_anchor: string | null
}

// ─── Billing ───────────────────────────────────────────────────────────
export interface BillingUsageRecord {
  period_start: string
  period_end: string
  timezone: string
  requests: number
  input_tokens: number
  output_tokens: number
  amount_usd: string
  currency: 'USD'
}

// ─── Routing ───────────────────────────────────────────────────────────
export type RoutingStatus = 'active' | 'paused'
export type FallbackMode = 'auto' | 'explicit'
export type RoutingAPIKeyScope = 'all' | 'selected'

export interface RoutingFallbackChain {
  primary_model: string
  fallback_models: string[]
}

export interface RoutingRule {
  id: string
  name: string
  status: RoutingStatus
  api_key_scope: RoutingAPIKeyScope
  priority: number
  allowed_models: string[]
  fallback_mode: FallbackMode
  fallback_chains: RoutingFallbackChain[]
  bound_api_key_ids: string[]
  version: number
  updated_at: string
}

export interface RoutingPolicyMetrics {
  policy_id: string
  total_hits: number
  points: Array<{ ts: string; hits: number }>
  range: '1h' | '1d' | '7d' | 'custom'
  from: string
  to: string
  bucket_seconds: number
  data_status: 'complete' | 'empty'
  sampled_at: string
}

// ─── Usage ─────────────────────────────────────────────────────────────
export type UsageRange = '1h' | '1d' | 'today' | '7d' | '30d' | 'month' | 'custom'

export interface UsageSummary {
  requests: number
  input_tokens: number
  output_tokens: number
  cost_usd: number
  fallback_request_count: number
  range: { from: string; to: string }
}

export interface UsagePoint {
  ts: string
  label?: string
  value: number
}

export type TokenTrendDataStatus = 'complete' | 'partial' | 'empty' | 'unavailable'
export type TokenTrendPreset = '1h' | '1d' | '7d' | '30d'
export type TokenTrendRange = TokenTrendPreset | 'custom'

export interface TokenTrendBuckets {
  input_tokens: number
  cached_input_tokens: number
  cache_write_5m_tokens: number
  cache_write_1h_tokens: number
  output_tokens: number
  reasoning_tokens: number
  total_tokens: number
}

export interface TokenTrendPoint extends TokenTrendBuckets {
  ts: string
}

export interface TokenTrend {
  range: TokenTrendRange
  from: string
  to: string
  bucket_seconds: number
  data_status: TokenTrendDataStatus
  sampled_at?: string
  totals: TokenTrendBuckets
  points: TokenTrendPoint[]
}

export interface PromptTokenBuckets {
  input_tokens: number
  cached_tokens?: number
  cache_write_5m_tokens?: number
  cache_write_1h_tokens?: number
}

export interface UsageSplitRow extends PromptTokenBuckets {
  id: string
  label: string
  subtitle?: string
  cost_usd: number
  requests: number
  output_tokens: number
  share_pct: number
}

export interface ModelMetric extends PromptTokenBuckets {
  model: string
  requests: number
  first_token_ms_p50: number
  first_token_ms_p95: number
  full_p50_ms: number
  full_p95_ms: number
  success_rate_percent: number
  output_tokens: number
  cost_usd: number
  health: {
    observed_requests: number
    eligible_requests: number
    successful_requests: number
    success_rate_percent: number | null
    fallback_requests: number
    first_output_ms_p50: number | null
    first_output_ms_p95: number | null
    full_ms_p50: number | null
    full_ms_p95: number | null
  } | null
}

export interface ModelMetricsResponse {
  items: ModelMetric[]
  data_status: 'complete' | 'empty' | 'partial' | 'unavailable'
  usage_data_status: 'complete' | 'empty' | 'partial' | 'unavailable'
  health_data_status: 'complete' | 'empty' | 'partial' | 'unavailable'
  health_scope: 'workspace' | 'none'
  observed_from: string | null
  observed_to: string | null
}

export interface UsageGuards {
  monthly_budget_usd: number | null
  month_spend_usd: number
  premium_model_guard_enabled: boolean
  premium_models: string[] | null
  billing_window: 'workspace_calendar_month' | 'utc_calendar_month'
  estimated_days_to_budget_exhaust: number | null
}

export type LlmHealthRange = '1h' | '6h' | '24h' | '7d' | 'custom'

export interface LlmHealthPoint {
  ts: string
  requests: number
  successful_requests: number
  success_rate_percent: number | null
}

export type CacheDataStatus = 'complete' | 'empty' | 'partial' | 'unavailable' | 'insufficient'

export interface CacheTokenPoint {
  ts: string
  cached_input_tokens: number
  prompt_tokens: number
  average_hit_rate_percent: number | null
  sampled_requests: number
}

export interface CacheTokenMetrics {
  data_status: CacheDataStatus
  cached_input_tokens: number
  prompt_tokens: number
  average_hit_rate_percent: number | null
  sampled_requests: number
  points: CacheTokenPoint[]
}

export interface LlmCacheHealth extends CacheTokenMetrics {
  range: LlmHealthRange
  from: string
  to: string
  bucket_seconds: number
  sampled_at: string
}

export interface LlmHealth {
  requests: number
  successful_requests: number
  success_rate_percent: number
  points: LlmHealthPoint[]
  range: LlmHealthRange
  from: string
  to: string
  bucket_seconds: number
  data_status: CacheDataStatus
  sampled_at: string
  cache: CacheTokenMetrics
}

export type ObservabilityDataStatus = 'complete' | 'partial' | 'empty' | 'unavailable'

export interface ObservabilityTokenBuckets {
  input_tokens: number
  cached_input_tokens: number
  cache_write_5m_tokens: number
  cache_write_1h_tokens: number
  output_tokens: number
  reasoning_tokens: number
  total_tokens: number
}

export interface ObservabilityPoint extends ObservabilityTokenBuckets {
  ts: string
}

export interface ObservabilityResponse {
  scope: {
    api_key_id?: string
    provider_id?: string
    model?: string
    from: string
    to: string
    bucket_seconds: number
  }
  tokens: {
    data_status: ObservabilityDataStatus
    totals: ObservabilityTokenBuckets
    points: ObservabilityPoint[]
  }
  runtime: {
    data_status: ObservabilityDataStatus
    points: Array<{ ts: string; rpm: number; tpm: number; concurrency: number }>
  }
  latency: {
    data_status: ObservabilityDataStatus
    points: Array<{
      ts: string
      p50_ms: number | null
      p95_ms: number | null
      p99_ms: number | null
    }>
  }
  cache: {
    data_status: ObservabilityDataStatus
    average_hit_rate_percent: number | null
    points: Array<{ ts: string; average_hit_rate_percent: number | null; sampled_requests: number }>
  }
  providers: Array<{
    provider_id: string
    requests: number
    successful_requests: number
    success_rate_percent: number | null
  }>
}

// ─── Logs ──────────────────────────────────────────────────────────────
export type ProviderUsageValue =
  string | number | boolean | null | ProviderUsageValue[] | { [key: string]: ProviderUsageValue }

export type ProviderUsage = Record<string, ProviderUsageValue>

export type RouteTraceStepKind =
  | 'policy_match'
  | 'candidate_evaluation'
  | 'model_selection'
  | 'request_rewrite'
  | 'upstream_attempt'

export type RouteTraceStepOutcome =
  'matched' | 'eligible' | 'ineligible' | 'selected' | 'applied' | 'succeeded' | 'failed'

export interface RouteTraceStep {
  sequence: number
  kind: RouteTraceStepKind
  outcome: RouteTraceStepOutcome
  model?: string
  reason_code?: string
}

export interface RouteTrace {
  version: 1
  policy_id: string
  policy_name: string
  policy_version: number
  fallback_mode: 'auto' | 'explicit'
  requested_model: string
  final_model: string
  model_rewritten: boolean
  truncated: boolean
  steps: RouteTraceStep[]
}

export interface LyraExecutionSummary {
  execution_id: string
  attempt_count?: number
  model: string
  mode: string
  status: string
  started_at: string
  finished_at: string | null
  input_tokens: number
  output_tokens: number
  total_tokens: number
  cost_usd: string
}

export interface LyraAttempt {
  role: 'panel' | 'researcher' | 'analyst' | 'verifier' | 'synthesizer' | 'router' | 'answer'
  status: 'running' | 'succeeded' | 'failed' | 'cancelled'
  started_at: string
  ended_at?: string | null
}

export interface LlmRequestLog {
  lyra_attempt?: LyraAttempt
  lyra_execution?: LyraExecutionSummary
  lyra_execution_id?: string
  lyra_parent_request_id?: string
  billing_status?: string
  id: string
  time: string
  user_name: string
  user_id: string
  api_key_name: string
  api_key_id: string
  model: string
  response_model: string | null
  client_ip: string | null
  is_stream: boolean | null
  request_path: string | null
  route_trace: RouteTrace | null
  first_token_ms: number
  duration_ms: number
  original_cost_usd: number | null
  original_cost_usd_exact?: string | null
  cost_usd: number
  cost_usd_exact?: string
  ok: boolean
  error_code: string | null
  is_fallback: boolean
  tokens: {
    input: number
    output: number
    cached: number
    reasoning: number
    cache_write?: number
    cache_write_5m?: number
    cache_write_1h?: number
  }
}

export interface LogBillingItem {
  item_id: string
  quantity: number
  unit: 'tokens' | 'calls'
  price_unit?: string
  unit_price_usd?: number
  unit_price_usd_exact?: string
  unit_price_usd_per_1m?: number
  unit_price_usd_per_1m_exact?: string
  original_cost_usd: number
  original_cost_usd_exact?: string
  cost_usd: number
  cost_usd_exact?: string
}

export interface ManagedToolProviderAttempt {
  provider: string
  attempted_count: number
  succeeded_count: number
  provider_usage?: Array<Record<string, unknown>>
}

export interface ManagedToolFact {
  tool_type: 'web_search' | string
  model_call_count: number
  provider_attempts?: ManagedToolProviderAttempt[]
  executions?: ManagedToolExecution[]
}

export interface ManagedToolExecution {
  sequence: number
  status: 'succeeded' | 'failed' | 'skipped' | string
  started_at: string
  duration_ms: number
  result_count?: number
  error_code?: string
}

export interface ManagedToolFacts {
  version: number
  entries: ManagedToolFact[]
}

export interface ManagedToolBillingDetail {
  status: 'settled' | 'not_applicable' | string
  successful_calls: number
  original_cost_usd_exact: string
  cost_usd_exact: string
  settled_at: string | null
  billing: LogBillingBreakdown | null
}

export interface PriceTimeRange {
  name: string
  weekdays?: number[]
  start_minute: number
  end_minute: number
  time_zone: string
  utc_offset?: string
}

export interface LogBillingBreakdown {
  mode?: string
  currency: 'USD'
  original_cost_usd: number
  original_cost_usd_exact?: string
  subtotal_usd: number
  subtotal_usd_exact?: string
  charged_cost_usd: number
  charged_cost_usd_exact?: string
  items: LogBillingItem[]
  // Present only when settlement matched a configured time-range price. This is
  // a historical billing snapshot, not a reference to the current catalog.
  price_time_range?: PriceTimeRange
}

export interface LyraContentCandidate {
  request_id: string
  model: string
  output: string
}

export interface LyraRequestContent {
  request: Record<string, unknown>
  request_json: string
  output: string
  redacted: boolean
  expires_at: string
  original_request?: Record<string, unknown> | null
  original_request_json?: string | null
  candidates?: LyraContentCandidate[] | null
}

export interface LlmRequestLogDetail extends LlmRequestLog {
  settled: boolean
  billing_status: 'waiting_bill' | 'settled' | 'failed' | 'unavailable' | 'not_applicable' | string
  request_snippet: string
  response_snippet: string
  request_headers: Record<string, string>
  // Opaque provider identifier; never parse numeric-looking values as numbers.
  upstream_request_id: string | null
  // Parser family captured with the provider-native usage snapshot.
  family: string
  provider_usage: ProviderUsage | null
  // Exact JSON text for JSON display/copy; avoids JavaScript number precision loss.
  provider_usage_json: string | null
  tool_facts: ManagedToolFacts | null
  tool_billing: ManagedToolBillingDetail | null
  error_reason: string | null
  routing_trace: string[]
  billing: LogBillingBreakdown | null
  lyra_content?: LyraRequestContent | null
}

// ─── Catalog ───────────────────────────────────────────────────────────
export type BillingUnit =
  'per_1m_tokens' | 'per_call' | 'per_image' | 'per_second' | 'per_execution'
export type ModelStatus = 'live' | 'preview' | 'beta' | 'deprecated'

export interface PricingHeadline {
  input_usd_per_1m?: number
  output_usd_per_1m?: number
  cached_input_usd_per_1m?: number
  unit_usd?: number
  effective_input_usd_per_1m?: number
  effective_output_usd_per_1m?: number
  effective_cached_input_usd_per_1m?: number
  effective_unit_usd?: number
}

export interface CatalogTimeRangePrice {
  range_group_id: string
  name: string
  weekdays?: number[]
  start_minute: number
  end_minute: number
  pricing_headline: PricingHeadline
  price_items: PriceItem[]
}

export interface PriceItem {
  id: string
  label?: { zh: string; en: string }
  description?: { zh: string; en: string }
  price: number
  unit: string
  tags: string[]
  condition?: string
}

export interface CatalogModel {
  slug: string
  family: string
  api_protocols?: string[]
  name?: string
  description?: string
  endpoints?: string[]
  tags?: string[]
  knowledge_cutoff?: string
  max_input_tokens?: number
  max_output_tokens?: number
  capabilities: string[]
  modality_input: string[]
  modality_output: string[]
  context_window: number
  status: ModelStatus
  publish_timestamp: number
  billing_unit: BillingUnit
  pricing_headline: PricingHeadline
  price_items: PriceItem[]
  time_zone?: string
  utc_offset?: string
  // Always an array when the Platform contract supports time-based pricing.
  time_range_prices?: CatalogTimeRangePrice[]
  display_time_zone?: string
  display_utc_offset?: string
  display_time_range_prices?: CatalogTimeRangePrice[]
  deprecated?: boolean
  sunset_at?: string
}

export interface CatalogModelsList {
  items: CatalogModel[]
  total: number
}

export interface CatalogModelPerformance {
  range: string
  data_status: 'complete' | 'empty' | 'partial' | 'unavailable'
  sample_size: number
  observed_requests: number
  eligible_requests: number
  successful_requests: number
  fallback_requests: number
  first_output_ms_p50: number | null
  first_output_ms_p95: number | null
  first_output_ms_p99: number | null
  full_p50_ms: number | null
  full_p95_ms: number | null
  full_p99_ms: number | null
  success_rate_percent: number | null
  token_data_status?: 'complete' | 'empty' | 'partial' | 'insufficient' | 'unavailable'
  estimated_input_tokens?: number | null
  estimated_output_tokens?: number | null
  estimated_total_tokens?: number | null
  points?: Array<{
    ts: string
    observed_requests: number
    successful_requests: number
    success_rate_percent: number | null
    first_output_ms_p50: number | null
    first_output_ms_p95: number | null
    first_output_ms_p99: number | null
    full_p50_ms: number | null
    full_p95_ms: number | null
    full_p99_ms: number | null
    estimated_input_tokens: number | null
    estimated_output_tokens: number | null
    estimated_total_tokens: number | null
  }>
  cache?: CacheTokenMetrics
}

export interface CatalogModelPerformanceSummary {
  range: '7d'
  data_status: 'complete' | 'empty' | 'partial' | 'unavailable'
  sample_size: number
  observed_requests: number
  eligible_requests: number
  successful_requests: number
  fallback_requests: number
  first_output_ms_p50: number | null
  first_output_ms_p95: number | null
  first_output_ms_p99: number | null
  full_p50_ms: number | null
  full_p95_ms: number | null
  full_p99_ms: number | null
  success_rate_percent: number | null
}

export interface CatalogModelPerformanceTokens {
  range: '7d'
  data_status: 'complete' | 'empty' | 'partial' | 'insufficient' | 'unavailable'
  estimated_input_tokens: number | null
  estimated_output_tokens: number | null
  estimated_total_tokens: number | null
  points: CatalogModelPerformanceTokenPoint[]
  cache: CacheTokenMetrics
}

export interface CatalogModelPerformanceTokenPoint {
  ts: string
  estimated_input_tokens: number | null
  estimated_output_tokens: number | null
  estimated_total_tokens: number | null
}

export interface CatalogModelPerformanceTrendPoint {
  ts: string
  observed_requests: number
  successful_requests: number
  success_rate_percent: number | null
  first_output_ms_p50: number | null
  first_output_ms_p95: number | null
  first_output_ms_p99: number | null
  full_p50_ms: number | null
  full_p95_ms: number | null
  full_p99_ms: number | null
}

export interface CatalogModelPerformanceTrends {
  range: '7d'
  data_status: 'complete' | 'empty' | 'partial' | 'unavailable'
  bucket_seconds: number
  points: CatalogModelPerformanceTrendPoint[]
}

export interface CatalogModelDetail extends CatalogModel {
  performance?: CatalogModelPerformance
}
