use super::*;
use crate::{adapters::memory::MemoryJournal, engine::*};
use async_trait::async_trait;
use base64::{Engine as _, engine::general_purpose::URL_SAFE_NO_PAD};
use serde_json::json;
use std::sync::Arc;
use tokio::{
    io::{AsyncReadExt, AsyncWriteExt},
    sync::Notify,
};

async fn post_json(port: u16, path: &str, headers: &str, body: serde_json::Value) -> TcpStream {
    let body = body.to_string();
    let mut socket = TcpStream::connect((Ipv4Addr::LOCALHOST, port))
        .await
        .unwrap();
    socket
        .write_all(
            format!(
                "POST {path} HTTP/1.1\r\nHost: localhost\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n{headers}\r\n{body}",
                body.len()
            )
            .as_bytes(),
        )
        .await
        .unwrap();
    socket
}

fn public_context() -> serde_json::Value {
    let catalog = r#"{"lyra/x":{"version":1,"source":"custom","candidate_models":[],"synthesizer_model":"model-a"}}"#;
    json!({"version":1,"provider_id":"fixture","request_id":"root","api_key_id":1,"workspace_id":"workspace","delegation":"delegation","affinity_key":URL_SAFE_NO_PAD.encode([0_u8;32]),"authorized_models":["model-a"],"model_protocols":{"model-a":["openai_chat_completions"]},"configuration":{"lyra_enabled":true,"lyra_models_raw":catalog}})
}

fn public_body() -> serde_json::Value {
    json!({"model":"lyra/x","messages":[{"role":"user","content":"question"}],"max_tokens":16})
}

async fn start(
    options: Options,
) -> (
    u16,
    CancellationToken,
    tokio::task::JoinHandle<Result<(), String>>,
) {
    start_with_shutdown(options, Duration::from_secs(2)).await
}

async fn start_with_shutdown(
    options: Options,
    shutdown: Duration,
) -> (
    u16,
    CancellationToken,
    tokio::task::JoinHandle<Result<(), String>>,
) {
    let listener = bind(":0").await.unwrap();
    let port = listener.local_addr().unwrap().port();
    let stop = CancellationToken::new();
    let task = tokio::spawn(serve(listener, options, stop.clone(), shutdown));
    (port, stop, task)
}

async fn raw(port: u16, header: String) -> String {
    let mut socket = TcpStream::connect((Ipv4Addr::LOCALHOST, port))
        .await
        .unwrap();
    socket
        .write_all(
            format!("GET /health HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\n{header}\r\n")
                .as_bytes(),
        )
        .await
        .unwrap();
    let mut response = Vec::new();
    let read = socket.read_to_end(&mut response).await;
    assert!(read.is_ok() || !response.is_empty());
    String::from_utf8(response).unwrap()
}

#[tokio::test]
async fn wildcard_listener_supports_ipv4_and_go_header_budget() {
    let (port, stop, task) = start(Options::default()).await;
    assert!(
        raw(port, format!("X-Padding: {}\r\n", "a".repeat(300 << 10)))
            .await
            .starts_with("HTTP/1.1 200")
    );
    assert!(
        raw(port, format!("X-Padding: {}\r\n", "a".repeat(400 << 10)))
            .await
            .starts_with("HTTP/1.1 431")
    );
    let many = (0..150)
        .map(|index| format!("X-{index}: a\r\n"))
        .collect::<String>();
    assert!(raw(port, many).await.starts_with("HTTP/1.1 200"));
    stop.cancel();
    task.await.unwrap().unwrap();
}

#[tokio::test]
async fn partial_headers_expire_at_go_read_header_timeout() {
    let (port, stop, task) = start(Options::default()).await;
    let mut socket = TcpStream::connect((Ipv4Addr::LOCALHOST, port))
        .await
        .unwrap();
    socket
        .write_all(b"GET /health HTTP/1.1\r\nHost: localhost\r\nX-Unfinished: ")
        .await
        .unwrap();
    let started = Instant::now();
    let mut response = Vec::new();
    let _ = tokio::time::timeout(
        HEADER_TIMEOUT + Duration::from_secs(1),
        socket.read_to_end(&mut response),
    )
    .await
    .unwrap();
    assert!(started.elapsed() >= HEADER_TIMEOUT);
    assert!(response.is_empty() || response.starts_with(b"HTTP/1.1 408"));
    stop.cancel();
    task.await.unwrap().unwrap();
}

struct CancelTail {
    started: Arc<Notify>,
    cancelled: Arc<Notify>,
    release: Arc<Notify>,
}

struct Immediate;
#[async_trait]
impl ModelInvoker for Immediate {
    async fn invoke(&self, _: RunContext, _: Invocation) -> InvocationOutcome {
        InvocationOutcome {
            response: ModelResponse {
                output: "answer".into(),
                usage: Usage {
                    provider: "fixture".into(),
                    native: json!({"prompt_tokens":2,"completion_tokens":3}),
                },
                ..Default::default()
            },
            error: None,
        }
    }
}

#[tokio::test]
async fn public_json_response_completes_without_client_cancellation() {
    let runner = Engine::new(
        Arc::new(Immediate),
        Arc::new(MemoryJournal::new()),
        Arc::new(|| Ok("public-json-success".into())),
        Arc::new(chrono::Utc::now),
    );
    let options = Options {
        runner: Some(Arc::new(runner)),
        service_token: "fixture".into(),
        ..Default::default()
    };
    let (port, stop, task) = start(options).await;
    let response = reqwest::Client::builder()
        .no_proxy()
        .build()
        .unwrap()
        .post(format!("http://127.0.0.1:{port}/v1/chat/completions"))
        .bearer_auth("fixture")
        .header(
            "X-Gateway-Provider-Context",
            URL_SAFE_NO_PAD.encode(public_context().to_string()),
        )
        .json(&public_body())
        .send()
        .await
        .unwrap();
    assert_eq!(response.status(), reqwest::StatusCode::OK);
    let body: serde_json::Value = response.json().await.unwrap();
    assert_eq!(body["choices"][0]["message"]["content"], "answer");
    assert_eq!(body["usage"]["total_tokens"], 5);
    assert_eq!(body["lyra"]["status"], "completed");
    stop.cancel();
    task.await.unwrap().unwrap();
}
#[async_trait]
impl ModelInvoker for CancelTail {
    async fn invoke(&self, context: RunContext, _: Invocation) -> InvocationOutcome {
        self.started.notify_one();
        context.cancel.cancelled().await;
        self.cancelled.notify_one();
        self.release.notified().await;
        InvocationOutcome {
            response: ModelResponse {
                usage: Usage {
                    provider: "fixture".into(),
                    native: json!({"tokens":9_007_199_254_740_993_u64,"prompt_tokens":2,"completion_tokens":3}),
                },
                ..Default::default()
            },
            error: Some(EngineError::Cancelled),
        }
    }
}

#[tokio::test]
async fn json_disconnect_keeps_private_execution_until_late_usage_is_recorded() {
    let (started, cancelled, release) = (
        Arc::new(Notify::new()),
        Arc::new(Notify::new()),
        Arc::new(Notify::new()),
    );
    let journal = Arc::new(MemoryJournal::new());
    let next = std::sync::atomic::AtomicU64::new(0);
    let runner = Engine::new(
        Arc::new(CancelTail {
            started: started.clone(),
            cancelled: cancelled.clone(),
            release: release.clone(),
        }),
        journal.clone(),
        Arc::new(move || {
            Ok(format!(
                "json-private-attempt-{}",
                next.fetch_add(1, std::sync::atomic::Ordering::SeqCst)
            ))
        }),
        Arc::new(chrono::Utc::now),
    );
    let options = Options {
        runner: Some(Arc::new(runner)),
        service_token: "fixture".into(),
        ..Default::default()
    };
    let (port, stop, task) = start(options).await;
    let socket = post_json(
        port,
        "/internal/v1/executions:run",
        "Authorization: Bearer fixture\r\nX-Lyra-Delegation: delegation\r\n",
        json!({"version":1,"execution_id":"json-private-fixture","provider_id":"fixture","parent_request_id":"root","input":"question","plan":{"panel_models":["a","b"],"analyst_model":"analyst","synthesizer_model":"synth","quorum":1,"budget":{"max_attempts":4,"max_parallel_panels":1}}}),
    )
    .await;
    tokio::time::timeout(Duration::from_secs(1), started.notified())
        .await
        .unwrap();
    drop(socket);
    tokio::time::timeout(Duration::from_secs(1), cancelled.notified())
        .await
        .unwrap();
    stop.cancel();
    tokio::task::yield_now().await;
    assert!(
        !task.is_finished(),
        "shutdown must await the JSON execution tail"
    );
    release.notify_one();
    tokio::time::timeout(Duration::from_secs(2), task)
        .await
        .unwrap()
        .unwrap()
        .unwrap();
    let execution = journal.latest("json-private-fixture").unwrap();
    assert_eq!(execution.status, Status::Cancelled);
    assert_eq!(execution.attempts.len(), 1);
    assert_eq!(
        execution.attempts[0].usage.native["tokens"],
        json!(9_007_199_254_740_993_u64)
    );
}

#[tokio::test]
async fn json_shutdown_reports_deadline_when_cancelled_model_never_returns() {
    let (started, cancelled, release) = (
        Arc::new(Notify::new()),
        Arc::new(Notify::new()),
        Arc::new(Notify::new()),
    );
    let journal = Arc::new(MemoryJournal::new());
    let next = std::sync::atomic::AtomicU64::new(0);
    let runner = Engine::new(
        Arc::new(CancelTail {
            started: started.clone(),
            cancelled: cancelled.clone(),
            release: release.clone(),
        }),
        journal.clone(),
        Arc::new(move || {
            Ok(format!(
                "json-timeout-attempt-{}",
                next.fetch_add(1, std::sync::atomic::Ordering::SeqCst)
            ))
        }),
        Arc::new(chrono::Utc::now),
    );
    let options = Options {
        runner: Some(Arc::new(runner)),
        service_token: "fixture".into(),
        ..Default::default()
    };
    let (port, stop, task) = start_with_shutdown(options, Duration::from_millis(100)).await;
    let socket = post_json(
        port,
        "/internal/v1/executions:run",
        "Authorization: Bearer fixture\r\nX-Lyra-Delegation: delegation\r\n",
        json!({"version":1,"execution_id":"json-timeout-fixture","provider_id":"fixture","parent_request_id":"root","input":"question","plan":{"panel_models":["a","b"],"analyst_model":"analyst","synthesizer_model":"synth","quorum":1,"budget":{"max_attempts":4,"max_parallel_panels":1}}}),
    )
    .await;
    tokio::time::timeout(Duration::from_secs(1), started.notified())
        .await
        .unwrap();
    drop(socket);
    tokio::time::timeout(Duration::from_secs(1), cancelled.notified())
        .await
        .unwrap();
    stop.cancel();
    let result = tokio::time::timeout(Duration::from_secs(1), task)
        .await
        .unwrap()
        .unwrap();
    assert_eq!(result, Err("execution shutdown deadline exceeded".into()));
    release.notify_one();
    tokio::time::timeout(Duration::from_secs(1), async {
        loop {
            if journal
                .latest("json-timeout-fixture")
                .is_some_and(|e| e.status == Status::Cancelled)
            {
                break;
            }
            tokio::time::sleep(Duration::from_millis(10)).await;
        }
    })
    .await
    .unwrap();
}

#[tokio::test]
async fn json_disconnect_keeps_public_report_until_late_usage_is_delivered() {
    let (started, cancelled, release) = (
        Arc::new(Notify::new()),
        Arc::new(Notify::new()),
        Arc::new(Notify::new()),
    );
    let journal = Arc::new(MemoryJournal::new());
    let runner = Engine::new(
        Arc::new(CancelTail {
            started: started.clone(),
            cancelled: cancelled.clone(),
            release: release.clone(),
        }),
        journal.clone(),
        Arc::new(|| Ok("public-json-fixture".into())),
        Arc::new(chrono::Utc::now),
    );
    let (reports_tx, mut reports_rx) = tokio::sync::mpsc::unbounded_channel();
    let platform = axum::Router::new().route(
        "/report",
        axum::routing::post(move |axum::Json(report): axum::Json<serde_json::Value>| {
            let reports_tx = reports_tx.clone();
            async move {
                reports_tx.send(report).unwrap();
                axum::http::StatusCode::OK
            }
        }),
    );
    let platform_listener = TcpListener::bind((Ipv4Addr::LOCALHOST, 0)).await.unwrap();
    let platform_address = platform_listener.local_addr().unwrap();
    let platform_task = tokio::spawn(async move {
        axum::serve(platform_listener, platform).await.unwrap();
    });
    let outbox = tempfile::tempdir().unwrap();
    let reporter = Reporter::new(
        CancellationToken::new(),
        &format!("http://{platform_address}/report"),
        "token",
        outbox.path().join("reports"),
        reqwest::Client::builder().no_proxy().build().unwrap(),
    )
    .await
    .unwrap();
    let options = Options {
        runner: Some(Arc::new(runner)),
        service_token: "fixture".into(),
        reporter: Some(reporter.clone()),
        ..Default::default()
    };
    let (port, stop, task) = start(options).await;
    let context = public_context();
    let socket = post_json(
        port,
        "/v1/chat/completions",
        &format!(
            "Authorization: Bearer fixture\r\nX-Gateway-Provider-Context: {}\r\n",
            URL_SAFE_NO_PAD.encode(context.to_string())
        ),
        public_body(),
    )
    .await;
    tokio::time::timeout(Duration::from_secs(1), started.notified())
        .await
        .unwrap();
    drop(socket);
    tokio::time::timeout(Duration::from_secs(1), cancelled.notified())
        .await
        .unwrap();
    stop.cancel();
    tokio::task::yield_now().await;
    assert!(
        !task.is_finished(),
        "shutdown must await the public JSON report"
    );
    release.notify_one();
    tokio::time::timeout(Duration::from_secs(2), task)
        .await
        .unwrap()
        .unwrap()
        .unwrap();
    let execution = journal.latest("public-json-fixture").unwrap();
    assert_eq!(execution.status, Status::Cancelled);
    assert_eq!(
        execution.attempts[0].usage.native["tokens"],
        json!(9_007_199_254_740_993_u64)
    );
    let report = tokio::time::timeout(Duration::from_secs(1), reports_rx.recv())
        .await
        .unwrap()
        .unwrap();
    assert_eq!(report["execution_id"], "public-json-fixture");
    assert_eq!(report["status"], "failed");
    assert_eq!(report["attempt_count"], 1);
    assert_eq!(report["request_path"], "/v1/chat/completions");
    assert_eq!(report["usage"]["prompt_tokens"], 2);
    assert_eq!(report["usage"]["completion_tokens"], 3);
    assert_eq!(report["is_stream"], false);
    reporter.close().await;
    platform_task.abort();
}

#[tokio::test]
async fn sse_disconnect_does_not_end_service_before_late_usage_is_recorded() {
    let (started, cancelled, release) = (
        Arc::new(Notify::new()),
        Arc::new(Notify::new()),
        Arc::new(Notify::new()),
    );
    let invoker = Arc::new(CancelTail {
        started: started.clone(),
        cancelled: cancelled.clone(),
        release: release.clone(),
    });
    let journal = Arc::new(MemoryJournal::new());
    let counter = std::sync::atomic::AtomicU64::new(0);
    let runner = Engine::new(
        invoker,
        journal.clone(),
        Arc::new(move || {
            Ok(format!(
                "attempt-{}",
                counter.fetch_add(1, std::sync::atomic::Ordering::SeqCst)
            ))
        }),
        Arc::new(chrono::Utc::now),
    );
    let options = Options {
        runner: Some(Arc::new(runner)),
        service_token: "fixture".into(),
        ..Default::default()
    };
    let (port, stop, task) = start(options).await;
    let body = json!({"version":1,"execution_id":"shutdown-fixture","provider_id":"fixture","parent_request_id":"root","input":"question","plan":{"panel_models":["a","b"],"analyst_model":"analyst","synthesizer_model":"synth","quorum":1,"budget":{"max_attempts":4,"max_parallel_panels":1}}}).to_string();
    let mut socket = TcpStream::connect((Ipv4Addr::LOCALHOST, port))
        .await
        .unwrap();
    socket
        .write_all(
            format!(
                "POST /internal/v1/executions:run HTTP/1.1\r\nHost: localhost\r\nAuthorization: Bearer fixture\r\nX-Lyra-Delegation: delegation\r\nAccept: text/event-stream\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{body}",
                body.len()
            )
            .as_bytes(),
        )
        .await
        .unwrap();
    let mut response = Vec::new();
    while !response.windows(4).any(|bytes| bytes == b"\r\n\r\n") {
        let mut buffer = [0; 4096];
        let count = socket.read(&mut buffer).await.unwrap();
        assert!(count > 0, "SSE connection closed before response headers");
        response.extend_from_slice(&buffer[..count]);
    }
    assert!(response.starts_with(b"HTTP/1.1 200"));
    started.notified().await;
    // Closing the actual TCP peer makes the disconnect observable to Hyper's response body.
    drop(socket);
    tokio::time::timeout(Duration::from_secs(1), cancelled.notified())
        .await
        .unwrap();
    stop.cancel();
    tokio::task::yield_now().await;
    assert!(
        !task.is_finished(),
        "HTTP disconnect must not discard the execution tail"
    );
    release.notify_one();
    tokio::time::timeout(Duration::from_secs(2), task)
        .await
        .unwrap()
        .unwrap()
        .unwrap();
    let execution = journal.latest("shutdown-fixture").unwrap();
    assert_eq!(execution.status, Status::Cancelled);
    assert!(
        execution
            .attempts
            .iter()
            .any(|attempt| attempt.usage.native["tokens"] == json!(9_007_199_254_740_993_u64))
    );
}
