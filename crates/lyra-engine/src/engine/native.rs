//! Native input admission; only client-executed tools are allowed, while server sessions/hosted tools are rejected.
use super::EngineError;
use serde_json::{Map, Value};
/// Source: Go ValidateNativeRequest/ValidateNativeToolRequest native request limits.
pub(crate) const NATIVE_REQUEST_LIMIT: usize = 8 << 20;
/// Source: Go native_tools.go client tool count and namespace depth limits.
const TOOL_LIMIT: usize = 128;
const NAMESPACE_DEPTH: usize = 4;
#[derive(Clone, Copy, Debug, Default)]
pub struct NativeToolState {
    pub tools: bool,
    pub has_tool_history: bool,
    pub continuation: bool,
}
pub fn valid_public_protocol(protocol: &str) -> bool {
    matches!(
        protocol,
        "openai_chat_completions" | "openai_responses" | "anthropic_messages"
    )
}
fn object(raw: &Value) -> Result<&Map<String, Value>, EngineError> {
    if raw.to_string().len() > NATIVE_REQUEST_LIMIT {
        return Err(EngineError::InvalidRequest);
    }
    raw.as_object().ok_or(EngineError::InvalidRequest)
}
fn allowed_fields(protocol: &str, tools: bool) -> Result<Vec<&'static str>, EngineError> {
    let mut fields = vec![
        "model",
        "stream",
        "temperature",
        "top_p",
        "user",
        "metadata",
        "store",
    ];
    let extra = match protocol {
        "openai_chat_completions" => {
            "messages max_tokens max_completion_tokens stop presence_penalty frequency_penalty seed reasoning_effort thinking stream_options n"
        }
        "openai_responses" => "input instructions max_output_tokens reasoning text truncation",
        "anthropic_messages" => "messages system max_tokens stop_sequences top_k thinking",
        _ => return Err(EngineError::InvalidRequest),
    };
    fields.extend(extra.split_whitespace());
    if tools {
        fields.extend(
            "tools tool_choice service_tier prompt_cache_retention client_metadata"
                .split_whitespace(),
        );
        match protocol {
            "openai_chat_completions" => {
                fields.extend("parallel_tool_calls prompt_cache_key".split_whitespace())
            }
            "openai_responses" => {
                fields.extend("parallel_tool_calls prompt_cache_key include".split_whitespace())
            }
            _ => fields.extend("cache_control output_config context_management".split_whitespace()),
        }
    }
    Ok(fields)
}
/// Auto native input without tools must be plain text with known parameters and no side effects.
/// For example, input="hello" is accepted; previous_response_id or role=tool returns InvalidRequest.
pub fn validate_native_request(protocol: &str, raw: &Value) -> Result<(), EngineError> {
    let root = object(raw)?;
    let allowed = allowed_fields(protocol, false)?;
    if root
        .iter()
        .any(|(k, v)| !allowed.contains(&k.as_str()) || v.is_null())
    {
        return Err(EngineError::InvalidRequest);
    }
    validate_parameters(root, protocol)?;
    if root.get("n").is_some_and(|v| v.as_i64() != Some(1)) {
        return Err(EngineError::InvalidRequest);
    }
    if protocol == "openai_responses" {
        validate_responses_options(root)?;
        if root.get("input").is_some_and(Value::is_string) {
            return Ok(());
        }
    }
    let key = if protocol == "openai_responses" {
        "input"
    } else {
        "messages"
    };
    let messages = root
        .get(key)
        .and_then(Value::as_array)
        .filter(|v| !v.is_empty())
        .ok_or(EngineError::InvalidRequest)?;
    for msg in messages {
        validate_message(msg, protocol)?
    }
    if root
        .get("system")
        .is_some_and(|v| !text_blocks(v, &["text"]))
    {
        return Err(EngineError::InvalidRequest);
    }
    Ok(())
}
fn validate_message(msg: &Value, protocol: &str) -> Result<(), EngineError> {
    let m = msg.as_object().ok_or(EngineError::InvalidRequest)?;
    if m.keys()
        .any(|k| !matches!(k.as_str(), "role" | "content" | "type"))
    {
        return Err(EngineError::InvalidRequest);
    }
    let role = m
        .get("role")
        .and_then(Value::as_str)
        .ok_or(EngineError::InvalidRequest)?;
    if !matches!(role, "system" | "developer" | "user" | "assistant")
        || protocol == "anthropic_messages" && !matches!(role, "user" | "assistant")
    {
        return Err(EngineError::InvalidRequest);
    }
    if let Some(typ) = m.get("type")
        && (protocol != "openai_responses" || typ != "message")
    {
        return Err(EngineError::InvalidRequest);
    }
    let types = if protocol == "openai_responses" {
        vec!["input_text", "output_text"]
    } else {
        vec!["text"]
    };
    if !m.get("content").is_some_and(|v| text_blocks(v, &types)) {
        return Err(EngineError::InvalidRequest);
    }
    Ok(())
}
fn text_blocks(value: &Value, types: &[&str]) -> bool {
    value.is_string()
        || value.as_array().is_some_and(|blocks| {
            blocks.iter().all(|b| {
                b.as_object().is_some_and(|m| m.len() == 2)
                    && b.get("type")
                        .and_then(Value::as_str)
                        .is_some_and(|t| types.contains(&t))
                    && b.get("text").is_some_and(Value::is_string)
            })
        })
}
fn validate_responses_options(root: &Map<String, Value>) -> Result<(), EngineError> {
    if root.get("instructions").is_some_and(|v| !v.is_string()) {
        return Err(EngineError::InvalidRequest);
    }
    if let Some(text) = root.get("text") {
        let map = text.as_object().ok_or(EngineError::InvalidRequest)?;
        for (k, v) in map {
            let valid = match k.as_str() {
                "verbosity" => v
                    .as_str()
                    .is_some_and(|s| matches!(s, "low" | "medium" | "high")),
                "format" => v.as_object().is_some_and(|f| {
                    f.len() == 1 && f.get("type").and_then(Value::as_str) == Some("text")
                }),
                _ => false,
            };
            if !valid {
                return Err(EngineError::InvalidRequest);
            }
        }
    }
    Ok(())
}
/// V9 with tools preserves native protocol blocks; only the last tool result is the continuation.
pub fn validate_native_tool_request(
    protocol: &str,
    raw: &Value,
) -> Result<NativeToolState, EngineError> {
    let root = object(raw)?;
    let allowed = allowed_fields(protocol, true)?;
    if root.keys().any(|k| !allowed.contains(&k.as_str())) {
        return Err(EngineError::InvalidRequest);
    }
    let mut state = NativeToolState::default();
    if let Some(tools) = root.get("tools") {
        let list = tools
            .as_array()
            .filter(|v| v.len() <= TOOL_LIMIT)
            .ok_or(EngineError::InvalidRequest)?;
        for tool in list {
            validate_tool(tool, protocol, 1)?
        }
        state.tools = !list.is_empty()
    }
    let (history, continuation) = tool_history(root, protocol)?;
    state.has_tool_history = history;
    state.continuation = continuation;
    if history && !state.tools {
        return Err(EngineError::InvalidRequest);
    }
    Ok(state)
}
fn valid_name(tool: &Value) -> bool {
    tool.get("name")
        .and_then(Value::as_str)
        .is_some_and(|s| !s.is_empty() && s.trim() == s && s.len() <= TOOL_LIMIT)
}
fn validate_tool(tool: &Value, protocol: &str, depth: usize) -> Result<(), EngineError> {
    let typ = tool.get("type").and_then(Value::as_str).unwrap_or("");
    let valid = match protocol {
        "openai_chat_completions" => {
            typ == "function"
                && tool
                    .get("function")
                    .is_some_and(|v| valid_name(v) && v.get("parameters").is_some())
        }
        "anthropic_messages" => {
            matches!(typ, "" | "custom") && valid_name(tool) && tool.get("input_schema").is_some()
        }
        "openai_responses" => {
            if typ == "namespace" {
                return validate_namespace(tool, depth);
            }
            valid_name(tool)
                && match typ {
                    "function" => tool.get("parameters").is_some_and(Value::is_object),
                    "custom" => true,
                    _ => false,
                }
        }
        _ => false,
    };
    if valid {
        Ok(())
    } else {
        Err(EngineError::InvalidRequest)
    }
}
fn validate_namespace(tool: &Value, depth: usize) -> Result<(), EngineError> {
    if depth > NAMESPACE_DEPTH || !valid_name(tool) {
        return Err(EngineError::InvalidRequest);
    }
    let nested = tool
        .get("tools")
        .and_then(Value::as_array)
        .filter(|v| !v.is_empty() && v.len() <= TOOL_LIMIT)
        .ok_or(EngineError::InvalidRequest)?;
    for t in nested {
        validate_tool(t, "openai_responses", depth + 1)?
    }
    Ok(())
}
fn tool_history(root: &Map<String, Value>, protocol: &str) -> Result<(bool, bool), EngineError> {
    let key = if protocol == "openai_responses" {
        "input"
    } else {
        "messages"
    };
    if protocol == "openai_responses"
        && root
            .get(key)
            .and_then(Value::as_str)
            .is_some_and(|v| !v.is_empty())
    {
        return Ok((false, false));
    }
    let list = root
        .get(key)
        .and_then(Value::as_array)
        .filter(|v| !v.is_empty())
        .ok_or(EngineError::InvalidRequest)?;
    let mut history = false;
    let mut continuation = false;
    for item in list {
        if !item.is_object() {
            return Err(EngineError::InvalidRequest);
        }
        let role = item.get("role").and_then(Value::as_str).unwrap_or("");
        let typ = item.get("type").and_then(Value::as_str).unwrap_or("");
        let mut result =
            role == "tool" || matches!(typ, "function_call_output" | "custom_tool_call_output");
        history |= result || matches!(typ, "function_call" | "custom_tool_call");
        if let Some(blocks) = item.get("content").and_then(Value::as_array) {
            for block in blocks {
                let typ = block.get("type").and_then(Value::as_str).unwrap_or("");
                history |= matches!(typ, "tool_use" | "tool_result");
                result |= typ == "tool_result"
            }
        }
        continuation = result
    }
    Ok((history, continuation))
}
fn validate_parameters(m: &Map<String, Value>, protocol: &str) -> Result<(), EngineError> {
    for k in [
        "temperature",
        "top_p",
        "presence_penalty",
        "frequency_penalty",
    ] {
        if m.get(k)
            .is_some_and(|v| v.as_f64().is_none_or(|number| !number.is_finite()))
        {
            return Err(EngineError::InvalidRequest);
        }
    }
    for k in [
        "max_tokens",
        "max_completion_tokens",
        "max_output_tokens",
        "top_k",
        "seed",
    ] {
        if m.get(k)
            .is_some_and(|v| v.as_i64().is_none_or(|n| k != "seed" && n <= 0))
        {
            return Err(EngineError::InvalidRequest);
        }
    }
    if m.contains_key("max_tokens") && m.contains_key("max_completion_tokens") {
        return Err(EngineError::InvalidRequest);
    }
    for k in ["stream", "store"] {
        if m.get(k).is_some_and(|v| !v.is_boolean()) {
            return Err(EngineError::InvalidRequest);
        }
    }
    for k in ["stop", "stop_sequences"] {
        if m.get(k).is_some_and(|v| {
            !v.is_string() && !v.as_array().is_some_and(|a| a.iter().all(Value::is_string))
        }) {
            return Err(EngineError::InvalidRequest);
        }
    }
    validate_reasoning(m, protocol)
}
fn effort(v: &Value) -> bool {
    v.as_str()
        .is_some_and(|s| matches!(s, "none" | "minimal" | "low" | "medium" | "high" | "xhigh"))
}
fn validate_reasoning(m: &Map<String, Value>, protocol: &str) -> Result<(), EngineError> {
    if m.get("reasoning_effort").is_some_and(|v| !effort(v)) {
        return Err(EngineError::InvalidRequest);
    }
    if let Some(value) = m.get("reasoning") {
        let fields = value.as_object().ok_or(EngineError::InvalidRequest)?;
        if fields.iter().any(|(k, v)| match k.as_str() {
            "effort" => !effort(v),
            "summary" => !v
                .as_str()
                .is_some_and(|s| matches!(s, "auto" | "concise" | "detailed")),
            _ => true,
        }) {
            return Err(EngineError::InvalidRequest);
        }
    }
    if let Some(value) = m.get("thinking") {
        let fields = value.as_object().ok_or(EngineError::InvalidRequest)?;
        if !fields
            .get("type")
            .and_then(Value::as_str)
            .is_some_and(|s| matches!(s, "enabled" | "disabled" | "adaptive"))
        {
            return Err(EngineError::InvalidRequest);
        }
        if fields.iter().any(|(k, v)| {
            k != "type"
                && (k != "budget_tokens"
                    || protocol != "anthropic_messages"
                    || v.as_i64().is_none_or(|n| n <= 0))
        }) {
            return Err(EngineError::InvalidRequest);
        }
    }
    if let Some(value) = m.get("stream_options") {
        let fields = value.as_object().ok_or(EngineError::InvalidRequest)?;
        if fields.len() != 1 || !fields.get("include_usage").is_some_and(Value::is_boolean) {
            return Err(EngineError::InvalidRequest);
        }
    }
    Ok(())
}
pub(crate) fn native_text(raw: &Value) -> String {
    if let Some(s) = raw.as_str() {
        return s.into();
    }
    raw.as_array()
        .map(|blocks| {
            blocks
                .iter()
                .filter(|b| {
                    b.get("type")
                        .and_then(Value::as_str)
                        .is_some_and(|t| matches!(t, "text" | "input_text" | "output_text"))
                })
                .filter_map(|b| b.get("text").and_then(Value::as_str))
                .collect::<Vec<_>>()
                .join("")
        })
        .unwrap_or_default()
}
