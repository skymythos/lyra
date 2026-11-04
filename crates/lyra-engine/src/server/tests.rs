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
    let root = json!({"input":[{"type":"reasoning"},{"type":"function_call","name":"lookup","arguments":"{}"},{"type":"function_call_output","output":"ok"}]});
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
fn options() -> Options {
    let next = Arc::new(AtomicUsize::new(0));
    let engine = Engine::new(
        Arc::new(Invoker),
        Arc::new(Audit),
        Arc::new(move || Ok(format!("id-{}", next.fetch_add(1, Ordering::Relaxed)))),
        Arc::new(chrono::Utc::now),
    );
    Options {
        runner: Some(Arc::new(engine)),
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
