use super::{
    ConversionError, ResponseContext, checked_object, error, field, messages_usage,
    nonnegative_u64, required_object, required_string,
};
use serde_json::{Value, json};
use std::collections::HashSet;

pub(super) fn tool_request(chat: &Value) -> Result<Value, ConversionError> {
    let tools = chat["tools"]
        .as_array()
        .filter(|v| !v.is_empty())
        .ok_or_else(|| error("$.tools", "expected function tools"))?;
    let effort = required_string(&chat["reasoning_effort"], "$.output_config.effort")?;
    let tools: Vec<_> = tools
        .iter()
        .map(|tool| {
            let mut function = tool["function"].clone();
            function["type"] = json!("function");
            function["strict"] = json!(false);
            function
        })
        .collect();
    let mut input = Vec::new();
    for message in chat["messages"].as_array().into_iter().flatten() {
        if message["role"] == "tool" {
            input.push(json!({"type":"function_call_output","call_id":message["tool_call_id"],"output":message["content"]}));
            continue;
        }
        if !message["content"].is_null() {
            input.push(json!({"role":message["role"],"content":message["content"]}));
        }
        for call in message["tool_calls"].as_array().into_iter().flatten() {
            input.push(json!({"type":"function_call","call_id":call["id"],"name":call["function"]["name"],"arguments":call["function"]["arguments"]}));
        }
    }
    let mut body = json!({
        "model":chat["model"], "stream":chat["stream"], "store":false,
        "max_output_tokens":chat["max_completion_tokens"], "input":input,
        "reasoning":{"effort":effort}, "tools":tools,
    });
    for key in ["parallel_tool_calls", "temperature", "top_p"] {
        if let Some(value) = chat.get(key) {
            body[key] = value.clone();
        }
    }
    if let Some(choice) = chat.get("tool_choice") {
        body["tool_choice"] = if choice.is_object() {
            json!({"type":"function","name":choice["function"]["name"]})
        } else {
            choice.clone()
        };
    }
    if let Some(format) = chat.pointer("/response_format/json_schema") {
        let mut format = format.clone();
        format["type"] = json!("json_schema");
        body["text"] = json!({"format":format});
    }
    Ok(body)
}

fn empty(value: &Value) -> bool {
    value.is_null() || value.as_array().is_some_and(Vec::is_empty)
}

pub(super) fn check_reasoning_metadata(item: &Value, path: &str) -> Result<(), ConversionError> {
    checked_object(
        item,
        path,
        &[
            "type",
            "id",
            "status",
            "summary",
            "content",
            "encrypted_content",
        ],
    )?;
    if !empty(&item["summary"])
        || !empty(&item["content"])
        || !(item["encrypted_content"].is_null()
            || item["encrypted_content"]
                .as_str()
                .is_some_and(|opaque| opaque.len() <= 1 << 20))
    {
        return Err(error(path, "reasoning cannot be represented"));
    }
    Ok(())
}

fn message_text(item: &Value, path: &str) -> Result<String, ConversionError> {
    checked_object(
        item,
        path,
        &["id", "type", "status", "role", "content", "phase"],
    )?;
    if item["role"] != "assistant" || item["status"] != "completed" {
        return Err(error(path, "expected a completed assistant message"));
    }
    let content = item["content"]
        .as_array()
        .filter(|v| !v.is_empty())
        .ok_or_else(|| error(path, "expected message content"))?;
    let mut text = String::new();
    for block in content {
        checked_object(block, path, &["type", "text", "annotations", "logprobs"])?;
        if block["type"] != "output_text"
            || !empty(&block["annotations"])
            || !empty(&block["logprobs"])
        {
            return Err(error(path, "only unannotated text can be represented"));
        }
        text.push_str(required_string(&block["text"], path)?);
    }
    Ok(text)
}

pub(super) fn responses_as_messages(
    source: &Value,
    context: Option<&ResponseContext>,
) -> Result<Value, ConversionError> {
    let context = context
        .filter(|c| c.messages_options)
        .ok_or_else(|| error("$", "expected Messages request context"))?;
    if source["object"] != "response"
        || source["status"] != "completed"
        || !source["error"].is_null()
        || !source["incomplete_details"].is_null()
    {
        return Err(error("$.status", "expected a complete response"));
    }
    let id = required_string(&source["id"], "$.id")?;
    let model = required_string(&source["model"], "$.model")?;
    let output = source["output"]
        .as_array()
        .ok_or_else(|| error("$.output", "expected response output"))?;
    let mut blocks = Vec::new();
    let mut text = String::new();
    let mut ids = HashSet::new();
    for (index, item) in output.iter().enumerate() {
        let path = format!("$.output[{index}]");
        match item["type"].as_str() {
            Some("reasoning") => {
                check_reasoning_metadata(item, &path)?;
            }
            Some("message") if ids.is_empty() => {
                let part = message_text(item, &path)?;
                text.push_str(&part);
                blocks.push(json!({"type":"text","text":part}));
            }
            Some("function_call") if item["status"] == "completed" => {
                checked_object(
                    item,
                    &path,
                    &["id", "type", "status", "call_id", "name", "arguments"],
                )?;
                let call_id = required_string(&item["call_id"], &path)?;
                let name = required_string(&item["name"], &path)?;
                let count = ids.len();
                context.check_tool(call_id, name, !ids.insert(call_id), count)?;
                let arguments = required_string(&item["arguments"], &path)?;
                let input = super::strict_json(arguments.as_bytes())
                    .ok()
                    .filter(Value::is_object)
                    .ok_or_else(|| error(path, "expected function arguments object"))?;
                blocks.push(json!({"type":"tool_use","id":call_id,"name":name,"input":input}));
            }
            _ => return Err(error(path, "unsupported or out-of-order response item")),
        }
    }
    if blocks.is_empty() {
        return Err(error("$.output", "missing visible response output"));
    }
    let (reason, stop) = if ids.is_empty() {
        ("stop", "end_turn")
    } else {
        ("tool_calls", "tool_use")
    };
    context.check_answer(&text, reason)?;
    let usage = required_object(field(source, "usage", "$")?, "$.usage")?;
    let input = nonnegative_u64(&source["usage"]["input_tokens"], "$.usage.input_tokens")?;
    let output = nonnegative_u64(&source["usage"]["output_tokens"], "$.usage.output_tokens")?;
    let client_usage = messages_usage(input, output, usage)?;
    Ok(
        json!({"id":id,"type":"message","role":"assistant","model":model,"content":blocks,
        "stop_reason":stop,"stop_sequence":null,"usage":client_usage}),
    )
}
