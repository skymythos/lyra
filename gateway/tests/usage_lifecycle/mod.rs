//! Real TCP cancellation and Unix process shutdown around synchronous reports.

use super::*;
use std::{process::Stdio, sync::Mutex};

use futures_util::{future::BoxFuture, stream};
use http_body_util::{StreamBody, combinators::UnsyncBoxBody};
use hyper::body::Frame;
use tokio::sync::watch;

type FixtureBody = UnsyncBoxBody<Bytes, Infallible>;

struct HttpFixture {
    port: u16,
    task: JoinHandle<()>,
}

impl Drop for HttpFixture {
    fn drop(&mut self) {
        self.task.abort();
    }
}

fn http_fixture(
    handler: impl Fn(Request<Incoming>) -> BoxFuture<'static, Response<FixtureBody>>
    + Send
    + Sync
    + 'static,
) -> HttpFixture {
    let listener = StdTcpListener::bind("127.0.0.1:0").unwrap();
    listener.set_nonblocking(true).unwrap();
    let port = listener.local_addr().unwrap().port();
    let listener = TcpListener::from_std(listener).unwrap();
    let handler = Arc::new(handler);
    let task = tokio::spawn(async move {
        let mut connections = JoinSet::new();
        loop {
            tokio::select! {
                accepted = listener.accept() => {
                    let (socket, _) = accepted.unwrap();
                    let handler = handler.clone();
                    connections.spawn(async move {
                        let service = service_fn(move |request| {
                            let handler = handler.clone();
                            async move { Ok::<_, Infallible>(handler(request).await) }
                        });
                        let _ = hyper::server::conn::http1::Builder::new()
                            .serve_connection(TokioIo::new(socket), service).await;
                    });
                }
                Some(_) = connections.join_next(), if !connections.is_empty() => {}
            }
        }
    });
    HttpFixture { port, task }
}

struct ReportGate {
    http: HttpFixture,
    release: watch::Sender<bool>,
    observed: watch::Receiver<usize>,
    reports: Arc<Mutex<Vec<usage_report::UsageReport>>>,
}

impl ReportGate {
    fn new() -> Self {
        let (release, receiver) = watch::channel(false);
        let (count, observed) = watch::channel(0usize);
        let reports = Arc::new(Mutex::new(Vec::new()));
        let captured = reports.clone();
        let http = http_fixture(move |request| {
            let mut receiver = receiver.clone();
            let count = count.clone();
            let reports = captured.clone();
            Box::pin(async move {
                assert_eq!(request.uri().path(), "/usage/report");
                let body = request.into_body().collect().await.unwrap().to_bytes();
                let report: usage_report::UsageReport = serde_json::from_slice(&body).unwrap();
                let request_id = report.request_id.clone();
                reports.lock().unwrap().push(report);
                count.send_modify(|value| *value += 1);
                receiver.wait_for(|open| *open).await.unwrap();
                Response::new(
                    Full::new(Bytes::from(
                        serde_json::json!({"recorded":true,"request_id":request_id}).to_string(),
                    ))
                    .boxed_unsync(),
                )
            })
        });
        Self {
            http,
            release,
            observed,
            reports,
        }
    }

    async fn wait_for_report(&mut self) {
        timeout(
            Duration::from_secs(3),
            self.observed.wait_for(|count| *count >= 1),
        )
        .await
        .expect("Gateway must send the terminal report")
        .unwrap();
    }

    fn acknowledge(&self) {
        self.release.send_replace(true);
    }
}

struct ProviderGate {
    http: HttpFixture,
    release: watch::Sender<bool>,
    calls: Arc<AtomicUsize>,
}

impl ProviderGate {
    fn new(open: bool) -> Self {
        let (release, receiver) = watch::channel(open);
        let calls = Arc::new(AtomicUsize::new(0));
        let counted = calls.clone();
        let http = http_fixture(move |request| {
            let receiver = receiver.clone();
            let calls = counted.clone();
            Box::pin(async move {
                let request = request.into_body().collect().await.unwrap().to_bytes();
                let request: serde_json::Value = serde_json::from_slice(&request).unwrap();
                calls.fetch_add(1, Ordering::SeqCst);
                let is_stream = request["stream"] == true;
                let frames = if is_stream {
                    [Bytes::from_static(b"data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n\n"),
                     Bytes::from_static(b"data: {\"model\":\"mock-model\",\"choices\":[{\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":7,\"completion_tokens\":2}}\n\ndata: [DONE]\n\n")]
                } else {
                    [
                        Bytes::from_static(b"{\"model\":\"mock-model\","),
                        Bytes::from_static(
                            b"\"usage\":{\"prompt_tokens\":7,\"completion_tokens\":2}}",
                        ),
                    ]
                };
                let frames = stream::unfold(
                    (0usize, frames, receiver),
                    |(index, frames, mut gate)| async move {
                        if index == frames.len() {
                            return None;
                        }
                        if index == 1 && gate.wait_for(|open| *open).await.is_err() {
                            return None;
                        }
                        Some((
                            Ok::<_, Infallible>(Frame::data(frames[index].clone())),
                            (index + 1, frames, gate),
                        ))
                    },
                );
                Response::builder()
                    .header(
                        "content-type",
                        if is_stream {
                            "text/event-stream"
                        } else {
                            "application/json"
                        },
                    )
                    .body(StreamBody::new(Box::pin(frames)).boxed_unsync())
                    .unwrap()
            })
        });
        Self {
            http,
            release,
            calls,
        }
    }
}

#[derive(Clone, Copy, Debug)]
enum Scenario {
    DisconnectDuringAck,
    DisconnectRejectedRequest,
    ShutdownConnectedAck,
    ShutdownDisconnectedAck,
    ShutdownBeforeReport,
    ShutdownDeadline,
}

async fn signal_terminate(child: &Child) {
    let status = Command::new("kill")
        .arg("-TERM")
        .arg(child.id().unwrap().to_string())
        .status()
        .await
        .expect("send SIGTERM to this test's Gateway");
    assert!(status.success());
}

async fn assert_process_is_waiting(child: &mut Child) {
    // The report/upstream gate is known to be closed before this observation.
    assert!(
        timeout(Duration::from_millis(100), child.wait())
            .await
            .is_err(),
        "Gateway must not exit while a gated request-owned report is unfinished"
    );
}

async fn wait_for_reports_drained(port: u16) {
    timeout(Duration::from_secs(3), async {
        loop {
            let request = "GET /internal/drain/status HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\n\r\n";
            let response = raw_http_request(port, request).await.unwrap();
            let status = response_json(&response);
            if status["usage_reports_inflight"] == 0 && status["upstream_body_drains"] == 0 {
                assert_eq!(status["usage_report_failures"], 0);
                return;
            }
            tokio::time::sleep(Duration::from_millis(10)).await;
        }
    }).await.expect("request-owned reports must finish after acknowledgement");
}

async fn reset_client_and_wait_for_disconnect(client: TcpStream, metrics_port: u16) {
    client.set_zero_linger().unwrap();
    drop(client);
    timeout(Duration::from_secs(1), async {
        loop {
            let response = raw_http_request(metrics_port,
                "GET /internal/drain/status HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\n\r\n").await.unwrap();
            if response_json(&response)["active_connections"] == 0 {
                return;
            }
            tokio::time::sleep(Duration::from_millis(10)).await;
        }
    }).await.expect("Gateway must observe the reset client before the next test action");
}

async fn run_scenario(scenario: Scenario) {
    let _serial = E2E_LOCK.lock().await;
    timeout(Duration::from_secs(45), async {
        let redis = GenericImage::new("redis", "7-alpine")
            .with_exposed_port(REDIS_PORT.tcp())
            .with_wait_for(WaitFor::message_on_stdout("Ready to accept connections"))
            .start().await.unwrap();
        let redis_addr = format!("{}:{}", redis.get_host().await.unwrap(), redis.get_host_port_ipv4(REDIS_PORT).await.unwrap());
        let mut reports = ReportGate::new();
        let before_report = matches!(scenario, Scenario::ShutdownBeforeReport);
        let provider = ProviderGate::new(!before_report);
        let directory = tempfile::tempdir().unwrap();
        let gateway_port = free_port();
        let metrics_port = free_port();
        let config = GatewayFixtureConfig {
            gateway_port,
            metrics_port,
            redis_addr: &redis_addr,
            instance_prefix: "usage-lifecycle-fixture",
            usage_report_url: &format!("http://127.0.0.1:{}/usage/report", reports.http.port),
            quota_sync_interval: "20ms",
            shutdown_timeout: if matches!(scenario, Scenario::ShutdownDeadline) { "200ms" } else { "3s" },
        }
        .write(directory.path());
        let mut gateway = Command::new(env!("CARGO_BIN_EXE_tclaw-gateway"));
        gateway.kill_on_drop(true).env_clear()
            .arg("--config").arg(config)
            .current_dir(directory.path()).stdout(Stdio::null()).stderr(Stdio::piped());
        let mut gateway = gateway.spawn().unwrap();
        wait_for_health(gateway_port, &mut gateway).await;
        seed_identity(&redis_addr, "lifecycle-key", provider.http.port, 100, 1_000_000, 10).await;
        let rejected = matches!(scenario, Scenario::DisconnectRejectedRequest);
        let model = if rejected { "unauthorized-model" } else { "mock-model" };
        let request_id = uuid::Uuid::now_v7().to_string();
        let body = serde_json::json!({"model":model,"messages":[{"role":"user","content":"hello"}],"max_tokens":16,"stream":before_report}).to_string();
        let request = format!("POST /v1/chat/completions HTTP/1.1\r\nHost: localhost\r\nAuthorization: Bearer lifecycle-key\r\nX-Request-ID: {request_id}\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{body}", body.len());
        let mut client = TcpStream::connect(("127.0.0.1", gateway_port)).await.unwrap();
        client.write_all(request.as_bytes()).await.unwrap();

        if before_report {
            let mut initial = Vec::new();
            timeout(Duration::from_secs(3), async {
                while !initial.windows(5).any(|part| part == b"hello") {
                    let mut bytes = [0u8; 4096];
                    let count = client.read(&mut bytes).await.unwrap();
                    assert!(count > 0);
                    initial.extend_from_slice(&bytes[..count]);
                }
            }).await.unwrap();
            assert_eq!(*reports.observed.borrow(), 0);
            reset_client_and_wait_for_disconnect(client, metrics_port).await;
            signal_terminate(&gateway).await;
            assert_process_is_waiting(&mut gateway).await;
            provider.release.send_replace(true);
            reports.wait_for_report().await;
            assert_process_is_waiting(&mut gateway).await;
            reports.acknowledge();
            assert!(timeout(Duration::from_secs(3), gateway.wait()).await.unwrap().unwrap().success());
        } else {
            reports.wait_for_report().await;
            let mut byte = [0u8; 1];
            assert!(timeout(Duration::from_millis(50), client.read(&mut byte)).await.is_err(),
                "no response headers may arrive before the gated acknowledgement");
            match scenario {
                Scenario::DisconnectDuringAck | Scenario::DisconnectRejectedRequest => {
                    reset_client_and_wait_for_disconnect(client, metrics_port).await;
                    let status = raw_http_request(metrics_port,
                        "GET /internal/drain/status HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\n\r\n").await.unwrap();
                    assert_eq!(response_json(&status)["usage_reports_inflight"], 1,
                        "client disconnection must not cancel the report while its acknowledgement is gated");
                    reports.acknowledge();
                    wait_for_reports_drained(metrics_port).await;
                    assert!(gateway.try_wait().unwrap().is_none());
                }
                Scenario::ShutdownConnectedAck => {
                    signal_terminate(&gateway).await;
                    assert_process_is_waiting(&mut gateway).await;
                    reports.acknowledge();
                    let mut response = Vec::new();
                    timeout(Duration::from_secs(3), client.read_to_end(&mut response)).await.unwrap().unwrap();
                    assert_eq!(response_status(&response), Some(200));
                    assert!(timeout(Duration::from_secs(3), gateway.wait()).await.unwrap().unwrap().success());
                }
                Scenario::ShutdownDisconnectedAck => {
                    reset_client_and_wait_for_disconnect(client, metrics_port).await;
                    signal_terminate(&gateway).await;
                    assert_process_is_waiting(&mut gateway).await;
                    reports.acknowledge();
                    assert!(timeout(Duration::from_secs(3), gateway.wait()).await.unwrap().unwrap().success());
                }
                Scenario::ShutdownDeadline => {
                    let started = std::time::Instant::now();
                    signal_terminate(&gateway).await;
                    let status = timeout(Duration::from_secs(3), gateway.wait()).await.unwrap().unwrap();
                    assert_eq!(status.code(), Some(1), "the graceful shutdown deadline must return the application's error exit code");
                    assert!(started.elapsed() >= Duration::from_millis(180),
                        "the configured 200ms deadline must be allowed to elapse");
                    assert!(started.elapsed() < Duration::from_secs(3));
                    let mut stderr = String::new();
                    gateway.stderr.take().unwrap().read_to_string(&mut stderr).await.unwrap();
                    assert!(stderr.contains("synchronous usage reports did not finish before shutdown"),
                        "shutdown must report its unfinished usage deadline");
                    let mut entries = std::fs::read_dir(directory.path()).unwrap()
                        .map(|entry| {
                            let entry = entry.unwrap();
                            assert!(entry.file_type().unwrap().is_file());
                            entry.file_name()
                        })
                        .collect::<Vec<_>>();
                    entries.sort();
                    assert_eq!(entries, vec![std::ffi::OsString::from("callback-token"), std::ffi::OsString::from("gateway.yaml")],
                        "the synchronous reporter must not create a disk queue");
                }
                Scenario::ShutdownBeforeReport => unreachable!(),
            }
        }
        let captured = reports.reports.lock().unwrap();
        assert_eq!(captured.len(), 1, "one logical request must not produce duplicate report calls after a valid acknowledgement");
        assert_eq!(captured[0].request_id, request_id);
        if rejected {
            assert_eq!(provider.calls.load(Ordering::SeqCst), 0);
            assert_ne!(captured[0].status, "success");
        } else {
            assert_eq!(provider.calls.load(Ordering::SeqCst), 1);
            assert_eq!(captured[0].token_detail.usage["prompt_tokens"], 7);
            assert_eq!(captured[0].token_detail.usage["completion_tokens"], 2);
        }
    }).await.unwrap_or_else(|_| panic!("lifecycle scenario timed out: {scenario:?}"));
}

#[tokio::test]
async fn non_stream_client_disconnect_does_not_cancel_pending_ack() {
    run_scenario(Scenario::DisconnectDuringAck).await;
}

#[tokio::test]
async fn rejected_request_disconnect_does_not_cancel_its_terminal_report() {
    run_scenario(Scenario::DisconnectRejectedRequest).await;
}

#[tokio::test]
async fn sigterm_waits_for_connected_non_stream_ack() {
    run_scenario(Scenario::ShutdownConnectedAck).await;
}

#[tokio::test]
async fn sigterm_waits_for_disconnected_non_stream_ack() {
    run_scenario(Scenario::ShutdownDisconnectedAck).await;
}

#[tokio::test]
async fn sigterm_waits_for_disconnected_stream_before_report_submission() {
    run_scenario(Scenario::ShutdownBeforeReport).await;
}

#[tokio::test]
async fn sigterm_deadline_fails_without_persisting_an_unacknowledged_report() {
    run_scenario(Scenario::ShutdownDeadline).await;
}
