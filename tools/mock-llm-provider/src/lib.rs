#![forbid(unsafe_code)]

use std::collections::VecDeque;
use std::convert::Infallible;
use std::future::Future;
use std::net::SocketAddr;
use std::sync::Arc;
use std::sync::atomic::{AtomicI64, AtomicU64, Ordering};
use std::time::{Duration, SystemTime, UNIX_EPOCH};

use bytes::Bytes;
use futures_util::stream;
use http_body_util::combinators::UnsyncBoxBody;
use http_body_util::{BodyExt, Full, StreamBody};
use hyper::body::{Body as HttpBody, Frame, Incoming};
use hyper::header::{CACHE_CONTROL, CONTENT_TYPE, HeaderValue};
use hyper::service::service_fn;
use hyper::{Method, Request, Response, StatusCode};
use hyper_util::rt::{TokioExecutor, TokioIo, TokioTimer};
use hyper_util::server::conn::auto;
use serde::{Deserialize, Serialize};
use serde_json::{Value, json};
use tokio::net::{TcpListener, TcpStream};
use tokio::sync::watch;
use tokio::task::JoinSet;
use tokio::time::{sleep, timeout};
use uuid::Uuid;

const MAX_REQUEST_BODY_BYTES: usize = 4 << 20;
const READ_HEADER_TIMEOUT: Duration = Duration::from_secs(5);
const SHUTDOWN_TIMEOUT: Duration = Duration::from_secs(10);
const MAX_HEADER_BYTES: usize = 1 << 20;

type ProviderBody = UnsyncBoxBody<Bytes, Infallible>;

#[derive(Clone, Copy, Debug)]
pub struct ProviderConfig {
    pub first_token_delay: Duration,
    pub token_interval: Duration,
    pub output_tokens: u32,
}

impl Default for ProviderConfig {
    fn default() -> Self {
        Self {
            first_token_delay: Duration::ZERO,
            token_interval: Duration::ZERO,
            output_tokens: 1,
        }
    }
}

#[derive(Debug, Serialize)]
struct ProviderStatsSnapshot {
    requests: u64,
    responses: u64,
    errors: u64,
    active: i64,
    max_active: i64,
}

#[derive(Debug)]
struct ProviderStats {
    instance_id: String,
    requests: AtomicU64,
    responses: AtomicU64,
    errors: AtomicU64,
    active: AtomicI64,
    max_active: AtomicI64,
    sequence: AtomicU64,
}

impl ProviderStats {
    fn new() -> Self {
        let instance = Uuid::now_v7().simple().to_string();
        Self {
            instance_id: instance[..16].to_owned(),
            requests: AtomicU64::new(0),
            responses: AtomicU64::new(0),
            errors: AtomicU64::new(0),
            active: AtomicI64::new(0),
            max_active: AtomicI64::new(0),
            sequence: AtomicU64::new(0),
        }
    }

    fn begin(self: &Arc<Self>) -> RequestGuard {
        self.requests.fetch_add(1, Ordering::Relaxed);
        let active = self.active.fetch_add(1, Ordering::AcqRel) + 1;
        self.max_active.fetch_max(active, Ordering::AcqRel);
        RequestGuard {
            stats: Arc::clone(self),
            outcome: RequestOutcome::Pending,
        }
    }

    fn next_request_id(&self) -> (u64, String) {
        let sequence = self.sequence.fetch_add(1, Ordering::Relaxed) + 1;
        (sequence, format!("mock:{}:{sequence}", self.instance_id))
    }

    fn snapshot(&self) -> ProviderStatsSnapshot {
        ProviderStatsSnapshot {
            requests: self.requests.load(Ordering::Relaxed),
            responses: self.responses.load(Ordering::Relaxed),
            errors: self.errors.load(Ordering::Relaxed),
            active: self.active.load(Ordering::Acquire),
            max_active: self.max_active.load(Ordering::Acquire),
        }
    }
}

#[derive(Clone, Copy, Debug)]
enum RequestOutcome {
    Pending,
    Success,
    Error,
}

#[derive(Debug)]
struct RequestGuard {
    stats: Arc<ProviderStats>,
    outcome: RequestOutcome,
}

impl RequestGuard {
    fn success(&mut self) {
        self.outcome = RequestOutcome::Success;
    }

    fn error(&mut self) {
        self.outcome = RequestOutcome::Error;
    }
}

impl Drop for RequestGuard {
    fn drop(&mut self) {
        match self.outcome {
            RequestOutcome::Pending | RequestOutcome::Error => {
                self.stats.errors.fetch_add(1, Ordering::Relaxed);
            }
            RequestOutcome::Success => {
                self.stats.responses.fetch_add(1, Ordering::Relaxed);
            }
        }
        self.stats.active.fetch_sub(1, Ordering::AcqRel);
    }
}

#[derive(Debug, Deserialize)]
struct ProviderRequest {
    #[serde(default)]
    model: String,
    #[serde(default)]
    stream: bool,
}

#[derive(Clone, Debug)]
struct ProviderApp {
    config: ProviderConfig,
    stats: Arc<ProviderStats>,
}

impl ProviderApp {
    fn new(mut config: ProviderConfig) -> Self {
        if config.output_tokens == 0 {
            config.output_tokens = 1;
        }
        Self {
            config,
            stats: Arc::new(ProviderStats::new()),
        }
    }

    async fn handle<B>(&self, request: Request<B>) -> Response<ProviderBody>
    where
        B: HttpBody<Data = Bytes> + Unpin,
    {
        let method = request.method().clone();
        let path = request.uri().path().to_owned();
        if method == Method::GET && path == "/healthz" {
            return text_response(StatusCode::OK, "ok\n");
        }
        if method == Method::GET && path == "/debug/stats" {
            return json_response(StatusCode::OK, &self.stats.snapshot());
        }

        let mut guard = self.stats.begin();
        if method != Method::POST {
            guard.error();
            return error_response(
                StatusCode::METHOD_NOT_ALLOWED,
                "method_not_allowed",
                "only POST is supported",
            );
        }

        let body = match read_request_body(request.into_body()).await {
            Ok(body) => body,
            Err(ReadBodyError::TooLarge) => {
                guard.error();
                return error_response(
                    StatusCode::PAYLOAD_TOO_LARGE,
                    "request_too_large",
                    "request body exceeds 4 MiB",
                );
            }
            Err(ReadBodyError::Unreadable) => {
                guard.error();
                return error_response(
                    StatusCode::BAD_REQUEST,
                    "invalid_request_error",
                    "cannot read request body",
                );
            }
        };
        let parsed = if body.iter().all(u8::is_ascii_whitespace) {
            ProviderRequest {
                model: String::new(),
                stream: false,
            }
        } else {
            match serde_json::from_slice::<ProviderRequest>(&body) {
                Ok(parsed) => parsed,
                Err(_) => {
                    guard.error();
                    return error_response(
                        StatusCode::BAD_REQUEST,
                        "invalid_request_error",
                        "request body must be valid JSON",
                    );
                }
            }
        };

        let (sequence, upstream_request_id) = self.stats.next_request_id();
        let model = provider_model(&path, &parsed.model);
        let input_tokens = request_token_estimate(body.len());
        match path.as_str() {
            "/v1/chat/completions" if parsed.stream => stream_response(
                openai_chat_stream(self.config, sequence, &model, input_tokens),
                upstream_request_id,
                guard,
            ),
            "/v1/chat/completions" => {
                guard.success();
                response_with_request_id(
                    json_response(
                        StatusCode::OK,
                        &openai_chat_response(self.config, sequence, &model, input_tokens),
                    ),
                    &upstream_request_id,
                )
            }
            "/v1/responses" if parsed.stream => stream_response(
                openai_responses_stream(self.config, sequence, &model, input_tokens),
                upstream_request_id,
                guard,
            ),
            "/v1/responses" => {
                guard.success();
                response_with_request_id(
                    json_response(
                        StatusCode::OK,
                        &openai_completed_response(self.config, sequence, &model, input_tokens),
                    ),
                    &upstream_request_id,
                )
            }
            "/v1/messages" if parsed.stream => stream_response(
                anthropic_stream(self.config, sequence, &model, input_tokens),
                upstream_request_id,
                guard,
            ),
            "/v1/messages" => {
                guard.success();
                response_with_request_id(
                    json_response(
                        StatusCode::OK,
                        &anthropic_response(self.config, sequence, &model, input_tokens),
                    ),
                    &upstream_request_id,
                )
            }
            _ if path.contains(":streamGenerateContent") => stream_response(
                gemini_stream(self.config, &model, input_tokens),
                upstream_request_id,
                guard,
            ),
            _ if path.contains(":generateContent") => {
                guard.success();
                response_with_request_id(
                    json_response(
                        StatusCode::OK,
                        &gemini_frame(
                            &model,
                            &repeated_text(self.config.output_tokens),
                            Some("STOP"),
                            input_tokens,
                            self.config.output_tokens,
                        ),
                    ),
                    &upstream_request_id,
                )
            }
            _ => {
                guard.error();
                response_with_request_id(
                    error_response(
                        StatusCode::NOT_FOUND,
                        "not_found",
                        "unsupported provider path",
                    ),
                    &upstream_request_id,
                )
            }
        }
    }
}

pub fn normalize_listen_addr(value: &str) -> Result<SocketAddr, std::net::AddrParseError> {
    if let Some(port) = value.strip_prefix(':') {
        return format!("0.0.0.0:{port}").parse();
    }
    value.parse()
}

pub async fn listen<F>(
    listener: TcpListener,
    config: ProviderConfig,
    shutdown: F,
) -> std::io::Result<()>
where
    F: Future<Output = ()>,
{
    let app = Arc::new(ProviderApp::new(config));
    let (shutdown_tx, shutdown_rx) = watch::channel(false);
    let mut tasks = JoinSet::new();
    tokio::pin!(shutdown);

    loop {
        tokio::select! {
            biased;
            () = &mut shutdown => break,
            accepted = listener.accept() => {
                let (stream, _) = accepted?;
                stream.set_nodelay(true)?;
                let app = Arc::clone(&app);
                let receiver = shutdown_rx.clone();
                tasks.spawn(async move {
                    serve_connection(stream, app, receiver).await;
                });
            }
            joined = tasks.join_next(), if !tasks.is_empty() => {
                if let Some(Err(error)) = joined {
                    tracing::error!(%error, "mock provider connection task failed");
                }
            }
        }
    }

    let _ = shutdown_tx.send(true);
    if timeout(SHUTDOWN_TIMEOUT, async {
        while let Some(result) = tasks.join_next().await {
            if let Err(error) = result {
                tracing::error!(%error, "mock provider connection task failed during shutdown");
            }
        }
    })
    .await
    .is_err()
    {
        tasks.abort_all();
        while tasks.join_next().await.is_some() {}
    }
    Ok(())
}

async fn serve_connection(
    stream: TcpStream,
    app: Arc<ProviderApp>,
    mut shutdown: watch::Receiver<bool>,
) {
    let service = service_fn(move |request: Request<Incoming>| {
        let app = Arc::clone(&app);
        async move { Ok::<_, Infallible>(app.handle(request).await) }
    });
    let mut builder = auto::Builder::new(TokioExecutor::new());
    builder
        .http1()
        .timer(TokioTimer::new())
        .header_read_timeout(READ_HEADER_TIMEOUT)
        .max_buf_size(MAX_HEADER_BYTES);
    let connection = builder.serve_connection_with_upgrades(TokioIo::new(stream), service);
    tokio::pin!(connection);
    tokio::select! {
        result = &mut connection => {
            if let Err(error) = result {
                tracing::debug!(%error, "mock provider connection ended");
            }
        }
        result = shutdown.changed() => {
            if result.is_ok() && *shutdown.borrow() {
                connection.as_mut().graceful_shutdown();
                if let Err(error) = connection.await {
                    tracing::debug!(%error, "mock provider connection ended during shutdown");
                }
            }
        }
    }
}

#[derive(Clone, Copy, Debug)]
enum ReadBodyError {
    TooLarge,
    Unreadable,
}

async fn read_request_body<B>(mut body: B) -> Result<Vec<u8>, ReadBodyError>
where
    B: HttpBody<Data = Bytes> + Unpin,
{
    let mut collected = Vec::new();
    while let Some(frame) = body.frame().await {
        let frame = frame.map_err(|_| ReadBodyError::Unreadable)?;
        if let Ok(data) = frame.into_data() {
            if data.len() > MAX_REQUEST_BODY_BYTES.saturating_sub(collected.len()) {
                return Err(ReadBodyError::TooLarge);
            }
            collected.extend_from_slice(&data);
        }
    }
    Ok(collected)
}

fn provider_model(path: &str, requested: &str) -> String {
    let model = if path.contains(":generateContent") || path.contains(":streamGenerateContent") {
        gemini_model_from_path(path)
    } else {
        requested.trim().to_owned()
    };
    if model.is_empty() {
        "mock-model".to_owned()
    } else {
        model
    }
}

fn gemini_model_from_path(path: &str) -> String {
    for marker in ["/models/", "/tunedModels/"] {
        if let Some((_, suffix)) = path.split_once(marker) {
            let decoded = percent_decode(suffix).unwrap_or_else(|| suffix.to_owned());
            return decoded
                .split(':')
                .next()
                .unwrap_or_default()
                .trim()
                .to_owned();
        }
    }
    String::new()
}

fn percent_decode(value: &str) -> Option<String> {
    let bytes = value.as_bytes();
    let mut decoded = Vec::with_capacity(bytes.len());
    let mut index = 0;
    while index < bytes.len() {
        if bytes[index] == b'%' {
            let high = *bytes.get(index + 1)?;
            let low = *bytes.get(index + 2)?;
            decoded.push(hex_value(high)? << 4 | hex_value(low)?);
            index += 3;
        } else {
            decoded.push(bytes[index]);
            index += 1;
        }
    }
    String::from_utf8(decoded).ok()
}

fn hex_value(value: u8) -> Option<u8> {
    match value {
        b'0'..=b'9' => Some(value - b'0'),
        b'a'..=b'f' => Some(value - b'a' + 10),
        b'A'..=b'F' => Some(value - b'A' + 10),
        _ => None,
    }
}

fn request_token_estimate(body_len: usize) -> u32 {
    u32::try_from(body_len.div_ceil(4))
        .unwrap_or(u32::MAX)
        .max(1)
}

fn unix_timestamp() -> u64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .unwrap_or_default()
        .as_secs()
}

fn openai_chat_response(config: ProviderConfig, id: u64, model: &str, input_tokens: u32) -> Value {
    json!({
        "id": format!("chatcmpl-mock-{id}"),
        "object": "chat.completion",
        "created": unix_timestamp(),
        "model": model,
        "choices": [{
            "index": 0,
            "message": {"role": "assistant", "content": repeated_text(config.output_tokens)},
            "finish_reason": "stop"
        }],
        "usage": openai_chat_usage(input_tokens, config.output_tokens)
    })
}

fn openai_chat_usage(input_tokens: u32, output_tokens: u32) -> Value {
    json!({
        "prompt_tokens": input_tokens,
        "completion_tokens": output_tokens,
        "total_tokens": input_tokens.saturating_add(output_tokens)
    })
}

fn openai_completed_response(
    config: ProviderConfig,
    id: u64,
    model: &str,
    input_tokens: u32,
) -> Value {
    json!({
        "id": format!("resp_mock_{id}"),
        "object": "response",
        "created_at": unix_timestamp(),
        "status": "completed",
        "model": model,
        "output": [{
            "type": "message",
            "role": "assistant",
            "content": [{"type": "output_text", "text": repeated_text(config.output_tokens)}]
        }],
        "usage": {
            "input_tokens": input_tokens,
            "output_tokens": config.output_tokens,
            "total_tokens": input_tokens.saturating_add(config.output_tokens)
        }
    })
}

fn anthropic_response(config: ProviderConfig, id: u64, model: &str, input_tokens: u32) -> Value {
    json!({
        "id": format!("msg_mock_{id}"),
        "type": "message",
        "role": "assistant",
        "model": model,
        "content": [{"type": "text", "text": repeated_text(config.output_tokens)}],
        "stop_reason": "end_turn",
        "stop_sequence": null,
        "usage": {"input_tokens": input_tokens, "output_tokens": config.output_tokens}
    })
}

fn gemini_frame(
    model: &str,
    text: &str,
    finish_reason: Option<&str>,
    input_tokens: u32,
    output_tokens: u32,
) -> Value {
    let mut candidate = json!({
        "index": 0,
        "content": {"role": "model", "parts": [{"text": text}]}
    });
    if let Some(reason) = finish_reason {
        candidate["finishReason"] = Value::String(reason.to_owned());
    }
    json!({
        "candidates": [candidate],
        "modelVersion": model,
        "usageMetadata": {
            "promptTokenCount": input_tokens,
            "candidatesTokenCount": output_tokens,
            "totalTokenCount": input_tokens.saturating_add(output_tokens)
        }
    })
}

fn openai_chat_stream(
    config: ProviderConfig,
    id: u64,
    model: &str,
    input_tokens: u32,
) -> VecDeque<(Duration, Bytes)> {
    let mut chunks = VecDeque::new();
    for token in 0..config.output_tokens {
        let delay = if token == 0 {
            config.first_token_delay
        } else {
            config.token_interval
        };
        chunks.push_back((
            delay,
            sse_data(&json!({
                "id": format!("chatcmpl-mock-{id}"),
                "object": "chat.completion.chunk",
                "created": unix_timestamp(),
                "model": model,
                "choices": [{"index": 0, "delta": {"content": "ok"}, "finish_reason": null}]
            })),
        ));
    }
    let mut terminal = sse_data(&json!({
        "id": format!("chatcmpl-mock-{id}"),
        "object": "chat.completion.chunk",
        "created": unix_timestamp(),
        "model": model,
        "choices": [{"index": 0, "delta": {}, "finish_reason": "stop"}],
        "usage": openai_chat_usage(input_tokens, config.output_tokens)
    }))
    .to_vec();
    terminal.extend_from_slice(b"data: [DONE]\n\n");
    chunks.push_back((Duration::ZERO, Bytes::from(terminal)));
    chunks
}

fn openai_responses_stream(
    config: ProviderConfig,
    id: u64,
    model: &str,
    input_tokens: u32,
) -> VecDeque<(Duration, Bytes)> {
    let mut chunks = VecDeque::new();
    for token in 0..config.output_tokens {
        let delay = if token == 0 {
            config.first_token_delay
        } else {
            config.token_interval
        };
        chunks.push_back((
            delay,
            sse_event(
                "response.output_text.delta",
                &json!({
                    "type": "response.output_text.delta",
                    "sequence_number": token,
                    "delta": "ok"
                }),
            ),
        ));
    }
    let mut terminal = sse_event(
        "response.completed",
        &json!({
            "type": "response.completed",
            "response": openai_completed_response(config, id, model, input_tokens)
        }),
    )
    .to_vec();
    terminal.extend_from_slice(b"data: [DONE]\n\n");
    chunks.push_back((Duration::ZERO, Bytes::from(terminal)));
    chunks
}

fn anthropic_stream(
    config: ProviderConfig,
    id: u64,
    model: &str,
    input_tokens: u32,
) -> VecDeque<(Duration, Bytes)> {
    let mut chunks = VecDeque::new();
    chunks.push_back((
        Duration::ZERO,
        sse_event(
            "message_start",
            &json!({
                "type": "message_start",
                "message": {
                    "id": format!("msg_mock_{id}"),
                    "type": "message",
                    "role": "assistant",
                    "model": model,
                    "content": [],
                    "stop_reason": null,
                    "usage": {"input_tokens": input_tokens, "output_tokens": 0}
                }
            }),
        ),
    ));
    for token in 0..config.output_tokens {
        let mut bytes = Vec::new();
        if token == 0 {
            bytes.extend_from_slice(&sse_event(
                "content_block_start",
                &json!({
                    "type": "content_block_start",
                    "index": 0,
                    "content_block": {"type": "text", "text": ""}
                }),
            ));
        }
        bytes.extend_from_slice(&sse_event(
            "content_block_delta",
            &json!({
                "type": "content_block_delta",
                "index": 0,
                "delta": {"type": "text_delta", "text": "ok"}
            }),
        ));
        chunks.push_back((
            if token == 0 {
                config.first_token_delay
            } else {
                config.token_interval
            },
            Bytes::from(bytes),
        ));
    }
    let mut terminal = sse_event(
        "content_block_stop",
        &json!({"type": "content_block_stop", "index": 0}),
    )
    .to_vec();
    terminal.extend_from_slice(&sse_event(
        "message_delta",
        &json!({
            "type": "message_delta",
            "delta": {"stop_reason": "end_turn", "stop_sequence": null},
            "usage": {"output_tokens": config.output_tokens}
        }),
    ));
    terminal.extend_from_slice(&sse_event("message_stop", &json!({"type": "message_stop"})));
    chunks.push_back((Duration::ZERO, Bytes::from(terminal)));
    chunks
}

fn gemini_stream(
    config: ProviderConfig,
    model: &str,
    input_tokens: u32,
) -> VecDeque<(Duration, Bytes)> {
    let mut chunks = VecDeque::new();
    for token in 0..config.output_tokens {
        let output_tokens = token + 1;
        chunks.push_back((
            if token == 0 {
                config.first_token_delay
            } else {
                config.token_interval
            },
            sse_data(&gemini_frame(
                model,
                "ok",
                (output_tokens == config.output_tokens).then_some("STOP"),
                input_tokens,
                output_tokens,
            )),
        ));
    }
    chunks
}

fn repeated_text(tokens: u32) -> String {
    std::iter::repeat_n("ok", tokens as usize)
        .collect::<Vec<_>>()
        .join(" ")
}

fn sse_data(value: &Value) -> Bytes {
    Bytes::from(format!(
        "data: {}\n\n",
        serde_json::to_string(value).expect("JSON value must serialize")
    ))
}

fn sse_event(event: &str, value: &Value) -> Bytes {
    Bytes::from(format!(
        "event: {event}\ndata: {}\n\n",
        serde_json::to_string(value).expect("JSON value must serialize")
    ))
}

fn stream_response(
    chunks: VecDeque<(Duration, Bytes)>,
    request_id: String,
    mut guard: RequestGuard,
) -> Response<ProviderBody> {
    guard.success();
    let stream = stream::unfold((chunks, Some(guard)), |(mut chunks, guard)| async move {
        let (delay, bytes) = chunks.pop_front()?;
        if !delay.is_zero() {
            sleep(delay).await;
        }
        Some((Ok::<_, Infallible>(Frame::data(bytes)), (chunks, guard)))
    });
    Response::builder()
        .status(StatusCode::OK)
        .header(CONTENT_TYPE, "text/event-stream; charset=utf-8")
        .header(CACHE_CONTROL, "no-cache")
        .header("x-accel-buffering", "no")
        .header("x-upstream-request-id", request_id)
        .body(StreamBody::new(stream).boxed_unsync())
        .expect("static streaming response must be valid")
}

fn response_with_request_id(
    mut response: Response<ProviderBody>,
    request_id: &str,
) -> Response<ProviderBody> {
    response.headers_mut().insert(
        "x-upstream-request-id",
        HeaderValue::from_str(request_id).expect("generated request ID must be a valid header"),
    );
    response
}

fn json_response<T: Serialize>(status: StatusCode, value: &T) -> Response<ProviderBody> {
    let mut body = serde_json::to_vec(value).expect("mock response must serialize");
    body.push(b'\n');
    Response::builder()
        .status(status)
        .header(CONTENT_TYPE, "application/json")
        .body(full_body(body))
        .expect("static JSON response must be valid")
}

fn text_response(status: StatusCode, value: &'static str) -> Response<ProviderBody> {
    Response::builder()
        .status(status)
        .header(CONTENT_TYPE, "text/plain; charset=utf-8")
        .body(full_body(value))
        .expect("static text response must be valid")
}

fn error_response(status: StatusCode, error_type: &str, message: &str) -> Response<ProviderBody> {
    json_response(
        status,
        &json!({"error": {"type": error_type, "message": message}}),
    )
}

fn full_body(bytes: impl Into<Bytes>) -> ProviderBody {
    Full::new(bytes.into()).boxed_unsync()
}

#[cfg(test)]
mod tests {
    use super::*;
    use http_body_util::BodyExt;
    use hyper::body::Frame;
    use tokio::sync::oneshot;
    use tokio::time::Instant;

    fn request(method: Method, path: &str, body: impl Into<Bytes>) -> Request<Full<Bytes>> {
        Request::builder()
            .method(method)
            .uri(path)
            .body(Full::new(body.into()))
            .expect("test request must be valid")
    }

    async fn response_json(response: Response<ProviderBody>) -> Value {
        let bytes = response
            .into_body()
            .collect()
            .await
            .expect("response body must collect")
            .to_bytes();
        serde_json::from_slice(&bytes).expect("response must be JSON")
    }

    #[tokio::test]
    async fn returns_protocol_compatible_non_streaming_responses() {
        let app = ProviderApp::new(ProviderConfig {
            output_tokens: 3,
            ..ProviderConfig::default()
        });
        let cases = [
            (
                "/v1/chat/completions",
                br#"{"model":"mock-chat","messages":[]}"#.as_slice(),
                "object",
                "chat.completion",
                "usage",
                "completion_tokens",
            ),
            (
                "/v1/responses",
                br#"{"model":"mock-responses","input":"hello"}"#.as_slice(),
                "object",
                "response",
                "usage",
                "output_tokens",
            ),
            (
                "/v1/messages",
                br#"{"model":"mock-anthropic","messages":[]}"#.as_slice(),
                "type",
                "message",
                "usage",
                "output_tokens",
            ),
            (
                "/v1beta/models/mock-gemini:generateContent",
                br#"{"contents":[]}"#.as_slice(),
                "modelVersion",
                "mock-gemini",
                "usageMetadata",
                "candidatesTokenCount",
            ),
        ];
        for (path, body, field, expected, usage, usage_field) in cases {
            let response = app.handle(request(Method::POST, path, body)).await;
            assert_eq!(response.status(), StatusCode::OK);
            let value = response_json(response).await;
            assert_eq!(value[field], expected, "path={path} body={value}");
            assert_eq!(value[usage][usage_field], 3, "path={path} body={value}");
        }
    }

    #[tokio::test]
    async fn returns_terminal_usage_for_every_streaming_protocol() {
        let app = ProviderApp::new(ProviderConfig {
            output_tokens: 2,
            ..ProviderConfig::default()
        });
        let cases = [
            (
                "/v1/chat/completions",
                br#"{"model":"mock-chat","stream":true}"#.as_slice(),
                vec![
                    "\"finish_reason\":\"stop\"",
                    "data: [DONE]",
                    "\"completion_tokens\":2",
                ],
            ),
            (
                "/v1/responses",
                br#"{"model":"mock-responses","stream":true}"#.as_slice(),
                vec![
                    "event: response.completed",
                    "\"type\":\"response.completed\"",
                    "data: [DONE]",
                    "\"output_tokens\":2",
                ],
            ),
            (
                "/v1/messages",
                br#"{"model":"mock-anthropic","stream":true}"#.as_slice(),
                vec![
                    "event: message_stop",
                    "\"type\":\"message_stop\"",
                    "\"output_tokens\":2",
                ],
            ),
            (
                "/v1beta/models/mock-gemini:streamGenerateContent",
                br#"{}"#.as_slice(),
                vec!["\"finishReason\":\"STOP\"", "\"candidatesTokenCount\":2"],
            ),
        ];
        for (path, body, expected) in cases {
            let response = app.handle(request(Method::POST, path, body)).await;
            assert_eq!(
                response.headers()[CONTENT_TYPE],
                "text/event-stream; charset=utf-8"
            );
            assert_eq!(response.headers()[CACHE_CONTROL], "no-cache");
            assert_eq!(response.headers()["x-accel-buffering"], "no");
            let wire = String::from_utf8(
                response
                    .into_body()
                    .collect()
                    .await
                    .expect("stream must collect")
                    .to_bytes()
                    .to_vec(),
            )
            .expect("SSE must be UTF-8");
            for fragment in expected {
                assert!(wire.contains(fragment), "missing {fragment:?} in {wire}");
            }
        }
    }

    #[tokio::test]
    async fn flushes_first_token_before_token_interval_on_real_listener() {
        let listener = TcpListener::bind("127.0.0.1:0")
            .await
            .expect("test listener must bind");
        let address = listener.local_addr().expect("listener has address");
        let (shutdown_tx, shutdown_rx) = oneshot::channel::<()>();
        let server = tokio::spawn(listen(
            listener,
            ProviderConfig {
                token_interval: Duration::from_millis(150),
                output_tokens: 2,
                ..ProviderConfig::default()
            },
            async move {
                let _ = shutdown_rx.await;
            },
        ));

        let stream = TcpStream::connect(address)
            .await
            .expect("provider must accept connections");
        let (mut sender, connection) = hyper::client::conn::http1::handshake(TokioIo::new(stream))
            .await
            .expect("HTTP handshake must succeed");
        tokio::spawn(async move {
            let _ = connection.await;
        });
        let started = Instant::now();
        let response = sender
            .send_request(request(
                Method::POST,
                "/v1/chat/completions",
                br#"{"model":"mock","stream":true}"#.as_slice(),
            ))
            .await
            .expect("provider request must succeed");
        assert!(started.elapsed() < Duration::from_millis(100));
        let mut body = response.into_body();
        let first = body
            .frame()
            .await
            .expect("first frame must exist")
            .expect("first frame must succeed")
            .into_data()
            .expect("first frame must contain data");
        assert!(String::from_utf8_lossy(&first).contains("\"content\":\"ok\""));
        assert!(started.elapsed() < Duration::from_millis(100));
        drop(body);
        let _ = shutdown_tx.send(());
        server
            .await
            .expect("server task must join")
            .expect("server must stop");
    }

    #[tokio::test]
    async fn exposes_health_counters_and_stream_concurrency() {
        let app = ProviderApp::new(ProviderConfig {
            first_token_delay: Duration::from_secs(1),
            ..ProviderConfig::default()
        });
        let health = app
            .handle(request(Method::GET, "/healthz", Bytes::new()))
            .await;
        assert_eq!(health.status(), StatusCode::OK);

        let first = app
            .handle(request(
                Method::POST,
                "/v1/chat/completions",
                br#"{"stream":true}"#.as_slice(),
            ))
            .await;
        let second = app
            .handle(request(
                Method::POST,
                "/v1/responses",
                br#"{"stream":true}"#.as_slice(),
            ))
            .await;
        let stats = response_json(
            app.handle(request(Method::GET, "/debug/stats", Bytes::new()))
                .await,
        )
        .await;
        assert_eq!(stats["requests"], 2);
        assert_eq!(stats["active"], 2);
        assert_eq!(stats["max_active"], 2);
        drop(first);
        drop(second);
        let stats = response_json(
            app.handle(request(Method::GET, "/debug/stats", Bytes::new()))
                .await,
        )
        .await;
        assert_eq!(stats["responses"], 2);
        assert_eq!(stats["active"], 0);
    }

    #[tokio::test]
    async fn returns_unique_upstream_request_ids() {
        let app = ProviderApp::new(ProviderConfig::default());
        let mut ids = Vec::new();
        for _ in 0..2 {
            let response = app
                .handle(request(
                    Method::POST,
                    "/v1/chat/completions",
                    br#"{}"#.as_slice(),
                ))
                .await;
            ids.push(
                response.headers()["x-upstream-request-id"]
                    .to_str()
                    .expect("request ID must be ASCII")
                    .to_owned(),
            );
        }
        assert_ne!(ids[0], ids[1]);
        assert!(ids.iter().all(|id| id.starts_with("mock:")));
    }

    #[tokio::test]
    async fn enforces_error_contract_and_body_limit() {
        let app = ProviderApp::new(ProviderConfig::default());
        let cases = [
            (
                request(Method::GET, "/unknown", Bytes::new()),
                StatusCode::METHOD_NOT_ALLOWED,
                "method_not_allowed",
            ),
            (
                request(Method::POST, "/v1/chat/completions", "{"),
                StatusCode::BAD_REQUEST,
                "invalid_request_error",
            ),
            (
                request(Method::POST, "/unknown", br#"{}"#.as_slice()),
                StatusCode::NOT_FOUND,
                "not_found",
            ),
            (
                request(
                    Method::POST,
                    "/v1/chat/completions",
                    Bytes::from(vec![b'x'; MAX_REQUEST_BODY_BYTES + 1]),
                ),
                StatusCode::PAYLOAD_TOO_LARGE,
                "request_too_large",
            ),
        ];
        for (request, status, error_type) in cases {
            let response = app.handle(request).await;
            assert_eq!(response.status(), status);
            let value = response_json(response).await;
            assert_eq!(value["error"]["type"], error_type);
        }
        let stats = response_json(
            app.handle(request(Method::GET, "/debug/stats", Bytes::new()))
                .await,
        )
        .await;
        assert_eq!(stats["requests"], 4);
        assert_eq!(stats["errors"], 4);
        assert_eq!(stats["responses"], 0);
    }

    #[test]
    fn extracts_gemini_tuned_and_percent_encoded_models() {
        assert_eq!(
            gemini_model_from_path("/v1beta/tunedModels/team%2Fmock:generateContent"),
            "team/mock"
        );
        assert_eq!(
            gemini_model_from_path("/v1beta/models/team%3Amock:generateContent"),
            "team"
        );
        assert_eq!(request_token_estimate(0), 1);
        assert_eq!(request_token_estimate(5), 2);
    }

    #[test]
    fn normalizes_go_style_listen_address() {
        assert_eq!(
            normalize_listen_addr(":18080").expect("address must parse"),
            "0.0.0.0:18080"
                .parse::<SocketAddr>()
                .expect("address must parse")
        );
    }

    #[allow(dead_code)]
    fn _assert_frame_is_send(_: Frame<Bytes>) {}
}
