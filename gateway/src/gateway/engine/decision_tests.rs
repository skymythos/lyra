use super::*;

fn decision_request(entry: &str) -> (String, Value) {
    if entry == "openai_decisions" {
        (
            "/v1/decisions".into(),
            json!({"model":"logical-model","input":"ticket","questions":[{"type":"predicate","name":"urgent","instructions":"urgent?"}]}),
        )
    } else {
        (
            "/v1/systemone".into(),
            json!({"model":"logical-model","state":"ticket","questions":{"urgent":{"type":"noul","instructions":"urgent?"}}}),
        )
    }
}

fn decision_response(upstream: &str) -> Value {
    if upstream == "openai_decisions" {
        json!({"model":"upstream-model","answers":[{"type":"predicate","name":"urgent","probability":0.9}],"usage":{"input_tokens":10,"input_tokens_details":{"cached_tokens":2,"cache_write_tokens":3},"output_tokens":2,"output_tokens_details":{"reasoning_tokens":1},"total_tokens":12}})
    } else {
        json!({"model":"upstream-model","answers":{"urgent":{"type":"noul","noul":0.9}},"usage":{"input_tokens":10,"output_tokens":2}})
    }
}

async fn decision_harness(
    entry: &'static str,
    upstream: &'static str,
    supplier: &HttpFixture,
    claim_allowed: bool,
) -> (ManagedSearchHarness, HttpFixture) {
    decision_harness_with_claim_error(
        entry,
        upstream,
        supplier,
        (!claim_allowed).then_some(StatusCode::CONFLICT),
    )
    .await
}

async fn decision_harness_with_claim_error(
    entry: &'static str,
    upstream: &'static str,
    supplier: &HttpFixture,
    claim_error: Option<StatusCode>,
) -> (ManagedSearchHarness, HttpFixture) {
    let mut harness = managed_search_harness("logical-model", vec![]).await;
    let mut snapshot = valid_snapshot(1, "12", 1, 0);
    snapshot.config.api_key_id = "key-decision-1".into();
    snapshot.config.authorized_models_present = true;
    snapshot.config.authorized_models = vec!["logical-model".into()];
    snapshot.config.allowed_models = vec!["logical-model".into()];
    snapshot
        .config
        .model_protocols
        .insert("logical-model".into(), vec![entry.into()]);
    snapshot.config.supply_enabled = true;
    let cache = Arc::new(ShardedL1::new(L1Ttls::uniform(Duration::from_secs(60))));
    assert!(cache.set_snapshot(snapshot));
    harness.engine.resolver = Arc::new(Resolver::new(
        Arc::new(FixedIdentityStore),
        cache,
        Duration::from_secs(1),
    ));
    harness.engine.decision_routing_enabled = true;
    let target = supplier.url.clone();
    let callback = http_fixture(move |_, body| {
        if body["_fixture_path"].as_str().unwrap().ends_with("/claim") {
            return if let Some(status) = claim_error {
                (
                    status,
                    "application/json",
                    json_bytes(json!({"details":{"reason":"model_protocol_unsupported"}})),
                )
            } else {
                (
                    StatusCode::OK,
                    "application/json",
                    json_bytes(json!({"code":0,"data":{"claimed":true}})),
                )
            };
        }
        assert_eq!(body["_fixture_path"], "/inner/api/v1/supply/reserve-v2");
        assert_eq!(body["entry_protocol"], entry);
        assert_eq!(body["budget_mode"], "decision_input");
        assert!(body["input_bound"].is_null());
        assert!(body["max_output_tokens"].is_null());
        assert_eq!(body["cache_write_ttl"], "30m");
        assert_eq!(body["conversion_contract"], "decision-text-v1");
        assert_eq!(
            body["candidate_protocols"],
            json!([
                entry,
                if entry == "openai_decisions" {
                    "typesafe_systemone"
                } else {
                    "openai_decisions"
                }
            ])
        );
        (
            StatusCode::OK,
            "application/json",
            json_bytes(json!({"code":0,"data":{
                "contract_version":2,"entry_protocol":entry,"upstream_protocol":upstream,
                "conversion_contract":"decision-text-v1","budget_mode":"decision_input",
                "stream":false,"replayed":false,"reservation_id":reservation_id(1),
                "provider_id":"1","offer_id":"2","attempt":1,"affinity_version":1,
                "protocol":if upstream == "openai_decisions" {"openai"} else {"typesafe"},
                "base_url":target,"api_key":"provider-key","upstream_model":"upstream-model",
                "max_input_tokens":100,"max_output_tokens":0
            }})),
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
    (harness, callback)
}

async fn run_decision(
    harness: &ManagedSearchHarness,
    entry: &str,
) -> (StatusCode, Value, UsageReport) {
    let (path, body) = decision_request(entry);
    let response = harness
        .engine
        .handle(managed_search_request(
            &path,
            "11111111-1111-4111-8111-111111111111",
            body,
        ))
        .await;
    let status = response.status();
    let body: Value =
        serde_json::from_slice(&response.into_body().collect().await.unwrap().to_bytes()).unwrap();
    harness.reporter.shutdown(Duration::from_secs(1)).await;
    let reports = harness.uploader.0.lock().unwrap();
    assert_eq!(reports.len(), 1);
    (status, body, reports[0].clone())
}

#[tokio::test]
async fn native_and_both_converted_decisions_settle_actual_supplier_usage_once() {
    for (entry, upstream) in [
        ("openai_decisions", "openai_decisions"),
        ("openai_decisions", "typesafe_systemone"),
        ("typesafe_systemone", "typesafe_systemone"),
        ("typesafe_systemone", "openai_decisions"),
    ] {
        let mut headers = HeaderMap::new();
        headers.insert(
            if upstream == "openai_decisions" {
                "x-request-id"
            } else {
                "request-id"
            },
            HeaderValue::from_static("provider-actual-1"),
        );
        let mut upstream_response = decision_response(upstream);
        if entry == "typesafe_systemone" && upstream == "openai_decisions" {
            upstream_response["usage"]["input_tokens_details"]["cached_tokens"] = json!(0);
            upstream_response["usage"]["input_tokens_details"]["cache_write_tokens"] = json!(0);
            upstream_response["usage"]["output_tokens_details"]["reasoning_tokens"] = json!(0);
        }
        let supplier = http_fixture_with_headers(headers, move |_, _| {
            (
                StatusCode::OK,
                "application/json",
                json_bytes(upstream_response.clone()),
            )
        })
        .await;
        let (harness, callback) = decision_harness(entry, upstream, &supplier, true).await;
        let (status, body, report) = run_decision(&harness, entry).await;
        assert_eq!(status, StatusCode::OK, "{entry} -> {upstream}: {body}");
        assert_eq!(
            body["model"],
            if entry == upstream {
                "upstream-model"
            } else {
                "logical-model"
            }
        );
        if entry == "openai_decisions" && upstream == "typesafe_systemone" {
            assert!(body["usage"]["input_tokens_details"]["cached_tokens"].is_null());
        }
        assert_eq!(report.status, "success");
        assert_eq!(report.delivery_status, "completed");
        assert_eq!(report.upstream_request_id, "provider-actual-1");
        assert_eq!(
            report.token_detail.family,
            if upstream == "openai_decisions" {
                Family::OpenAi
            } else {
                Family::TypeSafe
            }
        );
        assert_eq!(report.token_detail.usage["input_tokens"], 10);
        assert_eq!(supplier.requests.lock().unwrap().len(), 1);
        assert_eq!(callback.requests.lock().unwrap().len(), 2);
        let metrics = metrics_text(&harness);
        assert!(metrics.contains("ai_gateway_initial_supply_routes_total{entry_protocol="));
        assert!(metrics.contains("ai_gateway_provider_send_attempts_total{entry_protocol="));
        assert_eq!(
            metrics
                .lines()
                .filter(|line| line.starts_with("tclaw_gateway_supply_attempts_total{"))
                .count(),
            1
        );
        assert!(metrics.contains("status_code=\"200\"} 1"));
        assert!(metrics.contains("ai_gateway_terminal_deliveries_total{entry_protocol="));
        assert!(metrics.contains("delivery_status=\"completed\""));
        assert!(metrics.contains(&format!("api_protocol=\"{upstream}\"")));
        if entry == "openai_decisions" && upstream == "openai_decisions" {
            assert!(metrics.contains("token_type=\"cache_write\"} 3"));
        }
    }
}

#[tokio::test]
async fn decision_claim_rejection_never_sends_provider_request() {
    let supplier = http_fixture(|_, _| {
        (
            StatusCode::OK,
            "application/json",
            json_bytes(decision_response("openai_decisions")),
        )
    })
    .await;
    let (harness, callback) =
        decision_harness("openai_decisions", "openai_decisions", &supplier, false).await;
    let (status, _, report) = run_decision(&harness, "openai_decisions").await;
    assert_eq!(status, StatusCode::SERVICE_UNAVAILABLE);
    assert_eq!(report.delivery_status, "completed");
    assert_eq!(report.status, "transport_error");
    assert!(supplier.requests.lock().unwrap().is_empty());
    assert_eq!(callback.requests.lock().unwrap().len(), 2);
    let metrics = metrics_text(&harness);
    assert!(!metrics.contains("ai_gateway_provider_send_attempts_total{"));
    assert!(!metrics.contains("tclaw_gateway_supply_attempts_total{"));
}

#[tokio::test]
async fn protocol_disabled_at_decision_claim_is_returned_once_without_provider_call() {
    for entry in ["openai_decisions", "typesafe_systemone"] {
        let supplier = http_fixture(move |_, _| {
            (
                StatusCode::OK,
                "application/json",
                json_bytes(decision_response(entry)),
            )
        })
        .await;
        let (harness, callback) =
            decision_harness_with_claim_error(entry, entry, &supplier, Some(StatusCode::FORBIDDEN))
                .await;
        let (status, body, report) = run_decision(&harness, entry).await;
        assert_eq!(status, StatusCode::FORBIDDEN);
        assert_eq!(body["error"]["code"], "model_protocol_unsupported");
        assert_eq!(report.supply_reservation_id, reservation_id(1));
        assert_eq!(report.status, "transport_error");
        assert_eq!(report.delivery_status, "completed");
        assert!(supplier.requests.lock().unwrap().is_empty());
        assert_eq!(callback.requests.lock().unwrap().len(), 2);
    }
}

#[tokio::test]
async fn missing_provider_id_keeps_native_usage_unknown() {
    let supplier = http_fixture(|_, _| {
        (
            StatusCode::OK,
            "application/json",
            json_bytes(decision_response("openai_decisions")),
        )
    })
    .await;
    let (harness, callback) =
        decision_harness("openai_decisions", "openai_decisions", &supplier, true).await;
    let (status, _, report) = run_decision(&harness, "openai_decisions").await;
    assert_eq!(status, StatusCode::BAD_GATEWAY);
    assert_eq!(report.status, "success");
    assert_eq!(report.delivery_status, "unknown");
    assert!(report.upstream_request_id.is_empty());
    assert_eq!(report.token_detail.usage["input_tokens"], 10);
    assert_eq!(supplier.requests.lock().unwrap().len(), 1);
    assert_eq!(callback.requests.lock().unwrap().len(), 2);
}

#[tokio::test]
async fn conversion_failure_reports_verified_usage_before_client_error() {
    let mut headers = HeaderMap::new();
    headers.insert(
        "x-request-id",
        HeaderValue::from_static("provider-actual-2"),
    );
    let mut upstream_response = decision_response("openai_decisions");
    upstream_response["answers"][0] = json!({"type":"refusal","name":"urgent"});
    let supplier = http_fixture_with_headers(headers, move |_, _| {
        (
            StatusCode::OK,
            "application/json",
            json_bytes(upstream_response.clone()),
        )
    })
    .await;
    let (harness, _callback) =
        decision_harness("typesafe_systemone", "openai_decisions", &supplier, true).await;
    let (status, body, report) = run_decision(&harness, "typesafe_systemone").await;
    assert_eq!(status, StatusCode::BAD_GATEWAY, "{body}");
    assert_eq!(report.status, "success");
    assert_eq!(report.delivery_status, "interrupted");
    assert_eq!(report.upstream_request_id, "provider-actual-2");
    assert_eq!(
        report.token_detail.usage["input_tokens_details"]["cache_write_tokens"],
        3
    );
}

#[tokio::test]
async fn ambiguous_decision_usage_and_echoed_request_id_remain_unknown() {
    for anomaly in ["alias", "over_ceiling", "overflow", "echoed_id"] {
        let mut headers = HeaderMap::new();
        headers.insert(
            "x-request-id",
            HeaderValue::from_str(if anomaly == "echoed_id" {
                "11111111-1111-4111-8111-111111111111"
            } else {
                "provider-actual-3"
            })
            .unwrap(),
        );
        let mut upstream_response = decision_response("openai_decisions");
        match anomaly {
            "alias" => upstream_response["usage"]["prompt_tokens"] = json!(1),
            "over_ceiling" => {
                upstream_response["usage"]["input_tokens"] = json!(101);
                upstream_response["usage"]["total_tokens"] = json!(103);
            }
            "overflow" => {
                upstream_response["usage"]["input_tokens"] = json!(i64::MAX);
                upstream_response["usage"]["output_tokens"] = json!(1);
                upstream_response["usage"]["total_tokens"] = json!(i64::MAX);
            }
            _ => {}
        }
        let supplier = http_fixture_with_headers(headers, move |_, _| {
            (
                StatusCode::OK,
                "application/json",
                json_bytes(upstream_response.clone()),
            )
        })
        .await;
        let (harness, _callback) =
            decision_harness("openai_decisions", "openai_decisions", &supplier, true).await;
        let (status, body, report) = run_decision(&harness, "openai_decisions").await;
        assert_eq!(status, StatusCode::BAD_GATEWAY, "{anomaly}: {body}");
        assert_eq!(report.status, "success");
        assert_eq!(report.delivery_status, "unknown");
        assert_eq!(
            report.token_detail.usage["input_tokens"],
            match anomaly {
                "over_ceiling" => 101,
                "overflow" => i64::MAX,
                _ => 10,
            }
        );
        if anomaly == "alias" {
            assert_eq!(report.token_detail.usage["prompt_tokens"], 1);
        }
        assert_eq!(
            report.upstream_request_id.is_empty(),
            anomaly == "echoed_id"
        );
        assert_eq!(supplier.requests.lock().unwrap().len(), 1);
        let metrics = metrics_text(&harness);
        assert!(metrics.contains("delivery_status=\"unknown\""));
        if anomaly != "echoed_id" {
            assert!(!metrics.contains("tclaw_gateway_llm_tokens_total{model_id=\"logical-model\""));
        }
    }
}

#[tokio::test]
async fn incomplete_http_body_retains_complete_decision_usage_as_unknown() {
    use tokio::io::{AsyncReadExt, AsyncWriteExt};

    let bytes = json_bytes(decision_response("openai_decisions"));
    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url = format!("http://{}", listener.local_addr().unwrap());
    let requests = Arc::new(Mutex::new(Vec::new()));
    let captured = requests.clone();
    let task = tokio::spawn(async move {
        let (mut stream, _) = listener.accept().await.unwrap();
        let mut request = Vec::new();
        loop {
            let mut chunk = [0u8; 4096];
            let count = stream.read(&mut chunk).await.unwrap();
            assert!(count > 0);
            request.extend_from_slice(&chunk[..count]);
            if let Some(header_end) = request.windows(4).position(|window| window == b"\r\n\r\n") {
                let header_end = header_end + 4;
                let head = String::from_utf8_lossy(&request[..header_end]);
                let content_length = head
                    .lines()
                    .find_map(|line| {
                        line.split_once(':').and_then(|(name, value)| {
                            name.eq_ignore_ascii_case("content-length")
                                .then(|| value.trim().parse::<usize>().ok())
                                .flatten()
                        })
                    })
                    .unwrap_or(0);
                if request.len() >= header_end + content_length {
                    break;
                }
            }
        }
        let header_end = request
            .windows(4)
            .position(|window| window == b"\r\n\r\n")
            .unwrap()
            + 4;
        assert!(request.starts_with(b"POST /v1/decisions HTTP/1.1\r\n"));
        let body: Value = serde_json::from_slice(&request[header_end..]).unwrap();
        captured.lock().unwrap().push((HeaderMap::new(), body));
        let header = format!(
            "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nX-Request-Id: provider-truncated-1\r\nContent-Length: {}\r\nConnection: close\r\n\r\n",
            bytes.len() + 1
        );
        stream.write_all(header.as_bytes()).await.unwrap();
        stream.write_all(&bytes).await.unwrap();
        stream.shutdown().await.unwrap();
    });
    let supplier = HttpFixture {
        url,
        requests,
        task,
    };
    let (harness, callback) =
        decision_harness("openai_decisions", "openai_decisions", &supplier, true).await;
    let (status, _, report) = run_decision(&harness, "openai_decisions").await;
    assert_eq!(status, StatusCode::BAD_GATEWAY);
    assert_eq!(report.status, "upstream_error");
    assert_eq!(report.delivery_status, "unknown");
    assert_eq!(report.upstream_request_id, "provider-truncated-1");
    assert_eq!(report.response_model, "upstream-model");
    assert_eq!(report.token_detail.family, Family::OpenAi);
    assert_eq!(report.token_detail.usage["input_tokens"], 10);
    assert_eq!(report.token_detail.usage["output_tokens"], 2);
    assert_eq!(supplier.requests.lock().unwrap().len(), 1);
    assert_eq!(callback.requests.lock().unwrap().len(), 2);
}

#[tokio::test]
async fn decision_success_waits_for_usage_ack() {
    for fail in [false, true] {
        let mut headers = HeaderMap::new();
        headers.insert(
            "x-request-id",
            HeaderValue::from_static("provider-actual-4"),
        );
        let supplier = http_fixture_with_headers(headers, |_, _| {
            (
                StatusCode::OK,
                "application/json",
                json_bytes(decision_response("openai_decisions")),
            )
        })
        .await;
        let (mut harness, _callback) =
            decision_harness("openai_decisions", "openai_decisions", &supplier, true).await;
        let (release, receiver) = watch::channel(false);
        let uploader = GatedUploader {
            reports: Arc::new(Mutex::new(Vec::new())),
            started: Arc::new(Notify::new()),
            release: receiver,
            fail,
        };
        harness.engine.reporter = UsageReporter::new(uploader.clone());
        let (path, body) = decision_request("openai_decisions");
        let task = tokio::spawn(async move {
            harness
                .engine
                .handle(managed_search_request(
                    &path,
                    "11111111-1111-4111-8111-111111111111",
                    body,
                ))
                .await
        });
        uploader.started.notified().await;
        assert!(!task.is_finished());
        assert_eq!(uploader.reports.lock().unwrap().len(), 1);
        release.send(true).unwrap();
        let response = task.await.unwrap();
        assert_eq!(
            response.status(),
            if fail {
                StatusCode::BAD_GATEWAY
            } else {
                StatusCode::OK
            }
        );
        assert_eq!(supplier.requests.lock().unwrap().len(), 1);
    }
}

#[tokio::test]
async fn decision_protocol_requires_authenticated_model_projection() {
    let supplier = http_fixture(|_, _| {
        (
            StatusCode::OK,
            "application/json",
            json_bytes(decision_response("openai_decisions")),
        )
    })
    .await;
    let (mut harness, callback) =
        decision_harness("openai_decisions", "openai_decisions", &supplier, true).await;
    let mut snapshot = valid_snapshot(1, "12", 1, 0);
    snapshot.config.authorized_models_present = true;
    snapshot.config.authorized_models = vec!["logical-model".into()];
    snapshot.config.allowed_models = vec!["logical-model".into()];
    snapshot.config.supply_enabled = true;
    let cache = Arc::new(ShardedL1::new(L1Ttls::uniform(Duration::from_secs(60))));
    assert!(cache.set_snapshot(snapshot));
    harness.engine.resolver = Arc::new(Resolver::new(
        Arc::new(FixedIdentityStore),
        cache,
        Duration::from_secs(1),
    ));
    let (status, _, report) = run_decision(&harness, "openai_decisions").await;
    assert_eq!(status, StatusCode::FORBIDDEN);
    assert_eq!(report.status, "http_403");
    assert!(supplier.requests.lock().unwrap().is_empty());
    assert!(callback.requests.lock().unwrap().is_empty());
}

#[tokio::test]
async fn legacy_snapshot_cannot_use_decision_even_with_protocol_projection() {
    let supplier = http_fixture(|_, _| {
        (
            StatusCode::OK,
            "application/json",
            json_bytes(decision_response("openai_decisions")),
        )
    })
    .await;
    let (mut harness, callback) =
        decision_harness("openai_decisions", "openai_decisions", &supplier, true).await;
    let mut snapshot = valid_snapshot(1, "12", 1, 0);
    snapshot.config.authorized_models_present = false;
    snapshot.config.authorized_models = vec!["logical-model".into()];
    snapshot.config.supply_enabled = true;
    snapshot
        .config
        .model_protocols
        .insert("logical-model".into(), vec!["openai_decisions".into()]);
    let cache = Arc::new(ShardedL1::new(L1Ttls::uniform(Duration::from_secs(60))));
    assert!(cache.set_snapshot(snapshot));
    harness.engine.resolver = Arc::new(Resolver::new(
        Arc::new(FixedIdentityStore),
        cache,
        Duration::from_secs(1),
    ));
    let (status, body, report) = run_decision(&harness, "openai_decisions").await;
    assert_eq!(status, StatusCode::BAD_REQUEST);
    assert_eq!(body["error"]["code"], "model_not_available");
    assert_eq!(report.status, "http_400");
    assert!(supplier.requests.lock().unwrap().is_empty());
    assert!(callback.requests.lock().unwrap().is_empty());
}

#[tokio::test]
async fn decision_provider_rejection_is_never_retried() {
    let supplier = http_fixture(|_, _| {
        (
            StatusCode::SERVICE_UNAVAILABLE,
            "application/json",
            json_bytes(json!({"error":{"message":"unavailable"}})),
        )
    })
    .await;
    let (harness, callback) =
        decision_harness("openai_decisions", "openai_decisions", &supplier, true).await;
    let (status, _, report) = run_decision(&harness, "openai_decisions").await;
    assert_eq!(status, StatusCode::SERVICE_UNAVAILABLE);
    assert_eq!(report.delivery_status, "unknown");
    assert_eq!(supplier.requests.lock().unwrap().len(), 1);
    assert_eq!(callback.requests.lock().unwrap().len(), 2);
}

#[tokio::test]
async fn provider_error_with_native_usage_and_real_id_is_reported_for_settlement() {
    let mut headers = HeaderMap::new();
    headers.insert("x-request-id", HeaderValue::from_static("provider-error-1"));
    let usage = decision_response("openai_decisions")["usage"].clone();
    let supplier = http_fixture_with_headers(headers, move |_, _| {
        (
            StatusCode::SERVICE_UNAVAILABLE,
            "application/json",
            json_bytes(json!({"error":{"message":"unavailable"},"usage":usage})),
        )
    })
    .await;
    let (harness, callback) =
        decision_harness("openai_decisions", "openai_decisions", &supplier, true).await;
    let (status, _, report) = run_decision(&harness, "openai_decisions").await;
    assert_eq!(status, StatusCode::SERVICE_UNAVAILABLE);
    assert_eq!(report.status, "http_5xx");
    assert_eq!(report.delivery_status, "completed");
    assert_eq!(report.upstream_request_id, "provider-error-1");
    assert_eq!(report.token_detail.usage["input_tokens"], 10);
    assert_eq!(supplier.requests.lock().unwrap().len(), 1);
    assert_eq!(callback.requests.lock().unwrap().len(), 2);
}

#[tokio::test]
async fn cancelling_pending_decision_reservation_returns_concurrency() {
    let supplier = http_fixture(|_, _| panic!("unexpected provider call")).await;
    let (harness, _platform) =
        decision_harness("openai_decisions", "openai_decisions", &supplier, true).await;
    let (path, body) = decision_request("openai_decisions");
    cancel_pending_reservation(harness, &path, body).await;
}
