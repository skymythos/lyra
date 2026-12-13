use super::*;
use crate::engine::{
    Event, Execution, Invocation, InvocationOutcome, Journal, ModelInvoker, ModelResponse, Usage,
};
use async_trait::async_trait;
use base64::{Engine as _, engine::general_purpose::URL_SAFE_NO_PAD};
use std::sync::atomic::{AtomicUsize, Ordering};
#[test]
fn private_versions_reject_unnegotiated_native_and_old_schema() {
    let mut headers = axum::http::HeaderMap::new();
    headers.insert("x-lyra-delegation", HeaderValue::from_static("cap"));
    let base = json!({"version":1,"parent_request_id":"r","input":"hi","plan":{"panel_models":["m","n"],"analyst_model":"a","synthesizer_model":"s","quorum":1,"budget":{"max_attempts":4,"max_parallel_panels":1}}});
    assert!(private::prepare(base.clone(), &headers).is_ok());
    let mut invalid = base.clone();
    invalid["version"] = json!(6);
    assert!(private::prepare(invalid, &headers).is_err());
    let mut invalid = base.clone();
    invalid["unknown"] = json!(true);
    assert!(private::prepare(invalid, &headers).is_err());
    let mut invalid = base;
    invalid["native_request"] = json!({});
    assert!(private::prepare(invalid, &headers).is_err());
}
#[test]
fn policy_duplicate_fields_fail_before_value_normalization() {
    assert!(
        strict_json::parse(br#"{"plan":{"auto":{"routing_policy":{"version":1,"version":2}}}}"#)
            .is_err()
    );
    assert_eq!(
        strict_json::parse(br#"{"input":"first","input":"last"}"#).unwrap()["input"],
        "last"
    );
}
#[test]
fn context_rejects_unknown_fields_and_unauthorized_catalog() {
    let mut context = json!({"version":1,"provider_id":"p","request_id":"r","api_key_id":1,"workspace_id":"w","delegation":"cap","affinity_key":URL_SAFE_NO_PAD.encode([0_u8;32]),"authorized_models":["m"],"model_protocols":{"m":["openai_responses"]},"configuration":{"lyra_enabled":true}});
    assert!(prepare::decode_context(&URL_SAFE_NO_PAD.encode(context.to_string())).is_ok());
    context["model_protocols"]["other"] = json!(["openai_responses"]);
    assert!(prepare::decode_context(&URL_SAFE_NO_PAD.encode(context.to_string())).is_err());
}
#[test]
fn context_accepts_atomic_protocols_but_still_rejects_media_tasks() {
    for protocol in [
        "openai_chat_completions",
        "openai_responses",
        "anthropic_messages",
        "gemini_generate_content",
        "openai_embeddings",
    ] {
        let mut context = json!({"version":1,"provider_id":"p","request_id":"r","api_key_id":1,"workspace_id":"w","delegation":"cap","affinity_key":URL_SAFE_NO_PAD.encode([0_u8;32]),"authorized_models":["m"],"model_protocols":{"m":[protocol]},"configuration":{"lyra_enabled":true}});
        assert!(prepare::decode_context(&URL_SAFE_NO_PAD.encode(context.to_string())).is_ok());
        context["model_protocols"]["m"] = json!([protocol, "media_tasks"]);
        assert_eq!(
            prepare::decode_context(&URL_SAFE_NO_PAD.encode(context.to_string())),
            Err("protocols")
        );
    }
}
#[test]
fn native_tool_history_stays_in_router_projection() {
    let root = json!({"input":[{"type":"reasoning"},{"type":"function_call","name":"lookup","arguments":"{}"},{"type":"function_call_output","output":[{"type":"input_text","text":"ok"}]}]});
    let (input, preset) = input::normalize(&root, "openai_responses").unwrap();
    assert_eq!(preset, "auto");
    assert!(input.contains("assistant tool lookup: {}"));
    assert!(input.ends_with("tool: ok"));
}
struct Invoker;
#[async_trait]
impl ModelInvoker for Invoker {
    async fn invoke(&self, _ctx: RunContext, _invocation: Invocation) -> InvocationOutcome {
        InvocationOutcome {
            response: ModelResponse {
                output: "answer".into(),
                usage: Usage {
                    provider: "p".into(),
                    native: json!({"input_tokens":2,"output_tokens":3}),
                },
                ..ModelResponse::default()
            },
            error: None,
        }
    }
}
struct Audit;
#[async_trait]
impl Journal for Audit {
    async fn record(
        &self,
        _ctx: RunContext,
        _execution: Execution,
        _event: Event,
    ) -> Result<(), EngineError> {
        Ok(())
    }
}
fn engine(invoker: impl ModelInvoker + 'static) -> Engine {
    let next = Arc::new(AtomicUsize::new(0));
    Engine::new(
        Arc::new(invoker),
        Arc::new(Audit),
        Arc::new(move || Ok(format!("id-{}", next.fetch_add(1, Ordering::Relaxed)))),
        Arc::new(chrono::Utc::now),
    )
}
fn options() -> Options {
    Options {
        runner: Some(Arc::new(engine(Invoker))),
        service_token: "secret".into(),
        ..Options::default()
    }
}
#[tokio::test]
async fn private_json_http_and_drain_preserve_admission() {
    let options = options();
    let drain = options.drain.clone();
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let address = listener.local_addr().unwrap();
    let task = tokio::spawn(async move {
        axum::serve(listener, router(options)).await.unwrap();
    });
    let client = reqwest::Client::new();
    let url = format!("http://{address}/internal/v1/executions:run");
    let body = json!({"version":1,"parent_request_id":"r","input":"hi","plan":{"panel_models":["m","n"],"analyst_model":"a","synthesizer_model":"s","quorum":1,"budget":{"max_attempts":4,"max_parallel_panels":1}}});
    let response = client
        .post(&url)
        .bearer_auth("secret")
        .header("X-Lyra-Delegation", "cap")
        .json(&body)
        .send()
        .await
        .unwrap();
    assert_eq!(response.status(), StatusCode::OK);
    let value: Value = response.json().await.unwrap();
    assert_eq!(value["output"], "answer");
    assert_eq!(value["execution"]["attempts"].as_array().unwrap().len(), 4);
    drain.detach();
    let response = client
        .post(&url)
        .bearer_auth("secret")
        .json(&body)
        .send()
        .await
        .unwrap();
    assert_eq!(response.status(), StatusCode::SERVICE_UNAVAILABLE);
    assert_eq!(drain.status(None)["phase"], "quiescent");
    task.abort();
}
#[tokio::test]
async fn private_sse_contains_journal_progress_then_terminal() {
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let address = listener.local_addr().unwrap();
    let task = tokio::spawn(async move {
        axum::serve(listener, router(options())).await.unwrap();
    });
    let response=reqwest::Client::new().post(format!("http://{address}/internal/v1/executions:run")).bearer_auth("secret").header("X-Lyra-Delegation","cap").header("Accept","text/event-stream").json(&json!({"version":1,"parent_request_id":"r","input":"hi","plan":{"panel_models":["m","n"],"analyst_model":"a","synthesizer_model":"s","quorum":1,"budget":{"max_attempts":4,"max_parallel_panels":1}}})).send().await.unwrap();
    let text = response.text().await.unwrap();
    assert!(text.starts_with("event: progress\n"));
    assert!(text.contains("event: result\n"));
    assert!(text.ends_with("\n\n"));
    task.abort();
}

#[tokio::test]
async fn malformed_affinity_is_ignored_for_json_and_sse_execution() {
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let address = listener.local_addr().unwrap();
    let task = tokio::spawn(async move {
        axum::serve(listener, router(options())).await.unwrap();
    });
    let client = reqwest::Client::new();
    let body = json!({"version":8,"parent_request_id":"r","input":"hi","public_protocol":"openai_chat_completions","search_requested":false,"attempt_protocols":{"s":"openai_chat_completions"},"plan":{"mode":"composition_v1","candidate_models":[],"synthesizer_model":"s","quorum":0,"budget":{"max_attempts":1,"max_parallel_panels":0}}});
    let base = json!({"version":1,"mode":"composition_v1","protocol":"openai_chat_completions","bindings":{"synthesizer":"s"}});
    for (field, invalid) in [
        ("version", json!("bad")),
        ("version", json!(2_147_483_648_i64)),
        ("mode", json!(42)),
        ("protocol", json!(false)),
    ] {
        let mut affinity = base.clone();
        affinity[field] = invalid;
        assert!(wire::parse_affinity(&affinity).is_null());
        for streaming in [false, true] {
            let mut body = body.clone();
            body["affinity"] = affinity.clone();
            let mut request = client
                .post(format!("http://{address}/internal/v1/executions:run"))
                .bearer_auth("secret")
                .header("X-Lyra-Delegation", "cap")
                .json(&body);
            if streaming {
                request = request.header("Accept", "text/event-stream");
            }
            let response = request.send().await.unwrap();
            assert_eq!(
                response.status(),
                StatusCode::OK,
                "field {field}, streaming {streaming}"
            );
            if streaming {
                let text = response.text().await.unwrap();
                assert!(text.starts_with("event: progress\n"));
                assert!(text.contains("event: result\n"));
                assert!(!text.contains("event: error\n"));
            } else {
                let value: Value = response.json().await.unwrap();
                assert_eq!(value["output"], "answer");
                assert_eq!(value["execution"]["attempts"].as_array().unwrap().len(), 1);
            }
        }
    }
    task.abort();
}

fn responses_request(body: Value, session: bool) -> Request {
    let context = json!({
        "version":1,"provider_id":"p","request_id":"r","api_key_id":1,"workspace_id":"w",
        "delegation":"cap","affinity_key":URL_SAFE_NO_PAD.encode([0_u8;32]),
        "authorized_models":["synth"],"model_protocols":{"synth":["openai_responses"]},
        "configuration":{"lyra_enabled":true,"lyra_models_raw":{
            "lyra/team":{"version":1,"source":"custom","protocol_compositions":{
                "openai_responses":{"candidate_models":[],"synthesizer_model":"synth"}
            }}
        }}
    });
    let mut request = Request::builder()
        .uri("/v1/responses")
        .header("Authorization", "Bearer secret")
        .header(
            "X-Gateway-Provider-Context",
            URL_SAFE_NO_PAD.encode(context.to_string()),
        );
    if session {
        request = request.header("Session-ID", "session");
    }
    request.body(Body::from(body.to_string())).unwrap()
}

#[tokio::test]
async fn composition_responses_invalid_tool_rejection_matches_json_and_sse() {
    let options = Arc::new(options());
    for tool in [
        json!({"type":"web_search"}),
        json!({"type":"namespace","tools":[{"type":"function","name":"lookup","parameters":{}}]}),
        json!({"type":"function","name":"lookup","parameters":null}),
    ] {
        for streaming in [false, true] {
            let response = execute(
                State(options.clone()),
                responses_request(
                    json!({
                        "model":"lyra/team","input":"hi","stream":streaming,
                        "tools":[tool]
                    }),
                    false,
                ),
            )
            .await;
            assert_eq!(response.status(), StatusCode::BAD_REQUEST);
            assert_eq!(response.headers()["content-type"], "application/json");
            let bytes = to_bytes(response.into_body(), 4096).await.unwrap();
            let body: Value = serde_json::from_slice(&bytes).unwrap();
            assert_eq!(body["error"]["code"], "lyra_input_unsupported");
        }
    }
}

#[test]
fn composition_tool_candidates_use_projected_supply_and_key_limits() {
    let context = json!({
        "provider_id":"p","request_id":"r","delegation":"cap",
        "authorized_models":["smaller","larger","legacy","synth"],
        "max_output_tokens":512,
        "model_metadata":{
            "smaller":{"max_output_tokens":128},"larger":{"max_output_tokens":8192},
            "legacy":{"max_output_tokens":0},"synth":{"max_output_tokens":16384}
        },
        "model_protocols":{
            "smaller":["openai_responses"],"larger":["openai_responses"],
            "legacy":["openai_responses"],"synth":["openai_responses"]
        },
        "configuration":{"lyra_enabled":true,"lyra_models_raw":
            r#"{"lyra/team":{"version":1,"source":"custom","candidate_models":["smaller","larger","legacy"],"synthesizer_model":"synth"}}"#
        }
    });
    let root = json!({"model":"lyra/team","input":"hi","max_output_tokens":64,
        "tools":[{"type":"function","name":"lookup","parameters":{}}]});
    let headers = axum::http::HeaderMap::new();
    let run = prepare::prepare("/v1/responses", &headers, &context, root)
        .unwrap()
        .run;
    assert_eq!(run.tool_candidate_output_limits.len(), 2);
    assert_eq!(run.tool_candidate_output_limits["smaller"], 128);
    assert_eq!(run.tool_candidate_output_limits["larger"], 512);
    assert_eq!(run.max_output_tokens, 64);
    assert!(
        serde_json::to_value(run)
            .unwrap()
            .get("tool_candidate_output_limits")
            .is_none()
    );
}

#[test]
fn legacy_cross_protocol_composition_does_not_discard_client_tools() {
    let context = json!({
        "provider_id":"p","request_id":"r","delegation":"cap",
        "authorized_models":["synth"],"model_protocols":{"synth":["anthropic_messages"]},
        "configuration":{"lyra_enabled":true,"lyra_models_raw":
            r#"{"lyra/team":{"version":1,"source":"custom","candidate_models":[],"synthesizer_model":"synth"}}"#
        }
    });
    let headers = axum::http::HeaderMap::new();
    let mut request = json!({"model":"lyra/team","input":"hi"});
    assert_eq!(
        prepare::prepare("/v1/responses", &headers, &context, request.clone())
            .unwrap()
            .run
            .execution_version,
        8,
    );
    request["tools"] = json!([{"type":"function","name":"lookup","parameters":{}}]);
    assert_eq!(
        prepare::prepare("/v1/responses", &headers, &context, request).err(),
        Some("invalid_request"),
    );
}

#[derive(Default)]
struct BlockingSessionClaim {
    started: tokio::sync::Notify,
    release: tokio::sync::Notify,
    cancelled: tokio::sync::Notify,
}

#[async_trait]
impl crate::engine::ClientSessionStore for BlockingSessionClaim {
    async fn claim_client(
        &self,
        ctx: RunContext,
        _: crate::engine::ClientSessionRef,
        _: String,
        _: std::time::Duration,
    ) -> Result<crate::engine::ClientSessionRecord, EngineError> {
        self.started.notify_one();
        tokio::select! {
            _ = self.release.notified() => Err(EngineError::SessionConflict),
            _ = ctx.cancel.cancelled() => {
                self.cancelled.notify_one();
                Err(EngineError::Cancelled)
            }
        }
    }

    async fn finish_client(
        &self,
        _: RunContext,
        _: crate::engine::ClientSessionRef,
        _: String,
        _: crate::engine::ClientSessionRecord,
    ) -> Result<(), EngineError> {
        panic!("a rejected or cancelled claim must not be finished");
    }
}

#[tokio::test(start_paused = true)]
async fn public_sse_waiter_does_not_heartbeat_before_session_admission() {
    let claim = Arc::new(BlockingSessionClaim::default());
    let options = Arc::new(Options {
        runner: Some(Arc::new(
            engine(Invoker).with_client_session_store(claim.clone()),
        )),
        ..options()
    });
    let request = responses_request(
        json!({"model":"lyra/team","input":"hi","stream":true}),
        true,
    );
    let waiter = tokio::spawn(execute(State(options), request));
    claim.started.notified().await;
    // Keep the fixture claim pending past the heartbeat interval to expose an early HTTP 200.
    tokio::time::advance(std::time::Duration::from_secs(16)).await;
    tokio::task::yield_now().await;
    assert!(!waiter.is_finished());
    claim.release.notify_one();
    let response = waiter.await.unwrap();
    assert_eq!(response.status(), StatusCode::CONFLICT);
    let response = to_bytes(response.into_body(), 4096).await.unwrap();
    let response: Value = serde_json::from_slice(&response).unwrap();
    assert_eq!(response["error"]["code"], "session_conflict");
}

#[tokio::test]
async fn dropping_the_public_sse_waiter_cancels_pending_admission() {
    let claim = Arc::new(BlockingSessionClaim::default());
    let options = Arc::new(Options {
        runner: Some(Arc::new(
            engine(Invoker).with_client_session_store(claim.clone()),
        )),
        ..options()
    });
    let request = responses_request(
        json!({"model":"lyra/team","input":"hi","stream":true}),
        true,
    );
    let waiter = tokio::spawn(execute(State(options), request));
    claim.started.notified().await;
    waiter.abort();
    assert!(waiter.await.unwrap_err().is_cancelled());
    tokio::time::timeout(
        std::time::Duration::from_secs(1),
        claim.cancelled.notified(),
    )
    .await
    .unwrap();
}

#[derive(Default)]
struct BlockingFailure {
    started: tokio::sync::Notify,
    release: tokio::sync::Notify,
}
#[async_trait]
impl ModelInvoker for Arc<BlockingFailure> {
    async fn invoke(&self, _: RunContext, _: Invocation) -> InvocationOutcome {
        self.started.notify_one();
        self.release.notified().await;
        InvocationOutcome {
            error: Some(EngineError::Invocation("fixture failure".into())),
            ..Default::default()
        }
    }
}

#[tokio::test(start_paused = true)]
async fn admitted_sse_sends_heartbeats_and_one_error_on_execution_failure() {
    let failure = Arc::new(BlockingFailure::default());
    let options = Arc::new(Options {
        runner: Some(Arc::new(engine(failure.clone()))),
        ..options()
    });
    let request = responses_request(
        json!({"model":"lyra/team","input":"hi","stream":true}),
        false,
    );
    let response = execute(State(options), request).await;
    assert_eq!(response.status(), StatusCode::OK);
    assert_eq!(response.headers()["content-type"], "text/event-stream");
    let mut stream = response.into_body().into_data_stream();
    failure.started.notified().await;
    use futures_util::StreamExt;
    let heartbeat = stream.next().await.unwrap().unwrap();
    assert_eq!(heartbeat, ": keep-alive\n\n");
    failure.release.notify_one();
    let mut events = String::new();
    while let Some(chunk) = stream.next().await {
        events.push_str(std::str::from_utf8(&chunk.unwrap()).unwrap());
    }
    assert_eq!(events.matches("event: error\n").count(), 1);
    assert!(events.contains("lyra_execution_failed"));
    assert!(!events.contains("response.completed"));
}

struct PanicAfterAdmission;

#[async_trait]
impl Journal for PanicAfterAdmission {
    async fn record(&self, _: RunContext, _: Execution, event: Event) -> Result<(), EngineError> {
        if event.event_type != "execution.received" {
            panic!("fixture panic after admission");
        }
        Ok(())
    }
}

#[tokio::test]
async fn admitted_stream_panic_yields_one_error_and_never_success() {
    let runner = Engine::new(
        Arc::new(Invoker),
        Arc::new(PanicAfterAdmission),
        Arc::new(crate::idgen::new),
        Arc::new(chrono::Utc::now),
    );
    let options = Arc::new(Options {
        runner: Some(Arc::new(runner)),
        ..options()
    });
    let response = execute(
        State(options),
        responses_request(
            json!({"model":"lyra/team","input":"hi","stream":true}),
            false,
        ),
    )
    .await;
    assert_eq!(response.status(), StatusCode::OK);
    let body = tokio::time::timeout(
        std::time::Duration::from_secs(2),
        to_bytes(response.into_body(), 8192),
    )
    .await
    .unwrap()
    .unwrap();
    let text = std::str::from_utf8(&body).unwrap();
    assert_eq!(text.matches("event: error\n").count(), 1);
    assert!(!text.contains("response.completed"));
    assert!(!text.contains("[DONE]"));
}
