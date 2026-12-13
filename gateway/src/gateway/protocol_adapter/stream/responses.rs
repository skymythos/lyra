use serde_json::{Value, json};
use std::collections::BTreeMap;

use super::super::{responses_as_messages, strict_json};
use super::{
    AdapterKind, ConversionError, MAX_ACCUMULATED_OUTPUT_BYTES, MAX_ITEM_ID_BYTES, MAX_MODEL_BYTES,
    MAX_OUTPUT_BLOCKS, MAX_TOOL_NAME_BYTES, ResponseContext, bounded_model, bounded_string, emit,
    error, validate_native_usage,
};

const MAX_STREAM_BYTES: usize = 64 << 20;
const MAX_STREAM_EVENTS: usize = 262_144;

#[cfg(test)]
#[path = "responses_tests.rs"]
mod tests;

#[derive(Default)]
pub(super) struct ResponsesState {
    id: String,
    pub(super) model: String,
    pub(super) public_model: Option<String>,
    items: BTreeMap<usize, String>,
    completed_tools: BTreeMap<usize, CompletedTool>,
    completed_tool_bytes: usize,
    sequence: Option<u64>,
    event_count: usize,
    stream_bytes: usize,
    delta_bytes: usize,
    created: bool,
}

struct CompletedTool {
    id: String,
    call_id: String,
    name: String,
    arguments: String,
}

impl ResponsesState {
    pub(super) fn process(
        &mut self,
        context: Option<&ResponseContext>,
        event: Option<&str>,
        data: &[u8],
        output: &mut Vec<u8>,
    ) -> Result<bool, ConversionError> {
        self.event_count = self.event_count.saturating_add(1);
        self.stream_bytes = self.stream_bytes.saturating_add(data.len());
        if self.event_count > MAX_STREAM_EVENTS || self.stream_bytes > MAX_STREAM_BYTES {
            return Err(error("$", "Responses stream exceeds size limit"));
        }
        let frame = strict_json(data)?;
        let object = frame
            .as_object()
            .ok_or_else(|| error("$", "expected event object"))?;
        let kind = object
            .get("type")
            .and_then(Value::as_str)
            .ok_or_else(|| error("$.type", "event type is required"))?;
        if event.is_some_and(|event| event != kind) {
            return Err(error("$.type", "event and payload type disagree"));
        }
        if let Some(sequence) = object.get("sequence_number") {
            let number = sequence
                .as_u64()
                .ok_or_else(|| error("$.sequence_number", "expected non-negative sequence"))?;
            if self.sequence.is_some_and(|last| number <= last) {
                return Err(error(
                    "$.sequence_number",
                    "event sequence did not increase",
                ));
            }
            self.sequence = Some(number);
        }
        if let Some(value) = object.get("response_id") {
            let id = bounded_string(value, "$.response_id", MAX_ITEM_ID_BYTES)?;
            self.bind_id(id)?;
        }
        if let Some(delta) = object.get("delta") {
            let delta = delta
                .as_str()
                .ok_or_else(|| error("$.delta", "expected string delta"))?;
            self.delta_bytes = self.delta_bytes.saturating_add(delta.len());
            if self.delta_bytes > MAX_ACCUMULATED_OUTPUT_BYTES {
                return Err(error("$.delta", "stream output exceeds size limit"));
            }
        }
        self.check_item(object)?;
        if let Some(item) = object.get("item") {
            if item["type"] == "reasoning" {
                super::super::responses::check_reasoning_metadata(item, "$.item")?;
            }
            if item["type"] == "refusal" {
                return Err(error("$.item", "refusal cannot be represented"));
            }
        }
        if kind == "response.output_item.done"
            && object
                .get("item")
                .and_then(|item| item.get("type"))
                .and_then(Value::as_str)
                == Some("function_call")
        {
            self.record_completed_tool(object)?;
        }
        match kind {
            "response.created" | "response.in_progress" | "response.queued" => {
                if kind == "response.created" {
                    if self.created {
                        return Err(error("$.type", "duplicate response.created"));
                    }
                    self.created = true;
                }
                self.check_response(
                    object
                        .get("response")
                        .ok_or_else(|| error("$.response", "response is required"))?,
                )?;
                Ok(false)
            }
            "response.completed" => {
                let response = object
                    .get("response")
                    .ok_or_else(|| error("$.response", "response is required"))?;
                self.check_response(response)?;
                if response.get("object").and_then(Value::as_str) != Some("response")
                    || response.get("status").and_then(Value::as_str) != Some("completed")
                {
                    return Err(error("$.response", "expected completed response"));
                }
                self.check_final_items(response)?;
                let usage = response
                    .get("usage")
                    .and_then(Value::as_object)
                    .ok_or_else(|| error("$.response.usage", "native usage is required"))?;
                validate_native_usage(AdapterKind::MessagesToResponses, usage)?;
                let converted = responses_as_messages(response, context)?;
                self.emit_messages(&converted, output)?;
                Ok(true)
            }
            "response.failed" | "response.incomplete" | "error" => Err(error(
                "$.type",
                "Responses stream did not complete successfully",
            )),
            "response.output_item.added"
            | "response.output_item.done"
            | "response.content_part.added"
            | "response.content_part.done"
            | "response.output_text.delta"
            | "response.output_text.done"
            | "response.function_call_arguments.delta"
            | "response.function_call_arguments.done" => Ok(false),
            _ => Err(error("$.type", "unsupported Responses SSE event")),
        }
    }

    fn bind_id(&mut self, id: &str) -> Result<(), ConversionError> {
        if self.id.is_empty() {
            self.id = id.to_owned();
        } else if self.id != id {
            return Err(error("$.response.id", "Responses stream identity changed"));
        }
        Ok(())
    }

    fn check_response(&mut self, response: &Value) -> Result<(), ConversionError> {
        let id = bounded_string(
            response
                .get("id")
                .ok_or_else(|| error("$.response.id", "response id is required"))?,
            "$.response.id",
            MAX_ITEM_ID_BYTES,
        )?;
        self.bind_id(id)?;
        let model = bounded_model(
            response
                .get("model")
                .ok_or_else(|| error("$.response.model", "response model is required"))?,
            "$.response.model",
            MAX_MODEL_BYTES,
        )?;
        if self.model.is_empty() {
            self.model = model.to_owned();
        } else if self.model != model {
            return Err(error("$.response.model", "Responses stream model changed"));
        }
        Ok(())
    }

    fn check_item(
        &mut self,
        object: &serde_json::Map<String, Value>,
    ) -> Result<(), ConversionError> {
        let index = object
            .get("output_index")
            .map(|value| {
                value
                    .as_u64()
                    .and_then(|index| usize::try_from(index).ok())
                    .filter(|index| *index < MAX_OUTPUT_BLOCKS)
                    .ok_or_else(|| error("$.output_index", "output index exceeds size limit"))
            })
            .transpose()?;
        for field in ["content_index", "summary_index"] {
            if let Some(value) = object.get(field)
                && value
                    .as_u64()
                    .is_none_or(|index| index >= MAX_OUTPUT_BLOCKS as u64)
            {
                return Err(error("$", "content index exceeds size limit"));
            }
        }
        let id = object
            .get("item_id")
            .or_else(|| object.get("item").and_then(|item| item.get("id")));
        if let Some(id) = id {
            let id = bounded_string(id, "$.item_id", MAX_ITEM_ID_BYTES)?;
            let index =
                index.ok_or_else(|| error("$.output_index", "item output index is required"))?;
            match self.items.get(&index) {
                Some(previous) if previous != id => {
                    return Err(error("$.item_id", "output item identity changed"));
                }
                None if self.items.values().any(|previous| previous == id) => {
                    return Err(error("$.item_id", "duplicate output item identity"));
                }
                None => {
                    self.items.insert(index, id.to_owned());
                }
                _ => {}
            }
        }
        Ok(())
    }

    fn check_final_items(&self, response: &Value) -> Result<(), ConversionError> {
        let items = response
            .get("output")
            .and_then(Value::as_array)
            .ok_or_else(|| error("$.response.output", "response output is required"))?;
        if items.len() > MAX_OUTPUT_BLOCKS {
            return Err(error("$.response.output", "too many output blocks"));
        }
        for (index, id) in &self.items {
            if items
                .get(*index)
                .and_then(|item| item.get("id"))
                .and_then(Value::as_str)
                != Some(id)
            {
                return Err(error(
                    "$.response.output",
                    "completed output item identity changed",
                ));
            }
        }
        for (index, tool) in &self.completed_tools {
            let item = items
                .get(*index)
                .ok_or_else(|| error("$.response.output", "completed tool is missing"))?;
            if item.get("type").and_then(Value::as_str) != Some("function_call")
                || item.get("id").and_then(Value::as_str) != Some(tool.id.as_str())
                || item.get("call_id").and_then(Value::as_str) != Some(tool.call_id.as_str())
                || item.get("name").and_then(Value::as_str) != Some(tool.name.as_str())
                || item.get("arguments").and_then(Value::as_str) != Some(tool.arguments.as_str())
            {
                return Err(error("$.response.output", "completed tool call changed"));
            }
        }
        Ok(())
    }

    fn record_completed_tool(
        &mut self,
        object: &serde_json::Map<String, Value>,
    ) -> Result<(), ConversionError> {
        let index = object
            .get("output_index")
            .and_then(Value::as_u64)
            .and_then(|index| usize::try_from(index).ok())
            .filter(|index| *index < MAX_OUTPUT_BLOCKS)
            .ok_or_else(|| error("$.output_index", "valid output index is required"))?;
        let item = &object["item"];
        if item["status"] != "completed" {
            return Err(error("$.item.status", "expected completed function call"));
        }
        let id = bounded_string(&item["id"], "$.item.id", MAX_ITEM_ID_BYTES)?;
        let call_id = bounded_string(&item["call_id"], "$.item.call_id", MAX_ITEM_ID_BYTES)?;
        let name = bounded_string(&item["name"], "$.item.name", MAX_TOOL_NAME_BYTES)?;
        let arguments = item["arguments"]
            .as_str()
            .ok_or_else(|| error("$.item.arguments", "tool arguments are required"))?;
        self.completed_tool_bytes = self
            .completed_tool_bytes
            .saturating_add(id.len())
            .saturating_add(call_id.len())
            .saturating_add(name.len())
            .saturating_add(arguments.len());
        if self.completed_tool_bytes > MAX_ACCUMULATED_OUTPUT_BYTES {
            return Err(error(
                "$.item.arguments",
                "completed tool output exceeds size limit",
            ));
        }
        if self
            .completed_tools
            .insert(
                index,
                CompletedTool {
                    id: id.to_owned(),
                    call_id: call_id.to_owned(),
                    name: name.to_owned(),
                    arguments: arguments.to_owned(),
                },
            )
            .is_some()
        {
            return Err(error("$.item", "duplicate completed tool"));
        }
        Ok(())
    }

    fn emit_messages(&self, message: &Value, output: &mut Vec<u8>) -> Result<(), ConversionError> {
        let mut start = message.clone();
        let source = start
            .as_object_mut()
            .ok_or_else(|| error("$", "invalid converted message"))?;
        source.insert("content".into(), json!([]));
        source.insert("stop_reason".into(), Value::Null);
        source.insert("stop_sequence".into(), Value::Null);
        if let Some(model) = &self.public_model {
            source.insert("model".into(), json!(model));
        }
        let usage = source
            .get_mut("usage")
            .and_then(Value::as_object_mut)
            .ok_or_else(|| error("$.usage", "converted usage is required"))?;
        usage.insert("output_tokens".into(), json!(0));
        emit(
            output,
            Some("message_start"),
            &json!({"type":"message_start","message":start}),
        )?;
        let content = message
            .get("content")
            .and_then(Value::as_array)
            .ok_or_else(|| error("$.content", "converted content is required"))?;
        if content.len() > MAX_OUTPUT_BLOCKS {
            return Err(error("$.content", "too many output blocks"));
        }
        for (index, block) in content.iter().enumerate() {
            let (initial, delta) = match block.get("type").and_then(Value::as_str) {
                Some("text") => (
                    json!({"type":"text","text":""}),
                    json!({"type":"text_delta","text":block["text"]}),
                ),
                Some("tool_use") => {
                    let arguments = serde_json::to_string(&block["input"])
                        .map_err(|_| error("$.content", "invalid tool arguments"))?;
                    (
                        json!({"type":"tool_use","id":block["id"],"name":block["name"],"input":{}}),
                        json!({"type":"input_json_delta","partial_json":arguments}),
                    )
                }
                _ => return Err(error("$.content", "unsupported converted content")),
            };
            emit(
                output,
                Some("content_block_start"),
                &json!({"type":"content_block_start","index":index,"content_block":initial}),
            )?;
            emit(
                output,
                Some("content_block_delta"),
                &json!({"type":"content_block_delta","index":index,"delta":delta}),
            )?;
            emit(
                output,
                Some("content_block_stop"),
                &json!({"type":"content_block_stop","index":index}),
            )?;
        }
        emit(
            output,
            Some("message_delta"),
            &json!({"type":"message_delta","delta":{"stop_reason":message["stop_reason"],"stop_sequence":message["stop_sequence"]},"usage":{"output_tokens":message["usage"]["output_tokens"]}}),
        )?;
        emit(
            output,
            Some("message_stop"),
            &json!({"type":"message_stop"}),
        )?;
        if output.len() > MAX_ACCUMULATED_OUTPUT_BYTES.saturating_mul(2) {
            return Err(error(
                "$.content",
                "converted stream output exceeds size limit",
            ));
        }
        Ok(())
    }
}
