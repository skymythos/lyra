use std::collections::VecDeque;

#[path = "supply_tests.rs"]
mod supply_tests;
#[path = "sync_boundary_tests.rs"]
mod sync_boundary_tests;
use std::convert::Infallible;
use std::net::{IpAddr, Ipv4Addr, SocketAddr};
use std::pin::Pin;
use std::sync::Mutex;
use std::task::{Context, Poll};

use super::*;
use async_trait::async_trait;
use chrono::{DateTime, Utc};
use http_body_util::{BodyExt, Full};
use hyper::{
    HeaderMap, Method, Request, Response,
    body::{Frame, Incoming},
    header::{AUTHORIZATION, CONTENT_TYPE, HeaderValue},
    server::conn::http1,
    service::service_fn,
};
use hyper_util::rt::TokioIo;
use prometheus_client::registry::Registry;
use serde_json::{Map, json};
use tokio::{
    net::TcpListener,
    sync::{Notify, mpsc, watch},
    task::JoinHandle,
    time,
};

use crate::{
    gateway::{
        BoxError,
        delivery::{ObservedBody, actual_tokens, metrics_outcome},
        proxy_headers::{sanitize_transformed_response_headers, strip_internal_headers},
    },
    identity::{
        ApiKeySnapshotWire, ApiKeyStatus, IdentityStoreError, L1Ttls, ShardedL1, valid_snapshot,
    },
    metrics::TokenMetricsConfig,
    quota::{ManagerConfig, Scope},
    runtime::usage_reporter::{UploadError, UsageReportUploadPort},
    usage::{Family, ToolExecution, ToolFacts, UsageReport},
    web_search::{
        ProviderKind, SearchBackend, SearchError, SearchRequest, SearchResponse, SearchResult,
        SearchScene,
    },
};

#[derive(Clone, Default)]
struct CaptureUploader(Arc<Mutex<Vec<UsageReport>>>);

#[async_trait]
impl UsageReportUploadPort for CaptureUploader {
    async fn upload(&self, report: &UsageReport) -> Result<(), UploadError> {
        self.0
            .lock()
            .expect("capture mutex poisoned")
            .push(report.clone());
        Ok(())
    }
}

#[derive(Clone)]
struct GatedUploader {
    reports: Arc<Mutex<Vec<UsageReport>>>,
    started: Arc<Notify>,
    release: watch::Receiver<bool>,
    fail: bool,
}

#[async_trait]
impl UsageReportUploadPort for GatedUploader {
    async fn upload(&self, report: &UsageReport) -> Result<(), UploadError> {
        self.reports
            .lock()
            .expect("gated reports")
            .push(report.clone());
        self.started.notify_one();
        let mut release = self.release.clone();
        while !*release.borrow() {
            release.changed().await.map_err(|_| "gate closed")?;
        }
        if self.fail {
            Err(std::io::Error::other("injected Platform rejection").into())
        } else {
            Ok(())
        }
    }
}

fn gated_stream_finalizer(reporter: UsageReporter, path: &str, request_id: &str) -> Finalizer {
    let mut registry = Registry::default();
    Finalizer::new(
        valid_snapshot(1, "user-gated-stream", 1, 0),
        RequestMetadata {
            request_id: request_id.into(),
            trace_id: None,
            client_ip: String::new(),
            lyra_execution_id: String::new(),
            lyra_parent_request_id: String::new(),
        },
        path.into(),
        "model-1".into(),
        "model-1".into(),
        true,
        RequestStarted::now(),
        StatusCode::OK,
        reporter,
        Arc::new(Manager::new(ManagerConfig::new("instance-gated-stream"))),
        Permit::default(),
        Observability {
            metrics: Arc::new(GatewayMetrics::register(&mut registry)),
            token_metrics: Arc::new(TokenMetricsPool::register(
                &mut registry,
                TokenMetricsConfig::default(),
            )),
            drain: None,
        },
        None,
    )
}

struct LastFrameBody(Option<Bytes>);

struct QueuedBody(VecDeque<Bytes>);

struct ChannelBody(mpsc::UnboundedReceiver<Bytes>);

struct PanickingBody;

struct UnusedIdentityStore;

struct FixedIdentityStore;

#[derive(Clone)]
struct CapturingSearchBackend {
    queries: Arc<Mutex<Vec<String>>>,
}

#[derive(Clone)]
struct ScriptedProviderReply {
    content_type: &'static str,
    body: Bytes,
}

#[derive(Clone)]
struct ScriptedProviderRequest {
    path: String,
    body: Value,
}

struct ScriptedProvider {
    base_url: String,
    requests: Arc<Mutex<Vec<ScriptedProviderRequest>>>,
    task: JoinHandle<()>,
}

struct ManagedSearchHarness {
    engine: GatewayEngine<FixedIdentityStore>,
    registry: Registry,
    reporter: UsageReporter,
    uploader: CaptureUploader,
    provider: ScriptedProvider,
    queries: Arc<Mutex<Vec<String>>>,
}

impl Drop for ScriptedProvider {
    fn drop(&mut self) {
        self.task.abort();
    }
}

#[async_trait]
impl SearchBackend for CapturingSearchBackend {
    async fn available(&self) -> bool {
        true
    }

    async fn search(&self, request: SearchRequest) -> Result<SearchResponse, SearchError> {
        self.queries
            .lock()
            .expect("query mutex poisoned")
            .push(request.query);
        Ok(SearchResponse {
            provider: ProviderKind::Exa,
            request_id: "search-request-1".into(),
            results: vec![SearchResult {
                title: "Current result".into(),
                url: "https://example.com/current".into(),
                excerpt: "Current excerpt".into(),
            }],
            scenes: vec![SearchScene {
                kind: "time".into(),
                detail: "now".into(),
            }],
            usage: serde_json::from_value(json!({"credits": 1})).expect("search usage"),
        })
    }
}

#[async_trait]
impl IdentityStore for FixedIdentityStore {
    async fn lookup_apikey_id(
        &self,
        _key_hash: [u8; 32],
    ) -> Result<Option<i64>, IdentityStoreError> {
        Ok(Some(1))
    }

    async fn load_snapshot(
        &self,
        _apikey_id: i64,
    ) -> Result<Option<ApiKeySnapshotWire>, IdentityStoreError> {
        Ok(None)
    }

    async fn hydrate_apikey_id(
        &self,
        _key_hash: [u8; 32],
    ) -> Result<Option<i64>, IdentityStoreError> {
        Ok(None)
    }
}

async fn start_scripted_provider(replies: Vec<ScriptedProviderReply>) -> ScriptedProvider {
    let listener = TcpListener::bind((Ipv4Addr::LOCALHOST, 0))
        .await
        .expect("bind scripted provider");
    let address = listener.local_addr().expect("scripted provider address");
    let requests = Arc::new(Mutex::new(Vec::new()));
    let replies = Arc::new(Mutex::new(VecDeque::from(replies)));
    let recorded = Arc::clone(&requests);
    let task = tokio::spawn(async move {
        loop {
            let (stream, _) = listener.accept().await.expect("accept provider connection");
            let requests = Arc::clone(&recorded);
            let replies = Arc::clone(&replies);
            tokio::spawn(async move {
                let service = service_fn(move |request: Request<Incoming>| {
                    let requests = Arc::clone(&requests);
                    let replies = Arc::clone(&replies);
                    async move {
                        let path = request.uri().path().to_owned();
                        let body = request
                            .into_body()
                            .collect()
                            .await
                            .expect("collect provider request")
                            .to_bytes();
                        let body = serde_json::from_slice(&body).expect("provider request JSON");
                        requests
                            .lock()
                            .expect("request mutex poisoned")
                            .push(ScriptedProviderRequest { path, body });
                        let reply = replies
                            .lock()
                            .expect("reply mutex poisoned")
                            .pop_front()
                            .expect("scripted provider reply");
                        Ok::<_, Infallible>(
                            Response::builder()
                                .status(StatusCode::OK)
                                .header(CONTENT_TYPE, reply.content_type)
                                .header("x-request-id", "upstream-scripted")
                                .body(Full::new(reply.body))
                                .expect("provider response"),
                        )
                    }
                });
                http1::Builder::new()
                    .serve_connection(TokioIo::new(stream), service)
                    .await
                    .expect("serve provider connection");
            });
        }
    });
    ScriptedProvider {
        base_url: format!("http://{address}"),
        requests,
        task,
    }
}

async fn managed_search_harness(
    model: &str,
    replies: Vec<ScriptedProviderReply>,
) -> ManagedSearchHarness {
    let provider = start_scripted_provider(replies).await;
    let mut snapshot = valid_snapshot(1, "user-managed-search", 1, 0);
    snapshot.config.upstream_base_url = provider.base_url.clone();
    snapshot.config.api_key_id = "api-key-managed-search".into();
    snapshot.config.authorized_models_present = true;
    snapshot.config.authorized_models = vec![model.into()];
    snapshot.config.allowed_models = vec![model.into()];
    snapshot
        .config
        .model_web_search_adapters
        .insert(model.into(), "managed".into());
    let cache = Arc::new(ShardedL1::new(L1Ttls::uniform(Duration::from_secs(60))));
    assert!(cache.set_snapshot(snapshot));
    let resolver = Arc::new(Resolver::new(
        Arc::new(FixedIdentityStore),
        cache,
        Duration::from_secs(1),
    ));
    let uploader = CaptureUploader::default();
    let reporter = UsageReporter::new(uploader.clone());
    let queries = Arc::new(Mutex::new(Vec::new()));
    let search: Arc<dyn SearchBackend> = Arc::new(CapturingSearchBackend {
        queries: Arc::clone(&queries),
    });
    let mut registry = Registry::default();
    let metrics = Arc::new(GatewayMetrics::register(&mut registry));
    let token_metrics = Arc::new(TokenMetricsPool::register(
        &mut registry,
        TokenMetricsConfig::default(),
    ));
    let engine = GatewayEngine::new(
        resolver,
        Arc::new(Manager::new(ManagerConfig::new("instance-managed-search"))),
        SharedTransport::new().expect("provider transport"),
        reporter.clone(),
        GatewayEngineConfig {
            stream_idle_timeout: Duration::from_secs(1),
            text_stream_conversion_enabled: false,
            decision_routing_enabled: false,
            trusted_xff_hops: 0,
            platform_callback_token: Arc::from(""),
            web_search: Some(search),
        },
        metrics,
        token_metrics,
    );
    ManagedSearchHarness {
        engine,
        registry,
        reporter,
        uploader,
        provider,
        queries,
    }
}

fn metrics_text(harness: &ManagedSearchHarness) -> String {
    harness.engine.observability.token_metrics.shutdown();
    let mut text = String::new();
    prometheus_client::encoding::text::encode(&mut text, &harness.registry)
        .expect("encode test metrics");
    text
}

fn json_reply(value: Value) -> ScriptedProviderReply {
    ScriptedProviderReply {
        content_type: "application/json",
        body: Bytes::from(serde_json::to_vec(&value).expect("reply JSON")),
    }
}

fn sse_reply(body: String) -> ScriptedProviderReply {
    ScriptedProviderReply {
        content_type: "text/event-stream",
        body: Bytes::from(body),
    }
}

fn managed_search_request(path: &str, request_id: &str, body: Value) -> Request<Full<Bytes>> {
    Request::builder()
        .method(Method::POST)
        .uri(path)
        .header(AUTHORIZATION, "Bearer test-api-key")
        .header(CONTENT_TYPE, "application/json")
        .header("x-request-id", request_id)
        .body(Full::new(Bytes::from(
            serde_json::to_vec(&body).expect("request JSON"),
        )))
        .expect("gateway request")
}

#[tokio::test]
async fn malformed_json_and_unsupported_search_keep_distinct_protocol_errors() {
    let harness = managed_search_harness("model-1", Vec::new()).await;
    for path in [
        "/v1/chat/completions",
        "/v1/responses",
        "/v1/messages",
        "/v1beta/models/model-1:generateContent",
        "/v1beta/models/model-1:streamGenerateContent",
    ] {
        for body in [br#"{"model":"model-1","tools":[{"#.as_slice(), b"[]"] {
            let request = Request::builder()
                .method(Method::POST)
                .uri(path)
                .header(AUTHORIZATION, "Bearer test-api-key")
                .header(CONTENT_TYPE, "application/json")
                .header("x-request-id", "request-invalid-json")
                .body(Full::new(Bytes::copy_from_slice(body)))
                .unwrap();
            let response = harness.engine.handle(request).await;
            assert_eq!(response.status(), StatusCode::BAD_REQUEST, "{path}");
            assert_eq!(response.headers()[CONTENT_TYPE], "application/json");
            let body = response.into_body().collect().await.unwrap().to_bytes();
            let body: Value = serde_json::from_slice(&body).unwrap();
            assert_eq!(body["error"]["code"], "invalid_json", "{path}");
            if path == "/v1/messages" {
                assert_eq!(body["type"], "error");
                assert_eq!(body["error"]["type"], "invalid_request_error");
                assert_eq!(body["request_id"], "request-invalid-json");
            }
        }

        let response = harness
            .engine
            .handle(managed_search_request(
                path,
                "request-invalid-search",
                json!({"model":"model-1","tools":[{"type":"web_search_preview"}]}),
            ))
            .await;
        assert_eq!(response.status(), StatusCode::BAD_REQUEST, "{path}");
        let body = response.into_body().collect().await.unwrap().to_bytes();
        let body: Value = serde_json::from_slice(&body).unwrap();
        assert_eq!(
            body["error"]["code"], "unsupported_web_search_tool",
            "{path}"
        );

        let request = Request::builder()
            .method(Method::POST)
            .uri(path)
            .header(CONTENT_TYPE, "application/json")
            .body(Full::new(Bytes::from_static(b"{")))
            .unwrap();
        let response = harness.engine.handle(request).await;
        assert_eq!(response.status(), StatusCode::UNAUTHORIZED, "{path}");
        let body = response.into_body().collect().await.unwrap().to_bytes();
        let body: Value = serde_json::from_slice(&body).unwrap();
        assert_eq!(body["error"]["code"], "missing_platform_authorization");
    }
    assert!(harness.provider.requests.lock().unwrap().is_empty());
    assert!(harness.queries.lock().unwrap().is_empty());
    harness.reporter.shutdown(Duration::from_secs(1)).await;
}

async fn run_managed_search_json(
    path: &str,
    model: &str,
    request: Value,
    planning: Value,
    final_response: Value,
) -> (
    Value,
    Vec<ScriptedProviderRequest>,
    Vec<String>,
    UsageReport,
) {
    let harness = managed_search_harness(
        model,
        vec![json_reply(planning), json_reply(final_response)],
    )
    .await;
    let response = harness
        .engine
        .handle(managed_search_request(
            path,
            "request-managed-search",
            request,
        ))
        .await;
    assert_eq!(response.status(), StatusCode::OK);
    assert_eq!(response.headers()[CONTENT_TYPE], "application/json");
    let body = response
        .into_body()
        .collect()
        .await
        .expect("gateway response body")
        .to_bytes();
    let body = serde_json::from_slice(&body).expect("gateway response JSON");
    harness.reporter.shutdown(Duration::from_secs(1)).await;
    let requests = harness
        .provider
        .requests
        .lock()
        .expect("request mutex poisoned")
        .clone();
    let queries = harness
        .queries
        .lock()
        .expect("query mutex poisoned")
        .clone();
    let reports = harness.uploader.0.lock().expect("capture mutex poisoned");
    assert_eq!(reports.len(), 1);
    assert!(reports[0].first_token_latency_ms.is_some());
    (body, requests, queries, reports[0].clone())
}

async fn run_managed_search_stream(
    path: &str,
    model: &str,
    request: Value,
    replies: Vec<ScriptedProviderReply>,
) -> (
    String,
    Vec<ScriptedProviderRequest>,
    Vec<String>,
    UsageReport,
) {
    let harness = managed_search_harness(model, replies).await;
    let response = harness
        .engine
        .handle(managed_search_request(
            path,
            "request-managed-search-stream",
            request,
        ))
        .await;
    assert_eq!(response.status(), StatusCode::OK);
    assert_eq!(response.headers()[CONTENT_TYPE], "text/event-stream");
    let body = response
        .into_body()
        .collect()
        .await
        .expect("gateway stream body")
        .to_bytes();
    let body = String::from_utf8(body.to_vec()).expect("UTF-8 stream");
    harness.reporter.shutdown(Duration::from_secs(1)).await;
    let requests = harness
        .provider
        .requests
        .lock()
        .expect("request mutex poisoned")
        .clone();
    let queries = harness
        .queries
        .lock()
        .expect("query mutex poisoned")
        .clone();
    let reports = harness.uploader.0.lock().expect("capture mutex poisoned");
    assert_eq!(reports.len(), 1);
    (body, requests, queries, reports[0].clone())
}

fn assert_managed_search_facts(report: &UsageReport, family: Family) {
    assert_eq!(report.status, "success");
    assert_eq!(report.token_detail.family, family);
    let facts = report.tool_facts.as_ref().expect("managed tool facts");
    assert_eq!(facts.entries.len(), 1);
    assert_eq!(facts.entries[0].tool_type, "web_search");
    assert_eq!(facts.entries[0].model_call_count, 1);
    assert_eq!(facts.entries[0].provider_attempts.len(), 1);
    assert_eq!(facts.entries[0].provider_attempts[0].provider, "exa");
    assert_eq!(facts.entries[0].provider_attempts[0].attempted_count, 1);
    assert_eq!(facts.entries[0].provider_attempts[0].succeeded_count, 1);
    assert_eq!(facts.entries[0].executions.len(), 1);
    assert_eq!(
        facts.entries[0].executions[0].status,
        crate::usage::ToolExecutionStatus::Succeeded
    );
}

#[async_trait]
impl IdentityStore for UnusedIdentityStore {
    async fn lookup_apikey_id(
        &self,
        _key_hash: [u8; 32],
    ) -> Result<Option<i64>, IdentityStoreError> {
        Ok(None)
    }

    async fn load_snapshot(
        &self,
        _apikey_id: i64,
    ) -> Result<Option<ApiKeySnapshotWire>, IdentityStoreError> {
        Ok(None)
    }

    async fn hydrate_apikey_id(
        &self,
        _key_hash: [u8; 32],
    ) -> Result<Option<i64>, IdentityStoreError> {
        Ok(None)
    }
}

impl Body for PanickingBody {
    type Data = Bytes;
    type Error = Infallible;

    fn poll_frame(
        self: Pin<&mut Self>,
        _context: &mut Context<'_>,
    ) -> Poll<Option<Result<Frame<Self::Data>, Self::Error>>> {
        panic!("injected response body panic");
    }
}

impl Body for LastFrameBody {
    type Data = Bytes;
    type Error = Infallible;

    fn poll_frame(
        mut self: Pin<&mut Self>,
        _context: &mut Context<'_>,
    ) -> Poll<Option<Result<Frame<Self::Data>, Self::Error>>> {
        self.0
            .take()
            .map(Frame::data)
            .map(Ok)
            .map_or(Poll::Pending, |frame| Poll::Ready(Some(frame)))
    }

    fn is_end_stream(&self) -> bool {
        self.0.is_none()
    }
}

impl Body for QueuedBody {
    type Data = Bytes;
    type Error = Infallible;

    fn poll_frame(
        mut self: Pin<&mut Self>,
        _context: &mut Context<'_>,
    ) -> Poll<Option<Result<Frame<Self::Data>, Self::Error>>> {
        self.0
            .pop_front()
            .map(Frame::data)
            .map(Ok)
            .map_or(Poll::Ready(None), |frame| Poll::Ready(Some(frame)))
    }

    fn is_end_stream(&self) -> bool {
        self.0.is_empty()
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

#[test]
fn managed_web_search_capability_failures_degrade_in_priority_order() {
    assert_eq!(
        managed_web_search_unavailable_reason(false, false),
        Some("model_disabled")
    );
    assert_eq!(
        managed_web_search_unavailable_reason(true, false),
        Some("backend_unavailable")
    );
    assert_eq!(managed_web_search_unavailable_reason(true, true), None);
}

#[tokio::test]
async fn managed_web_search_chat_runs_provider_search_follow_up_and_usage() {
    let model = "chat-managed-model";
    let request = json!({
        "model": model,
        "messages": [{"role":"user","content":"What changed today?"}],
        "stream": false,
        "tools": [{
            "type":"function",
            "function":{
                "name":"web_search",
                "description":"Search the public web for current information.",
                "parameters":{
                    "type":"object",
                    "properties":{"query":{"type":"string","minLength":1}},
                    "required":["query"],
                    "additionalProperties":false
                }
            }
        }],
        "tool_choice":"auto"
    });
    let planning = json!({
        "id":"chat-plan","object":"chat.completion","model":model,
        "choices":[{"index":0,"message":{"role":"assistant","content":null,"tool_calls":[{
            "id":"call-chat-1","type":"function","function":{"name":"web_search","arguments":"{\"query\":\"current release\"}"}
        }]},"finish_reason":"tool_calls"}],
        "usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}
    });
    let final_response = json!({
        "id":"chat-final","object":"chat.completion","model":model,
        "choices":[{"index":0,"message":{"role":"assistant","content":"Final chat answer"},"finish_reason":"stop"}],
        "usage":{"prompt_tokens":7,"completion_tokens":4,"total_tokens":11}
    });
    let (body, requests, queries, report) = run_managed_search_json(
        "/v1/chat/completions",
        model,
        request,
        planning,
        final_response,
    )
    .await;

    assert_eq!(
        body["choices"][0]["message"]["content"],
        "Final chat answer"
    );
    assert_eq!(queries, ["current release"]);
    assert_eq!(requests.len(), 2);
    assert_eq!(requests[0].path, "/v1/chat/completions");
    assert_eq!(requests[0].body["stream"], false);
    assert_eq!(
        requests[0].body["tools"][0]["function"]["name"],
        "web_search"
    );
    assert!(requests[1].body.get("tools").is_none());
    assert_eq!(requests[1].body["messages"][2]["role"], "tool");
    assert_eq!(
        requests[1].body["messages"][2]["tool_call_id"],
        "call-chat-1"
    );
    assert_eq!(report.request_path, "/v1/chat/completions");
    assert_eq!(report.token_detail.usage["prompt_tokens"], 10);
    assert_eq!(report.token_detail.usage["completion_tokens"], 6);
    assert_eq!(report.token_detail.usage["total_tokens"], 16);
    assert_managed_search_facts(&report, Family::OpenAi);
}

#[tokio::test]
async fn managed_web_search_responses_runs_provider_search_follow_up_and_usage() {
    let model = "responses-managed-model";
    let request = json!({
        "model": model,
        "input": "What changed today?",
        "stream": false,
        "tools": [{"type":"web_search"}],
        "tool_choice":"auto"
    });
    let planning = json!({
        "id":"resp-plan","object":"response","status":"completed","model":model,
        "output":[
            {"id":"reason-plan","type":"reasoning","status":"completed","summary":[]},
            {"id":"fc-plan","type":"function_call","status":"completed","call_id":"call-resp-1","name":"web_search","arguments":"{\"query\":\"current release\"}"}
        ],
        "usage":{"input_tokens":3,"output_tokens":2,"total_tokens":5}
    });
    let final_response = json!({
        "id":"resp-final","object":"response","status":"completed","model":model,
        "output":[{"id":"msg-final","type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","text":"Final responses answer","annotations":[]}]}],
        "usage":{"input_tokens":7,"output_tokens":4,"total_tokens":11}
    });
    let (body, requests, queries, report) =
        run_managed_search_json("/v1/responses", model, request, planning, final_response).await;

    assert_eq!(
        body["output"][0]["content"][0]["text"],
        "Final responses answer"
    );
    assert_eq!(queries, ["current release"]);
    assert_eq!(requests.len(), 2);
    assert_eq!(requests[0].path, "/v1/responses");
    assert_eq!(requests[0].body["stream"], false);
    assert_eq!(requests[0].body["tools"][0]["type"], "function");
    assert_eq!(requests[0].body["tools"][0]["name"], "web_search");
    assert!(requests[1].body.get("tools").is_none());
    assert!(
        requests[1].body["input"]
            .as_array()
            .unwrap()
            .iter()
            .any(|item| {
                item["type"] == "function_call_output" && item["call_id"] == "call-resp-1"
            })
    );
    assert_eq!(report.request_path, "/v1/responses");
    assert_eq!(report.token_detail.usage["input_tokens"], 10);
    assert_eq!(report.token_detail.usage["output_tokens"], 6);
    assert_eq!(report.token_detail.usage["total_tokens"], 16);
    assert_managed_search_facts(&report, Family::OpenAi);
}

#[tokio::test]
async fn managed_web_search_messages_runs_provider_search_follow_up_and_usage() {
    let model = "messages-managed-model";
    let request = json!({
        "model": model,
        "max_tokens": 256,
        "messages": [{"role":"user","content":"What changed today?"}],
        "stream": false,
        "tools": [{"type":"web_search_20250305","name":"web_search","max_uses":5}],
        "tool_choice":{"type":"auto"}
    });
    let planning = json!({
        "id":"msg-plan","type":"message","role":"assistant","model":model,
        "content":[{"type":"tool_use","id":"tool-msg-1","name":"web_search","input":{"query":"current release"}}],
        "stop_reason":"tool_use","stop_sequence":null,
        "usage":{"input_tokens":3,"output_tokens":2}
    });
    let final_response = json!({
        "id":"msg-final","type":"message","role":"assistant","model":model,
        "content":[{"type":"text","text":"Final messages answer"}],
        "stop_reason":"end_turn","stop_sequence":null,
        "usage":{"input_tokens":7,"output_tokens":4}
    });
    let (body, requests, queries, report) =
        run_managed_search_json("/v1/messages", model, request, planning, final_response).await;

    assert_eq!(body["content"][0]["text"], "Final messages answer");
    assert_eq!(queries, ["current release"]);
    assert_eq!(requests.len(), 2);
    assert_eq!(requests[0].path, "/v1/messages");
    assert_eq!(requests[0].body["stream"], false);
    assert_eq!(requests[0].body["tools"][0]["name"], "web_search");
    assert!(requests[0].body["tools"][0].get("type").is_none());
    assert!(requests[1].body.get("tools").is_none());
    let messages = requests[1].body["messages"].as_array().unwrap();
    assert_eq!(messages[1]["role"], "assistant");
    assert_eq!(messages[2]["content"][0]["type"], "tool_result");
    assert_eq!(messages[2]["content"][0]["tool_use_id"], "tool-msg-1");
    assert_eq!(report.request_path, "/v1/messages");
    assert_eq!(report.token_detail.usage["input_tokens"], 10);
    assert_eq!(report.token_detail.usage["output_tokens"], 6);
    assert_managed_search_facts(&report, Family::Anthropic);
}

#[tokio::test]
async fn managed_web_search_responses_stream_runs_full_follow_up() {
    let model = "responses-stream-model";
    let request = json!({
        "model":model,"input":"What changed today?","stream":true,
        "tools":[{"type":"web_search"}],"tool_choice":"auto"
    });
    let planning = json!({
        "id":"resp-plan","object":"response","status":"completed","model":model,
        "output":[{"id":"fc-plan","type":"function_call","status":"completed","call_id":"call-resp-stream","name":"web_search","arguments":"{\"query\":\"current release\"}"}],
        "usage":{"input_tokens":3,"output_tokens":2,"total_tokens":5}
    });
    let final_response = json!({
        "id":"resp-final","object":"response","status":"completed","model":model,
        "output":[{"id":"msg-final","type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","text":"Streamed responses answer","annotations":[]}]}],
        "usage":{"input_tokens":7,"output_tokens":4,"total_tokens":11}
    });
    let stream = [
        ("response.created", json!({"type":"response.created","sequence_number":0,"response":{"id":"resp-final","object":"response","status":"in_progress","model":model,"output":[],"usage":null}})),
        ("response.output_item.added", json!({"type":"response.output_item.added","sequence_number":1,"output_index":0,"item":{"id":"msg-final","type":"message","status":"in_progress","role":"assistant","content":[]}})),
        ("response.content_part.added", json!({"type":"response.content_part.added","sequence_number":2,"item_id":"msg-final","output_index":0,"content_index":0,"part":{"type":"output_text","text":"","annotations":[]}})),
        ("response.output_text.delta", json!({"type":"response.output_text.delta","sequence_number":3,"item_id":"msg-final","output_index":0,"content_index":0,"delta":"Streamed responses answer"})),
        ("response.output_text.done", json!({"type":"response.output_text.done","sequence_number":4,"item_id":"msg-final","output_index":0,"content_index":0,"text":"Streamed responses answer"})),
        ("response.content_part.done", json!({"type":"response.content_part.done","sequence_number":5,"item_id":"msg-final","output_index":0,"content_index":0,"part":{"type":"output_text","text":"Streamed responses answer","annotations":[]}})),
        ("response.output_item.done", json!({"type":"response.output_item.done","sequence_number":6,"output_index":0,"item":final_response["output"][0]})),
        ("response.completed", json!({"type":"response.completed","sequence_number":7,"response":final_response})),
    ]
    .into_iter()
    .map(|(event, value)| format!("event: {event}\ndata: {value}\n\n"))
    .collect::<String>();
    let (body, requests, queries, report) = run_managed_search_stream(
        "/v1/responses",
        model,
        request,
        vec![json_reply(planning), sse_reply(stream)],
    )
    .await;

    assert!(body.contains("event: response.output_text.delta"));
    assert!(body.contains("Streamed responses answer"));
    assert_eq!(queries, ["current release"]);
    assert_eq!(requests.len(), 2);
    assert_eq!(requests[0].body["stream"], false);
    assert_eq!(requests[1].body["stream"], true);
    assert_eq!(report.token_detail.usage["input_tokens"], 10);
    assert_eq!(report.token_detail.usage["output_tokens"], 6);
    assert_eq!(report.token_detail.usage["total_tokens"], 16);
    assert_managed_search_facts(&report, Family::OpenAi);
}

#[tokio::test]
async fn managed_web_search_messages_stream_runs_full_follow_up() {
    let model = "messages-stream-model";
    let request = json!({
        "model":model,"max_tokens":256,"messages":[{"role":"user","content":"What changed today?"}],"stream":true,
        "tools":[{"type":"web_search_20250305","name":"web_search"}],"tool_choice":{"type":"auto"}
    });
    let planning = json!({
        "id":"msg-plan","type":"message","role":"assistant","model":model,
        "content":[{"type":"tool_use","id":"tool-msg-stream","name":"web_search","input":{"query":"current release"}}],
        "stop_reason":"tool_use","stop_sequence":null,"usage":{"input_tokens":3,"output_tokens":2}
    });
    let frames = [
        ("message_start", json!({"type":"message_start","message":{"id":"msg-final","type":"message","role":"assistant","model":model,"content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":7,"output_tokens":0}}})),
        ("content_block_start", json!({"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}})),
        ("content_block_delta", json!({"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Streamed messages answer"}})),
        ("content_block_stop", json!({"type":"content_block_stop","index":0})),
        ("message_delta", json!({"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":4}})),
        ("message_stop", json!({"type":"message_stop"})),
    ]
    .into_iter()
    .map(|(event, value)| format!("event: {event}\ndata: {value}\n\n"))
    .collect::<String>();
    let (body, requests, queries, report) = run_managed_search_stream(
        "/v1/messages",
        model,
        request,
        vec![json_reply(planning), sse_reply(frames)],
    )
    .await;

    assert!(body.contains("event: content_block_delta"));
    assert!(body.contains("Streamed messages answer"));
    assert!(!body.contains("[DONE]"));
    assert_eq!(queries, ["current release"]);
    assert_eq!(requests.len(), 2);
    assert_eq!(requests[0].body["stream"], false);
    assert_eq!(requests[1].body["stream"], true);
    assert_eq!(report.token_detail.usage["input_tokens"], 10);
    assert_eq!(report.token_detail.usage["output_tokens"], 6);
    assert_managed_search_facts(&report, Family::Anthropic);
}

#[tokio::test]
async fn managed_web_search_responses_no_call_builds_protocol_sse() {
    let model = "responses-synthetic-model";
    let request = json!({
        "model":model,"input":"Answer without searching","stream":true,
        "tools":[{"type":"web_search"}],"tool_choice":"auto"
    });
    let planning = json!({
        "id":"resp-no-call","object":"response","status":"completed","model":model,
        "output":[
            {"id":"reason-no-call","type":"reasoning","status":"completed","summary":[]},
            {"id":"msg-no-call","type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","text":"No search needed","annotations":[]}]}
        ],
        "usage":{"input_tokens":4,"output_tokens":3,"total_tokens":7}
    });
    let (body, requests, queries, report) =
        run_managed_search_stream("/v1/responses", model, request, vec![json_reply(planning)])
            .await;

    assert_eq!(requests.len(), 1);
    assert!(queries.is_empty());
    assert!(body.contains("event: response.in_progress"));
    assert!(body.contains("event: response.output_item.added"));
    assert!(body.contains("event: response.content_part.added"));
    assert!(body.contains("event: response.output_text.done"));
    assert!(body.contains("\"item_id\":\"msg-no-call\""));
    assert!(body.contains("event: response.completed"));
    assert!(report.tool_facts.is_none());
    assert_eq!(report.token_detail.usage["total_tokens"], 7);
}

#[tokio::test]
async fn non_stream_response_waits_for_ack_and_failed_ack_returns_502() {
    for fail in [false, true] {
        let model = "gated-json-model";
        let planning = json!({
            "id":"resp-gated","object":"response","status":"completed","model":model,
            "output":[{"id":"msg-gated","type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","text":"Ready","annotations":[]}]}],
            "usage":{"input_tokens":4,"output_tokens":3,"total_tokens":7}
        });
        let mut harness = managed_search_harness(model, vec![json_reply(planning)]).await;
        let (release_tx, release_rx) = watch::channel(false);
        let uploader = GatedUploader {
            reports: Arc::new(Mutex::new(Vec::new())),
            started: Arc::new(Notify::new()),
            release: release_rx,
            fail,
        };
        let reporter = UsageReporter::new(uploader.clone());
        harness.engine.reporter = reporter.clone();
        let request = managed_search_request(
            "/v1/responses",
            "gated-json-request",
            json!({"model":model,"input":"Answer","stream":false,"tools":[{"type":"web_search"}],"tool_choice":"auto"}),
        );
        let pending = tokio::spawn(async move { harness.engine.handle(request).await });
        uploader.started.notified().await;
        assert!(
            !pending.is_finished(),
            "headers must wait for Platform acknowledgement"
        );
        assert_eq!(
            uploader.reports.lock().unwrap()[0].token_detail.usage["total_tokens"],
            7
        );
        release_tx.send(true).unwrap();
        let response = pending.await.unwrap();
        let status = response.status();
        let body = response.into_body().collect().await.unwrap().to_bytes();
        if fail {
            assert_eq!(status, StatusCode::BAD_GATEWAY);
            assert_eq!(
                serde_json::from_slice::<Value>(&body).unwrap()["error"]["code"],
                "usage_report_failed"
            );
        } else {
            assert_eq!(status, StatusCode::OK);
            assert!(String::from_utf8_lossy(&body).contains("Ready"));
        }
        assert_eq!(reporter.pending(), 0);
    }
}

#[tokio::test]
async fn managed_web_search_messages_invalid_tool_uses_anthropic_error_without_provider_call() {
    let model = "messages-error-model";
    let harness = managed_search_harness(model, vec![]).await;
    let request = json!({
        "model":model,"max_tokens":256,"messages":[{"role":"user","content":"latest"}],
        "tools":[{"type":"web_search_20250305","name":"web_search","max_uses":0}]
    });
    let response = harness
        .engine
        .handle(managed_search_request(
            "/v1/messages",
            "request-anthropic-error",
            request,
        ))
        .await;
    assert_eq!(response.status(), StatusCode::BAD_REQUEST);
    assert_eq!(response.headers()[CONTENT_TYPE], "application/json");
    assert_eq!(response.headers()["request-id"], "request-anthropic-error");
    assert_eq!(
        response.headers()["x-request-id"],
        "request-anthropic-error"
    );
    let body = response
        .into_body()
        .collect()
        .await
        .expect("error body")
        .to_bytes();
    let body: Value = serde_json::from_slice(&body).expect("Anthropic error JSON");
    assert_eq!(body["type"], "error");
    assert_eq!(body["error"]["type"], "invalid_request_error");
    assert_eq!(body["request_id"], "request-anthropic-error");
    assert!(
        harness
            .provider
            .requests
            .lock()
            .expect("request mutex poisoned")
            .is_empty()
    );
    assert!(
        harness
            .queries
            .lock()
            .expect("query mutex poisoned")
            .is_empty()
    );
    harness.reporter.shutdown(Duration::from_secs(1)).await;
}

#[tokio::test]
async fn managed_web_search_stream_codec_failure_returns_protocol_json_error() {
    let model = "messages-codec-error-model";
    let planning = json!({
        "id":"msg-invalid","type":"message","role":"assistant","model":model,
        "content":[{"type":"text"}],"stop_reason":"end_turn","stop_sequence":null,
        "usage":{"input_tokens":2,"output_tokens":1}
    });
    let harness = managed_search_harness(model, vec![json_reply(planning)]).await;
    let request = json!({
        "model":model,"max_tokens":256,"messages":[{"role":"user","content":"latest"}],"stream":true,
        "tools":[{"type":"web_search_20250305","name":"web_search"}]
    });
    let response = harness
        .engine
        .handle(managed_search_request(
            "/v1/messages",
            "request-codec-error",
            request,
        ))
        .await;
    assert_eq!(response.status(), StatusCode::BAD_GATEWAY);
    assert_eq!(response.headers()[CONTENT_TYPE], "application/json");
    let body = response
        .into_body()
        .collect()
        .await
        .expect("codec error body")
        .to_bytes();
    let body: Value = serde_json::from_slice(&body).expect("Anthropic error JSON");
    assert_eq!(body["type"], "error");
    assert_eq!(body["error"]["type"], "api_error");
    assert_eq!(body["error"]["code"], "invalid_web_search_stream");
    assert_eq!(
        harness
            .provider
            .requests
            .lock()
            .expect("request mutex poisoned")
            .len(),
        1
    );
    harness.reporter.shutdown(Duration::from_secs(1)).await;
}

#[test]
fn payment_required_errors_explain_scope_and_remediation() {
    let authorized_snapshot = || {
        let mut snapshot = valid_snapshot(1, "user-1", 1, 0);
        snapshot.config.authorized_models_present = true;
        snapshot.config.authorized_models = vec!["model-1".into()];
        snapshot
    };

    let mut quota = authorized_snapshot();
    quota.config.status = ApiKeyStatus::QuotaExceeded;

    let mut day = authorized_snapshot();
    day.config.spend_limits.day_cents = 100;
    day.spend.day_cents = 100;

    let mut d7 = authorized_snapshot();
    d7.config.spend_limits.d7_cents = 700;
    d7.spend.d7_cents = 700;

    let mut d30 = authorized_snapshot();
    d30.config.spend_limits.d30_cents = 3_000;
    d30.spend.d30_cents = 3_000;

    let cases = [
        (
            quota,
            "API key quota is exhausted; review or increase the API key quota before retrying",
            "quota_exceeded",
        ),
        (
            day,
            "API key daily spend limit reached; increase the limit or retry after it resets",
            "day_limit_reached",
        ),
        (
            d7,
            "API key rolling 7-day spend limit reached; increase the limit or retry after usage falls below it",
            "d7_limit_reached",
        ),
        (
            d30,
            "API key rolling 30-day spend limit reached; increase the limit or retry after usage falls below it",
            "d30_limit_reached",
        ),
    ];

    for (snapshot, message, code) in cases {
        assert_eq!(
            funding_error(&snapshot),
            Some((StatusCode::PAYMENT_REQUIRED, message, code))
        );
    }
}

#[tokio::test]
async fn request_panic_becomes_500_without_escaping_boundary() {
    let mut registry = Registry::default();
    let metrics = Arc::new(GatewayMetrics::register(&mut registry));
    let response = recover_request_panic(
        async {
            panic!("injected request panic");
            #[allow(unreachable_code)]
            with_request_id(
                json_error(StatusCode::OK, "unreachable", "unreachable"),
                "panic-request",
            )
        },
        metrics,
        "panic-request",
    )
    .await;

    assert_eq!(response.status(), StatusCode::INTERNAL_SERVER_ERROR);
    assert_eq!(response.headers()["x-request-id"], "panic-request");
    let body = response
        .into_body()
        .collect()
        .await
        .expect("panic response body")
        .to_bytes();
    assert_eq!(
        serde_json::from_slice::<Value>(&body).expect("panic response JSON"),
        json!({"error":{"message":"internal gateway error","code":"internal_gateway_error"}})
    );

    let mut text = String::new();
    prometheus_client::encoding::text::encode(&mut text, &registry).expect("metrics");
    assert!(text.contains("tclaw_gateway_recovered_panics_total{boundary=\"request\"} 1"));
}

#[tokio::test]
async fn response_body_panic_is_returned_as_body_error_once() {
    let mut registry = Registry::default();
    let metrics = Arc::new(GatewayMetrics::register(&mut registry));
    let inner = PanickingBody
        .map_err(|never| -> BoxError { match never {} })
        .boxed_unsync();
    let mut body = PanicShieldBody::new(inner, metrics, "body-panic-request".into());

    let first = std::future::poll_fn(|context| Pin::new(&mut body).poll_frame(context)).await;
    assert!(first.expect("one terminal body result").is_err());
    let second = std::future::poll_fn(|context| Pin::new(&mut body).poll_frame(context)).await;
    assert!(second.is_none());

    let mut text = String::new();
    prometheus_client::encoding::text::encode(&mut text, &registry).expect("metrics");
    assert!(text.contains("tclaw_gateway_recovered_panics_total{boundary=\"response_body\"} 1"));
}

#[tokio::test]
async fn final_data_frame_completes_non_stream_usage_before_body_drop() {
    let uploader = CaptureUploader::default();
    let reporter = UsageReporter::new(uploader.clone());
    let mut registry = Registry::default();
    let metrics = Arc::new(GatewayMetrics::register(&mut registry));
    let token_metrics = Arc::new(TokenMetricsPool::register(
        &mut registry,
        TokenMetricsConfig::default(),
    ));
    let request_started = RequestStarted {
        monotonic: Instant::now(),
        utc: DateTime::parse_from_rfc3339("2026-08-16T21:34:56.123456789Z")
            .expect("fixed request start")
            .with_timezone(&Utc),
    };
    let finalizer = Finalizer::new(
        valid_snapshot(1, "user-1", 1, 0),
        RequestMetadata {
            request_id: "request-final-frame".into(),
            trace_id: None,
            client_ip: String::new(),
            lyra_execution_id: String::new(),
            lyra_parent_request_id: String::new(),
        },
        "/v1/chat/completions".into(),
        "model-1".into(),
        "model-1".into(),
        false,
        request_started,
        StatusCode::OK,
        reporter.clone(),
        Arc::new(Manager::new(ManagerConfig::new("instance-1"))),
        Permit::default(),
        Observability {
            metrics,
            token_metrics,
            drain: None,
        },
        None,
    );
    let payload = Bytes::from_static(
        br#"{"model":"model-1","usage":{"prompt_tokens":2,"completion_tokens":1}}"#,
    );
    let mut body = ObservedBody::plain(
        LastFrameBody(Some(payload.clone())),
        finalizer,
        Duration::from_secs(10 * 60),
    );

    let frame = std::future::poll_fn(|context| Pin::new(&mut body).poll_frame(context))
        .await
        .expect("final data frame")
        .expect("infallible body");
    assert_eq!(frame.into_data().expect("data frame"), payload);
    drop(body);
    reporter.shutdown(Duration::from_secs(1)).await;

    let reports = uploader.0.lock().expect("capture mutex poisoned");
    assert_eq!(reports.len(), 1);
    assert_eq!(reports[0].status, "success");
    assert_eq!(reports[0].ts, "2026-08-16T21:34:56.123456789Z");
    assert_eq!(reports[0].token_detail.usage["prompt_tokens"], 2);
}

#[tokio::test]
async fn openai_finish_reason_waits_for_later_usage_and_platform_ack_before_done() {
    let (release_tx, release_rx) = watch::channel(false);
    let uploader = GatedUploader {
        reports: Arc::new(Mutex::new(Vec::new())),
        started: Arc::new(Notify::new()),
        release: release_rx,
        fail: false,
    };
    let reporter = UsageReporter::new(uploader.clone());
    let first = Bytes::from_static(b"data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n");
    let finish = Bytes::from_static(b"data: {\"choices\":[{\"finish_reason\":\"stop\"}]}\n\n");
    let usage =
        Bytes::from_static(b"data: {\"usage\":{\"prompt_tokens\":7,\"completion_tokens\":2}}\n\n");
    let done = Bytes::from_static(b"data: [DONE]\n\n");
    let mut body = ObservedBody::stream(
        QueuedBody(VecDeque::from([
            first.clone(),
            finish.clone(),
            usage.clone(),
            done.clone(),
        ])),
        gated_stream_finalizer(reporter.clone(), "/v1/chat/completions", "gated-openai"),
        Duration::from_secs(1),
    );
    let delivered_first = std::future::poll_fn(|context| Pin::new(&mut body).poll_frame(context))
        .await
        .unwrap()
        .unwrap();
    assert_eq!(delivered_first.into_data().unwrap(), first);
    let pending = tokio::spawn(async move { body.collect().await });
    uploader.started.notified().await;
    assert!(
        !pending.is_finished(),
        "success tail must wait for Platform acknowledgement"
    );
    let report = uploader.reports.lock().unwrap()[0].clone();
    assert_eq!(report.token_detail.usage["prompt_tokens"], 7);
    assert_eq!(report.token_detail.usage["completion_tokens"], 2);
    release_tx.send(true).unwrap();
    let tail = pending.await.unwrap().unwrap().to_bytes();
    let expected = [finish.as_ref(), usage.as_ref(), done.as_ref()].concat();
    assert_eq!(tail.as_ref(), expected);
    assert_eq!(reporter.pending(), 0);
}

#[tokio::test]
async fn anthropic_message_stop_waits_for_ack_and_failed_ack_errors_body() {
    let (release_tx, release_rx) = watch::channel(false);
    let uploader = GatedUploader {
        reports: Arc::new(Mutex::new(Vec::new())),
        started: Arc::new(Notify::new()),
        release: release_rx,
        fail: true,
    };
    let reporter = UsageReporter::new(uploader.clone());
    let first = Bytes::from_static(b"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"text\":\"hello\"}}\n\n");
    let usage = Bytes::from_static(b"event: message_delta\ndata: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":3}}\n\n");
    let stop = Bytes::from_static(b"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n");
    let mut body = ObservedBody::stream(
        QueuedBody(VecDeque::from([first.clone(), usage, stop])),
        gated_stream_finalizer(reporter.clone(), "/v1/messages", "gated-anthropic"),
        Duration::from_secs(1),
    );
    let delivered_first = std::future::poll_fn(|context| Pin::new(&mut body).poll_frame(context))
        .await
        .unwrap()
        .unwrap();
    assert_eq!(delivered_first.into_data().unwrap(), first);
    let pending = tokio::spawn(async move { body.collect().await });
    uploader.started.notified().await;
    assert!(
        !pending.is_finished(),
        "terminal event must wait for Platform acknowledgement"
    );
    assert_eq!(
        uploader.reports.lock().unwrap()[0].token_detail.usage["output_tokens"],
        3
    );
    release_tx.send(true).unwrap();
    assert!(
        pending.await.unwrap().is_err(),
        "failed acknowledgement must fail the stream body"
    );
    assert_eq!(reporter.pending(), 0);
}

#[tokio::test]
async fn client_drop_drains_resource_response_and_reports_billable_usage() {
    let uploader = CaptureUploader::default();
    let reporter = UsageReporter::new(uploader.clone());
    let mut registry = Registry::default();
    let drain = DrainController::new();
    let observability = Observability {
        metrics: Arc::new(GatewayMetrics::register(&mut registry)),
        token_metrics: Arc::new(TokenMetricsPool::register(
            &mut registry,
            TokenMetricsConfig::default(),
        )),
        drain: Some(drain.clone()),
    };
    let finalizer = Finalizer::new(
        valid_snapshot(1, "user-1", 1, 0),
        RequestMetadata {
            request_id: "request-client-cancel".into(),
            trace_id: None,
            client_ip: String::new(),
            lyra_execution_id: String::new(),
            lyra_parent_request_id: String::new(),
        },
        "/v1/chat/completions".into(),
        "model-1".into(),
        "model-1".into(),
        false,
        RequestStarted::now(),
        StatusCode::OK,
        reporter.clone(),
        Arc::new(Manager::new(ManagerConfig::new("instance-client-cancel"))),
        Permit::default(),
        observability,
        None,
    );
    let mut body = ObservedBody::plain(
        QueuedBody(VecDeque::from([
            Bytes::from_static(br#"{"model":"model-1","usage":{"prompt_tokens":"#),
            Bytes::from_static(br#"2,"completion_tokens":1}}"#),
        ])),
        finalizer,
        Duration::from_secs(10 * 60),
    );

    let first = std::future::poll_fn(|context| Pin::new(&mut body).poll_frame(context))
        .await
        .expect("first resource frame")
        .expect("infallible body");
    assert!(!first.into_data().expect("data frame").is_empty());
    drop(body);

    assert_eq!(drain.status(reporter.pending()).upstream_body_drains, 1);
    tokio::time::timeout(Duration::from_secs(1), async {
        loop {
            let status = drain.status(reporter.pending());
            if status.upstream_body_drains == 0 {
                break;
            }
            tokio::task::yield_now().await;
        }
    })
    .await
    .expect("background resource drain and durable usage upload");
    reporter.shutdown(Duration::from_secs(1)).await;
    assert_eq!(drain.status(reporter.pending()).usage_reports_inflight, 0);

    let reports = uploader.0.lock().expect("capture mutex poisoned");
    assert_eq!(reports.len(), 1);
    assert_eq!(reports[0].schema_version, 3);
    assert_eq!(reports[0].status, "success");
    assert_eq!(reports[0].delivery_status, "cancelled_by_client");
    assert_eq!(reports[0].token_detail.usage["prompt_tokens"], 2);
    assert_eq!(reports[0].token_detail.usage["completion_tokens"], 1);
}

fn cancellation_drain_harness(
    request_id: &str,
    is_stream: bool,
) -> (UsageReporter, CaptureUploader, DrainController, Finalizer) {
    let uploader = CaptureUploader::default();
    let reporter = UsageReporter::new(uploader.clone());
    let mut registry = Registry::default();
    let drain = DrainController::new();
    let finalizer = Finalizer::new(
        valid_snapshot(1, "user-1", 1, 0),
        RequestMetadata {
            request_id: request_id.into(),
            trace_id: None,
            client_ip: String::new(),
            lyra_execution_id: String::new(),
            lyra_parent_request_id: String::new(),
        },
        "/v1/chat/completions".into(),
        "model-1".into(),
        "model-1".into(),
        is_stream,
        RequestStarted::now(),
        StatusCode::OK,
        reporter.clone(),
        Arc::new(Manager::new(ManagerConfig::new(request_id))),
        Permit::default(),
        Observability {
            metrics: Arc::new(GatewayMetrics::register(&mut registry)),
            token_metrics: Arc::new(TokenMetricsPool::register(
                &mut registry,
                TokenMetricsConfig::default(),
            )),
            drain: Some(drain.clone()),
        },
        None,
    );
    (reporter, uploader, drain, finalizer)
}

#[tokio::test(start_paused = true)]
async fn cancelled_client_waits_for_complete_billing_while_resource_data_stays_active() {
    let (reporter, uploader, drain, finalizer) =
        cancellation_drain_harness("request-cancel-active-resource", false);
    let (sender, receiver) = mpsc::unbounded_channel();
    let body = ObservedBody::plain(
        ChannelBody(receiver),
        finalizer,
        Duration::from_secs(10 * 60),
    );
    drop(body);
    tokio::task::yield_now().await;
    assert_eq!(drain.status(reporter.pending()).upstream_body_drains, 1);

    time::advance(Duration::from_secs(9 * 60)).await;
    tokio::task::yield_now().await;
    assert_eq!(drain.status(reporter.pending()).upstream_body_drains, 1);
    sender
        .send(Bytes::from_static(
            br#"{"model":"model-1","usage":{"prompt_tokens":2,"#,
        ))
        .expect("resource body remains connected before ten idle minutes");
    tokio::task::yield_now().await;

    time::advance(Duration::from_secs(9 * 60)).await;
    sender
        .send(Bytes::from_static(br#""completion_tokens":1}}"#))
        .expect("resource body remains connected after more than ten total minutes");
    drop(sender);
    tokio::task::yield_now().await;

    reporter.shutdown(Duration::from_secs(1)).await;
    assert_eq!(drain.status(reporter.pending()).upstream_body_drains, 0);
    let reports = uploader.0.lock().expect("capture mutex poisoned");
    assert_eq!(reports.len(), 1);
    assert_eq!(reports[0].status, "success");
    assert_eq!(reports[0].delivery_status, "cancelled_by_client");
    assert_eq!(reports[0].token_detail.usage["prompt_tokens"], 2);
    assert_eq!(reports[0].token_detail.usage["completion_tokens"], 1);
}

#[tokio::test(start_paused = true)]
async fn cancelled_stream_waits_across_idle_windows_for_terminal_billing_usage() {
    let (reporter, uploader, drain, finalizer) =
        cancellation_drain_harness("request-cancel-active-stream", true);
    let (sender, receiver) = mpsc::unbounded_channel();
    let body = ObservedBody::stream(
        ChannelBody(receiver),
        finalizer,
        Duration::from_secs(10 * 60),
    );
    drop(body);
    tokio::task::yield_now().await;

    time::advance(Duration::from_secs(9 * 60)).await;
    sender
        .send(Bytes::from_static(
            br#"data: {"choices":[{"delta":{"content":"partial"}}]}

"#,
        ))
        .expect("stream remains connected before ten idle minutes");
    tokio::task::yield_now().await;

    time::advance(Duration::from_secs(9 * 60)).await;
    sender
        .send(Bytes::from_static(
            br#"data: {"model":"model-1","choices":[{"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2}}

data: [DONE]

"#,
        ))
        .expect("stream remains connected after more than ten total minutes");
    drop(sender);
    tokio::task::yield_now().await;

    reporter.shutdown(Duration::from_secs(1)).await;
    assert_eq!(drain.status(reporter.pending()).upstream_body_drains, 0);
    let reports = uploader.0.lock().expect("capture mutex poisoned");
    assert_eq!(reports.len(), 1);
    assert_eq!(reports[0].status, "success");
    assert_eq!(reports[0].delivery_status, "cancelled_by_client");
    assert_eq!(reports[0].token_detail.usage["prompt_tokens"], 3);
    assert_eq!(reports[0].token_detail.usage["completion_tokens"], 2);
}

#[tokio::test(start_paused = true)]
async fn cancelled_client_closes_and_reports_failure_after_ten_idle_minutes() {
    let (reporter, uploader, drain, finalizer) =
        cancellation_drain_harness("request-cancel-idle-resource", false);
    let (sender, receiver) = mpsc::unbounded_channel();
    let body = ObservedBody::plain(
        ChannelBody(receiver),
        finalizer,
        Duration::from_secs(10 * 60),
    );
    drop(body);
    tokio::task::yield_now().await;

    time::advance(Duration::from_secs(10 * 60 - 1)).await;
    tokio::task::yield_now().await;
    assert_eq!(drain.status(reporter.pending()).upstream_body_drains, 1);

    time::advance(Duration::from_secs(1)).await;
    tokio::task::yield_now().await;
    assert_eq!(drain.status(reporter.pending()).upstream_body_drains, 0);
    assert!(sender.send(Bytes::from_static(b"too late")).is_err());

    reporter.shutdown(Duration::from_secs(1)).await;
    let reports = uploader.0.lock().expect("capture mutex poisoned");
    assert_eq!(reports.len(), 1);
    assert_eq!(reports[0].status, "idle_timeout");
    assert_eq!(reports[0].delivery_status, "cancelled_by_client");
    assert!(reports[0].token_detail.usage.is_empty());
}

#[tokio::test]
async fn provider_http_429_report_preserves_model_request_type_and_native_usage() {
    let uploader = CaptureUploader::default();
    let reporter = UsageReporter::new(uploader.clone());
    let mut registry = Registry::default();
    let observability = Observability {
        metrics: Arc::new(GatewayMetrics::register(&mut registry)),
        token_metrics: Arc::new(TokenMetricsPool::register(
            &mut registry,
            TokenMetricsConfig::default(),
        )),
        drain: None,
    };
    let finalizer = Finalizer::new(
        valid_snapshot(1, "user-1", 1, 0),
        RequestMetadata {
            request_id: "request-provider-429".into(),
            trace_id: None,
            client_ip: String::new(),
            lyra_execution_id: String::new(),
            lyra_parent_request_id: String::new(),
        },
        "/v1/chat/completions".into(),
        "provider-limited-model".into(),
        "provider-limited-model".into(),
        false,
        RequestStarted::now(),
        StatusCode::TOO_MANY_REQUESTS,
        reporter.clone(),
        Arc::new(Manager::new(ManagerConfig::new("instance-provider-429"))),
        Permit::default(),
        observability,
        None,
    );
    let payload = Bytes::from_static(
            br#"{"model":"provider-response-model","error":{"message":"rate limited"},"usage":{"prompt_tokens":11,"completion_tokens":2,"provider_sequence":9007199254740993}}"#,
        );
    let mut body = ObservedBody::plain(
        LastFrameBody(Some(payload)),
        finalizer,
        Duration::from_secs(10 * 60),
    );
    let _ = std::future::poll_fn(|context| Pin::new(&mut body).poll_frame(context)).await;
    drop(body);
    reporter.shutdown(Duration::from_secs(1)).await;

    let reports = uploader.0.lock().expect("capture mutex poisoned");
    let report = reports.first().expect("one provider 429 report");
    assert_eq!(report.status, "http_429");
    assert_eq!(report.model, "provider-limited-model");
    assert_eq!(report.response_model, "provider-response-model");
    assert!(!report.is_stream);
    assert_eq!(report.request_path, "/v1/chat/completions");
    assert_eq!(report.token_detail.family, Family::OpenAi);
    assert_eq!(report.token_detail.usage["prompt_tokens"], 11);
    assert_eq!(
        report.token_detail.usage["provider_sequence"],
        json!(9_007_199_254_740_993_u64)
    );
}

#[tokio::test]
async fn incomplete_stream_report_preserves_model_request_type_and_native_usage() {
    let uploader = CaptureUploader::default();
    let reporter = UsageReporter::new(uploader.clone());
    let mut registry = Registry::default();
    let observability = Observability {
        metrics: Arc::new(GatewayMetrics::register(&mut registry)),
        token_metrics: Arc::new(TokenMetricsPool::register(
            &mut registry,
            TokenMetricsConfig::default(),
        )),
        drain: None,
    };
    let finalizer = Finalizer::new(
        valid_snapshot(1, "user-1", 1, 0),
        RequestMetadata {
            request_id: "request-provider-incomplete".into(),
            trace_id: None,
            client_ip: String::new(),
            lyra_execution_id: String::new(),
            lyra_parent_request_id: String::new(),
        },
        "/v1/responses".into(),
        "responses-model".into(),
        "responses-model".into(),
        true,
        RequestStarted::now(),
        StatusCode::OK,
        reporter.clone(),
        Arc::new(Manager::new(ManagerConfig::new(
            "instance-provider-incomplete",
        ))),
        Permit::default(),
        observability,
        None,
    );
    let payload = Bytes::from_static(b"event: response.incomplete\ndata: {\"type\":\"response.incomplete\",\"response\":{\"model\":\"responses-model-20260817\",\"usage\":{\"input_tokens\":17,\"output_tokens\":3,\"input_tokens_details\":{\"cached_tokens\":5}}}}\n\n");
    let mut body = ObservedBody::stream(
        LastFrameBody(Some(payload)),
        finalizer,
        Duration::from_secs(1),
    );
    let _ = std::future::poll_fn(|context| Pin::new(&mut body).poll_frame(context)).await;
    drop(body);
    reporter.shutdown(Duration::from_secs(1)).await;

    let reports = uploader.0.lock().expect("capture mutex poisoned");
    let report = reports.first().expect("one incomplete stream report");
    assert_eq!(report.status, "upstream_error");
    assert_eq!(report.model, "responses-model");
    assert_eq!(report.response_model, "responses-model-20260817");
    assert!(report.is_stream);
    assert_eq!(report.request_path, "/v1/responses");
    assert_eq!(report.token_detail.family, Family::OpenAi);
    assert_eq!(report.token_detail.usage["input_tokens"], 17);
    assert_eq!(
        report.token_detail.usage["input_tokens_details"]["cached_tokens"],
        5
    );
}

#[tokio::test]
async fn failed_terminal_report_preserves_completed_tool_attempt_facts() {
    let uploader = CaptureUploader::default();
    let reporter = UsageReporter::new(uploader.clone());
    let mut registry = Registry::default();
    let observability = Observability {
        metrics: Arc::new(GatewayMetrics::register(&mut registry)),
        token_metrics: Arc::new(TokenMetricsPool::register(
            &mut registry,
            TokenMetricsConfig::default(),
        )),
        drain: None,
    };
    let mut facts = ToolFacts::web_search(2);
    let usage = json!({"costCredits": 1})
        .as_object()
        .expect("usage object")
        .clone();
    facts.record_web_search_execution(
        Some("aliyun_websearch"),
        true,
        Some(&usage),
        ToolExecution::succeeded(1, "2026-08-30T02:00:00.000Z".into(), 100, 5),
    );
    facts.record_web_search_execution(
        Some("aliyun_websearch"),
        true,
        None,
        ToolExecution::failed(
            2,
            "2026-08-30T02:00:00.100Z".into(),
            50,
            true,
            "provider_error",
        ),
    );
    let finalizer = Finalizer::new(
        valid_snapshot(1, "user-1", 1, 0),
        RequestMetadata {
            request_id: "request-tool-facts-failed".into(),
            trace_id: None,
            client_ip: String::new(),
            lyra_execution_id: String::new(),
            lyra_parent_request_id: String::new(),
        },
        "/v1/chat/completions".into(),
        "chat-model".into(),
        "chat-model".into(),
        false,
        RequestStarted::now(),
        StatusCode::BAD_GATEWAY,
        reporter.clone(),
        Arc::new(Manager::new(ManagerConfig::new("instance-tool-facts"))),
        Permit::default(),
        observability,
        None,
    )
    .with_tool_facts(Some(facts));
    finalizer
        .finish(
            "web_search_error",
            ParseResult::default(),
            None,
            DELIVERY_UNKNOWN,
        )
        .await
        .expect("usage report acknowledged");
    reporter.shutdown(Duration::from_secs(1)).await;

    let reports = uploader.0.lock().expect("capture mutex poisoned");
    let facts = reports[0].tool_facts.as_ref().expect("tool facts");
    assert_eq!(facts.entries[0].model_call_count, 2);
    assert_eq!(facts.entries[0].provider_attempts[0].attempted_count, 2);
    assert_eq!(facts.entries[0].provider_attempts[0].succeeded_count, 1);
    assert_eq!(facts.version, 2);
    assert_eq!(facts.entries[0].executions.len(), 2);
    assert_eq!(
        facts.entries[0].executions[1].status,
        crate::usage::ToolExecutionStatus::Failed
    );
    assert_eq!(
        facts.entries[0].provider_attempts[0].provider_usage[0]["costCredits"],
        1
    );
}

#[tokio::test]
async fn local_quota_429_report_preserves_parsed_model_and_request_type() {
    let uploader = CaptureUploader::default();
    let reporter = UsageReporter::new(uploader.clone());
    let mut registry = Registry::default();
    let metrics = Arc::new(GatewayMetrics::register(&mut registry));
    let token_metrics = Arc::new(TokenMetricsPool::register(
        &mut registry,
        TokenMetricsConfig::default(),
    ));
    let resolver = Arc::new(Resolver::new(
        Arc::new(UnusedIdentityStore),
        Arc::new(ShardedL1::new(L1Ttls::uniform(Duration::from_secs(1)))),
        Duration::from_secs(1),
    ));
    let engine = GatewayEngine::new(
        resolver,
        Arc::new(Manager::new(ManagerConfig::new("instance-local-429"))),
        SharedTransport::new().expect("provider transport"),
        reporter.clone(),
        GatewayEngineConfig {
            stream_idle_timeout: Duration::from_secs(1),
            text_stream_conversion_enabled: false,
            decision_routing_enabled: false,
            trusted_xff_hops: 0,
            platform_callback_token: Arc::from(""),
            web_search: None,
        },
        metrics,
        token_metrics,
    );
    let decision = Decision {
        mode: crate::quota::DecisionMode::Rejected,
        reason: Some(crate::quota::EmergencyReason::InsufficientCapacity),
        scope: Some(Scope::ApiKey),
        dimension: Some(crate::quota::Dimension::Tpm),
        retry_after_seconds: 1,
        usage: Some(crate::quota::ResourceUsageSnapshot {
            total_limit: 100,
            current_usage: 100,
            observed_usage: Some(100),
            available: 0,
            reserved: 0,
            snapshot_at_ms: 1,
        }),
        local_usage: None,
    };
    let layers = [Layer {
        scope: Scope::ApiKey,
        identity: "user-1".into(),
        authority_identity: "apikey:1".into(),
        generation: 1,
        rpm_limit: 0,
        tpm_limit: 100,
        concurrency_limit: 0,
    }];
    let response = engine
        .quota_error(
            &valid_snapshot(1, "user-1", 1, 0),
            &RequestMetadata {
                request_id: "request-local-429-metadata".into(),
                trace_id: None,
                client_ip: String::new(),
                lyra_execution_id: String::new(),
                lyra_parent_request_id: String::new(),
            },
            "/v1/responses",
            "gpt-quota-limited",
            true,
            RequestStarted::now(),
            &decision,
            &layers,
            17,
            false,
        )
        .await;
    assert_eq!(response.status(), StatusCode::TOO_MANY_REQUESTS);
    reporter.shutdown(Duration::from_secs(1)).await;

    let reports = uploader.0.lock().expect("capture mutex poisoned");
    let report = reports.first().expect("one local 429 report");
    assert_eq!(report.model, "gpt-quota-limited");
    assert!(report.is_stream);
    assert_eq!(report.request_path, "/v1/responses");
    assert_eq!(report.token_detail.family, Family::OpenAi);
}

#[test]
fn models_response_rejects_inactive_keys() {
    for status in [ApiKeyStatus::Disabled, ApiKeyStatus::Rotating] {
        let mut snapshot = valid_snapshot(1, "user-1", 1, 0);
        snapshot.config.status = status;
        let response = models_response(&Method::GET, &snapshot, "inactive-model-list", false);
        assert_eq!(response.status(), StatusCode::FORBIDDEN);
        assert_eq!(response.headers()["x-request-id"], "inactive-model-list");
    }
}

#[test]
fn models_response_lists_only_authorized_gateway_models() {
    let mut snapshot = valid_snapshot(1, "user-1", 1, 0);
    snapshot.config.authorized_models_present = true;
    snapshot.config.authorized_models = vec!["permitted-model".into()];
    snapshot.config.allowed_models = vec!["permitted-model".into()];
    snapshot.config.model_protocols.insert(
        "permitted-model".into(),
        vec!["openai_chat_completions".into()],
    );
    snapshot
        .config
        .model_protocols
        .insert("unsupported-model".into(), vec!["unknown_protocol".into()]);

    let response = models_response(&Method::GET, &snapshot, "request-model-list", false);
    assert_eq!(response.status(), StatusCode::OK);
    let body = response
        .into_body()
        .collect()
        .now_or_never()
        .expect("synchronous body")
        .expect("read body")
        .to_bytes();
    let payload: Value = serde_json::from_slice(&body).expect("model list JSON");
    assert_eq!(
        payload["data"],
        json!([{"id": "permitted-model", "object": "model", "created": 0, "owned_by": "unknown",
            "capabilities": {"chat_completions":true,"responses":false,"embeddings":false,"anthropic_messages":false,"gemini_generate_content":false}, "tools":[]}])
    );
}

#[tokio::test]
async fn models_route_returns_projected_metadata_after_authentication_without_provider_calls() {
    let mut snapshot = valid_snapshot(1, "user-models", 1, 0);
    snapshot.config.upstream_base_url = "http://127.0.0.1:1".into();
    snapshot.config.authorized_models_present = true;
    snapshot.config.authorized_models = vec!["model-a".into()];
    snapshot
        .config
        .model_protocols
        .insert("model-a".into(), vec!["openai_responses".into()]);
    snapshot.config.model_metadata =
        serde_json::from_str(include_str!("../../../../testdata/models_metadata.json"))
            .expect("projection fixture");
    let cache = Arc::new(ShardedL1::new(L1Ttls::uniform(Duration::from_secs(60))));
    assert!(cache.set_snapshot(snapshot));
    let uploader = CaptureUploader::default();
    let reporter = UsageReporter::new(uploader.clone());
    let mut registry = Registry::default();
    let engine = GatewayEngine::new(
        Arc::new(Resolver::new(
            Arc::new(FixedIdentityStore),
            cache,
            Duration::from_secs(1),
        )),
        Arc::new(Manager::new(ManagerConfig::new("instance-models"))),
        SharedTransport::new().expect("provider transport"),
        reporter.clone(),
        GatewayEngineConfig {
            stream_idle_timeout: Duration::from_secs(1),
            text_stream_conversion_enabled: false,
            decision_routing_enabled: false,
            trusted_xff_hops: 0,
            platform_callback_token: Arc::from(""),
            web_search: None,
        },
        Arc::new(GatewayMetrics::register(&mut registry)),
        Arc::new(TokenMetricsPool::register(
            &mut registry,
            TokenMetricsConfig::default(),
        )),
    );
    let unauthenticated = engine
        .handle(
            Request::builder()
                .uri("/v1/models")
                .body(Full::new(Bytes::new()))
                .expect("request"),
        )
        .await;
    assert_eq!(unauthenticated.status(), StatusCode::UNAUTHORIZED);
    let response = engine
        .handle(
            Request::builder()
                .uri("/v1/models")
                .header(AUTHORIZATION, "Bearer test-key")
                .header("x-request-id", "models-route")
                .body(Full::new(Bytes::new()))
                .expect("request"),
        )
        .await;
    assert_eq!(response.status(), StatusCode::OK);
    assert_eq!(response.headers()["x-request-id"], "models-route");
    let raw = response
        .into_body()
        .collect()
        .await
        .expect("response body")
        .to_bytes();
    let body: Value = serde_json::from_slice(&raw).expect("JSON");
    assert_eq!(body["data"][0]["owned_by"], "OpenAI");
    assert_eq!(body["data"][0]["context_window"], 1050000);
    assert!(String::from_utf8_lossy(&raw).contains("123456789012345678.123456"));
    reporter.shutdown(Duration::from_secs(1)).await;
    assert!(uploader.0.lock().expect("usage reports").is_empty());
}

#[tokio::test]
async fn removed_private_route_returns_not_found_before_authentication() {
    let reporter = UsageReporter::new(CaptureUploader::default());
    let mut registry = Registry::default();
    let engine = GatewayEngine::new(
        Arc::new(Resolver::new(
            Arc::new(UnusedIdentityStore),
            Arc::new(ShardedL1::new(L1Ttls::uniform(Duration::from_secs(1)))),
            Duration::from_secs(1),
        )),
        Arc::new(Manager::new(ManagerConfig::new("instance-removed-route"))),
        SharedTransport::new().expect("provider transport"),
        reporter.clone(),
        GatewayEngineConfig {
            stream_idle_timeout: Duration::from_secs(1),
            text_stream_conversion_enabled: false,
            decision_routing_enabled: false,
            trusted_xff_hops: 0,
            platform_callback_token: Arc::from(""),
            web_search: None,
        },
        Arc::new(GatewayMetrics::register(&mut registry)),
        Arc::new(TokenMetricsPool::register(
            &mut registry,
            TokenMetricsConfig::default(),
        )),
    );
    let response = engine
        .handle(
            Request::builder()
                .method(Method::POST)
                .uri("/inner/v1/lyra/invocations")
                .body(Full::new(Bytes::new()))
                .expect("removed route request"),
        )
        .await;
    assert_eq!(response.status(), StatusCode::NOT_FOUND);
    reporter.shutdown(Duration::from_secs(1)).await;
}

#[tokio::test]
async fn decision_routes_fail_closed_before_supplier_or_provider_dispatch() {
    let uploader = CaptureUploader::default();
    let reporter = UsageReporter::new(uploader.clone());
    let mut registry = Registry::default();
    let engine = GatewayEngine::new(
        Arc::new(Resolver::new(
            Arc::new(UnusedIdentityStore),
            Arc::new(ShardedL1::new(L1Ttls::uniform(Duration::from_secs(1)))),
            Duration::from_secs(1),
        )),
        Arc::new(Manager::new(ManagerConfig::new("instance-decision-gate"))),
        SharedTransport::new().expect("provider transport"),
        reporter.clone(),
        GatewayEngineConfig {
            stream_idle_timeout: Duration::from_secs(1),
            text_stream_conversion_enabled: false,
            decision_routing_enabled: false,
            trusted_xff_hops: 0,
            platform_callback_token: Arc::from(""),
            web_search: None,
        },
        Arc::new(GatewayMetrics::register(&mut registry)),
        Arc::new(TokenMetricsPool::register(
            &mut registry,
            TokenMetricsConfig::default(),
        )),
    );
    for path in ["/v1/decisions", "/v1/systemone"] {
        let response = engine
            .handle(
                Request::builder()
                    .method(Method::POST)
                    .uri(path)
                    .header("x-request-id", "decision-test")
                    .body(Full::new(Bytes::from_static(br#"{"stream":true}"#)))
                    .expect("decision request"),
            )
            .await;
        assert_eq!(response.status(), StatusCode::SERVICE_UNAVAILABLE);
        assert_eq!(response.headers()["x-request-id"], "decision-test");
        let body = response
            .into_body()
            .collect()
            .await
            .expect("body")
            .to_bytes();
        let body: Value = serde_json::from_slice(&body).expect("JSON error");
        assert_eq!(body["error"]["code"], "decision_protocol_unavailable");
    }
    reporter.shutdown(Duration::from_secs(1)).await;
    assert!(uploader.0.lock().expect("usage reports").is_empty());
}

#[test]
fn platform_usage_status_preserves_exact_client_error_code() {
    assert_eq!(status_label(StatusCode::BAD_REQUEST), "http_400");
    assert_eq!(status_label(StatusCode::FORBIDDEN), "http_403");
}

#[test]
fn quota_report_detail_uses_coordinator_snapshot() {
    let observed = 157_800;
    let decision = Decision {
        mode: crate::quota::DecisionMode::Rejected,
        reason: Some(crate::quota::EmergencyReason::InsufficientCapacity),
        scope: Some(Scope::ApiKey),
        dimension: Some(crate::quota::Dimension::Tpm),
        retry_after_seconds: 40,
        usage: Some(crate::quota::ResourceUsageSnapshot {
            total_limit: 200_000,
            current_usage: 89_136,
            observed_usage: Some(observed),
            available: 110_864,
            reserved: 44_979,
            snapshot_at_ms: 1_786_908_000_000,
        }),
        local_usage: None,
    };
    let detail = quota_detail(
        &decision,
        &[Layer {
            scope: Scope::ApiKey,
            identity: "apikey:338748160557056".into(),
            authority_identity: String::new(),
            generation: 40,
            rpm_limit: 0,
            tpm_limit: 200_000,
            concurrency_limit: 0,
        }],
        131_594,
        "api_key_tpm_exceeded",
    )
    .expect("classified quota rejection");

    assert_eq!(detail.requested, 131_594);
    assert_eq!(detail.generation, 40);
    assert_eq!(detail.current_usage, Some(89_136));
    assert_eq!(detail.observed_usage, Some(observed));
    assert_eq!(detail.available, Some(110_864));
    assert_eq!(detail.reserved, Some(44_979));
    assert_eq!(detail.source, "quota_coordinator");
}

#[test]
fn metrics_keep_bounded_http_class_after_exact_platform_status() {
    assert_eq!(metrics_outcome("http_400"), "http_4xx");
    assert_eq!(metrics_outcome("http_503"), "http_5xx");
    assert_eq!(metrics_outcome("success"), "success");
}

#[test]
fn forwarded_headers_match_go_reverse_proxy_rewrite() {
    let mut headers = HeaderMap::new();
    headers.insert(HOST, HeaderValue::from_static("gateway.example:8080"));
    headers.append("x-forwarded-for", HeaderValue::from_static("198.51.100.8"));
    headers.append("x-forwarded-for", HeaderValue::from_static("203.0.113.9"));
    apply_forwarded_headers(
        &mut headers,
        Some(crate::server::PeerAddr(SocketAddr::new(
            IpAddr::V4(Ipv4Addr::new(10, 0, 0, 4)),
            44321,
        ))),
        Some("gateway.example:8080"),
    );

    assert_eq!(
        headers["x-forwarded-for"],
        "198.51.100.8, 203.0.113.9, 10.0.0.4"
    );
    assert_eq!(headers["x-forwarded-host"], "gateway.example:8080");
    assert_eq!(headers["x-forwarded-proto"], "http");
}

#[test]
fn trusted_user_id_header_is_stripped_from_provider_response() {
    let mut headers = HeaderMap::new();
    headers.insert("x-apigo-userid", HeaderValue::from_static("must-not-leak"));

    strip_internal_headers(&mut headers);

    assert!(!headers.contains_key("x-apigo-userid"));
}

#[test]
fn transformed_response_headers_drop_stale_entity_metadata() {
    let mut headers = HeaderMap::new();
    headers.insert("content-length", HeaderValue::from_static("46"));
    headers.insert("content-encoding", HeaderValue::from_static("gzip"));
    headers.insert("content-range", HeaderValue::from_static("bytes 0-45/46"));
    headers.insert("transfer-encoding", HeaderValue::from_static("chunked"));
    headers.insert("etag", HeaderValue::from_static("\"old-body\""));
    headers.insert("content-md5", HeaderValue::from_static("old-digest"));
    headers.insert("digest", HeaderValue::from_static("sha-256=old"));
    headers.insert("x-provider-model", HeaderValue::from_static("deepseek"));

    sanitize_transformed_response_headers(&mut headers);

    for name in [
        "content-length",
        "content-encoding",
        "content-range",
        "transfer-encoding",
        "etag",
        "content-md5",
        "digest",
    ] {
        assert!(!headers.contains_key(name), "stale {name} header remains");
    }
    assert_eq!(headers["x-provider-model"], "deepseek");
}

#[test]
fn actual_tokens_matches_go_family_fields_without_alias_double_counting() {
    let usage = serde_json::from_value::<Map<String, Value>>(json!({
        "prompt_tokens": 3,
        "input_tokens": 30,
        "completion_tokens": 5,
        "output_tokens": 50
    }))
    .expect("object");
    assert_eq!(actual_tokens(Family::OpenAi, &usage), 8);

    let responses_usage = serde_json::from_value::<Map<String, Value>>(json!({
        "input_tokens": 13,
        "output_tokens": 7
    }))
    .expect("object");
    assert_eq!(actual_tokens(Family::OpenAi, &responses_usage), 20);

    let usage = serde_json::from_value::<Map<String, Value>>(json!({
        "promptTokenCount": 7,
        "prompt_token_count": 70,
        "candidatesTokenCount": 11,
        "candidates_token_count": 110
    }))
    .expect("object");
    assert_eq!(actual_tokens(Family::Gemini, &usage), 18);
}

#[tokio::test]
async fn supply_executes_frozen_target_and_durably_reports_reservation() {
    let mut harness = managed_search_harness("public-model", vec![json_reply(json!({
        "id":"chatcmpl-supply", "model":"upstream-model", "choices":[{"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],
        "usage":{"prompt_tokens":8,"completion_tokens":3,"total_tokens":11}
    }))]).await;
    let mut snapshot = valid_snapshot(1, "12", 1, 0);
    snapshot.config.authorized_models_present = true;
    snapshot.config.authorized_models = vec!["public-model".into()];
    snapshot.config.supply_enabled = true;
    snapshot.config.upstream_base_url = "http://127.0.0.1:1".into();
    let cache = Arc::new(ShardedL1::new(L1Ttls::uniform(Duration::from_secs(60))));
    assert!(cache.set_snapshot(snapshot));
    harness.engine.resolver = Arc::new(Resolver::new(
        Arc::new(FixedIdentityStore),
        cache,
        Duration::from_secs(1),
    ));
    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let address = listener.local_addr().unwrap();
    let upstream = harness.provider.base_url.clone();
    let server = tokio::spawn(async move {
        let (stream, _) = listener.accept().await.unwrap();
        let service = service_fn(move |request: Request<Incoming>| {
            let upstream = upstream.clone();
            async move {
                let claim = request.uri().path().ends_with("/claim");
                let body = request.into_body().collect().await.unwrap().to_bytes();
                let body: Value = serde_json::from_slice(&body).unwrap();
                if claim {
                    return Ok::<_, Infallible>(Response::new(Full::new(Bytes::from_static(
                        br#"{"code":0,"data":{"claimed":true}}"#,
                    ))));
                }
                assert_eq!(body["model"], "public-model");
                Ok::<_,Infallible>(Response::new(Full::new(Bytes::from(serde_json::to_vec(&json!({"code":0,"data":{
                    "contract_version":2, "entry_protocol":"openai_chat_completions", "upstream_protocol":"openai_chat_completions", "conversion_contract":"", "stream":false, "replayed":false,
                    "reservation_id":"00000000-0000-4000-8000-000000000001", "provider_id":"1", "offer_id":"2", "attempt":1, "affinity_version":1, "protocol":"openai", "base_url":upstream,
                    "api_key":"fixture-upstream-key", "upstream_model":"upstream-model", "max_input_tokens":body["input_bound"],"max_output_tokens":4096
                }})).unwrap()))))
            }
        });
        let _ = http1::Builder::new()
            .serve_connection(TokioIo::new(stream), service)
            .await;
    });
    let client =
        crate::adapters::platform_http::PlatformHttpClient::new(None, Duration::from_secs(1), 4096)
            .unwrap();
    harness.engine.supply = crate::gateway::supply::SupplyClient::from_report_url(
        client,
        &format!("http://{address}/inner/api/v1/gateway/usage/report"),
    );
    let response = harness
        .engine
        .handle(managed_search_request(
            "/v1/chat/completions",
            "11111111-1111-4111-8111-111111111111",
            json!({"model":"public-model","messages":[{"role":"user","content":"hello"}]}),
        ))
        .await;
    assert_eq!(response.status(), StatusCode::OK);
    let _ = response.into_body().collect().await.unwrap();
    harness.reporter.shutdown(Duration::from_secs(1)).await;
    let requests = harness.provider.requests.lock().unwrap();
    assert_eq!(requests.len(), 1);
    assert_eq!(requests[0].body["model"], "upstream-model");
    assert_eq!(requests[0].body["max_completion_tokens"], 4096);
    let reports = harness.uploader.0.lock().unwrap();
    assert_eq!(reports.len(), 1);
    assert_eq!(
        reports[0].supply_reservation_id,
        "00000000-0000-4000-8000-000000000001"
    );
    assert_eq!(reports[0].model, "public-model");
    assert_eq!(reports[0].token_detail.usage["prompt_tokens"], 8);
    assert!(
        !serde_json::to_string(&reports[0])
            .unwrap()
            .contains("fixture-upstream-key")
    );
    server.abort();
}

#[tokio::test]
async fn converted_stream_holds_terminal_until_platform_ack() {
    use crate::gateway::{
        delivery::{ConvertedStreamBody, ConvertedStreamOwner},
        protocol_adapter::{AdapterKind, StreamAdapter},
    };
    let (release_tx, release_rx) = watch::channel(false);
    let uploader = GatedUploader {
        reports: Arc::new(Mutex::new(Vec::new())),
        started: Arc::new(Notify::new()),
        release: release_rx,
        fail: false,
    };
    let reporter = UsageReporter::new(uploader.clone());
    let wire = concat!(
        "data: {\"id\":\"chat-1\",\"object\":\"chat.completion.chunk\",\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"Hi\"},\"finish_reason\":null}]}\n\n",
        "data: {\"id\":\"chat-1\",\"object\":\"chat.completion.chunk\",\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n",
        "data: {\"id\":\"chat-1\",\"object\":\"chat.completion.chunk\",\"model\":\"m\",\"choices\":[],\"usage\":{\"prompt_tokens\":2,\"completion_tokens\":1,\"total_tokens\":3}}\n\n",
        "data: [DONE]\n\n"
    );
    let mut finalizer = gated_stream_finalizer(reporter.clone(), "/v1/messages", "converted-gated")
        .with_usage_path("/v1/chat/completions");
    finalizer.upstream_request_id = "upstream-1".into();
    let mut adapter = StreamAdapter::new(AdapterKind::MessagesToChat, None).unwrap();
    adapter.set_public_model("public-alias");
    let body = ConvertedStreamOwner::new(ConvertedStreamBody::new(
        QueuedBody(VecDeque::from([
            Bytes::from_static(wire.as_bytes()),
            Bytes::from_static(b": trailing heartbeat\n\n"),
        ])),
        adapter,
        finalizer,
        Duration::from_secs(1),
    ));
    let pending = tokio::spawn(async move { body.collect().await });
    uploader.started.notified().await;
    assert!(!pending.is_finished());
    assert_eq!(
        uploader.reports.lock().unwrap()[0].token_detail.usage["prompt_tokens"],
        2
    );
    assert_eq!(uploader.reports.lock().unwrap()[0].response_model, "m");
    release_tx.send(true).unwrap();
    let bytes = pending.await.unwrap().unwrap().to_bytes();
    assert!(
        std::str::from_utf8(&bytes)
            .unwrap()
            .contains("\"model\":\"public-alias\"")
    );
    assert!(
        std::str::from_utf8(&bytes)
            .unwrap()
            .contains("event: message_stop")
    );

    let capture = CaptureUploader::default();
    let reporter = UsageReporter::new(capture.clone());
    let finalizer = gated_stream_finalizer(reporter, "/v1/messages", "converted-missing-id")
        .with_usage_path("/v1/chat/completions");
    let adapter = StreamAdapter::new(AdapterKind::MessagesToChat, None).unwrap();
    let body = ConvertedStreamOwner::new(ConvertedStreamBody::new(
        Full::new(Bytes::from_static(wire.as_bytes())),
        adapter,
        finalizer,
        Duration::from_secs(1),
    ));
    assert!(body.collect().await.is_err());
    {
        let reports = capture.0.lock().unwrap();
        assert_eq!(reports[0].delivery_status, "unknown");
        assert_eq!(reports[0].token_detail.usage["prompt_tokens"], 2);
    }

    let (release_tx, release_rx) = watch::channel(false);
    let uploader = GatedUploader {
        reports: Arc::new(Mutex::new(Vec::new())),
        started: Arc::new(Notify::new()),
        release: release_rx,
        fail: true,
    };
    let reporter = UsageReporter::new(uploader.clone());
    let mut finalizer = gated_stream_finalizer(reporter, "/v1/messages", "converted-ack-failed")
        .with_usage_path("/v1/chat/completions");
    finalizer.upstream_request_id = "upstream-1".into();
    let adapter = StreamAdapter::new(AdapterKind::MessagesToChat, None).unwrap();
    let body = ConvertedStreamOwner::new(ConvertedStreamBody::new(
        Full::new(Bytes::from_static(wire.as_bytes())),
        adapter,
        finalizer,
        Duration::from_secs(1),
    ));
    let pending = tokio::spawn(async move { body.collect().await });
    uploader.started.notified().await;
    release_tx.send(true).unwrap();
    assert!(pending.await.unwrap().is_err());

    let capture = CaptureUploader::default();
    let reporter = UsageReporter::new(capture.clone());
    let mut finalizer = gated_stream_finalizer(reporter, "/v1/messages", "converted-invalid-usage")
        .with_usage_path("/v1/chat/completions");
    finalizer.upstream_request_id = "upstream-1".into();
    let adapter = StreamAdapter::new(AdapterKind::MessagesToChat, None).unwrap();
    let invalid_wire = wire.replace("\"total_tokens\":3", "\"total_tokens\":99");
    let body = ConvertedStreamOwner::new(ConvertedStreamBody::new(
        Full::new(Bytes::from(invalid_wire)),
        adapter,
        finalizer,
        Duration::from_secs(1),
    ));
    assert!(body.collect().await.is_err());
    let reports = capture.0.lock().unwrap();
    assert_eq!(reports[0].delivery_status, "unknown");
    assert_eq!(reports[0].token_detail.usage["total_tokens"], 99);
}

#[tokio::test(start_paused = true)]
async fn cancelled_converted_stream_has_absolute_drain_deadline() {
    use crate::gateway::{
        delivery::{ConvertedStreamBody, ConvertedStreamOwner},
        protocol_adapter::{AdapterKind, StreamAdapter},
    };
    let (reporter, uploader, drain, mut finalizer) =
        cancellation_drain_harness("converted-deadline", true);
    finalizer.upstream_request_id = "upstream-1".into();
    let (_sender, receiver) = mpsc::unbounded_channel();
    let adapter = StreamAdapter::new(AdapterKind::MessagesToChat, None).unwrap();
    let body = ConvertedStreamOwner::new(ConvertedStreamBody::new(
        ChannelBody(receiver),
        adapter,
        finalizer,
        Duration::from_secs(600),
    ));
    drop(body);
    tokio::task::yield_now().await;
    assert_eq!(drain.status(reporter.pending()).upstream_body_drains, 1);
    time::advance(Duration::from_secs(31)).await;
    for _ in 0..10 {
        tokio::task::yield_now().await;
    }
    assert_eq!(uploader.0.lock().unwrap()[0].delivery_status, "unknown");
    assert_eq!(drain.status(reporter.pending()).upstream_body_drains, 0);
}

struct CountedStreamBody {
    frames: VecDeque<Bytes>,
    polls: Arc<std::sync::atomic::AtomicUsize>,
}

impl Body for CountedStreamBody {
    type Data = Bytes;
    type Error = Infallible;
    fn poll_frame(
        mut self: Pin<&mut Self>,
        _: &mut Context<'_>,
    ) -> Poll<Option<Result<Frame<Bytes>, Infallible>>> {
        self.polls.fetch_add(1, std::sync::atomic::Ordering::SeqCst);
        Poll::Ready(self.frames.pop_front().map(|bytes| Ok(Frame::data(bytes))))
    }
}

#[tokio::test]
async fn converted_stream_reads_only_as_downstream_consumes() {
    use crate::gateway::{
        delivery::{ConvertedStreamBody, ConvertedStreamOwner},
        protocol_adapter::{AdapterKind, StreamAdapter, convert_request},
    };
    let capture = CaptureUploader::default();
    let reporter = UsageReporter::new(capture);
    let mut finalizer = gated_stream_finalizer(reporter, "/v1/responses", "converted-backpressure")
        .with_usage_path("/v1/chat/completions");
    finalizer.upstream_request_id = "upstream-1".into();
    let context = convert_request(
        AdapterKind::ResponsesToChat,
        br#"{"model":"m","input":"hi","max_output_tokens":16}"#,
    )
    .unwrap()
    .response_context;
    let adapter = StreamAdapter::new(AdapterKind::ResponsesToChat, context).unwrap();
    let polls = Arc::new(std::sync::atomic::AtomicUsize::new(0));
    let source = CountedStreamBody { frames: VecDeque::from([
        Bytes::from_static(b"data: {\"id\":\"chat-1\",\"object\":\"chat.completion.chunk\",\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"one\"},\"finish_reason\":null}]}\n\n"),
        Bytes::from_static(b"data: {\"id\":\"chat-1\",\"object\":\"chat.completion.chunk\",\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"two\"},\"finish_reason\":null}]}\n\n"),
    ]), polls: polls.clone() };
    let mut body = ConvertedStreamOwner::new(ConvertedStreamBody::new(
        source,
        adapter,
        finalizer,
        Duration::from_secs(1),
    ));
    assert!(
        std::future::poll_fn(|cx| Pin::new(&mut body).poll_frame(cx))
            .await
            .unwrap()
            .is_ok()
    );
    assert_eq!(polls.load(std::sync::atomic::Ordering::SeqCst), 1);
    tokio::task::yield_now().await;
    assert_eq!(polls.load(std::sync::atomic::Ordering::SeqCst), 1);
}
