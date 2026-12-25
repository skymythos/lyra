//! Deterministic Go PublicExecutionReport encoding ensures retries with the same ID have identical bytes across restarts and languages.
use crate::engine::EngineError;
use serde::Serialize;
use serde_json::Value;

#[derive(Serialize)]
struct Report<'a> {
    api_key_id: u64,
    parent_request_id: &'a str,
    execution_id: &'a str,
    status: &'a str,
    attempt_count: u64,
    #[serde(skip_serializing_if = "Vec::is_empty")]
    attempts: Vec<Attempt<'a>>,
    usage: Usage,
    #[serde(skip_serializing_if = "str::is_empty")]
    client_ip: &'a str,
    is_stream: bool,
    request_path: &'a str,
    duration_ms: i64,
    model_id: &'a str,
    model_version: i64,
    preview: bool,
    #[serde(skip_serializing_if = "str::is_empty")]
    preset: &'a str,
    #[serde(skip_serializing_if = "str::is_empty")]
    effort: &'a str,
    #[serde(skip_serializing_if = "str::is_empty")]
    hard_cost_cap_usd: &'a str,
    metadata: Metadata<'a>,
    #[serde(skip_serializing_if = "str::is_empty")]
    markup_percent: &'a str,
    #[serde(skip_serializing_if = "str::is_empty")]
    minimum_fee_usd: &'a str,
}
#[derive(Serialize)]
struct Attempt<'a> {
    request_id: &'a str,
    role: &'a str,
    model: &'a str,
    status: &'a str,
    started_at: &'a str,
    ended_at: Option<&'a str>,
}
#[derive(Serialize)]
struct Usage {
    prompt_tokens: i64,
    completion_tokens: i64,
    total_tokens: i64,
}
#[derive(Serialize)]
struct Metadata<'a> {
    #[serde(skip_serializing_if = "zero")]
    policy_version: i64,
    #[serde(skip_serializing_if = "str::is_empty")]
    task_type: &'a str,
    #[serde(skip_serializing_if = "str::is_empty")]
    difficulty: &'a str,
    #[serde(skip_serializing_if = "str::is_empty")]
    selection_reason: &'a str,
    #[serde(skip_serializing_if = "is_false")]
    advisor_used: bool,
    #[serde(skip_serializing_if = "is_false")]
    fallback_used: bool,
    #[serde(skip_serializing_if = "str::is_empty")]
    quality_source: &'a str,
    #[serde(skip_serializing_if = "str::is_empty")]
    latency_source: &'a str,
    #[serde(skip_serializing_if = "str::is_empty")]
    selected_model: &'a str,
    mode: &'a str,
    #[serde(skip_serializing_if = "str::is_empty")]
    preset: &'a str,
    #[serde(skip_serializing_if = "str::is_empty")]
    route: &'a str,
    #[serde(skip_serializing_if = "str::is_empty")]
    stop_reason: &'a str,
}
fn zero(value: &i64) -> bool {
    *value == 0
}
fn is_false(value: &bool) -> bool {
    !value
}
fn text<'a>(value: &'a Value, field: &str) -> &'a str {
    value[field].as_str().unwrap_or_default()
}
fn number(value: &Value, field: &str) -> i64 {
    value[field].as_i64().unwrap_or_default()
}
fn flag(value: &Value, field: &str) -> bool {
    value[field].as_bool().unwrap_or_default()
}
pub(super) fn encode(value: &Value) -> Result<Vec<u8>, EngineError> {
    let usage = &value["usage"];
    let metadata = &value["metadata"];
    let report = Report {
        api_key_id: value["api_key_id"].as_u64().unwrap_or_default(),
        parent_request_id: text(value, "parent_request_id"),
        execution_id: text(value, "execution_id"),
        status: text(value, "status"),
        attempt_count: value["attempt_count"].as_u64().unwrap_or_default(),
        attempts: value["attempts"]
            .as_array()
            .into_iter()
            .flatten()
            .map(|attempt| Attempt {
                request_id: text(attempt, "request_id"),
                role: text(attempt, "role"),
                model: text(attempt, "model"),
                status: text(attempt, "status"),
                started_at: text(attempt, "started_at"),
                ended_at: attempt["ended_at"].as_str(),
            })
            .collect(),
        usage: Usage {
            prompt_tokens: number(usage, "prompt_tokens"),
            completion_tokens: number(usage, "completion_tokens"),
            total_tokens: number(usage, "total_tokens"),
        },
        client_ip: text(value, "client_ip"),
        is_stream: flag(value, "is_stream"),
        request_path: text(value, "request_path"),
        duration_ms: number(value, "duration_ms"),
        model_id: text(value, "model_id"),
        model_version: number(value, "model_version"),
        preview: flag(value, "preview"),
        preset: text(value, "preset"),
        effort: text(value, "effort"),
        hard_cost_cap_usd: text(value, "hard_cost_cap_usd"),
        metadata: Metadata {
            policy_version: number(metadata, "policy_version"),
            task_type: text(metadata, "task_type"),
            difficulty: text(metadata, "difficulty"),
            selection_reason: text(metadata, "selection_reason"),
            advisor_used: flag(metadata, "advisor_used"),
            fallback_used: flag(metadata, "fallback_used"),
            quality_source: text(metadata, "quality_source"),
            latency_source: text(metadata, "latency_source"),
            selected_model: text(metadata, "selected_model"),
            mode: text(metadata, "mode"),
            preset: text(metadata, "preset"),
            route: text(metadata, "route"),
            stop_reason: text(metadata, "stop_reason"),
        },
        markup_percent: text(value, "markup_percent"),
        minimum_fee_usd: text(value, "minimum_fee_usd"),
    };
    let encoded = serde_json::to_string(&report)
        .map_err(|_| EngineError::Internal("encode execution report".into()))?;
    Ok(encoded
        .replace('&', "\\u0026")
        .replace('<', "\\u003c")
        .replace('>', "\\u003e")
        .replace('\u{2028}', "\\u2028")
        .replace('\u{2029}', "\\u2029")
        .into_bytes())
}
#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn matches_frozen_go_zero_report_bytes() {
        let value = serde_json::json!({"execution_id":"exec","status":"completed"});
        assert_eq!(
            String::from_utf8(encode(&value).unwrap()).unwrap(),
            r#"{"api_key_id":0,"parent_request_id":"","execution_id":"exec","status":"completed","attempt_count":0,"usage":{"prompt_tokens":0,"completion_tokens":0,"total_tokens":0},"is_stream":false,"request_path":"","duration_ms":0,"model_id":"","model_version":0,"preview":false,"metadata":{"mode":""}}"#
        );
        let mut empty = value.clone();
        empty["attempts"] = serde_json::json!([]);
        assert_eq!(encode(&empty).unwrap(), encode(&value).unwrap());
    }

    #[test]
    fn attempt_wire_keeps_only_allowlisted_fields_and_null_end_time() {
        let value = serde_json::json!({
            "execution_id":"exec",
            "status":"failed",
            "attempt_count":1,
            "attempts":[{
                "request_id":"call",
                "role":"router",
                "model":"model",
                "status":"running",
                "started_at":"2026-01-01T00:00:00.123456789Z",
                "ended_at":null,
                "input":"private input",
                "output":"private output",
                "price":"private price",
                "usage":{"detail":"private detail"}
            }]
        });
        let body: Value = serde_json::from_slice(&encode(&value).unwrap()).unwrap();
        assert_eq!(
            body["attempts"],
            serde_json::json!([{
                "request_id":"call",
                "role":"router",
                "model":"model",
                "status":"running",
                "started_at":"2026-01-01T00:00:00.123456789Z",
                "ended_at":null
            }])
        );
    }
}
