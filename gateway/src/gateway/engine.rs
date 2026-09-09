use std::{
    convert::Infallible,
    error::Error,
    panic::AssertUnwindSafe,
    sync::Arc,
    time::{Duration, Instant},
};

use bytes::Bytes;
use futures_util::FutureExt;
use http_body_util::{BodyExt, Full};
use hyper::{
    Method, Request, Response, StatusCode,
    body::Body,
    header::{CONTENT_TYPE, HOST, HeaderValue},
};
use serde::Serialize;
use serde_json::{Value, json};
use tracing::Instrument;

use super::web_search as managed_web_search;
use super::{
    GatewayBody, RequestMetadata,
    admission::{
        apply_quota_probe, decision_mode, decision_reason, funding_error, non_funding_policy_error,
        quota_code, quota_detail, quota_layers,
    },
    delivery, execution, json_error, protocol_error,
    proxy_headers::{apply_forwarded_headers, resolve_client_ip, trusted_managed_retry},
    request_protocol, with_request_id,
};
use crate::{
    drain::DrainController,
    identity::{ApiKeySnapshot, Credential, IdentityStore, ResolveError, Resolver},
    metrics::{GatewayMetrics, TokenMetricsPool},
    provider::transport::{ProviderProtocol, ReplayableRequest, SharedTransport},
    quota::{Admission, Decision, Layer, Manager, Permit, RejectionLogContext, log_rejection},
    relay::take_relay_client_ip,
    runtime::usage_reporter::UsageReporter,
    usage::{
        ParseResult, detect_family, estimate_input_tokens, estimate_output_budget, extract_model,
        is_stream_request,
    },
    web_search::SearchBackend,
};
use delivery::{
    DELIVERY_UNKNOWN, Finalizer, Observability, PanicShieldBody, RequestLogContext,
    RequestMetricsBody, RequestStarted, reported_error_response, status_label,
};

pub(crate) struct GatewayEngineConfig {
    pub(crate) stream_idle_timeout: Duration,
    pub(crate) trusted_xff_hops: usize,
    pub(crate) platform_callback_token: Arc<str>,
    pub(crate) web_search: Option<Arc<dyn SearchBackend>>,
}

#[derive(Clone)]
pub(crate) struct GatewayEngine<S> {
    resolver: Arc<Resolver<S>>,
    quota: Arc<Manager>,
    provider: SharedTransport,
    reporter: UsageReporter,
    stream_idle_timeout: Duration,
    trusted_xff_hops: usize,
    platform_callback_token: Arc<str>,
    web_search: Option<Arc<dyn SearchBackend>>,
    supply: Option<super::supply::SupplyClient>,
    observability: Observability,
}

impl<S> GatewayEngine<S>
where
    S: IdentityStore + 'static,
{
    pub(crate) fn new(
        resolver: Arc<Resolver<S>>,
        quota: Arc<Manager>,
        provider: SharedTransport,
        reporter: UsageReporter,
        config: GatewayEngineConfig,
        metrics: Arc<GatewayMetrics>,
        token_metrics: Arc<TokenMetricsPool>,
    ) -> Self {
        Self {
            supply: None,
            resolver,
            quota,
            provider,
            reporter,
            stream_idle_timeout: config.stream_idle_timeout,
            trusted_xff_hops: config.trusted_xff_hops,
            platform_callback_token: config.platform_callback_token,
            web_search: config.web_search,
            observability: Observability {
                metrics,
                token_metrics,
                drain: None,
            },
        }
    }

    #[must_use]
    pub(crate) fn with_supply(mut self, supply: Option<super::supply::SupplyClient>) -> Self {
        self.supply = supply;
        self
    }

    #[must_use]
    pub(crate) fn with_drain(mut self, drain: DrainController) -> Self {
        self.observability.drain = Some(drain);
        self
    }

    pub(crate) async fn handle<B>(&self, request: Request<B>) -> Response<GatewayBody>
    where
        B: Body<Data = Bytes> + Unpin + Send + 'static,
        B::Error: Error + Send + Sync + 'static,
    {
        let metrics_started = Instant::now();
        let parent_context = crate::observability::extract(request.headers());
        let metadata = RequestMetadata::from_headers(request.headers());
        let request_id = metadata.request_id.clone();
        let trace_id = metadata.trace_id.clone().unwrap_or_default();
        let method = request.method().to_string();
        let metrics_path = request.uri().path().to_owned();
        let request_span = tracing::info_span!(
            "gateway.http.request",
            otel.kind = "server",
            request.id = %request_id,
            http.request.method = %method,
            http.route = %metrics_path,
            otel.status_code = tracing::field::Empty,
            error.type = tracing::field::Empty,
        );
        crate::observability::set_parent(&request_span, parent_context);
        let request_bytes = request
            .headers()
            .get("content-length")
            .and_then(|value| value.to_str().ok())
            .and_then(|value| value.parse().ok())
            .unwrap_or_default();
        let response = recover_request_panic(
            self.handle_inner(request, metadata),
            self.observability.metrics.clone(),
            &request_id,
        )
        .instrument(request_span.clone())
        .await;
        if response.status().is_server_error() {
            request_span.record("otel.status_code", "ERROR");
            request_span.record("error.type", "gateway_server_error");
        }
        let (parts, body) = response.into_parts();
        let request_log =
            RequestLogContext::new(request_id.clone(), trace_id, parts.status, metrics_started);
        request_log.headers_ready();
        let body = PanicShieldBody::new(body, self.observability.metrics.clone(), request_id)
            .boxed_unsync();
        let body = RequestMetricsBody::new(
            body,
            self.observability.metrics.clone(),
            method,
            metrics_path,
            parts.status,
            request_bytes,
            metrics_started,
            request_log,
        )
        .boxed_unsync();
        Response::from_parts(parts, body)
    }

    async fn handle_inner<B>(
        &self,
        mut request: Request<B>,
        mut metadata: RequestMetadata,
    ) -> Response<GatewayBody>
    where
        B: Body<Data = Bytes> + Unpin + Send + 'static,
        B::Error: Error + Send + Sync + 'static,
    {
        let started = RequestStarted::now();
        let peer = request
            .extensions()
            .get::<crate::server::PeerAddr>()
            .copied();
        metadata.client_ip = resolve_client_ip(request.headers(), peer, self.trusted_xff_hops);
        let inbound_host = request
            .headers()
            .get(HOST)
            .and_then(|value| value.to_str().ok())
            .map(str::to_owned);
        apply_forwarded_headers(request.headers_mut(), peer, inbound_host.as_deref());
        if let Ok(value) = HeaderValue::from_str(&metadata.request_id) {
            request.headers_mut().insert("x-request-id", value);
        }
        let path = request.uri().path().to_owned();
        let query = request.uri().query().map(str::to_owned);
        if path != "/v1/models" && request_protocol(&path).is_empty() {
            return with_request_id(
                json_error(StatusCode::NOT_FOUND, "route not found", "route_not_found"),
                &metadata.request_id,
            );
        }
        let probe_requested = request
            .headers()
            .get("x-gateway-quota-probe")
            .and_then(|value| value.to_str().ok())
            .is_some_and(|value| value.trim() == "1");
        let managed_retry =
            trusted_managed_retry(request.headers(), self.platform_callback_token.as_ref());
        let Some(credential) = Credential::extract(request.headers(), &path, query.as_deref())
        else {
            self.observability
                .metrics
                .observe_auth_rejection("missing_credential");
            return with_request_id(
                json_error(
                    StatusCode::UNAUTHORIZED,
                    "missing platform authorization",
                    "missing_platform_authorization",
                ),
                &metadata.request_id,
            );
        };
        let request_method = request.method().as_str().to_owned();
        if let Some(client_ip) = take_relay_client_ip(
            request.headers_mut(),
            self.platform_callback_token.as_ref(),
            &credential.sha256_hex(),
            &request_method,
            &path,
            chrono::Utc::now(),
        ) {
            metadata.client_ip = client_ip;
        }
        let auth_started = Instant::now();
        let mut snapshot = match self.resolver.resolve(&credential).await {
            Ok(snapshot) => {
                self.observability
                    .metrics
                    .observe_auth("ok", "unknown", auth_started.elapsed());
                snapshot
            }
            Err(error) => {
                tracing::warn!(
                    request_id = %metadata.request_id,
                    auth_error = ?error,
                    "identity resolve failed"
                );
                self.observability
                    .metrics
                    .observe_auth("error", "unknown", auth_started.elapsed());
                if error == ResolveError::InvalidKey {
                    self.observability
                        .metrics
                        .observe_auth_rejection("api_key_not_found");
                }
                return resolve_error(error, &metadata.request_id);
            }
        };
        if path == "/v1/models" {
            return models_response(request.method(), &snapshot, &metadata.request_id);
        }
        let probe_enabled = if probe_requested {
            self.resolver
                .workspace_runtime(&snapshot.config.workspace_id)
                .await
                .ok()
                .flatten()
                .is_some_and(|runtime| runtime.quota_probe_enabled)
        } else {
            false
        };

        let mut replayable = match ReplayableRequest::capture(request).await {
            Ok(request) => request,
            Err(_) => {
                return self.reported_error(
                    &snapshot,
                    &metadata,
                    &path,
                    started,
                    StatusCode::BAD_REQUEST,
                    "read request body failed",
                    "invalid_body",
                );
            }
        };
        let family = detect_family(&path);
        let stream = is_stream_request(family, &path, replayable.body());
        let requested_model = extract_model(family, &path, replayable.body());
        let mut estimated_input = estimate_input_tokens(replayable.body());
        let output_budget = estimate_output_budget(replayable.body());

        if let Some((status, message, code)) = funding_error(&snapshot) {
            return self
                .reported_error(&snapshot, &metadata, &path, started, status, message, code);
        }

        let mut managed_search = match managed_web_search::detect(&path, replayable.body()) {
            Ok(detected) => detected,
            Err(_) => {
                return with_request_id(
                    protocol_error(
                        &path,
                        StatusCode::BAD_REQUEST,
                        "unsupported WebSearch tool",
                        "unsupported_web_search_tool",
                        &metadata.request_id,
                    ),
                    &metadata.request_id,
                );
            }
        };
        if managed_search {
            let model_enabled = snapshot.config.allows_web_search(&requested_model);
            let backend_available = if model_enabled {
                match &self.web_search {
                    Some(backend) => backend.available().await,
                    None => false,
                }
            } else {
                false
            };
            if let Some(reason) =
                managed_web_search_unavailable_reason(model_enabled, backend_available)
            {
                let ordinary = match managed_web_search::without_managed_tool(replayable.body()) {
                    Ok(body) => body,
                    Err(_) => {
                        return with_request_id(
                            protocol_error(
                                &path,
                                StatusCode::BAD_REQUEST,
                                "unsupported WebSearch tool",
                                "unsupported_web_search_tool",
                                &metadata.request_id,
                            ),
                            &metadata.request_id,
                        );
                    }
                };
                replayable.replace_body(ordinary);
                estimated_input = estimate_input_tokens(replayable.body());
                managed_search = false;
                tracing::info!(
                    request_id = %metadata.request_id,
                    workspace_id = %snapshot.config.workspace_id,
                    model = %requested_model,
                    reason,
                    "managed WebSearch skipped; continuing ordinary provider request"
                );
            }
        }

        if let Some((status, message, code)) =
            non_funding_policy_error(&snapshot, &requested_model, output_budget)
        {
            return self
                .reported_error(&snapshot, &metadata, &path, started, status, message, code);
        }

        if stream
            && path == "/v1/chat/completions"
            && let Some(patched) = ensure_stream_usage_hints(replayable.body())
        {
            replayable.replace_body(patched);
        }

        let protocol_name = request_protocol(&path);
        let protocol = ProviderProtocol::classify(protocol_name, &path);
        let fallbacks = snapshot
            .config
            .fallback_candidates(&requested_model, protocol_name);
        let layers = quota_layers(&snapshot);
        let admission = Admission {
            estimated_input_tokens: estimated_input,
            estimated_total_tokens: estimated_input.saturating_add(output_budget),
            layers: layers.clone(),
        };
        let quota_started = Instant::now();
        let (permit, decision, wait_outcome) = self.quota.admit_with_wait(admission).await;
        let quota_duration = quota_started.elapsed();
        if let Some(outcome) = wait_outcome {
            self.observability
                .metrics
                .observe_local_quota_admission_wait(outcome.as_str(), quota_duration);
        }
        self.observability
            .metrics
            .observe_local_quota_decision(decision_mode(&decision), decision_reason(&decision));
        if decision.rejected() {
            log_rejection(
                RejectionLogContext {
                    request_kind: "public_llm",
                    request_id: &metadata.request_id,
                    workspace_id: &snapshot.config.workspace_id,
                    api_key_id: &snapshot.config.api_key_id,
                    request_path: &path,
                    model: &requested_model,
                    estimated_input_tokens: estimated_input,
                    requested_output_tokens: output_budget,
                },
                &decision,
                &layers,
                estimated_input,
                quota_duration,
            );
            return self.quota_error(
                &snapshot,
                &metadata,
                &path,
                &requested_model,
                stream,
                started,
                permit,
                &decision,
                layers.as_slice(),
                estimated_input,
                quota_duration,
                probe_enabled,
                managed_retry
                    && matches!(
                        decision.reason,
                        Some(crate::quota::EmergencyReason::InsufficientCapacity)
                            | Some(crate::quota::EmergencyReason::GrantExpired)
                    ),
            );
        }
        if snapshot.config.workspace_supply_enabled {
            let error = if managed_search {
                Some(super::supply::SupplyError(
                    StatusCode::BAD_REQUEST,
                    "supply_managed_search_not_supported",
                ))
            } else if let Some(supply) = &self.supply {
                supply
                    .reserve(
                        &mut snapshot,
                        &metadata.request_id,
                        &requested_model,
                        &path,
                        &mut replayable,
                    )
                    .await
                    .err()
            } else {
                Some(super::supply::SupplyError(
                    StatusCode::SERVICE_UNAVAILABLE,
                    "supply_reservation_unavailable",
                ))
            };
            if let Some(error) = error {
                self.quota.rollback(&permit);
                self.quota.release(&permit);
                return with_request_id(
                    protocol_error(
                        &path,
                        error.0,
                        error.1,
                        error.message(),
                        &metadata.request_id,
                    ),
                    &metadata.request_id,
                );
            }
        }
        let admission_metrics = self
            .observability
            .metrics
            .track_quota_admission(&snapshot.config.workspace_id, &snapshot.config.api_key_id)
            .map(Arc::new);
        let fallbacks = if snapshot.config.workspace_supply_enabled {
            Vec::new()
        } else {
            fallbacks
        };
        execution::execute(
            execution::ExecutionRuntime {
                provider: self.provider.clone(),
                reporter: self.reporter.clone(),
                quota: self.quota.clone(),
                stream_idle_timeout: self.stream_idle_timeout,
                web_search: self.web_search.clone(),
                observability: self.observability.clone(),
            },
            execution::AdmittedRequest {
                snapshot,
                metadata,
                path,
                requested_model,
                stream,
                replayable,
                protocol,
                fallbacks,
                managed_search,
                started,
                permit,
                decision,
                layers,
                quota_duration,
                probe_enabled,
                admission_metrics,
            },
        )
        .await
    }

    #[allow(
        clippy::too_many_arguments,
        reason = "terminal report context remains explicit"
    )]
    fn reported_error(
        &self,
        snapshot: &ApiKeySnapshot,
        metadata: &RequestMetadata,
        path: &str,
        started: RequestStarted,
        status: StatusCode,
        message: &str,
        code: &str,
    ) -> Response<GatewayBody> {
        reported_error_response(
            snapshot,
            metadata,
            path,
            started,
            status,
            message,
            code,
            &self.reporter,
            &self.quota,
            &self.observability,
        )
    }

    #[allow(
        clippy::too_many_arguments,
        reason = "quota rejection preserves probe context"
    )]
    fn quota_error(
        &self,
        snapshot: &ApiKeySnapshot,
        metadata: &RequestMetadata,
        path: &str,
        requested_model: &str,
        stream: bool,
        started: RequestStarted,
        permit: Permit,
        decision: &Decision,
        layers: &[Layer],
        estimated_input: i64,
        quota_duration: Duration,
        probe_enabled: bool,
        suppress_usage: bool,
    ) -> Response<GatewayBody> {
        self.quota.rollback(&permit);
        self.quota.release(&permit);
        let authoritative = decision.usage.is_some();
        let status = if authoritative {
            StatusCode::TOO_MANY_REQUESTS
        } else {
            StatusCode::SERVICE_UNAVAILABLE
        };
        let message = if authoritative {
            "quota exceeded"
        } else {
            "quota coordinator unavailable"
        };
        let code = if authoritative {
            quota_code(decision)
        } else {
            "quota_unavailable"
        };
        let mut response = if suppress_usage {
            with_request_id(json_error(status, message, code), &metadata.request_id)
        } else {
            self.observability.metrics.observe_llm_limit_denied(
                &snapshot.config.workspace_id,
                &snapshot.config.api_key_id,
                code,
            );
            let mut finalizer = Finalizer::new(
                snapshot.clone(),
                metadata.clone(),
                path.to_owned(),
                requested_model.to_owned(),
                requested_model.to_owned(),
                stream,
                started,
                status,
                self.reporter.clone(),
                self.quota.clone(),
                Permit::default(),
                self.observability.clone(),
                None,
            );
            finalizer.quota_detail = quota_detail(decision, layers, estimated_input, code);
            finalizer.finish(
                &status_label(status),
                ParseResult {
                    family: detect_family(path),
                    ..ParseResult::default()
                },
                None,
                DELIVERY_UNKNOWN,
            );
            with_request_id(json_error(status, message, code), &metadata.request_id)
        };
        let retry = decision.retry_after_seconds.max(1).to_string();
        if let Ok(value) = HeaderValue::from_str(&retry) {
            response.headers_mut().insert("retry-after", value);
        }
        if probe_enabled {
            apply_quota_probe(response.headers_mut(), decision, layers, quota_duration);
        }
        response
    }
}

async fn recover_request_panic<F>(
    future: F,
    metrics: Arc<GatewayMetrics>,
    request_id: &str,
) -> Response<GatewayBody>
where
    F: Future<Output = Response<GatewayBody>>,
{
    match AssertUnwindSafe(future).catch_unwind().await {
        Ok(response) => response,
        Err(_) => {
            metrics.observe_recovered_panic("request");
            tracing::error!(
                target: "gateway.runtime.panic",
                request_id,
                panic_boundary = "request",
                "request panic recovered"
            );
            with_request_id(
                json_error(
                    StatusCode::INTERNAL_SERVER_ERROR,
                    "internal gateway error",
                    "internal_gateway_error",
                ),
                request_id,
            )
        }
    }
}

fn ensure_stream_usage_hints(body: &[u8]) -> Option<Bytes> {
    let mut value: Value = serde_json::from_slice(body).ok()?;
    let object = value.as_object_mut()?;
    if !object
        .get("stream")
        .and_then(Value::as_bool)
        .unwrap_or(false)
    {
        return None;
    }
    let options = object
        .entry("stream_options")
        .or_insert_with(|| json!({}))
        .as_object_mut()?;
    if options.get("include_usage").and_then(Value::as_bool) == Some(true) {
        return None;
    }
    options.insert("include_usage".into(), Value::Bool(true));
    serde_json::to_vec(&value).ok().map(Bytes::from)
}

fn resolve_error(error: ResolveError, request_id: &str) -> Response<GatewayBody> {
    let (status, message, code) = match error {
        ResolveError::InvalidKey => (
            StatusCode::UNAUTHORIZED,
            "invalid api key",
            "invalid_api_key",
        ),
        ResolveError::HydrateCoolingDown => (
            StatusCode::TOO_MANY_REQUESTS,
            "auth hydrate cooling down",
            "hydrate_cooldown",
        ),
        ResolveError::StoreUnavailable | ResolveError::InvalidSnapshot => (
            StatusCode::BAD_GATEWAY,
            "auth resolve failed",
            "auth_resolve_failed",
        ),
    };
    with_request_id(json_error(status, message, code), request_id)
}

#[derive(Serialize)]
struct ModelList {
    object: &'static str,
    data: Vec<ModelItem>,
}

#[derive(Serialize)]
struct ModelItem {
    id: String,
    object: &'static str,
    created: i64,
    owned_by: &'static str,
}

fn models_response(
    method: &Method,
    snapshot: &ApiKeySnapshot,
    request_id: &str,
) -> Response<GatewayBody> {
    if method != Method::GET {
        let mut response = with_request_id(
            json_error(
                StatusCode::METHOD_NOT_ALLOWED,
                "method not allowed",
                "method_not_allowed",
            ),
            request_id,
        );
        response
            .headers_mut()
            .insert("allow", HeaderValue::from_static("GET"));
        return response;
    }
    let supported = [
        "openai_chat_completions",
        "openai_responses",
        "openai_embeddings",
        "anthropic_messages",
        "gemini_generate_content",
    ];
    let mut models: Vec<String> = snapshot
        .config
        .model_protocols
        .iter()
        .filter(|(_, protocols)| {
            protocols
                .iter()
                .any(|protocol| supported.contains(&protocol.trim()))
        })
        .filter(|(model, _)| {
            snapshot.config.allows_authorized_model(model)
                && (snapshot.config.allowed_models.is_empty()
                    || snapshot
                        .config
                        .allowed_models
                        .iter()
                        .any(|allowed| allowed.eq_ignore_ascii_case(model)))
        })
        .map(|(model, _)| model.clone())
        .collect();
    models.sort_by_key(|model| model.to_ascii_lowercase());
    models.dedup_by(|a, b| a.eq_ignore_ascii_case(b));
    let mut payload = serde_json::to_vec(&ModelList {
        object: "list",
        data: models
            .into_iter()
            .map(|id| ModelItem {
                id,
                object: "model",
                created: 0,
                owned_by: "tidemind",
            })
            .collect(),
    })
    .expect("model list serialization cannot fail");
    payload.push(b'\n');
    let mut response = Response::new(
        Full::new(Bytes::from(payload))
            .map_err(|never: Infallible| match never {})
            .boxed_unsync(),
    );
    response
        .headers_mut()
        .insert(CONTENT_TYPE, HeaderValue::from_static("application/json"));
    if let Ok(value) = HeaderValue::from_str(request_id) {
        response.headers_mut().insert("x-request-id", value);
    }
    response
}

fn managed_web_search_unavailable_reason(
    model_enabled: bool,
    backend_available: bool,
) -> Option<&'static str> {
    if !model_enabled {
        Some("model_disabled")
    } else if !backend_available {
        Some("backend_unavailable")
    } else {
        None
    }
}

#[cfg(test)]
mod tests;
