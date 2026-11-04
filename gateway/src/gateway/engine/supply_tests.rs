//! Real HTTP tests for supplier transitions and the single logical usage report.
use super::*;

struct HttpFixture {
    url: String,
    requests: Arc<Mutex<Vec<(HeaderMap, Value)>>>,
    task: JoinHandle<()>,
}

impl Drop for HttpFixture {
    fn drop(&mut self) {
        self.task.abort();
    }
}

async fn http_fixture(
    handler: impl Fn(usize, &Value) -> (StatusCode, &'static str, Bytes) + Send + Sync + 'static,
) -> HttpFixture {
    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url = format!("http://{}", listener.local_addr().unwrap());
    let requests = Arc::new(Mutex::new(Vec::new()));
    let captured = requests.clone();
    let handler = Arc::new(handler);
    let task = tokio::spawn(async move {
        while let Ok((stream, _)) = listener.accept().await {
            let captured = captured.clone();
            let handler = handler.clone();
            tokio::spawn(async move {
                let service = service_fn(move |request: Request<Incoming>| {
                    let captured = captured.clone();
                    let handler = handler.clone();
                    async move {
                        let (parts, body) = request.into_parts();
                        let mut body: Value =
                            serde_json::from_slice(&body.collect().await.unwrap().to_bytes())
                                .unwrap();
                        body["_fixture_path"] = json!(parts.uri.path());
                        let index = {
                            let mut requests = captured.lock().unwrap();
                            let index = requests.len();
                            requests.push((parts.headers, body.clone()));
                            index
                        };
                        let (status, content_type, bytes) = handler(index, &body);
                        Ok::<_, Infallible>(
                            Response::builder()
                                .status(status)
                                .header(CONTENT_TYPE, content_type)
                                .body(Full::new(bytes))
                                .unwrap(),
                        )
                    }
                });
                let _ = http1::Builder::new()
                    .serve_connection(TokioIo::new(stream), service)
                    .await;
            });
        }
    });
    HttpFixture {
        url,
        requests,
        task,
    }
}

fn json_bytes(value: Value) -> Bytes {
    Bytes::from(serde_json::to_vec(&value).unwrap())
}

async fn supply_harness(targets: Vec<String>) -> (ManagedSearchHarness, HttpFixture) {
    supply_harness_with_claim(targets, true).await
}

async fn supply_harness_with_claim(
    targets: Vec<String>,
    claim_allowed: bool,
) -> (ManagedSearchHarness, HttpFixture) {
    let mut harness = managed_search_harness("logical-model", vec![]).await;
    let mut snapshot = valid_snapshot(1, "12", 1, 0);
    snapshot.config.authorized_models_present = true;
    snapshot.config.authorized_models = vec!["logical-model".into()];
    snapshot.config.supply_enabled = true;
    let cache = Arc::new(ShardedL1::new(L1Ttls::uniform(Duration::from_secs(60))));
    assert!(cache.set_snapshot(snapshot));
    harness.engine.resolver = Arc::new(Resolver::new(
        Arc::new(FixedIdentityStore),
        cache,
        Duration::from_secs(1),
    ));
    let reserve_index = std::sync::atomic::AtomicUsize::new(0);
    let callback = http_fixture(move |_, body| {
        if body["_fixture_path"].as_str().unwrap().ends_with("/claim") {
            if !claim_allowed {
                return (StatusCode::CONFLICT, "application/json", json_bytes(json!({"code":409})));
            }
            return (StatusCode::OK, "application/json", json_bytes(json!({"code":0,"data":{"claimed":true}})));
        }
        let index = reserve_index.fetch_add(1, std::sync::atomic::Ordering::SeqCst);
        assert_eq!(body["model"], "logical-model");
        assert_eq!(body["request_id"], "11111111-1111-4111-8111-111111111111");
        if index > 0 {
            assert_eq!(
                body["previous_reservation_id"],
                format!("reservation-{index}")
            );
            assert!(matches!(body["previous_status"].as_u64(), Some(429 | 503)));
        }
        if let Some(target) = targets.get(index) {
            (
                StatusCode::OK,
                "application/json",
                json_bytes(json!({"code":0,"data":{
                    "reservation_id":format!("reservation-{}", index + 1),
                    "provider_id":format!("{}", index + 1), "offer_id":format!("{}", index + 10),
                    "attempt":index + 1, "affinity_version":index + 1, "protocol":"openai", "base_url":target,
                    "api_key":format!("provider-key-{}", index + 1),
                    "upstream_model":format!("upstream-model-{}", index + 1),
                    "max_input_tokens":128000,"max_output_tokens":4096
                }})),
            )
        } else {
            (
                StatusCode::NOT_FOUND,
                "application/json",
                json_bytes(json!({"code":404})),
            )
        }
    })
    .await;
    harness.engine.supply = crate::gateway::supply::SupplyClient::from_report_url(
        crate::adapters::platform_http::PlatformHttpClient::new(
            Some("internal-key"),
            Duration::from_secs(1),
            4096,
        )
        .unwrap(),
        &format!("{}/inner/api/v1/gateway/usage/report", callback.url),
    );
    (harness, callback)
}

async fn run_request(
    harness: &ManagedSearchHarness,
    body: Value,
) -> (StatusCode, Bytes, Vec<UsageReport>) {
    let response = harness
        .engine
        .handle(managed_search_request(
            "/v1/chat/completions",
            "11111111-1111-4111-8111-111111111111",
            body,
        ))
        .await;
    let status = response.status();
    let bytes = response.into_body().collect().await.unwrap().to_bytes();
    harness.reporter.shutdown(Duration::from_secs(1)).await;
    (status, bytes, harness.uploader.0.lock().unwrap().clone())
}

fn request(stream: bool) -> Value {
    json!({"model":"logical-model","stream":stream,"messages":[{"role":"user","content":"hello"}]})
}

#[tokio::test]
async fn rejected_dispatch_claim_never_calls_supplier_and_finalizes_once() {
    let supplier =
        http_fixture(|_, _| (StatusCode::OK, "application/json", json_bytes(json!({})))).await;
    let (harness, callback) = supply_harness_with_claim(vec![supplier.url.clone()], false).await;
    let (status, _, reports) = run_request(&harness, request(false)).await;
    assert_eq!(status, StatusCode::SERVICE_UNAVAILABLE);
    assert!(supplier.requests.lock().unwrap().is_empty());
    assert_eq!(callback.requests.lock().unwrap().len(), 2);
    assert_eq!(reports.len(), 1);
    assert_eq!(reports[0].supply_reservation_id, "reservation-1");
    assert_eq!(reports[0].status, "transport_error");
    assert_eq!(reports[0].delivery_status, "completed");
}

#[tokio::test]
async fn explicit_rejections_switch_supplier_without_changing_logical_request_or_price_identity() {
    for status in [
        StatusCode::TOO_MANY_REQUESTS,
        StatusCode::SERVICE_UNAVAILABLE,
    ] {
        for stream in [false, true] {
            let rejected = http_fixture(move |_, _| {
                (
                    status,
                    "application/json",
                    json_bytes(json!({"error":{"message":"temporarily unavailable"}})),
                )
            })
            .await;
            let success = http_fixture(move |_, body| {
                assert_eq!(body["model"], "upstream-model-2");
                let value = json!({"model":"upstream-model-2","choices":[{"message":{"content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":8,"completion_tokens":3,"total_tokens":11}});
                if stream {
                    (StatusCode::OK, "text/event-stream", Bytes::from(format!("data: {value}\n\ndata: [DONE]\n\n")))
                } else { (StatusCode::OK, "application/json", json_bytes(value)) }
            }).await;
            let (harness, callback) =
                supply_harness(vec![rejected.url.clone(), success.url.clone()]).await;
            let (actual, _, reports) = run_request(&harness, request(stream)).await;
            assert_eq!(actual, StatusCode::OK);
            assert_eq!(
                callback
                    .requests
                    .lock()
                    .unwrap()
                    .iter()
                    .filter(|(_, body)| body.get("model").is_some())
                    .count(),
                2
            );
            assert_eq!(
                rejected.requests.lock().unwrap()[0].0[AUTHORIZATION],
                "Bearer provider-key-1"
            );
            assert_eq!(
                success.requests.lock().unwrap()[0].0[AUTHORIZATION],
                "Bearer provider-key-2"
            );
            assert_eq!(reports.len(), 1);
            assert_eq!(reports[0].model, "logical-model");
            assert_eq!(reports[0].supply_reservation_id, "reservation-2");
            assert_eq!(reports[0].token_detail.usage["prompt_tokens"], 8);
            assert!(
                !serde_json::to_string(&reports)
                    .unwrap()
                    .contains("provider-key")
            );
        }
    }
}

#[tokio::test]
async fn unsafe_errors_and_provider_state_do_not_trigger_supplier_replay() {
    for (status, body, stateful) in [
        (
            StatusCode::BAD_REQUEST,
            json!({"error":{"message":"bad parameter"}}),
            false,
        ),
        (
            StatusCode::BAD_GATEWAY,
            json!({"error":{"message":"upstream result unknown"}}),
            false,
        ),
        (
            StatusCode::GATEWAY_TIMEOUT,
            json!({"error":{"message":"upstream result unknown"}}),
            false,
        ),
        (
            StatusCode::TOO_MANY_REQUESTS,
            json!({"error":{"message":"failed"},"usage":{"prompt_tokens":7,"completion_tokens":2}}),
            false,
        ),
        (
            StatusCode::SERVICE_UNAVAILABLE,
            json!({"error":{"message":"failed"}}),
            true,
        ),
        (
            StatusCode::SERVICE_UNAVAILABLE,
            json!({"message":"unknown shape"}),
            false,
        ),
    ] {
        let bytes = json_bytes(body);
        let expected = bytes.clone();
        let provider = http_fixture(move |_, _| (status, "application/json", bytes.clone())).await;
        let (harness, callback) =
            supply_harness(vec![provider.url.clone(), provider.url.clone()]).await;
        let mut input = request(false);
        if stateful {
            input["previous_response_id"] = json!("provider-owned-response");
        }
        let (actual, bytes, reports) = run_request(&harness, input).await;
        assert_eq!(actual, status);
        assert_eq!(bytes, expected);
        assert_eq!(
            callback
                .requests
                .lock()
                .unwrap()
                .iter()
                .filter(|(_, body)| body.get("model").is_some())
                .count(),
            1
        );
        assert_eq!(provider.requests.lock().unwrap().len(), 1);
        assert_eq!(reports.len(), 1);
        assert_eq!(reports[0].supply_reservation_id, "reservation-1");
    }
}

#[tokio::test]
async fn supplier_exhaustion_preserves_error_and_reports_last_reservation_once() {
    let provider = http_fixture(|_, _| {
        (
            StatusCode::SERVICE_UNAVAILABLE,
            "application/json",
            json_bytes(json!({"error":{"message":"busy"}})),
        )
    })
    .await;
    for targets in [vec![provider.url.clone()], vec![provider.url.clone(); 3]] {
        let count = targets.len();
        let (harness, callback) = supply_harness(targets).await;
        let (status, _, reports) = run_request(&harness, request(false)).await;
        assert_eq!(status, StatusCode::SERVICE_UNAVAILABLE);
        assert_eq!(
            callback
                .requests
                .lock()
                .unwrap()
                .iter()
                .filter(|(_, body)| body.get("model").is_some())
                .count(),
            if count == 1 { 2 } else { 3 }
        );
        assert_eq!(reports.len(), 1);
        assert_eq!(
            reports[0].supply_reservation_id,
            format!("reservation-{count}")
        );
    }
}

#[tokio::test]
async fn stream_output_then_error_is_never_spliced_with_another_supplier() {
    let bytes = Bytes::from_static(b"data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\ndata: {\"error\":{\"message\":\"failed\"}}\n\n");
    let expected = bytes.clone();
    let provider =
        http_fixture(move |_, _| (StatusCode::OK, "text/event-stream", bytes.clone())).await;
    let (harness, callback) = supply_harness(vec![provider.url.clone(); 2]).await;
    let (_, bytes, reports) = run_request(&harness, request(true)).await;
    assert_eq!(bytes, expected);
    assert_eq!(
        callback
            .requests
            .lock()
            .unwrap()
            .iter()
            .filter(|(_, body)| body.get("model").is_some())
            .count(),
        1
    );
    assert_eq!(reports.len(), 1);
}

#[tokio::test]
async fn transport_uncertainty_keeps_the_original_reservation_unknown() {
    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url = format!("http://{}", listener.local_addr().unwrap());
    let disconnected = tokio::spawn(async move {
        let (stream, _) = listener.accept().await.unwrap();
        drop(stream);
    });
    let (harness, callback) = supply_harness(vec![url.clone(), url]).await;
    let (status, _, reports) = run_request(&harness, request(false)).await;
    disconnected.await.unwrap();
    assert_eq!(status, StatusCode::BAD_GATEWAY);
    assert_eq!(
        callback
            .requests
            .lock()
            .unwrap()
            .iter()
            .filter(|(_, body)| body.get("model").is_some())
            .count(),
        1
    );
    assert_eq!(reports.len(), 1);
    assert_eq!(reports[0].supply_reservation_id, "reservation-1");
    assert_eq!(reports[0].delivery_status, "unknown");
}

#[tokio::test]
async fn spend_limit_rejection_surfaces_code_and_message_in_order() {
    for (reason, message) in [
        (
            "member_spend_limit_reached",
            "The member USD spending limit has been reached; ask an administrator or wait for the fixed period to reset",
        ),
        (
            "apikey_spend_limit_reached",
            "The API key USD spending limit has been reached; ask an administrator or wait for the fixed period to reset",
        ),
    ] {
        let mut harness = managed_search_harness("logical-model", vec![]).await;
        let mut snapshot = valid_snapshot(1, "12", 1, 0);
        snapshot.config.authorized_models_present = true;
        snapshot.config.authorized_models = vec!["logical-model".into()];
        snapshot.config.supply_enabled = true;
        let cache = Arc::new(ShardedL1::new(L1Ttls::uniform(Duration::from_secs(60))));
        assert!(cache.set_snapshot(snapshot));
        harness.engine.resolver = Arc::new(Resolver::new(
            Arc::new(FixedIdentityStore),
            cache,
            Duration::from_secs(1),
        ));
        let callback = http_fixture(move |_, body| {
            if body["_fixture_path"].as_str().unwrap().ends_with("/claim") {
                return (
                    StatusCode::OK,
                    "application/json",
                    json_bytes(json!({"code":0,"data":{"claimed":true}})),
                );
            }
            (
                StatusCode::PAYMENT_REQUIRED,
                "application/json",
                json_bytes(json!({"code":402,"details":{"reason":reason,"period_days":1}})),
            )
        })
        .await;
        harness.engine.supply = crate::gateway::supply::SupplyClient::from_report_url(
            crate::adapters::platform_http::PlatformHttpClient::new(
                Some("internal-key"),
                Duration::from_secs(1),
                4096,
            )
            .unwrap(),
            &format!("{}/inner/api/v1/gateway/usage/report", callback.url),
        );
        let (status, bytes, reports) = run_request(&harness, request(false)).await;
        assert_eq!(status, StatusCode::PAYMENT_REQUIRED);
        let body: Value = serde_json::from_slice(&bytes).unwrap();
        assert_eq!(body["error"]["code"], reason);
        assert_eq!(body["error"]["message"], message);
        assert_eq!(reports.len(), 1);
        assert_eq!(reports[0].status, "http_402");
        assert!(reports[0].token_detail.usage.is_empty());
    }
}
