use super::*;
use crate::identity::valid_snapshot;
use serde_json::{Value, json};

fn snapshot() -> ApiKeySnapshot {
    let mut snapshot = valid_snapshot(1, "user-1", 1, 0);
    snapshot.config.authorized_models_present = true;
    snapshot.config.authorized_models = vec!["model-a".into()];
    snapshot
        .config
        .model_protocols
        .insert("model-a".into(), vec!["openai_responses".into()]);
    snapshot.config.model_metadata =
        serde_json::from_str(include_str!("../../../../testdata/models_metadata.json"))
            .expect("shared Go projection fixture");
    snapshot
}

async fn payload(snapshot: &ApiKeySnapshot) -> (String, Value) {
    payload_with_decisions(snapshot, false).await
}

async fn payload_with_decisions(snapshot: &ApiKeySnapshot, enabled: bool) -> (String, Value) {
    let response = models_response(&Method::GET, snapshot, "models-test", enabled);
    assert_eq!(response.status(), StatusCode::OK);
    assert_eq!(response.headers()[CONTENT_TYPE], "application/json");
    assert_eq!(response.headers()["x-request-id"], "models-test");
    let raw = String::from_utf8(
        response
            .into_body()
            .collect()
            .await
            .expect("body")
            .to_bytes()
            .to_vec(),
    )
    .expect("UTF-8");
    let value = serde_json::from_str(&raw).expect("JSON body");
    (raw, value)
}

#[tokio::test]
async fn preserves_catalog_fields_and_exact_prices_from_go_projection() {
    let mut snapshot = snapshot();
    snapshot.config.max_output_tokens = 64;
    snapshot
        .config
        .model_web_search_adapters
        .insert("model-a".into(), "managed".into());
    let (raw, body) = payload(&snapshot).await;
    assert_eq!(body["object"], "list");
    assert_eq!(body["catalog_version"], "ai-gateway.v1");
    let model = &body["data"][0];
    assert_eq!(model["id"], "model-a");
    assert_eq!(model["created"], 1780000000_u64);
    assert_eq!(model["owned_by"], "OpenAI");
    assert_eq!(model["context_window"], 1050000);
    assert_eq!(model["max_input_tokens"], 1000000);
    assert_eq!(model["max_output_tokens"], 128000);
    assert_eq!(model["modality_input"], json!(["text", "image"]));
    assert_eq!(model["modality_output"], json!(["text"]));
    assert_eq!(model["billing_unit"], "1M");
    assert_eq!(model["time_zone"], "Asia/Shanghai");
    assert_eq!(model["utc_offset"], "+08:00");
    assert_eq!(model["time_range_prices"][0]["weekdays"], json!([1, 2]));
    assert_eq!(model["price_items"][0]["id"], "input");
    for capability in [
        "streaming",
        "function_calling",
        "structured_outputs",
        "reasoning",
        "responses",
        "vision",
    ] {
        assert_eq!(model["capabilities"][capability], true, "{capability}");
    }
    for capability in [
        "chat_completions",
        "embeddings",
        "anthropic_messages",
        "gemini_generate_content",
    ] {
        assert_eq!(model["capabilities"][capability], false, "{capability}");
    }
    assert_eq!(
        model["tools"],
        json!([{"type":"web_search", "execution":"gateway", "api_protocols":["openai_responses"]}])
    );
    assert!(raw.contains("123456789012345678.123456"));
    assert!(raw.contains("0.000001"));
    assert!(raw.contains("0.100000"));
    assert!(model["pricing_headline"]["cached_input_usd_per_1m"].is_null());
}

#[tokio::test]
async fn metadata_never_expands_authorization_or_routing_scope() {
    let mut snapshot = snapshot();
    let metadata = snapshot.config.model_metadata["model-a"].clone();
    for id in [
        "unauthorized",
        "fallback-only",
        "unsupported",
        "metadata-only",
    ] {
        snapshot
            .config
            .model_metadata
            .insert(id.into(), metadata.clone());
    }
    for id in ["unauthorized", "fallback-only"] {
        snapshot
            .config
            .model_protocols
            .insert(id.into(), vec!["openai_responses".into()]);
    }
    snapshot
        .config
        .model_protocols
        .insert("unsupported".into(), vec!["unknown_protocol".into()]);
    snapshot
        .config
        .authorized_models
        .extend(["fallback-only".into(), "unsupported".into()]);
    snapshot.config.allowed_models = vec!["MODEL-A".into()];
    let (_, body) = payload(&snapshot).await;
    assert_eq!(body["data"].as_array().expect("list").len(), 1);
    assert_eq!(body["data"][0]["id"], "model-a");
    snapshot.config.authorized_models_present = false;
    assert_eq!(payload(&snapshot).await.1["data"], json!([]));
    snapshot.config.authorized_models_present = true;
    snapshot.config.authorized_models.clear();
    assert_eq!(payload(&snapshot).await.1["data"], json!([]));
}

#[tokio::test]
async fn decision_catalog_requires_runtime_opt_in_supply_and_explicit_model_projection() {
    let mut snapshot = snapshot();
    snapshot.config.supply_enabled = true;
    snapshot
        .config
        .authorized_models
        .push("decision-only".into());
    snapshot.config.model_protocols.insert(
        "model-a".into(),
        vec!["openai_responses".into(), "openai_decisions".into()],
    );
    snapshot
        .config
        .model_protocols
        .insert("decision-only".into(), vec!["typesafe_systemone".into()]);
    snapshot
        .config
        .model_protocols
        .insert("unapproved".into(), vec!["openai_decisions".into()]);
    snapshot
        .config
        .model_metadata
        .get_mut("model-a")
        .unwrap()
        .capabilities
        .push("decisions".into());

    let (_, closed) = payload(&snapshot).await;
    assert_eq!(closed["data"].as_array().unwrap().len(), 1);
    assert_eq!(closed["data"][0]["id"], "model-a");
    assert_eq!(closed["data"][0]["capabilities"]["responses"], true);
    assert!(closed["data"][0]["capabilities"].get("decisions").is_none());

    let (_, open) = payload_with_decisions(&snapshot, true).await;
    assert_eq!(open["data"].as_array().unwrap().len(), 2);
    assert_eq!(open["data"][0]["id"], "decision-only");
    assert_eq!(open["data"][0]["capabilities"]["systemone"], true);
    assert_eq!(open["data"][0]["capabilities"]["decisions"], false);
    assert_eq!(open["data"][1]["id"], "model-a");
    assert_eq!(open["data"][1]["capabilities"]["decisions"], true);
    assert_eq!(open["data"][1]["capabilities"]["responses"], true);

    snapshot.config.supply_enabled = false;
    assert_eq!(payload_with_decisions(&snapshot, true).await.1, closed);
    snapshot.config.supply_enabled = true;
    snapshot.config.authorized_models_present = false;
    assert_eq!(
        payload_with_decisions(&snapshot, true).await.1["data"],
        json!([])
    );
}

#[tokio::test]
async fn legacy_snapshots_have_unknown_owner_and_no_invented_catalog_facts() {
    let mut snapshot = snapshot();
    snapshot.config.model_metadata.clear();
    let (_, body) = payload(&snapshot).await;
    let model = &body["data"][0];
    assert_eq!(model["owned_by"], "unknown");
    assert_eq!(model["created"], 0);
    assert_eq!(model["tools"], json!([]));
    assert_eq!(model["capabilities"]["responses"], true);
    assert!(model.get("context_window").is_none());
    assert!(model.get("pricing_headline").is_none());
    assert!(model["capabilities"].get("vision").is_none());
    snapshot
        .config
        .model_metadata
        .insert("model-a".into(), ModelMetadata::default());
    let (_, body) = payload(&snapshot).await;
    let model = &body["data"][0];
    assert_eq!(model["owned_by"], "unknown");
    assert_eq!(model["modality_input"], json!([]));
    assert!(model.get("max_output_tokens").is_none());
}

#[tokio::test]
async fn web_search_requires_binding_and_supported_protocols() {
    let mut snapshot = snapshot();
    assert_eq!(payload(&snapshot).await.1["data"][0]["tools"], json!([]));
    snapshot
        .config
        .model_web_search_adapters
        .insert("model-a".into(), "managed".into());
    snapshot.config.model_protocols.insert(
        "model-a".into(),
        vec!["gemini_generate_content".into(), "openai_embeddings".into()],
    );
    assert_eq!(payload(&snapshot).await.1["data"][0]["tools"], json!([]));
    snapshot.config.model_protocols.insert(
        "model-a".into(),
        vec![
            "openai_chat_completions".into(),
            "openai_responses".into(),
            "anthropic_messages".into(),
        ],
    );
    assert_eq!(
        payload(&snapshot).await.1["data"][0]["tools"][0]["api_protocols"],
        json!([
            "openai_chat_completions",
            "openai_responses",
            "anthropic_messages"
        ])
    );
}

#[test]
fn methods_and_inactive_key_rejections_are_unchanged() {
    let mut snapshot = snapshot();
    for method in [Method::POST, Method::HEAD, Method::DELETE] {
        let response = models_response(&method, &snapshot, "models-test", false);
        assert_eq!(response.status(), StatusCode::METHOD_NOT_ALLOWED);
        assert_eq!(response.headers()["allow"], "GET");
        assert_eq!(response.headers()["x-request-id"], "models-test");
    }
    for status in [ApiKeyStatus::Disabled, ApiKeyStatus::Rotating] {
        snapshot.config.status = status;
        assert_eq!(
            models_response(&Method::GET, &snapshot, "models-test", false).status(),
            StatusCode::FORBIDDEN
        );
    }
}

#[tokio::test]
async fn model_ids_keep_case_insensitive_sorting_and_deduplication() {
    let mut snapshot = snapshot();
    for id in ["zeta", "Beta", "beta", "Alpha"] {
        snapshot.config.authorized_models.push(id.into());
        snapshot
            .config
            .model_protocols
            .insert(id.into(), vec!["openai_responses".into()]);
    }
    let (_, body) = payload(&snapshot).await;
    let ids: Vec<_> = body["data"]
        .as_array()
        .expect("list")
        .iter()
        .map(|m| m["id"].as_str().expect("id"))
        .collect();
    assert_eq!(ids, ["Alpha", "Beta", "model-a", "zeta"]);
}
