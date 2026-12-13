use super::*;

fn conversion_cases() -> [(&'static str, &'static str, &'static str); 3] {
    [
        ("/v1/responses", "openai_responses", "anthropic_messages"),
        (
            "/v1/responses",
            "openai_responses",
            "openai_chat_completions",
        ),
        (
            "/v1/messages",
            "anthropic_messages",
            "openai_chat_completions",
        ),
    ]
}

fn client_input(path: &str) -> Value {
    if path == "/v1/messages" {
        json!({"model":"logical-model","messages":[{"role":"user","content":"hello"}],"max_tokens":16})
    } else {
        json!({"model":"logical-model","input":"hello","max_output_tokens":16})
    }
}

fn native_response(upstream: &str) -> Value {
    if upstream == "anthropic_messages" {
        json!({"id":"msg_native","type":"message","role":"assistant","model":"upstream-model-1",
            "content":[{"type":"text","text":"hello"}],"stop_reason":"end_turn","stop_sequence":null,
            "usage":{"input_tokens":8,"output_tokens":3,"cache_read_input_tokens":2,"cache_creation_input_tokens":1}})
    } else {
        json!({"id":"chat_native","object":"chat.completion","created":10,"model":"upstream-model-1",
            "choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],
            "usage":{"prompt_tokens":11,"completion_tokens":3,"total_tokens":14,"prompt_tokens_details":{"cached_tokens":2}}})
    }
}

fn provider_headers() -> HeaderMap {
    let mut headers = HeaderMap::new();
    headers.insert("request-id", "provider-request-id".parse().unwrap());
    headers.insert("authorization", "Bearer provider-key-1".parse().unwrap());
    headers.insert("set-cookie", "session=provider-secret".parse().unwrap());
    headers.insert(
        "location",
        "https://upstream.example/private".parse().unwrap(),
    );
    headers.insert("etag", "native-body-hash".parse().unwrap());
    headers.insert("x-upstream-debug", "provider-key-1".parse().unwrap());
    headers
}

async fn run_at_path(
    harness: &ManagedSearchHarness,
    path: &str,
    input: Value,
) -> (StatusCode, HeaderMap, Bytes, Vec<UsageReport>) {
    let mut request = managed_search_request(path, "11111111-1111-4111-8111-111111111111", input);
    request
        .headers_mut()
        .insert("cookie", "client-session=secret".parse().unwrap());
    request
        .headers_mut()
        .insert("x-client-secret", "client-secret".parse().unwrap());
    let response = harness.engine.handle(request).await;
    let status = response.status();
    let headers = response.headers().clone();
    let bytes = response.into_body().collect().await.unwrap().to_bytes();
    harness.reporter.shutdown(Duration::from_secs(1)).await;
    (
        status,
        headers,
        bytes,
        harness.uploader.0.lock().unwrap().clone(),
    )
}

#[tokio::test]
async fn three_non_stream_edges_use_native_auth_and_settle_native_usage() {
    for (path, entry, upstream) in conversion_cases() {
        let native = native_response(upstream);
        let provider_body = json_bytes(native.clone());
        let supplier = http_fixture_with_headers(provider_headers(), move |_, body| {
            assert_eq!(
                body["_fixture_path"],
                if upstream == "anthropic_messages" {
                    "/v1/messages"
                } else {
                    "/v1/chat/completions"
                }
            );
            assert_eq!(body["model"], "upstream-model-1");
            assert_eq!(body["messages"][0]["content"], "hello");
            assert_eq!(body["stream"], false);
            assert_eq!(
                body[if upstream == "anthropic_messages" {
                    "max_tokens"
                } else {
                    "max_completion_tokens"
                }],
                16
            );
            (StatusCode::OK, "application/json", provider_body.clone())
        })
        .await;
        let (harness, callback) =
            supply_harness_for_routes(vec![(supplier.url.clone(), upstream)], true, entry).await;
        let (status, headers, bytes, reports) =
            run_at_path(&harness, path, client_input(path)).await;
        assert_eq!(
            status,
            StatusCode::OK,
            "{entry}->{upstream}: {}",
            String::from_utf8_lossy(&bytes)
        );
        for name in [
            "authorization",
            "set-cookie",
            "location",
            "etag",
            "x-upstream-debug",
            "content-encoding",
        ] {
            assert!(!headers.contains_key(name), "{name}");
        }
        let body: Value = serde_json::from_slice(&bytes).unwrap();
        assert_eq!(body["model"], "logical-model");
        if entry == "openai_responses" {
            assert_eq!(body["object"], "response");
            assert_eq!(body["output"][0]["content"][0]["text"], "hello");
        } else {
            assert_eq!(body["type"], "message");
            assert_eq!(body["content"][0]["text"], "hello");
        }
        assert_eq!(reports.len(), 1);
        assert_eq!(reports[0].status, "success");
        assert_eq!(reports[0].delivery_status, "completed");
        assert_eq!(reports[0].request_path, path);
        assert_eq!(reports[0].upstream_request_id, "provider-request-id");
        assert_eq!(reports[0].response_model, "upstream-model-1");
        assert_eq!(
            reports[0].token_detail.family,
            if upstream == "anthropic_messages" {
                Family::Anthropic
            } else {
                Family::OpenAi
            }
        );
        assert_eq!(
            &reports[0].token_detail.usage,
            native["usage"].as_object().unwrap()
        );
        let requests = supplier.requests.lock().unwrap();
        let sent_headers = &requests[0].0;
        assert!(!sent_headers.contains_key("cookie"));
        assert!(!sent_headers.contains_key("x-client-secret"));
        if upstream == "anthropic_messages" {
            assert_eq!(sent_headers["x-api-key"], "provider-key-1");
            assert_eq!(sent_headers["anthropic-version"], "2023-06-01");
            assert!(!sent_headers.contains_key(AUTHORIZATION));
        } else {
            assert_eq!(sent_headers[AUTHORIZATION], "Bearer provider-key-1");
            assert!(!sent_headers.contains_key("x-api-key"));
            assert!(!sent_headers.contains_key("anthropic-version"));
        }
        let mut actual_body = requests[0].1.clone();
        actual_body.as_object_mut().unwrap().remove("_fixture_path");
        let actual_bytes = serde_json::to_vec(&actual_body).unwrap().len();
        let requests = callback.requests.lock().unwrap();
        assert_eq!(requests.len(), 2);
        assert_eq!(requests[0].1["conversion_contract"], "text-v1");
        assert_eq!(requests[0].1["stream"], false);
        assert!(requests[0].1["input_bound"].as_u64().unwrap() >= actual_bytes as u64);
    }
}

#[tokio::test]
async fn client_conversion_failure_retains_successful_provider_usage_without_leaking_body() {
    for (path, entry, upstream) in conversion_cases() {
        let mut native = native_response(upstream);
        native["unknown_provider_extension"] =
            json!({"secret":"provider-key-1","url":"https://upstream.example/private"});
        let provider_body = json_bytes(native.clone());
        let supplier = http_fixture_with_headers(provider_headers(), move |_, _| {
            (StatusCode::OK, "application/json", provider_body.clone())
        })
        .await;
        let (harness, callback) =
            supply_harness_for_routes(vec![(supplier.url.clone(), upstream)], true, entry).await;
        let (status, headers, bytes, reports) =
            run_at_path(&harness, path, client_input(path)).await;
        assert_eq!(status, StatusCode::BAD_GATEWAY);
        let body = String::from_utf8_lossy(&bytes);
        assert!(body.contains("protocol_conversion_failed"));
        assert!(!body.contains("provider-key-1"));
        assert!(!body.contains("upstream.example"));
        assert!(!headers.contains_key("authorization"));
        assert_eq!(reports.len(), 1);
        assert_eq!(reports[0].status, "success");
        assert_eq!(reports[0].delivery_status, "interrupted");
        assert_eq!(
            &reports[0].token_detail.usage,
            native["usage"].as_object().unwrap()
        );
        assert_eq!(callback.requests.lock().unwrap().len(), 2);
        assert_eq!(supplier.requests.lock().unwrap().len(), 1);
    }
}

#[tokio::test]
async fn converted_provider_http_error_keeps_billable_usage_and_client_error_dialect() {
    for (path, entry, upstream) in conversion_cases() {
        let native = native_response(upstream);
        let provider_body = json_bytes(
            json!({"error":{"message":"provider-key-1 at https://upstream.example"},"model":"upstream-model-1","usage":native["usage"]}),
        );
        let supplier = http_fixture_with_headers(provider_headers(), move |_, _| {
            (
                StatusCode::INTERNAL_SERVER_ERROR,
                "application/json",
                provider_body.clone(),
            )
        })
        .await;
        let (harness, _callback) =
            supply_harness_for_routes(vec![(supplier.url.clone(), upstream)], true, entry).await;
        let (status, _, bytes, reports) = run_at_path(&harness, path, client_input(path)).await;
        assert_eq!(status, StatusCode::INTERNAL_SERVER_ERROR);
        let body: Value = serde_json::from_slice(&bytes).unwrap();
        assert!(body["error"].is_object());
        assert!(!String::from_utf8_lossy(&bytes).contains("provider-key-1"));
        if entry == "anthropic_messages" {
            assert_eq!(body["type"], "error");
        }
        assert_eq!(reports[0].status, "http_5xx");
        assert_eq!(reports[0].delivery_status, "completed");
        assert_eq!(
            &reports[0].token_detail.usage,
            native["usage"].as_object().unwrap()
        );
    }
}

#[tokio::test]
async fn billable_provider_errors_without_valid_request_identity_remain_unknown() {
    for (path, entry, upstream) in conversion_cases() {
        for upstream_status in [
            StatusCode::INTERNAL_SERVER_ERROR,
            StatusCode::TOO_MANY_REQUESTS,
            StatusCode::SERVICE_UNAVAILABLE,
        ] {
            for identity in ["missing", "overlong"] {
                let native = native_response(upstream);
                let provider_body = json_bytes(json!({
                    "error":{"message":"provider rejected after generating billable usage"},
                    "model":"upstream-model-1", "usage":native["usage"]
                }));
                let mut headers = provider_headers();
                if identity == "missing" {
                    headers.remove("request-id");
                } else {
                    headers.insert("request-id", "r".repeat(513).parse().unwrap());
                }
                let supplier = http_fixture_with_headers(headers, move |_, _| {
                    (upstream_status, "application/json", provider_body.clone())
                })
                .await;
                // A second eligible target proves that a paid 429/503 cannot
                // turn into a free rejection or a second upstream inference.
                let (harness, callback) = supply_harness_for_routes(
                    vec![
                        (supplier.url.clone(), upstream),
                        (supplier.url.clone(), upstream),
                    ],
                    true,
                    entry,
                )
                .await;
                let (status, response_headers, bytes, reports) =
                    run_at_path(&harness, path, client_input(path)).await;
                let scenario = format!("{entry}->{upstream} {upstream_status} {identity}");
                assert_eq!(status, upstream_status, "{scenario}");
                if let Some(client_request_id) = response_headers.get("request-id") {
                    assert_eq!(
                        client_request_id, "11111111-1111-4111-8111-111111111111",
                        "{scenario}"
                    );
                }
                assert!(
                    !String::from_utf8_lossy(&bytes).contains(&"r".repeat(513)),
                    "{scenario}"
                );
                assert_eq!(reports.len(), 1, "{scenario}");
                assert_eq!(reports[0].status, "upstream_error", "{scenario}");
                assert_eq!(reports[0].delivery_status, "unknown", "{scenario}");
                assert!(reports[0].upstream_request_id.is_empty(), "{scenario}");
                assert_eq!(
                    reports[0].supply_reservation_id,
                    reservation_id(1),
                    "{scenario}"
                );
                assert_eq!(
                    reports[0].token_detail.family,
                    if upstream == "anthropic_messages" {
                        Family::Anthropic
                    } else {
                        Family::OpenAi
                    },
                    "{scenario}"
                );
                assert_eq!(
                    &reports[0].token_detail.usage,
                    native["usage"].as_object().unwrap(),
                    "{scenario}"
                );
                assert_eq!(supplier.requests.lock().unwrap().len(), 1, "{scenario}");
                assert_eq!(callback.requests.lock().unwrap().len(), 2, "{scenario}");
            }
        }
    }
}

#[tokio::test]
async fn cached_only_provider_usage_also_requires_request_identity() {
    for usage in [
        json!({"input_tokens":0,"output_tokens":0,"cache_read_input_tokens":5}),
        json!({"input_tokens":0,"output_tokens":0,"cache_creation_input_tokens":5}),
    ] {
        let provider_body = json_bytes(json!({"error":{"message":"capacity"},"usage":usage}));
        let supplier = http_fixture(move |_, _| {
            (
                StatusCode::SERVICE_UNAVAILABLE,
                "application/json",
                provider_body.clone(),
            )
        })
        .await;
        let (harness, callback) = supply_harness_for_routes(
            vec![(supplier.url.clone(), "anthropic_messages")],
            true,
            "openai_responses",
        )
        .await;
        let (status, _, _, reports) =
            run_at_path(&harness, "/v1/responses", client_input("/v1/responses")).await;
        assert_eq!(status, StatusCode::SERVICE_UNAVAILABLE);
        assert_eq!(reports.len(), 1);
        assert_eq!(reports[0].status, "upstream_error");
        assert_eq!(reports[0].delivery_status, "unknown");
        assert_eq!(&reports[0].token_detail.usage, usage.as_object().unwrap());
        assert_eq!(callback.requests.lock().unwrap().len(), 2);
    }
}

#[tokio::test]
async fn missing_request_identity_or_unverified_usage_never_releases_the_reservation_as_free() {
    for failure in [
        "identity",
        "missing_usage",
        "negative_usage",
        "overflow_usage",
    ] {
        let mut native = native_response("anthropic_messages");
        let headers = if failure == "identity" {
            HeaderMap::new()
        } else {
            provider_headers()
        };
        match failure {
            "missing_usage" => {
                native.as_object_mut().unwrap().remove("usage");
            }
            "negative_usage" => native["usage"]["input_tokens"] = json!(-1),
            "overflow_usage" => native["usage"]["input_tokens"] = json!(u64::MAX),
            _ => {}
        }
        let provider_body = json_bytes(native.clone());
        let supplier = http_fixture_with_headers(headers, move |_, _| {
            (StatusCode::OK, "application/json", provider_body.clone())
        })
        .await;
        let (harness, callback) = supply_harness_for_routes(
            vec![(supplier.url.clone(), "anthropic_messages")],
            true,
            "openai_responses",
        )
        .await;
        let (status, _, bytes, reports) =
            run_at_path(&harness, "/v1/responses", client_input("/v1/responses")).await;
        assert_eq!(status, StatusCode::BAD_GATEWAY, "{failure}");
        assert_eq!(reports[0].status, "upstream_error", "{failure}");
        assert_eq!(reports[0].delivery_status, "unknown", "{failure}");
        assert_eq!(reports[0].token_detail.family, Family::Anthropic);
        if failure == "identity" {
            assert!(
                String::from_utf8_lossy(&bytes).contains("upstream_request_identity_unavailable")
            );
            assert!(reports[0].upstream_request_id.is_empty());
            assert_eq!(
                &reports[0].token_detail.usage,
                native["usage"].as_object().unwrap()
            );
        } else if failure == "missing_usage" {
            assert!(reports[0].token_detail.usage.is_empty());
        } else {
            assert_eq!(reports[0].token_detail.usage["output_tokens"], 3);
            assert_eq!(reports[0].token_detail.usage["cache_read_input_tokens"], 2);
            assert!(!reports[0].token_detail.usage.contains_key("input_tokens"));
        }
        assert_eq!(reports[0].response_model, "upstream-model-1");
        assert_eq!(callback.requests.lock().unwrap().len(), 2);
        assert_eq!(supplier.requests.lock().unwrap().len(), 1);
    }
}

#[tokio::test]
async fn safe_rejection_can_switch_protocols_from_the_frozen_original_request() {
    let rejected = http_fixture(|_, body| {
        assert_eq!(body["_fixture_path"], "/v1/messages");
        assert_eq!(body["max_tokens"], 4096);
        (
            StatusCode::SERVICE_UNAVAILABLE,
            "application/json",
            json_bytes(json!({"error":{"message":"capacity unavailable"}})),
        )
    })
    .await;
    let native = native_response("openai_chat_completions");
    let provider_body = json_bytes(native.clone());
    let accepted = http_fixture_with_headers(provider_headers(), move |_, body| {
        assert_eq!(body["_fixture_path"], "/v1/chat/completions");
        assert_eq!(body["model"], "upstream-model-2");
        assert_eq!(body["max_completion_tokens"], 4096);
        assert_eq!(body["messages"][0]["content"], "hello");
        assert!(body.get("max_tokens").is_none());
        (StatusCode::OK, "application/json", provider_body.clone())
    })
    .await;
    let (harness, callback) = supply_harness_for_routes(
        vec![
            (rejected.url.clone(), "anthropic_messages"),
            (accepted.url.clone(), "openai_chat_completions"),
        ],
        true,
        "openai_responses",
    )
    .await;
    let (status, _, _, reports) = run_at_path(
        &harness,
        "/v1/responses",
        json!({"model":"logical-model","input":"hello"}),
    )
    .await;
    assert_eq!(status, StatusCode::OK);
    assert_eq!(reports.len(), 1);
    assert_eq!(reports[0].supply_reservation_id, reservation_id(2));
    assert_eq!(reports[0].token_detail.family, Family::OpenAi);
    assert_eq!(
        &reports[0].token_detail.usage,
        native["usage"].as_object().unwrap()
    );
    assert_eq!(callback.requests.lock().unwrap().len(), 4);
    assert_eq!(
        rejected.requests.lock().unwrap()[0].0["x-api-key"],
        "provider-key-1"
    );
    let accepted_requests = accepted.requests.lock().unwrap();
    assert_eq!(
        accepted_requests[0].0[AUTHORIZATION],
        "Bearer provider-key-2"
    );
    assert!(!accepted_requests[0].0.contains_key("x-api-key"));
}

#[tokio::test]
async fn tool_result_usage_fields_never_override_provider_usage() {
    let native = json!({"id":"msg_tool","type":"message","role":"assistant","model":"upstream-model-1",
        "content":[{"type":"tool_use","id":"call_1","name":"lookup","input":{"usage":{"input_tokens":999999},"key":"x"}}],
        "stop_reason":"tool_use","usage":{"input_tokens":8,"output_tokens":3}});
    let provider_body = json_bytes(native.clone());
    let supplier = http_fixture_with_headers(provider_headers(), move |_, body| {
        assert_eq!(body["tools"][0]["name"], "lookup");
        assert!(body["tools"][0]["input_schema"].is_object());
        (StatusCode::OK, "application/json", provider_body.clone())
    })
    .await;
    let (harness, _callback) = supply_harness_for_routes(
        vec![(supplier.url.clone(), "anthropic_messages")],
        true,
        "openai_responses",
    )
    .await;
    let mut input = client_input("/v1/responses");
    input["tools"] =
        json!([{"type":"function","name":"lookup","parameters":{"type":"object"},"strict":false}]);
    let (status, _, bytes, reports) = run_at_path(&harness, "/v1/responses", input).await;
    assert_eq!(status, StatusCode::OK);
    let body: Value = serde_json::from_slice(&bytes).unwrap();
    assert_eq!(body["output"][0]["type"], "function_call");
    assert!(
        body["output"][0]["arguments"]
            .as_str()
            .unwrap()
            .contains("999999")
    );
    assert_eq!(
        &reports[0].token_detail.usage,
        native["usage"].as_object().unwrap()
    );
}

fn native_stream(upstream: &str) -> Bytes {
    if upstream == "anthropic_messages" {
        Bytes::from_static(concat!(
            "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg-1\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"upstream-model-1\",\"content\":[],\"stop_reason\":null,\"stop_sequence\":null,\"usage\":{\"input_tokens\":8,\"output_tokens\":0}}}\n\n",
            "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n",
            "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hello\"}}\n\n",
            "event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n",
            "event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\",\"stop_sequence\":null},\"usage\":{\"output_tokens\":3}}\n\n",
            "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
        ).as_bytes())
    } else {
        Bytes::from_static(concat!(
            "data: {\"id\":\"chat-1\",\"object\":\"chat.completion.chunk\",\"model\":\"upstream-model-1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hello\"},\"finish_reason\":null}]}\n\n",
            "data: {\"id\":\"chat-1\",\"object\":\"chat.completion.chunk\",\"model\":\"upstream-model-1\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n",
            "data: {\"id\":\"chat-1\",\"object\":\"chat.completion.chunk\",\"model\":\"upstream-model-1\",\"choices\":[],\"usage\":{\"prompt_tokens\":11,\"completion_tokens\":3,\"total_tokens\":14}}\n\n",
            "data: [DONE]\n\n"
        ).as_bytes())
    }
}

#[tokio::test]
async fn three_stream_edges_dispatch_over_http_and_report_native_facts() {
    for (path, entry, upstream) in conversion_cases() {
        let wire = native_stream(upstream);
        let supplier = http_fixture_with_headers(provider_headers(), move |_, body| {
            assert_eq!(body["stream"], true);
            (StatusCode::OK, "text/event-stream", wire.clone())
        })
        .await;
        let (mut harness, callback) =
            supply_harness_for_routes(vec![(supplier.url.clone(), upstream)], true, entry).await;
        harness.engine.text_stream_conversion_enabled = true;
        let mut input = client_input(path);
        input["stream"] = json!(true);
        let (status, headers, body, reports) = run_at_path(&harness, path, input).await;
        assert_eq!(status, StatusCode::OK, "{}", String::from_utf8_lossy(&body));
        assert_eq!(headers[CONTENT_TYPE], "text/event-stream");
        let output = std::str::from_utf8(&body).unwrap();
        assert!(output.contains("hello"));
        assert!(output.contains("logical-model"));
        assert!(!output.contains("upstream-model-1"));
        assert!(output.contains(if entry == "openai_responses" {
            "response.completed"
        } else {
            "message_stop"
        }));
        assert_eq!(reports.len(), 1);
        assert_eq!(reports[0].delivery_status, "completed");
        assert_eq!(reports[0].upstream_request_id, "provider-request-id");
        assert_eq!(reports[0].response_model, "upstream-model-1");
        assert_eq!(
            reports[0].token_detail.usage[if upstream == "anthropic_messages" {
                "input_tokens"
            } else {
                "prompt_tokens"
            }],
            if upstream == "anthropic_messages" {
                8
            } else {
                11
            }
        );
        assert_eq!(supplier.requests.lock().unwrap().len(), 1);
        assert_eq!(callback.requests.lock().unwrap().len(), 2);
    }
}

#[tokio::test]
async fn converted_stream_http_rejection_never_retries() {
    let supplier = http_fixture_with_headers(provider_headers(), |_, _| {
        (
            StatusCode::SERVICE_UNAVAILABLE,
            "application/json",
            json_bytes(json!({"error":{"message":"overloaded"}})),
        )
    })
    .await;
    let (mut harness, callback) = supply_harness_for_routes(
        vec![
            (supplier.url.clone(), "openai_chat_completions"),
            (supplier.url.clone(), "openai_chat_completions"),
        ],
        true,
        "openai_responses",
    )
    .await;
    harness.engine.text_stream_conversion_enabled = true;
    let mut input = client_input("/v1/responses");
    input["stream"] = json!(true);
    let (status, _, _, reports) = run_at_path(&harness, "/v1/responses", input).await;
    assert_eq!(status, StatusCode::SERVICE_UNAVAILABLE);
    assert_eq!(supplier.requests.lock().unwrap().len(), 1);
    assert_eq!(callback.requests.lock().unwrap().len(), 2);
    assert_eq!(reports.len(), 1);
    assert!(reports[0].is_stream);
}

#[tokio::test]
async fn oversized_stream_usage_preserves_bounded_unambiguous_native_facts() {
    use crate::gateway::{
        delivery::{ConvertedStreamBody, ConvertedStreamOwner},
        protocol_adapter::{AdapterKind, StreamAdapter, convert_request},
    };
    let (_reporter, uploader, _, mut finalizer) =
        cancellation_drain_harness("oversized-stream-usage", true);
    finalizer.upstream_request_id = "provider-request-id".into();
    let context = convert_request(
        AdapterKind::ResponsesToMessages,
        br#"{"model":"m","input":"hi","max_output_tokens":16}"#,
    )
    .unwrap()
    .response_context;
    let adapter = StreamAdapter::new(AdapterKind::ResponsesToMessages, context).unwrap();
    let original = String::from_utf8(native_stream("anthropic_messages").to_vec()).unwrap();
    let original = original.replace(
        "\"input_tokens\":8,\"output_tokens\":0",
        "\"input_tokens\":8,\"output_tokens\":0,\"cache_read_input_tokens\":2",
    );
    let oversized = format!(
        "\"output_tokens\":3,\"oversized\":\"{}\"",
        "x".repeat(70_000)
    );
    let wire = original.replace("\"output_tokens\":3", &oversized);
    let body = ConvertedStreamOwner::new(ConvertedStreamBody::new(
        Full::new(Bytes::from(wire)),
        adapter,
        finalizer.with_usage_path("/v1/messages"),
        Duration::from_secs(1),
    ));
    assert!(body.collect().await.is_err());
    let reports = uploader.0.lock().unwrap();
    assert_eq!(reports.len(), 1);
    assert_eq!(reports[0].delivery_status, "unknown");
    assert_eq!(reports[0].response_model, "upstream-model-1");
    assert_eq!(reports[0].token_detail.usage["input_tokens"], 8);
    assert_eq!(reports[0].token_detail.usage["cache_read_input_tokens"], 2);
    assert!(!reports[0].token_detail.usage.contains_key("output_tokens"));
    assert!(!reports[0].token_detail.usage.contains_key("oversized"));
    assert!(serde_json::to_vec(&reports[0]).unwrap().len() < 64 * 1024);
}

#[tokio::test]
async fn cancelled_converted_stream_drains_and_reports_confirmed_native_usage() {
    use crate::gateway::{
        delivery::{ConvertedStreamBody, ConvertedStreamOwner},
        protocol_adapter::{AdapterKind, StreamAdapter},
    };
    let (reporter, uploader, drain, mut finalizer) =
        cancellation_drain_harness("converted-cancelled", true);
    finalizer.upstream_request_id = "provider-request-id".into();
    let adapter = StreamAdapter::new(AdapterKind::MessagesToChat, None).unwrap();
    let body = ConvertedStreamOwner::new(ConvertedStreamBody::new(
        Full::new(native_stream("openai_chat_completions")),
        adapter,
        finalizer,
        Duration::from_secs(1),
    ));
    drop(body);
    reporter.shutdown(Duration::from_secs(1)).await;
    for _ in 0..100 {
        if drain.status(reporter.pending()).upstream_body_drains == 0 {
            break;
        }
        tokio::task::yield_now().await;
    }
    let reports = uploader.0.lock().unwrap();
    assert_eq!(reports.len(), 1);
    assert_eq!(reports[0].delivery_status, "cancelled_by_client");
    assert_eq!(reports[0].token_detail.usage["prompt_tokens"], 11);
    assert_eq!(drain.status(reporter.pending()).upstream_body_drains, 0);
}

#[tokio::test]
async fn cache_bucket_overflow_preserves_native_usage_on_conversion_failure() {
    let mut native = native_response("openai_chat_completions");
    native["usage"]["prompt_tokens_details"] = json!({"cached_tokens":7,"cache_write_tokens":5});
    let expected = native["usage"].clone();
    let provider_body = json_bytes(native);
    let supplier = http_fixture_with_headers(provider_headers(), move |_, _| {
        (StatusCode::OK, "application/json", provider_body.clone())
    })
    .await;
    let (harness, _callback) = supply_harness_for_routes(
        vec![(supplier.url.clone(), "openai_chat_completions")],
        true,
        "anthropic_messages",
    )
    .await;
    let (status, _, bytes, reports) =
        run_at_path(&harness, "/v1/messages", client_input("/v1/messages")).await;
    assert_eq!(
        status,
        StatusCode::BAD_GATEWAY,
        "{}",
        String::from_utf8_lossy(&bytes)
    );
    assert_eq!(reports.len(), 1);
    assert_eq!(reports[0].delivery_status, "interrupted");
    assert_eq!(
        Value::Object(reports[0].token_detail.usage.clone()),
        expected
    );
}

#[tokio::test]
async fn stream_cache_bucket_overflow_remains_unknown_with_native_usage() {
    use crate::gateway::{
        delivery::{ConvertedStreamBody, ConvertedStreamOwner},
        protocol_adapter::{AdapterKind, StreamAdapter},
    };
    let (_reporter, uploader, _, mut finalizer) =
        cancellation_drain_harness("cache-overflow-stream", true);
    finalizer.upstream_request_id = "provider-request-id".into();
    let source = String::from_utf8(native_stream("openai_chat_completions").to_vec()).unwrap();
    let wire = source.replace("\"prompt_tokens\":11", "\"prompt_tokens_details\":{\"cached_tokens\":7,\"cache_write_tokens\":5},\"prompt_tokens\":11");
    let adapter = StreamAdapter::new(AdapterKind::MessagesToChat, None).unwrap();
    let body = ConvertedStreamOwner::new(ConvertedStreamBody::new(
        Full::new(Bytes::from(wire)),
        adapter,
        finalizer.with_usage_path("/v1/chat/completions"),
        Duration::from_secs(1),
    ));
    assert!(body.collect().await.is_err());
    let reports = uploader.0.lock().unwrap();
    assert_eq!(reports.len(), 1);
    assert_eq!(reports[0].delivery_status, "unknown");
    assert_eq!(reports[0].token_detail.usage["prompt_tokens"], 11);
    assert_eq!(
        reports[0].token_detail.usage["prompt_tokens_details"]["cached_tokens"],
        7
    );
    assert_eq!(
        reports[0].token_detail.usage["prompt_tokens_details"]["cache_write_tokens"],
        5
    );
}

#[tokio::test]
async fn unverified_buffered_usage_keeps_bounded_native_facts_and_model() {
    let cases = [
        json!({"prompt_tokens":11,"completion_tokens":3,"total_tokens":14,"prompt_tokens_details":{"cached_tokens":12,"cache_write_tokens":0}}),
        json!({"prompt_tokens":11,"completion_tokens":3,"total_tokens":14,"prompt_tokens_details":{"cached_tokens":null,"cache_write_tokens":0}}),
        json!({"prompt_tokens":9223372036854775808u64,"completion_tokens":3,"total_tokens":14}),
        json!({"prompt_tokens":11,"completion_tokens":3,"total_tokens":14,"large":"x".repeat(70000)}),
    ];
    for (usage, upstream_status) in cases.into_iter().map(|usage| (usage, StatusCode::OK)).chain(std::iter::once((
        json!({"prompt_tokens":11,"completion_tokens":3,"total_tokens":14,"prompt_tokens_details":{"cached_tokens":12,"cache_write_tokens":0}}),
        StatusCode::SERVICE_UNAVAILABLE,
    ))) {
        let mut native = native_response("openai_chat_completions");
        native["usage"] = usage.clone();
        let provider_body = json_bytes(native);
        let supplier = http_fixture_with_headers(provider_headers(), move |_, _| {
            (upstream_status, "application/json", provider_body.clone())
        })
        .await;
        let (harness, _callback) = supply_harness_for_routes(
            vec![(supplier.url.clone(), "openai_chat_completions")],
            true,
            "anthropic_messages",
        )
        .await;
        let (status, _, _, reports) =
            run_at_path(&harness, "/v1/messages", client_input("/v1/messages")).await;
        assert_eq!(status, if upstream_status.is_success() { StatusCode::BAD_GATEWAY } else { upstream_status });
        assert_eq!(reports.len(), 1);
        assert_eq!(reports[0].delivery_status, "unknown");
        assert_eq!(reports[0].response_model, "upstream-model-1");
        assert_eq!(reports[0].token_detail.usage["completion_tokens"], 3);
        assert!(!reports[0].token_detail.usage.contains_key("large"));
        assert!(serde_json::to_vec(&reports[0]).unwrap().len() < 64 * 1024);
        if usage["prompt_tokens"]
            .as_u64()
            .is_some_and(|count| count > i64::MAX as u64)
        {
            assert!(!reports[0].token_detail.usage.contains_key("prompt_tokens"));
        }
        if usage["prompt_tokens_details"]["cached_tokens"].is_null() {
            assert!(
                reports[0]
                    .token_detail
                    .usage
                    .get("prompt_tokens_details")
                    .is_none_or(|details| details.get("cached_tokens").is_none())
            );
        }
    }
}

fn native_ttl_stream(upstream: &str) -> String {
    let source = String::from_utf8(native_stream(upstream).to_vec()).unwrap();
    if upstream == "anthropic_messages" {
        source.replace(
            "\"input_tokens\":8,\"output_tokens\":0",
            "\"input_tokens\":8,\"output_tokens\":0,\"cache_creation_input_tokens\":5,\"cache_creation\":{\"ephemeral_5m_input_tokens\":2,\"ephemeral_1h_input_tokens\":4}",
        ).replace(
            "\"output_tokens\":3",
            "\"output_tokens\":3,\"cache_creation\":{\"ephemeral_1h_input_tokens\":3}",
        )
    } else {
        source.replace(
            "\"prompt_tokens\":11",
            "\"prompt_tokens\":11,\"prompt_tokens_details\":{\"cached_tokens\":2,\"cache_write_tokens\":5,\"cache_write_tokens_details\":{\"ttl_30m_tokens\":2,\"ttl_12h_tokens\":3}}",
        )
    }
}

fn expected_ttl_usage(upstream: &str) -> Value {
    if upstream == "anthropic_messages" {
        json!({"input_tokens":8,"output_tokens":3,"cache_creation_input_tokens":5,
            "cache_creation":{"ephemeral_5m_input_tokens":2,"ephemeral_1h_input_tokens":3}})
    } else {
        json!({"prompt_tokens":11,"completion_tokens":3,"total_tokens":14,
            "prompt_tokens_details":{"cached_tokens":2,"cache_write_tokens":5,
                "cache_write_tokens_details":{"ttl_30m_tokens":2,"ttl_12h_tokens":3}}})
    }
}

#[tokio::test]
async fn converted_stream_partial_ttl_usage_reports_native_buckets() {
    for (path, entry, upstream) in conversion_cases() {
        let wire = Bytes::from(native_ttl_stream(upstream));
        let supplier = http_fixture_with_headers(provider_headers(), move |_, _| {
            (StatusCode::OK, "text/event-stream", wire.clone())
        })
        .await;
        let (mut harness, _callback) =
            supply_harness_for_routes(vec![(supplier.url.clone(), upstream)], true, entry).await;
        harness.engine.text_stream_conversion_enabled = true;
        let mut input = client_input(path);
        input["stream"] = json!(true);
        let (status, _, body, reports) = run_at_path(&harness, path, input).await;
        assert_eq!(status, StatusCode::OK);
        assert!(String::from_utf8_lossy(&body).contains("hello"));
        assert_eq!(reports.len(), 1);
        assert_eq!(reports[0].delivery_status, "completed");
        assert_eq!(
            Value::Object(reports[0].token_detail.usage.clone()),
            expected_ttl_usage(upstream)
        );
    }
}

#[tokio::test]
async fn truncated_converted_stream_reports_only_known_ttl_facts() {
    use crate::gateway::{
        delivery::{ConvertedStreamBody, ConvertedStreamOwner},
        protocol_adapter::{AdapterKind, StreamAdapter, convert_request},
    };
    for upstream in ["anthropic_messages", "openai_chat_completions"] {
        let (_reporter, uploader, _, mut finalizer) =
            cancellation_drain_harness("ttl-truncated", true);
        finalizer.upstream_request_id = "provider-request-id".into();
        let (kind, context, usage_path, terminal) = if upstream == "anthropic_messages" {
            let kind = AdapterKind::ResponsesToMessages;
            let context = convert_request(
                kind,
                br#"{"model":"m","input":"hi","max_output_tokens":16}"#,
            )
            .unwrap()
            .response_context;
            (kind, context, "/v1/messages", "event: message_stop")
        } else {
            (
                AdapterKind::MessagesToChat,
                None,
                "/v1/chat/completions",
                "data: [DONE]",
            )
        };
        let source = native_ttl_stream(upstream);
        let (wire, _) = source.split_once(terminal).unwrap();
        let wire = wire.replace("\"ephemeral_5m_input_tokens\":2", "\"ephemeral_5m_input_tokens\":2,\"secret\":\"provider-secret\",\"ttl_future_tokens\":99")
            .replace("\"ttl_30m_tokens\":2", "\"ttl_30m_tokens\":2,\"secret\":\"provider-secret\",\"ttl_future_tokens\":99");
        let adapter = StreamAdapter::new(kind, context).unwrap();
        let body = ConvertedStreamOwner::new(ConvertedStreamBody::new(
            Full::new(Bytes::from(wire)),
            adapter,
            finalizer.with_usage_path(usage_path),
            Duration::from_secs(1),
        ));
        assert!(body.collect().await.is_err());
        let reports = uploader.0.lock().unwrap();
        assert_eq!(reports.len(), 1);
        assert_eq!(reports[0].delivery_status, "unknown");
        assert_eq!(
            Value::Object(reports[0].token_detail.usage.clone()),
            expected_ttl_usage(upstream)
        );
        assert!(
            !serde_json::to_string(&reports[0])
                .unwrap()
                .contains("provider-secret")
        );
    }
}

#[tokio::test]
async fn invalid_buffered_conversion_reports_only_known_ttl_facts() {
    for (path, entry, upstream) in conversion_cases() {
        let mut native = native_response(upstream);
        let mut expected = expected_ttl_usage(upstream);
        if upstream == "anthropic_messages" {
            expected["cache_creation_input_tokens"] = json!(6);
            expected["cache_creation_input_1h_tokens"] = json!(3);
        } else {
            expected["prompt_tokens_details"]["cached_tokens"] = json!(12);
        }
        native["usage"] = expected.clone();
        let details = if upstream == "anthropic_messages" {
            &mut native["usage"]["cache_creation"]
        } else {
            &mut native["usage"]["prompt_tokens_details"]["cache_write_tokens_details"]
        };
        details["secret"] = json!("provider-secret");
        details["ttl_future_tokens"] = json!(99);
        details["nested"] = json!({"ttl_30m_tokens":123});
        // Extra Responses-shaped details cannot establish native settlement,
        // but bounded review facts still retain their numeric TTL leaves.
        native["usage"]["input_tokens_details"] = json!({
            "cache_write_tokens":5,
            "cache_write_tokens_details":{"ttl_30m_tokens":2,"ttl_12h_tokens":"provider-secret","ttl_future_tokens":9},
        });
        expected["input_tokens_details"] = json!({
            "cache_write_tokens":5,"cache_write_tokens_details":{"ttl_30m_tokens":2},
        });
        let provider_body = json_bytes(native);
        let supplier = http_fixture_with_headers(provider_headers(), move |_, _| {
            (StatusCode::OK, "application/json", provider_body.clone())
        })
        .await;
        let (harness, _callback) =
            supply_harness_for_routes(vec![(supplier.url.clone(), upstream)], true, entry).await;
        let (status, _, _, reports) = run_at_path(&harness, path, client_input(path)).await;
        assert_eq!(status, StatusCode::BAD_GATEWAY);
        assert_eq!(reports.len(), 1);
        assert_eq!(reports[0].delivery_status, "unknown");
        assert_eq!(
            Value::Object(reports[0].token_detail.usage.clone()),
            expected
        );
        assert!(
            !serde_json::to_string(&reports[0])
                .unwrap()
                .contains("provider-secret")
        );
    }
}

#[tokio::test]
async fn conflicting_stream_ttl_facts_are_omitted_from_failure_report() {
    use crate::gateway::{
        delivery::{ConvertedStreamBody, ConvertedStreamOwner},
        protocol_adapter::{AdapterKind, StreamAdapter},
    };
    let (_reporter, uploader, _, mut finalizer) = cancellation_drain_harness("ttl-conflict", true);
    finalizer.upstream_request_id = "provider-request-id".into();
    let source = native_ttl_stream("openai_chat_completions");
    let (prefix, _) = source.split_once("data: [DONE]").unwrap();
    // A named Chat event is invalid. Its observed usage conflicts with the
    // earlier authoritative TTL, so neither value may become a review fact.
    let wire = format!(
        "{prefix}event: unexpected\ndata: {{\"usage\":{{\"prompt_tokens_details\":{{\"cache_write_tokens_details\":{{\"ttl_30m_tokens\":4,\"ttl_12h_tokens\":3}}}}}}}}\n\n"
    );
    let adapter = StreamAdapter::new(AdapterKind::MessagesToChat, None).unwrap();
    let body = ConvertedStreamOwner::new(ConvertedStreamBody::new(
        Full::new(Bytes::from(wire)),
        adapter,
        finalizer.with_usage_path("/v1/chat/completions"),
        Duration::from_secs(1),
    ));
    assert!(body.collect().await.is_err());
    let reports = uploader.0.lock().unwrap();
    assert_eq!(reports.len(), 1);
    assert_eq!(reports[0].delivery_status, "unknown");
    let mut expected = expected_ttl_usage("openai_chat_completions");
    expected["prompt_tokens_details"]["cache_write_tokens_details"]
        .as_object_mut()
        .unwrap()
        .remove("ttl_30m_tokens");
    assert_eq!(
        Value::Object(reports[0].token_detail.usage.clone()),
        expected
    );
}

#[tokio::test]
async fn schema_mismatch_only_settles_after_verified_native_eof() {
    use crate::gateway::{
        delivery::{ConvertedStreamBody, ConvertedStreamOwner},
        protocol_adapter::{AdapterKind, StreamAdapter, convert_request},
    };
    let schema = json!({"type":"object","properties":{"answer":{"type":"string"}},"required":["answer"],"additionalProperties":false});
    for kind in [
        AdapterKind::ResponsesToMessages,
        AdapterKind::ResponsesToChat,
        AdapterKind::MessagesToChat,
    ] {
        let request = if kind == AdapterKind::MessagesToChat {
            json!({"model":"m","messages":[{"role":"user","content":"Hi"}],"max_tokens":64,"stream":true,
                "output_config":{"format":{"type":"json_schema","schema":schema}}})
        } else {
            json!({"model":"m","input":"Hi","stream":true,"max_output_tokens":64,
                "text":{"format":{"type":"json_schema","strict":true,"name":"answer","schema":schema}}})
        };
        let upstream = kind.upstream_protocol();
        let context = convert_request(kind, &serde_json::to_vec(&request).unwrap())
            .unwrap()
            .response_context;
        for (tail, identity, expected) in [
            ("", "provider-id", "interrupted"),
            (": final comment\n\n", "provider-id", "interrupted"),
            ("data: {}\n\n", "provider-id", "unknown"),
            ("data: unfinished", "provider-id", "unknown"),
            ("", "", "unknown"),
        ] {
            let (_reporter, uploader, _, mut finalizer) =
                cancellation_drain_harness("schema-conversion", true);
            finalizer.upstream_request_id = identity.into();
            let wire = native_ttl_stream(upstream) + tail;
            let adapter = StreamAdapter::new(kind, context.clone()).unwrap();
            let body = ConvertedStreamOwner::new(ConvertedStreamBody::new(
                Full::new(Bytes::from(wire)),
                adapter,
                finalizer.with_usage_path(kind.upstream_path()),
                Duration::from_secs(1),
            ));
            assert!(body.collect().await.is_err());
            let reports = uploader.0.lock().unwrap();
            assert_eq!(reports.len(), 1);
            let report = &reports[0];
            assert_eq!(report.delivery_status, expected);
            if expected == "interrupted" {
                assert_eq!(report.status, "success");
                assert_eq!(
                    Value::Object(report.token_detail.usage.clone()),
                    expected_ttl_usage(upstream)
                );
            } else {
                assert_ne!(report.status, "success");
            }
        }
    }
}
