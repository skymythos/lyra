//! Execution of an already-authorized and quota-admitted provider request.
//!
//! The HTTP engine owns request normalization, identity, policy, and admission.
//! This module owns the stateful provider lifecycle after admission: managed
//! WebSearch planning, tool execution, model fallback, and response delivery.

use std::{
    panic::AssertUnwindSafe,
    sync::Arc,
    time::{Duration, Instant},
};

use bytes::Bytes;
use chrono::{SecondsFormat, Utc};
use futures_util::FutureExt;
use http_body_util::{BodyExt, Full};
use hyper::{
    Response, StatusCode,
    body::{Body, Incoming},
    header::{CONTENT_TYPE, HeaderValue},
};
use serde_json::{Map, Value};
use tokio::time::{Instant as TokioInstant, sleep};

use super::{
    GatewayBody, RequestMetadata,
    delivery::{
        AdmissionPermit, ConvertedStreamBody, ConvertedStreamOwner, DELIVERY_COMPLETED,
        DELIVERY_INTERRUPTED, DELIVERY_UNKNOWN, Finalizer, Observability, ObservedBody,
        RequestStarted, bounded_usage_facts, reported_error_response, usage_report_error_response,
    },
    protocol_error,
    proxy_headers::{
        sanitize_transformed_response_headers, strip_internal_headers, upstream_request_id,
    },
    request_protocol, web_search as managed_web_search, with_request_id,
};

// Non-stream responses are held until Platform acknowledges their usage report.
// Bound the per-request memory needed for that delivery guarantee.
const MAX_BUFFERED_RESPONSE_BYTES: usize = 64 << 20;

// Preserve bounded provider facts for review when native usage cannot be trusted.
fn unverified_conversion_facts(
    kind: super::protocol_adapter::AdapterKind,
    bytes: &[u8],
) -> (ParseResult, bool) {
    let mut parsed = ParseResult {
        family: crate::usage::detect_family(kind.upstream_path()),
        ..ParseResult::default()
    };
    let Ok(Value::Object(source)) = serde_json::from_slice::<Value>(bytes) else {
        return (parsed, false);
    };
    if let Some(model) = source.get("model").and_then(Value::as_str).filter(|model| {
        !model.trim().is_empty()
            && model.len() <= super::protocol_adapter::MAX_UPSTREAM_MODEL_BYTES
            && !model.contains('\0')
    }) {
        parsed.response_model = model.to_owned();
    }
    let usage_present = source.contains_key("usage");
    if let Some(usage) = source.get("usage").and_then(Value::as_object) {
        parsed.usage = bounded_usage_facts(std::slice::from_ref(usage));
    }
    (parsed, usage_present)
}
use crate::{
    identity::ApiKeySnapshot,
    metrics::QuotaAdmissionGuard,
    provider::transport::{
        AttemptSignal, FallbackDecision, ProviderProtocol, ProviderTarget, ReplayableRequest,
        SharedTransport, SsePrereadError, classify_fallback, explicit_supply_rejection,
        inspect_first_sse_data, inspect_supply_rejection,
    },
    quota::Manager,
    runtime::usage_reporter::UsageReporter,
    usage::{
        Family, ParseResult, ToolExecution, ToolFacts, native_text_protocol,
        native_text_usage_complete, parse_body, parse_native_text_body,
    },
    web_search::{SearchBackend, SearchRequest, SearchResponse},
};

/// Cloneable runtime dependencies shared by all admitted executions.
pub(super) struct ExecutionRuntime {
    pub(super) supply: Option<super::supply::SupplyClient>,
    pub(super) provider: SharedTransport,
    pub(super) reporter: UsageReporter,
    pub(super) quota: Arc<Manager>,
    pub(super) stream_idle_timeout: Duration,
    pub(super) web_search: Option<Arc<dyn SearchBackend>>,
    pub(super) observability: Observability,
}

/// Facts fixed by the HTTP engine before provider execution begins.
pub(super) struct AdmittedRequest {
    pub(super) snapshot: ApiKeySnapshot,
    pub(super) metadata: RequestMetadata,
    pub(super) path: String,
    pub(super) requested_model: String,
    pub(super) stream: bool,
    pub(super) replayable: ReplayableRequest,
    pub(super) supply_dispatch: Option<super::supply::SupplyDispatch>,
    pub(super) protocol: ProviderProtocol,
    pub(super) fallbacks: Vec<String>,
    pub(super) managed_search: bool,
    pub(super) started: RequestStarted,
    pub(super) permit_guard: AdmissionPermit,
    pub(super) admission_metrics: Option<Arc<QuotaAdmissionGuard>>,
}

pub(super) async fn execute(
    runtime: ExecutionRuntime,
    request: AdmittedRequest,
) -> Response<GatewayBody> {
    let request_id = request.metadata.request_id.clone();
    let path = request.path.clone();
    let detached_request_id = request_id.clone();
    let detached_path = path.clone();
    let metrics = runtime.observability.metrics.clone();
    // The admitted request may already have reached a provider when its client
    // disconnects. Keep upstream consumption and usage acknowledgement alive.
    let guard = runtime
        .observability
        .drain
        .as_ref()
        .map(crate::drain::DrainController::track_upstream_body_drain);
    let task = tokio::spawn(async move {
        let _guard = guard;
        match AssertUnwindSafe(AdmittedExecution::new(runtime, request).run())
            .catch_unwind()
            .await
        {
            Ok(response) => response,
            Err(_) => {
                metrics.observe_recovered_panic("request");
                tracing::error!(
                    target: "gateway.runtime.panic",
                    request_id = %detached_request_id,
                    panic_boundary = "request",
                    "admitted request panic recovered"
                );
                with_request_id(
                    protocol_error(
                        &detached_path,
                        StatusCode::INTERNAL_SERVER_ERROR,
                        "internal gateway error",
                        "internal_gateway_error",
                        &detached_request_id,
                    ),
                    &detached_request_id,
                )
            }
        }
    });
    match task.await {
        Ok(response) => response,
        Err(error) => {
            tracing::error!(request_id, %error, "admitted request task failed before delivery");
            with_request_id(
                protocol_error(
                    &path,
                    StatusCode::INTERNAL_SERVER_ERROR,
                    "internal gateway error",
                    "internal_gateway_error",
                    &request_id,
                ),
                &request_id,
            )
        }
    }
}

struct AdmittedExecution {
    runtime: ExecutionRuntime,
    snapshot: ApiKeySnapshot,
    metadata: RequestMetadata,
    path: String,
    requested_model: String,
    stream: bool,
    replayable: ReplayableRequest,
    supply_dispatch: Option<super::supply::SupplyDispatch>,
    protocol: ProviderProtocol,
    fallbacks: Vec<String>,
    managed_search: bool,
    started: RequestStarted,
    permit_guard: AdmissionPermit,
    admission_metrics: Option<Arc<QuotaAdmissionGuard>>,
    prior_usage: Map<String, Value>,
    tool_facts: Option<ToolFacts>,
}

impl AdmittedExecution {
    fn new(runtime: ExecutionRuntime, request: AdmittedRequest) -> Self {
        Self {
            runtime,
            snapshot: request.snapshot,
            metadata: request.metadata,
            path: request.path,
            requested_model: request.requested_model,
            stream: request.stream,
            replayable: request.replayable,
            supply_dispatch: request.supply_dispatch,
            protocol: request.protocol,
            fallbacks: request.fallbacks,
            managed_search: request.managed_search,
            started: request.started,
            permit_guard: request.permit_guard,
            admission_metrics: request.admission_metrics,
            prior_usage: Map::new(),
            tool_facts: None,
        }
    }

    async fn run(mut self) -> Response<GatewayBody> {
        if self.snapshot.config.supply_enabled {
            if self
                .supply_dispatch
                .as_ref()
                .is_some_and(|dispatch| dispatch.decision.is_some())
            {
                return self.forward_decision().await;
            }
            return self.forward_supply().await;
        }
        if self.managed_search
            && let Some(response) = self.prepare_managed_search().await
        {
            return response;
        }
        self.forward_with_fallbacks().await
    }

    fn finalizer(&mut self, model: &str, stream: bool, status: StatusCode) -> Finalizer {
        Finalizer::new(
            self.snapshot.clone(),
            self.metadata.clone(),
            self.path.clone(),
            model.to_owned(),
            self.requested_model.clone(),
            stream,
            self.started,
            status,
            self.runtime.reporter.clone(),
            self.runtime.quota.clone(),
            self.permit_guard.transfer(),
            self.runtime.observability.clone(),
            self.admission_metrics.clone(),
        )
        .with_usage_path(self.upstream_path())
        .with_prior_usage(self.prior_usage.clone())
        .with_tool_facts(self.tool_facts.clone())
    }

    async fn finish_error(
        &mut self,
        status: StatusCode,
        message: &'static str,
        code: &'static str,
        outcome: &'static str,
        parsed: ParseResult,
    ) -> Response<GatewayBody> {
        self.finish_error_with_first_token(status, message, code, outcome, parsed, None)
            .await
    }

    async fn finish_error_with_first_token(
        &mut self,
        status: StatusCode,
        message: &'static str,
        code: &'static str,
        outcome: &'static str,
        parsed: ParseResult,
        first_token: Option<i64>,
    ) -> Response<GatewayBody> {
        let requested_model = self.requested_model.clone();
        if self
            .finalizer(&requested_model, self.stream, status)
            .finish(outcome, parsed, first_token, DELIVERY_UNKNOWN)
            .await
            .is_err()
        {
            return usage_report_error_response(&self.path, &self.metadata.request_id);
        }
        with_request_id(
            protocol_error(&self.path, status, message, code, &self.metadata.request_id),
            &self.metadata.request_id,
        )
    }

    async fn prepare_managed_search(&mut self) -> Option<Response<GatewayBody>> {
        let planning = match self.plan_managed_search().await {
            PlanningOutcome::Continue(planning) => planning,
            PlanningOutcome::Respond(response) => return Some(response),
        };
        let Some(calls) = planning.calls else {
            return Some(self.deliver_planning_response(planning).await);
        };

        self.tool_facts = Some(ToolFacts::web_search(calls.len()));
        let searches = match self.execute_searches(&calls, &planning.parsed).await {
            Ok(searches) => searches,
            Err(response) => return Some(response),
        };
        let follow_up = match managed_web_search::follow_up(
            &self.path,
            self.replayable.body(),
            &planning.response,
            &calls,
            &searches,
        ) {
            Ok(body) => body,
            Err(_) => {
                return Some(
                    self.finish_error(
                        StatusCode::BAD_GATEWAY,
                        "build WebSearch follow-up failed",
                        "web_search_follow_up_failed",
                        "web_search_error",
                        planning.parsed,
                    )
                    .await,
                );
            }
        };
        self.prior_usage = planning.parsed.usage;
        self.replayable.replace_body(follow_up);
        None
    }

    async fn plan_managed_search(&mut self) -> PlanningOutcome {
        let target = self.provider_target();
        let mut first_request = self.replayable.clone();
        let first_body = match managed_web_search::first_request(&self.path, self.replayable.body())
        {
            Ok(body) => body,
            Err(_) => {
                return PlanningOutcome::Respond(
                    self.finish_error(
                        StatusCode::BAD_REQUEST,
                        "invalid WebSearch request",
                        "unsupported_web_search_tool",
                        "upstream_error",
                        ParseResult::default(),
                    )
                    .await,
                );
            }
        };
        first_request.replace_body(first_body);
        let attempt = match first_request.attempt(target, None) {
            Ok(attempt) => attempt,
            Err(_) => {
                return PlanningOutcome::Respond(
                    self.finish_error(
                        StatusCode::BAD_GATEWAY,
                        "invalid upstream WebSearch request",
                        "invalid_upstream_request",
                        "upstream_error",
                        ParseResult::default(),
                    )
                    .await,
                );
            }
        };
        let attempt_started = Instant::now();
        let sent = self.runtime.provider.send(attempt).await;
        let (send_status, send_id, failure) = match &sent {
            Ok(response) => (
                Some(response.status()),
                self.response_request_id(response.headers()),
                "",
            ),
            Err(_) => (None, String::new(), "transport_error"),
        };
        self.record_provider_send(
            &self.requested_model,
            1,
            send_status,
            attempt_started.elapsed(),
            &send_id,
            failure,
        );
        let response = match sent {
            Ok(response) => response,
            Err(_) => {
                return PlanningOutcome::Respond(
                    self.finish_error(
                        StatusCode::BAD_GATEWAY,
                        "upstream WebSearch planning failed",
                        "upstream_request_failed",
                        "transport_error",
                        ParseResult::default(),
                    )
                    .await,
                );
            }
        };
        self.parse_planning_response(response).await
    }

    async fn parse_planning_response(&mut self, response: Response<Incoming>) -> PlanningOutcome {
        let status = response.status();
        let mut headers = response.headers().clone();
        let upstream_id = self.response_request_id(&headers);
        let collected = match collect_body_with_idle_timeout(
            response.into_body(),
            self.runtime.stream_idle_timeout,
            4 << 20,
        )
        .await
        {
            Ok(body) => body,
            Err(CollectBodyError::IdleTimeout(partial)) => {
                let parsed = parse_body(crate::usage::detect_family(&self.path), &partial.bytes);
                let first_token = partial
                    .first_chunk
                    .map(|first| latency_ms(self.started.monotonic, first));
                return PlanningOutcome::Respond(
                    self.finish_error_with_first_token(
                        StatusCode::GATEWAY_TIMEOUT,
                        "upstream WebSearch planning idle timeout",
                        "stream_idle_timeout",
                        "idle_timeout",
                        parsed,
                        first_token,
                    )
                    .await,
                );
            }
            Err(CollectBodyError::Upstream(_, partial)) => {
                let parsed = parse_body(crate::usage::detect_family(&self.path), &partial.bytes);
                let first_token = partial
                    .first_chunk
                    .map(|first| latency_ms(self.started.monotonic, first));
                return PlanningOutcome::Respond(
                    self.finish_error_with_first_token(
                        StatusCode::BAD_GATEWAY,
                        "read upstream WebSearch planning response failed",
                        "upstream_request_failed",
                        "transport_error",
                        parsed,
                        first_token,
                    )
                    .await,
                );
            }
            Err(CollectBodyError::TooLarge(partial)) => {
                let parsed = parse_body(crate::usage::detect_family(&self.path), &partial.bytes);
                let first_token = partial
                    .first_chunk
                    .map(|first| latency_ms(self.started.monotonic, first));
                return PlanningOutcome::Respond(
                    self.finish_error_with_first_token(
                        StatusCode::BAD_GATEWAY,
                        "upstream WebSearch planning response is too large",
                        "upstream_response_too_large",
                        "upstream_error",
                        parsed,
                        first_token,
                    )
                    .await,
                );
            }
        };
        let first_token = collected
            .first_chunk
            .map(|first| latency_ms(self.started.monotonic, first));
        let collected = collected.bytes;
        let parsed = parse_body(crate::usage::detect_family(&self.path), &collected);
        if !status.is_success() {
            strip_internal_headers(&mut headers);
            let requested_model = self.requested_model.clone();
            return PlanningOutcome::Respond(
                self.deliver_buffered(
                    collected,
                    headers,
                    &requested_model,
                    status,
                    upstream_id,
                    false,
                    first_token,
                )
                .await,
            );
        }
        let response: Value = match serde_json::from_slice(&collected) {
            Ok(response) => response,
            Err(_) => {
                return PlanningOutcome::Respond(
                    self.finish_error(
                        StatusCode::BAD_GATEWAY,
                        "invalid upstream WebSearch planning response",
                        "invalid_upstream_response",
                        "upstream_error",
                        parsed,
                    )
                    .await,
                );
            }
        };
        log_planning_shape(&self.metadata.request_id, &response);
        let calls = match managed_web_search::tool_calls(&self.path, &response) {
            Ok(calls) => calls,
            Err(_) => {
                return PlanningOutcome::Respond(
                    self.finish_error(
                        StatusCode::BAD_GATEWAY,
                        "invalid upstream WebSearch tool call",
                        "invalid_web_search_tool_call",
                        "upstream_error",
                        parsed,
                    )
                    .await,
                );
            }
        };
        PlanningOutcome::Continue(PlanningResponse {
            status,
            headers,
            upstream_request_id: upstream_id,
            collected,
            response,
            parsed,
            calls,
            first_token,
        })
    }

    async fn deliver_planning_response(
        &mut self,
        planning: PlanningResponse,
    ) -> Response<GatewayBody> {
        let response_body = if self.stream {
            match managed_web_search::synthetic_sse(&self.path, &planning.response) {
                Ok(body) => body,
                Err(_) => {
                    return self
                        .finish_error(
                            StatusCode::BAD_GATEWAY,
                            "encode WebSearch stream failed",
                            "invalid_web_search_stream",
                            "upstream_error",
                            planning.parsed,
                        )
                        .await;
                }
            }
        } else {
            planning.collected
        };
        let mut headers = planning.headers;
        strip_internal_headers(&mut headers);
        sanitize_transformed_response_headers(&mut headers);
        headers.insert(
            CONTENT_TYPE,
            HeaderValue::from_static(if self.stream {
                "text/event-stream"
            } else {
                "application/json"
            }),
        );
        if !self.stream {
            return self
                .deliver_buffered(
                    response_body,
                    headers,
                    &self.requested_model.clone(),
                    planning.status,
                    planning.upstream_request_id,
                    false,
                    planning.first_token,
                )
                .await;
        }
        let requested_model = self.requested_model.clone();
        let mut finalizer = self.finalizer(&requested_model, true, planning.status);
        finalizer.upstream_request_id = planning.upstream_request_id;
        let body = ObservedBody::stream(
            Full::new(response_body),
            finalizer,
            self.runtime.stream_idle_timeout,
        )
        .boxed_unsync();
        let mut response = Response::new(body);
        *response.status_mut() = planning.status;
        *response.headers_mut() = headers;
        response
    }

    async fn execute_searches(
        &mut self,
        calls: &[managed_web_search::ToolCall],
        parsed: &ParseResult,
    ) -> Result<Vec<SearchResponse>, Response<GatewayBody>> {
        let Some(backend) = self.runtime.web_search.clone() else {
            unreachable!("managed WebSearch availability was checked before quota admission");
        };
        let mut searches = Vec::with_capacity(calls.len());
        for (index, call) in calls.iter().enumerate() {
            let execution_started_at = Utc::now().to_rfc3339_opts(SecondsFormat::Millis, true);
            let execution_started = Instant::now();
            let attempt = backend
                .search_attempt(SearchRequest {
                    query: call.query.clone(),
                })
                .await;
            let duration_ms =
                u64::try_from(execution_started.elapsed().as_millis()).unwrap_or(u64::MAX);
            let provider = attempt.provider.map(|provider| provider.as_str());
            let usage = attempt.result.as_ref().ok().map(|response| &response.usage);
            let sequence = u32::try_from(index + 1).unwrap_or(u32::MAX);
            let execution = match &attempt.result {
                Ok(response) => ToolExecution::succeeded(
                    sequence,
                    execution_started_at,
                    duration_ms,
                    response.results.len(),
                ),
                Err(error) => ToolExecution::failed(
                    sequence,
                    execution_started_at,
                    duration_ms,
                    attempt.attempted,
                    error.code(),
                ),
            };
            self.tool_facts
                .as_mut()
                .expect("managed WebSearch tool facts were initialized")
                .record_web_search_execution(provider, attempt.attempted, usage, execution);
            let search = match attempt.result {
                Ok(search) => search,
                Err(_) => {
                    return Err(self
                        .finish_error(
                            StatusCode::BAD_GATEWAY,
                            "WebSearch provider failed",
                            "web_search_failed",
                            "web_search_error",
                            parsed.clone(),
                        )
                        .await);
                }
            };
            tracing::info!(
                request_id = %self.metadata.request_id,
                provider = search.provider.as_str(),
                search_request_id = %search.request_id,
                "managed WebSearch completed"
            );
            searches.push(search);
        }
        Ok(searches)
    }

    async fn claim_supply(&mut self, budget: Duration) -> Result<(), super::supply::SupplyError> {
        let unavailable = || {
            super::supply::SupplyError(
                StatusCode::SERVICE_UNAVAILABLE,
                "supply_dispatch_unavailable",
            )
        };
        let supply = self.runtime.supply.as_ref().ok_or_else(unavailable)?;
        tokio::time::timeout(
            budget,
            supply.claim(&self.snapshot, &self.metadata.request_id),
        )
        .await
        .map_err(|_| unavailable())?
    }

    async fn forward_supply(&mut self) -> Response<GatewayBody> {
        const MAX_ATTEMPTS: usize = 3;
        const ATTEMPT_BUDGET: Duration = Duration::from_secs(60);
        let model = self.requested_model.clone();
        let replay_allowed = super::supply::request_can_failover(self.replayable.body());
        for index in 0..MAX_ATTEMPTS {
            let Some(attempt) = self
                .supply_dispatch
                .as_mut()
                .and_then(|dispatch| dispatch.request.take())
            else {
                return self
                    .finish_attempt_error(
                        &model,
                        "supplier request was not prepared",
                        "invalid_supply_request",
                    )
                    .await;
            };
            let remaining = ATTEMPT_BUDGET.saturating_sub(self.started.elapsed());
            if let Err(error) = self.claim_supply(remaining).await {
                // No provider send has occurred. This is a definite failed
                // attempt even if the dispatch acknowledgement was lost.
                if self
                    .finalizer(&model, self.stream, error.0)
                    .finish(
                        "transport_error",
                        ParseResult::default(),
                        None,
                        DELIVERY_COMPLETED,
                    )
                    .await
                    .is_err()
                {
                    return usage_report_error_response(&self.path, &self.metadata.request_id);
                }
                return with_request_id(
                    protocol_error(
                        &self.path,
                        error.0,
                        error.message(),
                        error.1,
                        &self.metadata.request_id,
                    ),
                    &self.metadata.request_id,
                );
            }
            let attempt_started = Instant::now();
            let remaining = ATTEMPT_BUDGET.saturating_sub(self.started.elapsed());
            let sent = tokio::time::timeout(remaining, self.runtime.provider.send(attempt)).await;
            let (status, upstream_id, failure) = match &sent {
                Ok(Ok(response)) => (
                    Some(response.status()),
                    self.response_request_id(response.headers()),
                    "",
                ),
                Ok(Err(_)) => (None, String::new(), "transport_error"),
                Err(_) => (None, String::new(), "timeout"),
            };
            let duration = attempt_started.elapsed();
            self.record_provider_send(&model, index + 1, status, duration, &upstream_id, failure);
            let response = match sent {
                Ok(Ok(response)) => response,
                Ok(Err(_)) => {
                    return self
                        .finish_attempt_error(
                            &model,
                            "upstream request failed",
                            "upstream_request_failed",
                        )
                        .await;
                }
                Err(_) => {
                    return self
                        .finish_error(
                            StatusCode::GATEWAY_TIMEOUT,
                            "supplier request deadline exceeded",
                            "supply_deadline_exceeded",
                            "idle_timeout",
                            ParseResult::default(),
                        )
                        .await;
                }
            };
            let status = response.status();
            let converted_stream = self.stream
                && self
                    .supply_dispatch
                    .as_ref()
                    .is_some_and(|dispatch| dispatch.conversion.is_some());
            if replay_allowed
                && !converted_stream
                && index + 1 < MAX_ATTEMPTS
                && matches!(status.as_u16(), 429 | 503)
            {
                let (parts, body) = response.into_parts();
                let remaining = ATTEMPT_BUDGET.saturating_sub(self.started.elapsed());
                let inspected = tokio::time::timeout(
                    remaining,
                    inspect_supply_rejection(body, self.runtime.stream_idle_timeout),
                )
                .await;
                let (safe, replay) = match inspected {
                    Ok(Ok(result)) => result,
                    _ => {
                        return self
                            .finish_error(
                                StatusCode::BAD_GATEWAY,
                                "supplier error response was incomplete",
                                "supply_response_incomplete",
                                "transport_error",
                                ParseResult::default(),
                            )
                            .await;
                    }
                };
                if safe && let Some(supply) = self.runtime.supply.clone() {
                    let remaining = ATTEMPT_BUDGET.saturating_sub(self.started.elapsed());
                    let retried = tokio::time::timeout(
                        remaining,
                        supply.retry(
                            &mut self.snapshot,
                            &self.metadata.request_id,
                            &model,
                            self.supply_dispatch
                                .as_ref()
                                .expect("a supplier dispatch was prepared"),
                            status,
                        ),
                    )
                    .await;
                    if let Ok(Ok(dispatch)) = retried {
                        self.supply_dispatch = Some(dispatch);
                        drop(replay);
                        // The old provider no longer owns an in-flight attempt.
                        if let Some(guard) = self.admission_metrics.as_mut().and_then(Arc::get_mut)
                        {
                            self.runtime.observability.metrics.retarget_quota_admission(
                                guard,
                                &self.snapshot.config.user_id,
                                &self.snapshot.config.api_key_id,
                                &model,
                                &self.snapshot.config.supply_provider_id,
                            );
                        }
                        continue;
                    }
                }
                let mut headers = parts.headers;
                let upstream_id = self.response_request_id(&headers);
                self.prepare_response_headers(&mut headers, 0);
                return self
                    .deliver_plain(replay, headers, &model, status, upstream_id, false)
                    .await;
            }
            return match self.deliver_attempt(response, &model, 0, false).await {
                AttemptOutcome::Respond(response) => response,
                AttemptOutcome::Retry => {
                    unreachable!("supplier delivery cannot retry a committed response")
                }
            };
        }
        unreachable!("the last supplier attempt is always delivered")
    }

    async fn forward_decision(&mut self) -> Response<GatewayBody> {
        const DECISION_RESPONSE_BYTES: usize = 4 << 20;
        let Some(dispatch) = self.supply_dispatch.as_mut() else {
            unreachable!("decision execution has a supply dispatch");
        };
        let Some(attempt) = dispatch.request.take() else {
            unreachable!("decision dispatch request is consumed once");
        };
        let decision = dispatch
            .decision
            .as_ref()
            .expect("decision dispatch is present");
        let decision = decision.clone();
        let model = self.requested_model.clone();
        if let Err(error) = self.claim_supply(Duration::from_secs(60)).await {
            return self
                .decision_failure(
                    &model,
                    error.0,
                    error.message(),
                    error.1,
                    "transport_error",
                    DELIVERY_COMPLETED,
                    ParseResult::default(),
                    String::new(),
                )
                .await;
        }
        let attempt_started = Instant::now();
        let sent =
            tokio::time::timeout(Duration::from_secs(60), self.runtime.provider.send(attempt))
                .await;
        let (send_status, send_id, failure) = match &sent {
            Ok(Ok(response)) => (
                Some(response.status()),
                super::decision_adapter::wire::provider_request_id(
                    &decision.prepared,
                    response.headers(),
                    &self.metadata.request_id,
                )
                .unwrap_or_default()
                .to_owned(),
                "",
            ),
            Ok(Err(_)) => (None, String::new(), "transport_error"),
            Err(_) => (None, String::new(), "timeout"),
        };
        self.record_provider_send(
            &model,
            1,
            send_status,
            attempt_started.elapsed(),
            &send_id,
            failure,
        );
        let response = match sent {
            Ok(Ok(response)) => response,
            _ => {
                return self
                    .decision_failure(
                        &model,
                        StatusCode::BAD_GATEWAY,
                        "upstream request outcome is unconfirmed",
                        "upstream_request_failed",
                        "transport_error",
                        DELIVERY_UNKNOWN,
                        ParseResult::default(),
                        String::new(),
                    )
                    .await;
            }
        };
        let status = response.status();
        let (parts, body) = response.into_parts();
        let provider_id = super::decision_adapter::wire::provider_request_id(
            &decision.prepared,
            &parts.headers,
            &self.metadata.request_id,
        )
        .unwrap_or_default()
        .to_owned();
        let collected = match collect_body_with_idle_timeout(
            body,
            self.runtime.stream_idle_timeout,
            DECISION_RESPONSE_BYTES,
        )
        .await
        {
            Ok(collected) => collected,
            Err(error) => {
                let partial = match error {
                    CollectBodyError::Upstream(_, partial)
                    | CollectBodyError::IdleTimeout(partial)
                    | CollectBodyError::TooLarge(partial) => partial,
                };
                let (parsed, _, _) =
                    parse_decision_facts(decision.prepared.upstream_path, &partial.bytes);
                let first_token = partial
                    .first_chunk
                    .map(|first| latency_ms(self.started.monotonic, first));
                let mut finalizer = self
                    .finalizer(&model, false, StatusCode::BAD_GATEWAY)
                    .without_usage_reconciliation();
                finalizer.upstream_request_id = provider_id;
                if finalizer
                    .finish("upstream_error", parsed, first_token, DELIVERY_UNKNOWN)
                    .await
                    .is_err()
                {
                    return usage_report_error_response(&self.path, &self.metadata.request_id);
                }
                return with_request_id(
                    protocol_error(
                        &self.path,
                        StatusCode::BAD_GATEWAY,
                        "upstream decision response is incomplete",
                        "upstream_response_incomplete",
                        &self.metadata.request_id,
                    ),
                    &self.metadata.request_id,
                );
            }
        };
        let first_token = collected
            .first_chunk
            .map(|first| latency_ms(self.started.monotonic, first));
        let upstream_path = decision.prepared.upstream_path;
        let (mut parsed, raw, native_valid) = parse_decision_facts(upstream_path, &collected.bytes);
        let trusted_usage = native_valid
            && parsed
                .usage
                .get("input_tokens")
                .and_then(Value::as_i64)
                .is_some_and(|input| input <= decision.input_ceiling);
        let completed = if status.is_success() && trusted_usage && !provider_id.is_empty() {
            raw.as_ref().and_then(
                |value| match super::decision_adapter::wire::finish_for_dispatch(
                    &decision.prepared,
                    value,
                    &parts.headers,
                    &self.metadata.request_id,
                ) {
                    Ok(completed)
                        if completed.native_usage == parsed.usage
                            && completed.upstream_request_id == provider_id =>
                    {
                        Some(completed)
                    }
                    Ok(_) => None,
                    Err(failure) => {
                        tracing::warn!(request_id = %self.metadata.request_id,
                            reason = failure.reason.0, "decision response cannot be delivered");
                        if let Some(usage) = failure
                            .native_usage
                            .and_then(|usage| usage.as_object().cloned())
                        {
                            parsed.usage = usage;
                        }
                        if let Some(model) = failure.response_model {
                            parsed.response_model = model;
                        }
                        if failure.upstream_request_id.as_deref() != Some(provider_id.as_str()) {
                            tracing::warn!(request_id = %self.metadata.request_id,
                                "decision provider request ID changed during response validation");
                        }
                        None
                    }
                },
            )
        } else {
            None
        };
        let trusted_identity = !provider_id.is_empty();
        let delivery_status = if !trusted_identity || !trusted_usage {
            DELIVERY_UNKNOWN
        } else if status.is_success() && completed.is_none() {
            DELIVERY_INTERRUPTED
        } else {
            DELIVERY_COMPLETED
        };
        let outcome = super::delivery::status_label(status);
        let mut body = completed.and_then(|completed| {
            parsed.response_model = completed.response_model;
            let mut value = completed.body;
            if upstream_path != self.path {
                value["model"] = Value::String(self.requested_model.clone());
            }
            serde_json::to_vec(&value)
                .ok()
                .filter(|body| body.len() <= DECISION_RESPONSE_BYTES)
        });
        let delivery_status =
            if body.is_none() && delivery_status == DELIVERY_COMPLETED && status.is_success() {
                DELIVERY_INTERRUPTED
            } else {
                delivery_status
            };
        let mut finalizer = self.finalizer(&model, false, status);
        if !trusted_usage {
            finalizer = finalizer.without_usage_reconciliation();
        }
        finalizer.upstream_request_id = provider_id;
        if finalizer
            .finish(&outcome, parsed, first_token, delivery_status)
            .await
            .is_err()
        {
            return usage_report_error_response(&self.path, &self.metadata.request_id);
        }
        if let Some(bytes) = body.take() {
            let mut headers = hyper::HeaderMap::new();
            headers.insert(CONTENT_TYPE, HeaderValue::from_static("application/json"));
            self.prepare_response_headers(&mut headers, 0);
            let body = Full::new(Bytes::from(bytes))
                .map_err(|never: std::convert::Infallible| match never {})
                .boxed_unsync();
            return self.response(body, headers, status);
        }
        let (response_status, message, code) = if !status.is_success() {
            (
                status,
                "upstream provider rejected the decision",
                "upstream_request_failed",
            )
        } else if !trusted_identity {
            (
                StatusCode::BAD_GATEWAY,
                "upstream request identity could not be confirmed",
                "upstream_request_identity_unavailable",
            )
        } else if !trusted_usage {
            (
                StatusCode::BAD_GATEWAY,
                "upstream decision usage could not be verified",
                "upstream_usage_unavailable",
            )
        } else {
            (
                StatusCode::BAD_GATEWAY,
                "upstream decision cannot be represented",
                "protocol_conversion_failed",
            )
        };
        with_request_id(
            protocol_error(
                &self.path,
                response_status,
                message,
                code,
                &self.metadata.request_id,
            ),
            &self.metadata.request_id,
        )
    }

    #[allow(
        clippy::too_many_arguments,
        reason = "decision outcome and reporting state are distinct"
    )]
    async fn decision_failure(
        &mut self,
        model: &str,
        status: StatusCode,
        message: &'static str,
        code: &'static str,
        outcome: &'static str,
        delivery_status: &'static str,
        parsed: ParseResult,
        upstream_id: String,
    ) -> Response<GatewayBody> {
        let mut finalizer = self.finalizer(model, false, status);
        finalizer.upstream_request_id = upstream_id;
        if finalizer
            .finish(outcome, parsed, None, delivery_status)
            .await
            .is_err()
        {
            return usage_report_error_response(&self.path, &self.metadata.request_id);
        }
        with_request_id(
            protocol_error(&self.path, status, message, code, &self.metadata.request_id),
            &self.metadata.request_id,
        )
    }

    async fn forward_with_fallbacks(&mut self) -> Response<GatewayBody> {
        let models = std::iter::once(self.requested_model.clone())
            .chain(
                (!self.managed_search)
                    .then_some(self.fallbacks.clone())
                    .into_iter()
                    .flatten(),
            )
            .collect::<Vec<_>>();
        for (index, model) in models.iter().enumerate() {
            let attempt_started = Instant::now();
            let attempt = match self.replayable.attempt(
                self.provider_target(),
                if !self.snapshot.config.supply_upstream_model.is_empty() {
                    Some(self.snapshot.config.supply_upstream_model.as_str())
                } else {
                    (index > 0).then_some(model.as_str())
                },
            ) {
                Ok(attempt) => attempt,
                Err(_) => {
                    return self
                        .finish_attempt_error(
                            model,
                            "invalid upstream request",
                            "invalid_upstream_request",
                        )
                        .await;
                }
            };
            let sent = self.runtime.provider.send(attempt).await;
            let (send_status, send_id, failure) = match &sent {
                Ok(response) => (
                    Some(response.status()),
                    self.response_request_id(response.headers()),
                    "",
                ),
                Err(_) => (None, String::new(), "transport_error"),
            };
            self.record_provider_send(
                model,
                index + 1,
                send_status,
                attempt_started.elapsed(),
                &send_id,
                failure,
            );
            let response = match sent {
                Ok(response) => response,
                Err(_) => {
                    return self
                        .finish_attempt_error(
                            model,
                            "upstream request failed",
                            "upstream_request_failed",
                        )
                        .await;
                }
            };
            let status = response.status();
            let can_retry = index + 1 < models.len();
            if !self.stream
                && can_retry
                && classify_fallback(AttemptSignal::HttpStatus(status))
                    == FallbackDecision::RetryNextModel
            {
                drop(response);
                continue;
            }
            match self
                .deliver_attempt(response, model, index, can_retry)
                .await
            {
                AttemptOutcome::Retry => continue,
                AttemptOutcome::Respond(response) => return response,
            }
        }

        let permit = self.permit_guard.transfer();
        self.runtime.quota.rollback(&permit);
        self.runtime.quota.release(&permit);
        reported_error_response(
            &self.snapshot,
            &self.metadata,
            &self.path,
            self.started,
            StatusCode::BAD_GATEWAY,
            "model fallback exhausted",
            "model_fallback_exhausted",
            &self.runtime.reporter,
            &self.runtime.quota,
            &self.runtime.observability,
        )
        .await
    }

    async fn finish_attempt_error(
        &mut self,
        model: &str,
        message: &'static str,
        code: &'static str,
    ) -> Response<GatewayBody> {
        if self
            .finalizer(model, self.stream, StatusCode::BAD_GATEWAY)
            .finish(
                "transport_error",
                ParseResult::default(),
                None,
                DELIVERY_UNKNOWN,
            )
            .await
            .is_err()
        {
            return usage_report_error_response(&self.path, &self.metadata.request_id);
        }
        with_request_id(
            protocol_error(
                &self.path,
                StatusCode::BAD_GATEWAY,
                message,
                code,
                &self.metadata.request_id,
            ),
            &self.metadata.request_id,
        )
    }

    async fn deliver_attempt(
        &mut self,
        response: Response<Incoming>,
        model: &str,
        index: usize,
        can_retry: bool,
    ) -> AttemptOutcome {
        let status = response.status();
        let (parts, body) = response.into_parts();
        let upstream_id = self.response_request_id(&parts.headers);
        let cache_hit = parts
            .headers
            .get("x-cache")
            .and_then(|value| value.to_str().ok())
            .is_some_and(|value| value.trim().eq_ignore_ascii_case("hit"));
        let mut headers = parts.headers;
        self.prepare_response_headers(&mut headers, index);

        if !self.stream {
            return AttemptOutcome::Respond(
                self.deliver_plain(body, headers, model, status, upstream_id, cache_hit)
                    .await,
            );
        }
        if !status.is_success() {
            return AttemptOutcome::Respond(
                self.deliver_plain(body, headers, model, status, upstream_id, cache_hit)
                    .await,
            );
        }

        if let Some(conversion) = self
            .supply_dispatch
            .as_ref()
            .and_then(|dispatch| dispatch.conversion.clone())
        {
            let mut adapter = match super::protocol_adapter::StreamAdapter::new(
                conversion.kind,
                conversion.context,
            ) {
                Ok(adapter) => adapter,
                Err(_) => {
                    return AttemptOutcome::Respond(
                        self.finish_stream_error(
                            model,
                            status,
                            StatusCode::BAD_GATEWAY,
                            "stream conversion unavailable",
                            "protocol_conversion_failed",
                            "upstream_error",
                            &upstream_id,
                        )
                        .await,
                    );
                }
            };
            adapter.set_public_model(&self.requested_model);
            let mut finalizer = self
                .finalizer(model, true, status)
                .with_usage_path(conversion.kind.upstream_path());
            finalizer.upstream_request_id = upstream_id;
            let body = ConvertedStreamOwner::new(ConvertedStreamBody::new(
                body,
                adapter,
                finalizer,
                self.runtime.stream_idle_timeout,
            ))
            .boxed_unsync();
            let mut safe_headers = hyper::HeaderMap::new();
            safe_headers.insert(CONTENT_TYPE, HeaderValue::from_static("text/event-stream"));
            self.prepare_response_headers(&mut safe_headers, index);
            return AttemptOutcome::Respond(self.response(body, safe_headers, status));
        }

        let inspected = inspect_first_sse_data(body, self.runtime.stream_idle_timeout).await;
        let (fallback_decision, replay) = match inspected {
            Ok(result) => result,
            Err(SsePrereadError::Upstream(_)) => {
                return AttemptOutcome::Respond(
                    self.finish_stream_error(
                        model,
                        status,
                        StatusCode::BAD_GATEWAY,
                        "upstream stream failed",
                        "upstream_stream_failed",
                        "transport_error",
                        &upstream_id,
                    )
                    .await,
                );
            }
            Err(SsePrereadError::IdleTimeout) => {
                return AttemptOutcome::Respond(
                    self.finish_stream_error(
                        model,
                        status,
                        StatusCode::GATEWAY_TIMEOUT,
                        "upstream stream idle timeout",
                        "stream_idle_timeout",
                        "idle_timeout",
                        &upstream_id,
                    )
                    .await,
                );
            }
        };
        if can_retry && fallback_decision == FallbackDecision::RetryNextModel {
            drop(replay);
            return AttemptOutcome::Retry;
        }
        let mut finalizer = self.finalizer(model, true, status);
        finalizer.upstream_request_id = upstream_id;
        finalizer.cache_hit = cache_hit;
        let body = ObservedBody::stream(replay, finalizer, self.runtime.stream_idle_timeout)
            .boxed_unsync();
        AttemptOutcome::Respond(self.response(body, headers, status))
    }

    async fn deliver_plain<B>(
        &mut self,
        body: B,
        headers: hyper::HeaderMap,
        model: &str,
        status: StatusCode,
        upstream_id: String,
        cache_hit: bool,
    ) -> Response<GatewayBody>
    where
        B: hyper::body::Body<Data = Bytes, Error = hyper::Error> + Send + 'static,
    {
        let collected = collect_body_with_idle_timeout(
            Box::pin(body),
            self.runtime.stream_idle_timeout,
            MAX_BUFFERED_RESPONSE_BYTES,
        )
        .await;
        let collected = match collected {
            Ok(collected) => collected,
            Err(error) => {
                let (response_status, message, code, outcome, partial) = match error {
                    CollectBodyError::TooLarge(partial) => (
                        StatusCode::BAD_GATEWAY,
                        "upstream response is too large",
                        "upstream_response_too_large",
                        "upstream_error",
                        partial,
                    ),
                    CollectBodyError::IdleTimeout(partial) => (
                        StatusCode::GATEWAY_TIMEOUT,
                        "upstream response idle timeout",
                        "stream_idle_timeout",
                        "idle_timeout",
                        partial,
                    ),
                    CollectBodyError::Upstream(_, partial) => (
                        StatusCode::BAD_GATEWAY,
                        "read upstream response failed",
                        "upstream_request_failed",
                        "transport_error",
                        partial,
                    ),
                };
                let mut finalizer = self.finalizer(model, self.stream, status);
                finalizer.upstream_request_id = upstream_id;
                let conversion = self
                    .supply_dispatch
                    .as_ref()
                    .and_then(|dispatch| dispatch.conversion.as_ref());
                let uncertain =
                    conversion.is_some() || !self.snapshot.config.supply_reservation_id.is_empty();
                if uncertain {
                    finalizer = finalizer.without_usage_reconciliation();
                }
                let parsed = if let Some(conversion) = conversion {
                    super::protocol_adapter::parse_native_usage(conversion.kind, &partial.bytes)
                        .unwrap_or_else(|| {
                            unverified_conversion_facts(conversion.kind, &partial.bytes).0
                        })
                } else if let Some(protocol) =
                    (!self.snapshot.config.supply_reservation_id.is_empty())
                        .then(|| native_text_protocol(&self.path))
                        .flatten()
                {
                    parse_native_text_body(protocol, &partial.bytes)
                } else {
                    parse_body(crate::usage::detect_family(&self.path), &partial.bytes)
                };
                let first_token = partial
                    .first_chunk
                    .map(|first| latency_ms(self.started.monotonic, first));
                let delivery = if uncertain {
                    DELIVERY_UNKNOWN
                } else {
                    DELIVERY_INTERRUPTED
                };
                if finalizer
                    .finish(outcome, parsed, first_token, delivery)
                    .await
                    .is_err()
                {
                    return usage_report_error_response(&self.path, &self.metadata.request_id);
                }
                return with_request_id(
                    protocol_error(
                        &self.path,
                        response_status,
                        message,
                        code,
                        &self.metadata.request_id,
                    ),
                    &self.metadata.request_id,
                );
            }
        };
        let first_token = collected
            .first_chunk
            .map(|first| latency_ms(self.started.monotonic, first));
        self.deliver_buffered(
            collected.bytes,
            headers,
            model,
            status,
            upstream_id,
            cache_hit,
            first_token,
        )
        .await
    }

    #[allow(
        clippy::too_many_arguments,
        reason = "provider response metadata and billing context remain explicit"
    )]
    async fn deliver_buffered(
        &mut self,
        bytes: Bytes,
        headers: hyper::HeaderMap,
        model: &str,
        status: StatusCode,
        upstream_id: String,
        cache_hit: bool,
        first_token: Option<i64>,
    ) -> Response<GatewayBody> {
        if let Some(conversion) = self
            .supply_dispatch
            .as_ref()
            .and_then(|dispatch| dispatch.conversion.clone())
        {
            return self
                .deliver_converted_buffered(
                    bytes,
                    headers,
                    model,
                    status,
                    upstream_id,
                    first_token,
                    conversion,
                )
                .await;
        }
        let mut finalizer = self.finalizer(model, self.stream, status);
        finalizer.upstream_request_id = upstream_id;
        finalizer.cache_hit = cache_hit;
        let native_protocol = (!self.snapshot.config.supply_reservation_id.is_empty())
            .then(|| native_text_protocol(&self.path))
            .flatten();
        let parsed = native_protocol.map_or_else(
            || parse_body(crate::usage::detect_family(&self.path), &bytes),
            |protocol| parse_native_text_body(protocol, &bytes),
        );
        let incomplete_usage = native_protocol
            .is_some_and(|protocol| !native_text_usage_complete(protocol, &parsed.usage));
        let uncertain_failure_usage = native_protocol.is_some()
            && !status.is_success()
            && !parsed.usage.is_empty()
            && (incomplete_usage || finalizer.upstream_request_id.is_empty());
        let delivery = if (status.is_success() && incomplete_usage) || uncertain_failure_usage {
            finalizer = finalizer.without_usage_reconciliation();
            DELIVERY_UNKNOWN
        } else {
            DELIVERY_COMPLETED
        };
        if finalizer
            .finish(
                &super::delivery::status_label(status),
                parsed,
                first_token,
                delivery,
            )
            .await
            .is_err()
        {
            return usage_report_error_response(&self.path, &self.metadata.request_id);
        }
        let body = Full::new(bytes)
            .map_err(|never: std::convert::Infallible| match never {})
            .boxed_unsync();
        self.response(body, headers, status)
    }

    #[allow(
        clippy::too_many_arguments,
        reason = "upstream response and client delivery outcomes are distinct"
    )]
    async fn deliver_converted_buffered(
        &mut self,
        bytes: Bytes,
        headers: hyper::HeaderMap,
        model: &str,
        upstream_status: StatusCode,
        upstream_id: String,
        first_token: Option<i64>,
        conversion: super::supply::ResponseConversion,
    ) -> Response<GatewayBody> {
        const MAX_CONVERTED_RESPONSE_BYTES: usize = 4 << 20;
        // Observe only the validated top-level native object before any output
        // rewrite. A valid usage fact survives an unrepresentable client body.
        let native = super::protocol_adapter::parse_native_usage(conversion.kind, &bytes);
        let reliable_usage = native.is_some();
        let (parsed, usage_present) = match native {
            Some(parsed) => (parsed, true),
            None => unverified_conversion_facts(conversion.kind, &bytes),
        };
        // A provider HTTP error can still contain billable native usage. Its
        // request identity is required just as it is for a successful result;
        // otherwise retain the facts for reconciliation without settling them.
        let billable_fields: &[&str] = match parsed.family {
            Family::Anthropic => &[
                "input_tokens",
                "output_tokens",
                "cache_read_input_tokens",
                "cache_creation_input_tokens",
            ],
            Family::OpenAi
                if conversion.kind == super::protocol_adapter::AdapterKind::MessagesToResponses =>
            {
                &["input_tokens", "output_tokens"]
            }
            Family::OpenAi => &["prompt_tokens", "completion_tokens"],
            _ => &[],
        };
        let billable_usage = billable_fields.iter().any(|field| {
            parsed
                .usage
                .get(*field)
                .and_then(Value::as_i64)
                .is_some_and(|count| count > 0)
        });
        let missing_request_id =
            (upstream_status.is_success() || billable_usage) && upstream_id.is_empty();
        let supported_encoding = headers
            .get("content-encoding")
            .is_none_or(|value| value.as_bytes().eq_ignore_ascii_case(b"identity"));
        let converted = if upstream_status.is_success()
            && reliable_usage
            && !missing_request_id
            && supported_encoding
        {
            super::protocol_adapter::convert_response(
                conversion.kind,
                &bytes,
                conversion.context.as_ref(),
            )
            .ok()
            .filter(|converted| converted.native_usage == parsed.usage)
            .and_then(|converted| {
                let mut body: Value = serde_json::from_slice(&converted.body).ok()?;
                body["model"] = Value::String(self.requested_model.clone());
                serde_json::to_vec(&body)
                    .ok()
                    .filter(|body| body.len() <= MAX_CONVERTED_RESPONSE_BYTES)
                    .map(Bytes::from)
            })
        } else {
            None
        };
        let definite_rejection = !upstream_status.is_success() && explicit_supply_rejection(&bytes);
        let known_outcome =
            !missing_request_id && (reliable_usage || (definite_rejection && !usage_present));
        let delivery_status = if !known_outcome {
            DELIVERY_UNKNOWN
        } else if upstream_status.is_success() && converted.is_none() {
            DELIVERY_INTERRUPTED
        } else {
            DELIVERY_COMPLETED
        };
        let outcome = if missing_request_id || (upstream_status.is_success() && !reliable_usage) {
            "upstream_error".to_owned()
        } else {
            super::delivery::status_label(upstream_status)
        };
        let mut finalizer = self.finalizer(model, self.stream, upstream_status);
        finalizer.upstream_request_id = upstream_id;
        if !known_outcome || !reliable_usage {
            finalizer = finalizer.without_usage_reconciliation();
        }
        if finalizer
            .finish(&outcome, parsed, first_token, delivery_status)
            .await
            .is_err()
        {
            return usage_report_error_response(&self.path, &self.metadata.request_id);
        }
        if let Some(converted) = converted {
            // The original headers may contain credentials, provider URLs,
            // cookies, content hashes, or framing for the unconverted body.
            let mut safe_headers = hyper::HeaderMap::new();
            safe_headers.insert(CONTENT_TYPE, HeaderValue::from_static("application/json"));
            self.prepare_response_headers(&mut safe_headers, 0);
            let body = Full::new(converted)
                .map_err(|never: std::convert::Infallible| match never {})
                .boxed_unsync();
            return self.response(body, safe_headers, upstream_status);
        }
        let (status, message, code) = if !upstream_status.is_success() {
            (
                if upstream_status.is_client_error() || upstream_status.is_server_error() {
                    upstream_status
                } else {
                    StatusCode::BAD_GATEWAY
                },
                "upstream provider rejected the request",
                "upstream_request_failed",
            )
        } else if missing_request_id {
            (
                StatusCode::BAD_GATEWAY,
                "upstream request identity could not be confirmed",
                "upstream_request_identity_unavailable",
            )
        } else if !reliable_usage {
            (
                StatusCode::BAD_GATEWAY,
                "upstream usage could not be verified",
                "upstream_usage_unavailable",
            )
        } else {
            (
                StatusCode::BAD_GATEWAY,
                "upstream response cannot be represented in the requested protocol",
                "protocol_conversion_failed",
            )
        };
        with_request_id(
            protocol_error(&self.path, status, message, code, &self.metadata.request_id),
            &self.metadata.request_id,
        )
    }

    fn upstream_path(&self) -> &str {
        self.supply_dispatch
            .as_ref()
            .and_then(|dispatch| {
                dispatch
                    .decision
                    .as_ref()
                    .map(|decision| decision.prepared.upstream_path)
                    .or_else(|| {
                        dispatch
                            .conversion
                            .as_ref()
                            .map(|conversion| conversion.kind.upstream_path())
                    })
            })
            .unwrap_or(self.path.as_str())
    }

    #[allow(
        clippy::too_many_arguments,
        reason = "the provider send fact is recorded once with explicit attribution"
    )]
    fn record_provider_send(
        &self,
        model: &str,
        attempt: usize,
        status: Option<StatusCode>,
        duration: Duration,
        upstream_id: &str,
        failure: &'static str,
    ) {
        let entry_protocol = request_protocol(&self.path);
        let upstream_path = self.upstream_path();
        let upstream_protocol = request_protocol(upstream_path);
        let execution_mode = if !self.snapshot.config.supply_enabled {
            "direct"
        } else if entry_protocol == upstream_protocol {
            "native"
        } else {
            "converted"
        };
        self.runtime
            .observability
            .metrics
            .observe_provider_send_attempt(
                entry_protocol,
                upstream_protocol,
                execution_mode,
                status.map_or(0, |status| status.as_u16()),
                failure,
            );
        if self.snapshot.config.supply_enabled {
            self.runtime.observability.metrics.observe_supply_attempt(
                &self.snapshot.config.user_id,
                &self.snapshot.config.api_key_id,
                model,
                &self.snapshot.config.supply_provider_id,
                &self.snapshot.config.supply_offer_id,
                status.map_or(0, |status| status.as_u16()),
                duration,
            );
        }
        let error_kind = if !failure.is_empty() {
            failure
        } else if status.is_some_and(|status| !status.is_success()) {
            "upstream_http_error"
        } else {
            ""
        };
        log_upstream_attempt(
            &self.snapshot,
            &self.metadata,
            upstream_path,
            model,
            attempt,
            status,
            duration,
            upstream_id,
            error_kind,
        );
    }

    fn response_request_id(&self, headers: &hyper::HeaderMap) -> String {
        upstream_request_id(headers, &self.metadata.request_id)
    }

    #[allow(clippy::too_many_arguments)]
    async fn finish_stream_error(
        &mut self,
        model: &str,
        upstream_status: StatusCode,
        response_status: StatusCode,
        message: &'static str,
        code: &'static str,
        outcome: &'static str,
        upstream_id: &str,
    ) -> Response<GatewayBody> {
        let mut finalizer = self.finalizer(model, true, upstream_status);
        finalizer.upstream_request_id = upstream_id.to_owned();
        if finalizer
            .finish(outcome, ParseResult::default(), None, DELIVERY_UNKNOWN)
            .await
            .is_err()
        {
            return usage_report_error_response(&self.path, &self.metadata.request_id);
        }
        with_request_id(
            protocol_error(
                &self.path,
                response_status,
                message,
                code,
                &self.metadata.request_id,
            ),
            &self.metadata.request_id,
        )
    }

    fn prepare_response_headers(&self, headers: &mut hyper::HeaderMap, index: usize) {
        strip_internal_headers(headers);
        headers.insert(
            "x-request-id",
            HeaderValue::from_str(&self.metadata.request_id)
                .unwrap_or_else(|_| HeaderValue::from_static("invalid-request-id")),
        );
        if index > 0 {
            headers.insert("x-model-fallback", HeaderValue::from_static("true"));
            if let Ok(value) = HeaderValue::from_str(&self.requested_model) {
                headers.insert("x-model-fallback-from", value);
            }
        }
    }

    fn response(
        &self,
        body: GatewayBody,
        headers: hyper::HeaderMap,
        status: StatusCode,
    ) -> Response<GatewayBody> {
        let mut response = Response::new(body);
        *response.status_mut() = status;
        *response.headers_mut() = headers;
        if status.is_success()
            && !self.metadata.lyra_execution_id.is_empty()
            && let Ok(provider) = HeaderValue::from_str(&self.snapshot.config.supply_provider_id)
            && !provider.is_empty()
        {
            response
                .headers_mut()
                .insert("x-gateway-provider", provider);
        }
        response
    }

    fn provider_target(&self) -> ProviderTarget<'_> {
        ProviderTarget {
            base_url: &self.snapshot.config.upstream_base_url,
            credential: self.snapshot.config.upstream_api_key.as_str(),
            user_id: &self.snapshot.config.user_id,
            protocol: self.protocol,
            request_id: Some(&self.metadata.request_id),
        }
    }
}

fn latency_ms(started: Instant, first_chunk: Instant) -> i64 {
    i64::try_from(first_chunk.duration_since(started).as_millis()).unwrap_or(i64::MAX)
}

struct PlanningResponse {
    status: StatusCode,
    headers: hyper::HeaderMap,
    upstream_request_id: String,
    collected: Bytes,
    response: Value,
    parsed: ParseResult,
    calls: Option<Vec<managed_web_search::ToolCall>>,
    first_token: Option<i64>,
}

enum PlanningOutcome {
    Continue(PlanningResponse),
    Respond(Response<GatewayBody>),
}

enum AttemptOutcome {
    Retry,
    Respond(Response<GatewayBody>),
}

enum CollectBodyError<E> {
    Upstream(E, CollectedBody),
    IdleTimeout(CollectedBody),
    TooLarge(CollectedBody),
}

struct CollectedBody {
    bytes: Bytes,
    first_chunk: Option<Instant>,
}

fn parse_decision_facts(path: &str, bytes: &[u8]) -> (ParseResult, Option<Value>, bool) {
    let native = crate::usage::parse_decision_body(path, bytes);
    let raw: Option<Value> = serde_json::from_slice(bytes).ok();
    let native_valid = native.is_some();
    let parsed = native.unwrap_or_else(|| ParseResult {
        family: crate::usage::detect_family(path),
        usage: raw
            .as_ref()
            .and_then(|value| value.get("usage"))
            .and_then(Value::as_object)
            .cloned()
            .unwrap_or_default(),
        response_model: raw
            .as_ref()
            .and_then(|value| value.get("model"))
            .and_then(Value::as_str)
            .unwrap_or_default()
            .to_owned(),
    });
    (parsed, raw, native_valid)
}

async fn collect_body_with_idle_timeout<B>(
    mut body: B,
    idle_timeout: Duration,
    max_bytes: usize,
) -> Result<CollectedBody, CollectBodyError<B::Error>>
where
    B: Body<Data = Bytes> + Unpin,
{
    let mut collected = Vec::new();
    let mut first_chunk = None;
    let idle = sleep(idle_timeout);
    tokio::pin!(idle);
    loop {
        tokio::select! {
            biased;
            frame = body.frame() => {
                let Some(frame) = frame else {
                    return Ok(CollectedBody { bytes: Bytes::from(collected), first_chunk });
                };
                let frame = match frame {
                    Ok(frame) => frame,
                    Err(error) => return Err(CollectBodyError::Upstream(error, CollectedBody { bytes: Bytes::from(collected), first_chunk })),
                };
                if let Ok(data) = frame.into_data()
                    && !data.is_empty()
                {
                    if collected.len().saturating_add(data.len()) > max_bytes {
                        return Err(CollectBodyError::TooLarge(CollectedBody { bytes: Bytes::from(collected), first_chunk }));
                    }
                    first_chunk.get_or_insert_with(Instant::now);
                    collected.extend_from_slice(&data);
                    idle.as_mut().reset(TokioInstant::now() + idle_timeout);
                }
            }
            () = &mut idle => return Err(CollectBodyError::IdleTimeout(CollectedBody { bytes: Bytes::from(collected), first_chunk })),
        }
    }
}

#[allow(clippy::too_many_arguments)]
fn log_upstream_attempt(
    snapshot: &ApiKeySnapshot,
    metadata: &RequestMetadata,
    path: &str,
    model: &str,
    attempt: usize,
    status: Option<StatusCode>,
    duration: Duration,
    upstream_request_id: &str,
    error_kind: &str,
) {
    let status_code = status.map_or(0, |status| status.as_u16());
    let provider = match crate::usage::detect_family(path) {
        Family::OpenAi => "openai",
        Family::Anthropic => "anthropic",
        Family::Gemini => "gemini",
        Family::TypeSafe => "typesafe",
        Family::Unknown => "unknown",
    };
    let trace_id = metadata.trace_id.as_deref().unwrap_or_default();
    if error_kind.is_empty() {
        tracing::info!(
            target: "gateway.proxy.gateway_logs",
            request_id = %metadata.request_id,
            supply_provider_id = %snapshot.config.supply_provider_id,
            supply_offer_id = %snapshot.config.supply_offer_id,
            upstream_model = %snapshot.config.supply_upstream_model,
            user_id = %snapshot.config.user_id,
            provider,
            protocol = request_protocol(path),
            request_path = path,
            model,
            attempt,
            status_code,
            duration_ms = duration.as_millis() as u64,
            user_id = %snapshot.config.user_id,
            api_key_id = %snapshot.config.api_key_id,
            trace_id,
            upstream_request_id,
            "upstream attempt completed"
        );
    } else {
        tracing::warn!(
            target: "gateway.proxy.gateway_logs",
            request_id = %metadata.request_id,
            supply_provider_id = %snapshot.config.supply_provider_id,
            supply_offer_id = %snapshot.config.supply_offer_id,
            upstream_model = %snapshot.config.supply_upstream_model,
            user_id = %snapshot.config.user_id,
            provider,
            protocol = request_protocol(path),
            request_path = path,
            model,
            attempt,
            status_code,
            duration_ms = duration.as_millis() as u64,
            user_id = %snapshot.config.user_id,
            api_key_id = %snapshot.config.api_key_id,
            trace_id,
            upstream_request_id,
            error_kind,
            "upstream attempt completed"
        );
    }
}

fn log_planning_shape(request_id: &str, response: &Value) {
    let finish_reason = response
        .pointer("/choices/0/finish_reason")
        .and_then(|value| value.as_str())
        .unwrap_or("");
    let calls = response
        .pointer("/choices/0/message/tool_calls")
        .and_then(|value| value.as_array());
    let call = calls.and_then(|calls| calls.first());
    let arguments_type = match call.and_then(|call| call.pointer("/function/arguments")) {
        Some(Value::String(_)) => "string",
        Some(Value::Object(_)) => "object",
        Some(_) => "other",
        None => "missing",
    };
    tracing::info!(
        request_id,
        finish_reason,
        tool_calls_present = calls.is_some(),
        tool_calls_len = calls.map_or(0, Vec::len),
        tool_type = call
            .and_then(|call| call.get("type"))
            .and_then(|value| value.as_str())
            .unwrap_or(""),
        tool_name = call
            .and_then(|call| call.pointer("/function/name"))
            .and_then(|value| value.as_str())
            .unwrap_or(""),
        tool_id_present = call
            .and_then(|call| call.get("id"))
            .and_then(|value| value.as_str())
            .is_some(),
        arguments_type,
        "managed WebSearch planning response shape"
    );
}

#[cfg(test)]
mod tests {
    use std::{
        convert::Infallible,
        io,
        pin::Pin,
        task::{Context, Poll},
    };

    use hyper::body::Frame;
    use tokio::{sync::mpsc, time};

    use super::*;

    struct ChannelBody(mpsc::UnboundedReceiver<Bytes>);

    struct FailAfterDataBody {
        data: Option<Bytes>,
    }

    impl Body for FailAfterDataBody {
        type Data = Bytes;
        type Error = io::Error;

        fn poll_frame(
            mut self: Pin<&mut Self>,
            _context: &mut Context<'_>,
        ) -> Poll<Option<Result<Frame<Self::Data>, Self::Error>>> {
            if let Some(data) = self.data.take() {
                Poll::Ready(Some(Ok(Frame::data(data))))
            } else {
                Poll::Ready(Some(Err(io::Error::other(
                    "injected response read failure",
                ))))
            }
        }
    }

    impl Body for ChannelBody {
        type Data = Bytes;
        type Error = Infallible;

        fn poll_frame(
            mut self: Pin<&mut Self>,
            context: &mut Context<'_>,
        ) -> Poll<Option<Result<Frame<Self::Data>, Self::Error>>> {
            self.0
                .poll_recv(context)
                .map(|data| data.map(Frame::data).map(Ok))
        }
    }

    #[tokio::test(start_paused = true)]
    async fn body_collector_uses_idle_window_instead_of_total_deadline() {
        let (sender, receiver) = mpsc::unbounded_channel();
        let collected = tokio::spawn(collect_body_with_idle_timeout(
            ChannelBody(receiver),
            Duration::from_secs(10),
            16,
        ));
        tokio::task::yield_now().await;

        time::advance(Duration::from_secs(9)).await;
        sender.send(Bytes::from_static(b"first")).unwrap();
        tokio::task::yield_now().await;
        time::advance(Duration::from_secs(9)).await;
        sender.send(Bytes::from_static(b"second")).unwrap();
        drop(sender);

        let body = collected.await.unwrap().unwrap_or_else(|_| unreachable!());
        assert_eq!(body.bytes, Bytes::from_static(b"firstsecond"));
    }

    #[tokio::test(start_paused = true)]
    async fn body_collector_fails_after_one_complete_idle_window() {
        let (sender, receiver) = mpsc::unbounded_channel();
        let collected = tokio::spawn(collect_body_with_idle_timeout(
            ChannelBody(receiver),
            Duration::from_secs(10),
            128,
        ));
        tokio::task::yield_now().await;

        sender
            .send(Bytes::from_static(
                br#"{"usage":{"prompt_tokens":3,"completion_tokens":2}}"#,
            ))
            .unwrap();
        tokio::task::yield_now().await;

        time::advance(Duration::from_secs(10)).await;
        let result = collected.await.unwrap();
        let Err(CollectBodyError::IdleTimeout(partial)) = result else {
            panic!("expected idle timeout");
        };
        assert!(partial.first_chunk.is_some());
        assert_eq!(
            parse_body(Family::OpenAi, &partial.bytes).usage["prompt_tokens"],
            3
        );
    }

    #[tokio::test]
    async fn body_collector_preserves_complete_usage_before_transport_error() {
        let body = FailAfterDataBody {
            data: Some(Bytes::from_static(
                br#"{"usage":{"prompt_tokens":5,"completion_tokens":1}}"#,
            )),
        };
        let result = collect_body_with_idle_timeout(body, Duration::from_secs(1), 1024).await;
        let Err(CollectBodyError::Upstream(_, partial)) = result else {
            panic!("expected read failure");
        };
        assert!(partial.first_chunk.is_some());
        assert_eq!(
            parse_body(Family::OpenAi, &partial.bytes).usage["prompt_tokens"],
            5
        );
    }

    #[tokio::test]
    async fn body_collector_enforces_bound_without_large_allocation() {
        struct Case {
            name: &'static str,
            frames: &'static [&'static [u8]],
            limit: usize,
            expected: Option<&'static [u8]>,
        }
        for case in [
            Case {
                name: "empty_zero_capacity",
                frames: &[],
                limit: 0,
                expected: Some(b""),
            },
            Case {
                name: "one_below",
                frames: &[b"123"],
                limit: 4,
                expected: Some(b"123"),
            },
            Case {
                name: "exact_single_frame",
                frames: &[b"1234"],
                limit: 4,
                expected: Some(b"1234"),
            },
            Case {
                name: "exact_multiple_frames",
                frames: &[b"12", b"34"],
                limit: 4,
                expected: Some(b"1234"),
            },
            Case {
                name: "empty_frames_cost_no_capacity",
                frames: &[b"", b"1234", b""],
                limit: 4,
                expected: Some(b"1234"),
            },
            Case {
                name: "one_over_single_frame",
                frames: &[b"12345"],
                limit: 4,
                expected: None,
            },
            Case {
                name: "one_over_multiple_frames",
                frames: &[b"12", b"345"],
                limit: 4,
                expected: None,
            },
        ] {
            let (sender, receiver) = mpsc::unbounded_channel();
            for frame in case.frames {
                sender.send(Bytes::from_static(frame)).unwrap();
            }
            drop(sender);
            let result = collect_body_with_idle_timeout(
                ChannelBody(receiver),
                Duration::from_secs(1),
                case.limit,
            )
            .await;
            match (case.expected, result) {
                (Some(expected), Ok(body)) => {
                    assert_eq!(body.bytes.as_ref(), expected, "{}", case.name);
                    assert_eq!(
                        body.first_chunk.is_some(),
                        !expected.is_empty(),
                        "{}",
                        case.name
                    );
                }
                (None, Err(CollectBodyError::TooLarge(partial))) => {
                    assert!(partial.bytes.len() <= case.limit, "{}", case.name);
                }
                _ => panic!("unexpected capacity result for {}", case.name),
            }
        }
    }
}
