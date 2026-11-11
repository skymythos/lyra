//! Strict text and function-call protocol conversions.
//!
//! This module has no HTTP, routing, or billing side effects. Callers must keep
//! the original provider response for native usage accounting.

use bytes::Bytes;
use serde_json::{Map, Value, json};
use std::collections::HashSet;

mod preflight;
pub(super) use preflight::{RequestProfile, preflight_with_stream};
mod settlement;
pub(super) use settlement::parse_native_usage;
pub(super) const MAX_CONVERTED_REQUEST_BYTES: usize = preflight::MAX_PREFLIGHT_BYTES;
pub(super) const MAX_UPSTREAM_MODEL_BYTES: usize = preflight::MAX_UPSTREAM_MODEL_BYTES;

mod stream;
pub(super) use stream::StreamAdapter;
#[cfg(test)]
use stream::StreamChunk;

#[derive(Clone, Copy, Debug, Eq, PartialEq)]
pub(super) enum AdapterKind {
    ResponsesToMessages,
    ResponsesToChat,
    MessagesToChat,
}

impl AdapterKind {
    pub(super) const fn upstream_path(self) -> &'static str {
        match self {
            Self::ResponsesToMessages => "/v1/messages",
            Self::ResponsesToChat | Self::MessagesToChat => "/v1/chat/completions",
        }
    }

    pub(super) const fn upstream_protocol(self) -> &'static str {
        match self {
            Self::ResponsesToMessages => "anthropic_messages",
            Self::ResponsesToChat | Self::MessagesToChat => "openai_chat_completions",
        }
    }
}

#[derive(Clone, Debug, Eq, PartialEq, thiserror::Error)]
#[error("unsupported protocol conversion at {path}: {reason}")]
pub(super) struct ConversionError {
    pub(super) path: String,
    pub(super) reason: &'static str,
    /// Last bounded cumulative usage snapshot, which may be incomplete on error.
    pub(super) native_usage: Option<Map<String, Value>>,
    /// Last raw usage field seen before failure, even if it has not been validated.
    pub(super) observed_usage_raw: Option<Value>,
    /// True only when the native usage counters have passed structural validation.
    pub(super) usage_verified: bool,
}

/// Provider-native usage is returned separately because client-facing token
/// names may differ and must never be used for provider billing.
#[derive(Debug)]
pub(super) struct ConvertedResponse {
    pub(super) body: Bytes,
    pub(super) native_usage: Map<String, Value>,
}

#[derive(Clone, Debug)]
pub(super) struct ResponseContext {
    model: String,
    instructions: Option<String>,
    max_output_tokens: Option<u64>,
    temperature: Option<Value>,
    top_p: Option<Value>,
    tools: Vec<Value>,
    tool_choice: Value,
    parallel_tool_calls: bool,
}

#[derive(Debug)]
pub(super) struct ConvertedRequest {
    pub(super) body: Bytes,
    pub(super) response_context: Option<ResponseContext>,
}

pub(super) fn convert_request(
    kind: AdapterKind,
    raw: &[u8],
) -> Result<ConvertedRequest, ConversionError> {
    let source: Value = serde_json::from_slice(raw).map_err(|_| error("$", "invalid JSON"))?;
    let output = match kind {
        AdapterKind::ResponsesToMessages => responses_request(&source, true)?,
        AdapterKind::ResponsesToChat => responses_request(&source, false)?,
        AdapterKind::MessagesToChat => messages_request(&source)?,
    };
    let response_context = match kind {
        AdapterKind::MessagesToChat => None,
        AdapterKind::ResponsesToMessages | AdapterKind::ResponsesToChat => {
            Some(ResponseContext::from_request(&source)?)
        }
    };
    Ok(ConvertedRequest {
        body: encode(&output)?,
        response_context,
    })
}

pub(super) fn convert_response(
    kind: AdapterKind,
    raw: &[u8],
    context: Option<&ResponseContext>,
) -> Result<ConvertedResponse, ConversionError> {
    let source: Value = serde_json::from_slice(raw).map_err(|_| error("$", "invalid JSON"))?;
    let observed_usage_raw = source.get("usage").cloned();
    let native_usage = required_object(field(&source, "usage", "$")?, "$.usage")
        .map_err(|mut failure| {
            failure.observed_usage_raw = observed_usage_raw.clone();
            failure
        })?
        .clone();
    let usage_verified = validate_native_usage(kind, &native_usage).is_ok();
    let output = validate_native_usage(kind, &native_usage)
        .and_then(|()| match kind {
            AdapterKind::ResponsesToMessages => messages_response(&source, true, context),
            AdapterKind::MessagesToChat => chat_response(&source, true, context),
            AdapterKind::ResponsesToChat => chat_response(&source, false, context),
        })
        .map_err(|mut failure| {
            failure.native_usage = Some(native_usage.clone());
            failure.observed_usage_raw = observed_usage_raw.clone();
            failure.usage_verified = usage_verified;
            failure
        })?;
    Ok(ConvertedResponse {
        body: encode(&output).map_err(|mut failure| {
            failure.native_usage = Some(native_usage.clone());
            failure.observed_usage_raw = observed_usage_raw.clone();
            failure.usage_verified = usage_verified;
            failure
        })?,
        native_usage,
    })
}

impl ResponseContext {
    fn from_request(source: &Value) -> Result<Self, ConversionError> {
        let fields = required_object(source, "$")?;
        let model = required_string(field(source, "model", "$")?, "$.model")?.to_owned();
        let instructions = optional_string(fields, "instructions", "$")?.map(str::to_owned);
        let max_output_tokens = fields
            .get("max_output_tokens")
            .map(|value| positive_u64(value, "$.max_output_tokens"))
            .transpose()?;
        let tools = fields
            .get("tools")
            .map(|value| {
                value
                    .as_array()
                    .ok_or_else(|| error("$.tools", "expected tools array"))
            })
            .transpose()?
            .cloned()
            .unwrap_or_default();
        let tool_choice = fields
            .get("tool_choice")
            .cloned()
            .unwrap_or_else(|| json!("auto"));
        let parallel_tool_calls = parallel_tool_calls_requested(fields)?;
        Ok(Self {
            model,
            instructions,
            max_output_tokens,
            temperature: fields.get("temperature").cloned(),
            top_p: fields.get("top_p").cloned(),
            tools,
            tool_choice,
            parallel_tool_calls,
        })
    }
}

fn responses_request(source: &Value, anthropic: bool) -> Result<Value, ConversionError> {
    let object = checked_object(
        source,
        "$",
        &[
            "model",
            "input",
            "instructions",
            "max_output_tokens",
            "temperature",
            "top_p",
            "tools",
            "tool_choice",
            "parallel_tool_calls",
            "stream",
        ],
    )?;
    let stream = stream_requested(object)?;
    let parallel_tool_calls = parallel_tool_calls_requested(object)?;
    let model = required_string(field(source, "model", "$")?, "$.model")?;
    let input = field(source, "input", "$")?;
    let mut messages = Vec::new();
    match input {
        Value::String(text) => messages.push(json!({"role":"user","content":text})),
        Value::Array(items) => {
            let mut outstanding_calls = HashSet::new();
            let mut previous_was_call = false;
            for (index, item) in items.iter().enumerate() {
                let path = format!("$.input[{index}]");
                let converted = response_input_item(item, &path, anthropic)?;
                let item_type = item
                    .get("type")
                    .and_then(Value::as_str)
                    .unwrap_or("message");
                match item_type {
                    "function_call" => {
                        if !previous_was_call && !outstanding_calls.is_empty() {
                            return Err(error(
                                path,
                                "tool results must precede the next assistant turn",
                            ));
                        }
                        let call_id = required_string(
                            field(item, "call_id", &path)?,
                            &format!("{path}.call_id"),
                        )?;
                        if !outstanding_calls.insert(call_id.to_owned()) {
                            return Err(error(
                                format!("{path}.call_id"),
                                "duplicate unresolved tool call",
                            ));
                        }
                        if previous_was_call {
                            let previous = messages
                                .last_mut()
                                .ok_or_else(|| error(&path, "missing assistant tool turn"))?;
                            if anthropic {
                                previous["content"]
                                    .as_array_mut()
                                    .ok_or_else(|| error(&path, "invalid assistant tool turn"))?
                                    .push(converted["content"][0].clone());
                            } else {
                                previous["tool_calls"]
                                    .as_array_mut()
                                    .ok_or_else(|| error(&path, "invalid assistant tool turn"))?
                                    .push(converted["tool_calls"][0].clone());
                            }
                        } else {
                            messages.push(converted);
                        }
                        previous_was_call = true;
                    }
                    "function_call_output" => {
                        let call_id = required_string(
                            field(item, "call_id", &path)?,
                            &format!("{path}.call_id"),
                        )?;
                        if !outstanding_calls.remove(call_id) {
                            return Err(error(
                                format!("{path}.call_id"),
                                "tool result has no unresolved call",
                            ));
                        }
                        messages.push(converted);
                        previous_was_call = false;
                    }
                    _ => {
                        if !outstanding_calls.is_empty() {
                            return Err(error(path, "tool results must precede the next message"));
                        }
                        messages.push(converted);
                        previous_was_call = false;
                    }
                }
            }
        }
        _ => return Err(error("$.input", "expected text or an array of input items")),
    }
    if messages.is_empty() {
        return Err(error("$.input", "input must not be empty"));
    }
    let instructions = optional_string(object, "instructions", "$")?;
    let mut output = Map::new();
    output.insert("model".into(), json!(model));
    if anthropic {
        let limit = positive_u64(
            field(source, "max_output_tokens", "$")?,
            "$.max_output_tokens",
        )?;
        output.insert("max_tokens".into(), json!(limit));
        if let Some(instructions) = instructions {
            output.insert("system".into(), json!(instructions));
        }
    } else {
        if let Some(instructions) = instructions {
            messages.insert(0, json!({"role":"system","content":instructions}));
        }
        if let Some(limit) = object.get("max_output_tokens") {
            output.insert(
                "max_completion_tokens".into(),
                json!(positive_u64(limit, "$.max_output_tokens")?),
            );
        }
    }
    output.insert("messages".into(), Value::Array(messages));
    copy_number(object, &mut output, "temperature", "$")?;
    copy_number(object, &mut output, "top_p", "$")?;
    if let Some(tools) = object.get("tools") {
        output.insert("tools".into(), convert_responses_tools(tools, anthropic)?);
    }
    if let Some(choice) = object.get("tool_choice") {
        output.insert(
            "tool_choice".into(),
            convert_responses_tool_choice(choice, anthropic)?,
        );
    }
    if anthropic {
        if !parallel_tool_calls {
            let choice = output
                .entry("tool_choice")
                .or_insert_with(|| json!({"type":"auto"}));
            if choice["type"] != "none" {
                choice["disable_parallel_tool_use"] = json!(true);
            }
        }
    } else {
        output.insert("parallel_tool_calls".into(), json!(parallel_tool_calls));
    }
    output.insert("stream".into(), json!(stream));
    if stream && !anthropic {
        output.insert("stream_options".into(), json!({"include_usage":true}));
    }
    Ok(Value::Object(output))
}

fn response_input_item(
    item: &Value,
    path: &str,
    anthropic: bool,
) -> Result<Value, ConversionError> {
    let object = required_object(item, path)?;
    match object
        .get("type")
        .and_then(Value::as_str)
        .unwrap_or("message")
    {
        "message" => {
            checked_keys(object, path, &["type", "role", "content", "id", "status"])?;
            check_replay_item_metadata(object, path)?;
            let role = required_string(field(item, "role", path)?, &format!("{path}.role"))?;
            if !matches!(role, "user" | "assistant") {
                return Err(error(format!("{path}.role"), "unsupported role"));
            }
            let content =
                response_input_content(field(item, "content", path)?, &format!("{path}.content"))?;
            Ok(json!({"role":role,"content":content}))
        }
        "function_call" => {
            checked_keys(
                object,
                path,
                &["type", "call_id", "name", "arguments", "id", "status"],
            )?;
            check_replay_item_metadata(object, path)?;
            let call_id =
                required_string(field(item, "call_id", path)?, &format!("{path}.call_id"))?;
            let name = required_string(field(item, "name", path)?, &format!("{path}.name"))?;
            let arguments = required_string(
                field(item, "arguments", path)?,
                &format!("{path}.arguments"),
            )?;
            let input: Value = serde_json::from_str(arguments).map_err(|_| {
                error(
                    format!("{path}.arguments"),
                    "arguments must be a JSON object",
                )
            })?;
            if !input.is_object() {
                return Err(error(
                    format!("{path}.arguments"),
                    "arguments must be a JSON object",
                ));
            }
            if anthropic {
                Ok(
                    json!({"role":"assistant","content":[{"type":"tool_use","id":call_id,"name":name,"input":input}]}),
                )
            } else {
                Ok(
                    json!({"role":"assistant","content":null,"tool_calls":[{"id":call_id,"type":"function","function":{"name":name,"arguments":arguments}}]}),
                )
            }
        }
        "function_call_output" => {
            checked_keys(object, path, &["type", "call_id", "output"])?;
            let call_id =
                required_string(field(item, "call_id", path)?, &format!("{path}.call_id"))?;
            let text = required_string(field(item, "output", path)?, &format!("{path}.output"))?;
            if anthropic {
                Ok(
                    json!({"role":"user","content":[{"type":"tool_result","tool_use_id":call_id,"content":text}]}),
                )
            } else {
                Ok(json!({"role":"tool","tool_call_id":call_id,"content":text}))
            }
        }
        _ => Err(error(
            format!("{path}.type"),
            "unsupported Responses input item",
        )),
    }
}

fn response_input_content(value: &Value, path: &str) -> Result<String, ConversionError> {
    if let Some(text) = value.as_str() {
        return Ok(text.into());
    }
    let items = value
        .as_array()
        .ok_or_else(|| error(path, "expected text or text parts"))?;
    if items.is_empty() {
        return Err(error(path, "content must not be empty"));
    }
    if items.len() != 1 {
        return Err(error(
            path,
            "multiple text parts cannot preserve block boundaries",
        ));
    }
    let mut text = String::new();
    for (index, item) in items.iter().enumerate() {
        let part = format!("{path}[{index}]");
        let object = checked_object(item, &part, &["type", "text", "annotations", "logprobs"])?;
        let kind = required_string(field(item, "type", &part)?, &format!("{part}.type"))?;
        if !matches!(kind, "input_text" | "output_text") {
            return Err(error(
                format!("{part}.type"),
                "only text parts are supported",
            ));
        }
        if let Some(annotations) = object.get("annotations")
            && !annotations.as_array().is_some_and(Vec::is_empty)
        {
            return Err(error(
                format!("{part}.annotations"),
                "annotations cannot be replayed",
            ));
        }
        if let Some(logprobs) = object.get("logprobs")
            && !logprobs.is_null()
            && !logprobs.as_array().is_some_and(Vec::is_empty)
        {
            return Err(error(
                format!("{part}.logprobs"),
                "logprobs cannot be replayed",
            ));
        }
        text.push_str(required_string(
            field(item, "text", &part)?,
            &format!("{part}.text"),
        )?);
    }
    Ok(text)
}

fn check_replay_item_metadata(
    fields: &Map<String, Value>,
    path: &str,
) -> Result<(), ConversionError> {
    if let Some(id) = fields.get("id") {
        required_string(id, &format!("{path}.id"))?;
    }
    if let Some(status) = fields.get("status")
        && status.as_str() != Some("completed")
    {
        return Err(error(
            format!("{path}.status"),
            "only completed output items can be replayed",
        ));
    }
    Ok(())
}

fn convert_responses_tools(value: &Value, anthropic: bool) -> Result<Value, ConversionError> {
    let tools = value
        .as_array()
        .ok_or_else(|| error("$.tools", "expected tools array"))?;
    let mut output = Vec::new();
    for (index, tool) in tools.iter().enumerate() {
        let path = format!("$.tools[{index}]");
        let object = checked_object(
            tool,
            &path,
            &["type", "name", "description", "parameters", "strict"],
        )?;
        if object.get("type").and_then(Value::as_str) != Some("function") {
            return Err(error(
                format!("{path}.type"),
                "only function tools are supported",
            ));
        }
        let name = required_string(field(tool, "name", &path)?, &format!("{path}.name"))?;
        let parameters = field(tool, "parameters", &path)?;
        if !parameters.is_object() {
            return Err(error(
                format!("{path}.parameters"),
                "expected JSON schema object",
            ));
        }
        if object.get("strict") != Some(&Value::Bool(false)) {
            return Err(error(
                format!("{path}.strict"),
                "explicit strict:false is required for portable function tools",
            ));
        }
        let description = optional_string(object, "description", &path)?;
        if anthropic {
            let mut item = json!({"name":name,"input_schema":parameters});
            if let Some(description) = description {
                item["description"] = json!(description);
            }
            output.push(item);
        } else {
            let mut function = json!({"name":name,"parameters":parameters});
            if let Some(description) = description {
                function["description"] = json!(description);
            }
            output.push(json!({"type":"function","function":function}));
        }
    }
    Ok(Value::Array(output))
}

fn convert_responses_tool_choice(value: &Value, anthropic: bool) -> Result<Value, ConversionError> {
    let choice = value
        .as_str()
        .ok_or_else(|| error("$.tool_choice", "only string tool_choice is supported"))?;
    match (choice, anthropic) {
        ("auto", true) => Ok(json!({"type":"auto"})),
        ("required", true) => Ok(json!({"type":"any"})),
        ("none", true) => Ok(json!({"type":"none"})),
        ("auto" | "required" | "none", false) => Ok(json!(choice)),
        _ => Err(error(
            "$.tool_choice",
            "tool_choice cannot be represented by target protocol",
        )),
    }
}

fn messages_request(source: &Value) -> Result<Value, ConversionError> {
    let object = checked_object(
        source,
        "$",
        &[
            "model",
            "system",
            "messages",
            "max_tokens",
            "temperature",
            "top_p",
            "stop_sequences",
            "tools",
            "tool_choice",
            "stream",
        ],
    )?;
    let stream = stream_requested(object)?;
    let model = required_string(field(source, "model", "$")?, "$.model")?;
    let max_tokens = positive_u64(field(source, "max_tokens", "$")?, "$.max_tokens")?;
    let items = field(source, "messages", "$")?
        .as_array()
        .ok_or_else(|| error("$.messages", "expected messages array"))?;
    if items.is_empty() {
        return Err(error("$.messages", "messages must not be empty"));
    }
    let mut messages = Vec::new();
    if let Some(system) = optional_string(object, "system", "$")? {
        messages.push(json!({"role":"system","content":system}));
    }
    for (index, item) in items.iter().enumerate() {
        messages.extend(anthropic_input_message(
            item,
            &format!("$.messages[{index}]"),
        )?);
    }
    let mut output = Map::new();
    output.insert("model".into(), json!(model));
    output.insert("messages".into(), Value::Array(messages));
    output.insert("max_completion_tokens".into(), json!(max_tokens));
    output.insert("stream".into(), json!(stream));
    if stream {
        output.insert("stream_options".into(), json!({"include_usage":true}));
    }
    copy_number(object, &mut output, "temperature", "$")?;
    copy_number(object, &mut output, "top_p", "$")?;
    if let Some(stop) = object.get("stop_sequences") {
        let values = stop
            .as_array()
            .ok_or_else(|| error("$.stop_sequences", "expected string array"))?;
        if values.iter().any(|value| value.as_str().is_none()) {
            return Err(error("$.stop_sequences", "expected string array"));
        }
        if !values.is_empty() {
            return Err(error(
                "$.stop_sequences",
                "Chat cannot report which stop sequence matched",
            ));
        }
    }
    if let Some(tools) = object.get("tools") {
        let tools = tools
            .as_array()
            .ok_or_else(|| error("$.tools", "expected tools array"))?;
        let mut mapped = Vec::new();
        for (index, tool) in tools.iter().enumerate() {
            let path = format!("$.tools[{index}]");
            let fields = checked_object(tool, &path, &["name", "description", "input_schema"])?;
            let name = required_string(field(tool, "name", &path)?, &format!("{path}.name"))?;
            let schema = field(tool, "input_schema", &path)?;
            if !schema.is_object() {
                return Err(error(
                    format!("{path}.input_schema"),
                    "expected JSON schema object",
                ));
            }
            let mut function = json!({"name":name,"parameters":schema});
            if let Some(description) = optional_string(fields, "description", &path)? {
                function["description"] = json!(description);
            }
            mapped.push(json!({"type":"function","function":function}));
        }
        output.insert("tools".into(), Value::Array(mapped));
    }
    if let Some(choice) = object.get("tool_choice") {
        let fields = checked_object(choice, "$.tool_choice", &["type", "name"])?;
        let kind = required_string(
            field(choice, "type", "$.tool_choice")?,
            "$.tool_choice.type",
        )?;
        let mapped = match kind {
            "auto" => json!("auto"),
            "any" => json!("required"),
            "none" => json!("none"),
            "tool" => {
                let name = required_string(
                    field(choice, "name", "$.tool_choice")?,
                    "$.tool_choice.name",
                )?;
                json!({"type":"function","function":{"name":name}})
            }
            _ => return Err(error("$.tool_choice.type", "unsupported tool_choice")),
        };
        if kind != "tool" && fields.contains_key("name") {
            return Err(error(
                "$.tool_choice.name",
                "name is only valid for tool choice",
            ));
        }
        output.insert("tool_choice".into(), mapped);
    }
    Ok(Value::Object(output))
}

fn anthropic_input_message(value: &Value, path: &str) -> Result<Vec<Value>, ConversionError> {
    checked_object(value, path, &["role", "content"])?;
    let role = required_string(field(value, "role", path)?, &format!("{path}.role"))?;
    if !matches!(role, "user" | "assistant") {
        return Err(error(format!("{path}.role"), "unsupported role"));
    }
    let content = field(value, "content", path)?;
    if let Some(text) = content.as_str() {
        return Ok(vec![json!({"role":role,"content":text})]);
    }
    let blocks = content
        .as_array()
        .ok_or_else(|| error(format!("{path}.content"), "expected text or content blocks"))?;
    if blocks.is_empty() {
        return Err(error(
            format!("{path}.content"),
            "content must not be empty",
        ));
    }
    let mut text = String::new();
    let mut tools = Vec::new();
    let mut results = Vec::new();
    for (index, block) in blocks.iter().enumerate() {
        let block_path = format!("{path}.content[{index}]");
        let fields = required_object(block, &block_path)?;
        match fields.get("type").and_then(Value::as_str) {
            Some("text") => {
                checked_keys(fields, &block_path, &["type", "text"])?;
                if !tools.is_empty() || !results.is_empty() {
                    return Err(error(
                        format!("{block_path}.type"),
                        "text after a tool block cannot preserve order",
                    ));
                }
                if !text.is_empty() {
                    return Err(error(
                        format!("{block_path}.type"),
                        "multiple text blocks cannot preserve boundaries",
                    ));
                }
                text.push_str(required_string(
                    field(block, "text", &block_path)?,
                    &format!("{block_path}.text"),
                )?);
            }
            Some("tool_use") if role == "assistant" => {
                checked_keys(fields, &block_path, &["type", "id", "name", "input"])?;
                let id = required_string(
                    field(block, "id", &block_path)?,
                    &format!("{block_path}.id"),
                )?;
                let name = required_string(
                    field(block, "name", &block_path)?,
                    &format!("{block_path}.name"),
                )?;
                let input = field(block, "input", &block_path)?;
                if !input.is_object() {
                    return Err(error(
                        format!("{block_path}.input"),
                        "tool input must be an object",
                    ));
                }
                tools.push(json!({"id":id,"type":"function","function":{"name":name,"arguments":input.to_string()}}));
            }
            Some("tool_result") if role == "user" => {
                if !text.is_empty() {
                    return Err(error(
                        format!("{block_path}.type"),
                        "mixed text and tool results cannot preserve order",
                    ));
                }
                checked_keys(fields, &block_path, &["type", "tool_use_id", "content"])?;
                let id = required_string(
                    field(block, "tool_use_id", &block_path)?,
                    &format!("{block_path}.tool_use_id"),
                )?;
                let result = required_string(
                    field(block, "content", &block_path)?,
                    &format!("{block_path}.content"),
                )?;
                results.push(json!({"role":"tool","tool_call_id":id,"content":result}));
            }
            _ => {
                return Err(error(
                    format!("{block_path}.type"),
                    "unsupported content block",
                ));
            }
        }
    }
    let mut output = Vec::new();
    if !text.is_empty() || !tools.is_empty() {
        let mut message =
            json!({"role":role,"content":if text.is_empty() { Value::Null } else { json!(text) }});
        if !tools.is_empty() {
            message["tool_calls"] = Value::Array(tools);
        }
        output.push(message);
    }
    output.extend(results);
    if output.is_empty() {
        return Err(error(
            format!("{path}.content"),
            "empty content cannot be represented",
        ));
    }
    Ok(output)
}

fn messages_response(
    source: &Value,
    responses: bool,
    context: Option<&ResponseContext>,
) -> Result<Value, ConversionError> {
    let fields = checked_object(
        source,
        "$",
        &[
            "id",
            "type",
            "role",
            "content",
            "model",
            "stop_reason",
            "stop_sequence",
            "stop_details",
            "container",
            "diagnostics",
            "usage",
        ],
    )?;
    check_null_metadata(fields, "$", &["stop_details", "container", "diagnostics"])?;
    if fields.get("type").and_then(Value::as_str) != Some("message")
        || fields.get("role").and_then(Value::as_str) != Some("assistant")
    {
        return Err(error("$", "expected Anthropic assistant message"));
    }
    if fields
        .get("stop_sequence")
        .is_some_and(|value| !value.is_null())
    {
        return Err(error("$.stop_sequence", "stop sequence is not portable"));
    }
    let id = required_string(field(source, "id", "$")?, "$.id")?;
    let model = required_string(field(source, "model", "$")?, "$.model")?;
    let usage = required_object(field(source, "usage", "$")?, "$.usage")?;
    let input_tokens = nonnegative_u64(
        field(&Value::Object(usage.clone()), "input_tokens", "$.usage")?,
        "$.usage.input_tokens",
    )?;
    let output_tokens = nonnegative_u64(
        field(&Value::Object(usage.clone()), "output_tokens", "$.usage")?,
        "$.usage.output_tokens",
    )?;
    let cache_write = optional_usage_count(usage, "cache_creation_input_tokens", "$.usage")?;
    let cached = optional_usage_count(usage, "cache_read_input_tokens", "$.usage")?;
    let input_total = checked_token_sum(&[input_tokens, cache_write, cached], "$.usage")?;
    let blocks = field(source, "content", "$")?
        .as_array()
        .ok_or_else(|| error("$.content", "expected content blocks"))?;
    let mut text = String::new();
    let mut calls = Vec::new();
    for (index, block) in blocks.iter().enumerate() {
        let path = format!("$.content[{index}]");
        let fields = required_object(block, &path)?;
        match fields.get("type").and_then(Value::as_str) {
            Some("text") => {
                checked_keys(fields, &path, &["type", "text", "citations"])?;
                check_null_metadata(fields, &path, &["citations"])?;
                if !calls.is_empty() {
                    return Err(error(
                        format!("{path}.type"),
                        "text after tool calls cannot preserve order",
                    ));
                }
                if !text.is_empty() {
                    return Err(error(
                        format!("{path}.type"),
                        "multiple text blocks cannot preserve boundaries",
                    ));
                }
                text.push_str(required_string(
                    field(block, "text", &path)?,
                    &format!("{path}.text"),
                )?);
            }
            Some("tool_use") => {
                checked_keys(fields, &path, &["type", "id", "name", "input"])?;
                let call_id = required_string(field(block, "id", &path)?, &format!("{path}.id"))?;
                let name = required_string(field(block, "name", &path)?, &format!("{path}.name"))?;
                let input = field(block, "input", &path)?;
                if !input.is_object() {
                    return Err(error(
                        format!("{path}.input"),
                        "tool input must be an object",
                    ));
                }
                calls.push((call_id.to_owned(), name.to_owned(), input.clone()));
            }
            _ => return Err(error(format!("{path}.type"), "unsupported content block")),
        }
    }
    let stop = required_string(field(source, "stop_reason", "$")?, "$.stop_reason")?;
    let finish = match stop {
        "end_turn" | "stop_sequence" => "stop",
        "max_tokens" => "length",
        "tool_use" => "tool_calls",
        _ => return Err(error("$.stop_reason", "unsupported stop reason")),
    };
    if (finish == "tool_calls") == calls.is_empty() || (text.is_empty() && calls.is_empty()) {
        return Err(error(
            "$.stop_reason",
            "response content and stop reason disagree",
        ));
    }
    if responses {
        let mut output = Vec::new();
        if !text.is_empty() {
            output.push(json!({"id":format!("msg_{id}"),"type":"message","status":"completed","role":"assistant","content":[response_output_text(&text)]}));
        }
        for (call_id, name, input) in calls {
            output.push(json!({"id":format!("fc_{call_id}"),"type":"function_call","status":"completed","call_id":call_id,"name":name,"arguments":input.to_string()}));
        }
        let status = if finish == "length" {
            "incomplete"
        } else {
            "completed"
        };
        let response_usage = response_usage(input_total, output_tokens, cached, cache_write, 0)?;
        let context = context.ok_or_else(|| error("$", "Responses request context is required"))?;
        let mut result = response_base(id, created_now(), status, output, response_usage, context);
        if finish == "length" {
            result["incomplete_details"] = json!({"reason":"max_output_tokens"});
        }
        Ok(result)
    } else {
        let tool_calls: Vec<_> = calls.into_iter().map(|(id,name,input)| json!({"id":id,"type":"function","function":{"name":name,"arguments":input.to_string()}})).collect();
        let mut message = json!({"role":"assistant","content":if text.is_empty() { Value::Null } else { json!(text) }});
        if !tool_calls.is_empty() {
            message["tool_calls"] = Value::Array(tool_calls);
        }
        Ok(
            json!({"id":id,"object":"chat.completion","created":created_now(),"model":model,"choices":[{"index":0,"message":message,"finish_reason":finish}],"usage":{"prompt_tokens":input_total,"completion_tokens":output_tokens,"total_tokens":checked_token_sum(&[input_total, output_tokens], "$.usage")?}}),
        )
    }
}

fn chat_response(
    source: &Value,
    anthropic: bool,
    context: Option<&ResponseContext>,
) -> Result<Value, ConversionError> {
    let fields = checked_object(
        source,
        "$",
        &[
            "id",
            "object",
            "model",
            "created",
            "choices",
            "usage",
            "system_fingerprint",
            "service_tier",
            "obfuscation",
        ],
    )?;
    check_chat_metadata(fields, "$")?;
    if fields.get("object").and_then(Value::as_str) != Some("chat.completion") {
        return Err(error("$.object", "expected Chat completion"));
    }
    let id = required_string(field(source, "id", "$")?, "$.id")?;
    let model = required_string(field(source, "model", "$")?, "$.model")?;
    let created = fields
        .get("created")
        .map(|value| nonnegative_u64(value, "$.created"))
        .transpose()?;
    let usage = required_object(field(source, "usage", "$")?, "$.usage")?;
    let prompt_tokens = nonnegative_u64(
        field(&Value::Object(usage.clone()), "prompt_tokens", "$.usage")?,
        "$.usage.prompt_tokens",
    )?;
    let completion_tokens = nonnegative_u64(
        field(
            &Value::Object(usage.clone()),
            "completion_tokens",
            "$.usage",
        )?,
        "$.usage.completion_tokens",
    )?;
    let total_tokens = nonnegative_u64(
        field(&Value::Object(usage.clone()), "total_tokens", "$.usage")?,
        "$.usage.total_tokens",
    )?;
    if total_tokens != prompt_tokens.saturating_add(completion_tokens) {
        return Err(error(
            "$.usage.total_tokens",
            "token total does not match input and output",
        ));
    }
    let cached = nested_usage_count(usage, "prompt_tokens_details", "cached_tokens")?;
    let cache_write = nested_usage_count(usage, "prompt_tokens_details", "cache_write_tokens")?;
    let reasoning = nested_usage_count(usage, "completion_tokens_details", "reasoning_tokens")?;
    let choices = field(source, "choices", "$")?
        .as_array()
        .ok_or_else(|| error("$.choices", "expected choices array"))?;
    if choices.len() != 1 {
        return Err(error("$.choices", "exactly one choice is required"));
    }
    let choice = &choices[0];
    let choice_fields = checked_object(
        choice,
        "$.choices[0]",
        &["index", "message", "finish_reason", "logprobs"],
    )?;
    if choice_fields.get("index").and_then(Value::as_u64) != Some(0) {
        return Err(error("$.choices[0].index", "only choice zero is supported"));
    }
    if choice_fields
        .get("logprobs")
        .is_some_and(|value| !value.is_null())
    {
        return Err(error(
            "$.choices[0].logprobs",
            "logprobs cannot be represented",
        ));
    }
    let message = field(choice, "message", "$.choices[0]")?;
    let message_fields = checked_object(
        message,
        "$.choices[0].message",
        &["role", "content", "tool_calls", "refusal"],
    )?;
    if message_fields
        .get("refusal")
        .is_some_and(|value| !value.is_null())
    {
        return Err(error(
            "$.choices[0].message.refusal",
            "refusal content cannot be represented",
        ));
    }
    if message_fields.get("role").and_then(Value::as_str) != Some("assistant") {
        return Err(error(
            "$.choices[0].message.role",
            "only assistant messages are supported",
        ));
    }
    let text = match message_fields.get("content") {
        Some(Value::String(text)) if !text.is_empty() => Some(text.as_str()),
        Some(Value::Null) | None => None,
        _ => {
            return Err(error(
                "$.choices[0].message.content",
                "expected text or null",
            ));
        }
    };
    let mut calls = Vec::new();
    if let Some(raw) = message_fields.get("tool_calls") {
        let tools = raw.as_array().ok_or_else(|| {
            error(
                "$.choices[0].message.tool_calls",
                "expected tool calls array",
            )
        })?;
        for (index, tool) in tools.iter().enumerate() {
            let path = format!("$.choices[0].message.tool_calls[{index}]");
            let fields = checked_object(tool, &path, &["id", "type", "function"])?;
            if fields.get("type").and_then(Value::as_str) != Some("function") {
                return Err(error(
                    format!("{path}.type"),
                    "only function calls are supported",
                ));
            }
            let call_id = required_string(field(tool, "id", &path)?, &format!("{path}.id"))?;
            let function = checked_object(
                field(tool, "function", &path)?,
                &format!("{path}.function"),
                &["name", "arguments"],
            )?;
            let name = required_string(
                function.get("name").ok_or_else(|| {
                    error(format!("{path}.function.name"), "required field is missing")
                })?,
                &format!("{path}.function.name"),
            )?;
            let arguments = required_string(
                function.get("arguments").ok_or_else(|| {
                    error(
                        format!("{path}.function.arguments"),
                        "required field is missing",
                    )
                })?,
                &format!("{path}.function.arguments"),
            )?;
            let parsed: Value = serde_json::from_str(arguments).map_err(|_| {
                error(
                    format!("{path}.function.arguments"),
                    "arguments must be a JSON object",
                )
            })?;
            if !parsed.is_object() {
                return Err(error(
                    format!("{path}.function.arguments"),
                    "arguments must be a JSON object",
                ));
            }
            calls.push((
                call_id.to_owned(),
                name.to_owned(),
                arguments.to_owned(),
                parsed,
            ));
        }
    }
    let reason = required_string(
        field(choice, "finish_reason", "$.choices[0]")?,
        "$.choices[0].finish_reason",
    )?;
    if !matches!(reason, "stop" | "length" | "tool_calls")
        || (reason == "tool_calls") == calls.is_empty()
    {
        return Err(error(
            "$.choices[0].finish_reason",
            "unsupported or inconsistent finish reason",
        ));
    }
    if text.is_none() && calls.is_empty() {
        return Err(error(
            "$.choices[0].message",
            "empty output cannot be represented",
        ));
    }
    if anthropic {
        let mut blocks = Vec::new();
        if let Some(text) = text {
            blocks.push(json!({"type":"text","text":text}));
        }
        for (id, name, _, input) in calls {
            blocks.push(json!({"type":"tool_use","id":id,"name":name,"input":input}));
        }
        let stop_reason = match reason {
            "stop" => "end_turn",
            "length" => "max_tokens",
            "tool_calls" => "tool_use",
            _ => unreachable!(),
        };
        let client_usage = messages_usage(prompt_tokens, completion_tokens, usage)?;
        Ok(
            json!({"id":id,"type":"message","role":"assistant","model":model,"content":blocks,"stop_reason":stop_reason,"stop_sequence":null,"usage":client_usage}),
        )
    } else {
        let mut output = Vec::new();
        if let Some(text) = text {
            output.push(json!({"id":format!("msg_{id}"),"type":"message","status":"completed","role":"assistant","content":[response_output_text(text)]}));
        }
        for (call_id, name, arguments, _) in calls {
            output.push(
                json!({"id":format!("fc_{call_id}"),"type":"function_call","status":"completed","call_id":call_id,"name":name,"arguments":arguments}),
            );
        }
        let status = if reason == "length" {
            "incomplete"
        } else {
            "completed"
        };
        let response_usage = response_usage(
            prompt_tokens,
            completion_tokens,
            cached,
            cache_write,
            reasoning,
        )?;
        let context = context.ok_or_else(|| error("$", "Responses request context is required"))?;
        let mut result = response_base(
            id,
            created.unwrap_or_else(created_now),
            status,
            output,
            response_usage,
            context,
        );
        if let Some(tier) = fields.get("service_tier").filter(|value| !value.is_null()) {
            result["service_tier"] = tier.clone();
        }
        if reason == "length" {
            result["incomplete_details"] = json!({"reason":"max_output_tokens"});
        }
        Ok(result)
    }
}

fn checked_object<'a>(
    value: &'a Value,
    path: &str,
    allowed: &[&str],
) -> Result<&'a Map<String, Value>, ConversionError> {
    let fields = required_object(value, path)?;
    checked_keys(fields, path, allowed)?;
    Ok(fields)
}

fn check_chat_metadata(fields: &Map<String, Value>, path: &str) -> Result<(), ConversionError> {
    for name in ["system_fingerprint", "service_tier", "obfuscation"] {
        if let Some(value) = fields.get(name)
            && !value.is_null()
            && value.as_str().is_none()
        {
            return Err(error(format!("{path}.{name}"), "expected string or null"));
        }
    }
    Ok(())
}

fn required_object<'a>(
    value: &'a Value,
    path: &str,
) -> Result<&'a Map<String, Value>, ConversionError> {
    value
        .as_object()
        .ok_or_else(|| error(path, "expected object"))
}

fn checked_keys(
    fields: &Map<String, Value>,
    path: &str,
    allowed: &[&str],
) -> Result<(), ConversionError> {
    if let Some(key) = fields.keys().find(|key| !allowed.contains(&key.as_str())) {
        return Err(error(
            format!("{path}.{key}"),
            "field cannot be represented by target protocol",
        ));
    }
    Ok(())
}

fn check_null_metadata(
    fields: &Map<String, Value>,
    path: &str,
    names: &[&str],
) -> Result<(), ConversionError> {
    for name in names {
        if fields.get(*name).is_some_and(|value| !value.is_null()) {
            return Err(error(
                format!("{path}.{name}"),
                "field cannot be represented by target protocol",
            ));
        }
    }
    Ok(())
}

fn field<'a>(value: &'a Value, name: &str, path: &str) -> Result<&'a Value, ConversionError> {
    value
        .get(name)
        .ok_or_else(|| error(format!("{path}.{name}"), "required field is missing"))
}

fn required_string<'a>(value: &'a Value, path: &str) -> Result<&'a str, ConversionError> {
    value
        .as_str()
        .filter(|text| !text.is_empty())
        .ok_or_else(|| error(path, "expected non-empty string"))
}

fn optional_string<'a>(
    fields: &'a Map<String, Value>,
    name: &str,
    path: &str,
) -> Result<Option<&'a str>, ConversionError> {
    match fields.get(name) {
        None => Ok(None),
        Some(value) => required_string(value, &format!("{path}.{name}")).map(Some),
    }
}

fn positive_u64(value: &Value, path: &str) -> Result<u64, ConversionError> {
    value
        .as_u64()
        .filter(|number| *number > 0)
        .ok_or_else(|| error(path, "expected positive integer"))
}

fn nonnegative_u64(value: &Value, path: &str) -> Result<u64, ConversionError> {
    value
        .as_u64()
        .ok_or_else(|| error(path, "expected non-negative integer"))
}

fn optional_usage_count(
    usage: &Map<String, Value>,
    name: &str,
    path: &str,
) -> Result<u64, ConversionError> {
    match usage.get(name) {
        None | Some(Value::Null) => Ok(0),
        Some(value) => nonnegative_u64(value, &format!("{path}.{name}")),
    }
}

fn nested_usage_count(
    usage: &Map<String, Value>,
    details_name: &str,
    name: &str,
) -> Result<u64, ConversionError> {
    match usage.get(details_name) {
        None | Some(Value::Null) => Ok(0),
        Some(value) => {
            let details = required_object(value, &format!("$.usage.{details_name}"))?;
            optional_usage_count(details, name, &format!("$.usage.{details_name}"))
        }
    }
}

// Chat counts reads and writes within prompt_tokens; Messages reports three
// disjoint input buckets. Cache-write TTL cannot be inferred across providers.
fn messages_usage(
    input: u64,
    output: u64,
    usage: &Map<String, Value>,
) -> Result<Value, ConversionError> {
    let details = match usage.get("prompt_tokens_details") {
        None | Some(Value::Null) => None,
        Some(value) => Some(required_object(value, "$.usage.prompt_tokens_details")?),
    };
    let count = |name: &str| match details.and_then(|fields| fields.get(name)) {
        None => Ok(0),
        Some(value) => nonnegative_u64(value, &format!("$.usage.prompt_tokens_details.{name}")),
    };
    let read = count("cached_tokens")?;
    let write = count("cache_write_tokens")?;
    let ordinary = input
        .checked_sub(read)
        .and_then(|remaining| remaining.checked_sub(write))
        .ok_or_else(|| {
            error(
                "$.usage.prompt_tokens_details",
                "cache read and write exceed prompt tokens",
            )
        })?;
    Ok(json!({"input_tokens":ordinary,"output_tokens":output,
        "cache_read_input_tokens":read,"cache_creation_input_tokens":write,"cache_creation":null}))
}

fn validate_native_usage(
    kind: AdapterKind,
    usage: &Map<String, Value>,
) -> Result<(), ConversionError> {
    settlement::validate_settlement_usage(kind, usage)?;
    let value = Value::Object(usage.clone());
    match kind {
        AdapterKind::ResponsesToMessages => {
            nonnegative_u64(
                field(&value, "input_tokens", "$.usage")?,
                "$.usage.input_tokens",
            )?;
            nonnegative_u64(
                field(&value, "output_tokens", "$.usage")?,
                "$.usage.output_tokens",
            )?;
            optional_usage_count(usage, "cache_read_input_tokens", "$.usage")?;
            optional_usage_count(usage, "cache_creation_input_tokens", "$.usage")?;
        }
        AdapterKind::ResponsesToChat | AdapterKind::MessagesToChat => {
            let prompt = nonnegative_u64(
                field(&value, "prompt_tokens", "$.usage")?,
                "$.usage.prompt_tokens",
            )?;
            let completion = nonnegative_u64(
                field(&value, "completion_tokens", "$.usage")?,
                "$.usage.completion_tokens",
            )?;
            let total = nonnegative_u64(
                field(&value, "total_tokens", "$.usage")?,
                "$.usage.total_tokens",
            )?;
            if checked_token_sum(&[prompt, completion], "$.usage")? != total {
                return Err(error(
                    "$.usage.total_tokens",
                    "token total does not match input and output",
                ));
            }
            nested_usage_count(usage, "prompt_tokens_details", "cached_tokens")?;
            nested_usage_count(usage, "prompt_tokens_details", "cache_write_tokens")?;
            nested_usage_count(usage, "completion_tokens_details", "reasoning_tokens")?;
        }
    }
    Ok(())
}

fn checked_token_sum(tokens: &[u64], path: &str) -> Result<u64, ConversionError> {
    tokens.iter().try_fold(0u64, |sum, token| {
        sum.checked_add(*token)
            .ok_or_else(|| error(path, "token total overflows"))
    })
}

fn response_output_text(text: &str) -> Value {
    json!({"type":"output_text","text":text,"annotations":[],"logprobs":[]})
}

fn response_usage(
    input: u64,
    output: u64,
    cached: u64,
    cache_write: u64,
    reasoning: u64,
) -> Result<Value, ConversionError> {
    let total = checked_token_sum(&[input, output], "$.usage")?;
    Ok(
        json!({"input_tokens":input,"input_tokens_details":{"cached_tokens":cached,"cache_write_tokens":cache_write},"output_tokens":output,"output_tokens_details":{"reasoning_tokens":reasoning},"total_tokens":total}),
    )
}

fn response_base(
    id: &str,
    created_at: u64,
    status: &str,
    output: Vec<Value>,
    usage: Value,
    context: &ResponseContext,
) -> Value {
    let mut response = json!({"id":id,"object":"response","created_at":created_at,"model":context.model,"status":status,"output":output,"parallel_tool_calls":context.parallel_tool_calls,"tool_choice":context.tool_choice,"tools":context.tools,"instructions":context.instructions,"max_output_tokens":context.max_output_tokens,"temperature":context.temperature,"top_p":context.top_p,"usage":usage});
    if status == "completed" {
        response["completed_at"] = json!(created_now().max(created_at));
    }
    response
}

fn copy_number(
    source: &Map<String, Value>,
    target: &mut Map<String, Value>,
    name: &str,
    path: &str,
) -> Result<(), ConversionError> {
    if let Some(value) = source.get(name) {
        if !value.is_number() {
            return Err(error(format!("{path}.{name}"), "expected number"));
        }
        target.insert(name.into(), value.clone());
    }
    Ok(())
}

fn stream_requested(fields: &Map<String, Value>) -> Result<bool, ConversionError> {
    match fields.get("stream") {
        None | Some(Value::Bool(false)) => Ok(false),
        Some(Value::Bool(true)) => Ok(true),
        _ => Err(error("$.stream", "expected boolean")),
    }
}

fn parallel_tool_calls_requested(fields: &Map<String, Value>) -> Result<bool, ConversionError> {
    match fields.get("parallel_tool_calls") {
        None | Some(Value::Bool(true)) => Ok(true),
        Some(Value::Bool(false)) => Ok(false),
        _ => Err(error("$.parallel_tool_calls", "expected boolean")),
    }
}

fn encode(value: &Value) -> Result<Bytes, ConversionError> {
    serde_json::to_vec(value)
        .map(Bytes::from)
        .map_err(|_| error("$", "cannot encode converted JSON"))
}

fn error(path: impl Into<String>, reason: &'static str) -> ConversionError {
    ConversionError {
        path: path.into(),
        reason,
        native_usage: None,
        observed_usage_raw: None,
        usage_verified: false,
    }
}

fn created_now() -> u64 {
    std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map_or(0, |duration| duration.as_secs())
}

#[cfg(test)]
mod stream_tests;
#[cfg(test)]
mod tests;
