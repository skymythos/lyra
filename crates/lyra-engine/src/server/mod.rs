//! Lyra's independent HTTP boundary; three protocols and private execution share one Engine.
#![forbid(unsafe_code)]
mod affinity;
mod body;
mod canonical;
mod definitions;
mod drain;
mod input;
mod prepare;
mod private;
mod projection;
mod request_logging;
mod stream;
mod stream_projection;
mod strict_json;
mod wire;

use self::{drain::Guard, request_logging::RequestLog, stream::Stream, wire::*};
use crate::{
    adapters::platform::Reporter,
    engine::{AttemptStatus, Engine, EngineError, RunContext, RunOutcome, RunRequest},
};
use axum::{
    Json, Router,
    body::{Body, to_bytes},
    extract::{Request, State},
    http::{HeaderValue, StatusCode},
    response::{IntoResponse, Response},
    routing::{get, post},
};
pub use drain::DrainState;
use serde_json::{Value, json};
use std::sync::Arc;

/// Gateway context accepts only protocols supported by Engine atomic calls; media tasks must remain at the media entry point.
/// The return value constrains both producer projection and consumer validation so new catalog protocols cannot break existing Lyra requests.
pub fn supports_context_protocol(protocol: &str) -> bool {
    wire::valid_protocol(protocol)
        || matches!(protocol, "gemini_generate_content" | "openai_embeddings")
}

/// The process assembles the runner, service token, and reporter; execution routes are not mounted without runner/token.
#[derive(Clone)]
pub struct Options {
    pub runner: Option<Arc<Engine>>,
    pub service_token: String,
    pub reporter: Option<Arc<Reporter>>,
    pub drain: Arc<DrainState>,
}
/// Until the response body takes over, the waiter cancels disconnected clients while the execution task retains the drain lease.
struct CancelOnDrop(Option<tokio_util::sync::CancellationToken>);
impl CancelOnDrop {
    fn new(cancel: tokio_util::sync::CancellationToken) -> Self {
        Self(Some(cancel))
    }
    fn disarm(&mut self) {
        self.0.take();
    }
}
impl Drop for CancelOnDrop {
    fn drop(&mut self) {
        if let Some(cancel) = self.0.take() {
            cancel.cancel();
        }
    }
}
impl Default for Options {
    fn default() -> Self {
        Self {
            runner: None,
            service_token: String::new(),
            reporter: None,
            drain: Arc::new(DrainState::default()),
        }
    }
}
/// Create the same routes as Go NewHandler without starting a network listener.
pub fn router(options: Options) -> Router {
    let mut router = Router::new()
        .route("/health", get(health))
        .route("/ready", get(ready))
        .route("/internal/drain/status", get(control))
        .route("/internal/drain/detach", post(control))
        .route("/internal/drain/abort", post(control));
    if options.runner.is_some() && !options.service_token.is_empty() {
        router = router
            .route("/internal/v1/executions:run", post(execute))
            .route("/v1/chat/completions", post(execute))
            .route("/v1/responses", post(execute))
            .route("/v1/messages", post(execute));
    }
    router
        .fallback(not_found)
        .method_not_allowed_fallback(method_not_allowed)
        .with_state(Arc::new(options))
}
async fn health() -> Json<Value> {
    Json(json!({"service":"lyra-engine","status":"ok"}))
}
async fn ready(State(options): State<Arc<Options>>) -> Response {
    let ready = options.runner.is_some()
        && !options.service_token.is_empty()
        && options.reporter.as_ref().is_some_and(|r| r.storage_ready())
        && !options.drain.detached();
    (
        if ready {
            StatusCode::OK
        } else {
            StatusCode::SERVICE_UNAVAILABLE
        },
        Json(json!({"service":"lyra-engine","status":if ready {"ready"} else {"not_ready"}})),
    )
        .into_response()
}
async fn control(State(options): State<Arc<Options>>, request: Request) -> Response {
    if !valid_bearer(request.headers(), &options.service_token) {
        return private_error(StatusCode::UNAUTHORIZED, "unauthorized");
    }
    match request.uri().path() {
        "/internal/drain/detach" => options.drain.detach(),
        "/internal/drain/abort" => options.drain.abort(),
        _ => {}
    }
    Json(options.drain.status(options.reporter.as_deref())).into_response()
}
async fn execute(State(options): State<Arc<Options>>, request: Request) -> Response {
    let path = request.uri().path().to_owned();
    let headers = request.headers().clone();
    let log = RequestLog::new(&path, &headers);
    let guard = match options.drain.enter(options.reporter.as_deref()) {
        Ok(v) => Arc::new(v),
        Err(code) => {
            log.finish(StatusCode::SERVICE_UNAVAILABLE.as_u16(), 0, "completed");
            return private_error(StatusCode::SERVICE_UNAVAILABLE, code);
        }
    };
    let public = path != "/internal/v1/executions:run";
    if !valid_bearer(&headers, &options.service_token) {
        log.finish(StatusCode::UNAUTHORIZED.as_u16(), 0, "completed");
        return boundary_error(&path, public, StatusCode::UNAUTHORIZED, "unauthorized");
    }
    if !public && header(&headers, "x-lyra-delegation").is_empty() {
        log.finish(StatusCode::BAD_REQUEST.as_u16(), 0, "completed");
        return private_error(StatusCode::BAD_REQUEST, "delegation_required");
    }
    let context = if public {
        match prepare::decode_context(header(&headers, "x-gateway-provider-context")) {
            Ok(v) => v,
            Err(_) => {
                log.finish(StatusCode::BAD_REQUEST.as_u16(), 0, "completed");
                return public_error(&path, StatusCode::BAD_REQUEST, "invalid_provider_context");
            }
        }
    } else {
        Value::Null
    };
    if public {
        log.bind(text(&context, "request_id"), text(&context, "workspace_id"));
    }
    let bytes = match to_bytes(
        request.into_body(),
        if public {
            PUBLIC_BODY_BYTES
        } else {
            PRIVATE_BODY_BYTES
        },
    )
    .await
    {
        Ok(v) => v,
        Err(_) => {
            log.finish(StatusCode::BAD_REQUEST.as_u16(), 0, "completed");
            return boundary_error(&path, public, StatusCode::BAD_REQUEST, "invalid_request");
        }
    };
    let value = match strict_json::parse(&bytes) {
        Ok(v) => v,
        Err(_) => {
            log.finish(StatusCode::BAD_REQUEST.as_u16(), 0, "completed");
            return boundary_error(&path, public, StatusCode::BAD_REQUEST, "invalid_request");
        }
    };
    let response = if public {
        execute_public(
            options,
            &path,
            &headers,
            context,
            value,
            (guard.clone(), log.clone()),
        )
        .await
    } else {
        execute_private(
            options,
            &headers,
            value,
            (guard.clone(), log.clone(), native_length(&bytes)),
        )
        .await
    };
    if header(response.headers(), "content-type") == "text/event-stream" {
        return response;
    }
    body::logged(response, guard, log)
}
pub struct LocalContext(Value);

impl LocalContext {
    pub fn from_json(bytes: &[u8]) -> Option<Self> {
        prepare::decode_context_json(bytes).ok().map(Self)
    }
}

pub async fn execute_local(
    options: Arc<Options>,
    path: &str,
    headers: axum::http::HeaderMap,
    context: LocalContext,
    bytes: &[u8],
) -> Response {
    if !matches!(
        path,
        "/v1/chat/completions" | "/v1/responses" | "/v1/messages"
    ) {
        return not_found().await;
    }
    let log = RequestLog::new(path, &headers);
    let guard = match options.drain.enter(options.reporter.as_deref()) {
        Ok(guard) => Arc::new(guard),
        Err(code) => {
            log.finish(StatusCode::SERVICE_UNAVAILABLE.as_u16(), 0, "completed");
            return private_error(StatusCode::SERVICE_UNAVAILABLE, code);
        }
    };
    let context = context.0;
    log.bind(text(&context, "request_id"), text(&context, "workspace_id"));
    let value = match (bytes.len() <= PUBLIC_BODY_BYTES)
        .then(|| strict_json::parse(bytes).ok())
        .flatten()
    {
        Some(value) => value,
        None => {
            log.finish(StatusCode::BAD_REQUEST.as_u16(), 0, "completed");
            return public_error(path, StatusCode::BAD_REQUEST, "invalid_request");
        }
    };
    let response = execute_public(
        options,
        path,
        &headers,
        context,
        value,
        (guard.clone(), log.clone()),
    )
    .await;
    if header(response.headers(), "content-type") == "text/event-stream" {
        return response;
    }
    body::logged(response, guard, log)
}

fn boundary_error(path: &str, public: bool, status: StatusCode, code: &str) -> Response {
    if public {
        public_error(path, status, code)
    } else {
        private_error(status, code)
    }
}
async fn execute_private(
    options: Arc<Options>,
    headers: &axum::http::HeaderMap,
    value: Value,
    state: (Arc<Guard>, RequestLog, usize),
) -> Response {
    let (guard, log, native_length) = state;
    if !private::strict_nested(&value) {
        return private_error(StatusCode::BAD_REQUEST, "invalid_request");
    }
    let id = if header(headers, "x-request-id").trim().is_empty() {
        text(&value, "parent_request_id")
    } else {
        header(headers, "x-request-id").trim()
    }
    .to_owned();
    log.bind(text(&value, "parent_request_id"), "");
    let value = match private::prepare(value, headers) {
        Ok(v) => v,
        Err(code) => {
            return with_request_id(private_error(StatusCode::BAD_REQUEST, code), &id);
        }
    };
    let mut request = match serde_json::from_value::<RunRequest>(value) {
        Ok(v) => v,
        Err(_) => {
            return with_request_id(
                private_error(StatusCode::BAD_REQUEST, "invalid_request"),
                &id,
            );
        }
    };
    request.native_request_bytes = native_length;
    let ctx = RunContext {
        cancel: guard.cancel.clone(),
        ..RunContext::default()
    };
    if accepts_stream(header(headers, "accept")) {
        let (stream, receiver) = Stream::new("", "", guard.cancel.clone(), true);
        let mut request = request;
        let mut ctx = ctx;
        stream.attach(&mut ctx, &mut request);
        let task_guard = guard.clone();
        let body_log = log.clone();
        let task = tokio::spawn(async move {
            let _guard = task_guard;
            stream
                .supervise(&log, async {
                    run_private_stream(options, ctx, request, stream.clone(), log.clone()).await;
                    Response::new(Body::empty())
                })
                .await
        });
        return with_request_id(
            Stream::response(receiver, guard, false, body_log, false, task),
            &id,
        );
    }
    let mut client = CancelOnDrop::new(guard.cancel.clone());
    let task = tokio::spawn(async move {
        let _guard = guard;
        let outcome = run(&options, ctx, request).await;
        log.execution(&outcome);
        private_result(&outcome)
    });
    let response = task
        .await
        .unwrap_or_else(|_| private_error(StatusCode::BAD_GATEWAY, "execution_failed"));
    client.disarm();
    with_request_id(response, &id)
}
fn with_request_id(mut response: Response, id: &str) -> Response {
    if let Ok(id) = HeaderValue::from_str(id) {
        response.headers_mut().insert("x-request-id", id);
    }
    response
}
async fn run(options: &Options, ctx: RunContext, request: RunRequest) -> RunOutcome {
    match &options.runner {
        Some(engine) => engine.run(ctx, request).await,
        None => RunOutcome {
            error: Some(EngineError::Internal("runner_unavailable".into())),
            ..RunOutcome::default()
        },
    }
}
fn private_result(outcome: &RunOutcome) -> Response {
    if let Some(error) = &outcome.error {
        if matches!(error, EngineError::AttemptBudgetExceeded)
            && outcome.result.execution.id.is_empty()
        {
            return private_error(StatusCode::BAD_REQUEST, "invalid_request");
        }
        let status = projection::error_status(error);
        let code = projection::error_code(error);
        if matches!(error, EngineError::InvalidRequest) {
            return private_error(status, code);
        }
        let mut value = json!({"version":1,"error":{"code":code}});
        if !outcome.result.execution.id.is_empty() {
            value["execution"] = projection::snapshot(&outcome.result.execution);
        }
        return (status, Json(value)).into_response();
    }
    Json(projection::result(&outcome.result)).into_response()
}
async fn run_private_stream(
    options: Arc<Options>,
    ctx: RunContext,
    request: RunRequest,
    stream: Stream,
    log: RequestLog,
) {
    let outcome = run(&options, ctx, request).await;
    log.execution(&outcome);
    let result = stream.with(|s| {
        if let Some(error) = &outcome.error {
            s.stream_error(projection::error_code(error), &outcome.result.execution)
        } else {
            s.finish(&outcome.result, &Value::Null, "")
        }
    });
    if result.is_err() || result.is_ok_and(|v| v.is_err()) {
        log.fail("response_write_failed");
    }
}
async fn execute_public(
    options: Arc<Options>,
    path: &str,
    headers: &axum::http::HeaderMap,
    context: Value,
    value: Value,
    state: (Arc<Guard>, RequestLog),
) -> Response {
    let (guard, log) = state;
    let capture_enabled = options
        .runner
        .as_ref()
        .is_some_and(|runner| runner.content_capture_enabled());
    let mut prepared = match prepare::prepare(path, headers, &context, value, capture_enabled) {
        Ok(v) => v,
        Err(code) => {
            return public_error(
                path,
                StatusCode::BAD_REQUEST,
                match code {
                    "invalid_request" => "lyra_input_unsupported",
                    "lyra_cost_cap_unsupported" => code,
                    _ => "lyra_model_unavailable",
                },
            );
        }
    };
    let members = match negotiate_members(headers, &prepared) {
        Ok(v) => v,
        Err(code) => {
            return public_error(path, StatusCode::BAD_REQUEST, code);
        }
    };
    let ctx = RunContext {
        cancel: guard.cancel.clone(),
        ..RunContext::default()
    }
    .with_timeout(prepared.timeout);
    if prepared.stream {
        let (stream, receiver) = Stream::new(path, &prepared.model, guard.cancel.clone(), false);
        let (admitted, admission) = tokio::sync::oneshot::channel();
        let mut ctx = ctx;
        let native = crate::engine::validate_native_tool_request(
            &prepared.run.public_protocol,
            &prepared.run.native_request,
        )
        .is_ok_and(|v| v.tools || v.has_tool_history);
        let _ = stream.with(|s| {
            s.admission = Some(admitted);
            s.members = members;
            s.collaboration = prepared.run.plan.composition_mode;
            s.progress = header(headers, "x-lyra-progress") == "1";
            s.native_final = native;
        });
        prepared.run.member_output = members;
        if prepared.run.plan.composition_mode && (!native || members) {
            prepared.run.output_version = 2;
        }
        stream.attach(&mut ctx, &mut prepared.run);
        if native && !members {
            prepared.run.on_output = None;
        }
        let task_guard = guard.clone();
        let body_log = log.clone();
        let owned_path = path.to_owned();
        let task = tokio::spawn(async move {
            let _guard = task_guard;
            stream
                .supervise(
                    &log,
                    run_public_stream(
                        options,
                        ctx,
                        prepared,
                        context,
                        (owned_path, stream.clone(), log.clone()),
                    ),
                )
                .await
        });
        // The observer acknowledges the persisted admission event. A rejected run drops the signal
        // and returns the same HTTP status and body used by the JSON path.
        let mut client = CancelOnDrop::new(guard.cancel.clone());
        let response = if admission.await.is_ok() {
            Stream::response(receiver, guard, members, body_log, true, task)
        } else {
            task.await
                .unwrap_or_else(|_| public_error(path, StatusCode::BAD_GATEWAY, "execution_failed"))
        };
        client.disarm();
        return response;
    }
    let mut client = CancelOnDrop::new(guard.cancel.clone());
    let owned_path = path.to_owned();
    let task = tokio::spawn(async move {
        let _guard = guard;
        let outcome = run(&options, ctx, prepared.run.clone()).await;
        log.execution(&outcome);
        finish_public(
            &options,
            &owned_path,
            &prepared,
            (&context, &log),
            outcome,
            None,
        )
        .await
    });
    let response = task
        .await
        .unwrap_or_else(|_| public_error(path, StatusCode::BAD_GATEWAY, "execution_failed"));
    client.disarm();
    response
}
fn negotiate_members(
    headers: &axum::http::HeaderMap,
    prepared: &prepare::Prepared,
) -> Result<bool, &'static str> {
    if !headers.contains_key("x-lyra-members") {
        return Ok(false);
    }
    if headers.get_all("x-lyra-members").iter().count() != 1
        || header(headers, "x-lyra-members") != "1"
        || !prepared.stream
    {
        return Err("invalid_lyra_members");
    }
    if !crate::engine::supports_member_output(&prepared.run) {
        return Err("lyra_members_unsupported");
    }
    Ok(true)
}
async fn run_public_stream(
    options: Arc<Options>,
    ctx: RunContext,
    prepared: prepare::Prepared,
    context: Value,
    state: (String, Stream, RequestLog),
) -> Response {
    let (path, stream, log) = state;
    let outcome = run(&options, ctx, prepared.run.clone()).await;
    log.execution(&outcome);
    let _ = stream.with(|s| s.reconcile(&outcome.result.execution, outcome.error.as_ref()));
    let response = finish_public(
        &options,
        &path,
        &prepared,
        (&context, &log),
        outcome,
        Some(&stream),
    )
    .await;
    if response.status() != StatusCode::OK {
        log.fail("http_error");
    }
    if stream.with(|s| s.error.is_some()).unwrap_or(true) {
        log.interrupt("response_write_failed");
    }
    response
}
async fn finish_public(
    options: &Options,
    path: &str,
    prepared: &prepare::Prepared,
    state: (&Value, &RequestLog),
    outcome: RunOutcome,
    stream: Option<&Stream>,
) -> Response {
    let (context, log) = state;
    if outcome.result.execution.id.is_empty()
        && let Some(error) = &outcome.error
        && matches!(
            error,
            EngineError::InvalidRequest
                | EngineError::AttemptBudgetExceeded
                | EngineError::SessionConflict
                | EngineError::SessionParentUnavailable
                | EngineError::SessionStoreUnavailable
        )
    {
        let invalid = matches!(
            error,
            EngineError::InvalidRequest | EngineError::AttemptBudgetExceeded
        );
        let code = if invalid {
            "lyra_input_unsupported"
        } else {
            projection::error_code(error)
        };
        return public_error(
            path,
            if invalid {
                StatusCode::BAD_REQUEST
            } else {
                projection::error_status(error)
            },
            code,
        );
    }
    let (usage, valid) = projection::usage(&outcome.result.execution);
    if let Some(reporter) = &options.reporter {
        let report = public_report(prepared, context, path, &outcome, &usage, valid);
        if reporter
            .report_execution(RunContext::default(), report)
            .await
            .is_err()
        {
            log.fail("lyra_execution_report_failed");
            return fail_public(path, "lyra_execution_report_failed", &outcome, stream);
        }
    }
    if outcome.error.is_some() || !valid {
        if !valid {
            log.fail("usage_unavailable");
        }
        return fail_public(
            path,
            if matches!(outcome.error, Some(EngineError::ModelOutputLimitMissing)) {
                "model_output_limit_missing"
            } else {
                "lyra_execution_failed"
            },
            &outcome,
            stream,
        );
    }
    let hint = json!(outcome.result.affinity);
    let session = prepared
        .affinity
        .as_ref()
        .and_then(|a| a.encode(&hint).ok())
        .unwrap_or_default();
    if let Some(stream) = stream {
        let result = stream.with(|s| s.finish(&outcome.result, &usage, &session));
        if !matches!(result, Ok(Ok(()))) {
            log.interrupt("public_stream_encoding_failed");
        }
        return Response::new(Body::empty());
    }
    Json(projection::public_json(
        path,
        &prepared.model,
        &outcome.result,
        &usage,
        &session,
    ))
    .into_response()
}
fn fail_public(path: &str, code: &str, outcome: &RunOutcome, stream: Option<&Stream>) -> Response {
    if let Some(stream) = stream
        && !outcome.result.execution.id.is_empty()
    {
        let _ = stream.with(|s| s.stream_error(code, &outcome.result.execution));
    }
    public_error(path, StatusCode::BAD_GATEWAY, code)
}
fn public_report(
    prepared: &prepare::Prepared,
    context: &Value,
    path: &str,
    outcome: &RunOutcome,
    usage: &Value,
    valid: bool,
) -> Value {
    let attempts: Vec<_> = outcome
        .result
        .execution
        .attempts
        .iter()
        .map(|attempt| {
            json!({
                "request_id": attempt.id,
                "role": attempt.role,
                "model": attempt.model,
                "status": attempt.status,
                "started_at": attempt.started_at.to_rfc3339_opts(chrono::SecondsFormat::Nanos, true),
                "ended_at": (attempt.status != AttemptStatus::Running)
                    .then(|| attempt.ended_at.to_rfc3339_opts(chrono::SecondsFormat::Nanos, true)),
            })
        })
        .collect();
    json!({"api_key_id":context["api_key_id"],"parent_request_id":context["request_id"],"execution_id":outcome.result.execution.id,"status":if outcome.error.is_none() && valid {outcome.result.execution.status.as_str()} else {"failed"},"attempt_count":outcome.result.execution.attempts.len(),"attempts":attempts,"usage":usage,"client_ip":context["client_ip"],"is_stream":prepared.stream,"request_path":path,"duration_ms":prepared.started.elapsed().as_millis() as u64,"model_id":prepared.definition_model,"model_version":prepared.version,"preview":prepared.preview,"preset":prepared.preset,"effort":prepared.effort,"hard_cost_cap_usd":"","metadata":outcome.result.metadata,"markup_percent":prepared.markup,"minimum_fee_usd":prepared.minimum})
}

#[cfg(test)]
mod tests;

fn native_length(raw: &[u8]) -> usize {
    #[derive(serde::Deserialize)]
    struct Request {
        #[serde(default)]
        native_request: Option<Box<serde_json::value::RawValue>>,
    }
    serde_json::from_slice::<Request>(raw)
        .ok()
        .and_then(|v| v.native_request)
        .map_or(0, |v| v.get().len())
}

async fn not_found() -> Response {
    mux_error(StatusCode::NOT_FOUND, "404 page not found\n")
}
async fn method_not_allowed(request: Request) -> Response {
    let mut response = mux_error(StatusCode::METHOD_NOT_ALLOWED, "Method Not Allowed\n");
    let allowed = match request.uri().path() {
        "/health" | "/ready" | "/internal/drain/status" => "GET, HEAD",
        _ => "POST",
    };
    response
        .headers_mut()
        .insert("allow", HeaderValue::from_static(allowed));
    response
}
fn mux_error(status: StatusCode, message: &'static str) -> Response {
    let mut response = (status, message).into_response();
    response.headers_mut().insert(
        "content-type",
        HeaderValue::from_static("text/plain; charset=utf-8"),
    );
    response.headers_mut().insert(
        "x-content-type-options",
        HeaderValue::from_static("nosniff"),
    );
    response
}
