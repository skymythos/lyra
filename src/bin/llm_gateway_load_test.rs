#![forbid(unsafe_code)]

use std::collections::BTreeMap;
use std::path::PathBuf;
use std::process::ExitCode;
use std::str::FromStr;
use std::sync::Arc;
use std::sync::atomic::{AtomicBool, Ordering};
use std::time::{Duration, Instant};

use ai_gateway::{ProtocolObserver, ProviderOutcome};
use bytes::Bytes;
use chrono::{SecondsFormat, Utc};
use clap::Parser;
use http_body_util::{BodyExt, Full};
use hyper::body::Incoming;
use hyper::header::{ACCEPT, AUTHORIZATION, CONTENT_TYPE, HeaderValue, USER_AGENT};
use hyper::{Method, Request, Response, StatusCode, Uri};
use hyper_rustls::{HttpsConnector, HttpsConnectorBuilder};
use hyper_util::client::legacy::Client;
use hyper_util::client::legacy::connect::HttpConnector;
use hyper_util::rt::TokioExecutor;
use serde_json::{Map, Value, json};
use tokio::task::JoinSet;
use tokio::time::Instant as TokioInstant;
use tokio_util::sync::CancellationToken;
use url::Url;

type LoadClient = Client<HttpsConnector<HttpConnector>, Full<Bytes>>;

#[derive(Parser)]
#[command(
    name = "llm-gateway-load-test",
    about = "持续流式压测 LLM Gateway，结束后输出一行 JSON 统计"
)]
struct Args {
    /// Gateway base URL, for example https://gateway.example.com
    #[arg(long)]
    gateway_url: Url,

    /// Gateway API key; prefer the APIGO_API_KEY environment variable.
    #[arg(long, env = "APIGO_API_KEY", hide_env_values = true)]
    api_key: String,

    #[arg(long)]
    model: String,

    /// openai_chat_completions, openai_responses, anthropic_messages or gemini_generate_content.
    #[arg(long)]
    protocol: Protocol,

    #[arg(long)]
    concurrency: usize,

    /// Load test duration, for example 30m, 1800s or 1h.
    #[arg(long, value_parser = parse_duration, default_value = "30m")]
    duration: Duration,

    /// Per-request timeout, for example 180s.
    #[arg(long, value_parser = parse_duration, default_value = "180s")]
    timeout: Duration,

    #[arg(
        long,
        default_value = "Reply with a concise sentence about load testing."
    )]
    prompt: String,

    #[arg(long, default_value_t = 64)]
    max_tokens: u64,

    /// Optionally write the same single-line JSON result to a file.
    #[arg(long)]
    output: Option<PathBuf>,
}

#[derive(Clone, Copy, Debug, Eq, PartialEq)]
enum Protocol {
    OpenAiChat,
    OpenAiResponses,
    AnthropicMessages,
    GeminiGenerateContent,
}

impl Protocol {
    const fn canonical(self) -> &'static str {
        match self {
            Self::OpenAiChat => "openai_chat_completions",
            Self::OpenAiResponses => "openai_responses",
            Self::AnthropicMessages => "anthropic_messages",
            Self::GeminiGenerateContent => "gemini_generate_content",
        }
    }
}

impl FromStr for Protocol {
    type Err = String;

    fn from_str(value: &str) -> Result<Self, Self::Err> {
        match value.trim().to_ascii_lowercase().as_str() {
            "openai" | "openai_chat" | "openai_chat_completions" => Ok(Self::OpenAiChat),
            "responses" | "openai_responses" => Ok(Self::OpenAiResponses),
            "anthropic" | "anthropic_messages" => Ok(Self::AnthropicMessages),
            "gemini" | "gemini_generate_content" => Ok(Self::GeminiGenerateContent),
            _ => Err(format!(
                "不支持的协议 {value:?}；可选 openai_chat_completions、openai_responses、anthropic_messages、gemini_generate_content"
            )),
        }
    }
}

#[derive(Clone)]
struct LoadConfig {
    endpoint: Uri,
    authorization: HeaderValue,
    body: Bytes,
    protocol: Protocol,
    request_timeout: Duration,
}

#[derive(Default)]
struct WorkerResult {
    attempted: u64,
    success: u64,
    failed: u64,
    cancelled_in_flight: u64,
    usage_present: u64,
    input_tokens: u64,
    output_tokens: u64,
    cached_tokens: u64,
    latency_us: Vec<u64>,
    first_token_us: Vec<u64>,
    errors: BTreeMap<String, u64>,
}

impl WorkerResult {
    fn record(&mut self, result: AttemptResult) {
        match result {
            AttemptResult::Success(observation) => {
                self.success += 1;
                self.latency_us.push(observation.latency_us);
                if let Some(first_token_us) = observation.first_token_us {
                    self.first_token_us.push(first_token_us);
                }
                if observation.usage_present {
                    self.usage_present += 1;
                }
                self.input_tokens = self.input_tokens.saturating_add(observation.input_tokens);
                self.output_tokens = self.output_tokens.saturating_add(observation.output_tokens);
                self.cached_tokens = self.cached_tokens.saturating_add(observation.cached_tokens);
            }
            AttemptResult::Failed(kind) => {
                self.failed += 1;
                *self.errors.entry(kind).or_default() += 1;
            }
        }
    }

    fn record_cancelled(&mut self, kind: &str) {
        self.failed += 1;
        self.cancelled_in_flight += 1;
        *self.errors.entry(kind.to_owned()).or_default() += 1;
    }

    fn merge(&mut self, mut other: Self) {
        self.attempted += other.attempted;
        self.success += other.success;
        self.failed += other.failed;
        self.cancelled_in_flight += other.cancelled_in_flight;
        self.usage_present += other.usage_present;
        self.input_tokens = self.input_tokens.saturating_add(other.input_tokens);
        self.output_tokens = self.output_tokens.saturating_add(other.output_tokens);
        self.cached_tokens = self.cached_tokens.saturating_add(other.cached_tokens);
        self.latency_us.append(&mut other.latency_us);
        self.first_token_us.append(&mut other.first_token_us);
        for (kind, count) in other.errors {
            *self.errors.entry(kind).or_default() += count;
        }
    }
}

struct SuccessObservation {
    latency_us: u64,
    first_token_us: Option<u64>,
    usage_present: bool,
    input_tokens: u64,
    output_tokens: u64,
    cached_tokens: u64,
}

enum AttemptResult {
    Success(SuccessObservation),
    Failed(String),
}

#[tokio::main]
async fn main() -> ExitCode {
    let args = Args::parse();
    match run(&args).await {
        Ok(interrupted) => {
            if interrupted {
                ExitCode::from(130)
            } else {
                ExitCode::SUCCESS
            }
        }
        Err(error) => {
            eprintln!("压测启动失败：{error}");
            ExitCode::from(2)
        }
    }
}

async fn run(args: &Args) -> Result<bool, String> {
    validate_args(args)?;
    let config = Arc::new(build_config(args)?);
    let client = build_client()?;
    let cancellation = CancellationToken::new();
    let interrupted = Arc::new(AtomicBool::new(false));
    let signal_task = tokio::spawn(watch_shutdown(
        cancellation.clone(),
        Arc::clone(&interrupted),
    ));
    let started = Instant::now();
    let deadline = TokioInstant::now() + args.duration;
    let mut workers = JoinSet::new();
    for _ in 0..args.concurrency {
        workers.spawn(worker(
            client.clone(),
            Arc::clone(&config),
            cancellation.clone(),
            deadline,
        ));
    }

    let mut result = WorkerResult::default();
    while let Some(joined) = workers.join_next().await {
        result.merge(joined.map_err(|error| format!("压测 worker 异常退出：{error}"))?);
    }
    cancellation.cancel();
    signal_task
        .await
        .map_err(|error| format!("信号监听任务异常退出：{error}"))?;

    let elapsed = started.elapsed();
    let was_interrupted = interrupted.load(Ordering::Relaxed);
    let payload = build_report(args, &mut result, elapsed, was_interrupted);
    let encoded = serde_json::to_string(&payload).map_err(|error| error.to_string())?;
    println!("{encoded}");
    if let Some(output) = &args.output {
        std::fs::write(output, format!("{encoded}\n"))
            .map_err(|error| format!("写入 {}：{error}", output.display()))?;
    }
    Ok(was_interrupted)
}

fn validate_args(args: &Args) -> Result<(), String> {
    if args.concurrency == 0 {
        return Err("--concurrency 必须大于 0".into());
    }
    if args.max_tokens == 0 {
        return Err("--max-tokens 必须大于 0".into());
    }
    if !matches!(args.gateway_url.scheme(), "http" | "https") {
        return Err("Gateway 地址必须使用 http 或 https".into());
    }
    if args.gateway_url.host_str().is_none() {
        return Err("Gateway 地址必须包含主机".into());
    }
    if !args.gateway_url.username().is_empty() || args.gateway_url.password().is_some() {
        return Err("Gateway 地址不能包含用户名或密码".into());
    }
    if args.gateway_url.query().is_some() || args.gateway_url.fragment().is_some() {
        return Err("Gateway 地址不能包含 query 或 fragment".into());
    }
    Ok(())
}

fn build_client() -> Result<LoadClient, String> {
    let connector = HttpsConnectorBuilder::new()
        .with_native_roots()
        .map_err(|error| format!("加载系统 TLS 根证书：{error}"))?
        .https_or_http()
        .enable_all_versions()
        .build();
    Ok(Client::builder(TokioExecutor::new()).build(connector))
}

fn build_config(args: &Args) -> Result<LoadConfig, String> {
    let (path, payload) =
        request_payload(args.protocol, &args.model, &args.prompt, args.max_tokens);
    let endpoint = format!(
        "{}{}",
        args.gateway_url.as_str().trim_end_matches('/'),
        path
    )
    .parse::<Uri>()
    .map_err(|error| format!("生成请求地址：{error}"))?;
    let authorization = HeaderValue::from_str(&format!("Bearer {}", args.api_key))
        .map_err(|_| "API Key 包含非法 HTTP header 字符".to_owned())?;
    Ok(LoadConfig {
        endpoint,
        authorization,
        body: Bytes::from(
            serde_json::to_vec(&payload).map_err(|error| format!("序列化请求：{error}"))?,
        ),
        protocol: args.protocol,
        request_timeout: args.timeout,
    })
}

fn request_payload(
    protocol: Protocol,
    model: &str,
    prompt: &str,
    max_tokens: u64,
) -> (String, Value) {
    match protocol {
        Protocol::OpenAiChat => (
            "/v1/chat/completions".into(),
            json!({
                "model": model,
                "messages": [{"role": "user", "content": prompt}],
                "max_tokens": max_tokens,
                "stream": true,
                "stream_options": {"include_usage": true}
            }),
        ),
        Protocol::OpenAiResponses => (
            "/v1/responses".into(),
            json!({
                "model": model,
                "input": prompt,
                "max_output_tokens": max_tokens,
                "stream": true
            }),
        ),
        Protocol::AnthropicMessages => (
            "/v1/messages".into(),
            json!({
                "model": model,
                "max_tokens": max_tokens,
                "messages": [{"role": "user", "content": prompt}],
                "stream": true
            }),
        ),
        Protocol::GeminiGenerateContent => {
            let model = percent_encode_path_segment(model);
            (
                format!("/v1beta/models/{model}:streamGenerateContent?alt=sse"),
                json!({
                    "contents": [{"role": "user", "parts": [{"text": prompt}]}],
                    "generationConfig": {"maxOutputTokens": max_tokens}
                }),
            )
        }
    }
}

fn percent_encode_path_segment(value: &str) -> String {
    let mut encoded = String::with_capacity(value.len());
    for byte in value.bytes() {
        if byte.is_ascii_alphanumeric() || matches!(byte, b'-' | b'.' | b'_' | b'~') {
            encoded.push(char::from(byte));
        } else {
            use std::fmt::Write as _;
            let _ = write!(encoded, "%{byte:02X}");
        }
    }
    encoded
}

async fn worker(
    client: LoadClient,
    config: Arc<LoadConfig>,
    cancellation: CancellationToken,
    deadline: TokioInstant,
) -> WorkerResult {
    let mut result = WorkerResult::default();
    loop {
        if cancellation.is_cancelled() || TokioInstant::now() >= deadline {
            break;
        }
        result.attempted += 1;
        let attempt =
            tokio::time::timeout(config.request_timeout, execute_request(&client, &config));
        tokio::select! {
            _ = cancellation.cancelled() => {
                result.record_cancelled("interrupted");
                break;
            }
            _ = tokio::time::sleep_until(deadline) => {
                result.record_cancelled("duration_elapsed");
                break;
            }
            timed = attempt => {
                match timed {
                    Ok(observation) => result.record(observation),
                    Err(_) => result.record(AttemptResult::Failed("request_timeout".into())),
                }
            }
        }
    }
    result
}

async fn execute_request(client: &LoadClient, config: &LoadConfig) -> AttemptResult {
    let started = Instant::now();
    let request = match Request::builder()
        .method(Method::POST)
        .uri(config.endpoint.clone())
        .header(AUTHORIZATION, config.authorization.clone())
        .header(ACCEPT, "text/event-stream")
        .header(CONTENT_TYPE, "application/json")
        .header(USER_AGENT, "ai-gateway-load-test/1")
        .body(Full::new(config.body.clone()))
    {
        Ok(request) => request,
        Err(_) => return AttemptResult::Failed("request_build".into()),
    };
    let response = match client.request(request).await {
        Ok(response) => response,
        Err(_) => return AttemptResult::Failed("transport_error".into()),
    };
    if !response.status().is_success() {
        let status = response.status();
        return AttemptResult::Failed(http_error_kind(status, response).await);
    }
    observe_success(response, config.protocol, started).await
}

async fn observe_success(
    response: Response<Incoming>,
    protocol: Protocol,
    started: Instant,
) -> AttemptResult {
    let mut body = response.into_body();
    let mut observer = ProtocolObserver::new();
    let mut first_token_us = None;
    while let Some(frame) = body.frame().await {
        let frame = match frame {
            Ok(frame) => frame,
            Err(_) => return AttemptResult::Failed("response_body_error".into()),
        };
        if let Some(data) = frame.data_ref() {
            let observation = observer.observe(data);
            if observation.output_delta && first_token_us.is_none() {
                first_token_us = Some(micros(started.elapsed()));
            }
        }
    }
    if observer.outcome() == Some(ProviderOutcome::UpstreamError) {
        return AttemptResult::Failed("stream_provider_error".into());
    }
    let usage = normalize_usage(protocol, &observer.usage().usage);
    AttemptResult::Success(SuccessObservation {
        latency_us: micros(started.elapsed()),
        first_token_us,
        usage_present: !observer.usage().usage.is_empty(),
        input_tokens: usage.input,
        output_tokens: usage.output,
        cached_tokens: usage.cached,
    })
}

async fn http_error_kind(status: StatusCode, response: Response<Incoming>) -> String {
    const LIMIT: usize = 64 << 10;
    let mut body = response.into_body();
    let mut raw = Vec::new();
    while raw.len() < LIMIT {
        let Some(frame) = body.frame().await else {
            break;
        };
        let Ok(frame) = frame else {
            break;
        };
        if let Some(data) = frame.data_ref() {
            let remaining = LIMIT - raw.len();
            raw.extend_from_slice(&data[..data.len().min(remaining)]);
        }
    }
    let detail = serde_json::from_slice::<Value>(&raw)
        .ok()
        .and_then(|payload| payload.get("error").cloned().or(Some(payload)))
        .as_ref()
        .and_then(error_detail);
    match detail {
        Some(detail) => format!("http_{}:{detail}", status.as_u16()),
        None => format!("http_{}", status.as_u16()),
    }
}

fn error_detail(value: &Value) -> Option<String> {
    if let Some(object) = value.as_object() {
        for field in ["code", "type", "status"] {
            if let Some(value) = object.get(field)
                && (value.is_string() || value.is_number())
            {
                return sanitize_error(
                    value
                        .as_str()
                        .map_or_else(|| value.to_string(), str::to_owned),
                );
            }
        }
    }
    None
}

fn sanitize_error(value: String) -> Option<String> {
    let sanitized: String = value
        .chars()
        .map(|character| {
            if character.is_ascii_alphanumeric() || matches!(character, '_' | '-' | '.') {
                character
            } else {
                '_'
            }
        })
        .take(80)
        .collect();
    (!sanitized.is_empty()).then_some(sanitized)
}

#[derive(Default)]
struct TokenCounts {
    input: u64,
    output: u64,
    cached: u64,
}

fn normalize_usage(protocol: Protocol, usage: &Map<String, Value>) -> TokenCounts {
    match protocol {
        Protocol::AnthropicMessages => {
            let cached = first_u64(usage, &[&["cache_read_input_tokens"]]);
            TokenCounts {
                input: first_u64(usage, &[&["input_tokens"]])
                    .saturating_add(cached)
                    .saturating_add(first_u64(usage, &[&["cache_creation_input_tokens"]])),
                output: first_u64(usage, &[&["output_tokens"]]),
                cached,
            }
        }
        Protocol::GeminiGenerateContent => TokenCounts {
            input: first_u64(usage, &[&["promptTokenCount"], &["prompt_token_count"]]),
            output: first_u64(
                usage,
                &[&["candidatesTokenCount"], &["candidates_token_count"]],
            ),
            cached: first_u64(
                usage,
                &[
                    &["cachedContentTokenCount"],
                    &["cached_content_token_count"],
                ],
            ),
        },
        Protocol::OpenAiChat | Protocol::OpenAiResponses => TokenCounts {
            input: first_u64(usage, &[&["prompt_tokens"], &["input_tokens"]]),
            output: first_u64(usage, &[&["completion_tokens"], &["output_tokens"]]),
            cached: first_u64(
                usage,
                &[
                    &["prompt_tokens_details", "cached_tokens"],
                    &["input_tokens_details", "cached_tokens"],
                ],
            ),
        },
    }
}

fn first_u64(root: &Map<String, Value>, paths: &[&[&str]]) -> u64 {
    paths
        .iter()
        .find_map(|path| {
            let mut value = root.get(path[0])?;
            for field in &path[1..] {
                value = value.get(*field)?;
            }
            value.as_u64()
        })
        .unwrap_or(0)
}

fn build_report(
    args: &Args,
    result: &mut WorkerResult,
    elapsed: Duration,
    interrupted: bool,
) -> Value {
    result.latency_us.sort_unstable();
    result.first_token_us.sort_unstable();
    let elapsed_seconds = elapsed.as_secs_f64();
    let total_tokens = result.input_tokens.saturating_add(result.output_tokens);
    let minute_factor = if elapsed_seconds > 0.0 {
        60.0 / elapsed_seconds
    } else {
        0.0
    };
    json!({
        "schema_version": 1,
        "finished_at": Utc::now().to_rfc3339_opts(SecondsFormat::Secs, true),
        "status": if interrupted { "interrupted" } else { "completed" },
        "gateway_url": args.gateway_url.as_str(),
        "model": args.model,
        "protocol": args.protocol.canonical(),
        "concurrency": args.concurrency,
        "configured_duration_seconds": args.duration.as_secs_f64(),
        "elapsed_seconds": round3(elapsed_seconds),
        "requests": {
            "total": result.attempted,
            "success": result.success,
            "failed": result.failed,
            "cancelled_in_flight": result.cancelled_in_flight,
            "success_rate": optional_ratio(result.success, result.attempted),
            "rps": optional_rate(result.success, elapsed_seconds),
            "errors": result.errors,
        },
        "latency_ms": distribution(&result.latency_us),
        "first_token_latency_ms": distribution(&result.first_token_us),
        "tokens": {
            "usage_present_requests": result.usage_present,
            "usage_missing_success_requests": result.success.saturating_sub(result.usage_present),
            "input": result.input_tokens,
            "output": result.output_tokens,
            "cached_input": result.cached_tokens,
            "total": total_tokens,
        },
        "tokens_per_minute": {
            "input": round3(result.input_tokens as f64 * minute_factor),
            "output": round3(result.output_tokens as f64 * minute_factor),
            "total": round3(total_tokens as f64 * minute_factor),
        }
    })
}

fn distribution(sorted_us: &[u64]) -> Value {
    let mean = if sorted_us.is_empty() {
        Value::Null
    } else {
        let sum: u128 = sorted_us.iter().map(|value| u128::from(*value)).sum();
        json!(round3(sum as f64 / sorted_us.len() as f64 / 1000.0))
    };
    json!({
        "samples": sorted_us.len(),
        "mean": mean,
        "p50": percentile_ms(sorted_us, 0.50),
        "p95": percentile_ms(sorted_us, 0.95),
        "p99": percentile_ms(sorted_us, 0.99),
    })
}

fn percentile_ms(sorted_us: &[u64], fraction: f64) -> Value {
    if sorted_us.is_empty() {
        return Value::Null;
    }
    let rank = ((sorted_us.len() as f64 * fraction).ceil() as usize).clamp(1, sorted_us.len());
    json!(round3(sorted_us[rank - 1] as f64 / 1000.0))
}

fn optional_ratio(numerator: u64, denominator: u64) -> Value {
    if denominator == 0 {
        Value::Null
    } else {
        json!(round6(numerator as f64 / denominator as f64))
    }
}

fn optional_rate(numerator: u64, seconds: f64) -> Value {
    if seconds == 0.0 {
        Value::Null
    } else {
        json!(round3(numerator as f64 / seconds))
    }
}

fn round3(value: f64) -> f64 {
    (value * 1000.0).round() / 1000.0
}

fn round6(value: f64) -> f64 {
    (value * 1_000_000.0).round() / 1_000_000.0
}

fn micros(duration: Duration) -> u64 {
    duration.as_micros().min(u128::from(u64::MAX)) as u64
}

fn parse_duration(value: &str) -> Result<Duration, String> {
    let duration = humantime::parse_duration(value).map_err(|error| error.to_string())?;
    if duration.is_zero() {
        Err("时长必须大于 0".into())
    } else {
        Ok(duration)
    }
}

#[cfg(unix)]
async fn watch_shutdown(cancellation: CancellationToken, interrupted: Arc<AtomicBool>) {
    let Ok(mut terminate) =
        tokio::signal::unix::signal(tokio::signal::unix::SignalKind::terminate())
    else {
        return;
    };
    tokio::select! {
        _ = cancellation.cancelled() => {}
        result = tokio::signal::ctrl_c() => {
            if result.is_ok() {
                interrupted.store(true, Ordering::Relaxed);
                cancellation.cancel();
            }
        }
        _ = terminate.recv() => {
            interrupted.store(true, Ordering::Relaxed);
            cancellation.cancel();
        }
    }
}

#[cfg(not(unix))]
async fn watch_shutdown(cancellation: CancellationToken, interrupted: Arc<AtomicBool>) {
    tokio::select! {
        _ = cancellation.cancelled() => {}
        result = tokio::signal::ctrl_c() => {
            if result.is_ok() {
                interrupted.store(true, Ordering::Relaxed);
                cancellation.cancel();
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn args(protocol: Protocol) -> Args {
        Args {
            gateway_url: Url::parse("https://gateway.example/base").unwrap(),
            api_key: "secret".into(),
            model: "model/name".into(),
            protocol,
            concurrency: 2,
            duration: Duration::from_secs(1800),
            timeout: Duration::from_secs(180),
            prompt: "hello".into(),
            max_tokens: 12,
            output: None,
        }
    }

    #[test]
    fn builds_streaming_requests_for_all_protocols() {
        let cases = [
            (Protocol::OpenAiChat, "/v1/chat/completions", "stream"),
            (Protocol::OpenAiResponses, "/v1/responses", "stream"),
            (Protocol::AnthropicMessages, "/v1/messages", "stream"),
            (
                Protocol::GeminiGenerateContent,
                "/v1beta/models/model%2Fname:streamGenerateContent?alt=sse",
                "generationConfig",
            ),
        ];
        for (protocol, expected_path, expected_field) in cases {
            let (path, payload) = request_payload(protocol, "model/name", "hello", 12);
            assert_eq!(path, expected_path);
            assert!(payload.get(expected_field).is_some());
        }
    }

    #[test]
    fn normalizes_native_usage_for_all_families() {
        let cases = [
            (
                Protocol::OpenAiChat,
                json!({"prompt_tokens": 11, "completion_tokens": 3, "prompt_tokens_details": {"cached_tokens": 4}}),
                (11, 3, 4),
            ),
            (
                Protocol::OpenAiResponses,
                json!({"input_tokens": 5, "output_tokens": 2}),
                (5, 2, 0),
            ),
            (
                Protocol::AnthropicMessages,
                json!({"input_tokens": 5, "output_tokens": 2, "cache_read_input_tokens": 3}),
                (8, 2, 3),
            ),
            (
                Protocol::GeminiGenerateContent,
                json!({"promptTokenCount": 5, "candidatesTokenCount": 2, "cachedContentTokenCount": 1}),
                (5, 2, 1),
            ),
        ];
        for (protocol, usage, expected) in cases {
            let counts = normalize_usage(protocol, usage.as_object().unwrap());
            assert_eq!((counts.input, counts.output, counts.cached), expected);
        }
    }

    #[test]
    fn first_token_observer_ignores_metadata_and_accepts_all_output_dialects() {
        let streams = [
            br#"data: {"choices":[{"delta":{"content":"hi"}}]}

"#
            .as_slice(),
            br#"data: {"type":"response.output_text.delta","delta":"hi"}

"#,
            br#"data: {"type":"content_block_delta","delta":{"type":"text_delta","text":"hi"}}

"#,
            br#"data: {"candidates":[{"content":{"parts":[{"text":"hi"}]}}]}

"#,
        ];
        let mut metadata = ProtocolObserver::new();
        assert!(
            !metadata
                .observe(
                    br#"data: {"choices":[{"delta":{"role":"assistant"}}]}

"#,
                )
                .output_delta
        );
        for stream in streams {
            let mut observer = ProtocolObserver::new();
            assert!(observer.observe(stream).output_delta);
        }
    }

    #[test]
    fn reports_nearest_rank_percentiles_and_actual_tpm() {
        let mut result = WorkerResult {
            attempted: 3,
            success: 2,
            failed: 1,
            usage_present: 1,
            input_tokens: 8,
            output_tokens: 2,
            latency_us: (1..=100).map(|value| value * 1000).collect(),
            first_token_us: vec![25_000],
            ..WorkerResult::default()
        };
        let report = build_report(
            &args(Protocol::OpenAiChat),
            &mut result,
            Duration::from_secs(30),
            false,
        );
        assert_eq!(report["latency_ms"]["p95"], 95.0);
        assert_eq!(report["latency_ms"]["p99"], 99.0);
        assert_eq!(report["tokens_per_minute"]["total"], 20.0);
        assert_eq!(report["tokens"]["usage_missing_success_requests"], 1);
        assert!(!serde_json::to_string(&report).unwrap().contains('\n'));
    }

    #[test]
    fn validates_duration_url_and_error_labels() {
        assert_eq!(parse_duration("30m").unwrap(), Duration::from_secs(1800));
        let mut invalid = args(Protocol::OpenAiChat);
        invalid.concurrency = 0;
        assert!(validate_args(&invalid).is_err());
        assert_eq!(
            error_detail(&json!({"type": "rate limit"})).as_deref(),
            Some("rate_limit")
        );
    }
}
