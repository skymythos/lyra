//! Prometheus compatibility metrics and bounded token-usage normalization.
//!
//! This module deliberately accepts only closed or validated label values.
//! Provider usage remains outside labels and never appears in errors or logs.

use std::{
    collections::BTreeMap,
    sync::{
        Arc, Mutex,
        atomic::{AtomicBool, AtomicUsize, Ordering},
        mpsc::{self, Receiver, SyncSender, TrySendError},
    },
    thread::JoinHandle,
    time::{Duration, Instant},
};

use prometheus_client::{
    encoding::EncodeLabelSet,
    metrics::{counter::Counter, family::Family, gauge::Gauge, histogram::Histogram},
    registry::Registry,
};
use serde_json::{Map, Value};

const REQUEST_BUCKETS: [f64; 13] = [
    0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1.0, 2.5, 5.0, 10.0, 30.0, 60.0,
];
const AUTH_BUCKETS: [f64; 11] = [
    0.0005, 0.001, 0.0025, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1.0,
];
const LLM_BUCKETS: [f64; 13] = [
    0.05, 0.1, 0.25, 0.5, 1.0, 2.5, 5.0, 10.0, 30.0, 60.0, 120.0, 300.0, 900.0,
];
const FIRST_OUTPUT_BUCKETS: [f64; 13] = [
    0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1.0, 2.5, 5.0, 10.0, 30.0, 60.0, 120.0,
];
const TOKEN_PROCESSING_BUCKETS: [f64; 10] = [
    0.00001, 0.000025, 0.00005, 0.0001, 0.00025, 0.0005, 0.001, 0.0025, 0.005, 0.01,
];
const QUOTA_ADMISSION_WAIT_BUCKETS: [f64; 9] = [0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 0.6, 1.0];
const QUOTA_SYNC_BUCKETS: [f64; 9] = [0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1.0, 2.5];
const DEFAULT_WORKERS: usize = 4;
const DEFAULT_QUEUE_SIZE: usize = 4096;
const DEFAULT_MAX_OBSERVATION_BYTES: usize = 64 << 10;
const MAX_EXACT_JSON_INTEGER: f64 = (1_u64 << 53) as f64 - 1.0;

#[derive(Clone, Debug, Eq, Hash, PartialEq, EncodeLabelSet)]
struct RequestLabels {
    method: String,
    path: String,
    code: String,
}

#[derive(Clone, Debug, Eq, Hash, PartialEq, EncodeLabelSet)]
struct MethodPathLabels {
    method: String,
    path: String,
}

#[derive(Clone, Debug, Eq, Hash, PartialEq, EncodeLabelSet)]
struct ResultCacheLabels {
    result: String,
    cache: String,
}

#[derive(Clone, Debug, Eq, Hash, PartialEq, EncodeLabelSet)]
struct CacheLabels {
    cache: String,
}

#[derive(Clone, Debug, Eq, Hash, PartialEq, EncodeLabelSet)]
struct ReasonLabels {
    reason: String,
}

#[derive(Clone, Debug, Eq, Hash, PartialEq, EncodeLabelSet)]
struct ModeReasonLabels {
    mode: String,
    reason: String,
}

#[derive(Clone, Debug, Eq, Hash, PartialEq, EncodeLabelSet)]
struct ProtocolRouteLabels {
    entry_protocol: String,
    upstream_protocol: String,
    execution_mode: String,
}

#[derive(Clone, Debug, Eq, Hash, PartialEq, EncodeLabelSet)]
struct ProviderSendLabels {
    entry_protocol: String,
    upstream_protocol: String,
    execution_mode: String,
    result: String,
}

#[derive(Clone, Debug, Eq, Hash, PartialEq, EncodeLabelSet)]
struct TerminalDeliveryLabels {
    entry_protocol: String,
    upstream_protocol: String,
    execution_mode: String,
    delivery_status: String,
}

#[derive(Clone, Debug, Eq, Hash, PartialEq, EncodeLabelSet)]
struct OutcomeLabels {
    outcome: String,
}

#[derive(Clone, Debug, Eq, Hash, PartialEq, EncodeLabelSet)]
struct UserLabels {
    user_id: String,
}

#[derive(Clone, Debug, Eq, Hash, PartialEq, EncodeLabelSet)]
struct UserApiKeyLabels {
    user_id: String,
    apikey_id: String,
}

#[derive(Clone, Debug, Eq, Hash, PartialEq, EncodeLabelSet)]
struct UserApiKeyLimitLabels {
    user_id: String,
    apikey_id: String,
    limit_type: String,
}

#[derive(Clone, Debug, Eq, Hash, PartialEq, EncodeLabelSet)]
struct UserModelOutcomeLabels {
    user_id: String,
    apikey_id: String,
    model_id: String,
    provider_id: String,
    outcome: String,
}

#[derive(Clone, Debug, Eq, Hash, PartialEq, EncodeLabelSet)]
struct UserModelLabels {
    user_id: String,
    model_id: String,
    provider_id: String,
}

#[derive(Clone, Debug, Eq, Hash, PartialEq, EncodeLabelSet)]
struct UserApiKeyModelLabels {
    user_id: String,
    apikey_id: String,
    model_id: String,
    provider_id: String,
}

#[derive(Clone, Debug, Eq, Hash, PartialEq, EncodeLabelSet)]
struct SupplyAttemptOutcomeLabels {
    user_id: String,
    apikey_id: String,
    model_id: String,
    provider_id: String,
    offer_id: String,
    status_code: String,
}

#[derive(Clone, Debug, Eq, Hash, PartialEq, EncodeLabelSet)]
struct SupplyAttemptLabels {
    user_id: String,
    apikey_id: String,
    model_id: String,
    provider_id: String,
    offer_id: String,
}

#[derive(Clone, Debug, Eq, Hash, PartialEq, EncodeLabelSet)]
struct UserPolicyLabels {
    user_id: String,
    policy_id: String,
}

#[derive(Clone, Debug, Eq, Hash, PartialEq, EncodeLabelSet)]
struct FinalModelOutcomeLabels {
    model_id: String,
    api_protocol: String,
    outcome: String,
    fallback: String,
}

#[derive(Clone, Debug, Eq, Hash, PartialEq, EncodeLabelSet)]
struct FinalModelLabels {
    model_id: String,
    api_protocol: String,
}

#[derive(Clone, Debug, Eq, Hash, PartialEq, EncodeLabelSet)]
struct ResultLabels {
    result: String,
}

#[derive(Clone, Debug, Eq, Hash, PartialEq, EncodeLabelSet)]
struct PanicBoundaryLabels {
    boundary: String,
}

#[derive(Clone, Debug, Eq, Hash, PartialEq, EncodeLabelSet)]
struct ActorEventLabels {
    actor: String,
    outcome: String,
}

type RequestHistogram = Family<MethodPathLabels, Histogram, fn() -> Histogram>;
type UserModelHistogram = Family<UserApiKeyModelLabels, Histogram, fn() -> Histogram>;
type FinalModelHistogram = Family<FinalModelLabels, Histogram, fn() -> Histogram>;

fn request_histogram() -> Histogram {
    Histogram::new(REQUEST_BUCKETS)
}

fn auth_histogram() -> Histogram {
    Histogram::new(AUTH_BUCKETS)
}

fn llm_histogram() -> Histogram {
    Histogram::new(LLM_BUCKETS)
}

fn first_output_histogram() -> Histogram {
    Histogram::new(FIRST_OUTPUT_BUCKETS)
}

fn token_processing_histogram() -> Histogram {
    Histogram::new(TOKEN_PROCESSING_BUCKETS)
}

fn quota_admission_wait_histogram() -> Histogram {
    Histogram::new(QUOTA_ADMISSION_WAIT_BUCKETS)
}

fn quota_sync_histogram() -> Histogram {
    Histogram::new(QUOTA_SYNC_BUCKETS)
}

/// Keeps admitted-request gauges live until the proxied response body reaches
/// a terminal state. The guard is normally held behind an `Arc` by the engine,
/// so every error and stream-drop path releases the gauges exactly once.
pub(crate) struct QuotaAdmissionGuard {
    user_inflight: Gauge,
    apikey_inflight: Option<Gauge>,
    apikey_model_inflight: Option<Gauge>,
}

impl Drop for QuotaAdmissionGuard {
    fn drop(&mut self) {
        self.user_inflight.dec();
        if let Some(gauge) = &self.apikey_inflight {
            gauge.dec();
        }
        if let Some(gauge) = &self.apikey_model_inflight {
            gauge.dec();
        }
    }
}

/// Prometheus metrics exposed by the original Gateway's `/metrics` contract.
///
/// Callers own the registry and should register this object exactly once during
/// runtime construction. All recording methods are cheap, thread-safe, and
/// normalize caller-controlled values before they reach a metric family.
#[derive(Clone)]
pub struct GatewayMetrics {
    initial_supply_routes: Family<ProtocolRouteLabels, Counter>,
    provider_send_attempts: Family<ProviderSendLabels, Counter>,
    terminal_deliveries: Family<TerminalDeliveryLabels, Counter>,
    requests: Family<RequestLabels, Counter>,
    request_duration: RequestHistogram,
    request_rx_bytes: Family<MethodPathLabels, Counter>,
    request_tx_bytes: Family<MethodPathLabels, Counter>,
    auth_results: Family<ResultCacheLabels, Counter>,
    auth_duration: Family<CacheLabels, Histogram, fn() -> Histogram>,
    auth_rejections: Family<ReasonLabels, Counter>,
    local_quota_decisions: Family<ModeReasonLabels, Counter>,
    local_quota_admission_wait: Family<OutcomeLabels, Histogram, fn() -> Histogram>,
    local_quota_sync_duration: Family<OutcomeLabels, Histogram, fn() -> Histogram>,
    llm_limit_denied: Family<UserApiKeyLimitLabels, Counter>,
    user_inflight: Family<UserLabels, Gauge>,
    user_quota_admitted: Family<UserLabels, Counter>,
    apikey_inflight: Family<UserApiKeyLabels, Gauge>,
    apikey_model_inflight: Family<UserApiKeyModelLabels, Gauge>,
    apikey_quota_admitted: Family<UserApiKeyLabels, Counter>,
    user_model_requests: Family<UserModelOutcomeLabels, Counter>,
    user_model_duration: UserModelHistogram,
    user_model_first_output: UserModelHistogram,
    user_model_fallback: Family<UserApiKeyModelLabels, Counter>,
    supply_attempts: Family<SupplyAttemptOutcomeLabels, Counter>,
    supply_attempt_duration: Family<SupplyAttemptLabels, Histogram, fn() -> Histogram>,
    routing_policy_matches: Family<UserPolicyLabels, Counter>,
    final_model_requests: Family<FinalModelOutcomeLabels, Counter>,
    final_model_duration: FinalModelHistogram,
    final_model_first_output: FinalModelHistogram,
    usage_reports: Family<ResultLabels, Counter>,
    usage_reports_inflight: Gauge,
    recovered_panics: Family<PanicBoundaryLabels, Counter>,
    background_actor_events: Family<ActorEventLabels, Counter>,
}

impl GatewayMetrics {
    /// Registers every baseline Gateway metric in `registry`.
    #[must_use]
    pub fn register(registry: &mut Registry) -> Self {
        let initial_supply_routes = Family::default();
        registry.register(
            "ai_gateway_initial_supply_routes",
            "Initial supply reservations by entry and upstream protocol and execution mode",
            initial_supply_routes.clone(),
        );
        let provider_send_attempts = Family::default();
        registry.register(
            "ai_gateway_provider_send_attempts",
            "Actual provider sends by closed protocol, execution mode, and send result",
            provider_send_attempts.clone(),
        );
        let terminal_deliveries = Family::default();
        registry.register(
            "ai_gateway_terminal_deliveries",
            "Terminal usage reports by closed protocol, execution mode, and delivery status",
            terminal_deliveries.clone(),
        );
        let requests = Family::default();
        registry.register(
            "tclaw_gateway_requests",
            "Total proxied requests by method, path, and status code",
            requests.clone(),
        );
        let request_duration = Family::new_with_constructor(request_histogram as fn() -> Histogram);
        registry.register(
            "tclaw_gateway_request_duration_seconds",
            "Proxy request duration in seconds",
            request_duration.clone(),
        );
        let request_rx_bytes = Family::default();
        registry.register(
            "tclaw_gateway_request_rx_bytes",
            "Total downstream request bytes received by the proxy",
            request_rx_bytes.clone(),
        );
        let request_tx_bytes = Family::default();
        registry.register(
            "tclaw_gateway_request_tx_bytes",
            "Total upstream response bytes sent by the proxy",
            request_tx_bytes.clone(),
        );
        let auth_results = Family::default();
        registry.register(
            "tclaw_gateway_auth_results",
            "Auth resolver outcomes by result and cache layer",
            auth_results.clone(),
        );
        let auth_duration = Family::new_with_constructor(auth_histogram as fn() -> Histogram);
        registry.register(
            "tclaw_gateway_auth_duration_seconds",
            "Auth resolution latency in seconds",
            auth_duration.clone(),
        );
        let auth_rejections = Family::default();
        registry.register(
            "tclaw_gateway_auth_rejections",
            "Requests rejected before an API key identity could be resolved",
            auth_rejections.clone(),
        );
        let local_quota_decisions = Family::default();
        registry.register("tclaw_gateway_local_quota_decisions", "Quota v4 admission decisions across allocated, input fallback, bounded elastic, and rejected outcomes", local_quota_decisions.clone());
        let local_quota_admission_wait =
            Family::new_with_constructor(quota_admission_wait_histogram as fn() -> Histogram);
        registry.register(
            "tclaw_gateway_local_quota_admission_wait_seconds",
            "Bounded wait after a recoverable local quota miss, by closed outcome",
            local_quota_admission_wait.clone(),
        );
        let local_quota_sync_duration =
            Family::new_with_constructor(quota_sync_histogram as fn() -> Histogram);
        registry.register(
            "tclaw_gateway_local_quota_sync_duration_seconds",
            "Redis quota coordination batch duration, by closed outcome",
            local_quota_sync_duration.clone(),
        );
        let llm_limit_denied = Family::default();
        registry.register(
            "tclaw_gateway_llm_limit_denied",
            "Authenticated LLM requests denied by user, public API key, and limit type",
            llm_limit_denied.clone(),
        );
        let user_inflight = Family::default();
        registry.register(
            "tclaw_gateway_user_inflight_requests",
            "Current admitted LLM requests in flight on this Gateway instance by user",
            user_inflight.clone(),
        );
        let user_quota_admitted = Family::default();
        registry.register(
            "tclaw_gateway_user_quota_admitted_requests",
            "LLM requests admitted by local quota by user",
            user_quota_admitted.clone(),
        );
        let apikey_inflight = Family::default();
        registry.register(
            "tclaw_gateway_apikey_inflight_requests",
            "Current admitted LLM requests in flight on this Gateway instance by user and public API key",
            apikey_inflight.clone(),
        );
        let apikey_model_inflight = Family::default();
        registry.register(
            "tclaw_gateway_apikey_model_inflight_requests",
            "Current admitted LLM requests in flight by user, public API key, and canonical requested model",
            apikey_model_inflight.clone(),
        );
        let apikey_quota_admitted = Family::default();
        registry.register(
            "tclaw_gateway_apikey_quota_admitted_requests",
            "LLM requests admitted by local quota by user and public API key",
            apikey_quota_admitted.clone(),
        );
        let user_model_requests = Family::default();
        registry.register("tclaw_gateway_user_model_requests", "Authenticated logical LLM requests by user, public API key, canonical requested model, and terminal outcome", user_model_requests.clone());
        let user_model_duration = Family::new_with_constructor(llm_histogram as fn() -> Histogram);
        registry.register(
            "tclaw_gateway_user_model_request_duration_seconds",
            "End-to-end logical LLM request duration by user, public API key, and canonical requested model",
            user_model_duration.clone(),
        );
        let user_model_first_output =
            Family::new_with_constructor(first_output_histogram as fn() -> Histogram);
        registry.register(
            "tclaw_gateway_user_model_first_output_seconds",
            "Time to the first response output by user, public API key, and canonical requested model",
            user_model_first_output.clone(),
        );
        let user_model_fallback = Family::default();
        registry.register("tclaw_gateway_user_model_fallback", "Logical requests that completed on a fallback model, attributed by user, public API key, and canonical requested model", user_model_fallback.clone());
        let supply_attempts = Family::default();
        registry.register(
            "tclaw_gateway_supply_attempts",
            "Upstream supply attempts by user, public API key, logical model, provider, offer, and HTTP status",
            supply_attempts.clone(),
        );
        let supply_attempt_duration =
            Family::new_with_constructor(llm_histogram as fn() -> Histogram);
        registry.register(
            "tclaw_gateway_supply_attempt_duration_seconds",
            "Upstream supply attempt duration by user, public API key, logical model, provider, and offer",
            supply_attempt_duration.clone(),
        );
        let routing_policy_matches = Family::default();
        registry.register(
            "tclaw_gateway_routing_policy_matches",
            "Observed active routing policy matches by trusted user and policy identifiers",
            routing_policy_matches.clone(),
        );
        let final_model_requests = Family::default();
        registry.register("tclaw_gateway_final_model_requests", "Upstream LLM requests by canonical final model, API protocol, terminal outcome, and fallback use", final_model_requests.clone());
        let final_model_duration = Family::new_with_constructor(llm_histogram as fn() -> Histogram);
        registry.register(
            "tclaw_gateway_final_model_request_duration_seconds",
            "End-to-end upstream duration of requests attributed to the canonical final model",
            final_model_duration.clone(),
        );
        let final_model_first_output =
            Family::new_with_constructor(first_output_histogram as fn() -> Histogram);
        registry.register(
            "tclaw_gateway_final_model_first_output_seconds",
            "Time to first output attributed to the canonical final model",
            final_model_first_output.clone(),
        );
        let usage_reports = Family::default();
        registry.register(
            "tclaw_gateway_usage_report_results",
            "Usage report outcomes",
            usage_reports.clone(),
        );
        let usage_reports_inflight = Gauge::default();
        registry.register(
            "tclaw_gateway_usage_reports_inflight",
            "Current synchronous usage report calls awaiting Platform acknowledgement",
            usage_reports_inflight.clone(),
        );
        let recovered_panics = Family::default();
        registry.register(
            "tclaw_gateway_recovered_panics",
            "Panics isolated at a closed Gateway runtime seam",
            recovered_panics.clone(),
        );
        let background_actor_events = Family::default();
        registry.register(
            "tclaw_gateway_background_actor_events",
            "Background actor lifecycle events by closed actor and outcome",
            background_actor_events.clone(),
        );

        for (name, help) in [
            (
                "tclaw_gateway_llm_metrics_info",
                "LLM health metric contract availability; always 1 for a compatible Gateway",
            ),
            (
                "tclaw_gateway_user_model_metrics_info",
                "User model health metric contract availability; always 1 for a compatible Gateway",
            ),
            (
                "tclaw_gateway_routing_policy_metrics_info",
                "Routing policy metric contract availability; always 1 for a compatible Gateway",
            ),
            (
                "tclaw_gateway_auth_metrics_info",
                "Auth rejection metric contract availability; always 1 for a compatible Gateway",
            ),
            (
                "tclaw_gateway_user_quota_history_metrics_info",
                "User admitted-request and in-flight history metric contract availability; always 1 for a compatible Gateway",
            ),
            (
                "tclaw_gateway_apikey_quota_history_metrics_info",
                "API-key admitted-request and in-flight history metric contract availability; always 1 for a compatible Gateway",
            ),
        ] {
            let metric: Gauge = Gauge::default();
            metric.set(1);
            registry.register(name, help, metric);
        }

        Self {
            initial_supply_routes,
            provider_send_attempts,
            terminal_deliveries,
            requests,
            request_duration,
            request_rx_bytes,
            request_tx_bytes,
            auth_results,
            auth_duration,
            auth_rejections,
            local_quota_decisions,
            local_quota_admission_wait,
            local_quota_sync_duration,
            llm_limit_denied,
            user_inflight,
            user_quota_admitted,
            apikey_inflight,
            apikey_model_inflight,
            apikey_quota_admitted,
            user_model_requests,
            user_model_duration,
            user_model_first_output,
            user_model_fallback,
            supply_attempts,
            supply_attempt_duration,
            routing_policy_matches,
            final_model_requests,
            final_model_duration,
            final_model_first_output,
            usage_reports,
            usage_reports_inflight,
            recovered_panics,
            background_actor_events,
        }
    }

    pub(crate) fn observe_initial_supply_route(
        &self,
        entry: &str,
        upstream: &str,
        converted: bool,
    ) {
        let valid = |protocol| {
            matches!(
                protocol,
                "openai_chat_completions"
                    | "openai_responses"
                    | "openai_embeddings"
                    | "anthropic_messages"
                    | "gemini_generate_content"
                    | "openai_decisions"
                    | "typesafe_systemone"
            )
        };
        if !valid(entry) || !valid(upstream) {
            return;
        }
        self.initial_supply_routes
            .get_or_create(&ProtocolRouteLabels {
                entry_protocol: entry.to_owned(),
                upstream_protocol: upstream.to_owned(),
                execution_mode: if converted { "converted" } else { "native" }.to_owned(),
            })
            .inc();
    }

    pub(crate) fn observe_provider_send_attempt(
        &self,
        entry: &str,
        upstream: &str,
        execution_mode: &str,
        status_code: u16,
        failure: &str,
    ) {
        let result = if !failure.is_empty() {
            closed(failure, &["transport_error", "timeout"])
        } else {
            match status_code {
                200..=299 => "http_2xx".to_owned(),
                400..=499 => "http_4xx".to_owned(),
                500..=599 => "http_5xx".to_owned(),
                _ => "unknown".to_owned(),
            }
        };
        self.provider_send_attempts
            .get_or_create(&ProviderSendLabels {
                entry_protocol: bounded_route_protocol(entry),
                upstream_protocol: bounded_route_protocol(upstream),
                execution_mode: closed(execution_mode, &["direct", "native", "converted"]),
                result,
            })
            .inc();
    }

    pub(crate) fn observe_terminal_delivery(
        &self,
        entry: &str,
        upstream: &str,
        execution_mode: &str,
        delivery_status: &str,
    ) {
        self.terminal_deliveries
            .get_or_create(&TerminalDeliveryLabels {
                entry_protocol: bounded_route_protocol(entry),
                upstream_protocol: bounded_route_protocol(upstream),
                execution_mode: closed(execution_mode, &["direct", "native", "converted"]),
                delivery_status: closed(
                    delivery_status,
                    &["completed", "cancelled_by_client", "interrupted", "unknown"],
                ),
            })
            .inc();
    }

    pub fn observe_request(
        &self,
        method: &str,
        path: &str,
        status_code: u16,
        duration: Duration,
        rx_bytes: u64,
        tx_bytes: u64,
    ) {
        let labels = MethodPathLabels {
            method: bounded_method(method),
            path: bounded_path(path),
        };
        self.requests
            .get_or_create(&RequestLabels {
                method: labels.method.clone(),
                path: labels.path.clone(),
                code: status_code.to_string(),
            })
            .inc();
        self.request_duration
            .get_or_create(&labels)
            .observe(duration.as_secs_f64());
        if rx_bytes > 0 {
            self.request_rx_bytes
                .get_or_create(&labels)
                .inc_by(rx_bytes);
        }
        if tx_bytes > 0 {
            self.request_tx_bytes
                .get_or_create(&labels)
                .inc_by(tx_bytes);
        }
    }

    pub fn observe_auth(&self, result: &str, cache: &str, duration: Duration) {
        let cache = closed(cache, &["l1", "redis", "hydrate", "miss", "unknown"]);
        self.auth_results
            .get_or_create(&ResultCacheLabels {
                result: closed(result, &["ok", "error", "unknown"]),
                cache: cache.clone(),
            })
            .inc();
        self.auth_duration
            .get_or_create(&CacheLabels { cache })
            .observe(duration.as_secs_f64());
    }

    pub fn observe_auth_rejection(&self, reason: &str) {
        self.auth_rejections
            .get_or_create(&ReasonLabels {
                reason: closed(
                    reason,
                    &["missing_credential", "api_key_not_found", "unknown"],
                ),
            })
            .inc();
    }

    pub fn observe_local_quota_decision(&self, mode: &str, reason: &str) {
        let mode = closed(
            mode,
            &[
                "allocated",
                "overdraft",
                "input_fallback",
                "rejected",
                "unknown",
            ],
        );
        let reason = if reason.is_empty() {
            "none".to_owned()
        } else {
            closed(
                reason,
                &[
                    "insufficient_capacity",
                    "generation_mismatch",
                    "grant_expired",
                    "invalid_layer",
                    "unknown",
                ],
            )
        };
        self.local_quota_decisions
            .get_or_create(&ModeReasonLabels { mode, reason })
            .inc();
    }

    pub(crate) fn observe_local_quota_admission_wait(&self, outcome: &str, duration: Duration) {
        self.local_quota_admission_wait
            .get_or_create(&OutcomeLabels {
                outcome: closed(
                    outcome,
                    &["recovered", "rejected", "timeout", "cancelled", "unknown"],
                ),
            })
            .observe(duration.as_secs_f64());
    }

    pub(crate) fn observe_local_quota_sync(&self, outcome: &str, duration: Duration) {
        self.local_quota_sync_duration
            .get_or_create(&OutcomeLabels {
                outcome: closed(
                    outcome,
                    &[
                        "success",
                        "transport_error",
                        "protocol_error",
                        "not_configured",
                        "unknown",
                    ],
                ),
            })
            .observe(duration.as_secs_f64());
    }

    pub(crate) fn track_quota_admission(
        &self,
        user_id: &str,
        apikey_id: &str,
        model_id: &str,
        provider_id: &str,
    ) -> Option<QuotaAdmissionGuard> {
        let user_id = canonical_numeric_id(user_id)?;
        let user_labels = UserLabels {
            user_id: user_id.clone(),
        };
        self.user_quota_admitted.get_or_create(&user_labels).inc();
        let user_inflight = self.user_inflight.get_or_create(&user_labels).clone();
        user_inflight.inc();

        let apikey_inflight = bounded_apikey_id(apikey_id).map(|apikey_id| {
            let labels = UserApiKeyLabels {
                user_id: user_id.clone(),
                apikey_id: apikey_id.clone(),
            };
            self.apikey_quota_admitted.get_or_create(&labels).inc();
            let gauge = self.apikey_inflight.get_or_create(&labels).clone();
            gauge.inc();
            gauge
        });
        let apikey_model_inflight = bounded_apikey_id(apikey_id).map(|apikey_id| {
            let labels = UserApiKeyModelLabels {
                user_id,
                apikey_id,
                model_id: bounded_model_id(model_id),
                provider_id: bounded_provider_id(provider_id),
            };
            let gauge = self.apikey_model_inflight.get_or_create(&labels).clone();
            gauge.inc();
            gauge
        });
        Some(QuotaAdmissionGuard {
            user_inflight,
            apikey_inflight,
            apikey_model_inflight,
        })
    }

    /// Moves the model-level in-flight attribution for a retried request.
    /// Admission counters and the user/API-key gauges remain attached to
    /// the original logical request.
    pub(crate) fn retarget_quota_admission(
        &self,
        guard: &mut QuotaAdmissionGuard,
        user_id: &str,
        apikey_id: &str,
        model_id: &str,
        provider_id: &str,
    ) {
        let (Some(user_id), Some(apikey_id)) =
            (canonical_numeric_id(user_id), bounded_apikey_id(apikey_id))
        else {
            return;
        };
        if let Some(gauge) = guard.apikey_model_inflight.take() {
            gauge.dec();
        }
        let labels = UserApiKeyModelLabels {
            user_id,
            apikey_id,
            model_id: bounded_model_id(model_id),
            provider_id: bounded_provider_id(provider_id),
        };
        let gauge = self.apikey_model_inflight.get_or_create(&labels).clone();
        gauge.inc();
        guard.apikey_model_inflight = Some(gauge);
    }

    pub fn observe_llm_limit_denied(&self, user_id: &str, apikey_id: &str, limit_type: &str) {
        let (Some(user_id), Some(apikey_id)) =
            (bounded_scope_id(user_id), bounded_apikey_id(apikey_id))
        else {
            return;
        };
        let limit_type = match limit_type {
            "api_key_rpm_exceeded" => "apikey_rpm",
            "api_key_tpm_exceeded" => "apikey_tpm",
            "api_key_concurrency_exceeded" => "apikey_concurrency",
            value => value,
        };
        self.llm_limit_denied
            .get_or_create(&UserApiKeyLimitLabels {
                user_id,
                apikey_id,
                limit_type: closed(
                    limit_type,
                    &[
                        "apikey_rpm",
                        "apikey_tpm",
                        "apikey_concurrency",
                        "day",
                        "d7",
                        "d30",
                        "account_quota",
                        "balance",
                        "unknown",
                    ],
                ),
            })
            .inc();
    }

    #[allow(
        clippy::too_many_arguments,
        reason = "the metric seam keeps every bounded label and observation explicit"
    )]
    pub fn observe_user_model_request(
        &self,
        user_id: &str,
        apikey_id: &str,
        model_id: &str,
        provider_id: &str,
        outcome: &str,
        duration: Duration,
        first_output: Option<Duration>,
        used_fallback: bool,
    ) {
        let (Some(user_id), Some(apikey_id)) =
            (bounded_scope_id(user_id), bounded_apikey_id(apikey_id))
        else {
            return;
        };
        let model_id = bounded_model_id(model_id);
        let provider_id = bounded_provider_id(provider_id);
        let outcome = bounded_outcome(outcome, true);
        let labels = UserApiKeyModelLabels {
            user_id: user_id.clone(),
            apikey_id: apikey_id.clone(),
            model_id: model_id.clone(),
            provider_id: provider_id.clone(),
        };
        self.user_model_requests
            .get_or_create(&UserModelOutcomeLabels {
                user_id,
                apikey_id,
                model_id,
                provider_id,
                outcome: outcome.clone(),
            })
            .inc();
        if outcome != "limited" && !duration.is_zero() {
            self.user_model_duration
                .get_or_create(&labels)
                .observe(duration.as_secs_f64());
        }
        if let Some(first_output) = first_output.filter(|d| !d.is_zero()) {
            self.user_model_first_output
                .get_or_create(&labels)
                .observe(first_output.as_secs_f64());
        }
        if used_fallback {
            self.user_model_fallback.get_or_create(&labels).inc();
        }
    }

    #[allow(
        clippy::too_many_arguments,
        reason = "the supply attempt metric records its complete bounded attribution explicitly"
    )]
    pub fn observe_supply_attempt(
        &self,
        user_id: &str,
        apikey_id: &str,
        model_id: &str,
        provider_id: &str,
        offer_id: &str,
        status_code: u16,
        duration: Duration,
    ) {
        let (Some(user_id), Some(apikey_id)) =
            (bounded_scope_id(user_id), bounded_apikey_id(apikey_id))
        else {
            return;
        };
        let labels = SupplyAttemptLabels {
            user_id: user_id.clone(),
            apikey_id: apikey_id.clone(),
            model_id: bounded_model_id(model_id),
            provider_id: bounded_provider_id(provider_id),
            offer_id: bounded_provider_id(offer_id),
        };
        self.supply_attempts
            .get_or_create(&SupplyAttemptOutcomeLabels {
                user_id,
                apikey_id,
                model_id: labels.model_id.clone(),
                provider_id: labels.provider_id.clone(),
                offer_id: labels.offer_id.clone(),
                status_code: status_code.to_string(),
            })
            .inc();
        if !duration.is_zero() {
            self.supply_attempt_duration
                .get_or_create(&labels)
                .observe(duration.as_secs_f64());
        }
    }

    pub fn observe_routing_policy_match(&self, user_id: &str, policy_id: &str) {
        let (Some(user_id), Some(policy_id)) = (
            canonical_numeric_id(user_id),
            canonical_numeric_id(policy_id),
        ) else {
            return;
        };
        self.routing_policy_matches
            .get_or_create(&UserPolicyLabels { user_id, policy_id })
            .inc();
    }

    pub fn observe_final_model_request(
        &self,
        model_id: &str,
        api_protocol: &str,
        outcome: &str,
        duration: Duration,
        first_output: Option<Duration>,
        used_fallback: bool,
    ) {
        let model_id = bounded_model_id(model_id);
        let api_protocol = bounded_protocol(api_protocol);
        let labels = FinalModelLabels {
            model_id: model_id.clone(),
            api_protocol: api_protocol.clone(),
        };
        self.final_model_requests
            .get_or_create(&FinalModelOutcomeLabels {
                model_id,
                api_protocol,
                outcome: bounded_outcome(outcome, false),
                fallback: used_fallback.to_string(),
            })
            .inc();
        if !duration.is_zero() {
            self.final_model_duration
                .get_or_create(&labels)
                .observe(duration.as_secs_f64());
        }
        if let Some(first_output) = first_output.filter(|d| !d.is_zero()) {
            self.final_model_first_output
                .get_or_create(&labels)
                .observe(first_output.as_secs_f64());
        }
    }

    pub fn observe_usage_report(&self, result: &str) {
        self.usage_reports
            .get_or_create(&ResultLabels {
                result: closed(
                    result,
                    &[
                        "success",
                        "failed",
                        "backfilled",
                        "skipped",
                        "marshal_error",
                        "queue_full_backfilled",
                        "stopped_backfilled",
                        "shutdown_backfilled",
                        "persistence_error",
                        "unknown",
                    ],
                ),
            })
            .inc();
    }

    pub(crate) fn set_usage_reports_inflight(&self, count: usize) {
        self.usage_reports_inflight
            .set(count.min(i64::MAX as usize) as i64);
    }

    pub(crate) fn observe_recovered_panic(&self, boundary: &str) {
        self.recovered_panics
            .get_or_create(&PanicBoundaryLabels {
                boundary: closed(boundary, &["request", "response_body", "unknown"]),
            })
            .inc();
    }

    pub(crate) fn observe_background_actor_event(&self, actor: &str, outcome: &str) {
        self.background_actor_events
            .get_or_create(&ActorEventLabels {
                actor: closed(
                    actor,
                    &[
                        "quota_sync",
                        "invalidation",
                        "legacy_backfill",
                        "usage_reporter",
                        "unknown",
                    ],
                ),
                outcome: closed(outcome, &["panic", "unexpected_exit", "restart", "unknown"]),
            })
            .inc();
    }
}

/// The provider-specific response schema used for native usage observation.
#[derive(Clone, Copy, Debug, Eq, PartialEq)]
pub enum ApiProtocol {
    OpenAiChat,
    OpenAiResponses,
    OpenAiEmbeddings,
    AnthropicMessages,
    GeminiGenerateContent,
    OpenAiDecisions,
    TypeSafeSystemOne,
}

impl ApiProtocol {
    #[must_use]
    pub const fn as_str(self) -> &'static str {
        match self {
            Self::OpenAiChat => "openai_chat",
            Self::OpenAiResponses => "openai_responses",
            Self::OpenAiEmbeddings => "openai_embeddings",
            Self::AnthropicMessages => "anthropic_messages",
            Self::GeminiGenerateContent => "gemini_generate_content",
            Self::OpenAiDecisions => "openai_decisions",
            Self::TypeSafeSystemOne => "typesafe_systemone",
        }
    }
}

/// Maps a Gateway request path to a closed usage schema.
#[must_use]
pub fn protocol_for_path(path: &str) -> Option<ApiProtocol> {
    let path = path.trim();
    match path {
        "/v1/chat/completions" => Some(ApiProtocol::OpenAiChat),
        "/v1/responses" => Some(ApiProtocol::OpenAiResponses),
        "/v1/embeddings" => Some(ApiProtocol::OpenAiEmbeddings),
        "/v1/messages" => Some(ApiProtocol::AnthropicMessages),
        "/v1/decisions" => Some(ApiProtocol::OpenAiDecisions),
        "/v1/systemone" => Some(ApiProtocol::TypeSafeSystemOne),
        _ if (path.starts_with("/v1beta/")
            || path.starts_with("/v1alpha/")
            || path.starts_with("/v1/models/"))
            && (path.contains(":generateContent") || path.contains(":streamGenerateContent")) =>
        {
            Some(ApiProtocol::GeminiGenerateContent)
        }
        _ => None,
    }
}

/// One provider usage observation transferred to the metrics workers.
///
/// The caller must move ownership into `try_submit`; it is never retained by
/// the request path after this call. Either `raw_usage` or `native_usage` may
/// be supplied. Native usage has priority when both are present.
#[derive(Clone, Debug, Default)]
pub struct TokenObservation {
    pub user_id: String,
    pub apikey_id: String,
    pub model_id: String,
    pub provider_id: String,
    pub protocol: Option<ApiProtocol>,
    pub raw_usage: Vec<u8>,
    pub native_usage: Option<Map<String, Value>>,
}

/// Runtime configuration for [`TokenMetricsPool`]. Invalid zero values fall
/// back to the Go-compatible defaults, keeping metrics observational only.
#[derive(Clone, Copy, Debug)]
pub struct TokenMetricsConfig {
    pub workers: usize,
    pub queue_size: usize,
    pub max_observation_bytes: usize,
}

impl Default for TokenMetricsConfig {
    fn default() -> Self {
        Self {
            workers: DEFAULT_WORKERS,
            queue_size: DEFAULT_QUEUE_SIZE,
            max_observation_bytes: DEFAULT_MAX_OBSERVATION_BYTES,
        }
    }
}

#[derive(Clone, Debug, Eq, Hash, PartialEq, EncodeLabelSet)]
struct ModelProtocolTokenLabels {
    model_id: String,
    provider_id: String,
    api_protocol: String,
    token_type: String,
}
#[derive(Clone, Debug, Eq, Hash, PartialEq, EncodeLabelSet)]
struct UserModelTokenLabels {
    user_id: String,
    model_id: String,
    provider_id: String,
    token_type: String,
}
#[derive(Clone, Debug, Eq, Hash, PartialEq, EncodeLabelSet)]
struct ApiKeyModelTokenLabels {
    user_id: String,
    apikey_id: String,
    model_id: String,
    provider_id: String,
    token_type: String,
}
#[derive(Clone, Debug, Eq, Hash, PartialEq, EncodeLabelSet)]
struct ModelProtocolLabels {
    model_id: String,
    provider_id: String,
    api_protocol: String,
}
#[derive(Clone, Debug, Eq, Hash, PartialEq, EncodeLabelSet)]
struct ModelProtocolResultLabels {
    model_id: String,
    provider_id: String,
    api_protocol: String,
    result: String,
}
#[derive(Clone, Debug, Eq, Hash, PartialEq, EncodeLabelSet)]
struct ApiKeyModelLabels {
    user_id: String,
    apikey_id: String,
    model_id: String,
    provider_id: String,
}
#[derive(Clone, Debug, Eq, Hash, PartialEq, EncodeLabelSet)]
struct ApiKeyModelResultLabels {
    user_id: String,
    apikey_id: String,
    model_id: String,
    provider_id: String,
    result: String,
}
type FloatCounter = Counter<f64>;
type CacheFractionCounter = Family<UserModelLabels, FloatCounter>;

#[derive(Clone)]
struct TokenMetricSet {
    tokens: Family<ModelProtocolTokenLabels, Counter>,
    user_model_tokens: Family<UserModelTokenLabels, Counter>,
    apikey_model_tokens: Family<ApiKeyModelTokenLabels, Counter>,
    user_cache_sum: CacheFractionCounter,
    user_cache_count: Family<UserModelLabels, Counter>,
    token_observations: Family<ModelProtocolLabels, Counter>,
    token_failures: Family<ModelProtocolResultLabels, Counter>,
    apikey_observations: Family<ApiKeyModelLabels, Counter>,
    apikey_failures: Family<ApiKeyModelResultLabels, Counter>,
    jobs: Family<ResultLabels, Counter>,
    queue_depth: Gauge,
    processing: Histogram,
}

impl TokenMetricSet {
    fn register(registry: &mut Registry) -> Self {
        macro_rules! family {
            ($name:literal, $help:literal) => {{
                let metric = Family::default();
                registry.register($name, $help, metric.clone());
                metric
            }};
        }
        let tokens = family!(
            "tclaw_gateway_llm_tokens",
            "Observed LLM tokens by canonical final model, API protocol, and disjoint token type"
        );
        let user_model_tokens = family!(
            "tclaw_gateway_user_model_tokens",
            "Observed LLM tokens by user, canonical final model, and disjoint token type"
        );
        let apikey_model_tokens = family!(
            "tclaw_gateway_apikey_model_tokens",
            "Observed LLM tokens by user, public API key identifier, canonical final model, and disjoint token type"
        );
        let user_cache_sum = family!(
            "tclaw_gateway_user_model_cache_hit_fraction_sum",
            "Sum of per-request cache-hit fractions for complete prompt-token observations"
        );
        let user_cache_count = family!(
            "tclaw_gateway_user_model_cache_hit_fraction_count",
            "Requests with complete, non-zero prompt-token observations included in the cache-hit average"
        );
        let token_observations = family!(
            "tclaw_gateway_llm_token_observations",
            "Complete token usage observations by canonical final model and API protocol"
        );
        let token_failures = family!(
            "tclaw_gateway_llm_token_observation_failures",
            "Incomplete token usage observations by canonical final model, API protocol, and bounded failure reason"
        );
        let apikey_observations = family!(
            "tclaw_gateway_apikey_token_observations",
            "Complete token usage observations by user, public API key identifier, and canonical final model"
        );
        let apikey_failures = family!(
            "tclaw_gateway_apikey_token_observation_failures",
            "Incomplete token usage observations by user, public API key identifier, canonical final model, and bounded failure reason"
        );
        let jobs = family!(
            "tclaw_gateway_token_metric_jobs",
            "Asynchronous token metric observation outcomes"
        );
        let queue_depth = Gauge::default();
        registry.register(
            "tclaw_gateway_token_metric_queue_depth",
            "Current number of queued token metric observations",
            queue_depth.clone(),
        );
        let processing = token_processing_histogram();
        registry.register(
            "tclaw_gateway_token_metric_processing_seconds",
            "Token metric observation processing latency",
            processing.clone(),
        );
        for (name, help) in [
            (
                "tclaw_gateway_token_metrics_info",
                "Token metric contract availability; always 1 for a compatible Gateway",
            ),
            (
                "tclaw_gateway_token_observation_metrics_info",
                "Per-model complete and incomplete token observation contract availability; always 1 for a compatible Gateway",
            ),
            (
                "tclaw_gateway_user_token_metrics_info",
                "User token metric contract availability; always 1 for a compatible Gateway",
            ),
            (
                "tclaw_gateway_user_cache_hit_metrics_info",
                "Per-request user cache-hit average metric contract availability; always 1 for a compatible Gateway",
            ),
            (
                "tclaw_gateway_apikey_token_observation_metrics_info",
                "API-key token observation metric contract availability; always 1 for a compatible Gateway",
            ),
        ] {
            let metric: Gauge = Gauge::default();
            metric.set(1);
            registry.register(name, help, metric);
        }
        Self {
            tokens,
            user_model_tokens,
            apikey_model_tokens,
            user_cache_sum,
            user_cache_count,
            token_observations,
            token_failures,
            apikey_observations,
            apikey_failures,
            jobs,
            queue_depth,
            processing,
        }
    }

    fn failure(&self, observation: &TokenObservation, result: &str) {
        let (model_id, api_protocol) = labels_for_observation(observation);
        let provider_id = bounded_provider_id(&observation.provider_id);
        self.token_failures
            .get_or_create(&ModelProtocolResultLabels {
                model_id: model_id.clone(),
                provider_id: provider_id.clone(),
                api_protocol: api_protocol.clone(),
                result: result.to_owned(),
            })
            .inc();
        if let Some((user_id, apikey_id)) = apikey_scope(observation) {
            self.apikey_failures
                .get_or_create(&ApiKeyModelResultLabels {
                    user_id,
                    apikey_id,
                    model_id,
                    provider_id,
                    result: result.to_owned(),
                })
                .inc();
        }
    }
}

/// A fixed-worker, bounded token metric queue. `try_submit` never waits for
/// capacity; overload and oversized observations are counted then discarded.
pub struct TokenMetricsPool {
    sender: Mutex<Option<SyncSender<TokenObservation>>>,
    workers: Mutex<Vec<JoinHandle<()>>>,
    closed: AtomicBool,
    depth: Arc<AtomicUsize>,
    max_observation_bytes: usize,
    metrics: TokenMetricSet,
}

impl TokenMetricsPool {
    #[must_use]
    pub fn register(registry: &mut Registry, mut config: TokenMetricsConfig) -> Self {
        if config.workers == 0 {
            config.workers = DEFAULT_WORKERS;
        }
        if config.queue_size == 0 {
            config.queue_size = DEFAULT_QUEUE_SIZE;
        }
        if config.max_observation_bytes == 0 {
            config.max_observation_bytes = DEFAULT_MAX_OBSERVATION_BYTES;
        }
        let metrics = TokenMetricSet::register(registry);
        let (sender, receiver) = mpsc::sync_channel(config.queue_size);
        let receiver = Arc::new(Mutex::new(receiver));
        let depth = Arc::new(AtomicUsize::new(0));
        let mut workers = Vec::with_capacity(config.workers);
        for worker_index in 0..config.workers {
            let receiver = Arc::clone(&receiver);
            let depth = Arc::clone(&depth);
            let metrics = metrics.clone();
            workers.push(
                std::thread::Builder::new()
                    .name(format!("token-metrics-{worker_index}"))
                    .spawn(move || worker_loop(receiver, depth, metrics))
                    .expect("token metric worker thread creation must succeed"),
            );
        }
        Self {
            sender: Mutex::new(Some(sender)),
            workers: Mutex::new(workers),
            closed: AtomicBool::new(false),
            depth,
            max_observation_bytes: config.max_observation_bytes,
            metrics,
        }
    }

    /// Attempts to transfer ownership to the worker queue without blocking.
    pub fn try_submit(&self, mut observation: TokenObservation) -> bool {
        observation.model_id = bounded_model_id(&observation.model_id);
        observation.user_id = bounded_scope_id(&observation.user_id).unwrap_or_default();
        observation.apikey_id = bounded_scope_id(&observation.apikey_id).unwrap_or_default();
        if observation.raw_usage.len() > self.max_observation_bytes
            || observation
                .native_usage
                .as_ref()
                .is_some_and(|usage| !usage_size_within(usage, self.max_observation_bytes))
        {
            self.metrics
                .jobs
                .get_or_create(&ResultLabels {
                    result: "oversized".to_owned(),
                })
                .inc();
            self.metrics.failure(&observation, "oversized");
            return false;
        }
        if self.closed.load(Ordering::Acquire) {
            self.metrics
                .jobs
                .get_or_create(&ResultLabels {
                    result: "dropped".to_owned(),
                })
                .inc();
            self.metrics.failure(&observation, "dropped");
            return false;
        }
        let sender = self
            .sender
            .lock()
            .expect("token metric sender mutex poisoned")
            .clone();
        let Some(sender) = sender else {
            self.metrics
                .jobs
                .get_or_create(&ResultLabels {
                    result: "dropped".to_owned(),
                })
                .inc();
            self.metrics.failure(&observation, "dropped");
            return false;
        };
        self.depth.fetch_add(1, Ordering::AcqRel);
        match sender.try_send(observation) {
            Ok(()) => {
                let current = self.depth.load(Ordering::Acquire);
                self.metrics
                    .queue_depth
                    .set(current.min(i64::MAX as usize) as i64);
                self.metrics
                    .jobs
                    .get_or_create(&ResultLabels {
                        result: "enqueued".to_owned(),
                    })
                    .inc();
                true
            }
            Err(TrySendError::Full(observation)) | Err(TrySendError::Disconnected(observation)) => {
                self.depth.fetch_sub(1, Ordering::AcqRel);
                let current = self.depth.load(Ordering::Acquire);
                self.metrics
                    .queue_depth
                    .set(current.min(i64::MAX as usize) as i64);
                self.metrics
                    .jobs
                    .get_or_create(&ResultLabels {
                        result: "dropped".to_owned(),
                    })
                    .inc();
                self.metrics.failure(&observation, "dropped");
                false
            }
        }
    }

    /// Stops admission and drains all observations accepted before the sender
    /// was closed. It must be called by the runtime before process exit.
    pub fn shutdown(&self) {
        if !self.closed.swap(true, Ordering::AcqRel) {
            self.sender
                .lock()
                .expect("token metric sender mutex poisoned")
                .take();
        }
        let handles = std::mem::take(
            &mut *self
                .workers
                .lock()
                .expect("token metric worker mutex poisoned"),
        );
        for handle in handles {
            let _ = handle.join();
        }
        self.metrics.queue_depth.set(0);
    }

    #[must_use]
    pub fn queue_depth(&self) -> usize {
        self.depth.load(Ordering::Relaxed)
    }
}

impl Drop for TokenMetricsPool {
    fn drop(&mut self) {
        self.shutdown();
    }
}

fn worker_loop(
    receiver: Arc<Mutex<Receiver<TokenObservation>>>,
    depth: Arc<AtomicUsize>,
    metrics: TokenMetricSet,
) {
    loop {
        let observation = match receiver
            .lock()
            .expect("token metric receiver mutex poisoned")
            .recv()
        {
            Ok(observation) => observation,
            Err(_) => break,
        };
        let depth_now = depth.fetch_sub(1, Ordering::AcqRel).saturating_sub(1);
        metrics
            .queue_depth
            .set(depth_now.min(i64::MAX as usize) as i64);
        let started = Instant::now();
        let result = process_observation(&metrics, observation);
        metrics.processing.observe(started.elapsed().as_secs_f64());
        if let Err((observation, reason)) = result {
            metrics
                .jobs
                .get_or_create(&ResultLabels {
                    result: reason.to_owned(),
                })
                .inc();
            metrics.failure(&observation, reason);
        }
    }
    metrics.queue_depth.set(0);
}

#[allow(
    clippy::result_large_err,
    reason = "worker rejection retains the owned observation for failure metrics"
)]
fn process_observation(
    metrics: &TokenMetricSet,
    observation: TokenObservation,
) -> Result<(), (TokenObservation, &'static str)> {
    let Some(protocol) = observation.protocol else {
        return Err((observation, "unsupported_schema"));
    };
    let usage = if let Some(usage) = observation.native_usage.as_ref() {
        usage.clone()
    } else {
        match serde_json::from_slice::<Value>(&observation.raw_usage)
            .ok()
            .and_then(|value| value.as_object().cloned())
        {
            Some(usage) => usage,
            None => return Err((observation, "parse_error")),
        }
    };
    if let Some(path) = match protocol {
        ApiProtocol::OpenAiDecisions => Some("/v1/decisions"),
        ApiProtocol::TypeSafeSystemOne => Some("/v1/systemone"),
        _ => None,
    } {
        let mut body = Map::new();
        body.insert("usage".to_owned(), Value::Object(usage.clone()));
        let verified = serde_json::to_vec(&Value::Object(body))
            .is_ok_and(|bytes| crate::usage::parse_decision_body(path, &bytes).is_some());
        if !verified {
            return Err((observation, "unverified"));
        }
    }
    let (buckets, complete) = normalize_usage(protocol, &usage);
    let (model_id, api_protocol) = labels_for_observation(&observation);
    let provider_id = bounded_provider_id(&observation.provider_id);
    for (token_type, count) in &buckets {
        if *count == 0 {
            continue;
        }
        metrics
            .tokens
            .get_or_create(&ModelProtocolTokenLabels {
                model_id: model_id.clone(),
                provider_id: provider_id.clone(),
                api_protocol: api_protocol.clone(),
                token_type: token_type.clone(),
            })
            .inc_by(*count);
        if !observation.user_id.is_empty() {
            metrics
                .user_model_tokens
                .get_or_create(&UserModelTokenLabels {
                    user_id: observation.user_id.clone(),
                    model_id: model_id.clone(),
                    provider_id: provider_id.clone(),
                    token_type: token_type.clone(),
                })
                .inc_by(*count);
        }
        if let Some((user_id, apikey_id)) = apikey_scope(&observation) {
            metrics
                .apikey_model_tokens
                .get_or_create(&ApiKeyModelTokenLabels {
                    user_id,
                    apikey_id,
                    model_id: model_id.clone(),
                    provider_id: provider_id.clone(),
                    token_type: token_type.clone(),
                })
                .inc_by(*count);
        }
    }
    if !complete {
        return Err((observation, "missing"));
    }
    if !observation.user_id.is_empty() {
        let prompt = buckets
            .get("input")
            .copied()
            .unwrap_or(0)
            .saturating_add(buckets.get("cached_input").copied().unwrap_or(0))
            .saturating_add(buckets.get("cache_write_5m").copied().unwrap_or(0))
            .saturating_add(buckets.get("cache_write_1h").copied().unwrap_or(0))
            .saturating_add(buckets.get("cache_write").copied().unwrap_or(0));
        if prompt > 0 {
            let labels = UserModelLabels {
                user_id: observation.user_id.clone(),
                model_id: model_id.clone(),
                provider_id: provider_id.clone(),
            };
            metrics
                .user_cache_sum
                .get_or_create(&labels)
                .inc_by(buckets.get("cached_input").copied().unwrap_or(0) as f64 / prompt as f64);
            metrics.user_cache_count.get_or_create(&labels).inc();
        }
    }
    metrics
        .token_observations
        .get_or_create(&ModelProtocolLabels {
            model_id: model_id.clone(),
            provider_id: provider_id.clone(),
            api_protocol: api_protocol.clone(),
        })
        .inc();
    if let Some((user_id, apikey_id)) = apikey_scope(&observation) {
        metrics
            .apikey_observations
            .get_or_create(&ApiKeyModelLabels {
                user_id,
                apikey_id,
                model_id,
                provider_id,
            })
            .inc();
    }
    metrics
        .jobs
        .get_or_create(&ResultLabels {
            result: "processed".to_owned(),
        })
        .inc();
    Ok(())
}

fn normalize_usage(
    protocol: ApiProtocol,
    usage: &Map<String, Value>,
) -> (BTreeMap<String, u64>, bool) {
    match protocol {
        ApiProtocol::OpenAiChat => (
            openai_buckets(
                usage,
                "prompt_tokens",
                "completion_tokens",
                "prompt_tokens_details",
                "completion_tokens_details",
            ),
            complete(usage, &[&["prompt_tokens"], &["completion_tokens"]]),
        ),
        ApiProtocol::OpenAiResponses => (
            openai_buckets(
                usage,
                "input_tokens",
                "output_tokens",
                "input_tokens_details",
                "output_tokens_details",
            ),
            complete(usage, &[&["input_tokens"], &["output_tokens"]]),
        ),
        ApiProtocol::OpenAiEmbeddings => (
            bucket_map([(
                "input",
                first_tokens(usage, &["prompt_tokens", "input_tokens", "total_tokens"]),
            )]),
            complete(usage, &[&["prompt_tokens", "input_tokens", "total_tokens"]]),
        ),
        ApiProtocol::AnthropicMessages => (
            anthropic_buckets(usage),
            complete(usage, &[&["input_tokens"], &["output_tokens"]]),
        ),
        ApiProtocol::GeminiGenerateContent => (
            gemini_buckets(usage),
            complete(
                usage,
                &[
                    &["promptTokenCount", "prompt_token_count"],
                    &["candidatesTokenCount", "candidates_token_count"],
                ],
            ),
        ),
        ApiProtocol::OpenAiDecisions => {
            let cached = nested_tokens(usage, "input_tokens_details", "cached_tokens");
            let write = nested_tokens(usage, "input_tokens_details", "cache_write_tokens");
            let reasoning = nested_tokens(usage, "output_tokens_details", "reasoning_tokens");
            let input = first_tokens(usage, &["input_tokens"]);
            let output = first_tokens(usage, &["output_tokens"]);
            (
                bucket_map([
                    ("input", input.saturating_sub(cached).saturating_sub(write)),
                    ("cached_input", cached),
                    ("cache_write", write),
                    ("output", output.saturating_sub(reasoning)),
                    ("reasoning", reasoning),
                ]),
                complete(usage, &[&["input_tokens"], &["output_tokens"]]),
            )
        }
        ApiProtocol::TypeSafeSystemOne => (
            bucket_map([
                ("input", first_tokens(usage, &["input_tokens"])),
                ("output", first_tokens(usage, &["output_tokens"])),
            ]),
            complete(usage, &[&["input_tokens"], &["output_tokens"]]),
        ),
    }
}

fn openai_buckets(
    usage: &Map<String, Value>,
    input: &str,
    output: &str,
    input_details: &str,
    output_details: &str,
) -> BTreeMap<String, u64> {
    let cached = nested_tokens(usage, input_details, "cached_tokens");
    let reasoning = nested_tokens(usage, output_details, "reasoning_tokens");
    bucket_map([
        (
            "input",
            first_tokens(usage, &[input]).saturating_sub(cached),
        ),
        (
            "output",
            first_tokens(usage, &[output]).saturating_sub(reasoning),
        ),
        ("cached_input", cached),
        ("reasoning", reasoning),
    ])
}

fn anthropic_buckets(usage: &Map<String, Value>) -> BTreeMap<String, u64> {
    let creation_total = first_tokens(usage, &["cache_creation_input_tokens"]);
    let (write_5m, write_1h) = match usage.get("cache_creation").and_then(Value::as_object) {
        Some(creation) => (
            first_tokens(creation, &["ephemeral_5m_input_tokens"]),
            first_tokens(creation, &["ephemeral_1h_input_tokens"]),
        ),
        None => {
            let legacy = first_tokens(usage, &["cache_creation_input_1h_tokens"]);
            (creation_total.saturating_sub(legacy), legacy)
        }
    };
    bucket_map([
        ("input", first_tokens(usage, &["input_tokens"])),
        ("output", first_tokens(usage, &["output_tokens"])),
        (
            "cached_input",
            first_tokens(usage, &["cache_read_input_tokens"]),
        ),
        ("cache_write_5m", write_5m),
        ("cache_write_1h", write_1h),
    ])
}

fn gemini_buckets(usage: &Map<String, Value>) -> BTreeMap<String, u64> {
    let cached = first_tokens(
        usage,
        &["cachedContentTokenCount", "cached_content_token_count"],
    );
    bucket_map([
        (
            "input",
            first_tokens(usage, &["promptTokenCount", "prompt_token_count"])
                .saturating_sub(cached)
                .saturating_add(first_tokens(
                    usage,
                    &["toolUsePromptTokenCount", "tool_use_prompt_token_count"],
                )),
        ),
        (
            "output",
            first_tokens(usage, &["candidatesTokenCount", "candidates_token_count"]),
        ),
        ("cached_input", cached),
        (
            "reasoning",
            first_tokens(usage, &["thoughtsTokenCount", "thoughts_token_count"]),
        ),
    ])
}

fn bucket_map<const N: usize>(entries: [(&str, u64); N]) -> BTreeMap<String, u64> {
    entries
        .into_iter()
        .map(|(key, value)| (key.to_owned(), value))
        .collect()
}
fn nested_tokens(values: &Map<String, Value>, map_key: &str, value_key: &str) -> u64 {
    values
        .get(map_key)
        .and_then(Value::as_object)
        .map_or(0, |value| first_tokens(value, &[value_key]))
}
fn first_tokens(values: &Map<String, Value>, keys: &[&str]) -> u64 {
    keys.iter()
        .find_map(|key| values.get(*key).and_then(valid_token_count))
        .unwrap_or(0)
}
fn complete(values: &Map<String, Value>, groups: &[&[&str]]) -> bool {
    groups.iter().all(|group| {
        group
            .iter()
            .any(|key| values.get(*key).and_then(valid_token_count).is_some())
    })
}
fn valid_token_count(value: &Value) -> Option<u64> {
    match value {
        Value::Number(number) => number
            .as_u64()
            .or_else(|| number.as_i64().and_then(|value| u64::try_from(value).ok()))
            .or_else(|| {
                number
                    .as_f64()
                    .filter(|value| {
                        value.is_finite()
                            && *value >= 0.0
                            && *value <= MAX_EXACT_JSON_INTEGER
                            && value.fract() == 0.0
                    })
                    .map(|value| value as u64)
            }),
        _ => None,
    }
}

fn usage_size_within(usage: &Map<String, Value>, limit: usize) -> bool {
    fn consume(value: &Value, remaining: &mut usize) -> bool {
        let size = match value {
            Value::Null | Value::Bool(_) | Value::Number(_) => 16,
            Value::String(value) => value.len().saturating_add(2),
            Value::Array(values) => {
                for value in values {
                    if !consume(value, remaining) {
                        return false;
                    }
                }
                values.len().saturating_mul(2)
            }
            Value::Object(values) => {
                for (key, value) in values {
                    if !subtract(remaining, key.len().saturating_add(2))
                        || !consume(value, remaining)
                    {
                        return false;
                    }
                }
                0
            }
        };
        subtract(remaining, size)
    }
    fn subtract(remaining: &mut usize, size: usize) -> bool {
        let Some(next) = remaining.checked_sub(size) else {
            return false;
        };
        *remaining = next;
        true
    }
    let mut remaining = limit;
    for (key, value) in usage {
        if !subtract(&mut remaining, key.len().saturating_add(2)) || !consume(value, &mut remaining)
        {
            return false;
        }
    }
    true
}

fn labels_for_observation(observation: &TokenObservation) -> (String, String) {
    (
        bounded_model_id(&observation.model_id),
        observation
            .protocol
            .map(ApiProtocol::as_str)
            .unwrap_or("unknown")
            .to_owned(),
    )
}
fn apikey_scope(observation: &TokenObservation) -> Option<(String, String)> {
    (!observation.user_id.is_empty() && !observation.apikey_id.is_empty())
        .then(|| (observation.user_id.clone(), observation.apikey_id.clone()))
}

fn closed(value: &str, allowed: &[&str]) -> String {
    allowed
        .iter()
        .find(|candidate| **candidate == value)
        .copied()
        .unwrap_or("unknown")
        .to_owned()
}
fn bounded_outcome(value: &str, includes_limited: bool) -> String {
    let allowed = if includes_limited {
        &[
            "success",
            "limited",
            "http_4xx",
            "http_5xx",
            "idle_timeout",
            "cancelled_by_client",
            "stream_interrupted",
            "transport_error",
            "upstream_error",
            "unknown",
        ][..]
    } else {
        &[
            "success",
            "http_4xx",
            "http_5xx",
            "idle_timeout",
            "cancelled_by_client",
            "stream_interrupted",
            "transport_error",
            "upstream_error",
            "unknown",
        ][..]
    };
    closed(value, allowed)
}
fn bounded_protocol(value: &str) -> String {
    closed(
        value,
        &[
            "openai_chat",
            "openai_responses",
            "openai_embeddings",
            "anthropic_messages",
            "gemini_generate_content",
            "openai_decisions",
            "typesafe_systemone",
            "unknown",
        ],
    )
}
fn bounded_route_protocol(value: &str) -> String {
    closed(
        value,
        &[
            "openai_chat_completions",
            "openai_responses",
            "openai_embeddings",
            "anthropic_messages",
            "gemini_generate_content",
            "openai_decisions",
            "typesafe_systemone",
        ],
    )
}
fn bounded_method(value: &str) -> String {
    closed(
        value,
        &[
            "GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS", "HEAD", "unknown",
        ],
    )
}
fn bounded_path(value: &str) -> String {
    match value.trim() {
        "/v1/chat/completions"
        | "/v1/responses"
        | "/v1/embeddings"
        | "/v1/messages"
        | "/v1/decisions"
        | "/v1/systemone" => value.trim().to_owned(),
        path if protocol_for_path(path) == Some(ApiProtocol::GeminiGenerateContent) => {
            "/v1beta/models/:generateContent".to_owned()
        }
        _ => "other".to_owned(),
    }
}
fn bounded_model_id(value: &str) -> String {
    let value = value.trim();
    if value.is_empty()
        || value.len() > 128
        || !value.chars().all(|character| {
            character.is_ascii_alphanumeric() || matches!(character, '-' | '_' | '.' | '/' | ':')
        })
    {
        "other".to_owned()
    } else {
        value.to_owned()
    }
}
fn bounded_provider_id(value: &str) -> String {
    canonical_numeric_id(value).unwrap_or_else(|| "unknown".to_owned())
}
fn bounded_scope_id(value: &str) -> Option<String> {
    let value = value.trim();
    (!value.is_empty()
        && value.len() <= 128
        && value.chars().all(|character| {
            character.is_ascii_alphanumeric() || matches!(character, '-' | '_' | '.' | ':')
        }))
    .then(|| value.to_owned())
}
fn canonical_numeric_id(value: &str) -> Option<String> {
    let value = value.trim();
    if value.is_empty() || value.len() > 20 || value.starts_with('0') {
        return None;
    }
    value
        .parse::<u64>()
        .ok()
        .filter(|id| *id > 0)
        .map(|_| value.to_owned())
}

fn bounded_apikey_id(value: &str) -> Option<String> {
    let value = value.trim();
    (!value.is_empty()
        && value.len() <= 128
        && value.chars().all(|character| {
            character.is_ascii_alphanumeric() || matches!(character, '-' | '_' | '.' | ':')
        }))
    .then(|| value.to_owned())
}

#[cfg(test)]
mod tests {
    use super::*;
    use prometheus_client::encoding::text::encode;

    fn exposition(registry: &Registry) -> String {
        let mut text = String::new();
        encode(&mut text, registry).expect("encode metrics");
        text
    }

    #[test]
    fn initial_supply_route_metrics_use_only_known_protocol_labels() {
        let mut registry = Registry::default();
        let metrics = GatewayMetrics::register(&mut registry);
        metrics.observe_initial_supply_route("openai_responses", "anthropic_messages", true);
        metrics.observe_initial_supply_route("openai_responses", "openai_responses", false);
        metrics.observe_initial_supply_route("attacker-controlled", "openai_responses", false);
        let output = exposition(&registry);
        assert!(output.contains("ai_gateway_initial_supply_routes_total"));
        assert!(output.contains("execution_mode=\"converted\""));
        assert!(output.contains("execution_mode=\"native\""));
        assert!(!output.contains("attacker-controlled"));
    }

    #[test]
    fn gateway_metrics_keep_baseline_names_and_closed_labels() {
        let mut registry = Registry::default();
        let metrics = GatewayMetrics::register(&mut registry);
        metrics.observe_user_model_request(
            "user-42",
            "key-public-7",
            "gpt-5",
            "21",
            "success",
            Duration::from_secs(1),
            Some(Duration::from_millis(20)),
            true,
        );
        metrics.observe_final_model_request(
            "claude-haiku-4-5",
            "anthropic_messages",
            "success",
            Duration::from_secs(1),
            None,
            true,
        );
        metrics.observe_llm_limit_denied("user-42", "key-public-7", "api_key_rpm_exceeded");
        metrics.observe_supply_attempt(
            "user-42",
            "key-public-7",
            "gpt-5",
            "21",
            "31",
            502,
            Duration::from_millis(250),
        );
        metrics.observe_auth_rejection("sk-apg-secret-value");
        metrics.set_usage_reports_inflight(7);
        let text = exposition(&registry);
        assert!(text.contains("tclaw_gateway_user_model_requests_total{user_id=\"user-42\",apikey_id=\"key-public-7\",model_id=\"gpt-5\",provider_id=\"21\",outcome=\"success\"} 1"));
        assert!(text.contains("tclaw_gateway_user_model_request_duration_seconds_count{user_id=\"user-42\",apikey_id=\"key-public-7\",model_id=\"gpt-5\",provider_id=\"21\"} 1"));
        assert!(text.contains("tclaw_gateway_user_model_first_output_seconds_count{user_id=\"user-42\",apikey_id=\"key-public-7\",model_id=\"gpt-5\",provider_id=\"21\"} 1"));
        assert!(text.contains("tclaw_gateway_user_model_fallback_total{user_id=\"user-42\",apikey_id=\"key-public-7\",model_id=\"gpt-5\",provider_id=\"21\"} 1"));
        assert!(text.contains("tclaw_gateway_supply_attempts_total{user_id=\"user-42\",apikey_id=\"key-public-7\",model_id=\"gpt-5\",provider_id=\"21\",offer_id=\"31\",status_code=\"502\"} 1"));
        assert!(text.contains("tclaw_gateway_supply_attempt_duration_seconds_count{user_id=\"user-42\",apikey_id=\"key-public-7\",model_id=\"gpt-5\",provider_id=\"21\",offer_id=\"31\"} 1"));
        assert!(text.contains("tclaw_gateway_llm_limit_denied_total{user_id=\"user-42\",apikey_id=\"key-public-7\",limit_type=\"apikey_rpm\"} 1"));
        assert!(text.contains("tclaw_gateway_final_model_requests_total{model_id=\"claude-haiku-4-5\",api_protocol=\"anthropic_messages\",outcome=\"success\",fallback=\"true\"} 1"));
        assert!(text.contains("tclaw_gateway_auth_rejections_total{reason=\"unknown\"} 1"));
        assert!(text.contains("tclaw_gateway_usage_reports_inflight 7"));
        assert!(!text.contains("tclaw_gateway_llm_requests_total"));
        assert!(!text.contains("sk-apg-secret-value"));
    }

    #[test]
    fn quota_history_metrics_track_valid_scopes_until_guard_drop() {
        let mut registry = Registry::default();
        let metrics = GatewayMetrics::register(&mut registry);
        let guard = metrics
            .track_quota_admission("42", "key-public_7", "gpt-5", "21")
            .expect("canonical user should be tracked");
        let active = exposition(&registry);
        assert!(
            active.contains("tclaw_gateway_user_quota_admitted_requests_total{user_id=\"42\"} 1")
        );
        assert!(active.contains("tclaw_gateway_user_inflight_requests{user_id=\"42\"} 1"));
        assert!(active.contains("tclaw_gateway_apikey_quota_admitted_requests_total{user_id=\"42\",apikey_id=\"key-public_7\"} 1"));
        assert!(active.contains(
            "tclaw_gateway_apikey_inflight_requests{user_id=\"42\",apikey_id=\"key-public_7\"} 1"
        ));
        assert!(active.contains("tclaw_gateway_apikey_model_inflight_requests{user_id=\"42\",apikey_id=\"key-public_7\",model_id=\"gpt-5\",provider_id=\"21\"} 1"));
        assert!(active.contains("tclaw_gateway_user_quota_history_metrics_info 1"));
        assert!(active.contains("tclaw_gateway_apikey_quota_history_metrics_info 1"));

        drop(guard);
        let released = exposition(&registry);
        assert!(released.contains("tclaw_gateway_user_inflight_requests{user_id=\"42\"} 0"));
        assert!(released.contains(
            "tclaw_gateway_apikey_inflight_requests{user_id=\"42\",apikey_id=\"key-public_7\"} 0"
        ));
        assert!(released.contains("tclaw_gateway_apikey_model_inflight_requests{user_id=\"42\",apikey_id=\"key-public_7\",model_id=\"gpt-5\",provider_id=\"21\"} 0"));
    }

    #[test]
    fn retargeted_quota_admission_keeps_one_logical_admission() {
        let mut registry = Registry::default();
        let metrics = GatewayMetrics::register(&mut registry);
        let mut guard = metrics
            .track_quota_admission("42", "key-public_7", "supplier/shared", "21")
            .expect("canonical user should be tracked");

        metrics.retarget_quota_admission(&mut guard, "42", "key-public_7", "supplier/shared", "22");
        let retargeted = exposition(&registry);
        assert!(
            retargeted
                .contains("tclaw_gateway_user_quota_admitted_requests_total{user_id=\"42\"} 1")
        );
        assert!(retargeted.contains("tclaw_gateway_apikey_quota_admitted_requests_total{user_id=\"42\",apikey_id=\"key-public_7\"} 1"));
        assert!(retargeted.contains("tclaw_gateway_user_inflight_requests{user_id=\"42\"} 1"));
        assert!(retargeted.contains(
            "tclaw_gateway_apikey_inflight_requests{user_id=\"42\",apikey_id=\"key-public_7\"} 1"
        ));
        assert!(retargeted.contains("tclaw_gateway_apikey_model_inflight_requests{user_id=\"42\",apikey_id=\"key-public_7\",model_id=\"supplier/shared\",provider_id=\"21\"} 0"));
        assert!(retargeted.contains("tclaw_gateway_apikey_model_inflight_requests{user_id=\"42\",apikey_id=\"key-public_7\",model_id=\"supplier/shared\",provider_id=\"22\"} 1"));

        drop(guard);
        let released = exposition(&registry);
        assert!(released.contains("tclaw_gateway_user_inflight_requests{user_id=\"42\"} 0"));
        assert!(released.contains(
            "tclaw_gateway_apikey_inflight_requests{user_id=\"42\",apikey_id=\"key-public_7\"} 0"
        ));
        assert!(released.contains("tclaw_gateway_apikey_model_inflight_requests{user_id=\"42\",apikey_id=\"key-public_7\",model_id=\"supplier/shared\",provider_id=\"22\"} 0"));
    }

    #[test]
    fn invalid_apikey_suppresses_only_apikey_quota_history() {
        let mut registry = Registry::default();
        let metrics = GatewayMetrics::register(&mut registry);
        let guard = metrics
            .track_quota_admission("42", "secret/value", "gpt-5", "")
            .expect("valid user remains observable");
        let text = exposition(&registry);
        assert!(
            text.contains("tclaw_gateway_user_quota_admitted_requests_total{user_id=\"42\"} 1")
        );
        assert!(!text.contains("apikey_quota_admitted_requests_total{"));
        drop(guard);
        assert!(
            metrics
                .track_quota_admission("user-42", "key-7", "gpt-5", "")
                .is_none()
        );
    }

    #[test]
    fn missing_supply_provider_is_labeled_unknown() {
        let mut registry = Registry::default();
        let metrics = GatewayMetrics::register(&mut registry);
        metrics.observe_user_model_request(
            "user-42",
            "key-public-7",
            "gpt-5",
            "",
            "success",
            Duration::from_secs(1),
            None,
            false,
        );
        let text = exposition(&registry);
        assert!(text.contains("provider_id=\"unknown\""));
    }

    #[test]
    fn local_quota_operational_metrics_keep_closed_outcomes() {
        let mut registry = Registry::default();
        let metrics = GatewayMetrics::register(&mut registry);
        metrics.observe_local_quota_admission_wait("recovered", Duration::from_millis(25));
        metrics.observe_local_quota_admission_wait("secret", Duration::from_millis(1));
        metrics.observe_local_quota_sync("transport_error", Duration::from_millis(10));
        let text = exposition(&registry);
        assert!(text.contains(
            "tclaw_gateway_local_quota_admission_wait_seconds_count{outcome=\"recovered\"} 1"
        ));
        assert!(text.contains(
            "tclaw_gateway_local_quota_admission_wait_seconds_count{outcome=\"unknown\"} 1"
        ));
        assert!(text.contains(
            "tclaw_gateway_local_quota_sync_duration_seconds_count{outcome=\"transport_error\"} 1"
        ));
        assert!(!text.contains("secret"));
    }

    #[test]
    fn token_pool_normalizes_and_drains() {
        let mut registry = Registry::default();
        let pool = TokenMetricsPool::register(
            &mut registry,
            TokenMetricsConfig {
                workers: 1,
                queue_size: 2,
                max_observation_bytes: 128,
            },
        );
        assert!(pool.try_submit(TokenObservation { user_id: "user-42".into(), apikey_id: "key-public-7".into(), model_id: "gpt-5".into(), provider_id: "21".into(), protocol: Some(ApiProtocol::OpenAiChat), raw_usage: br#"{"prompt_tokens":10,"completion_tokens":5,"prompt_tokens_details":{"cached_tokens":3}}"#.to_vec(), native_usage: None }));
        pool.shutdown();
        let text = exposition(&registry);
        assert!(text.contains("tclaw_gateway_llm_tokens_total{model_id=\"gpt-5\",provider_id=\"21\",api_protocol=\"openai_chat\",token_type=\"input\"} 7"));
        assert!(text.contains("tclaw_gateway_apikey_token_observations_total{user_id=\"user-42\",apikey_id=\"key-public-7\",model_id=\"gpt-5\",provider_id=\"21\"} 1"));
        assert!(text.contains("tclaw_gateway_token_metric_jobs_total{result=\"processed\"} 1"));
        assert!(!text.contains("tclaw_gateway_llm_usage_observations_total"));
    }

    #[test]
    fn token_pool_overload_and_oversize_never_expose_payload() {
        let mut registry = Registry::default();
        let pool = TokenMetricsPool::register(
            &mut registry,
            TokenMetricsConfig {
                workers: 1,
                queue_size: 1,
                max_observation_bytes: 8,
            },
        );
        assert!(!pool.try_submit(TokenObservation {
            model_id: "gpt-5".into(),
            protocol: Some(ApiProtocol::OpenAiChat),
            raw_usage: b"secret-payload".to_vec(),
            ..TokenObservation::default()
        }));
        pool.shutdown();
        let text = exposition(&registry);
        assert!(text.contains("tclaw_gateway_token_metric_jobs_total{result=\"oversized\"} 1"));
        assert!(!text.contains("secret-payload"));
    }

    #[test]
    fn protocol_mapping_matches_gateway_paths() {
        assert_eq!(
            protocol_for_path("/v1/decisions"),
            Some(ApiProtocol::OpenAiDecisions)
        );
        assert_eq!(
            protocol_for_path("/v1/systemone"),
            Some(ApiProtocol::TypeSafeSystemOne)
        );
        assert_eq!(
            protocol_for_path("/v1/messages"),
            Some(ApiProtocol::AnthropicMessages)
        );
        assert_eq!(
            protocol_for_path("/v1beta/models/gemini-2.5-pro:streamGenerateContent"),
            Some(ApiProtocol::GeminiGenerateContent)
        );
        assert_eq!(protocol_for_path("/unknown"), None);
    }

    #[test]
    fn decision_route_send_and_terminal_metrics_use_closed_labels() {
        let mut registry = Registry::default();
        let metrics = GatewayMetrics::register(&mut registry);
        metrics.observe_request("POST", "/v1/decisions", 502, Duration::ZERO, 0, 0);
        metrics.observe_request("POST", "/v1/systemone", 200, Duration::ZERO, 0, 0);
        metrics.observe_initial_supply_route("openai_decisions", "typesafe_systemone", true);
        metrics.observe_provider_send_attempt(
            "openai_decisions",
            "typesafe_systemone",
            "converted",
            0,
            "timeout",
        );
        metrics.observe_terminal_delivery(
            "openai_decisions",
            "typesafe_systemone",
            "converted",
            "unknown",
        );
        metrics.observe_provider_send_attempt("secret", "secret", "secret", 0, "secret");
        let text = exposition(&registry);
        assert!(text.contains("path=\"/v1/decisions\""));
        assert!(text.contains("path=\"/v1/systemone\""));
        assert!(text.contains("ai_gateway_initial_supply_routes_total{entry_protocol=\"openai_decisions\",upstream_protocol=\"typesafe_systemone\",execution_mode=\"converted\"} 1"));
        assert!(text.contains("ai_gateway_provider_send_attempts_total{entry_protocol=\"openai_decisions\",upstream_protocol=\"typesafe_systemone\",execution_mode=\"converted\",result=\"timeout\"} 1"));
        assert!(text.contains("ai_gateway_terminal_deliveries_total{entry_protocol=\"openai_decisions\",upstream_protocol=\"typesafe_systemone\",execution_mode=\"converted\",delivery_status=\"unknown\"} 1"));
        assert!(!text.contains("secret"));
    }

    #[test]
    fn decision_token_metrics_keep_cache_write_disjoint_and_reject_invalid_usage() {
        let mut registry = Registry::default();
        let pool = TokenMetricsPool::register(&mut registry, TokenMetricsConfig::default());
        let openai: Map<String, Value> = serde_json::from_value(serde_json::json!({
            "input_tokens":10,"output_tokens":2,"total_tokens":12,
            "input_tokens_details":{"cached_tokens":2,"cache_write_tokens":3},
            "output_tokens_details":{"reasoning_tokens":1}
        }))
        .unwrap();
        assert!(pool.try_submit(TokenObservation {
            model_id: "decision-model".into(),
            protocol: Some(ApiProtocol::OpenAiDecisions),
            native_usage: Some(openai),
            ..TokenObservation::default()
        }));
        let typesafe: Map<String, Value> = serde_json::from_value(serde_json::json!({
            "input_tokens":10,"output_tokens":2
        }))
        .unwrap();
        assert!(pool.try_submit(TokenObservation {
            model_id: "typesafe-model".into(),
            protocol: Some(ApiProtocol::TypeSafeSystemOne),
            native_usage: Some(typesafe),
            ..TokenObservation::default()
        }));
        let invalid: Map<String, Value> = serde_json::from_value(serde_json::json!({
            "input_tokens":i64::MAX,"output_tokens":1,"total_tokens":i64::MAX,
            "input_tokens_details":{"cached_tokens":0,"cache_write_tokens":0},
            "output_tokens_details":{"reasoning_tokens":0}
        }))
        .unwrap();
        assert!(pool.try_submit(TokenObservation {
            model_id: "invalid-decision".into(),
            protocol: Some(ApiProtocol::OpenAiDecisions),
            native_usage: Some(invalid),
            ..TokenObservation::default()
        }));
        pool.shutdown();
        let text = exposition(&registry);
        for (token_type, count) in [
            ("input", 5),
            ("cached_input", 2),
            ("cache_write", 3),
            ("output", 1),
            ("reasoning", 1),
        ] {
            assert!(text.contains(&format!("model_id=\"decision-model\",provider_id=\"unknown\",api_protocol=\"openai_decisions\",token_type=\"{token_type}\"}} {count}")));
        }
        assert!(text.contains("model_id=\"typesafe-model\",provider_id=\"unknown\",api_protocol=\"typesafe_systemone\",token_type=\"input\"} 10"));
        assert!(text.contains("result=\"unverified\""));
        assert!(!text.contains("tclaw_gateway_llm_tokens_total{model_id=\"invalid-decision\""));
    }
}
