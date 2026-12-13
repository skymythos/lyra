//! Provider-native usage extraction and Platform usage-report wire types.
//!
//! Platform owns provider token normalization, billing, and settlement.

use serde_json::{Map, Value};

mod report;

pub use report::{
    Family, QuotaDetail, RouteTrace, RouteTraceStep, TokenDetail, ToolExecution,
    ToolExecutionStatus, ToolFact, ToolFacts, ToolProviderAttempts, UsageReport,
};

impl ToolExecution {
    #[must_use]
    pub(crate) fn succeeded(
        sequence: u32,
        started_at: String,
        duration_ms: u64,
        result_count: usize,
    ) -> Self {
        Self {
            sequence,
            status: ToolExecutionStatus::Succeeded,
            started_at,
            duration_ms,
            result_count: Some(u32::try_from(result_count).unwrap_or(u32::MAX)),
            error_code: String::new(),
        }
    }

    #[must_use]
    pub(crate) fn failed(
        sequence: u32,
        started_at: String,
        duration_ms: u64,
        attempted: bool,
        error_code: &str,
    ) -> Self {
        Self {
            sequence,
            status: if attempted {
                ToolExecutionStatus::Failed
            } else {
                ToolExecutionStatus::Skipped
            },
            started_at,
            duration_ms,
            result_count: None,
            error_code: error_code.into(),
        }
    }
}

impl ToolFacts {
    #[must_use]
    pub(crate) fn web_search(model_call_count: usize) -> Self {
        Self {
            version: 1,
            entries: vec![ToolFact {
                tool_type: "web_search".into(),
                model_call_count: u32::try_from(model_call_count).unwrap_or(u32::MAX),
                provider_attempts: Vec::new(),
                executions: Vec::new(),
            }],
        }
    }

    pub(crate) fn record_web_search_execution(
        &mut self,
        provider: Option<&str>,
        attempted: bool,
        usage: Option<&Map<String, Value>>,
        execution: ToolExecution,
    ) {
        self.version = 2;
        let fact = &mut self.entries[0];
        if let Some(provider) = provider.filter(|_| attempted) {
            let attempts = if let Some(index) = fact
                .provider_attempts
                .iter()
                .position(|attempts| attempts.provider == provider)
            {
                &mut fact.provider_attempts[index]
            } else {
                fact.provider_attempts.push(ToolProviderAttempts {
                    provider: provider.into(),
                    attempted_count: 0,
                    succeeded_count: 0,
                    provider_usage: Vec::new(),
                });
                fact.provider_attempts
                    .last_mut()
                    .expect("attempt was inserted")
            };
            attempts.attempted_count = attempts.attempted_count.saturating_add(1);
            if let Some(usage) = usage {
                attempts.succeeded_count = attempts.succeeded_count.saturating_add(1);
                if !usage.is_empty() {
                    attempts.provider_usage.push(usage.clone());
                }
            }
        }
        fact.executions.push(execution);
    }
}

/// Result of parsing a response body or the accumulated SSE data frames.
#[derive(Clone, Debug, Default, PartialEq)]
pub struct ParseResult {
    pub family: Family,
    pub usage: Map<String, Value>,
    pub response_model: String,
}

#[derive(Clone, Copy, Debug, Eq, PartialEq)]
pub(crate) enum NativeTextProtocol {
    Chat,
    Responses,
    Messages,
    Gemini,
}

pub(crate) fn native_text_protocol(path: &str) -> Option<NativeTextProtocol> {
    match path {
        "/v1/chat/completions" => Some(NativeTextProtocol::Chat),
        "/v1/responses" => Some(NativeTextProtocol::Responses),
        "/v1/messages" => Some(NativeTextProtocol::Messages),
        _ if path.contains("/models/")
            && (path.ends_with(":generateContent") || path.ends_with(":streamGenerateContent")) =>
        {
            Some(NativeTextProtocol::Gemini)
        }
        _ => None,
    }
}

pub(crate) fn parse_native_text_body(protocol: NativeTextProtocol, body: &[u8]) -> ParseResult {
    let family = match protocol {
        NativeTextProtocol::Chat | NativeTextProtocol::Responses => Family::OpenAi,
        NativeTextProtocol::Messages => Family::Anthropic,
        NativeTextProtocol::Gemini => Family::Gemini,
    };
    let mut result = ParseResult {
        family,
        ..ParseResult::default()
    };
    if let Ok(Value::Object(object)) = serde_json::from_slice::<Value>(body) {
        result.response_model = ["model", "modelVersion", "model_version"]
            .iter()
            .find_map(|key| object.get(*key).and_then(Value::as_str))
            .unwrap_or_default()
            .trim()
            .to_owned();
        merge_usage_from_object(&object, family, &mut result.usage);
    }
    result
}

fn native_text_count(usage: &Map<String, Value>, keys: &[&str]) -> Result<Option<u64>, ()> {
    let mut count = None;
    for key in keys {
        if let Some(value) = usage.get(*key) {
            let value = value
                .as_u64()
                .filter(|value| i64::try_from(*value).is_ok())
                .ok_or(())?;
            if count.is_some_and(|previous| previous != value) {
                return Err(());
            }
            count = Some(value);
        }
    }
    Ok(count)
}

pub(crate) fn native_text_usage_complete(
    protocol: NativeTextProtocol,
    usage: &Map<String, Value>,
) -> bool {
    let count = |keys: &[&str]| native_text_count(usage, keys);
    match protocol {
        NativeTextProtocol::Chat => {
            matches!(count(&["prompt_tokens"]), Ok(Some(_)))
                && matches!(count(&["completion_tokens"]), Ok(Some(_)))
                && count(&["prompt_tokens", "input_tokens"]).is_ok()
                && count(&["completion_tokens", "output_tokens"]).is_ok()
        }
        NativeTextProtocol::Responses => {
            matches!(count(&["input_tokens"]), Ok(Some(_)))
                && matches!(count(&["output_tokens"]), Ok(Some(_)))
                && count(&["prompt_tokens", "input_tokens"]).is_ok()
                && count(&["completion_tokens", "output_tokens"]).is_ok()
        }
        NativeTextProtocol::Messages => {
            matches!(count(&["input_tokens"]), Ok(Some(_)))
                && matches!(count(&["output_tokens"]), Ok(Some(_)))
        }
        NativeTextProtocol::Gemini => {
            let Ok(Some(prompt)) = count(&["promptTokenCount", "prompt_token_count"]) else {
                return false;
            };
            let Ok(candidates) = count(&["candidatesTokenCount", "candidates_token_count"]) else {
                return false;
            };
            let Ok(total) = count(&["totalTokenCount", "total_token_count"]) else {
                return false;
            };
            let Ok(tool) = count(&["toolUsePromptTokenCount", "tool_use_prompt_token_count"])
            else {
                return false;
            };
            let Ok(thoughts) = count(&["thoughtsTokenCount", "thoughts_token_count"]) else {
                return false;
            };
            let Ok(cached) = count(&["cachedContentTokenCount", "cached_content_token_count"])
            else {
                return false;
            };
            if cached.is_some_and(|cached| cached > prompt) {
                return false;
            }
            let known = prompt
                .checked_add(candidates.unwrap_or(0))
                .and_then(|sum| sum.checked_add(tool.unwrap_or(0)))
                .and_then(|sum| sum.checked_add(thoughts.unwrap_or(0)))
                .filter(|sum| i64::try_from(*sum).is_ok());
            match (total, known) {
                (Some(total), Some(known)) => total == known,
                (None, Some(_)) => candidates.is_some(),
                _ => false,
            }
        }
    }
}

/// Maps a gateway-facing request path to the corresponding provider dialect.
#[must_use]
pub fn detect_family(path: &str) -> Family {
    let path = path.trim();
    match path {
        "/v1/messages" => Family::Anthropic,
        "/v1/chat/completions" | "/v1/responses" | "/v1/embeddings" | "/v1/decisions" => {
            Family::OpenAi
        }
        "/v1/systemone" => Family::TypeSafe,
        _ if path.starts_with("/v1beta/")
            || path.starts_with("/v1alpha/")
            || path.starts_with("/upload/v1/")
            || path.starts_with("/upload/v1beta/")
            || path.starts_with("/upload/v1alpha/") =>
        {
            Family::Gemini
        }
        _ if path.starts_with("/v1/models/")
            && !path.trim_start_matches("/v1/models/").is_empty() =>
        {
            Family::Gemini
        }
        _ => Family::Unknown,
    }
}

/// Whether a Gemini request path denotes its streaming RPC.
#[must_use]
pub fn is_streaming_by_path(path: &str) -> bool {
    path.ends_with(":streamGenerateContent")
}

/// Determines streaming from the client request contract, even if its
/// upstream response later becomes a non-SSE error body.
#[must_use]
pub fn is_stream_request(family: Family, path: &str, body: &[u8]) -> bool {
    if family == Family::Gemini {
        return is_streaming_by_path(path);
    }
    if !matches!(family, Family::OpenAi | Family::Anthropic) {
        return false;
    }
    serde_json::from_slice::<Value>(body)
        .ok()
        .and_then(|value| value.get("stream").and_then(Value::as_bool))
        .unwrap_or(false)
}

/// Parses a complete non-streaming body, retaining only usage names valid for
/// its family and preserving their native nested shape.
#[must_use]
pub fn parse_body(family: Family, body: &[u8]) -> ParseResult {
    let mut result = ParseResult {
        family,
        ..ParseResult::default()
    };
    if body.iter().all(u8::is_ascii_whitespace) {
        return result;
    }
    if let Ok(value) = serde_json::from_slice(body) {
        walk_usage(&value, family, &mut result);
    }
    result
}

/// Extracts a complete decision response only when its native accounting is
/// unambiguous. The caller may retain the raw provider body for review when
/// this returns None; it must not infer zero usage from an invalid response.
#[must_use]
#[allow(dead_code, reason = "decision HTTP entry remains closed")]
pub(crate) fn parse_decision_body(path: &str, body: &[u8]) -> Option<ParseResult> {
    let family = match path {
        "/v1/decisions" => Family::OpenAi,
        "/v1/systemone" => Family::TypeSafe,
        _ => return None,
    };
    let value: Value = serde_json::from_slice(body).ok()?;
    let object = value.as_object()?;
    let usage = object.get("usage")?.as_object()?;
    if !decision_usage_fields_known(family, usage) {
        return None;
    }
    let input = usage.get("input_tokens")?.as_u64()?;
    let output = usage.get("output_tokens")?.as_u64()?;
    if input
        .checked_add(output)
        .is_none_or(|total| total > i64::MAX as u64)
    {
        return None;
    }
    match family {
        Family::OpenAi => {
            let input_details = usage.get("input_tokens_details")?.as_object()?;
            let output_details = usage.get("output_tokens_details")?.as_object()?;
            let cached = input_details.get("cached_tokens")?.as_u64()?;
            let write = input_details.get("cache_write_tokens")?.as_u64()?;
            let reasoning = output_details.get("reasoning_tokens")?.as_u64()?;
            if cached.checked_add(write)? > input
                || reasoning > output
                || usage.get("total_tokens")?.as_u64()? != input + output
            {
                return None;
            }
        }
        Family::TypeSafe if usage.len() == 2 => {}
        _ => return None,
    }
    let model = object
        .get("model")
        .and_then(Value::as_str)
        .map(str::trim)
        .unwrap_or_default();
    Some(ParseResult {
        family,
        usage: usage.clone(),
        response_model: model.to_owned(),
    })
}

/// Reject aliases and unknown counters before Platform's generic OpenAI parser
/// can prefer a different value from the one verified for Decisions.
pub(crate) fn decision_usage_fields_known(family: Family, usage: &Map<String, Value>) -> bool {
    let allowed: &[&str] = match family {
        Family::OpenAi => &[
            "input_tokens",
            "input_tokens_details",
            "output_tokens",
            "output_tokens_details",
            "total_tokens",
        ],
        Family::TypeSafe => &["input_tokens", "output_tokens"],
        _ => return false,
    };
    if usage.keys().any(|key| !allowed.contains(&key.as_str())) {
        return false;
    }
    if family == Family::TypeSafe {
        return usage.len() == 2;
    }
    let input_known = usage
        .get("input_tokens_details")
        .and_then(Value::as_object)
        .is_none_or(|details| {
            details
                .keys()
                .all(|key| matches!(key.as_str(), "cached_tokens" | "cache_write_tokens"))
        });
    let output_known = usage
        .get("output_tokens_details")
        .and_then(Value::as_object)
        .is_none_or(|details| details.keys().all(|key| key == "reasoning_tokens"));
    input_known && output_known
}

/// Folds one stripped SSE `data:` payload into a cumulative parse result.
/// Invalid JSON and `[DONE]` intentionally carry no usage information.
#[cfg(test)]
pub fn parse_sse_data(family: Family, payload: &[u8], result: &mut ParseResult) {
    if result.family == Family::Unknown {
        result.family = family;
    }
    let payload = trim_ascii(payload);
    if payload.is_empty() || payload == b"[DONE]" {
        return;
    }
    if let Ok(value) = serde_json::from_slice(payload) {
        walk_usage(&value, family, result);
        if family == Family::Anthropic {
            crate::provider::apply_message_input_correction(&value, &mut result.usage);
        }
    }
}

/// Extracts the requested model from a JSON request, using Gemini's model RPC
/// path when the request body does not repeat it.
#[must_use]
pub fn extract_model(family: Family, path: &str, body: &[u8]) -> String {
    let body_model = serde_json::from_slice::<Value>(body)
        .ok()
        .and_then(|value| {
            value
                .get("model")
                .and_then(Value::as_str)
                .map(str::trim)
                .filter(|model| !model.is_empty())
                .map(ToOwned::to_owned)
        });
    body_model.unwrap_or_else(|| {
        if family == Family::Gemini {
            model_from_gemini_path(path)
        } else {
            String::new()
        }
    })
}

/// Cheap byte/4 input estimate used only for local TPM admission. Encoded
/// media is excluded; Platform later reconciles against provider-native usage.
#[must_use]
pub fn estimate_input_tokens(body: &[u8]) -> i64 {
    if body.is_empty() {
        return 0;
    }
    let bytes = serde_json::from_slice::<Value>(body)
        .ok()
        .map_or(body.len(), |value| estimated_text_bytes(&value));
    i64::try_from(bytes.saturating_add(3) / 4).unwrap_or(i64::MAX)
}

/// Largest output budget declared in any supported provider dialect.
#[must_use]
pub fn estimate_output_budget(body: &[u8]) -> i64 {
    let Ok(value) = serde_json::from_slice::<Value>(body) else {
        return 0;
    };
    let mut candidates = vec![
        int_field(&value, "max_output_tokens"),
        int_field(&value, "maxOutputTokens"),
        int_field(&value, "max_completion_tokens"),
        int_field(&value, "max_tokens"),
    ];
    for container in ["generation_config", "generationConfig", "thinking"] {
        if let Some(value) = value.get(container) {
            for field in [
                "max_output_tokens",
                "maxOutputTokens",
                "max_tokens",
                "maxTokens",
                "budget_tokens",
                "budgetTokens",
            ] {
                candidates.push(int_field(value, field));
            }
        }
    }
    candidates.into_iter().max().unwrap_or(0).max(0)
}

fn estimated_text_bytes(value: &Value) -> usize {
    match value {
        Value::String(value) => {
            let normalized = value.trim().to_ascii_lowercase();
            if normalized.starts_with("data:") && normalized.contains(";base64,") {
                0
            } else {
                value.len()
            }
        }
        Value::Array(values) => values.iter().map(estimated_text_bytes).sum(),
        Value::Object(object) => {
            if object
                .get("type")
                .and_then(Value::as_str)
                .is_some_and(|kind| kind.trim().eq_ignore_ascii_case("base64"))
            {
                return 0;
            }
            object
                .iter()
                .filter(|(key, _)| {
                    !matches!(
                        key.to_ascii_lowercase().replace('_', "").as_str(),
                        "filedata" | "imagedata" | "imageurl" | "inlinedata"
                    )
                })
                .map(|(_, value)| estimated_text_bytes(value))
                .sum()
        }
        _ => 0,
    }
}

fn int_field(value: &Value, field: &str) -> i64 {
    value
        .get(field)
        .and_then(|value| {
            value
                .as_i64()
                .or_else(|| value.as_u64().and_then(|value| i64::try_from(value).ok()))
                .or_else(|| value.as_f64().map(|value| value as i64))
        })
        .unwrap_or(0)
}

fn model_from_gemini_path(path: &str) -> String {
    for marker in ["/models/", "/tunedModels/"] {
        let Some((_, tail)) = path.split_once(marker) else {
            continue;
        };
        let model = tail.split(['/', ':']).next().unwrap_or_default().trim();
        if !model.is_empty() {
            return model.to_owned();
        }
    }
    String::new()
}

fn walk_usage(value: &Value, family: Family, result: &mut ParseResult) {
    match value {
        Value::Object(object) => {
            if result.response_model.is_empty() {
                result.response_model = ["model", "modelVersion", "model_version"]
                    .into_iter()
                    .find_map(|key| object.get(key).and_then(Value::as_str))
                    .map(str::trim)
                    .filter(|model| !model.is_empty())
                    .unwrap_or_default()
                    .to_owned();
            }
            merge_usage_from_object(object, family, &mut result.usage);
            for child in object.values() {
                walk_usage(child, family, result);
            }
        }
        Value::Array(values) => {
            for child in values {
                walk_usage(child, family, result);
            }
        }
        _ => {}
    }
}

fn merge_usage_from_object(
    object: &Map<String, Value>,
    family: Family,
    destination: &mut Map<String, Value>,
) {
    let usage = match family {
        Family::Gemini => object
            .get("usageMetadata")
            .or_else(|| object.get("usage_metadata")),
        Family::Anthropic | Family::OpenAi | Family::TypeSafe | Family::Unknown => {
            object.get("usage")
        }
    };
    if let Some(Value::Object(usage)) = usage {
        merge_native_usage(destination, usage);
    }
}

/// Deep-merges provider-native cumulative usage. Numeric values use the
/// greatest observed value, exactly like Go, while all other leaves are
/// replaced by the most recent value.
pub fn merge_native_usage(destination: &mut Map<String, Value>, source: &Map<String, Value>) {
    for (key, source_value) in source {
        match (destination.get_mut(key), source_value) {
            (Some(Value::Object(existing)), Value::Object(next)) => {
                merge_native_usage(existing, next)
            }
            (Some(existing), Value::Number(next)) => {
                if existing
                    .as_f64()
                    .zip(next.as_f64())
                    .is_none_or(|(current, candidate)| candidate > current)
                {
                    *existing = source_value.clone();
                }
            }
            _ => {
                destination.insert(key.clone(), source_value.clone());
            }
        }
    }
}

#[cfg(test)]
fn trim_ascii(bytes: &[u8]) -> &[u8] {
    let start = bytes
        .iter()
        .position(|byte| !byte.is_ascii_whitespace())
        .unwrap_or(bytes.len());
    let end = bytes
        .iter()
        .rposition(|byte| !byte.is_ascii_whitespace())
        .map_or(start, |index| index + 1);
    &bytes[start..end]
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    #[test]
    fn usage_report_wire_matches_go_omission_rules() {
        let report = UsageReport {
            apikey_id: 42,
            request_id: "req-0007".into(),
            ts: "2026-08-16T21:34:56.123456789Z".into(),
            model: "gpt-5.5".into(),
            is_stream: false,
            status: "success".into(),
            token_detail: TokenDetail {
                family: Family::OpenAi,
                usage: serde_json::json!({"input_tokens": 4})
                    .as_object()
                    .unwrap()
                    .clone(),
            },
            ..UsageReport::default()
        };
        let value = serde_json::to_value(report).unwrap();
        assert_eq!(value["apikey_id"], 42);
        assert_eq!(value["is_stream"], false);
        assert_eq!(value["ts"], "2026-08-16T21:34:56.123456789Z");
        assert!(value.get("upstream_request_id").is_none());
        assert!(value.get("first_token_latency_ms").is_none());
        assert_eq!(value["token_detail"]["family"], "openai");
        assert!(value.get("tool_facts").is_none());
    }

    #[test]
    fn native_supply_text_usage_requires_protocol_counters_and_trusted_location() {
        for (protocol, valid, missing) in [
            (
                NativeTextProtocol::Chat,
                json!({"prompt_tokens":0,"completion_tokens":0}),
                json!({"prompt_tokens":4}),
            ),
            (
                NativeTextProtocol::Responses,
                json!({"input_tokens":0,"output_tokens":0}),
                json!({"input_tokens":4}),
            ),
            (
                NativeTextProtocol::Messages,
                json!({"input_tokens":0,"output_tokens":0}),
                json!({"input_tokens":4}),
            ),
        ] {
            assert!(native_text_usage_complete(
                protocol,
                valid.as_object().unwrap()
            ));
            assert!(!native_text_usage_complete(
                protocol,
                missing.as_object().unwrap()
            ));
            let parsed = parse_native_text_body(protocol, br#"{"model":"m","output":{"usage":{"input_tokens":10,"output_tokens":9,"prompt_tokens":10,"completion_tokens":9}}}"#);
            assert!(parsed.usage.is_empty());
            assert_eq!(parsed.response_model, "m");
        }
        for (usage, expected) in [
            (
                json!({"promptTokenCount":12,"candidatesTokenCount":3,"totalTokenCount":17,"thoughtsTokenCount":2}),
                true,
            ),
            (
                json!({"promptTokenCount":12,"totalTokenCount":14,"thoughtsTokenCount":2}),
                true,
            ),
            (json!({"promptTokenCount":0,"candidatesTokenCount":0}), true),
            (
                json!({"prompt_token_count":12,"candidates_token_count":3}),
                true,
            ),
            (
                json!({"promptTokenCount":12,"totalTokenCount":15,"thoughtsTokenCount":2}),
                false,
            ),
            (json!({"totalTokenCount":12}), false),
            (
                json!({"promptTokenCount":12,"candidatesTokenCount":null}),
                false,
            ),
            (
                json!({"promptTokenCount":12,"prompt_token_count":13,"candidatesTokenCount":3}),
                false,
            ),
            (
                json!({"promptTokenCount":-1,"candidatesTokenCount":0}),
                false,
            ),
            (
                json!({"promptTokenCount":9223372036854775807_i64,"candidatesTokenCount":1}),
                false,
            ),
        ] {
            assert_eq!(
                native_text_usage_complete(NativeTextProtocol::Gemini, usage.as_object().unwrap()),
                expected,
                "{usage}"
            );
        }
        assert!(!native_text_usage_complete(
            NativeTextProtocol::Responses,
            json!({"input_tokens":8,"output_tokens":2,"prompt_tokens":9})
                .as_object()
                .unwrap()
        ));
        assert!(!native_text_usage_complete(
            NativeTextProtocol::Responses,
            json!({"input_tokens":8,"output_tokens":2,"completion_tokens":null})
                .as_object()
                .unwrap()
        ));
        assert!(native_text_usage_complete(
            NativeTextProtocol::Responses,
            json!({"input_tokens":8,"output_tokens":2,"prompt_tokens":8,"completion_tokens":2})
                .as_object()
                .unwrap()
        ));
    }

    #[test]
    fn tool_facts_preserve_call_attempt_success_and_native_usage() {
        let mut facts = ToolFacts::web_search(3);
        let aliyun_usage = serde_json::json!({"costCredits": 2.5})
            .as_object()
            .unwrap()
            .clone();
        facts.record_web_search_execution(
            Some("aliyun_websearch"),
            true,
            Some(&aliyun_usage),
            ToolExecution::succeeded(1, "2026-08-30T02:00:00.000Z".into(), 120, 5),
        );
        facts.record_web_search_execution(
            Some("aliyun_websearch"),
            true,
            Some(&Map::new()),
            ToolExecution::succeeded(2, "2026-08-30T02:00:00.120Z".into(), 90, 0),
        );
        facts.record_web_search_execution(
            Some("aliyun_websearch"),
            true,
            None,
            ToolExecution::failed(
                3,
                "2026-08-30T02:00:00.210Z".into(),
                80,
                true,
                "provider_error",
            ),
        );

        let value = serde_json::to_value(UsageReport {
            tool_facts: Some(facts),
            ..UsageReport::default()
        })
        .unwrap();

        let fact = &value["tool_facts"]["entries"][0];
        assert_eq!(value["tool_facts"]["version"], 2);
        assert_eq!(fact["tool_type"], "web_search");
        assert_eq!(fact["model_call_count"], 3);
        assert_eq!(fact["provider_attempts"][0]["provider"], "aliyun_websearch");
        assert_eq!(fact["provider_attempts"][0]["attempted_count"], 3);
        assert_eq!(fact["provider_attempts"][0]["succeeded_count"], 2);
        assert_eq!(
            fact["provider_attempts"][0]["provider_usage"][0]["costCredits"],
            2.5
        );
        assert_eq!(
            fact["provider_attempts"][0]["provider_usage"]
                .as_array()
                .unwrap()
                .len(),
            1
        );
        assert_eq!(fact["executions"][0]["status"], "succeeded");
        assert_eq!(fact["executions"][0]["result_count"], 5);
        assert_eq!(fact["executions"][1]["result_count"], 0);
        assert_eq!(fact["executions"][2]["status"], "failed");
        assert_eq!(fact["executions"][2]["error_code"], "provider_error");
        assert!(fact["executions"][0].get("provider").is_none());
        assert!(fact["executions"][0].get("query").is_none());
    }

    #[test]
    fn v3_usage_report_wire_separates_resource_delivery_and_deferred_billing() {
        let report = UsageReport {
            schema_version: 3,
            apikey_id: 42,
            request_id: "request-client-cancel".into(),
            model: "gpt-5.5".into(),
            is_stream: true,
            status: "success".into(),
            delivery_status: "cancelled_by_client".into(),
            ..UsageReport::default()
        };

        let value = serde_json::to_value(report).unwrap();
        assert_eq!(value["schema_version"], 3);
        assert_eq!(value["status"], "success");
        assert_eq!(value["delivery_status"], "cancelled_by_client");
    }

    #[test]
    fn legacy_usage_report_without_timestamp_remains_decodable_and_omitted() {
        let mut value = serde_json::to_value(UsageReport {
            apikey_id: 42,
            request_id: "legacy-request".into(),
            model: "gpt-5.5".into(),
            is_stream: false,
            status: "success".into(),
            token_detail: TokenDetail {
                family: Family::OpenAi,
                usage: Map::new(),
            },
            ..UsageReport::default()
        })
        .unwrap();
        value.as_object_mut().unwrap().remove("ts");

        let report: UsageReport = serde_json::from_value(value).unwrap();

        assert!(report.ts.is_empty());
        assert!(serde_json::to_value(report).unwrap().get("ts").is_none());
    }

    #[test]
    fn route_trace_wire_matches_go_field_names() {
        let trace = RouteTrace {
            version: 1,
            policy_id: "policy-a".into(),
            policy_name: "fallback".into(),
            policy_version: 2,
            fallback_mode: "same-family".into(),
            requested_model: "gpt-a".into(),
            final_model: "gpt-b".into(),
            model_rewritten: true,
            truncated: false,
            steps: vec![RouteTraceStep {
                sequence: 1,
                kind: "fallback".into(),
                outcome: "selected".into(),
                model: String::new(),
                reason_code: "quota".into(),
            }],
        };
        let value = serde_json::to_value(trace).unwrap();
        assert_eq!(value["policy_id"], "policy-a");
        assert_eq!(value["model_rewritten"], true);
        assert!(value["steps"][0].get("model").is_none());
        assert_eq!(value["steps"][0]["reason_code"], "quota");
    }

    #[test]
    fn parses_and_deep_merges_all_provider_dialects() {
        let mut anthropic = ParseResult::default();
        parse_sse_data(
            Family::Anthropic,
            br#"{"usage":{"input_tokens":10,"cache_creation":{"ephemeral_5m_input_tokens":2}}}"#,
            &mut anthropic,
        );
        parse_sse_data(
            Family::Anthropic,
            br#"{"usage":{"input_tokens":8,"cache_creation":{"ephemeral_1h_input_tokens":3}}}"#,
            &mut anthropic,
        );
        assert_eq!(anthropic.usage["input_tokens"], 10);
        parse_sse_data(
            Family::Anthropic,
            br#"{"type":"message_delta","usage":{"input_tokens":0,"output_tokens":7}}"#,
            &mut anthropic,
        );
        assert_eq!(anthropic.usage["input_tokens"], 0);
        assert_eq!(
            anthropic.usage["cache_creation"]["ephemeral_5m_input_tokens"],
            2
        );
        assert_eq!(
            anthropic.usage["cache_creation"]["ephemeral_1h_input_tokens"],
            3
        );

        let openai = parse_body(
            Family::OpenAi,
            br#"{"response":{"model":"gpt-5.5","usage":{"input_tokens":7,"input_tokens_details":{"cached_tokens":5}}}}"#,
        );
        assert_eq!(openai.response_model, "gpt-5.5");
        assert_eq!(openai.usage["input_tokens_details"]["cached_tokens"], 5);

        let gemini = parse_body(
            Family::Gemini,
            br#"{"modelVersion":"gemini-2.5","usageMetadata":{"promptTokenCount":3,"thoughtsTokenCount":2}}"#,
        );
        assert_eq!(gemini.response_model, "gemini-2.5");
        assert_eq!(gemini.usage["promptTokenCount"], 3);
        assert_eq!(gemini.usage["thoughtsTokenCount"], 2);
    }

    #[test]
    fn family_and_model_extraction_match_gateway_paths() {
        assert_eq!(detect_family(" /v1/messages "), Family::Anthropic);
        assert_eq!(detect_family("/v1/responses"), Family::OpenAi);
        assert_eq!(detect_family("/v1/decisions"), Family::OpenAi);
        assert_eq!(detect_family("/v1/systemone"), Family::TypeSafe);
        assert_eq!(
            detect_family("/v1beta/models/gemini:generateContent"),
            Family::Gemini
        );
        assert!(is_stream_request(
            Family::Gemini,
            "/v1beta/models/gemini:streamGenerateContent",
            b"{}"
        ));
        assert_eq!(
            extract_model(
                Family::Gemini,
                "/v1/models/gemini-2.5-pro:generateContent",
                b"{}"
            ),
            "gemini-2.5-pro"
        );
    }

    #[test]
    fn decision_usage_keeps_native_shape_and_rejects_ambiguous_counts() {
        let openai = br#"{"model":"gpt-6-luna","usage":{"input_tokens":10,"input_tokens_details":{"cached_tokens":2,"cache_write_tokens":3},"output_tokens":2,"output_tokens_details":{"reasoning_tokens":1},"total_tokens":12}}"#;
        let parsed = parse_decision_body("/v1/decisions", openai).unwrap();
        assert_eq!(parsed.family, Family::OpenAi);
        assert_eq!(parsed.response_model, "gpt-6-luna");
        assert_eq!(
            parsed.usage["input_tokens_details"]["cache_write_tokens"],
            3
        );
        assert_eq!(serde_json::to_value(parsed.family).unwrap(), "openai");

        let typesafe = br#"{"model":"jev-1.14.0","usage":{"input_tokens":17,"output_tokens":3}}"#;
        let parsed = parse_decision_body("/v1/systemone", typesafe).unwrap();
        assert_eq!(parsed.family, Family::TypeSafe);
        assert_eq!(parsed.usage["input_tokens"], 17);
        assert_eq!(serde_json::to_value(parsed.family).unwrap(), "typesafe");

        for invalid in [
            br#"{"model":"jev","usage":{"input_tokens":17,"output_tokens":3,"total_tokens":20}}"#
                .as_slice(),
            br#"{"model":"jev","usage":{"input_tokens":17.5,"output_tokens":3}}"#,
            br#"{"model":"jev","usage":{"input_tokens":-1,"output_tokens":3}}"#,
        ] {
            assert!(parse_decision_body("/v1/systemone", invalid).is_none());
        }
        for invalid in [
            br#"{"model":"gpt","usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12}}"#.as_slice(),
            br#"{"model":"gpt","usage":{"input_tokens":10,"input_tokens_details":{"cached_tokens":8,"cache_write_tokens":3},"output_tokens":2,"output_tokens_details":{"reasoning_tokens":0},"total_tokens":12}}"#,
            br#"{"model":"gpt","usage":{"input_tokens":10,"input_tokens_details":{"cached_tokens":2,"cache_write_tokens":3},"output_tokens":2,"output_tokens_details":{"reasoning_tokens":0},"total_tokens":11}}"#,
        ] {
            assert!(parse_decision_body("/v1/decisions", invalid).is_none());
        }
        assert!(parse_decision_body("/v1/responses", openai).is_none());
    }
}
