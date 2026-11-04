use super::{MAX_RESPONSE_BYTES, output, usage};
use crate::{
    adapters::bounded,
    engine::{
        EngineError, Invocation, InvocationOutcome, ModelDelta, ModelResponse, RunContext, Usage,
    },
};
use serde_json::{Map, Value};

// Source: Go maxFailedOutputDrainBytes; after an output observer fails, read only a bounded tail for metering.
const MAX_FAILED_DRAIN_BYTES: usize = 256 << 10;

#[derive(Default)]
struct Parser {
    buffer: Vec<u8>,
    raw: Vec<u8>,
    content: String,
    reasoning: String,
    ended: bool,
    guard: output::TextGuard,
    output_error: Option<EngineError>,
    emit_error: Option<EngineError>,
    emit_error_at: usize,
}

pub(super) async fn consume(
    mut response: reqwest::Response,
    ctx: &RunContext,
    invocation: &Invocation,
    provider: String,
) -> InvocationOutcome {
    let mut parser = Parser::default();
    let mut copy_error = None;
    loop {
        let chunk = bounded(ctx, async {
            response
                .chunk()
                .await
                .map_err(|_| output::error("read gateway invocation stream"))
        })
        .await;
        match chunk {
            Ok(Some(chunk)) => {
                if let Some(observer) = &invocation.on_native_delta
                    && let Err(error) = observer(chunk.to_vec())
                {
                    copy_error = Some(error);
                    break;
                }
                if let Err(error) = parser.push(&chunk, invocation) {
                    copy_error = Some(error);
                    break;
                }
            }
            Ok(None) => break,
            Err(error) => {
                copy_error = Some(error);
                break;
            }
        }
    }
    let mut result = ModelResponse {
        output: parser.content.clone(),
        reasoning: parser.reasoning.clone(),
        ..Default::default()
    };
    if invocation.allow_native_tools {
        result.native_stream_response = String::from_utf8_lossy(&parser.raw).into();
    }
    let native = stream_usage(&parser.raw, &invocation.protocol);
    let valid_usage = usage::valid(&native);
    if valid_usage {
        result.usage = Usage { provider, native };
    }
    let finish_error = parser.finish(invocation).err();
    let error = parser
        .emit_error
        .or(copy_error)
        .or(finish_error)
        .or_else(|| (!valid_usage).then(|| output::error("attempt stream missing usage")))
        .or_else(|| {
            (result.output.trim().is_empty()
                && !(invocation.allow_native_tools && parser.output_error.is_some()))
            .then(|| output::error("attempt stream has no answer"))
        });
    InvocationOutcome {
        response: result,
        error,
    }
}

impl Parser {
    fn push(&mut self, chunk: &[u8], invocation: &Invocation) -> Result<(), EngineError> {
        if let Some(error) = &self.emit_error
            && self.raw.len() + chunk.len() > self.emit_error_at + MAX_FAILED_DRAIN_BYTES
        {
            return Err(error.clone());
        }
        if self.raw.len() + chunk.len() > MAX_RESPONSE_BYTES {
            return Err(output::error("provider stream exceeds limit"));
        }
        self.raw.extend_from_slice(chunk);
        self.buffer.extend_from_slice(chunk);
        while let Some((index, width)) = frame_boundary(&self.buffer) {
            let frame: Vec<u8> = self.buffer.drain(..index + width).collect();
            self.frame(&frame[..index], invocation)?;
        }
        Ok(())
    }
    fn frame(&mut self, raw: &[u8], invocation: &Invocation) -> Result<(), EngineError> {
        let raw = std::str::from_utf8(raw).map_err(|_| output::error("invalid provider UTF-8"))?;
        let data: Vec<&str> = raw
            .lines()
            .filter_map(|line| {
                line.strip_prefix("data:")
                    .map(|text| text.strip_prefix(' ').unwrap_or(text))
            })
            .collect();
        if data.is_empty() {
            return Ok(());
        }
        let data = data.join("\n");
        if data.trim() == "[DONE]" {
            self.ended = true;
            return Ok(());
        }
        let value: Value =
            serde_json::from_str(&data).map_err(|_| output::error("invalid provider JSON"))?;
        if !value["error"].is_null() || value["type"] == "error" {
            return Err(output::error("provider stream error"));
        }
        if output::tool_output(&value, &invocation.protocol) {
            self.output_error = Some(output::error(output::TOOL_OUTPUT));
        }
        let (mut content, mut reasoning, terminal) = output::delta(
            &value,
            &invocation.protocol,
            !invocation.require_live_output,
        )?;
        if value["type"] == "response.completed" {
            if !self.content.is_empty() {
                content.clear();
            }
            if !self.reasoning.is_empty() {
                reasoning.clear();
            }
        }
        self.append("reasoning", &reasoning, invocation)?;
        self.append("content", &content, invocation)?;
        if terminal {
            self.ended = true;
        }
        Ok(())
    }
    fn append(
        &mut self,
        kind: &str,
        text: &str,
        invocation: &Invocation,
    ) -> Result<(), EngineError> {
        if text.is_empty() {
            return Ok(());
        }
        if self.ended || text.len() + self.content.len() + self.reasoning.len() > MAX_RESPONSE_BYTES
        {
            return Err(output::error("invalid answer delta"));
        }
        if kind == "content" {
            self.content.push_str(text);
        } else {
            self.reasoning.push_str(text);
        }
        if self.output_error.is_some() && !invocation.allow_native_tools {
            return Ok(());
        }
        let admitted = if kind == "content" && !invocation.allow_native_tools {
            match self.guard.push(text, false) {
                Ok(text) => text,
                Err(error) => {
                    self.output_error = Some(error);
                    self.guard.take_admitted()
                }
            }
        } else {
            text.into()
        };
        if self.emit_error.is_none()
            && !admitted.is_empty()
            && let Some(observer) = &invocation.on_delta
        {
            self.emit_error = observer(ModelDelta {
                kind: kind.into(),
                delta: admitted,
            })
            .err();
            if self.emit_error.is_some() {
                self.emit_error_at = self.raw.len();
            }
        }
        Ok(())
    }
    fn finish(&mut self, invocation: &Invocation) -> Result<(), EngineError> {
        if self.buffer.iter().any(|byte| !byte.is_ascii_whitespace()) {
            return Err(output::error("incomplete provider event"));
        }
        if !self.ended {
            return Err(output::error("provider stream missing terminal"));
        }
        if !invocation.allow_native_tools
            && let Some(error) = &self.output_error
        {
            return Err(error.clone());
        }
        let text = self.guard.push("", true)?;
        if !text.is_empty()
            && self.emit_error.is_none()
            && let Some(observer) = &invocation.on_delta
        {
            self.emit_error = observer(ModelDelta {
                kind: "content".into(),
                delta: text,
            })
            .err();
        }
        match &self.emit_error {
            Some(error) => Err(error.clone()),
            None => Ok(()),
        }
    }
}
fn frame_boundary(buffer: &[u8]) -> Option<(usize, usize)> {
    let lf = buffer
        .windows(2)
        .position(|bytes| bytes == b"\n\n")
        .map(|index| (index, 2));
    let crlf = buffer
        .windows(4)
        .position(|bytes| bytes == b"\r\n\r\n")
        .map(|index| (index, 4));
    match (lf, crlf) {
        (Some(a), Some(b)) => Some(if a.0 < b.0 { a } else { b }),
        (Some(a), None) | (None, Some(a)) => Some(a),
        _ => None,
    }
}
fn stream_usage(raw: &[u8], protocol: &str) -> Value {
    let mut merged = Map::new();
    for line in raw.split(|byte| *byte == b'\n') {
        let Ok(line) = std::str::from_utf8(line) else {
            continue;
        };
        let Some(data) = line.trim().strip_prefix("data:") else {
            continue;
        };
        let Ok(value) = serde_json::from_str::<Value>(data.trim()) else {
            continue;
        };
        let usage = match protocol {
            "openai_responses" => &value["response"]["usage"],
            "anthropic_messages" if !value["usage"].is_object() => &value["message"]["usage"],
            "anthropic_messages" | "openai_chat_completions" => &value["usage"],
            _ => continue,
        };
        if let Some(fields) = usage.as_object() {
            merged.extend(fields.clone());
        }
    }
    if merged.is_empty() {
        Value::Null
    } else {
        Value::Object(merged)
    }
}
