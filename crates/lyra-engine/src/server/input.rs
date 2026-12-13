//! Project public conversations into routing text; the final model still receives the complete native request.
use super::wire::*;
use serde_json::{Value, json};

pub(super) fn normalize(root: &Value, protocol: &str) -> Result<(String, String), &'static str> {
    let ext = &root["lyra"];
    if !ext.is_null()
        && !keys(
            ext,
            &[
                "preset",
                "effort",
                "hard_cost_cap_usd",
                "session_id",
                "turn_id",
                "parent_turn_id",
            ],
        )
    {
        return Err("lyra");
    }
    let preset = match text(ext, "preset") {
        "" => "auto",
        value => value,
    };
    if !["fast", "budget", "auto", "quality", "research"].contains(&preset) {
        return Err("preset");
    }
    let mut lines = Vec::new();
    if let Some(system) = root.get("system") {
        lines.push(format!("system: {}", blocks(system, protocol, false)?));
    }
    let key = if protocol == "openai_responses" {
        "input"
    } else {
        "messages"
    };
    if protocol == "openai_responses" {
        if let Some(instructions) = root.get("instructions").filter(|v| !v.is_null()) {
            let value = instructions.as_str().ok_or("instructions")?;
            if !value.trim().is_empty() {
                lines.push(format!("system: {value}"));
            }
        }
        if let Some(input) = root[key].as_str().filter(|v| !v.trim().is_empty()) {
            let value = if lines.is_empty() {
                input.to_owned()
            } else {
                lines.push(format!("user: {input}"));
                lines.join("\n")
            };
            return Ok((value, preset.into()));
        }
    }
    let messages = root[key]
        .as_array()
        .filter(|v| !v.is_empty())
        .ok_or("input")?;
    for message in messages {
        append_message(&mut lines, message, protocol)?;
    }
    if lines.is_empty() {
        return Err("input");
    }
    Ok((lines.join("\n"), preset.into()))
}
fn append_message(
    lines: &mut Vec<String>,
    message: &Value,
    protocol: &str,
) -> Result<(), &'static str> {
    let typ = text(message, "type");
    if protocol == "openai_responses" && !typ.is_empty() && typ != "message" {
        lines.push(response_item(message)?);
        return Ok(());
    }
    let role = text(message, "role");
    if role.is_empty() {
        return Err("role");
    }
    if let Some(calls) = message.get("tool_calls") {
        for call in calls.as_array().ok_or("tool calls")? {
            let name = text(&call["function"], "name");
            if name.is_empty() {
                return Err("tool call");
            }
            lines.push(format!(
                "assistant tool {name}: {}",
                text(&call["function"], "arguments")
            ));
        }
        if message["content"].is_null() {
            return Ok(());
        }
    }
    lines.push(format!(
        "{role}: {}",
        blocks(&message["content"], protocol, role == "assistant")?
    ));
    Ok(())
}
fn response_item(message: &Value) -> Result<String, &'static str> {
    match text(message, "type") {
        "function_call" | "custom_tool_call" => {
            let name = text(message, "name");
            let field = if text(message, "type") == "custom_tool_call" {
                "input"
            } else {
                "arguments"
            };
            let args = text(message, field);
            if name.is_empty() || args.is_empty() {
                return Err("tool call");
            }
            Ok(format!("assistant tool {name}: {args}"))
        }
        "function_call_output" | "custom_tool_call_output" => {
            let output = blocks(&message["output"], "openai_responses", false)?;
            Ok(format!("tool: {output}"))
        }
        "reasoning" => Ok("assistant: [reasoning history retained by final model]".into()),
        _ => Err("item type"),
    }
}
fn go_display(value: &Value) -> String {
    match value {
        Value::Object(values) => format!(
            "map[{}]",
            values
                .iter()
                .map(|(k, v)| format!("{k}:{}", go_display(v)))
                .collect::<Vec<_>>()
                .join(" ")
        ),
        Value::Array(values) => format!(
            "[{}]",
            values.iter().map(go_display).collect::<Vec<_>>().join(" ")
        ),
        Value::String(value) => value.clone(),
        Value::Null => "<nil>".into(),
        _ => value.to_string(),
    }
}
fn blocks(value: &Value, protocol: &str, assistant: bool) -> Result<String, &'static str> {
    if let Some(value) = value.as_str() {
        return Ok(value.into());
    }
    let mut out = Vec::new();
    for block in value.as_array().ok_or("content")? {
        let typ = text(block, "type");
        let content = if typ == "text"
            || protocol == "openai_responses" && matches!(typ, "input_text" | "output_text")
        {
            text(block, "text").to_owned()
        } else if protocol == "anthropic_messages" {
            match (typ, assistant) {
                ("tool_use", true) => format!(
                    "tool {}: {}",
                    text(block, "name"),
                    go_display(&block["input"])
                ),
                ("tool_result", false) => match block.get("content") {
                    Some(content) => format!("tool result: {}", blocks(content, protocol, false)?),
                    None => "tool result:".into(),
                },
                ("thinking" | "redacted_thinking", true) => {
                    "[thinking history retained by final model]".into()
                }
                _ => return Err("content block"),
            }
        } else {
            return Err("content block");
        };
        out.push(content);
    }
    Ok(out.join("\n"))
}
pub(super) fn take_search(root: &mut Value, protocol: &str) -> Result<bool, &'static str> {
    let Some(tools) = root.get("tools") else {
        return Ok(false);
    };
    let tools = tools.as_array().filter(|v| v.len() <= 128).ok_or("tools")?;
    let managed = tools.iter().filter(|v| managed_tool(v, protocol)).count();
    if managed == 0 {
        return Ok(false);
    }
    if managed > 1 || tools.len() != 1 {
        return Err("mixed web search tools");
    }
    if root.get("tool_choice").is_some_and(|v| v != "auto") {
        return Err("web search tool choice");
    }
    if let Some(root) = root.as_object_mut() {
        root.remove("tools");
        root.remove("tool_choice");
    }
    Ok(true)
}
fn managed_tool(tool: &Value, protocol: &str) -> bool {
    let (body, schema) = match protocol {
        "openai_chat_completions" if text(tool, "type") == "function" => {
            (&tool["function"], "parameters")
        }
        "openai_responses" if text(tool, "type") == "function" => (tool, "parameters"),
        "anthropic_messages" => (tool, "input_schema"),
        _ => return false,
    };
    text(body, "name") == "web_search"
        && text(body, "description") == "Search the public web for current information."
        && body[schema]
            == json!({"type":"object","properties":{"query":{"type":"string","minLength":1}},"required":["query"],"additionalProperties":false})
}
pub(super) fn output_limit(root: &Value) -> i64 {
    let mut values = Vec::new();
    for key in [
        "max_tokens",
        "max_completion_tokens",
        "max_output_tokens",
        "maxOutputTokens",
    ] {
        values.push(number(root, key));
    }
    for key in ["generationConfig", "generation_config"] {
        for inner in ["maxOutputTokens", "max_output_tokens"] {
            values.push(number(&root[key], inner));
        }
    }
    values.into_iter().max().unwrap_or_default().max(0)
}
