use std::{
    convert::Infallible,
    io,
    sync::{
        Arc, Mutex,
        atomic::{AtomicUsize, Ordering},
    },
    time::Duration,
};

use async_trait::async_trait;
use bytes::Bytes;
use http_body_util::Full;
use hyper::{Request, Response, body::Incoming, service::service_fn};
use hyper_util::rt::TokioIo;
use tokio::{net::TcpListener, sync::Notify};

use super::*;

fn report() -> UsageReport {
    UsageReport {
        request_id: "report-id".into(),
        ..UsageReport::default()
    }
}

struct Scripted {
    calls: Arc<Mutex<Vec<String>>>,
    failures: usize,
}

#[async_trait]
impl UsageReportUploadPort for Scripted {
    async fn upload(&self, report: &UsageReport) -> Result<(), UploadError> {
        let mut calls = self.calls.lock().unwrap();
        calls.push(report.request_id.clone());
        if calls.len() <= self.failures {
            Err(io::Error::other("failure").into())
        } else {
            Ok(())
        }
    }
}

struct Blocking {
    started: Arc<Notify>,
    release: Arc<Notify>,
    calls: Arc<AtomicUsize>,
}

#[async_trait]
impl UsageReportUploadPort for Blocking {
    async fn upload(&self, _: &UsageReport) -> Result<(), UploadError> {
        self.calls.fetch_add(1, Ordering::SeqCst);
        self.started.notify_one();
        self.release.notified().await;
        Ok(())
    }
}

#[tokio::test]
async fn submit_waits_for_ack_and_shutdown_waits_for_pending() {
    let started = Arc::new(Notify::new());
    let release = Arc::new(Notify::new());
    let reporter = UsageReporter::new(Blocking {
        started: started.clone(),
        release: release.clone(),
        calls: Arc::new(AtomicUsize::new(0)),
    });
    let task = tokio::spawn({
        let reporter = reporter.clone();
        async move { reporter.submit(report()).await }
    });
    started.notified().await;
    assert_eq!(reporter.pending(), 1);
    assert!(!task.is_finished());
    assert_eq!(
        reporter.shutdown(Duration::from_millis(5)).await,
        ShutdownResult {
            pending: 1,
            deadline_reached: true
        }
    );
    release.notify_one();
    task.await.unwrap().unwrap();
    assert_eq!(
        reporter.shutdown(Duration::from_secs(1)).await,
        ShutdownResult {
            pending: 0,
            deadline_reached: false
        }
    );
}

#[tokio::test]
async fn cancelled_submit_releases_pending() {
    let started = Arc::new(Notify::new());
    let reporter = UsageReporter::new(Blocking {
        started: started.clone(),
        release: Arc::new(Notify::new()),
        calls: Arc::new(AtomicUsize::new(0)),
    });
    let task = tokio::spawn({
        let reporter = reporter.clone();
        async move { reporter.submit(report()).await }
    });
    started.notified().await;
    task.abort();
    assert!(task.await.unwrap_err().is_cancelled());
    assert_eq!(reporter.pending(), 0);
}

#[tokio::test]
async fn retries_are_bounded_and_preserve_request_id() {
    for failures in [2, 3] {
        let calls = Arc::new(Mutex::new(Vec::new()));
        let reporter = UsageReporter::new(Scripted {
            calls: calls.clone(),
            failures,
        });
        assert_eq!(reporter.submit(report()).await.is_ok(), failures == 2);
        assert_eq!(
            *calls.lock().unwrap(),
            ["report-id", "report-id", "report-id"]
        );
        assert_eq!(reporter.pending(), 0);
    }
}

async fn response_server(
    status: StatusCode,
    body: &'static [u8],
) -> (std::net::SocketAddr, tokio::task::JoinHandle<()>) {
    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let address = listener.local_addr().unwrap();
    let server = tokio::spawn(async move {
        let (stream, _) = listener.accept().await.unwrap();
        let service = service_fn(move |_: Request<Incoming>| async move {
            Ok::<_, Infallible>(
                Response::builder()
                    .status(status)
                    .body(Full::new(Bytes::from_static(body)))
                    .unwrap(),
            )
        });
        let _ = hyper::server::conn::http1::Builder::new()
            .serve_connection(TokioIo::new(stream), service)
            .await;
    });
    (address, server)
}

#[tokio::test]
async fn platform_requires_matching_recorded_ack_for_all_reports() {
    for (body, accepted) in [
        (br#"{"error":"bad"}"#.as_slice(), false),
        (
            br#"{"recorded":false,"request_id":"report-id"}"#.as_slice(),
            false,
        ),
        (
            br#"{"recorded":true,"request_id":"other"}"#.as_slice(),
            false,
        ),
        (
            br#"{"recorded":true,"request_id":"report-id","settled":false}"#.as_slice(),
            true,
        ),
    ] {
        for supply in [false, true] {
            let (address, server) = response_server(StatusCode::OK, body).await;
            let client = PlatformHttpClient::new(None, Duration::from_secs(1), 4096).unwrap();
            let uploader = PlatformUsageUploader::new(client, format!("http://{address}/report"));
            let mut payload = report();
            if supply {
                payload.supply_reservation_id = "reservation".into();
            }
            assert_eq!(uploader.upload(&payload).await.is_ok(), accepted);
            server.abort();
        }
    }
}

#[tokio::test]
async fn platform_error_preserves_status_and_does_not_retry_client_rejection() {
    let (address, server) = response_server(StatusCode::BAD_REQUEST, b"secret response").await;
    let client = PlatformHttpClient::new(None, Duration::from_secs(1), 4096).unwrap();
    let uploader = PlatformUsageUploader::new(client, format!("http://{address}/report"));
    let error = UsageReporter::new(uploader)
        .submit(report())
        .await
        .unwrap_err();
    assert!(error.to_string().contains("400"));
    assert!(!error.to_string().contains("secret"));
    server.abort();
}

#[tokio::test(start_paused = true)]
async fn total_deadline_cancels_a_stalled_upload() {
    let started = Arc::new(Notify::new());
    let calls = Arc::new(AtomicUsize::new(0));
    let reporter = UsageReporter::new(Blocking {
        started: started.clone(),
        release: Arc::new(Notify::new()),
        calls: calls.clone(),
    });
    let task = tokio::spawn({
        let reporter = reporter.clone();
        async move { reporter.submit(report()).await }
    });
    started.notified().await;
    tokio::time::advance(REPORT_TIMEOUT).await;
    assert!(
        task.await
            .unwrap()
            .unwrap_err()
            .to_string()
            .contains("deadline")
    );
    assert_eq!(calls.load(Ordering::SeqCst), 1);
    assert_eq!(reporter.pending(), 0);
}

#[tokio::test]
async fn inflight_metric_tracks_concurrent_calls_and_cancellation() {
    use prometheus_client::{encoding::text::encode, registry::Registry};

    let mut registry = Registry::default();
    let metrics = Arc::new(GatewayMetrics::register(&mut registry));
    let started = Arc::new(Notify::new());
    let reporter = UsageReporter::new_observed(
        Blocking {
            started: started.clone(),
            release: Arc::new(Notify::new()),
            calls: Arc::new(AtomicUsize::new(0)),
        },
        metrics,
    );
    let mut tasks = Vec::new();
    for _ in 0..2 {
        tasks.push(tokio::spawn({
            let reporter = reporter.clone();
            async move { reporter.submit(report()).await }
        }));
        started.notified().await;
    }
    let mut text = String::new();
    encode(&mut text, &registry).unwrap();
    assert!(text.contains("tclaw_gateway_usage_reports_inflight 2"));
    for (index, task) in tasks.into_iter().enumerate() {
        task.abort();
        let _ = task.await;
        text.clear();
        encode(&mut text, &registry).unwrap();
        assert!(text.contains(&format!(
            "tclaw_gateway_usage_reports_inflight {}",
            1 - index
        )));
    }
}

#[derive(Clone)]
enum HttpStep {
    Reply(StatusCode, &'static str),
    Disconnect,
    Truncated,
}

#[derive(Clone, Debug, Eq, PartialEq)]
struct CapturedRequest {
    request_id: String,
    body: Bytes,
}

struct HttpFixture {
    address: std::net::SocketAddr,
    requests: Arc<Mutex<Vec<CapturedRequest>>>,
    task: tokio::task::JoinHandle<()>,
}

impl Drop for HttpFixture {
    fn drop(&mut self) {
        self.task.abort();
    }
}

async fn scripted_http_fixture(steps: Vec<HttpStep>) -> HttpFixture {
    use futures_util::stream;
    use http_body_util::{BodyExt, StreamBody};
    use hyper::body::Frame;
    use tokio::task::JoinSet;

    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let address = listener.local_addr().unwrap();
    let requests = Arc::new(Mutex::new(Vec::new()));
    let observed = requests.clone();
    let steps = Arc::new(steps);
    let task = tokio::spawn(async move {
        let mut connections = JoinSet::new();
        loop {
            tokio::select! {
                accepted = listener.accept() => {
                    let (stream, _) = accepted.unwrap();
                    let observed = observed.clone();
                    let steps = steps.clone();
                    connections.spawn(async move {
                        let service = service_fn(move |request: Request<Incoming>| {
                            let observed = observed.clone();
                            let steps = steps.clone();
                            async move {
                                let request_id = request.headers().get("x-request-id")
                                    .and_then(|value| value.to_str().ok()).unwrap_or_default().to_owned();
                                let body = request.into_body().collect().await
                                    .map_err(|_| io::Error::other("request read failed"))?.to_bytes();
                                let step = {
                                    let mut observed = observed.lock().unwrap();
                                    let index = observed.len();
                                    observed.push(CapturedRequest { request_id, body });
                                    steps[index.min(steps.len() - 1)].clone()
                                };
                                match step {
                                    HttpStep::Disconnect => Err(io::Error::other("disconnect")),
                                    HttpStep::Reply(status, body) => {
                                        let body = Full::new(Bytes::from_static(body.as_bytes()))
                                            .map_err(|never| match never {}).boxed_unsync();
                                        Ok(Response::builder().status(status).body(body).unwrap())
                                    }
                                    HttpStep::Truncated => {
                                        let chunks = stream::iter(vec![
                                            Ok(Frame::data(Bytes::from_static(b"{\"recorded\":"))),
                                            Err(io::Error::other("truncated response")),
                                        ]);
                                        let body = StreamBody::new(chunks).boxed_unsync();
                                        Ok(Response::builder().status(StatusCode::OK)
                                            .header("content-length", "100").body(body).unwrap())
                                    }
                                }
                            }
                        });
                        let _ = hyper::server::conn::http1::Builder::new()
                            .serve_connection(TokioIo::new(stream), service).await;
                    });
                }
                Some(_) = connections.join_next(), if !connections.is_empty() => {}
            }
        }
    });
    HttpFixture {
        address,
        requests,
        task,
    }
}

const ACK: &str = r#"{"recorded":true,"request_id":"report-id","settled":false}"#;

async fn assert_http_sequence(steps: Vec<HttpStep>, expected_attempts: usize, succeeds: bool) {
    let fixture = scripted_http_fixture(steps).await;
    let client = PlatformHttpClient::new(None, Duration::from_secs(2), 4096).unwrap();
    let uploader = PlatformUsageUploader::new(client, format!("http://{}/report", fixture.address));
    let payload = report();
    let expected_body = serde_json::to_vec(&payload).unwrap();
    let result = UsageReporter::new(uploader).submit(payload).await;
    assert_eq!(
        result.is_ok(),
        succeeds,
        "unexpected submission result: {result:?}"
    );
    // Cover both retry intervals while the server keeps accepting connections.
    tokio::time::sleep(Duration::from_millis(650)).await;
    let observed = fixture.requests.lock().unwrap();
    assert_eq!(observed.len(), expected_attempts);
    for request in observed.iter() {
        assert_eq!(request.request_id, "report-id");
        assert_eq!(request.body.as_ref(), expected_body);
        let decoded: serde_json::Value = serde_json::from_slice(&request.body).unwrap();
        assert_eq!(decoded["request_id"], "report-id");
    }
}

#[tokio::test]
async fn real_http_retries_transient_statuses_and_stops_after_ack() {
    for status in [
        StatusCode::REQUEST_TIMEOUT,
        StatusCode::TOO_MANY_REQUESTS,
        StatusCode::INTERNAL_SERVER_ERROR,
        StatusCode::SERVICE_UNAVAILABLE,
    ] {
        assert_http_sequence(
            vec![
                HttpStep::Reply(status, "failure"),
                HttpStep::Reply(StatusCode::OK, ACK),
            ],
            2,
            true,
        )
        .await;
        assert_http_sequence(vec![HttpStep::Reply(status, "failure")], 3, false).await;
    }
}

#[tokio::test]
async fn real_http_does_not_retry_permanent_client_rejections() {
    for status in [
        StatusCode::BAD_REQUEST,
        StatusCode::UNAUTHORIZED,
        StatusCode::FORBIDDEN,
        StatusCode::NOT_FOUND,
    ] {
        assert_http_sequence(vec![HttpStep::Reply(status, "failure")], 1, false).await;
    }
}

#[tokio::test]
async fn real_http_rejects_transport_and_invalid_acknowledgements() {
    for step in [
        HttpStep::Disconnect,
        HttpStep::Truncated,
        HttpStep::Reply(StatusCode::OK, "not json"),
        HttpStep::Reply(StatusCode::OK, r#"{"request_id":"report-id"}"#),
        HttpStep::Reply(StatusCode::OK, r#"{"recorded":true,"request_id":"wrong"}"#),
        HttpStep::Reply(
            StatusCode::OK,
            r#"{"recorded":false,"request_id":"report-id"}"#,
        ),
        HttpStep::Reply(
            StatusCode::OK,
            r#"{"error":{"message":"business failure"}}"#,
        ),
    ] {
        assert_http_sequence(vec![step], 3, false).await;
    }
}

struct TimedFailureUploader {
    attempts: Arc<AtomicUsize>,
    reached: Arc<Notify>,
}

#[async_trait]
impl UsageReportUploadPort for TimedFailureUploader {
    async fn upload(&self, _: &UsageReport) -> Result<(), UploadError> {
        self.attempts.fetch_add(1, Ordering::SeqCst);
        self.reached.notify_one();
        Err(io::Error::other("retryable fixture failure").into())
    }
}

#[tokio::test(start_paused = true)]
async fn retries_wait_for_the_two_backoff_intervals() {
    let attempts = Arc::new(AtomicUsize::new(0));
    let reached = Arc::new(Notify::new());
    let reporter = UsageReporter::new(TimedFailureUploader {
        attempts: attempts.clone(),
        reached: reached.clone(),
    });
    let task = tokio::spawn(async move { reporter.submit(report()).await });
    reached.notified().await;
    assert_eq!(attempts.load(Ordering::SeqCst), 1);
    tokio::time::advance(Duration::from_millis(199)).await;
    tokio::task::yield_now().await;
    assert_eq!(attempts.load(Ordering::SeqCst), 1);
    tokio::time::advance(Duration::from_millis(1)).await;
    tokio::task::yield_now().await;
    assert_eq!(attempts.load(Ordering::SeqCst), 2);
    tokio::time::advance(Duration::from_millis(399)).await;
    tokio::task::yield_now().await;
    assert_eq!(attempts.load(Ordering::SeqCst), 2);
    tokio::time::advance(Duration::from_millis(1)).await;
    tokio::task::yield_now().await;
    assert_eq!(attempts.load(Ordering::SeqCst), 3);
    assert!(task.await.unwrap().is_err());
}
