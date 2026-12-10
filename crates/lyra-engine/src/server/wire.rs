//! Strict JSON validation and compatibility projection at the HTTP boundary, without model calls.
use axum::{
    Json,
    http::{HeaderMap, StatusCode},
    response::{IntoResponse, Response},
};
use serde_json::{Value, json};

/// Go limits private requests to 1 MiB and public requests to 8 MiB.
pub(super) const PRIVATE_BODY_BYTES: usize = 1 << 20;
pub(super) const PUBLIC_BODY_BYTES: usize = 8 << 20;
pub(super) const CONTEXT_BYTES: usize = 256 << 10;
/// Go limits each header value to 4096 bytes.
const MAX_HEADER_BYTES: usize = 4096;

pub(super) fn text<'a>(value: &'a Value, key: &str) -> &'a str {
    value.get(key).and_then(Value::as_str).unwrap_or_default()
}
pub(super) fn number(value: &Value, key: &str) -> i64 {
    value.get(key).and_then(Value::as_i64).unwrap_or_default()
}
pub(super) fn flag(value: &Value, key: &str) -> bool {
    value.get(key).and_then(Value::as_bool).unwrap_or_default()
}
pub(super) fn array(value: &Value, key: &str) -> Vec<Value> {
    value
        .get(key)
        .and_then(Value::as_array)
        .cloned()
        .unwrap_or_default()
}
pub(super) fn header<'a>(headers: &'a HeaderMap, key: &str) -> &'a str {
    headers
        .get(key)
        .and_then(|v| v.to_str().ok())
        .unwrap_or_default()
}
pub(super) fn keys(value: &Value, allowed: &[&str]) -> bool {
    value
        .as_object()
        .is_some_and(|o| o.keys().all(|k| allowed.contains(&k.as_str())))
}
pub(super) fn protocol(path: &str) -> &'static str {
    match path {
        "/v1/chat/completions" => "openai_chat_completions",
        "/v1/responses" => "openai_responses",
        "/v1/messages" => "anthropic_messages",
        _ => "",
    }
}
pub(super) fn valid_protocol(value: &str) -> bool {
    matches!(
        value,
        "openai_chat_completions" | "openai_responses" | "anthropic_messages"
    )
}
pub(super) fn accepts_stream(value: &str) -> bool {
    value.split(',').any(|v| {
        v.split(';')
            .next()
            .is_some_and(|v| v.trim().eq_ignore_ascii_case("text/event-stream"))
    })
}
/// Aggregate differences by byte to avoid early exit at the first differing character.
pub(super) fn valid_bearer(headers: &HeaderMap, token: &str) -> bool {
    let supplied = header(headers, "authorization")
        .strip_prefix("Bearer ")
        .unwrap_or_default();
    !token.is_empty()
        && supplied.len() == token.len()
        && supplied
            .bytes()
            .zip(token.bytes())
            .fold(0, |v, (a, b)| v | (a ^ b))
            == 0
}
pub(super) fn valid_native_headers(protocol: &str, values: &Value) -> bool {
    let Some(values) = values.as_object() else {
        return values.is_null();
    };
    if values.is_empty() {
        return true;
    }
    protocol == "anthropic_messages"
        && values.len() <= 2
        && values.iter().all(|(key, value)| {
            matches!(key.as_str(), "anthropic-version" | "anthropic-beta")
                && value.as_str().is_some_and(|v| {
                    !v.is_empty()
                        && v.len() <= MAX_HEADER_BYTES
                        && v.trim() == v
                        && !v.contains(['\r', '\n'])
                })
        })
}
pub(super) fn parse_affinity(value: &Value) -> Value {
    if !keys(value, &["version", "mode", "protocol", "bindings"])
        || value.as_object().map_or(0, |v| v.len()) != 4
    {
        return Value::Null;
    }
    let Some(bindings) = value["bindings"].as_object() else {
        return Value::Null;
    };
    if bindings.is_empty()
        || bindings.len() > 16
        || bindings.iter().any(|(k, v)| {
            k.is_empty() || k.len() > 64 || v.as_str().is_none_or(|s| s.is_empty() || s.len() > 256)
        })
    {
        return Value::Null;
    }
    if serde_json::from_value::<crate::engine::Affinity>(value.clone()).is_err() {
        return Value::Null;
    }
    value.clone()
}
pub(super) fn private_error(status: StatusCode, code: &str) -> Response {
    (status, Json(json!({"error":{"code":code}}))).into_response()
}
pub(super) fn error_message(code: &str) -> &str {
    match code {
        "invalid_lyra_members" => "X-Lyra-Members must be one value 1 on a streaming request",
        "lyra_members_unsupported" => "This execution does not support live Lyra members",
        "lyra_cost_cap_unsupported" => "Lyra does not support hard_cost_cap_usd",
        "model_output_limit_missing" => {
            "模型缺少有效的 max_output_tokens 配置。请在模型目录中设置该模型支持的最大输出 token 数后重试。"
        }
        "session_conflict" | "session_parent_unavailable" | "session_store_unavailable" => code,
        _ => "Lyra execution failed",
    }
}
pub(super) fn public_error(path: &str, status: StatusCode, code: &str) -> Response {
    let message = error_message(code);
    let value = if path == "/v1/messages" {
        if matches!(
            code,
            "invalid_lyra_members" | "lyra_members_unsupported" | "lyra_cost_cap_unsupported"
        ) {
            json!({"type":"error","error":{"type":"invalid_request_error","message":message,"code":code}})
        } else {
            json!({"type":"error","error":{"type":"api_error","message":message}})
        }
    } else {
        json!({"error":{"message":message,"type":"invalid_request_error","param":null,"code":code}})
    };
    (status, Json(value)).into_response()
}

/// Go encoding/json escapeHTML rules also affect session hashes; serde's default encoding cannot be used directly.
pub(super) fn go_json(value: &Value) -> String {
    value
        .to_string()
        .replace('&', "\\u0026")
        .replace('<', "\\u003c")
        .replace('>', "\\u003e")
        .replace('\u{2028}', "\\u2028")
        .replace('\u{2029}', "\\u2029")
}
