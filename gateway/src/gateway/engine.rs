use std::{
    error::Error,
    panic::AssertUnwindSafe,
    sync::Arc,
    time::{Duration, Instant},
};

use bytes::Bytes;
use futures_util::FutureExt;
use http_body_util::BodyExt;
use hyper::{
    Request, Response, StatusCode,
    body::Body,
    header::{HOST, HeaderValue},
};
use serde_json::{Value, json};
use tracing::Instrument;

use super::web_search as managed_web_search;
use super::{
    GatewayBody, RequestMetadata,
    admission::{
        decision_mode, decision_reason, funding_error, non_funding_policy_error, quota_code,
        quota_detail, quota_layers,
    },
    delivery, execution, json_error,
    models::models_response,
    protocol_error,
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
    pub(crate) text_stream_conversion_enabled: bool,
    pub(crate) decision_routing_enabled: bool,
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
    text_stream_conversion_enabled: bool,
    trusted_xff_hops: usize,
    platform_callback_token: Arc<str>,
    web_search: Option<Arc<dyn SearchBackend>>,
    pub(crate) lyra: Option<Arc<crate::lyra::LyraProxy>>,
    supply: Option<super::supply::SupplyClient>,
    observability: Observability,
    decision_routing_enabled: bool,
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
            lyra: None,
            resolver,
            quota,
            provider,
            reporter,
            stream_idle_timeout: config.stream_idle_timeout,
            text_stream_conversion_enabled: config.text_stream_conversion_enabled,
            trusted_xff_hops: config.trusted_xff_hops,
            platform_callback_token: config.platform_callback_token,
            web_search: config.web_search,
            observability: Observability {
                metrics,
                token_metrics,
                drain: None,
            },
            decision_routing_enabled: config.decision_routing_enabled,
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
        self.handle_with_internal(request, None).await
    }

    pub(crate) async fn handle_internal<B>(
        &self,
        request: Request<B>,
        internal: Arc<super::internal::InternalRuntime>,
    ) -> Response<GatewayBody>
    where
        B: Body<Data = Bytes> + Unpin + Send + 'static,
        B::Error: Error + Send + Sync + 'static,
    {
        match internal.authorize(request).await {
            Ok((request, call)) => {
                self.handle_with_internal(request, Some((internal, call)))
                    .await
            }
            Err(response) => response,
        }
    }

    pub(super) async fn handle_with_internal<B>(
        &self,
        request: Request<B>,
        internal: Option<(
            Arc<super::internal::InternalRuntime>,
            super::internal::InternalCall,
        )>,
    ) -> Response<GatewayBody>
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
            self.handle_inner(request, metadata, internal),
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
        internal: Option<(
            Arc<super::internal::InternalRuntime>,
            super::internal::InternalCall,
        )>,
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
        let is_decision = matches!(
            request_protocol(&path),
            "openai_decisions" | "typesafe_systemone"
        );
        // Process opt-in gates decision routing before authentication or dispatch.
        if is_decision && !self.decision_routing_enabled {
            return with_request_id(
                protocol_error(
                    &path,
                    StatusCode::SERVICE_UNAVAILABLE,
                    "decision protocol is not available",
                    "decision_protocol_unavailable",
                    &metadata.request_id,
                ),
                &metadata.request_id,
            );
        }
        let managed_retry =
            trusted_managed_retry(request.headers(), self.platform_callback_token.as_ref());
        let mut snapshot = if let Some((_, call)) = &internal {
            metadata.request_id = call.context.call_id.clone();
            metadata.client_ip = call.grant.client_ip.clone();
            metadata.lyra_execution_id = call.context.execution_id.clone();
            metadata.lyra_parent_request_id = call.context.parent_request_id.clone();
            match self.resolver.resolve_by_id(call.grant.api_key_id).await {
                Ok(snapshot) if snapshot.config.workspace_id == call.grant.workspace_id => snapshot,
                Ok(_) => {
                    return with_request_id(
                        protocol_error(
                            &path,
                            StatusCode::FORBIDDEN,
                            "delegated identity mismatch",
                            "delegated_identity_mismatch",
                            &metadata.request_id,
                        ),
                        &metadata.request_id,
                    );
                }
                Err(error) => return resolve_error(error, &metadata.request_id),
            }
        } else {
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
            match self.resolver.resolve(&credential).await {
                Ok(snapshot) => {
                    self.observability.metrics.observe_auth(
                        "ok",
                        "unknown",
                        auth_started.elapsed(),
                    );
                    snapshot
                }
                Err(error) => {
                    tracing::warn!(
                        request_id = %metadata.request_id,
                        auth_error = ?error,
                        "identity resolve failed"
                    );
                    self.observability.metrics.observe_auth(
                        "error",
                        "unknown",
                        auth_started.elapsed(),
                    );
                    if error == ResolveError::InvalidKey {
                        self.observability
                            .metrics
                            .observe_auth_rejection("api_key_not_found");
                    }
                    return resolve_error(error, &metadata.request_id);
                }
            }
        };
        if path == "/v1/models" {
            return models_response(
                request.method(),
                &snapshot,
                &metadata.request_id,
                self.decision_routing_enabled,
            );
        }
        if is_decision && !snapshot.config.supply_enabled {
            return with_request_id(
                protocol_error(
                    &path,
                    StatusCode::SERVICE_UNAVAILABLE,
                    "decision protocol requires platform supply",
                    "decision_protocol_unavailable",
                    &metadata.request_id,
                ),
                &metadata.request_id,
            );
        }

        let mut replayable = match ReplayableRequest::capture(request).await {
            Ok(request) => request,
            Err(_) => {
                return self
                    .reported_error(
                        &snapshot,
                        &metadata,
                        &path,
                        started,
                        StatusCode::BAD_REQUEST,
                        "read request body failed",
                        "invalid_body",
                    )
                    .await;
            }
        };
        let family = detect_family(&path);
        let stream = is_stream_request(family, &path, replayable.body());
        let requested_model = extract_model(family, &path, replayable.body());
        if is_decision
            && !snapshot
                .config
                .supports_protocol(&requested_model, request_protocol(&path))
        {
            return self
                .reported_error(
                    &snapshot,
                    &metadata,
                    &path,
                    started,
                    StatusCode::FORBIDDEN,
                    "model protocol is not available",
                    "model_protocol_unsupported",
                )
                .await;
        }
        let mut estimated_input = estimate_input_tokens(replayable.body());
        let output_budget = estimate_output_budget(replayable.body());

        let is_lyra = requested_model.to_ascii_lowercase().starts_with("lyra/");
        let policy_error = funding_error(&snapshot).or_else(|| {
            (is_lyra || internal.is_some())
                .then(|| non_funding_policy_error(&snapshot, &requested_model, output_budget))
                .flatten()
        });
        if let Some((status, message, code)) = policy_error {
            if is_lyra || internal.is_some() {
                return with_request_id(
                    protocol_error(&path, status, message, code, &metadata.request_id),
                    &metadata.request_id,
                );
            }
            return self
                .reported_error(&snapshot, &metadata, &path, started, status, message, code)
                .await;
        }
        let mut lyra_auto = false;
        if let Some((runtime, call)) = &internal {
            let mode = crate::lyra::current_grant_mode(&snapshot, &call.grant);
            lyra_auto = mode == Some(crate::lyra::GrantMode::Auto);
            if mode.is_none() || lyra_auto && request_protocol(&path) != call.grant.lyra_protocol {
                return with_request_id(
                    protocol_error(
                        &path,
                        StatusCode::FORBIDDEN,
                        "Lyra model authorization changed",
                        "lyra_model_unavailable",
                        &metadata.request_id,
                    ),
                    &metadata.request_id,
                );
            }
            if lyra_auto
                && !crate::lyra::auto_member_has_protocol(
                    &snapshot,
                    &requested_model,
                    &call.grant.lyra_protocol,
                )
            {
                return with_request_id(
                    protocol_error(
                        &path,
                        StatusCode::NOT_FOUND,
                        "Lyra candidate has no native supply for this protocol",
                        "supply_model_unavailable",
                        &metadata.request_id,
                    ),
                    &metadata.request_id,
                );
            }
            if let Err(response) = runtime.claim(call).await {
                return response;
            }
        } else if is_lyra {
            return match &self.lyra {
                Some(lyra) => lyra.forward(&snapshot, &path, replayable, &metadata).await,
                None => with_request_id(
                    protocol_error(
                        &path,
                        StatusCode::SERVICE_UNAVAILABLE,
                        "Lyra unavailable",
                        "lyra_unavailable",
                        &metadata.request_id,
                    ),
                    &metadata.request_id,
                ),
            };
        }

        let mut managed_search = match managed_web_search::detect(&path, replayable.body()) {
            Ok(detected) => detected,
            Err(error) => {
                let (message, code) = match error {
                    managed_web_search::ManagedWebSearchError::MalformedRequestBody => {
                        ("invalid JSON request body", "invalid_json")
                    }
                    _ => ("unsupported WebSearch tool", "unsupported_web_search_tool"),
                };
                return with_request_id(
                    protocol_error(
                        &path,
                        StatusCode::BAD_REQUEST,
                        message,
                        code,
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
                    user_id = %snapshot.config.user_id,
                    model = %requested_model,
                    reason,
                    "managed WebSearch skipped; continuing ordinary provider request"
                );
            }
        }

        if internal.is_none()
            && let Some((status, message, code)) =
                non_funding_policy_error(&snapshot, &requested_model, output_budget)
        {
            return self
                .reported_error(&snapshot, &metadata, &path, started, status, message, code)
                .await;
        }

        let protocol_name = request_protocol(&path);
        if snapshot.config.supply_enabled
            && !is_decision
            && internal.is_none()
            && snapshot
                .config
                .projected_protocol_support(&requested_model, protocol_name)
                == Some(false)
        {
            return self
                .reported_error(
                    &snapshot,
                    &metadata,
                    &path,
                    started,
                    StatusCode::FORBIDDEN,
                    "model protocol is not available",
                    "model_protocol_unsupported",
                )
                .await;
        }

        if stream
            && path == "/v1/chat/completions"
            && let Some(patched) = ensure_stream_usage_hints(replayable.body())
        {
            replayable.replace_body(patched);
        }

        let protocol = ProviderProtocol::classify(protocol_name, &path);
        let layers = quota_layers(&snapshot);
        let admission = Admission {
            estimated_input_tokens: estimated_input,
            estimated_total_tokens: estimated_input.saturating_add(output_budget),
            layers: layers.clone(),
        };
        let quota_started = Instant::now();
        let (permit, decision, wait_outcome) = self.quota.admit_with_wait(admission).await;
        let permit_guard = delivery::AdmissionPermit::new(self.quota.clone(), permit);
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
            drop(permit_guard);
            log_rejection(
                RejectionLogContext {
                    request_kind: "public_llm",
                    request_id: &metadata.request_id,
                    user_id: &snapshot.config.user_id,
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
            return self
                .quota_error(
                    &snapshot,
                    &metadata,
                    &path,
                    &requested_model,
                    stream,
                    started,
                    &decision,
                    layers.as_slice(),
                    estimated_input,
                    managed_retry
                        && matches!(
                            decision.reason,
                            Some(crate::quota::EmergencyReason::InsufficientCapacity)
                                | Some(crate::quota::EmergencyReason::GrantExpired)
                        ),
                )
                .await;
        }
        let mut supply_dispatch = None;
        if snapshot.config.supply_enabled {
            let error = if managed_search {
                Some(super::supply::SupplyError(
                    StatusCode::BAD_REQUEST,
                    "supply_managed_search_not_supported",
                ))
            } else if let Some(supply) = &self.supply {
                let reserved = if is_decision {
                    supply
                        .reserve_decision(
                            &mut snapshot,
                            &metadata.request_id,
                            &requested_model,
                            &path,
                            &replayable,
                        )
                        .await
                } else {
                    supply
                        .reserve(
                            &mut snapshot,
                            &metadata.request_id,
                            &requested_model,
                            &path,
                            &replayable,
                            if lyra_auto {
                                super::supply::SupplyRouting::NativeOnly
                            } else {
                                super::supply::SupplyRouting::TextConversion {
                                    stream_enabled: self.text_stream_conversion_enabled,
                                }
                            },
                        )
                        .await
                };
                match reserved {
                    Ok(dispatch) => {
                        let entry_protocol = request_protocol(&path);
                        let upstream_protocol = dispatch
                            .decision
                            .as_ref()
                            .map(|decision| decision.upstream_protocol.as_str())
                            .or_else(|| {
                                dispatch
                                    .conversion
                                    .as_ref()
                                    .map(|conversion| conversion.kind.upstream_protocol())
                            })
                            .unwrap_or(entry_protocol);
                        self.observability.metrics.observe_initial_supply_route(
                            entry_protocol,
                            upstream_protocol,
                            dispatch.conversion.is_some()
                                || dispatch.decision.as_ref().is_some_and(|decision| {
                                    decision.upstream_protocol != entry_protocol
                                }),
                        );
                        supply_dispatch = Some(dispatch);
                        None
                    }
                    Err(error) => Some(error),
                }
            } else {
                Some(super::supply::SupplyError(
                    StatusCode::SERVICE_UNAVAILABLE,
                    "supply_reservation_unavailable",
                ))
            };
            if let Some(error) = error {
                drop(permit_guard);
                let finalizer = Finalizer::new(
                    snapshot.clone(),
                    metadata.clone(),
                    path.clone(),
                    requested_model.clone(),
                    requested_model.clone(),
                    stream,
                    started,
                    error.0,
                    self.reporter.clone(),
                    self.quota.clone(),
                    Permit::default(),
                    self.observability.clone(),
                    None,
                );
                if finalizer
                    .finish(
                        &status_label(error.0),
                        ParseResult::default(),
                        None,
                        super::delivery::DELIVERY_COMPLETED,
                    )
                    .await
                    .is_err()
                {
                    return super::delivery::usage_report_error_response(
                        &path,
                        &metadata.request_id,
                    );
                }
                return with_request_id(
                    protocol_error(
                        &path,
                        error.0,
                        error.message(),
                        error.1,
                        &metadata.request_id,
                    ),
                    &metadata.request_id,
                );
            }
        }
        let admission_metrics = self
            .observability
            .metrics
            .track_quota_admission(
                &snapshot.config.user_id,
                &snapshot.config.api_key_id,
                &requested_model,
                &snapshot.config.supply_provider_id,
            )
            .map(Arc::new);
        let fallbacks = if snapshot.config.supply_enabled {
            Vec::new()
        } else {
            snapshot
                .config
                .fallback_candidates(&requested_model, protocol_name)
        };
        execution::execute(
            execution::ExecutionRuntime {
                supply: self.supply.clone(),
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
                supply_dispatch,
                protocol,
                fallbacks,
                managed_search,
                started,
                permit_guard,
                admission_metrics,
            },
        )
        .await
    }

    #[allow(
        clippy::too_many_arguments,
        reason = "terminal report context remains explicit"
    )]
    async fn reported_error(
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
        .await
    }

    #[allow(
        clippy::too_many_arguments,
        reason = "quota rejection preserves probe context"
    )]
    async fn quota_error(
        &self,
        snapshot: &ApiKeySnapshot,
        metadata: &RequestMetadata,
        path: &str,
        requested_model: &str,
        stream: bool,
        started: RequestStarted,
        decision: &Decision,
        layers: &[Layer],
        estimated_input: i64,
        suppress_usage: bool,
    ) -> Response<GatewayBody> {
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
                &snapshot.config.user_id,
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
            if finalizer
                .finish(
                    &status_label(status),
                    ParseResult {
                        family: detect_family(path),
                        ..ParseResult::default()
                    },
                    None,
                    DELIVERY_UNKNOWN,
                )
                .await
                .is_err()
            {
                super::delivery::usage_report_error_response(path, &metadata.request_id)
            } else {
                with_request_id(json_error(status, message, code), &metadata.request_id)
            }
        };
        let retry = decision.retry_after_seconds.max(1).to_string();
        if let Ok(value) = HeaderValue::from_str(&retry) {
            response.headers_mut().insert("retry-after", value);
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
