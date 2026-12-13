use std::{
    collections::VecDeque,
    future::Future,
    panic::{AssertUnwindSafe, catch_unwind},
    pin::Pin,
    sync::Arc,
    task::{Context, Poll},
    time::{Duration, Instant},
};

use bytes::Bytes;
use chrono::{DateTime, SecondsFormat, Utc};
use futures_util::{FutureExt, future::BoxFuture};
use hyper::{
    Response, StatusCode,
    body::{Body, Frame},
};
use serde_json::{Map, Value};
use tokio::time::{Sleep, sleep};

use super::{
    BoxError, GatewayBody, RequestMetadata, protocol_error, request_protocol, with_request_id,
};
use crate::{
    drain::{ActivityGuard, DrainController},
    identity::{ApiKeyConfig, ApiKeySnapshot},
    metrics::{
        GatewayMetrics, QuotaAdmissionGuard, TokenMetricsPool, TokenObservation, protocol_for_path,
    },
    provider::{Outcome, ProtocolObserver},
    quota::{Manager, Permit},
    runtime::usage_reporter::UsageReporter,
    usage::{
        Family, ParseResult, QuotaDetail, RouteTrace, RouteTraceStep, TokenDetail, ToolFacts,
        UsageReport, detect_family, native_text_protocol, native_text_usage_complete, parse_body,
        parse_native_text_body,
    },
};

const USAGE_REPORT_SCHEMA_VERSION: i64 = 3;
pub(super) const DELIVERY_COMPLETED: &str = "completed";
pub(super) const DELIVERY_CANCELLED_BY_CLIENT: &str = "cancelled_by_client";
pub(super) const DELIVERY_INTERRUPTED: &str = "interrupted";
pub(super) const DELIVERY_UNKNOWN: &str = "unknown";
const RESOURCE_RESPONSE_IDLE_TIMEOUT_FALLBACK: Duration = Duration::from_secs(10 * 60);
const MAX_HELD_STREAM_TAIL_BYTES: usize = 4 << 20;
const CONVERTED_DRAIN_TIMEOUT: Duration = Duration::from_secs(30);

#[derive(Clone, Copy)]
pub(super) struct RequestStarted {
    pub(super) monotonic: Instant,
    pub(super) utc: DateTime<Utc>,
}

impl RequestStarted {
    pub(super) fn now() -> Self {
        Self {
            utc: Utc::now(),
            monotonic: Instant::now(),
        }
    }

    pub(super) fn elapsed(self) -> Duration {
        self.monotonic.elapsed()
    }

    pub(super) fn usage_timestamp(self) -> String {
        self.utc.to_rfc3339_opts(SecondsFormat::Nanos, true)
    }
}

#[derive(Clone)]
pub(super) struct Observability {
    pub(super) metrics: Arc<GatewayMetrics>,
    pub(super) token_metrics: Arc<TokenMetricsPool>,
    pub(super) drain: Option<DrainController>,
}

pub(super) fn status_label(status: StatusCode) -> String {
    if status.is_success() {
        "success".into()
    } else if status.is_server_error() {
        "http_5xx".into()
    } else {
        format!("http_{}", status.as_u16())
    }
}

pub(super) fn usage_report_error_response(path: &str, request_id: &str) -> Response<GatewayBody> {
    with_request_id(
        protocol_error(
            path,
            StatusCode::BAD_GATEWAY,
            "usage reporting failed",
            "usage_report_failed",
            request_id,
        ),
        request_id,
    )
}

#[allow(
    clippy::too_many_arguments,
    reason = "terminal report context remains explicit"
)]
pub(super) async fn reported_error_response(
    snapshot: &ApiKeySnapshot,
    metadata: &RequestMetadata,
    path: &str,
    started: RequestStarted,
    status: StatusCode,
    message: &str,
    code: &str,
    reporter: &UsageReporter,
    quota: &Arc<Manager>,
    observability: &Observability,
) -> Response<GatewayBody> {
    if matches!(
        code,
        "quota_exceeded"
            | "day_limit_reached"
            | "d7_limit_reached"
            | "d30_limit_reached"
            | "api_key_rpm_exceeded"
            | "api_key_tpm_exceeded"
            | "api_key_concurrency_exceeded"
    ) {
        observability.metrics.observe_llm_limit_denied(
            &snapshot.config.user_id,
            &snapshot.config.api_key_id,
            code,
        );
    }
    let finalizer = Finalizer::new(
        snapshot.clone(),
        metadata.clone(),
        path.to_owned(),
        String::new(),
        String::new(),
        false,
        started,
        status,
        reporter.clone(),
        quota.clone(),
        Permit::default(),
        observability.clone(),
        None,
    );
    if finalizer
        .finish(
            &status_label(status),
            ParseResult::default(),
            None,
            DELIVERY_UNKNOWN,
        )
        .await
        .is_err()
    {
        return usage_report_error_response(path, &metadata.request_id);
    }
    with_request_id(
        protocol_error(path, status, message, code, &metadata.request_id),
        &metadata.request_id,
    )
}

pub(super) fn metrics_outcome(outcome: &str) -> &str {
    match outcome.as_bytes() {
        [b'h', b't', b't', b'p', b'_', b'4', _, _] => "http_4xx",
        [b'h', b't', b't', b'p', b'_', b'5', _, _] => "http_5xx",
        _ => outcome,
    }
}

fn sum_managed_usage(destination: &mut Map<String, Value>, prior: &Map<String, Value>) {
    for (key, prior_value) in prior {
        match (destination.get_mut(key), prior_value) {
            (Some(Value::Object(current)), Value::Object(previous)) => {
                sum_managed_usage(current, previous);
            }
            (Some(Value::Number(current)), Value::Number(previous)) => {
                if let Some(sum) = current
                    .as_u64()
                    .zip(previous.as_u64())
                    .and_then(|(left, right)| left.checked_add(right))
                {
                    *current = sum.into();
                } else if let Some(sum) = current
                    .as_i64()
                    .zip(previous.as_i64())
                    .and_then(|(left, right)| left.checked_add(right))
                {
                    *current = sum.into();
                }
            }
            (None, value) => {
                destination.insert(key.clone(), value.clone());
            }
            _ => {}
        }
    }
}

pub(super) struct AdmissionPermit {
    quota: Arc<Manager>,
    permit: Option<Permit>,
}

impl AdmissionPermit {
    pub(super) fn new(quota: Arc<Manager>, permit: Permit) -> Self {
        Self {
            quota,
            permit: Some(permit),
        }
    }

    pub(super) fn transfer(&mut self) -> Permit {
        self.permit
            .take()
            .expect("admitted permit transferred once")
    }
}

impl Drop for AdmissionPermit {
    fn drop(&mut self) {
        if let Some(permit) = &self.permit {
            self.quota.rollback(permit);
            self.quota.release(permit);
        }
    }
}

pub(super) struct Finalizer {
    snapshot: ApiKeySnapshot,
    metadata: RequestMetadata,
    path: String,
    usage_path: String,
    model: String,
    requested_model: String,
    stream: bool,
    started: RequestStarted,
    status: StatusCode,
    reporter: UsageReporter,
    quota: Arc<Manager>,
    permit: Permit,
    pub(super) upstream_request_id: String,
    pub(super) cache_hit: bool,
    observability: Observability,
    _quota_admission_metrics: Option<Arc<QuotaAdmissionGuard>>,
    pub(super) quota_detail: Option<QuotaDetail>,
    prior_usage: Map<String, Value>,
    tool_facts: Option<ToolFacts>,
    reconcile_usage: bool,
}

impl Finalizer {
    #[allow(clippy::too_many_arguments)]
    pub(super) fn new(
        snapshot: ApiKeySnapshot,
        metadata: RequestMetadata,
        path: String,
        model: String,
        requested_model: String,
        stream: bool,
        started: RequestStarted,
        status: StatusCode,
        reporter: UsageReporter,
        quota: Arc<Manager>,
        permit: Permit,
        observability: Observability,
        quota_admission_metrics: Option<Arc<QuotaAdmissionGuard>>,
    ) -> Self {
        Self {
            snapshot,
            metadata,
            usage_path: path.clone(),
            path,
            model,
            requested_model,
            stream,
            started,
            status,
            reporter,
            quota,
            permit,
            upstream_request_id: String::new(),
            cache_hit: false,
            observability,
            _quota_admission_metrics: quota_admission_metrics,
            quota_detail: None,
            prior_usage: Map::new(),
            tool_facts: None,
            reconcile_usage: true,
        }
    }

    pub(super) fn with_prior_usage(mut self, usage: Map<String, Value>) -> Self {
        self.prior_usage = usage;
        self
    }

    /// Client request metrics keep the entry path. Token observations use the
    /// upstream dialect because their usage object is never translated.
    pub(super) fn with_usage_path(mut self, path: &str) -> Self {
        self.usage_path = path.to_owned();
        self
    }

    pub(super) fn with_tool_facts(mut self, tool_facts: Option<ToolFacts>) -> Self {
        self.tool_facts = tool_facts;
        self
    }

    pub(super) fn without_usage_reconciliation(mut self) -> Self {
        self.reconcile_usage = false;
        self
    }

    pub(super) async fn finish(
        mut self,
        outcome: &str,
        mut result: ParseResult,
        first_token: Option<i64>,
        delivery_status: &str,
    ) -> Result<(), crate::runtime::usage_reporter::UploadError> {
        if !self.prior_usage.is_empty() {
            sum_managed_usage(&mut result.usage, &self.prior_usage);
        }
        let outcome = if self.cache_hit
            && (self.snapshot.config.supply_reservation_id.is_empty()
                || delivery_status != DELIVERY_UNKNOWN
                || outcome == "success")
        {
            "cache_hit"
        } else {
            outcome
        };
        let cache_hit = outcome == "cache_hit";
        let failed_without_usage = (self.status.is_client_error() || self.status.is_server_error())
            && result.usage.is_empty();
        if cache_hit || failed_without_usage {
            self.quota.rollback(&self.permit);
        } else if result.usage.is_empty() || !self.reconcile_usage {
            self.quota.commit(&self.permit);
        } else {
            self.quota
                .reconcile(&self.permit, actual_tokens(result.family, &result.usage));
        }
        self.quota.release(&self.permit);
        let latency = self.started.elapsed();
        let metric_outcome = metrics_outcome(outcome);
        self.observability.metrics.observe_final_model_request(
            &self.model,
            request_protocol(&self.path),
            metric_outcome,
            latency,
            first_token.map(|millis| Duration::from_millis(millis.max(0) as u64)),
            false,
        );
        self.observability.metrics.observe_user_model_request(
            &self.snapshot.config.user_id,
            &self.snapshot.config.api_key_id,
            &self.model,
            &self.snapshot.config.supply_provider_id,
            metric_outcome,
            latency,
            first_token.map(|millis| Duration::from_millis(millis.max(0) as u64)),
            false,
        );
        if !self.snapshot.config.routing_policy_id.is_empty() {
            self.observability.metrics.observe_routing_policy_match(
                &self.snapshot.config.user_id,
                &self.snapshot.config.routing_policy_id,
            );
        }
        let entry_protocol = request_protocol(&self.path);
        let upstream_protocol = request_protocol(&self.usage_path);
        let execution_mode = if !self.snapshot.config.supply_enabled {
            "direct"
        } else if entry_protocol == upstream_protocol {
            "native"
        } else {
            "converted"
        };
        self.observability.metrics.observe_terminal_delivery(
            entry_protocol,
            upstream_protocol,
            execution_mode,
            delivery_status,
        );
        tracing::info!(
            target: "gateway.delivery",
            request_id = %self.metadata.request_id,
            entry_protocol,
            upstream_protocol,
            execution_mode,
            outcome = metric_outcome,
            delivery_status,
            status_code = self.status.as_u16(),
            "upstream delivery reached terminal state; awaiting Platform acknowledgement"
        );
        if self.reconcile_usage && (!result.usage.is_empty() || outcome == "success") {
            let _ = self
                .observability
                .token_metrics
                .try_submit(TokenObservation {
                    user_id: self.snapshot.config.user_id.clone(),
                    apikey_id: self.snapshot.config.api_key_id.clone(),
                    model_id: self.model.clone(),
                    provider_id: self.snapshot.config.supply_provider_id.clone(),
                    protocol: protocol_for_path(&self.usage_path),
                    raw_usage: Vec::new(),
                    native_usage: Some(result.usage.clone()),
                });
        }
        let route_trace =
            build_route_trace(&self.snapshot.config, &self.requested_model, &self.model);
        let request_id = self.metadata.request_id.clone();
        let report = UsageReport {
            supply_reservation_id: self.snapshot.config.supply_reservation_id.clone(),
            schema_version: USAGE_REPORT_SCHEMA_VERSION,
            apikey_id: self.snapshot.apikey_id,
            request_id: std::mem::take(&mut self.metadata.request_id),
            lyra_execution_id: std::mem::take(&mut self.metadata.lyra_execution_id),
            lyra_parent_request_id: std::mem::take(&mut self.metadata.lyra_parent_request_id),
            ts: self.started.usage_timestamp(),
            upstream_request_id: std::mem::take(&mut self.upstream_request_id),
            model: std::mem::take(&mut self.model),
            response_model: result.response_model,
            client_ip: std::mem::take(&mut self.metadata.client_ip),
            is_stream: self.stream,
            request_path: std::mem::take(&mut self.path),
            latency_ms: i64::try_from(latency.as_millis()).unwrap_or(i64::MAX),
            first_token_latency_ms: first_token,
            status: outcome.to_owned(),
            delivery_status: delivery_status.to_owned(),
            token_detail: TokenDetail {
                family: result.family,
                usage: result.usage,
            },
            route_trace,
            quota_detail: self.quota_detail.take(),
            tool_facts: self.tool_facts.take(),
        };
        let reporter = self.reporter.clone();
        let drain = self.observability.drain.clone();
        let metrics = self.observability.metrics.clone();
        // Create the drain guard before spawning so shutdown sees the report
        // even when the client cancels immediately after this point.
        let guard = drain
            .as_ref()
            .map(DrainController::track_upstream_body_drain);
        let task = tokio::spawn(async move {
            let _guard = guard;
            let reported = match AssertUnwindSafe(reporter.submit(report))
                .catch_unwind()
                .await
            {
                Ok(result) => result,
                Err(_) => {
                    metrics.observe_recovered_panic("request");
                    Err(Box::new(UsageSubmissionPanicked)
                        as crate::runtime::usage_reporter::UploadError)
                }
            };
            if let Err(error) = &reported {
                tracing::error!(
                    target: "gateway.delivery",
                    request_id = %request_id,
                    error = %error,
                    "usage report was not acknowledged by Platform; request needs reconciliation"
                );
                if let Some(drain) = &drain {
                    drain.record_usage_report_failure();
                }
            } else {
                tracing::info!(target: "gateway.delivery", request_id = %request_id, "Platform usage report acknowledged");
            }
            reported
        });
        task.await
            .map_err(|error| Box::new(error) as crate::runtime::usage_reporter::UploadError)?
    }
}

#[derive(Debug, thiserror::Error)]
#[error("usage report submission panicked")]
struct UsageSubmissionPanicked;

impl Drop for Finalizer {
    fn drop(&mut self) {
        // Idempotent with `finish`: this is the unwind/cancellation safety net.
        self.quota.rollback(&self.permit);
        self.quota.release(&self.permit);
    }
}

fn build_route_trace(
    config: &ApiKeyConfig,
    requested_model: &str,
    final_model: &str,
) -> Option<RouteTrace> {
    if config.routing_policy_id.is_empty()
        || requested_model.trim().is_empty()
        || final_model.trim().is_empty()
    {
        return None;
    }
    let fallback_mode = config
        .fallback_mode
        .map(|mode| match mode {
            crate::identity::FallbackMode::Auto => "auto",
            crate::identity::FallbackMode::Explicit => "explicit",
        })
        .unwrap_or_default()
        .to_owned();
    let mut steps = vec![
        RouteTraceStep {
            sequence: 1,
            kind: "policy_match".into(),
            outcome: "matched".into(),
            model: requested_model.to_owned(),
            reason_code: format!("fallback_mode_{fallback_mode}"),
        },
        RouteTraceStep {
            sequence: 2,
            kind: "model_selection".into(),
            outcome: "selected".into(),
            model: requested_model.to_owned(),
            reason_code: "requested_model_allowed".into(),
        },
    ];
    let rewritten = !requested_model.eq_ignore_ascii_case(final_model);
    if rewritten {
        steps.push(RouteTraceStep {
            sequence: 3,
            kind: "candidate_evaluation".into(),
            outcome: "eligible".into(),
            model: final_model.to_owned(),
            reason_code: "protocol_compatible".into(),
        });
        steps.push(RouteTraceStep {
            sequence: 4,
            kind: "model_selection".into(),
            outcome: "selected".into(),
            model: final_model.to_owned(),
            reason_code: "fallback_selected".into(),
        });
    }
    Some(RouteTrace {
        version: 1,
        policy_id: config.routing_policy_id.clone(),
        policy_name: config.routing_policy_name.clone(),
        policy_version: config.routing_policy_version,
        fallback_mode,
        requested_model: requested_model.to_owned(),
        final_model: final_model.to_owned(),
        model_rewritten: rewritten,
        truncated: false,
        steps,
    })
}

pub(super) fn actual_tokens(family: Family, usage: &Map<String, Value>) -> i64 {
    match family {
        Family::OpenAi => {
            first_i64(usage, &["prompt_tokens", "input_tokens"])
                + first_i64(usage, &["completion_tokens", "output_tokens"])
        }
        Family::Anthropic => {
            first_i64(usage, &["input_tokens"]) + first_i64(usage, &["output_tokens"])
        }
        Family::Gemini => {
            first_i64(usage, &["promptTokenCount", "prompt_token_count"])
                + first_i64(usage, &["candidatesTokenCount", "candidates_token_count"])
        }
        Family::TypeSafe => {
            first_i64(usage, &["input_tokens"]).saturating_add(first_i64(usage, &["output_tokens"]))
        }
        Family::Unknown => 0,
    }
}

fn first_i64(usage: &Map<String, Value>, fields: &[&str]) -> i64 {
    fields
        .iter()
        .find_map(|field| usage.get(*field).and_then(Value::as_i64))
        .unwrap_or_default()
}

#[derive(Clone)]
pub(super) struct RequestLogContext {
    request_id: String,
    trace_id: String,
    status: StatusCode,
    started: Instant,
}

impl RequestLogContext {
    pub(super) fn new(
        request_id: String,
        trace_id: String,
        status: StatusCode,
        started: Instant,
    ) -> Self {
        Self {
            request_id,
            trace_id,
            status,
            started,
        }
    }

    pub(super) fn headers_ready(&self) {
        tracing::info!(
            target: "gateway.http.request",
            request_id = %self.request_id,
            trace_id = %self.trace_id,
            status_code = self.status.as_u16(),
            "gateway response headers ready"
        );
    }

    fn body_terminal(&self, outcome: &'static str, response_bytes: u64) {
        let duration_ms = u64::try_from(self.started.elapsed().as_millis()).unwrap_or(u64::MAX);
        match outcome {
            "completed" => tracing::info!(
                target: "gateway.http.request",
                request_id = %self.request_id,
                trace_id = %self.trace_id,
                status_code = self.status.as_u16(),
                body_outcome = outcome,
                response_bytes,
                duration_ms,
                "gateway response body completed"
            ),
            "cancelled" => tracing::info!(
                target: "gateway.http.request",
                request_id = %self.request_id,
                trace_id = %self.trace_id,
                status_code = self.status.as_u16(),
                body_outcome = outcome,
                response_bytes,
                duration_ms,
                "gateway response body cancelled"
            ),
            _ => tracing::warn!(
                target: "gateway.http.request",
                request_id = %self.request_id,
                trace_id = %self.trace_id,
                status_code = self.status.as_u16(),
                body_outcome = outcome,
                response_bytes,
                duration_ms,
                "gateway response body failed"
            ),
        }
    }
}

fn body_is_end_stream<B: Body>(body: &B, metrics: &GatewayMetrics, request_id: &str) -> bool {
    match catch_unwind(AssertUnwindSafe(|| body.is_end_stream())) {
        Ok(ended) => ended,
        Err(_) => {
            metrics.observe_recovered_panic("response_body");
            tracing::error!(
                target: "gateway.runtime.panic",
                request_id,
                panic_boundary = "response_body",
                "response body end-of-stream check panic recovered"
            );
            false
        }
    }
}

pub(super) struct RequestMetricsBody<B> {
    inner: Pin<Box<B>>,
    metrics: Arc<GatewayMetrics>,
    method: String,
    path: String,
    status: StatusCode,
    request_bytes: u64,
    response_bytes: u64,
    started: Instant,
    request_log: RequestLogContext,
    finished: bool,
}

impl<B> RequestMetricsBody<B> {
    #[allow(
        clippy::too_many_arguments,
        reason = "request metric labels and counters are fixed by the Go contract"
    )]
    pub(super) fn new(
        inner: B,
        metrics: Arc<GatewayMetrics>,
        method: String,
        path: String,
        status: StatusCode,
        request_bytes: u64,
        started: Instant,
        request_log: RequestLogContext,
    ) -> Self
    where
        B: Body<Data = Bytes>,
    {
        let already_complete = body_is_end_stream(&inner, &metrics, &request_log.request_id);
        let mut body = Self {
            inner: Box::pin(inner),
            metrics,
            method,
            path,
            status,
            request_bytes,
            response_bytes: 0,
            started,
            request_log,
            finished: false,
        };
        if already_complete {
            body.finish("completed");
        }
        body
    }

    fn finish(&mut self, outcome: &'static str) {
        if self.finished {
            return;
        }
        self.finished = true;
        self.metrics.observe_request(
            &self.method,
            &self.path,
            self.status.as_u16(),
            self.started.elapsed(),
            self.request_bytes,
            self.response_bytes,
        );
        self.request_log.body_terminal(outcome, self.response_bytes);
    }
}

impl<B> Body for RequestMetricsBody<B>
where
    B: Body<Data = Bytes>,
{
    type Data = Bytes;
    type Error = B::Error;

    fn poll_frame(
        mut self: Pin<&mut Self>,
        context: &mut Context<'_>,
    ) -> Poll<Option<Result<Frame<Self::Data>, Self::Error>>> {
        let this = self.as_mut().get_mut();
        match this.inner.as_mut().poll_frame(context) {
            Poll::Ready(Some(Ok(frame))) => {
                if let Some(data) = frame.data_ref() {
                    this.response_bytes = this
                        .response_bytes
                        .saturating_add(u64::try_from(data.len()).unwrap_or(u64::MAX));
                }
                if body_is_end_stream(
                    this.inner.as_ref().get_ref(),
                    &this.metrics,
                    &this.request_log.request_id,
                ) {
                    this.finish("completed");
                }
                Poll::Ready(Some(Ok(frame)))
            }
            Poll::Ready(Some(Err(error))) => {
                this.finish("failed");
                Poll::Ready(Some(Err(error)))
            }
            Poll::Ready(None) => {
                this.finish("completed");
                Poll::Ready(None)
            }
            Poll::Pending => Poll::Pending,
        }
    }
}

impl<B> Drop for RequestMetricsBody<B> {
    fn drop(&mut self) {
        self.finish("cancelled");
    }
}

#[derive(Debug, thiserror::Error)]
#[error("gateway response body panicked")]
struct ResponseBodyPanicked;

pub(super) struct PanicShieldBody {
    inner: Pin<Box<GatewayBody>>,
    metrics: Arc<GatewayMetrics>,
    request_id: String,
    terminated: bool,
}

impl PanicShieldBody {
    pub(super) fn new(
        inner: GatewayBody,
        metrics: Arc<GatewayMetrics>,
        request_id: String,
    ) -> Self {
        Self {
            inner: Box::pin(inner),
            metrics,
            request_id,
            terminated: false,
        }
    }
}

impl Body for PanicShieldBody {
    type Data = Bytes;
    type Error = BoxError;

    fn poll_frame(
        mut self: Pin<&mut Self>,
        context: &mut Context<'_>,
    ) -> Poll<Option<Result<Frame<Self::Data>, Self::Error>>> {
        let this = self.as_mut().get_mut();
        if this.terminated {
            return Poll::Ready(None);
        }
        match catch_unwind(AssertUnwindSafe(|| this.inner.as_mut().poll_frame(context))) {
            Ok(result) => result,
            Err(_) => {
                this.terminated = true;
                this.metrics.observe_recovered_panic("response_body");
                tracing::error!(
                    target: "gateway.runtime.panic",
                    request_id = %this.request_id,
                    panic_boundary = "response_body",
                    "response body panic recovered"
                );
                Poll::Ready(Some(Err(Box::new(ResponseBodyPanicked))))
            }
        }
    }

    fn is_end_stream(&self) -> bool {
        self.terminated
            || body_is_end_stream(
                self.inner.as_ref().get_ref(),
                &self.metrics,
                &self.request_id,
            )
    }
}

pub(super) struct ObservedBody<B>
where
    B: Body<Data = Bytes> + Send + 'static,
    B::Error: std::error::Error + Send + Sync + 'static,
{
    inner: Option<Pin<Box<B>>>,
    finalizer: Option<Finalizer>,
    observer: Option<ProtocolObserver>,
    collected: Vec<u8>,
    idle: Option<Pin<Box<Sleep>>>,
    idle_timeout: Duration,
    first_chunk: Option<Instant>,
    delivery_status: &'static str,
    drain: Option<DrainController>,
    stream_activity: Option<ActivityGuard>,
    completion: Option<BoxFuture<'static, Result<(), crate::runtime::usage_reporter::UploadError>>>,
    held_frames: VecDeque<Frame<Bytes>>,
    held_bytes: usize,
    terminal_seen: bool,
    terminal_error: Option<BoxError>,
    finished: bool,
}

impl<B> ObservedBody<B>
where
    B: Body<Data = Bytes> + Send + 'static,
    B::Error: std::error::Error + Send + Sync + 'static,
{
    #[cfg(test)]
    pub(super) fn plain(inner: B, finalizer: Finalizer, timeout: Duration) -> Self {
        let drain = finalizer.observability.drain.clone();
        Self {
            inner: Some(Box::pin(inner)),
            finalizer: Some(finalizer),
            observer: None,
            collected: Vec::new(),
            idle: Some(Box::pin(sleep(timeout))),
            idle_timeout: timeout,
            first_chunk: None,
            delivery_status: DELIVERY_COMPLETED,
            drain,
            stream_activity: None,
            completion: None,
            held_frames: VecDeque::new(),
            held_bytes: 0,
            terminal_seen: false,
            terminal_error: None,
            finished: false,
        }
    }
    pub(super) fn stream(inner: B, finalizer: Finalizer, timeout: Duration) -> Self {
        let drain = finalizer.observability.drain.clone();
        let stream_activity = drain.as_ref().map(DrainController::track_stream);
        let protocol = (!finalizer.snapshot.config.supply_reservation_id.is_empty())
            .then(|| native_text_protocol(&finalizer.usage_path))
            .flatten();
        Self {
            inner: Some(Box::pin(inner)),
            finalizer: Some(finalizer),
            observer: Some(
                protocol.map_or_else(ProtocolObserver::new, ProtocolObserver::new_native_text),
            ),
            collected: Vec::new(),
            idle: Some(Box::pin(sleep(timeout))),
            idle_timeout: timeout,
            first_chunk: None,
            delivery_status: DELIVERY_COMPLETED,
            drain,
            stream_activity,
            completion: None,
            held_frames: VecDeque::new(),
            held_bytes: 0,
            terminal_seen: false,
            terminal_error: None,
            finished: false,
        }
    }
    fn begin_finalize(&mut self, outcome: &str) {
        let Some(mut finalizer) = self.finalizer.take() else {
            return;
        };
        let first_token = self.first_chunk.map(|instant| {
            i64::try_from(
                instant
                    .duration_since(finalizer.started.monotonic)
                    .as_millis(),
            )
            .unwrap_or(i64::MAX)
        });
        let protocol = (!finalizer.snapshot.config.supply_reservation_id.is_empty())
            .then(|| native_text_protocol(&finalizer.usage_path))
            .flatten();
        let result = if let Some(observer) = &self.observer {
            ParseResult {
                family: detect_family(&finalizer.path),
                usage: observer.usage().usage.clone(),
                response_model: observer.usage().response_model.clone().unwrap_or_default(),
            }
        } else if let Some(protocol) = protocol {
            parse_native_text_body(protocol, &self.collected)
        } else {
            parse_body(detect_family(&finalizer.path), &self.collected)
        };
        let outcome = outcome.to_owned();
        let mut delivery_status = self.delivery_status;
        if !finalizer.snapshot.config.supply_reservation_id.is_empty()
            && (matches!(
                outcome.as_str(),
                "transport_error" | "idle_timeout" | "stream_interrupted"
            ) || (outcome == "success"
                && protocol.is_some_and(|protocol| {
                    !native_text_usage_complete(protocol, &result.usage)
                        || self
                            .observer
                            .as_ref()
                            .is_some_and(|observer| !observer.native_usage_ready())
                }))
                || (outcome == "upstream_error"
                    && protocol.is_some()
                    && !result.usage.is_empty()
                    && (finalizer.upstream_request_id.is_empty()
                        || self
                            .observer
                            .as_ref()
                            .is_some_and(|observer| !observer.native_failure_usage_ready()))))
        {
            finalizer = finalizer.without_usage_reconciliation();
            delivery_status = DELIVERY_UNKNOWN;
        }
        self.completion = Some(Box::pin(async move {
            finalizer
                .finish(&outcome, result, first_token, delivery_status)
                .await
        }));
        self.inner = None;
    }

    fn completed_outcome(&self) -> String {
        match self.observer.as_ref().and_then(ProtocolObserver::outcome) {
            Some(Outcome::Success) => "success".into(),
            Some(Outcome::UpstreamError) => "upstream_error".into(),
            None if self.observer.is_some() => "stream_interrupted".into(),
            None => status_label(
                self.finalizer
                    .as_ref()
                    .map_or(StatusCode::OK, |finalizer| finalizer.status),
            ),
        }
    }

    fn finalize_upstream_end(&mut self) {
        let outcome = self.completed_outcome();
        if outcome == "stream_interrupted" {
            if self.delivery_status == DELIVERY_COMPLETED {
                self.delivery_status = DELIVERY_INTERRUPTED;
            }
            self.terminal_error = Some(Box::new(StreamTerminatedWithoutSuccess));
        }
        self.begin_finalize(&outcome);
    }

    fn poll_completion(
        &mut self,
        context: &mut Context<'_>,
    ) -> Poll<Option<Result<Frame<Bytes>, BoxError>>> {
        let Some(completion) = self.completion.as_mut() else {
            return Poll::Ready(None);
        };
        match Future::poll(completion.as_mut(), context) {
            Poll::Pending => Poll::Pending,
            Poll::Ready(Ok(())) => {
                self.completion = None;
                self.finished = true;
                if let Some(error) = self.terminal_error.take() {
                    self.held_frames.clear();
                    Poll::Ready(Some(Err(error)))
                } else if let Some(frame) = self.held_frames.pop_front() {
                    Poll::Ready(Some(Ok(frame)))
                } else {
                    Poll::Ready(None)
                }
            }
            Poll::Ready(Err(error)) => {
                self.completion = None;
                self.finished = true;
                self.held_frames.clear();
                Poll::Ready(Some(Err(Box::new(UsageReportFailed(error)))))
            }
        }
    }
}

#[derive(Debug, thiserror::Error)]
#[error("Platform usage report was not acknowledged: {0}")]
struct UsageReportFailed(crate::runtime::usage_reporter::UploadError);

#[derive(Debug, thiserror::Error)]
#[error("upstream stream idle timeout")]
struct StreamIdleTimedOut;

#[derive(Debug, thiserror::Error)]
#[error("upstream stream ended without a success terminal event")]
struct StreamTerminatedWithoutSuccess;

#[derive(Debug, thiserror::Error)]
#[error("upstream stream tail exceeded inspection limit")]
struct StreamTailTooLarge;

impl<B> Body for ObservedBody<B>
where
    B: Body<Data = Bytes> + Send + 'static,
    B::Error: std::error::Error + Send + Sync + 'static,
{
    type Data = Bytes;
    type Error = BoxError;

    fn poll_frame(
        mut self: Pin<&mut Self>,
        context: &mut Context<'_>,
    ) -> Poll<Option<Result<Frame<Self::Data>, Self::Error>>> {
        let this = self.as_mut().get_mut();
        if this.completion.is_some() {
            return this.poll_completion(context);
        }
        if this.finished {
            if let Some(frame) = this.held_frames.pop_front() {
                return Poll::Ready(Some(Ok(frame)));
            }
            return Poll::Ready(None);
        }
        loop {
            let Some(inner) = this.inner.as_mut() else {
                return Poll::Ready(None);
            };
            match inner.as_mut().poll_frame(context) {
                Poll::Ready(Some(Ok(frame))) => {
                    if let Some(data) = frame.data_ref() {
                        if !data.is_empty() && this.first_chunk.is_none() {
                            this.first_chunk = Some(Instant::now());
                        }
                        if let Some(observer) = &mut this.observer {
                            observer.observe(data);
                            this.terminal_seen |= observer.outcome().is_some();
                        } else {
                            this.collected.extend_from_slice(data);
                        }
                        if !data.is_empty()
                            && let Some(idle) = &mut this.idle
                        {
                            idle.as_mut()
                                .reset(tokio::time::Instant::now() + this.idle_timeout);
                        }
                    }
                    let upstream_end = this
                        .inner
                        .as_ref()
                        .is_some_and(|inner| inner.is_end_stream());
                    if this.terminal_seen || upstream_end {
                        this.held_bytes = this
                            .held_bytes
                            .saturating_add(frame.data_ref().map_or(0, Bytes::len));
                        if this.held_bytes > MAX_HELD_STREAM_TAIL_BYTES
                            || this.held_frames.len() >= 1024
                        {
                            if this.delivery_status == DELIVERY_COMPLETED {
                                this.delivery_status = DELIVERY_INTERRUPTED;
                            }
                            this.terminal_error = Some(Box::new(StreamTailTooLarge));
                            this.begin_finalize("stream_interrupted");
                            return this.poll_completion(context);
                        }
                        this.held_frames.push_back(frame);
                        if upstream_end {
                            this.finalize_upstream_end();
                            return this.poll_completion(context);
                        }
                        continue;
                    }
                    return Poll::Ready(Some(Ok(frame)));
                }
                Poll::Ready(Some(Err(error))) => {
                    if this.delivery_status == DELIVERY_COMPLETED {
                        this.delivery_status = DELIVERY_INTERRUPTED;
                    }
                    this.terminal_error = Some(Box::new(error));
                    this.begin_finalize("transport_error");
                    return this.poll_completion(context);
                }
                Poll::Ready(None) => {
                    this.finalize_upstream_end();
                    return this.poll_completion(context);
                }
                Poll::Pending => {
                    if this
                        .idle
                        .as_mut()
                        .is_some_and(|idle| idle.as_mut().poll(context).is_ready())
                    {
                        if this.delivery_status == DELIVERY_COMPLETED {
                            this.delivery_status = DELIVERY_INTERRUPTED;
                        }
                        this.terminal_error = Some(Box::new(StreamIdleTimedOut));
                        this.begin_finalize("idle_timeout");
                        return this.poll_completion(context);
                    }
                    return Poll::Pending;
                }
            }
        }
    }
}

impl<B> Drop for ObservedBody<B>
where
    B: Body<Data = Bytes> + Send + 'static,
    B::Error: std::error::Error + Send + Sync + 'static,
{
    fn drop(&mut self) {
        if self.finished {
            return;
        }
        if let Some(completion) = self.completion.take() {
            if let Ok(runtime) = tokio::runtime::Handle::try_current() {
                let guard = self
                    .drain
                    .as_ref()
                    .map(DrainController::track_upstream_body_drain);
                runtime.spawn(async move {
                    let _guard = guard;
                    let _ = completion.await;
                });
            } else {
                tracing::error!("usage report completion lost without Tokio runtime");
            }
            return;
        }
        let Some(inner) = self.inner.take() else {
            return;
        };
        let Some(finalizer) = self.finalizer.take() else {
            return;
        };
        let idle_timeout = if self.idle_timeout.is_zero() {
            RESOURCE_RESPONSE_IDLE_TIMEOUT_FALLBACK
        } else {
            self.idle_timeout
        };
        let idle = self
            .idle
            .take()
            .or_else(|| Some(Box::pin(sleep(idle_timeout))));
        let mut drain = Self {
            inner: Some(inner),
            finalizer: Some(finalizer),
            observer: self.observer.take(),
            collected: std::mem::take(&mut self.collected),
            idle,
            idle_timeout,
            first_chunk: self.first_chunk,
            delivery_status: DELIVERY_CANCELLED_BY_CLIENT,
            drain: self.drain.clone(),
            stream_activity: self.stream_activity.take(),
            completion: None,
            held_frames: std::mem::take(&mut self.held_frames),
            held_bytes: self.held_bytes,
            terminal_seen: self.terminal_seen,
            terminal_error: None,
            finished: false,
        };
        if let Ok(runtime) = tokio::runtime::Handle::try_current() {
            let upstream_body_drain = drain
                .drain
                .as_ref()
                .map(DrainController::track_upstream_body_drain);
            runtime.spawn(async move {
                let _upstream_body_drain = upstream_body_drain;
                while let Some(Ok(_)) =
                    std::future::poll_fn(|context| Pin::new(&mut drain).poll_frame(context)).await
                {
                }
            });
        } else {
            tracing::error!(
                "upstream response could not be drained or reported without Tokio runtime"
            );
            drain.finished = true;
            drop(drain);
        }
    }
}

/// Pull-based conversion preserves downstream backpressure. The final converted
/// bytes remain private until the native stream and Platform acknowledgement finish.
pub(super) struct ConvertedStreamBody<B>
where
    B: Body<Data = Bytes> + Send + 'static,
    B::Error: std::error::Error + Send + Sync + 'static,
{
    inner: Option<Pin<Box<B>>>,
    adapter: super::protocol_adapter::StreamAdapter,
    finalizer: Option<Finalizer>,
    result: ParseResult,
    first_chunk: Option<Instant>,
    idle: Pin<Box<Sleep>>,
    idle_timeout: Duration,
    deadline: Option<Pin<Box<Sleep>>>,
    completion: Option<BoxFuture<'static, Result<(), crate::runtime::usage_reporter::UploadError>>>,
    held: Option<Bytes>,
    error: Option<BoxError>,
    terminal: bool,
    cancelled: bool,
    finished: bool,
    drain: Option<DrainController>,
    _activity: Option<ActivityGuard>,
}

impl<B> ConvertedStreamBody<B>
where
    B: Body<Data = Bytes> + Send + 'static,
    B::Error: std::error::Error + Send + Sync + 'static,
{
    pub(super) fn new(
        inner: B,
        adapter: super::protocol_adapter::StreamAdapter,
        finalizer: Finalizer,
        timeout: Duration,
    ) -> Self {
        let drain = finalizer.observability.drain.clone();
        let activity = drain.as_ref().map(DrainController::track_stream);
        let family = detect_family(&finalizer.usage_path);
        let timeout = if timeout.is_zero() {
            RESOURCE_RESPONSE_IDLE_TIMEOUT_FALLBACK
        } else {
            timeout
        };
        Self {
            inner: Some(Box::pin(inner)),
            adapter,
            finalizer: Some(finalizer),
            result: ParseResult {
                family,
                ..ParseResult::default()
            },
            first_chunk: None,
            idle: Box::pin(sleep(timeout)),
            idle_timeout: timeout,
            deadline: None,
            completion: None,
            held: None,
            error: None,
            terminal: false,
            cancelled: false,
            finished: false,
            drain,
            _activity: activity,
        }
    }

    fn fail(&mut self, error: BoxError, usage: Option<Map<String, Value>>, raw: Option<Value>) {
        let mut facts = vec![std::mem::take(&mut self.result.usage)];
        if let Some(usage) = usage {
            facts.push(usage);
        }
        if let Some(Value::Object(raw)) = raw {
            facts.push(raw);
        }
        self.result.usage = bounded_usage_facts(&facts);
        let model = self.adapter.response_model();
        if !model.is_empty() {
            self.result.response_model = model.to_owned();
        }
        self.error = Some(error);
        self.begin_finalize(false);
    }

    fn begin_finalize(&mut self, valid: bool) {
        let Some(mut finalizer) = self.finalizer.take() else {
            return;
        };
        let valid = valid && !finalizer.upstream_request_id.is_empty();
        if !valid {
            finalizer = finalizer.without_usage_reconciliation();
            self.held = None;
        }
        let first_token = self.first_chunk.map(|instant| {
            i64::try_from(
                instant
                    .duration_since(finalizer.started.monotonic)
                    .as_millis(),
            )
            .unwrap_or(i64::MAX)
        });
        let result = std::mem::take(&mut self.result);
        let delivery = if !valid {
            DELIVERY_UNKNOWN
        } else if self.error.is_some() {
            DELIVERY_INTERRUPTED
        } else if self.cancelled {
            DELIVERY_CANCELLED_BY_CLIENT
        } else {
            DELIVERY_COMPLETED
        };
        self.inner = None;
        self.completion = Some(Box::pin(async move {
            finalizer
                .finish(
                    if valid {
                        "success"
                    } else {
                        "stream_interrupted"
                    },
                    result,
                    first_token,
                    delivery,
                )
                .await
        }));
    }
}

// Only known numeric provider counters can cross the unknown-outcome boundary.
// Conflicting observations are omitted; they must not become settlement facts.
pub(super) fn bounded_usage_facts(observations: &[Map<String, Value>]) -> Map<String, Value> {
    fn merge(observations: &[&Map<String, Value>], allowed: &[&str]) -> Map<String, Value> {
        let mut result = Map::new();
        for &name in allowed {
            let mut seen: Option<i64> = None;
            let mut conflict = false;
            for fields in observations {
                if let Some(count) = fields.get(name).and_then(Value::as_i64).filter(|v| *v >= 0) {
                    if seen.is_some_and(|previous| previous != count) {
                        conflict = true;
                    }
                    seen = Some(count);
                }
            }
            if !conflict && let Some(count) = seen {
                result.insert(name.to_owned(), Value::from(count));
            }
        }
        result
    }
    let maps: Vec<_> = observations.iter().collect();
    let mut result = merge(
        &maps,
        &[
            "input_tokens",
            "output_tokens",
            "cache_read_input_tokens",
            "cache_creation_input_tokens",
            "cache_creation_input_1h_tokens",
            "prompt_tokens",
            "completion_tokens",
            "total_tokens",
        ],
    );
    for (name, allowed) in [
        (
            "cache_creation",
            &["ephemeral_5m_input_tokens", "ephemeral_1h_input_tokens"][..],
        ),
        (
            "prompt_tokens_details",
            &["cached_tokens", "cache_write_tokens"][..],
        ),
        (
            "input_tokens_details",
            &["cached_tokens", "cache_write_tokens"][..],
        ),
        ("completion_tokens_details", &["reasoning_tokens"][..]),
        ("output_tokens_details", &["reasoning_tokens"][..]),
    ] {
        let nested: Vec<_> = observations
            .iter()
            .filter_map(|fields| fields.get(name).and_then(Value::as_object))
            .collect();
        let mut fields = merge(&nested, allowed);
        if matches!(name, "prompt_tokens_details" | "input_tokens_details") {
            let ttl_observations: Vec<_> = nested
                .iter()
                .filter_map(|fields| {
                    fields
                        .get("cache_write_tokens_details")
                        .and_then(Value::as_object)
                })
                .collect();
            let ttl = merge(&ttl_observations, &["ttl_30m_tokens", "ttl_12h_tokens"]);
            if !ttl.is_empty() {
                fields.insert("cache_write_tokens_details".to_owned(), Value::Object(ttl));
            }
        }
        if !fields.is_empty() {
            result.insert(name.to_owned(), Value::Object(fields));
        }
    }
    result
}

#[derive(Debug, thiserror::Error)]
#[error("converted stream failed: {0}")]
struct ConvertedStreamError(String);

impl<B> Body for ConvertedStreamBody<B>
where
    B: Body<Data = Bytes> + Send + 'static,
    B::Error: std::error::Error + Send + Sync + 'static,
{
    type Data = Bytes;
    type Error = BoxError;
    fn poll_frame(
        mut self: Pin<&mut Self>,
        cx: &mut Context<'_>,
    ) -> Poll<Option<Result<Frame<Bytes>, BoxError>>> {
        let this = self.as_mut().get_mut();
        if this.finished {
            return Poll::Ready(None);
        }
        let mut frames_polled = 0usize;
        loop {
            if let Some(completion) = &mut this.completion {
                return match completion.as_mut().poll(cx) {
                    Poll::Pending => Poll::Pending,
                    Poll::Ready(result) => {
                        this.finished = true;
                        if let Err(error) = result {
                            Poll::Ready(Some(Err(Box::new(UsageReportFailed(error)))))
                        } else if let Some(error) = this.error.take() {
                            Poll::Ready(Some(Err(error)))
                        } else if let Some(bytes) = this.held.take() {
                            Poll::Ready(Some(Ok(Frame::data(bytes))))
                        } else {
                            Poll::Ready(None)
                        }
                    }
                };
            }
            if this
                .deadline
                .as_mut()
                .is_some_and(|deadline| deadline.as_mut().poll(cx).is_ready())
            {
                this.fail(
                    Box::new(ConvertedStreamError("drain deadline exceeded".into())),
                    None,
                    None,
                );
                continue;
            }
            let Some(inner) = &mut this.inner else {
                return Poll::Ready(None);
            };
            if frames_polled == 64 {
                cx.waker().wake_by_ref();
                return Poll::Pending;
            }
            match inner.as_mut().poll_frame(cx) {
                Poll::Ready(Some(Ok(frame))) => {
                    frames_polled += 1;
                    let Some(data) = frame.data_ref() else {
                        continue;
                    };
                    if !data.is_empty() {
                        this.first_chunk.get_or_insert_with(Instant::now);
                        this.idle
                            .as_mut()
                            .reset(tokio::time::Instant::now() + this.idle_timeout);
                    }
                    match this.adapter.push(data) {
                        Ok(chunk) => {
                            this.result.usage = chunk.native_usage;
                            if let Some(model) = chunk.response_model {
                                this.result.response_model = model;
                            }
                            if chunk.terminal {
                                this.terminal = chunk.usage_verified;
                                if !chunk.events.is_empty() {
                                    if this.held.is_some() {
                                        this.fail(
                                            Box::new(ConvertedStreamError(
                                                "multiple terminal outputs".into(),
                                            )),
                                            None,
                                            None,
                                        );
                                        continue;
                                    }
                                    this.held = Some(chunk.events);
                                }
                            } else if !chunk.events.is_empty() && !this.cancelled {
                                return Poll::Ready(Some(Ok(Frame::data(chunk.events))));
                            }
                        }
                        Err(error) => {
                            let usage = error.native_usage.clone();
                            let raw = error.observed_usage_raw.clone();
                            this.fail(Box::new(error), usage, raw);
                        }
                    }
                }
                Poll::Ready(Some(Err(error))) => this.fail(Box::new(error), None, None),
                Poll::Ready(None) => match this.adapter.finish() {
                    Ok(()) if this.terminal => {
                        if this
                            .finalizer
                            .as_ref()
                            .is_some_and(|f| f.upstream_request_id.is_empty())
                        {
                            this.error = Some(Box::new(ConvertedStreamError(
                                "upstream request identity unavailable".into(),
                            )));
                        }
                        this.begin_finalize(true);
                    }
                    Ok(()) => this.fail(
                        Box::new(ConvertedStreamError("unverified usage".into())),
                        None,
                        None,
                    ),
                    Err(error)
                        if this.terminal && error.schema_mismatch && error.usage_verified =>
                    {
                        this.held = None;
                        this.error = Some(Box::new(error));
                        this.begin_finalize(true);
                    }
                    Err(error) => {
                        let usage = error.native_usage.clone();
                        let raw = error.observed_usage_raw.clone();
                        this.fail(Box::new(error), usage, raw);
                    }
                },
                Poll::Pending => {
                    if this.idle.as_mut().poll(cx).is_ready() {
                        this.fail(Box::new(StreamIdleTimedOut), None, None);
                        continue;
                    }
                    return Poll::Pending;
                }
            }
        }
    }
}

impl<B> Drop for ConvertedStreamBody<B>
where
    B: Body<Data = Bytes> + Send + 'static,
    B::Error: std::error::Error + Send + Sync + 'static,
{
    fn drop(&mut self) {
        if self.finished {
            return;
        }
        // The owner is moved into a detached task by a wrapper below; this
        // fallback handles cancellation after finalization began.
        if let Some(completion) = self.completion.take()
            && let Ok(runtime) = tokio::runtime::Handle::try_current()
        {
            let guard = self
                .drain
                .as_ref()
                .map(DrainController::track_upstream_body_drain);
            runtime.spawn(async move {
                let _guard = guard;
                let _ = completion.await;
            });
        }
    }
}

pub(super) struct ConvertedStreamOwner<B>
where
    B: Body<Data = Bytes> + Send + 'static,
    B::Error: std::error::Error + Send + Sync + 'static,
{
    inner: Option<ConvertedStreamBody<B>>,
}
impl<B> ConvertedStreamOwner<B>
where
    B: Body<Data = Bytes> + Send + 'static,
    B::Error: std::error::Error + Send + Sync + 'static,
{
    pub(super) fn new(inner: ConvertedStreamBody<B>) -> Self {
        Self { inner: Some(inner) }
    }
}
impl<B> Body for ConvertedStreamOwner<B>
where
    B: Body<Data = Bytes> + Send + 'static,
    B::Error: std::error::Error + Send + Sync + 'static,
{
    type Data = Bytes;
    type Error = BoxError;
    fn poll_frame(
        mut self: Pin<&mut Self>,
        cx: &mut Context<'_>,
    ) -> Poll<Option<Result<Frame<Bytes>, BoxError>>> {
        Pin::new(self.inner.as_mut().expect("body owner retains inner")).poll_frame(cx)
    }
}
impl<B> Drop for ConvertedStreamOwner<B>
where
    B: Body<Data = Bytes> + Send + 'static,
    B::Error: std::error::Error + Send + Sync + 'static,
{
    fn drop(&mut self) {
        let Some(mut inner) = self.inner.take() else {
            return;
        };
        if inner.finished {
            return;
        }
        if let Ok(runtime) = tokio::runtime::Handle::try_current() {
            inner.cancelled = true;
            inner.deadline = Some(Box::pin(sleep(CONVERTED_DRAIN_TIMEOUT)));
            let guard = inner
                .drain
                .as_ref()
                .map(DrainController::track_upstream_body_drain);
            runtime.spawn(async move {
                let _guard = guard;
                while let Some(Ok(_)) =
                    std::future::poll_fn(|cx| Pin::new(&mut inner).poll_frame(cx)).await
                {
                }
            });
        }
    }
}

#[cfg(test)]
mod request_lifecycle_tests {
    use std::{
        io::{self, Write},
        sync::{Arc, Mutex},
    };

    use http_body_util::{BodyExt, Full};
    use prometheus_client::registry::Registry;
    use tracing_subscriber::fmt::MakeWriter;

    use super::*;

    #[derive(Clone, Default)]
    struct Capture(Arc<Mutex<Vec<u8>>>);

    struct CaptureWriter(Arc<Mutex<Vec<u8>>>);

    struct FailedBody;

    struct QueuedTestBody(VecDeque<Result<Frame<Bytes>, io::Error>>);

    struct PanickingEndBody(bool);

    struct HttpStreamBody {
        chunks: VecDeque<Bytes>,
        remain_open: bool,
    }

    impl Body for FailedBody {
        type Data = Bytes;
        type Error = io::Error;

        fn poll_frame(
            self: Pin<&mut Self>,
            _context: &mut Context<'_>,
        ) -> Poll<Option<Result<Frame<Self::Data>, Self::Error>>> {
            Poll::Ready(Some(Err(io::Error::other("body failed"))))
        }
    }

    impl Body for QueuedTestBody {
        type Data = Bytes;
        type Error = io::Error;

        fn poll_frame(
            mut self: Pin<&mut Self>,
            _context: &mut Context<'_>,
        ) -> Poll<Option<Result<Frame<Self::Data>, Self::Error>>> {
            Poll::Ready(self.0.pop_front())
        }

        fn is_end_stream(&self) -> bool {
            self.0.is_empty()
        }

        fn size_hint(&self) -> hyper::body::SizeHint {
            let remaining = self
                .0
                .iter()
                .filter_map(|frame| frame.as_ref().ok()?.data_ref())
                .map(|bytes| bytes.len() as u64)
                .sum();
            hyper::body::SizeHint::with_exact(remaining)
        }
    }

    impl Body for PanickingEndBody {
        type Data = Bytes;
        type Error = io::Error;

        fn poll_frame(
            mut self: Pin<&mut Self>,
            _context: &mut Context<'_>,
        ) -> Poll<Option<Result<Frame<Self::Data>, Self::Error>>> {
            if self.0 {
                Poll::Ready(Some(Err(io::Error::other("body failed"))))
            } else {
                self.0 = true;
                Poll::Ready(Some(Ok(Frame::data(Bytes::from_static(b"data")))))
            }
        }

        fn is_end_stream(&self) -> bool {
            panic!("injected end-of-stream panic")
        }
    }

    impl Body for HttpStreamBody {
        type Data = Bytes;
        type Error = io::Error;

        fn poll_frame(
            mut self: Pin<&mut Self>,
            _context: &mut Context<'_>,
        ) -> Poll<Option<Result<Frame<Self::Data>, Self::Error>>> {
            match self.chunks.pop_front() {
                Some(bytes) => Poll::Ready(Some(Ok(Frame::data(bytes)))),
                None if self.remain_open => Poll::Pending,
                None => Poll::Ready(None),
            }
        }
    }

    fn logged_events(capture: &Capture) -> Vec<Value> {
        String::from_utf8(capture.0.lock().unwrap().clone())
            .unwrap()
            .lines()
            .map(|line| serde_json::from_str(line).unwrap())
            .collect()
    }

    fn test_body<B: Body<Data = Bytes>>(
        inner: B,
        metrics: Arc<GatewayMetrics>,
    ) -> RequestMetricsBody<B> {
        RequestMetricsBody::new(
            inner,
            metrics,
            "POST".into(),
            "/v1/chat/completions".into(),
            StatusCode::OK,
            0,
            Instant::now(),
            RequestLogContext::new(
                "request-lifecycle-test".into(),
                String::new(),
                StatusCode::OK,
                Instant::now(),
            ),
        )
    }

    fn assert_one_request(registry: &Registry) {
        let mut text = String::new();
        prometheus_client::encoding::text::encode(&mut text, registry).unwrap();
        assert!(text.contains("tclaw_gateway_requests_total{method=\"POST\",path=\"/v1/chat/completions\",code=\"200\"} 1"));
    }

    #[tokio::test(flavor = "current_thread")]
    async fn last_fixed_length_frame_and_empty_body_complete_once() {
        let capture = Capture::default();
        let subscriber = tracing_subscriber::fmt()
            .json()
            .with_writer(capture.clone())
            .finish();
        let _guard = tracing::subscriber::set_default(subscriber);

        let mut registry = Registry::default();
        let metrics = Arc::new(GatewayMetrics::register(&mut registry));
        let inner = Full::new(Bytes::from_static(b"ok"))
            .map_err(|never: std::convert::Infallible| -> BoxError { match never {} })
            .boxed_unsync();
        let shield = PanicShieldBody::new(inner, metrics.clone(), "request-test".into());
        let mut body = test_body(shield, metrics);
        let frame = body.frame().await.unwrap().unwrap();
        assert_eq!(frame.into_data().unwrap(), Bytes::from_static(b"ok"));
        drop(body);
        let events = logged_events(&capture);
        assert_eq!(events.len(), 1);
        assert_eq!(events[0]["fields"]["body_outcome"], "completed");
        assert_eq!(events[0]["fields"]["response_bytes"], 2);
        assert_one_request(&registry);

        let mut empty_registry = Registry::default();
        let empty_metrics = Arc::new(GatewayMetrics::register(&mut empty_registry));
        let inner = Full::new(Bytes::new())
            .map_err(|never: std::convert::Infallible| -> BoxError { match never {} })
            .boxed_unsync();
        let shield = PanicShieldBody::new(inner, empty_metrics.clone(), "request-empty".into());
        drop(test_body(shield, empty_metrics));
        let events = logged_events(&capture);
        assert_eq!(events.len(), 2);
        assert_eq!(events[1]["fields"]["body_outcome"], "completed");
        assert_eq!(events[1]["fields"]["response_bytes"], 0);
        assert_one_request(&empty_registry);
    }

    #[tokio::test(flavor = "current_thread")]
    async fn zero_remaining_bytes_do_not_hide_a_pending_error() {
        let capture = Capture::default();
        let subscriber = tracing_subscriber::fmt()
            .json()
            .with_writer(capture.clone())
            .finish();
        let _guard = tracing::subscriber::set_default(subscriber);

        let mut failed_registry = Registry::default();
        let failed_metrics = Arc::new(GatewayMetrics::register(&mut failed_registry));
        let inner = QueuedTestBody(VecDeque::from([
            Ok(Frame::data(Bytes::from_static(b"first"))),
            Err(io::Error::other("body failed after data")),
        ]));
        let mut body = test_body(inner, failed_metrics);
        assert_eq!(
            body.frame().await.unwrap().unwrap().into_data().unwrap(),
            "first"
        );
        assert_eq!(body.inner.size_hint().exact(), Some(0));
        assert!(logged_events(&capture).is_empty());
        assert!(body.frame().await.unwrap().is_err());
        drop(body);
        let events = logged_events(&capture);
        assert_eq!(events.len(), 1);
        assert_eq!(events[0]["fields"]["body_outcome"], "failed");
        assert_eq!(events[0]["fields"]["response_bytes"], 5);
        assert_one_request(&failed_registry);
    }

    #[tokio::test(flavor = "current_thread")]
    async fn panicking_end_stream_probe_does_not_hide_a_body_failure() {
        let capture = Capture::default();
        let subscriber = tracing_subscriber::fmt()
            .json()
            .with_writer(capture.clone())
            .finish();
        let _guard = tracing::subscriber::set_default(subscriber);
        let mut registry = Registry::default();
        let metrics = Arc::new(GatewayMetrics::register(&mut registry));
        let inner = PanickingEndBody(false)
            .map_err(|error| -> BoxError { Box::new(error) })
            .boxed_unsync();
        let shield = PanicShieldBody::new(inner, metrics.clone(), "request-panic".into());
        let mut body = test_body(shield, metrics);
        assert!(body.frame().await.unwrap().is_ok());
        assert_eq!(logged_events(&capture).len(), 2);
        assert!(body.frame().await.unwrap().is_err());
        drop(body);
        let events = logged_events(&capture);
        assert_eq!(events.len(), 3);
        assert_eq!(events[0]["target"], "gateway.runtime.panic");
        assert_eq!(events[1]["target"], "gateway.runtime.panic");
        assert_eq!(events[2]["fields"]["body_outcome"], "failed");
        assert_one_request(&registry);
    }

    #[tokio::test(flavor = "current_thread")]
    async fn trailers_must_be_consumed_before_completion() {
        let capture = Capture::default();
        let subscriber = tracing_subscriber::fmt()
            .json()
            .with_writer(capture.clone())
            .finish();
        let _guard = tracing::subscriber::set_default(subscriber);

        for complete in [false, true] {
            let mut registry = Registry::default();
            let metrics = Arc::new(GatewayMetrics::register(&mut registry));
            let mut trailers = hyper::HeaderMap::new();
            trailers.insert("x-test-trailer", "done".parse().unwrap());
            let inner = QueuedTestBody(VecDeque::from([
                Ok(Frame::data(Bytes::from_static(b"data"))),
                Ok(Frame::trailers(trailers)),
            ]));
            let mut body = test_body(inner, metrics);
            assert!(body.frame().await.unwrap().unwrap().is_data());
            assert_eq!(logged_events(&capture).len(), usize::from(complete));
            if complete {
                assert!(body.frame().await.unwrap().unwrap().is_trailers());
            }
            drop(body);
            let events = logged_events(&capture);
            let event = events.last().unwrap();
            assert_eq!(
                event["fields"]["body_outcome"],
                if complete { "completed" } else { "cancelled" }
            );
            assert_eq!(event["fields"]["response_bytes"], 4);
            assert_one_request(&registry);
        }
    }

    #[tokio::test(flavor = "current_thread")]
    async fn http_fixed_chunked_empty_and_client_disconnect_lifecycles() {
        use std::convert::Infallible;

        use hyper::{Request, header::CONTENT_LENGTH, server::conn::http1, service::service_fn};
        use hyper_util::rt::TokioIo;
        use tokio::io::{AsyncReadExt, AsyncWriteExt};
        use tokio::net::{TcpListener, TcpStream};

        for case in ["fixed", "chunked", "empty", "disconnect"] {
            let capture = Capture::default();
            let subscriber = tracing_subscriber::fmt()
                .json()
                .with_writer(capture.clone())
                .finish();
            let _guard = tracing::subscriber::set_default(subscriber);
            let mut registry = Registry::default();
            let metrics = Arc::new(GatewayMetrics::register(&mut registry));
            let inner: GatewayBody = match case {
                "fixed" => Full::new(Bytes::from_static(b"ok"))
                    .map_err(|never: Infallible| -> BoxError { match never {} })
                    .boxed_unsync(),
                "empty" => Full::new(Bytes::new())
                    .map_err(|never: Infallible| -> BoxError { match never {} })
                    .boxed_unsync(),
                _ => HttpStreamBody {
                    chunks: if case == "disconnect" {
                        VecDeque::from([Bytes::from_static(b"first")])
                    } else {
                        VecDeque::from([
                            Bytes::from_static(b"first"),
                            Bytes::from_static(b"second"),
                        ])
                    },
                    remain_open: case == "disconnect",
                }
                .map_err(|error| -> BoxError { Box::new(error) })
                .boxed_unsync(),
            };
            let shield = PanicShieldBody::new(inner, metrics.clone(), "request-http".into());
            let body = test_body(shield, metrics).boxed_unsync();
            let body = Arc::new(Mutex::new(Some(body)));
            let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
            let address = listener.local_addr().unwrap();
            let server = tokio::spawn(async move {
                let (stream, _) = listener.accept().await.unwrap();
                let service = service_fn(move |_request: Request<hyper::body::Incoming>| {
                    let body = body.lock().unwrap().take().unwrap();
                    let mut builder = Response::builder().status(StatusCode::OK);
                    if case == "fixed" {
                        builder = builder.header(CONTENT_LENGTH, "2");
                    } else if case == "empty" {
                        builder = builder.header(CONTENT_LENGTH, "0");
                    }
                    async move { Ok::<_, Infallible>(builder.body(body).unwrap()) }
                });
                http1::Builder::new()
                    .serve_connection(TokioIo::new(stream), service)
                    .await
            });
            let mut client = TcpStream::connect(address).await.unwrap();
            client
                .write_all(b"GET / HTTP/1.1\r\nhost: localhost\r\nconnection: close\r\n\r\n")
                .await
                .unwrap();
            let mut wire = Vec::new();
            if case == "disconnect" {
                tokio::time::timeout(Duration::from_secs(2), async {
                    while !wire.windows(5).any(|window| window == b"first") {
                        let mut buf = [0; 1024];
                        let count = client.read(&mut buf).await.unwrap();
                        assert_ne!(count, 0);
                        wire.extend_from_slice(&buf[..count]);
                    }
                })
                .await
                .expect("first response chunk");
                drop(client);
            } else {
                tokio::time::timeout(Duration::from_secs(2), client.read_to_end(&mut wire))
                    .await
                    .expect("response completes")
                    .unwrap();
            }
            let result = tokio::time::timeout(Duration::from_secs(2), server)
                .await
                .expect("server completes")
                .unwrap();
            if case != "disconnect" {
                result.unwrap();
            }
            let wire = String::from_utf8(wire).unwrap();
            assert!(wire.starts_with("HTTP/1.1 200"), "{case}: {wire}");
            match case {
                "fixed" => assert!(wire.ends_with("\r\n\r\nok")),
                "empty" => assert!(wire.ends_with("\r\n\r\n")),
                "chunked" => {
                    assert!(
                        wire.to_ascii_lowercase()
                            .contains("transfer-encoding: chunked")
                    );
                    assert!(wire.contains("first"));
                    assert!(wire.contains("second"));
                    assert!(wire.ends_with("0\r\n\r\n"));
                }
                _ => assert!(wire.contains("first")),
            }
            let events = logged_events(&capture);
            assert_eq!(events.len(), 1, "{case}: {events:?}");
            let expected = if case == "disconnect" {
                "cancelled"
            } else {
                "completed"
            };
            assert_eq!(events[0]["fields"]["body_outcome"], expected, "{case}");
            let expected_bytes = match case {
                "fixed" => 2,
                "empty" => 0,
                "disconnect" => 5,
                _ => 11,
            };
            assert_eq!(
                events[0]["fields"]["response_bytes"], expected_bytes,
                "{case}"
            );
            assert_one_request(&registry);
        }
    }

    impl<'writer> MakeWriter<'writer> for Capture {
        type Writer = CaptureWriter;

        fn make_writer(&'writer self) -> Self::Writer {
            CaptureWriter(Arc::clone(&self.0))
        }
    }

    impl Write for CaptureWriter {
        fn write(&mut self, bytes: &[u8]) -> io::Result<usize> {
            self.0.lock().unwrap().extend_from_slice(bytes);
            Ok(bytes.len())
        }

        fn flush(&mut self) -> io::Result<()> {
            Ok(())
        }
    }

    #[tokio::test(flavor = "current_thread")]
    async fn request_logs_headers_before_completed_body_terminal() {
        let capture = Capture::default();
        let subscriber = tracing_subscriber::fmt()
            .json()
            .with_writer(capture.clone())
            .finish();
        let _guard = tracing::subscriber::set_default(subscriber);

        let lifecycle = RequestLogContext::new(
            "request-lifecycle".into(),
            "trace-lifecycle".into(),
            StatusCode::OK,
            Instant::now(),
        );
        lifecycle.headers_ready();
        let mut registry = Registry::default();
        let metrics = Arc::new(GatewayMetrics::register(&mut registry));
        RequestMetricsBody::new(
            Full::new(Bytes::from_static(b"ok")),
            metrics,
            "GET".into(),
            "/health".into(),
            StatusCode::OK,
            0,
            Instant::now(),
            lifecycle,
        )
        .collect()
        .await
        .expect("body completes");

        let logs = String::from_utf8(capture.0.lock().unwrap().clone()).unwrap();
        let events = logs
            .lines()
            .map(|line| serde_json::from_str::<Value>(line).unwrap())
            .collect::<Vec<_>>();
        assert_eq!(events.len(), 2);
        assert_eq!(
            events[0]["fields"]["message"],
            "gateway response headers ready"
        );
        assert_eq!(
            events[1]["fields"]["message"],
            "gateway response body completed"
        );
        assert_eq!(events[1]["fields"]["body_outcome"], "completed");
        assert_eq!(events[1]["fields"]["response_bytes"], 2);
    }

    #[tokio::test(flavor = "current_thread")]
    async fn dropping_unconsumed_response_logs_cancelled_body_terminal() {
        let capture = Capture::default();
        let subscriber = tracing_subscriber::fmt()
            .json()
            .with_writer(capture.clone())
            .finish();
        let _guard = tracing::subscriber::set_default(subscriber);

        let lifecycle = RequestLogContext::new(
            "request-cancelled".into(),
            String::new(),
            StatusCode::OK,
            Instant::now(),
        );
        lifecycle.headers_ready();
        let mut registry = Registry::default();
        let metrics = Arc::new(GatewayMetrics::register(&mut registry));
        let body = RequestMetricsBody::new(
            Full::new(Bytes::from_static(b"unread")),
            metrics,
            "POST".into(),
            "/v1/chat/completions".into(),
            StatusCode::OK,
            0,
            Instant::now(),
            lifecycle,
        );
        drop(body);

        let logs = String::from_utf8(capture.0.lock().unwrap().clone()).unwrap();
        let events = logs
            .lines()
            .map(|line| serde_json::from_str::<Value>(line).unwrap())
            .collect::<Vec<_>>();
        assert_eq!(events.len(), 2);
        assert_eq!(
            events[1]["fields"]["message"],
            "gateway response body cancelled"
        );
        assert_eq!(events[1]["fields"]["body_outcome"], "cancelled");
        assert_eq!(events[1]["fields"]["status_code"], 200);
    }

    #[tokio::test(flavor = "current_thread")]
    async fn body_read_error_logs_failed_terminal_even_when_headers_are_200() {
        let capture = Capture::default();
        let subscriber = tracing_subscriber::fmt()
            .json()
            .with_writer(capture.clone())
            .finish();
        let _guard = tracing::subscriber::set_default(subscriber);

        let lifecycle = RequestLogContext::new(
            "request-failed".into(),
            String::new(),
            StatusCode::OK,
            Instant::now(),
        );
        lifecycle.headers_ready();
        let mut registry = Registry::default();
        let metrics = Arc::new(GatewayMetrics::register(&mut registry));
        let result = RequestMetricsBody::new(
            FailedBody,
            metrics,
            "POST".into(),
            "/v1/chat/completions".into(),
            StatusCode::OK,
            0,
            Instant::now(),
            lifecycle,
        )
        .collect()
        .await;
        assert!(result.is_err());

        let logs = String::from_utf8(capture.0.lock().unwrap().clone()).unwrap();
        let events = logs
            .lines()
            .map(|line| serde_json::from_str::<Value>(line).unwrap())
            .collect::<Vec<_>>();
        assert_eq!(events.len(), 2);
        assert_eq!(
            events[1]["fields"]["message"],
            "gateway response body failed"
        );
        assert_eq!(events[1]["fields"]["body_outcome"], "failed");
        assert_eq!(events[1]["fields"]["status_code"], 200);
    }
}
