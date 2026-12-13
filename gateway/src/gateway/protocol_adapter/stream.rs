//! SSE conversion. Anthropic-to-Responses and Chat-to-Responses emit output as
//! upstream events arrive. Chat-to-Messages buffers the full Chat output and
//! emits an Anthropic stream only after usage and `[DONE]`; its accumulated
//! output is limited to 1 MiB. Native usage stays separate for billing.

use bytes::Bytes;
use serde_json::{Map, Value, json};

mod responses;
use responses::ResponsesState;

use super::{
    AdapterKind, ConversionError, ResponseContext, check_chat_metadata, check_null_metadata,
    checked_keys, checked_object, created_now, error, field, messages_response, messages_usage,
    nested_usage_count, nonnegative_u64, required_object, required_string, response_base,
    response_function_item, response_output_text, response_usage, validate_native_usage,
};

const MAX_PENDING_EVENT_BYTES: usize = 1 << 20;
const MAX_ACCUMULATED_OUTPUT_BYTES: usize = 1 << 20;
const MAX_TRANSPORT_CHUNK_BYTES: usize = 1 << 20;
const MAX_OUTPUT_BLOCKS: usize = 128;
const MAX_ITEM_ID_BYTES: usize = 256;
const MAX_MODEL_BYTES: usize = 1024;
const MAX_TOOL_NAME_BYTES: usize = 256;
const MAX_NATIVE_USAGE_FIELDS: usize = 64;
const MAX_NATIVE_USAGE_BYTES: usize = 16 << 10;

#[derive(Debug)]
pub(crate) struct StreamChunk {
    pub(crate) events: Bytes,
    pub(crate) native_usage: Map<String, Value>,
    pub(crate) response_model: Option<String>,
    pub(crate) usage_verified: bool,
    pub(crate) terminal: bool,
}

pub(crate) struct StreamAdapter {
    kind: AdapterKind,
    context: Option<ResponseContext>,
    pending: Vec<u8>,
    event_name: Option<String>,
    data: Option<Vec<u8>>,
    state: StreamState,
    usage_accumulator: Map<String, Value>,
    observed_usage_raw: Option<Value>,
    terminal: bool,
    output_error: Option<ConversionError>,
    response_sequence: u64,
}

enum StreamState {
    Anthropic(AnthropicState),
    Chat(ChatState),
    Responses(ResponsesState),
}

#[derive(Default)]
struct AnthropicState {
    id: String,
    model: String,
    created: u64,
    usage: Map<String, Value>,
    blocks: Vec<AnthropicBlock>,
    stop_reason: Option<String>,
    private_bytes: usize,
}

enum AnthropicBlock {
    Private {
        redacted: bool,
        signature_seen: bool,
        closed: bool,
    },
    Text {
        text: String,
        closed: bool,
    },
    Tool {
        id: String,
        name: String,
        arguments: String,
        closed: bool,
    },
}

#[derive(Default)]
struct ChatState {
    id: String,
    model: String,
    public_model: Option<String>,
    created: Option<u64>,
    service_tier: Option<String>,
    text: String,
    text_started: bool,
    tools: Vec<ChatTool>,
    finish_reason: Option<String>,
    usage: Map<String, Value>,
}

struct ChatTool {
    id: String,
    name: String,
    arguments: String,
}

impl StreamAdapter {
    /// Override the client-facing model while retaining the provider model for usage facts.
    pub(crate) fn set_public_model(&mut self, model: &str) {
        match &mut self.state {
            StreamState::Chat(state) => state.public_model = Some(model.to_owned()),
            StreamState::Responses(state) => state.public_model = Some(model.to_owned()),
            StreamState::Anthropic(_) => {}
        }
    }

    pub(crate) fn new(
        kind: AdapterKind,
        context: Option<ResponseContext>,
    ) -> Result<Self, ConversionError> {
        if kind != AdapterKind::MessagesToChat && context.is_none() {
            return Err(error("$", "Responses request context is required"));
        }
        if kind == AdapterKind::MessagesToChat
            && context.as_ref().is_some_and(|c| !c.messages_options)
        {
            return Err(error(
                "$",
                "Messages conversion cannot use Responses context",
            ));
        }
        if kind == AdapterKind::MessagesToResponses
            && context.as_ref().is_none_or(|c| !c.messages_options)
        {
            return Err(error("$", "Messages conversion requires Messages context"));
        }
        let state = match kind {
            AdapterKind::ResponsesToMessages => StreamState::Anthropic(AnthropicState::default()),
            AdapterKind::ResponsesToChat | AdapterKind::MessagesToChat => {
                StreamState::Chat(ChatState::default())
            }
            AdapterKind::MessagesToResponses => StreamState::Responses(ResponsesState::default()),
        };
        Ok(Self {
            kind,
            context,
            pending: Vec::new(),
            event_name: None,
            data: None,
            state,
            usage_accumulator: Map::new(),
            observed_usage_raw: None,
            terminal: false,
            output_error: None,
            response_sequence: 0,
        })
    }

    /// Feed arbitrary transport chunks. Output may be empty until a complete
    /// SSE event arrives. Hold terminal output until finish confirms clean EOF.
    pub(crate) fn push(&mut self, bytes: &[u8]) -> Result<StreamChunk, ConversionError> {
        self.push_inner(bytes).map_err(|mut failure| {
            failure.native_usage = Some(self.native_usage());
            failure.observed_usage_raw = self.observed_usage_raw.clone();
            failure.usage_verified =
                self.terminal && validate_native_usage(self.kind, &self.usage_accumulator).is_ok();
            failure
        })
    }

    fn push_inner(&mut self, bytes: &[u8]) -> Result<StreamChunk, ConversionError> {
        if bytes.len() > MAX_TRANSPORT_CHUNK_BYTES {
            return Err(error("$", "transport chunk exceeds size limit"));
        }
        self.pending.extend_from_slice(bytes);
        let pending = std::mem::take(&mut self.pending);
        let mut output = Vec::new();
        let mut offset = 0;
        while let Some(position) = pending[offset..].iter().position(|byte| *byte == b'\n') {
            if position > MAX_PENDING_EVENT_BYTES {
                return Err(error("$", "SSE event exceeds size limit"));
            }
            let mut line = pending[offset..offset + position].to_vec();
            offset += position + 1;
            if line.last() == Some(&b'\r') {
                line.pop();
            }
            if line.is_empty() {
                if let Some(data) = self.data.take() {
                    let event_name = self.event_name.take();
                    self.process_event(event_name.as_deref(), &data, &mut output)?;
                } else {
                    self.event_name = None;
                }
                continue;
            }
            if line[0] == b':' {
                continue;
            }
            let (name, value) = match line.iter().position(|byte| *byte == b':') {
                Some(index) => (
                    &line[..index],
                    line[index + 1..]
                        .strip_prefix(b" ")
                        .unwrap_or(&line[index + 1..]),
                ),
                None => (line.as_slice(), &b""[..]),
            };
            match name {
                b"event" => {
                    self.event_name = Some(
                        String::from_utf8(value.to_vec())
                            .map_err(|_| error("$", "invalid SSE event name"))?,
                    )
                }
                b"data" if self.data.is_none() => self.data = Some(value.to_vec()),
                b"data" => return Err(error("$", "multiple data lines are unsupported")),
                b"id" | b"retry" => return Err(error("$", "SSE metadata cannot be represented")),
                _ => return Err(error("$", "unknown SSE field")),
            }
        }
        self.pending.extend_from_slice(&pending[offset..]);
        if self.pending.len() > MAX_PENDING_EVENT_BYTES {
            return Err(error("$", "SSE event exceeds size limit"));
        }
        if !matches!(
            self.kind,
            AdapterKind::MessagesToChat | AdapterKind::MessagesToResponses
        ) {
            output = self.decorate_responses_events(&output)?;
        }
        let native_usage = self.native_usage();
        let usage_verified =
            self.terminal && validate_native_usage(self.kind, &native_usage).is_ok();
        if self.terminal && !usage_verified {
            validate_native_usage(self.kind, &native_usage)?;
        }
        Ok(StreamChunk {
            events: Bytes::from(output),
            native_usage,
            response_model: (!self.response_model().is_empty())
                .then(|| self.response_model().to_owned()),
            usage_verified,
            terminal: self.terminal,
        })
    }

    pub(crate) fn response_model(&self) -> &str {
        match &self.state {
            StreamState::Anthropic(state) => &state.model,
            StreamState::Chat(state) => &state.model,
            StreamState::Responses(state) => &state.model,
        }
    }

    fn native_usage(&self) -> Map<String, Value> {
        self.usage_accumulator.clone()
    }

    fn decorate_responses_events(&mut self, raw: &[u8]) -> Result<Vec<u8>, ConversionError> {
        let mut output = Vec::new();
        for frame in raw
            .split(|byte| *byte == b'\n')
            .collect::<Vec<_>>()
            .split(|line| line.is_empty())
        {
            if frame.is_empty() {
                continue;
            }
            if frame[0].starts_with(b":") {
                output.extend_from_slice(frame[0]);
                output.extend_from_slice(b"\n\n");
                continue;
            }
            let event = frame[0]
                .strip_prefix(b"event: ")
                .ok_or_else(|| error("$", "invalid emitted event"))?;
            let data = frame
                .get(1)
                .and_then(|line| line.strip_prefix(b"data: "))
                .ok_or_else(|| error("$", "invalid emitted data"))?;
            let mut value: Value =
                serde_json::from_slice(data).map_err(|_| error("$", "invalid emitted JSON"))?;
            value["sequence_number"] = json!(self.response_sequence);
            self.response_sequence += 1;
            let index = value
                .get("output_index")
                .and_then(Value::as_u64)
                .map(|number| number as usize);
            if let Some(index) = index {
                let item_id = self.response_item_id(index)?;
                if event.ends_with(b"output_item.added") || event.ends_with(b"output_item.done") {
                    value["item"]["id"] = json!(item_id);
                    value["item"]["status"] = json!(if event.ends_with(b".done") {
                        "completed"
                    } else {
                        "in_progress"
                    });
                } else {
                    value["item_id"] = json!(item_id);
                }
            }
            output.extend_from_slice(b"event: ");
            output.extend_from_slice(event);
            output.extend_from_slice(b"\ndata: ");
            output.extend_from_slice(
                &serde_json::to_vec(&value).map_err(|_| error("$", "cannot encode SSE event"))?,
            );
            output.extend_from_slice(b"\n\n");
        }
        Ok(output)
    }

    fn response_item_id(&self, index: usize) -> Result<String, ConversionError> {
        match &self.state {
            StreamState::Anthropic(state) => match state
                .blocks
                .iter()
                .filter(|block| !matches!(block, AnthropicBlock::Private { .. }))
                .nth(index)
            {
                Some(AnthropicBlock::Text { .. }) => Ok(format!("msg_{}", state.id)),
                Some(AnthropicBlock::Tool { id, .. }) => Ok(format!("fc_{id}")),
                Some(AnthropicBlock::Private { .. }) => unreachable!(),
                None => Err(error("$.output_index", "unknown output item")),
            },
            StreamState::Chat(state) => {
                if state.text_started && index == 0 {
                    Ok(format!("msg_{}", state.id))
                } else {
                    let tool_index = index
                        .checked_sub(usize::from(state.text_started))
                        .ok_or_else(|| error("$.output_index", "unknown output item"))?;
                    state
                        .tools
                        .get(tool_index)
                        .map(|tool| format!("fc_{}", tool.id))
                        .ok_or_else(|| error("$.output_index", "unknown output item"))
                }
            }
            StreamState::Responses(_) => {
                Err(error("$.output_index", "unexpected Responses output item"))
            }
        }
    }

    /// Rejects EOF without an authoritative upstream terminal event.
    pub(crate) fn finish(&self) -> Result<(), ConversionError> {
        if !self.pending.is_empty() || self.data.is_some() {
            let mut failure = error("$", "incomplete SSE event");
            failure.native_usage = Some(self.native_usage());
            failure.observed_usage_raw = self.observed_usage_raw.clone();
            failure.usage_verified =
                self.terminal && validate_native_usage(self.kind, &self.usage_accumulator).is_ok();
            return Err(failure);
        }
        if !self.terminal {
            let mut failure = error("$", "stream ended without terminal event");
            failure.native_usage = Some(self.native_usage());
            failure.observed_usage_raw = self.observed_usage_raw.clone();
            failure.usage_verified =
                self.terminal && validate_native_usage(self.kind, &self.usage_accumulator).is_ok();
            return Err(failure);
        }
        if let Some(mut failure) = self.output_error.clone() {
            failure.native_usage = Some(self.native_usage());
            failure.usage_verified =
                validate_native_usage(self.kind, &self.usage_accumulator).is_ok();
            return Err(failure);
        }
        Ok(())
    }

    fn process_event(
        &mut self,
        event: Option<&str>,
        data: &[u8],
        output: &mut Vec<u8>,
    ) -> Result<(), ConversionError> {
        let observed_usage = self.observe_usage(event, data);
        if self.terminal {
            return Err(error("$", "events after terminal are unsupported"));
        }
        let start = output.len();
        let result = match &mut self.state {
            StreamState::Anthropic(state) => {
                let event = event.ok_or_else(|| error("$", "Anthropic event name is required"))?;
                state
                    .process(self.kind, self.context.as_ref(), event, data, output)
                    .map(|()| event == "message_stop")
            }
            StreamState::Chat(state) => {
                if event.is_some() {
                    return Err(error("$", "Chat SSE must not use named events"));
                }
                state.process(self.kind, self.context.as_ref(), data, output)
            }
            StreamState::Responses(state) => {
                state.process(self.context.as_ref(), event, data, output)
            }
        };
        if self
            .context
            .as_ref()
            .and_then(ResponseContext::schema)
            .is_some()
            && match &self.state {
                StreamState::Anthropic(s) => {
                    matches!(s.blocks.last(), Some(AnthropicBlock::Tool { .. }))
                        && s.blocks.iter().any(
                            |b| matches!(b, AnthropicBlock::Text { text, .. } if !text.is_empty()),
                        )
                }
                StreamState::Chat(s) => !s.text.is_empty() && !s.tools.is_empty(),
                StreamState::Responses(_) => false,
            }
        {
            output.truncate(start);
        }
        self.terminal = match result {
            Err(error)
                if error.schema_mismatch
                    && (event == Some("message_stop")
                        || data == b"[DONE]"
                        || (self.kind == AdapterKind::MessagesToResponses
                            && serde_json::from_slice::<Value>(data)
                                .ok()
                                .and_then(|frame| {
                                    frame.get("type").and_then(Value::as_str).map(str::to_owned)
                                })
                                .as_deref()
                                == Some("response.completed"))) =>
            {
                output.clear();
                self.output_error = Some(error);
                true
            }
            other => other?,
        };
        if let Some(usage) = observed_usage {
            self.merge_authoritative_usage(&usage)?;
        }
        Ok(())
    }

    fn observe_usage(&mut self, event: Option<&str>, data: &[u8]) -> Option<Value> {
        let Ok(frame) = serde_json::from_slice::<Value>(data) else {
            return None;
        };
        let usage = if self.kind == AdapterKind::MessagesToResponses {
            if matches!(
                frame.get("type").and_then(Value::as_str),
                Some("response.completed" | "response.failed" | "response.incomplete")
            ) {
                frame.pointer("/response/usage")
            } else {
                None
            }
        } else if self.kind == AdapterKind::ResponsesToMessages && event == Some("message_start") {
            frame.pointer("/message/usage")
        } else {
            frame.get("usage")
        };
        let usage = usage.filter(|value| !value.is_null())?;
        self.observed_usage_raw = Some(usage.clone());
        Some(usage.clone())
    }

    fn merge_authoritative_usage(&mut self, usage: &Value) -> Result<(), ConversionError> {
        if let Some(fields) = usage.as_object() {
            let mut merged = self.usage_accumulator.clone();
            merge_usage_snapshot(&mut merged, fields);
            let bytes = serde_json::to_vec(&merged)
                .map_err(|_| error("$.usage", "cannot encode usage snapshot"))?;
            if merged.len() > MAX_NATIVE_USAGE_FIELDS || bytes.len() > MAX_NATIVE_USAGE_BYTES {
                return Err(error(
                    "$.usage",
                    "cumulative native usage exceeds size limit",
                ));
            }
            self.usage_accumulator = merged;
        }
        Ok(())
    }
}

// A partial provider update replaces observed leaves, including corrections,
// while omitted nested counters retain their last authoritative values.
fn merge_usage_snapshot(destination: &mut Map<String, Value>, source: &Map<String, Value>) {
    for (name, value) in source {
        match (destination.get_mut(name), value) {
            (Some(Value::Object(existing)), Value::Object(update)) => {
                merge_usage_snapshot(existing, update);
            }
            _ => {
                destination.insert(name.clone(), value.clone());
            }
        }
    }
}

impl AnthropicState {
    fn process(
        &mut self,
        kind: AdapterKind,
        context: Option<&ResponseContext>,
        event: &str,
        data: &[u8],
        output: &mut Vec<u8>,
    ) -> Result<(), ConversionError> {
        if event == "ping" {
            if serde_json::from_slice::<Value>(data)
                .ok()
                .and_then(|frame| frame.get("usage").cloned())
                .is_some_and(|usage| !usage.is_null())
            {
                return Err(error("$.usage", "ping usage is not authoritative"));
            }
            output.extend_from_slice(b": ping\n\n");
            return Ok(());
        }
        let frame: Value =
            serde_json::from_slice(data).map_err(|_| error("$", "invalid Anthropic SSE JSON"))?;
        let fields = required_object(&frame, "$")?;
        if fields.get("type").and_then(Value::as_str) != Some(event) {
            return Err(error("$.type", "event and payload type disagree"));
        }
        match event {
            "message_start" => self.start(kind, context, &frame, output),
            "content_block_start" => self.block_start(kind, context, &frame, output),
            "content_block_delta" => self.block_delta(kind, &frame, output),
            "content_block_stop" => self.block_stop(kind, context, &frame, output),
            "message_delta" => self.message_delta(&frame),
            "message_stop" => self.stop(kind, context, &frame, output),
            _ => Err(error("$.type", "unsupported Anthropic SSE event")),
        }
    }

    fn start(
        &mut self,
        kind: AdapterKind,
        context: Option<&ResponseContext>,
        frame: &Value,
        output: &mut Vec<u8>,
    ) -> Result<(), ConversionError> {
        if !self.id.is_empty() {
            return Err(error("$", "duplicate message_start"));
        }
        checked_object(frame, "$", &["type", "message"])?;
        let message = field(frame, "message", "$")?;
        let fields = checked_object(
            message,
            "$.message",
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
        check_null_metadata(
            fields,
            "$.message",
            &["stop_details", "container", "diagnostics"],
        )?;
        if fields.get("type").and_then(Value::as_str) != Some("message")
            || fields.get("role").and_then(Value::as_str) != Some("assistant")
        {
            return Err(error("$.message", "expected assistant message"));
        }
        if !fields
            .get("content")
            .and_then(Value::as_array)
            .is_some_and(Vec::is_empty)
        {
            return Err(error(
                "$.message.content",
                "message_start content must be empty",
            ));
        }
        if fields
            .get("stop_reason")
            .is_some_and(|value| !value.is_null())
            || fields
                .get("stop_sequence")
                .is_some_and(|value| !value.is_null())
        {
            return Err(error("$.message", "message_start must not be terminal"));
        }
        self.id = bounded_string(
            field(message, "id", "$.message")?,
            "$.message.id",
            MAX_ITEM_ID_BYTES,
        )?
        .into();
        self.model = bounded_model(
            field(message, "model", "$.message")?,
            "$.message.model",
            MAX_MODEL_BYTES,
        )?
        .into();
        self.created = created_now();
        self.usage =
            required_object(field(message, "usage", "$.message")?, "$.message.usage")?.clone();
        nonnegative_u64(
            field(
                &Value::Object(self.usage.clone()),
                "input_tokens",
                "$.message.usage",
            )?,
            "$.message.usage.input_tokens",
        )?;
        if kind == AdapterKind::ResponsesToMessages {
            let context =
                context.ok_or_else(|| error("$", "Responses request context is required"))?;
            let response = response_base(
                &self.id,
                self.created,
                "in_progress",
                vec![],
                Value::Null,
                context,
            );
            emit(
                output,
                Some("response.created"),
                &json!({"type":"response.created","response":response}),
            )?;
            emit(
                output,
                Some("response.in_progress"),
                &json!({"type":"response.in_progress","response":response}),
            )?;
        } else {
            emit(
                output,
                None,
                &chat_chunk(
                    &self.id,
                    &self.model,
                    self.created,
                    json!({"role":"assistant"}),
                    None,
                    None,
                ),
            )?;
        }
        Ok(())
    }

    fn block_start(
        &mut self,
        kind: AdapterKind,
        context: Option<&ResponseContext>,
        frame: &Value,
        output: &mut Vec<u8>,
    ) -> Result<(), ConversionError> {
        if self.id.is_empty() {
            return Err(error("$", "content block before message_start"));
        }
        checked_object(frame, "$", &["type", "index", "content_block"])?;
        let index = index(field(frame, "index", "$")?, "$.index")?;
        if index != self.blocks.len() {
            return Err(error("$.index", "content blocks must be sequential"));
        }
        if self.stop_reason.is_some()
            || self.blocks.last().is_some_and(|block| match block {
                AnthropicBlock::Private { closed, .. }
                | AnthropicBlock::Text { closed, .. }
                | AnthropicBlock::Tool { closed, .. } => !closed,
            })
        {
            return Err(error("$.index", "previous content block is not closed"));
        }
        if self.blocks.len() >= MAX_OUTPUT_BLOCKS {
            return Err(error("$.index", "too many output blocks"));
        }
        let output_index = self
            .blocks
            .iter()
            .filter(|block| !matches!(block, AnthropicBlock::Private { .. }))
            .count();
        let block = field(frame, "content_block", "$")?;
        let fields = required_object(block, "$.content_block")?;
        match fields.get("type").and_then(Value::as_str) {
            Some("thinking" | "redacted_thinking") => {
                if kind != AdapterKind::ResponsesToMessages
                    || !context.is_some_and(ResponseContext::allows_private_thinking)
                {
                    return Err(error(
                        "$.content_block.type",
                        "private thinking is not enabled",
                    ));
                }
                if self
                    .blocks
                    .iter()
                    .any(|block| !matches!(block, AnthropicBlock::Private { .. }))
                {
                    return Err(error(
                        "$.content_block.type",
                        "private thinking must precede visible output",
                    ));
                }
                let redacted =
                    fields.get("type").and_then(Value::as_str) == Some("redacted_thinking");
                let size = super::options::private_block_size(block, "$.content_block")?;
                self.private_bytes = self.private_bytes.saturating_add(size);
                if self.private_bytes > MAX_ACCUMULATED_OUTPUT_BYTES {
                    return Err(error(
                        "$.content_block",
                        "private content exceeds size limit",
                    ));
                }
                self.blocks.push(AnthropicBlock::Private {
                    redacted,
                    signature_seen: fields
                        .get("signature")
                        .and_then(Value::as_str)
                        .is_some_and(|s| !s.is_empty()),
                    closed: false,
                });
            }
            Some("text") => {
                checked_keys(fields, "$.content_block", &["type", "text", "citations"])?;
                check_null_metadata(fields, "$.content_block", &["citations"])?;
                if self.blocks.iter().any(|block| {
                    matches!(
                        block,
                        AnthropicBlock::Tool { .. } | AnthropicBlock::Text { .. }
                    )
                }) {
                    return Err(error(
                        "$.content_block",
                        "multiple or reordered text blocks are unsupported",
                    ));
                }
                let initial = field(block, "text", "$.content_block")?
                    .as_str()
                    .ok_or_else(|| error("$.content_block.text", "expected string"))?;
                if !initial.is_empty() {
                    return Err(error(
                        "$.content_block.text",
                        "non-empty initial text is unsupported",
                    ));
                }
                self.blocks.push(AnthropicBlock::Text {
                    text: String::new(),
                    closed: false,
                });
                if kind == AdapterKind::ResponsesToMessages {
                    emit(
                        output,
                        Some("response.output_item.added"),
                        &json!({"type":"response.output_item.added","output_index":output_index,"item":{"type":"message","role":"assistant","content":[]}}),
                    )?;
                    emit(
                        output,
                        Some("response.content_part.added"),
                        &json!({"type":"response.content_part.added","output_index":output_index,"content_index":0,"part":response_output_text("")}),
                    )?;
                }
            }
            Some("tool_use") => {
                checked_keys(fields, "$.content_block", &["type", "id", "name", "input"])?;
                let id = bounded_string(
                    field(block, "id", "$.content_block")?,
                    "$.content_block.id",
                    MAX_ITEM_ID_BYTES,
                )?
                .to_owned();
                let name = bounded_string(
                    field(block, "name", "$.content_block")?,
                    "$.content_block.name",
                    MAX_TOOL_NAME_BYTES,
                )?
                .to_owned();
                if field(block, "input", "$.content_block")? != &json!({}) {
                    return Err(error(
                        "$.content_block.input",
                        "non-empty initial tool input is unsupported",
                    ));
                }
                let tool_index = self
                    .blocks
                    .iter()
                    .filter(|block| matches!(block, AnthropicBlock::Tool { .. }))
                    .count();
                if let Some(context) = context {
                    let duplicate = self.blocks.iter().any(
                        |b| matches!(b, AnthropicBlock::Tool {id: previous, ..} if previous == &id),
                    );
                    context.check_tool(&id, &name, duplicate, tool_index)?;
                }
                self.blocks.push(AnthropicBlock::Tool {
                    id: id.clone(),
                    name: name.clone(),
                    arguments: String::new(),
                    closed: false,
                });
                if kind == AdapterKind::ResponsesToMessages {
                    emit(
                        output,
                        Some("response.output_item.added"),
                        &json!({"type":"response.output_item.added","output_index":output_index,"item":response_function_item(context.ok_or_else(|| error("$", "Responses request context is required"))?, json!({"type":"function_call","call_id":id,"name":name,"arguments":""}), &name)}),
                    )?;
                } else {
                    emit(
                        output,
                        None,
                        &chat_chunk(
                            &self.id,
                            &self.model,
                            self.created,
                            json!({"tool_calls":[{"index":tool_index,"id":id,"type":"function","function":{"name":name,"arguments":""}}]}),
                            None,
                            None,
                        ),
                    )?;
                }
            }
            _ => return Err(error("$.content_block.type", "unsupported content block")),
        }
        Ok(())
    }

    fn block_delta(
        &mut self,
        kind: AdapterKind,
        frame: &Value,
        output: &mut Vec<u8>,
    ) -> Result<(), ConversionError> {
        checked_object(frame, "$", &["type", "index", "delta"])?;
        let index = index(field(frame, "index", "$")?, "$.index")?;
        if self.stop_reason.is_some() || index.checked_add(1) != Some(self.blocks.len()) {
            return Err(error("$.index", "delta must target the current block"));
        }
        let output_index = self.blocks[..index]
            .iter()
            .filter(|block| !matches!(block, AnthropicBlock::Private { .. }))
            .count();
        let delta = field(frame, "delta", "$")?;
        let fields = required_object(delta, "$.delta")?;
        let added = fields
            .get("text")
            .or_else(|| fields.get("partial_json"))
            .and_then(Value::as_str)
            .map_or(0, str::len);
        let existing: usize = self
            .blocks
            .iter()
            .map(|block| match block {
                AnthropicBlock::Text { text, .. } => text.len(),
                AnthropicBlock::Tool { arguments, .. } => arguments.len(),
                AnthropicBlock::Private { .. } => 0,
            })
            .sum();
        if existing.saturating_add(added) > MAX_ACCUMULATED_OUTPUT_BYTES {
            return Err(error("$.delta", "stream output exceeds size limit"));
        }
        let block = self
            .blocks
            .get_mut(index)
            .ok_or_else(|| error("$.index", "unknown content block"))?;
        match (block, fields.get("type").and_then(Value::as_str)) {
            (
                AnthropicBlock::Private {
                    redacted: false,
                    signature_seen,
                    closed: false,
                },
                Some("thinking_delta"),
            ) if !*signature_seen => {
                checked_keys(fields, "$.delta", &["type", "thinking"])?;
                let value = field(delta, "thinking", "$.delta")?
                    .as_str()
                    .ok_or_else(|| error("$.delta.thinking", "expected string"))?;
                self.private_bytes = self.private_bytes.saturating_add(value.len());
                if self.private_bytes > MAX_ACCUMULATED_OUTPUT_BYTES {
                    return Err(error("$.delta", "private content exceeds size limit"));
                }
            }
            (
                AnthropicBlock::Private {
                    redacted: false,
                    signature_seen,
                    closed: false,
                },
                Some("signature_delta"),
            ) => {
                checked_keys(fields, "$.delta", &["type", "signature"])?;
                let value = field(delta, "signature", "$.delta")?
                    .as_str()
                    .ok_or_else(|| error("$.delta.signature", "expected string"))?;
                *signature_seen = true;
                self.private_bytes = self.private_bytes.saturating_add(value.len());
                if self.private_bytes > MAX_ACCUMULATED_OUTPUT_BYTES {
                    return Err(error("$.delta", "private content exceeds size limit"));
                }
            }
            (
                AnthropicBlock::Text {
                    text,
                    closed: false,
                },
                Some("text_delta"),
            ) => {
                checked_keys(fields, "$.delta", &["type", "text"])?;
                let value = required_string(field(delta, "text", "$.delta")?, "$.delta.text")?;
                text.push_str(value);
                if kind == AdapterKind::ResponsesToMessages {
                    emit(
                        output,
                        Some("response.output_text.delta"),
                        &json!({"type":"response.output_text.delta","output_index":output_index,"content_index":0,"delta":value}),
                    )?;
                } else {
                    emit(
                        output,
                        None,
                        &chat_chunk(
                            &self.id,
                            &self.model,
                            self.created,
                            json!({"content":value}),
                            None,
                            None,
                        ),
                    )?;
                }
            }
            (
                AnthropicBlock::Tool {
                    arguments,
                    closed: false,
                    ..
                },
                Some("input_json_delta"),
            ) => {
                checked_keys(fields, "$.delta", &["type", "partial_json"])?;
                let value = field(delta, "partial_json", "$.delta")?
                    .as_str()
                    .ok_or_else(|| error("$.delta.partial_json", "expected JSON fragment"))?;
                arguments.push_str(value);
                if kind == AdapterKind::ResponsesToMessages {
                    emit(
                        output,
                        Some("response.function_call_arguments.delta"),
                        &json!({"type":"response.function_call_arguments.delta","output_index":output_index,"delta":value}),
                    )?;
                } else {
                    let tool_index = self.blocks[..index]
                        .iter()
                        .filter(|block| matches!(block, AnthropicBlock::Tool { .. }))
                        .count();
                    emit(
                        output,
                        None,
                        &chat_chunk(
                            &self.id,
                            &self.model,
                            self.created,
                            json!({"tool_calls":[{"index":tool_index,"function":{"arguments":value}}]}),
                            None,
                            None,
                        ),
                    )?;
                }
            }
            _ => return Err(error("$.delta.type", "delta does not match open block")),
        }
        Ok(())
    }

    fn block_stop(
        &mut self,
        kind: AdapterKind,
        context: Option<&ResponseContext>,
        frame: &Value,
        output: &mut Vec<u8>,
    ) -> Result<(), ConversionError> {
        checked_object(frame, "$", &["type", "index"])?;
        let index = index(field(frame, "index", "$")?, "$.index")?;
        if self.stop_reason.is_some() || index.checked_add(1) != Some(self.blocks.len()) {
            return Err(error("$.index", "stop must target the current block"));
        }
        let output_index = self.blocks[..index]
            .iter()
            .filter(|block| !matches!(block, AnthropicBlock::Private { .. }))
            .count();
        let block = self
            .blocks
            .get_mut(index)
            .ok_or_else(|| error("$.index", "unknown content block"))?;
        match block {
            AnthropicBlock::Private { closed, .. } if !*closed => *closed = true,
            AnthropicBlock::Text { text, closed } if !*closed => {
                if text.is_empty() {
                    return Err(error("$.index", "empty text block is unsupported"));
                }
                *closed = true;
                if kind == AdapterKind::ResponsesToMessages {
                    emit(
                        output,
                        Some("response.output_text.done"),
                        &json!({"type":"response.output_text.done","output_index":output_index,"content_index":0,"text":text}),
                    )?;
                    emit(
                        output,
                        Some("response.content_part.done"),
                        &json!({"type":"response.content_part.done","output_index":output_index,"content_index":0,"part":response_output_text(text)}),
                    )?;
                    emit(
                        output,
                        Some("response.output_item.done"),
                        &json!({"type":"response.output_item.done","output_index":output_index,"item":{"type":"message","role":"assistant","content":[response_output_text(text)]}}),
                    )?;
                }
            }
            AnthropicBlock::Tool {
                id,
                name,
                arguments,
                closed,
            } if !*closed => {
                if arguments.is_empty() {
                    arguments.push_str("{}");
                }
                let parsed: Value = serde_json::from_str(if arguments.is_empty() {
                    "{}"
                } else {
                    arguments
                })
                .map_err(|_| error("$.index", "tool arguments are not valid JSON"))?;
                if !parsed.is_object() {
                    return Err(error("$.index", "tool arguments must be an object"));
                }
                *closed = true;
                if kind == AdapterKind::ResponsesToMessages {
                    emit(
                        output,
                        Some("response.function_call_arguments.done"),
                        &json!({"type":"response.function_call_arguments.done","output_index":output_index,"arguments":arguments}),
                    )?;
                    emit(
                        output,
                        Some("response.output_item.done"),
                        &json!({"type":"response.output_item.done","output_index":output_index,"item":response_function_item(context.ok_or_else(|| error("$", "Responses request context is required"))?, json!({"type":"function_call","call_id":id,"name":name,"arguments":arguments}), name)}),
                    )?;
                }
            }
            _ => return Err(error("$.index", "content block already closed")),
        }
        Ok(())
    }

    fn message_delta(&mut self, frame: &Value) -> Result<(), ConversionError> {
        if self.blocks.last().is_some_and(|block| match block {
            AnthropicBlock::Private { closed, .. }
            | AnthropicBlock::Text { closed, .. }
            | AnthropicBlock::Tool { closed, .. } => !closed,
        }) {
            return Err(error("$.delta", "content block is not closed"));
        }
        let frame_fields = checked_object(
            frame,
            "$",
            &[
                "type",
                "delta",
                "usage",
                "stop_details",
                "container",
                "diagnostics",
            ],
        )?;
        check_null_metadata(
            frame_fields,
            "$",
            &["stop_details", "container", "diagnostics"],
        )?;
        let delta = checked_object(
            field(frame, "delta", "$")?,
            "$.delta",
            &[
                "stop_reason",
                "stop_sequence",
                "stop_details",
                "container",
                "diagnostics",
            ],
        )?;
        check_null_metadata(
            delta,
            "$.delta",
            &["stop_details", "container", "diagnostics"],
        )?;
        if delta
            .get("stop_sequence")
            .is_some_and(|value| !value.is_null())
        {
            return Err(error(
                "$.delta.stop_sequence",
                "stop sequence is not portable",
            ));
        }
        if let Some(reason) = delta.get("stop_reason").filter(|value| !value.is_null()) {
            let reason = required_string(reason, "$.delta.stop_reason")?;
            if self.stop_reason.is_some() {
                return Err(error("$.delta.stop_reason", "duplicate stop reason"));
            }
            self.stop_reason = Some(reason.into());
        }
        {
            let usage = required_object(field(frame, "usage", "$")?, "$.usage")?;
            let tokens = nonnegative_u64(
                field(&Value::Object(usage.clone()), "output_tokens", "$.usage")?,
                "$.usage.output_tokens",
            )?;
            let previous = self
                .usage
                .get("output_tokens")
                .and_then(Value::as_u64)
                .unwrap_or(0);
            if tokens < previous {
                return Err(error("$.usage.output_tokens", "cumulative usage decreased"));
            }
            merge_usage_snapshot(&mut self.usage, usage);
        }
        Ok(())
    }

    fn stop(
        &mut self,
        kind: AdapterKind,
        context: Option<&ResponseContext>,
        frame: &Value,
        output: &mut Vec<u8>,
    ) -> Result<(), ConversionError> {
        checked_object(frame, "$", &["type"])?;
        let reason = self
            .stop_reason
            .as_deref()
            .ok_or_else(|| error("$", "missing message_delta"))?;
        if self.blocks.is_empty()
            || self.blocks.iter().any(|block| match block {
                AnthropicBlock::Private { closed, .. }
                | AnthropicBlock::Text { closed, .. }
                | AnthropicBlock::Tool { closed, .. } => !*closed,
            })
        {
            return Err(error("$", "content blocks are incomplete"));
        }
        let content: Vec<Value> = self.blocks.iter().filter_map(|block| match block {
            AnthropicBlock::Private { .. } => None,
            AnthropicBlock::Text { text, .. } => Some(json!({"type":"text","text":text})),
            AnthropicBlock::Tool { id, name, arguments, .. } => Some(json!({"type":"tool_use","id":id,"name":name,"input":serde_json::from_str::<Value>(if arguments.is_empty() { "{}" } else { arguments }).expect("validated at block_stop")})),
        }).collect();
        if content.is_empty() {
            return Err(error("$.content", "private thinking has no visible output"));
        }
        let native = json!({"id":self.id,"type":"message","role":"assistant","model":self.model,"content":content,"stop_reason":reason,"stop_sequence":null,"usage":self.usage});
        let converted =
            messages_response(&native, kind == AdapterKind::ResponsesToMessages, context)?;
        if kind == AdapterKind::ResponsesToMessages {
            let event = if reason == "max_tokens" {
                "response.incomplete"
            } else {
                "response.completed"
            };
            emit(
                output,
                Some(event),
                &json!({"type":event,"response":converted}),
            )?;
        } else {
            let finish = converted
                .pointer("/choices/0/finish_reason")
                .and_then(Value::as_str)
                .ok_or_else(|| error("$", "missing finish reason"))?;
            emit(
                output,
                None,
                &chat_chunk(
                    &self.id,
                    &self.model,
                    self.created,
                    json!({}),
                    Some(finish),
                    None,
                ),
            )?;
            emit(
                output,
                None,
                &chat_chunk(
                    &self.id,
                    &self.model,
                    self.created,
                    json!({}),
                    None,
                    Some(converted["usage"].clone()),
                ),
            )?;
            output.extend_from_slice(b"data: [DONE]\n\n");
        }
        Ok(())
    }
}

impl ChatState {
    fn process(
        &mut self,
        kind: AdapterKind,
        context: Option<&ResponseContext>,
        data: &[u8],
        output: &mut Vec<u8>,
    ) -> Result<bool, ConversionError> {
        if data == b"[DONE]" {
            self.finish(kind, context, output)?;
            return Ok(true);
        }
        let frame: Value =
            serde_json::from_slice(data).map_err(|_| error("$", "invalid Chat SSE JSON"))?;
        let fields = checked_object(
            &frame,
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
                "routing",
                "latency_checkpoint",
                "prompt_filter_results",
            ],
        )?;
        check_chat_metadata(fields, "$")?;
        if self.id.is_empty()
            && frame
                .get("prompt_filter_results")
                .and_then(Value::as_array)
                .is_some_and(|v| !v.is_empty())
            && frame
                .get("choices")
                .and_then(Value::as_array)
                .is_some_and(Vec::is_empty)
            && ["object", "model", "id"]
                .iter()
                .all(|k| frame[*k].as_str() == Some(""))
            && frame["created"].as_u64() == Some(0)
            && frame["usage"].is_null()
        {
            return Ok(false);
        }
        if let Some(tier) = fields.get("service_tier").and_then(Value::as_str) {
            if self
                .service_tier
                .as_deref()
                .is_some_and(|previous| previous != tier)
            {
                return Err(error("$.service_tier", "Chat stream service tier changed"));
            }
            self.service_tier = Some(tier.to_owned());
        }
        if fields.get("object").and_then(Value::as_str) != Some("chat.completion.chunk") {
            return Err(error("$.object", "expected Chat completion chunk"));
        }
        let id = bounded_string(field(&frame, "id", "$")?, "$.id", MAX_ITEM_ID_BYTES)?;
        let model = bounded_model(field(&frame, "model", "$")?, "$.model", MAX_MODEL_BYTES)?;
        if self.id.is_empty() {
            self.id = id.into();
            self.model = model.into();
            let created = fields
                .get("created")
                .map(|value| nonnegative_u64(value, "$.created"))
                .transpose()?
                .unwrap_or_else(created_now);
            self.created = Some(created);
            if kind == AdapterKind::ResponsesToChat {
                let context =
                    context.ok_or_else(|| error("$", "Responses request context is required"))?;
                let mut response = response_base(
                    &self.id,
                    created,
                    "in_progress",
                    vec![],
                    Value::Null,
                    context,
                );
                if let Some(tier) = &self.service_tier {
                    response["service_tier"] = json!(tier);
                }
                emit(
                    output,
                    Some("response.created"),
                    &json!({"type":"response.created","response":response}),
                )?;
                emit(
                    output,
                    Some("response.in_progress"),
                    &json!({"type":"response.in_progress","response":response}),
                )?;
            }
        } else if self.id != id || self.model != model {
            return Err(error("$", "Chat stream identity changed"));
        } else if let Some(created) = fields.get("created")
            && self.created != Some(nonnegative_u64(created, "$.created")?)
        {
            return Err(error("$.created", "Chat stream creation time changed"));
        }
        if let Some(usage) = fields.get("usage")
            && !usage.is_null()
        {
            if !self.usage.is_empty() {
                return Err(error("$.usage", "duplicate usage frame"));
            }
            self.usage = required_object(usage, "$.usage")?.clone();
        }
        let choices = field(&frame, "choices", "$")?
            .as_array()
            .ok_or_else(|| error("$.choices", "expected choices array"))?;
        if choices.len() > 1 {
            return Err(error("$.choices", "multiple choices are unsupported"));
        }
        if self.finish_reason.is_some() && !choices.is_empty() {
            return Err(error(
                "$.choices",
                "output after finish reason is unsupported",
            ));
        }
        if let Some(choice) = choices.first() {
            let fields = checked_object(
                choice,
                "$.choices[0]",
                &[
                    "index",
                    "delta",
                    "finish_reason",
                    "logprobs",
                    "content_filter_results",
                ],
            )?;
            super::check_choice_metadata(fields)?;
            if fields.get("index").and_then(Value::as_u64) != Some(0) {
                return Err(error("$.choices[0].index", "only choice zero is supported"));
            }
            if fields.get("logprobs").is_some_and(|value| !value.is_null()) {
                return Err(error("$.choices[0].logprobs", "logprobs are unsupported"));
            }
            let delta = checked_object(
                field(choice, "delta", "$.choices[0]")?,
                "$.choices[0].delta",
                &["role", "content", "tool_calls", "refusal"],
            )?;
            if delta.get("refusal").is_some_and(|value| !value.is_null()) {
                return Err(error(
                    "$.choices[0].delta.refusal",
                    "refusal content cannot be represented",
                ));
            }
            if delta
                .get("role")
                .is_some_and(|value| value.as_str() != Some("assistant"))
            {
                return Err(error(
                    "$.choices[0].delta.role",
                    "only assistant delta is supported",
                ));
            }
            if let Some(content) = delta.get("content")
                && !content.is_null()
            {
                let text = content
                    .as_str()
                    .ok_or_else(|| error("$.choices[0].delta.content", "expected text"))?;
                if !text.is_empty() {
                    self.text_delta(kind, text, output)?;
                }
            }
            if let Some(tools) = delta.get("tool_calls") {
                let tools = tools.as_array().ok_or_else(|| {
                    error("$.choices[0].delta.tool_calls", "expected tool calls array")
                })?;
                for (index, tool) in tools.iter().enumerate() {
                    self.tool_delta(
                        kind,
                        context,
                        tool,
                        &format!("$.choices[0].delta.tool_calls[{index}]"),
                        output,
                    )?;
                }
            }
            if let Some(reason) = fields.get("finish_reason")
                && !reason.is_null()
            {
                if self.finish_reason.is_some() {
                    return Err(error(
                        "$.choices[0].finish_reason",
                        "duplicate finish reason",
                    ));
                }
                let reason = required_string(reason, "$.choices[0].finish_reason")?;
                if !matches!(reason, "stop" | "tool_calls" | "length") {
                    return Err(error(
                        "$.choices[0].finish_reason",
                        "unsupported finish reason",
                    ));
                }
                self.finish_reason = Some(reason.into());
            }
        } else if fields.get("usage").is_none_or(Value::is_null) {
            return Err(error("$.choices", "empty choices require usage"));
        }
        Ok(false)
    }

    fn text_delta(
        &mut self,
        kind: AdapterKind,
        delta: &str,
        output: &mut Vec<u8>,
    ) -> Result<(), ConversionError> {
        if !self.tools.is_empty() {
            return Err(error(
                "$.choices[0].delta.content",
                "text after tool calls cannot preserve order",
            ));
        }
        if self.accumulated_output_len().saturating_add(delta.len()) > MAX_ACCUMULATED_OUTPUT_BYTES
        {
            return Err(error(
                "$.choices[0].delta.content",
                "stream output exceeds size limit",
            ));
        }
        if !self.text_started {
            self.text_started = true;
            if kind == AdapterKind::ResponsesToChat {
                emit(
                    output,
                    Some("response.output_item.added"),
                    &json!({"type":"response.output_item.added","output_index":0,"item":{"type":"message","role":"assistant","content":[]}}),
                )?;
                emit(
                    output,
                    Some("response.content_part.added"),
                    &json!({"type":"response.content_part.added","output_index":0,"content_index":0,"part":response_output_text("")}),
                )?;
            }
        }
        self.text.push_str(delta);
        if kind == AdapterKind::MessagesToChat {
            return Ok(());
        }
        emit(
            output,
            Some("response.output_text.delta"),
            &json!({"type":"response.output_text.delta","output_index":0,"content_index":0,"delta":delta}),
        )
    }

    fn tool_delta(
        &mut self,
        kind: AdapterKind,
        context: Option<&ResponseContext>,
        value: &Value,
        path: &str,
        output: &mut Vec<u8>,
    ) -> Result<(), ConversionError> {
        let fields = checked_object(value, path, &["index", "id", "type", "function"])?;
        let index = index(field(value, "index", path)?, &format!("{path}.index"))?;
        if index > self.tools.len() {
            return Err(error(
                format!("{path}.index"),
                "tool calls must be sequential",
            ));
        }
        if fields
            .get("type")
            .is_some_and(|value| value.as_str() != Some("function"))
        {
            return Err(error(
                format!("{path}.type"),
                "only function calls are supported",
            ));
        }
        let function = checked_object(
            field(value, "function", path)?,
            &format!("{path}.function"),
            &["name", "arguments"],
        )?;
        let arguments = function
            .get("arguments")
            .map(|value| {
                value.as_str().ok_or_else(|| {
                    error(
                        format!("{path}.function.arguments"),
                        "expected argument fragment",
                    )
                })
            })
            .transpose()?
            .unwrap_or("");
        if self
            .accumulated_output_len()
            .saturating_add(arguments.len())
            > MAX_ACCUMULATED_OUTPUT_BYTES
        {
            return Err(error(
                format!("{path}.function.arguments"),
                "stream output exceeds size limit",
            ));
        }
        let output_index = index + usize::from(self.text_started);
        if index == self.tools.len() {
            if self.tools.len() + usize::from(self.text_started) >= MAX_OUTPUT_BLOCKS {
                return Err(error(format!("{path}.index"), "too many output blocks"));
            }
            let id = bounded_string(
                field(value, "id", path)?,
                &format!("{path}.id"),
                MAX_ITEM_ID_BYTES,
            )?;
            let name = bounded_string(
                function.get("name").ok_or_else(|| {
                    error(format!("{path}.function.name"), "required field is missing")
                })?,
                &format!("{path}.function.name"),
                MAX_TOOL_NAME_BYTES,
            )?;
            if let Some(context) = context {
                context.check_tool(id, name, self.tools.iter().any(|t| t.id == id), index)?;
            }
            self.tools.push(ChatTool {
                id: id.into(),
                name: name.into(),
                arguments: String::new(),
            });
            if kind == AdapterKind::ResponsesToChat {
                emit(
                    output,
                    Some("response.output_item.added"),
                    &json!({"type":"response.output_item.added","output_index":output_index,"item":response_function_item(context.ok_or_else(|| error("$", "Responses request context is required"))?, json!({"type":"function_call","call_id":id,"name":name,"arguments":""}), name)}),
                )?;
            }
        } else if fields.contains_key("id") || function.contains_key("name") {
            return Err(error(
                path,
                "tool call identity cannot change across chunks",
            ));
        }
        self.tools[index].arguments.push_str(arguments);
        if !arguments.is_empty() && kind == AdapterKind::ResponsesToChat {
            emit(
                output,
                Some("response.function_call_arguments.delta"),
                &json!({"type":"response.function_call_arguments.delta","output_index":output_index,"delta":arguments}),
            )?;
        }
        Ok(())
    }

    fn accumulated_output_len(&self) -> usize {
        self.tools.iter().fold(self.text.len(), |total, tool| {
            total.saturating_add(tool.arguments.len())
        })
    }

    fn finish(
        &mut self,
        kind: AdapterKind,
        context: Option<&ResponseContext>,
        output: &mut Vec<u8>,
    ) -> Result<(), ConversionError> {
        let reason = self
            .finish_reason
            .as_deref()
            .ok_or_else(|| error("$", "Chat stream missing finish reason"))?;
        if self.id.is_empty() || (self.text.is_empty() && self.tools.is_empty()) {
            return Err(error("$", "Chat stream has no output"));
        }
        if (reason == "tool_calls") == self.tools.is_empty() {
            return Err(error("$", "finish reason and tool calls disagree"));
        }
        let usage = &self.usage;
        let input = nonnegative_u64(
            field(&Value::Object(usage.clone()), "prompt_tokens", "$.usage")?,
            "$.usage.prompt_tokens",
        )?;
        let output_tokens = nonnegative_u64(
            field(
                &Value::Object(usage.clone()),
                "completion_tokens",
                "$.usage",
            )?,
            "$.usage.completion_tokens",
        )?;
        let total = nonnegative_u64(
            field(&Value::Object(usage.clone()), "total_tokens", "$.usage")?,
            "$.usage.total_tokens",
        )?;
        if total != input.saturating_add(output_tokens) {
            return Err(error(
                "$.usage.total_tokens",
                "token total does not match input and output",
            ));
        }
        if let Some(context) = context {
            context.check_answer(&self.text, reason)?;
        }
        if kind == AdapterKind::MessagesToChat {
            return self.finish_messages(output, reason, input, output_tokens);
        }
        let mut items = Vec::new();
        if self.text_started {
            emit(
                output,
                Some("response.output_text.done"),
                &json!({"type":"response.output_text.done","output_index":0,"content_index":0,"text":self.text}),
            )?;
            emit(
                output,
                Some("response.content_part.done"),
                &json!({"type":"response.content_part.done","output_index":0,"content_index":0,"part":response_output_text(&self.text)}),
            )?;
            let item = json!({"id":format!("msg_{}", self.id),"type":"message","status":"completed","role":"assistant","content":[response_output_text(&self.text)]});
            emit(
                output,
                Some("response.output_item.done"),
                &json!({"type":"response.output_item.done","output_index":0,"item":item}),
            )?;
            items.push(item);
        }
        for (index, tool) in self.tools.iter().enumerate() {
            let parsed: Value = serde_json::from_str(&tool.arguments).map_err(|_| {
                error(
                    format!("$.tool_calls[{index}].arguments"),
                    "invalid tool arguments",
                )
            })?;
            if !parsed.is_object() {
                return Err(error(
                    format!("$.tool_calls[{index}].arguments"),
                    "tool arguments must be an object",
                ));
            }
            let output_index = index + usize::from(self.text_started);
            emit(
                output,
                Some("response.function_call_arguments.done"),
                &json!({"type":"response.function_call_arguments.done","output_index":output_index,"arguments":tool.arguments}),
            )?;
            let item = response_function_item(
                context.ok_or_else(|| error("$", "Responses request context is required"))?,
                json!({"id":format!("fc_{}", tool.id),"type":"function_call","status":"completed","call_id":tool.id,"name":tool.name,"arguments":tool.arguments}),
                &tool.name,
            );
            emit(
                output,
                Some("response.output_item.done"),
                &json!({"type":"response.output_item.done","output_index":output_index,"item":item}),
            )?;
            items.push(item);
        }
        let cached = nested_usage_count(usage, "prompt_tokens_details", "cached_tokens")?;
        let cache_write = nested_usage_count(usage, "prompt_tokens_details", "cache_write_tokens")?;
        let reasoning = nested_usage_count(usage, "completion_tokens_details", "reasoning_tokens")?;
        let status = if reason == "length" {
            "incomplete"
        } else {
            "completed"
        };
        let response_usage = response_usage(input, output_tokens, cached, cache_write, reasoning)?;
        let context = context.ok_or_else(|| error("$", "Responses request context is required"))?;
        let mut response = response_base(
            &self.id,
            self.created.unwrap_or_else(created_now),
            status,
            items,
            response_usage,
            context,
        );
        if let Some(tier) = &self.service_tier {
            response["service_tier"] = json!(tier);
        }
        if reason == "length" {
            response["incomplete_details"] = json!({"reason":"max_output_tokens"});
        }
        let event = if reason == "length" {
            "response.incomplete"
        } else {
            "response.completed"
        };
        emit(
            output,
            Some(event),
            &json!({"type":event,"response":response}),
        )
    }

    fn finish_messages(
        &self,
        output: &mut Vec<u8>,
        reason: &str,
        input: u64,
        output_tokens: u64,
    ) -> Result<(), ConversionError> {
        let stop_reason = match reason {
            "stop" => "end_turn",
            "length" => "max_tokens",
            "tool_calls" => "tool_use",
            _ => return Err(error("$", "unsupported finish reason")),
        };
        let client_usage = messages_usage(input, 0, &self.usage)?;
        for (index, tool) in self.tools.iter().enumerate() {
            let parsed: Value = serde_json::from_str(&tool.arguments).map_err(|_| {
                error(
                    format!("$.tool_calls[{index}].arguments"),
                    "invalid tool arguments",
                )
            })?;
            if !parsed.is_object() {
                return Err(error(
                    format!("$.tool_calls[{index}].arguments"),
                    "tool arguments must be an object",
                ));
            }
        }
        emit(
            output,
            Some("message_start"),
            &json!({"type":"message_start","message":{"id":self.id,"type":"message","role":"assistant","model":self.public_model.as_deref().unwrap_or(&self.model),"content":[],"stop_reason":null,"stop_sequence":null,"usage":client_usage}}),
        )?;
        let mut index = 0;
        if self.text_started {
            emit(
                output,
                Some("content_block_start"),
                &json!({"type":"content_block_start","index":index,"content_block":{"type":"text","text":""}}),
            )?;
            emit(
                output,
                Some("content_block_delta"),
                &json!({"type":"content_block_delta","index":index,"delta":{"type":"text_delta","text":self.text}}),
            )?;
            emit(
                output,
                Some("content_block_stop"),
                &json!({"type":"content_block_stop","index":index}),
            )?;
            index += 1;
        }
        for tool in &self.tools {
            emit(
                output,
                Some("content_block_start"),
                &json!({"type":"content_block_start","index":index,"content_block":{"type":"tool_use","id":tool.id,"name":tool.name,"input":{}}}),
            )?;
            emit(
                output,
                Some("content_block_delta"),
                &json!({"type":"content_block_delta","index":index,"delta":{"type":"input_json_delta","partial_json":tool.arguments}}),
            )?;
            emit(
                output,
                Some("content_block_stop"),
                &json!({"type":"content_block_stop","index":index}),
            )?;
            index += 1;
        }
        emit(
            output,
            Some("message_delta"),
            &json!({"type":"message_delta","delta":{"stop_reason":stop_reason,"stop_sequence":null},"usage":{"output_tokens":output_tokens}}),
        )?;
        emit(
            output,
            Some("message_stop"),
            &json!({"type":"message_stop"}),
        )
    }
}

fn index(value: &Value, path: &str) -> Result<usize, ConversionError> {
    value
        .as_u64()
        .and_then(|index| usize::try_from(index).ok())
        .ok_or_else(|| error(path, "expected non-negative index"))
}

fn bounded_string<'a>(
    value: &'a Value,
    path: &str,
    max_bytes: usize,
) -> Result<&'a str, ConversionError> {
    let text = required_string(value, path)?;
    if text.len() > max_bytes {
        return Err(error(path, "identifier exceeds size limit"));
    }
    Ok(text)
}

fn bounded_model<'a>(
    value: &'a Value,
    path: &str,
    max_bytes: usize,
) -> Result<&'a str, ConversionError> {
    let model = bounded_string(value, path, max_bytes)?;
    if model.trim().is_empty() {
        return Err(error(path, "expected non-blank model"));
    }
    Ok(model)
}

fn chat_chunk(
    id: &str,
    model: &str,
    created: u64,
    delta: Value,
    finish: Option<&str>,
    usage: Option<Value>,
) -> Value {
    let choices = if usage.is_some() {
        json!([])
    } else {
        json!([{"index":0,"delta":delta,"finish_reason":finish}])
    };
    let mut output = json!({"id":id,"object":"chat.completion.chunk","created":created,"model":model,"choices":choices});
    if let Some(usage) = usage {
        output["usage"] = usage;
    }
    output
}

fn emit(output: &mut Vec<u8>, event: Option<&str>, value: &Value) -> Result<(), ConversionError> {
    if let Some(event) = event {
        output.extend_from_slice(b"event: ");
        output.extend_from_slice(event.as_bytes());
        output.push(b'\n');
    }
    output.extend_from_slice(b"data: ");
    output.extend_from_slice(
        &serde_json::to_vec(value).map_err(|_| error("$", "cannot encode SSE event"))?,
    );
    output.extend_from_slice(b"\n\n");
    Ok(())
}
