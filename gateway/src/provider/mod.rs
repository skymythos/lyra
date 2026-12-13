//! Provider transport contracts shared by the eventual proxy implementation.
//!
//! [`ProtocolObserver`] is deliberately independent of an HTTP body. A
//! transport can pass every byte read from an upstream SSE response to it and
//! use the returned activity/terminal observations to manage its idle timer
//! and usage report. Keeping it byte-oriented also makes chunk boundaries an
//! implementation detail rather than a provider compatibility hazard.

use crate::usage::{NativeTextProtocol, native_text_usage_complete};
use serde_json::{Map, Value};

pub(crate) mod transport;

/// The only terminal states that a provider SSE protocol can authoritatively
/// establish. Transport failures and client cancellation are owned by the
/// caller, because they cannot be inferred from provider bytes.
#[derive(Clone, Copy, Debug, Eq, PartialEq)]
pub enum Outcome {
    /// The provider sent a recognized successful terminal frame.
    Success,
    /// The provider sent an explicit error or failed/incomplete terminal frame.
    UpstreamError,
}

/// Raw provider usage and model information observed in valid JSON frames.
///
/// The gateway intentionally does not normalize or price these values: their
/// dialect remains the provider's responsibility and Platform owns billing.
#[derive(Clone, Debug, Default, PartialEq)]
pub struct UsageSnapshot {
    /// The most recent cumulative value for each usage field, with nested
    /// objects deep-merged across frames.
    pub usage: Map<String, Value>,
    /// First non-empty model identifier encountered in a provider response.
    pub response_model: Option<String>,
}

/// Facts newly discovered while consuming one chunk.
#[derive(Clone, Copy, Debug, Default, Eq, PartialEq)]
pub struct Observation {
    /// A complete valid protocol frame or protocol heartbeat was received.
    pub activity: bool,
    /// A terminal state discovered in this chunk. The first terminal frame is
    /// authoritative and is never overwritten by later bytes.
    pub terminal: Option<Outcome>,
    /// This chunk contains the first meaningful model output candidate rather
    /// than protocol metadata such as an assistant role or heartbeat.
    pub output_delta: bool,
}

/// Incremental parser and classifier for OpenAI, Anthropic, and Gemini SSE.
///
/// `observe` accepts arbitrary transport chunks. It waits for a complete SSE
/// `data:` line before decoding it, therefore JSON split across transport
/// reads cannot be mistaken for malformed provider output. A trailing line
/// without `\n` remains buffered until a later call, matching the Go baseline.
#[derive(Clone, Debug, Default)]
pub struct ProtocolObserver {
    line_buffer: Vec<u8>,
    event_name: Option<String>,
    outcome: Option<Outcome>,
    message_started: bool,
    native_text_protocol: Option<NativeTextProtocol>,
    native_final_usage: bool,
    native_failure_usage: bool,
    native_terminal_seen: bool,
    native_usage_sealed: bool,
    usage: UsageSnapshot,
}

impl ProtocolObserver {
    /// Creates an empty incremental SSE observer.
    #[must_use]
    pub fn new() -> Self {
        Self::default()
    }

    pub(crate) fn new_native_text(protocol: NativeTextProtocol) -> Self {
        Self {
            native_text_protocol: Some(protocol),
            ..Self::default()
        }
    }

    /// Consumes bytes from an upstream SSE body.
    ///
    /// Invalid JSON is intentionally neither activity nor a terminal state.
    /// That preserves the Go gateway's idle-timeout safety property: arbitrary
    /// bytes cannot keep an unhealthy upstream request alive indefinitely.
    pub fn observe(&mut self, chunk: &[u8]) -> Observation {
        self.line_buffer.extend_from_slice(chunk);
        let mut observation = Observation::default();

        while let Some(line) = take_line(&mut self.line_buffer) {
            self.observe_line(&line, &mut observation);
        }

        observation
    }

    /// Returns the first terminal provider outcome, if any.
    #[must_use]
    pub const fn outcome(&self) -> Option<Outcome> {
        self.outcome
    }

    /// Returns raw usage and response-model information accumulated so far.
    #[must_use]
    pub const fn usage(&self) -> &UsageSnapshot {
        &self.usage
    }

    pub(crate) fn native_usage_ready(&self) -> bool {
        self.native_text_protocol.is_none() || self.native_final_usage
    }

    pub(crate) fn native_failure_usage_ready(&self) -> bool {
        self.native_text_protocol.is_none() || self.native_failure_usage
    }

    fn observe_line(&mut self, line: &[u8], observation: &mut Observation) {
        let line = strip_line_ending(line);
        if line.is_empty() {
            if self.event_name.as_deref().is_some_and(is_heartbeat_event) {
                observation.activity = true;
            }
            self.event_name = None;
            return;
        }

        if line.starts_with(b":") {
            observation.activity = true;
            return;
        }

        let (field, value) = split_field(line);
        match field {
            b"event" => self.event_name = Some(trim_ascii(value)),
            b"data" => self.observe_payload(value, observation),
            _ => {}
        }
    }

    fn observe_payload(&mut self, payload: &[u8], observation: &mut Observation) {
        let payload = trim_ascii_bytes(payload);
        if payload == b"[DONE]" {
            observation.activity = true;
            if self
                .native_text_protocol
                .is_some_and(|protocol| protocol != NativeTextProtocol::Chat)
            {
                return;
            }
            if self.native_text_protocol.is_some() {
                self.native_terminal_seen = true;
                self.native_usage_sealed = true;
            }
            self.record_terminal(Outcome::Success, observation);
            return;
        }
        if payload.is_empty() {
            return;
        }

        let Ok(frame) = serde_json::from_slice::<Value>(payload) else {
            return;
        };
        let Some(object) = frame.as_object() else {
            return;
        };

        observation.activity = true;
        let kind = object.get("type").and_then(Value::as_str);
        let event_matches = self
            .event_name
            .as_deref()
            .is_none_or(|name| Some(name) == kind);
        if let Some(protocol) = self.native_text_protocol {
            self.observe_native_text(protocol, &frame, event_matches);
        } else if self.message_started {
            // Only a live Messages delta owns usage. Nested tool content and
            // frames after message_stop cannot change the billable snapshot.
            if self.outcome.is_none()
                && event_matches
                && kind == Some("message_delta")
                && let Some(update) = object.get("usage").and_then(Value::as_object)
            {
                merge_usage(&mut self.usage.usage, update);
                apply_message_input_correction(&frame, &mut self.usage.usage);
            }
        } else if self.outcome.is_none()
            && event_matches
            && kind == Some("message_start")
            && let Some(message) = object.get("message").and_then(Value::as_object)
        {
            self.message_started = true;
            observe_usage_fields(message, &mut self.usage);
        } else {
            observe_usage(&frame, &mut self.usage);
        }
        observation.output_delta |= is_output_delta(object);
        let success = self.native_text_protocol.map_or_else(
            || is_success_terminal(self.event_name.as_deref(), object),
            |protocol| native_success_terminal(protocol, object, event_matches),
        );
        if is_upstream_error(self.event_name.as_deref(), object) {
            self.record_terminal(Outcome::UpstreamError, observation);
        } else if success {
            self.record_terminal(Outcome::Success, observation);
        }
    }

    fn observe_native_text(
        &mut self,
        protocol: NativeTextProtocol,
        frame: &Value,
        event_matches: bool,
    ) {
        let Some(object) = frame.as_object() else {
            return;
        };
        if self.native_usage_sealed {
            return;
        }
        let terminal = native_success_terminal(protocol, object, event_matches);
        if is_upstream_error(self.event_name.as_deref(), object) {
            let owner = match protocol {
                NativeTextProtocol::Responses => object.get("response").and_then(Value::as_object),
                _ => Some(object),
            };
            if let Some(owner) = owner {
                let keys: &[&str] = if protocol == NativeTextProtocol::Gemini {
                    &["usageMetadata", "usage_metadata"]
                } else {
                    &["usage"]
                };
                observe_native_usage_fields(owner, keys, &mut self.usage);
                if let Some(usage) = keys
                    .iter()
                    .find_map(|key| owner.get(*key))
                    .and_then(Value::as_object)
                {
                    self.native_failure_usage = native_text_usage_complete(protocol, usage);
                    if self.native_failure_usage {
                        self.usage.usage = usage.clone();
                    }
                }
            }
            self.native_usage_sealed = true;
            return;
        }
        match protocol {
            NativeTextProtocol::Chat => {
                observe_native_usage_fields(object, &["usage"], &mut self.usage);
                if (terminal || self.native_terminal_seen)
                    && let Some(usage) = object.get("usage").and_then(Value::as_object)
                {
                    self.native_final_usage = native_text_usage_complete(protocol, usage);
                    if self.native_final_usage {
                        self.usage.usage = usage.clone();
                    }
                    self.native_usage_sealed = true;
                }
            }
            NativeTextProtocol::Responses => {
                let kind = object.get("type").and_then(Value::as_str);
                if event_matches && kind.is_some_and(|kind| kind.starts_with("response.")) {
                    if let Some(response) = object.get("response").and_then(Value::as_object) {
                        observe_native_usage_fields(response, &["usage"], &mut self.usage);
                        if kind == Some("response.completed")
                            && let Some(usage) = response.get("usage").and_then(Value::as_object)
                        {
                            self.native_final_usage = native_text_usage_complete(protocol, usage);
                            if self.native_final_usage {
                                self.usage.usage = usage.clone();
                            }
                        }
                    }
                    if matches!(
                        kind,
                        Some("response.completed" | "response.failed" | "response.incomplete")
                    ) {
                        self.native_usage_sealed = true;
                    }
                }
            }
            NativeTextProtocol::Messages => {
                if !event_matches || self.outcome.is_some() {
                    return;
                }
                match object.get("type").and_then(Value::as_str) {
                    Some("message_start") if !self.message_started => {
                        if let Some(message) = object.get("message").and_then(Value::as_object) {
                            self.message_started = true;
                            observe_native_usage_fields(message, &["usage"], &mut self.usage);
                        }
                    }
                    Some("message_delta") if self.message_started => {
                        observe_native_usage_fields(object, &["usage"], &mut self.usage);
                        if let Some(output) = object
                            .get("usage")
                            .and_then(Value::as_object)
                            .and_then(|usage| usage.get("output_tokens"))
                        {
                            self.native_final_usage = true;
                            self.usage
                                .usage
                                .insert("output_tokens".to_owned(), output.clone());
                        }
                        apply_message_input_correction(frame, &mut self.usage.usage);
                    }
                    Some("message_stop") if self.message_started => {
                        self.native_usage_sealed = true;
                    }
                    _ => {}
                }
            }
            NativeTextProtocol::Gemini => {
                observe_native_usage_fields(
                    object,
                    &["usageMetadata", "usage_metadata"],
                    &mut self.usage,
                );
                if (terminal || self.native_terminal_seen)
                    && let Some(usage) = object
                        .get("usageMetadata")
                        .or_else(|| object.get("usage_metadata"))
                        .and_then(Value::as_object)
                {
                    self.native_final_usage = native_text_usage_complete(protocol, usage);
                    if self.native_final_usage {
                        self.usage.usage = usage.clone();
                    }
                    self.native_usage_sealed = true;
                }
            }
        }
        self.native_terminal_seen |= terminal;
    }

    fn record_terminal(&mut self, outcome: Outcome, observation: &mut Observation) {
        if self.outcome.is_none() {
            self.outcome = Some(outcome);
            observation.terminal = Some(outcome);
        }
    }
}

fn native_success_terminal(
    protocol: NativeTextProtocol,
    object: &Map<String, Value>,
    event_matches: bool,
) -> bool {
    match protocol {
        NativeTextProtocol::Chat => openai_finished(object),
        NativeTextProtocol::Responses => {
            event_matches
                && object.get("type").and_then(Value::as_str) == Some("response.completed")
        }
        NativeTextProtocol::Messages => {
            event_matches && object.get("type").and_then(Value::as_str) == Some("message_stop")
        }
        NativeTextProtocol::Gemini => gemini_finished(object),
    }
}

fn is_output_delta(frame: &Map<String, Value>) -> bool {
    if frame_type(frame).is_some_and(|kind| kind.ends_with(".delta"))
        && frame.get("delta").is_some_and(meaningful_value)
    {
        return true;
    }
    if frame_type(frame).as_deref() == Some("content_block_delta")
        && frame.get("delta").is_some_and(meaningful_value)
    {
        return true;
    }
    if frame
        .get("choices")
        .and_then(Value::as_array)
        .is_some_and(|choices| {
            choices.iter().any(|choice| {
                choice
                    .get("delta")
                    .is_some_and(|delta| meaningful_fields(delta, OPENAI_OUTPUT_FIELDS))
            })
        })
    {
        return true;
    }
    frame
        .get("candidates")
        .and_then(Value::as_array)
        .is_some_and(|candidates| {
            candidates.iter().any(|candidate| {
                candidate
                    .get("content")
                    .and_then(|content| content.get("parts"))
                    .and_then(Value::as_array)
                    .is_some_and(|parts| parts.iter().any(meaningful_value))
            })
        })
}

const OPENAI_OUTPUT_FIELDS: &[&str] = &[
    "content",
    "refusal",
    "reasoning_content",
    "tool_calls",
    "function_call",
];

fn meaningful_fields(value: &Value, fields: &[&str]) -> bool {
    fields
        .iter()
        .any(|field| value.get(*field).is_some_and(meaningful_value))
}

fn meaningful_value(value: &Value) -> bool {
    match value {
        Value::Null => false,
        Value::Bool(_) | Value::Number(_) => true,
        Value::String(value) => !value.is_empty(),
        Value::Array(values) => values.iter().any(meaningful_value),
        Value::Object(value) => value.values().any(meaningful_value),
    }
}

fn take_line(buffer: &mut Vec<u8>) -> Option<Vec<u8>> {
    let newline = buffer.iter().position(|byte| *byte == b'\n')?;
    Some(buffer.drain(..=newline).collect())
}

fn strip_line_ending(line: &[u8]) -> &[u8] {
    let line = line.strip_suffix(b"\n").unwrap_or(line);
    line.strip_suffix(b"\r").unwrap_or(line)
}

fn split_field(line: &[u8]) -> (&[u8], &[u8]) {
    let Some(separator) = line.iter().position(|byte| *byte == b':') else {
        return (line, b"");
    };
    let field = &line[..separator];
    let mut value = &line[separator + 1..];
    if value.starts_with(b" ") {
        value = &value[1..];
    }
    (field, value)
}

fn trim_ascii(value: &[u8]) -> String {
    String::from_utf8_lossy(trim_ascii_bytes(value)).into_owned()
}

fn trim_ascii_bytes(value: &[u8]) -> &[u8] {
    let start = value
        .iter()
        .position(|byte| !byte.is_ascii_whitespace())
        .unwrap_or(value.len());
    let end = value
        .iter()
        .rposition(|byte| !byte.is_ascii_whitespace())
        .map_or(start, |index| index + 1);
    &value[start..end]
}

fn is_heartbeat_event(event_name: &str) -> bool {
    matches!(
        event_name.trim().to_ascii_lowercase().as_str(),
        "ping" | "heartbeat" | "keepalive" | "keep-alive"
    )
}

fn is_upstream_error(event_name: Option<&str>, frame: &Map<String, Value>) -> bool {
    if event_name.is_some_and(|name| name.eq_ignore_ascii_case("error")) {
        return true;
    }
    if frame.get("error").is_some_and(|value| !value.is_null()) {
        return true;
    }
    let frame_type = frame_type(frame);
    matches!(
        frame_type.as_deref(),
        Some("error" | "response.failed" | "response.incomplete")
    ) || event_name.is_some_and(|name| {
        name.eq_ignore_ascii_case("response.failed")
            || name.eq_ignore_ascii_case("response.incomplete")
    })
}

fn is_success_terminal(event_name: Option<&str>, frame: &Map<String, Value>) -> bool {
    if event_name.is_some_and(|name| {
        name.eq_ignore_ascii_case("message_stop") || name.eq_ignore_ascii_case("response.completed")
    }) {
        return true;
    }
    matches!(
        frame_type(frame).as_deref(),
        Some("message_stop" | "response.completed")
    ) || openai_finished(frame)
        || gemini_finished(frame)
}

fn frame_type(frame: &Map<String, Value>) -> Option<String> {
    frame
        .get("type")
        .and_then(Value::as_str)
        .map(|value| value.trim().to_ascii_lowercase())
}

fn openai_finished(frame: &Map<String, Value>) -> bool {
    frame
        .get("choices")
        .and_then(Value::as_array)
        .is_some_and(|choices| {
            choices.iter().any(|choice| {
                choice
                    .as_object()
                    .and_then(|choice| choice.get("finish_reason"))
                    .and_then(Value::as_str)
                    .is_some_and(|reason| !reason.trim().is_empty())
            })
        })
}

fn gemini_finished(frame: &Map<String, Value>) -> bool {
    frame
        .get("candidates")
        .and_then(Value::as_array)
        .is_some_and(|candidates| {
            candidates.iter().any(|candidate| {
                let Some(candidate) = candidate.as_object() else {
                    return false;
                };
                ["finishReason", "finish_reason"].into_iter().any(|field| {
                    candidate
                        .get(field)
                        .and_then(Value::as_str)
                        .is_some_and(|reason| !reason.trim().is_empty())
                })
            })
        })
}

// A Messages start event may contain a provisional input count. Only an
// explicit top-level delta can replace it, including a correction to zero.
pub(crate) fn apply_message_input_correction(frame: &Value, usage: &mut Map<String, Value>) {
    if frame.get("type").and_then(Value::as_str) == Some("message_delta")
        && let Some(count) = frame.pointer("/usage/input_tokens").and_then(Value::as_u64)
    {
        usage.insert("input_tokens".into(), Value::from(count));
    }
}

fn observe_usage_fields(object: &Map<String, Value>, snapshot: &mut UsageSnapshot) {
    if snapshot.response_model.is_none() {
        snapshot.response_model = ["model", "modelVersion", "model_version"]
            .into_iter()
            .find_map(|field| object.get(field).and_then(Value::as_str))
            .map(str::trim)
            .filter(|model| !model.is_empty())
            .map(ToOwned::to_owned);
    }
    for field in ["usage", "usageMetadata", "usage_metadata"] {
        if let Some(usage) = object.get(field).and_then(Value::as_object) {
            merge_usage(&mut snapshot.usage, usage);
        }
    }
}

fn observe_native_usage_fields(
    object: &Map<String, Value>,
    usage_keys: &[&str],
    snapshot: &mut UsageSnapshot,
) {
    if snapshot.response_model.is_none() {
        snapshot.response_model = ["model", "modelVersion", "model_version"]
            .into_iter()
            .find_map(|field| object.get(field).and_then(Value::as_str))
            .map(str::trim)
            .filter(|model| !model.is_empty())
            .map(ToOwned::to_owned);
    }
    if let Some(usage) = usage_keys
        .iter()
        .find_map(|key| object.get(*key))
        .and_then(Value::as_object)
    {
        merge_usage(&mut snapshot.usage, usage);
    }
}

fn observe_usage(value: &Value, snapshot: &mut UsageSnapshot) {
    match value {
        Value::Object(object) => {
            observe_usage_fields(object, snapshot);
            for child in object.values() {
                observe_usage(child, snapshot);
            }
        }
        Value::Array(values) => {
            for child in values {
                observe_usage(child, snapshot);
            }
        }
        _ => {}
    }
}

fn merge_usage(destination: &mut Map<String, Value>, source: &Map<String, Value>) {
    for (key, source_value) in source {
        match (destination.get_mut(key), source_value) {
            (Some(Value::Object(destination_value)), Value::Object(source_value)) => {
                merge_usage(destination_value, source_value);
            }
            (Some(destination_value), Value::Number(source_number)) => {
                let replace = destination_value
                    .as_f64()
                    .zip(source_number.as_f64())
                    .is_none_or(|(current, next)| next > current);
                if replace {
                    *destination_value = source_value.clone();
                }
            }
            (_, source_value) => {
                destination.insert(key.clone(), source_value.clone());
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use super::{Outcome, ProtocolObserver};
    use crate::usage::NativeTextProtocol;
    use serde_json::json;

    #[test]
    fn observes_terminal_frames_in_one_chunk() {
        let cases = [
            ("done", b"data: [DONE]\n\n".as_slice(), Outcome::Success),
            (
                "openai finish reason",
                br#"data: {"choices":[{"finish_reason":"stop"}]}

"#,
                Outcome::Success,
            ),
            (
                "anthropic message stop",
                br#"event: message_stop
data: {"type":"message_stop"}

"#,
                Outcome::Success,
            ),
            (
                "gemini finish reason",
                br#"data: {"candidates":[{"finishReason":"STOP"}]}

"#,
                Outcome::Success,
            ),
            (
                "response failed",
                br#"event: response.failed
data: {"type":"response.failed"}

"#,
                Outcome::UpstreamError,
            ),
        ];

        for (name, stream, expected) in cases {
            let mut observer = ProtocolObserver::new();
            let observed = observer.observe(stream);
            assert_eq!(observed.terminal, Some(expected), "{name}");
            assert!(observed.activity, "{name}");
            assert_eq!(observer.outcome(), Some(expected), "{name}");
        }
    }

    #[test]
    fn distinguishes_model_output_from_stream_metadata() {
        let mut observer = ProtocolObserver::new();
        assert!(
            !observer
                .observe(
                    br#"data: {"choices":[{"delta":{"role":"assistant"}}]}

"#,
                )
                .output_delta
        );
        assert!(
            observer
                .observe(
                    br#"data: {"choices":[{"delta":{"content":"hi"}}]}

"#,
                )
                .output_delta
        );

        let mut observer = ProtocolObserver::new();
        assert!(
            observer
                .observe(
                    br#"data: {"candidates":[{"content":{"parts":[{"text":"hi"}]}}]}

"#,
                )
                .output_delta
        );
    }

    #[test]
    fn treats_errors_and_incomplete_responses_as_upstream_errors() {
        for stream in [
            br#"event: error
data: {"message":"provider failed"}

"#
            .as_slice(),
            br#"data: {"error":{"message":"provider failed"}}

"#,
            br#"data: {"type":"error"}

"#,
            br#"event: response.incomplete
data: {"type":"response.incomplete"}

"#,
        ] {
            let mut observer = ProtocolObserver::new();
            assert_eq!(
                observer.observe(stream).terminal,
                Some(Outcome::UpstreamError)
            );
        }
    }

    #[test]
    fn parses_one_json_data_line_split_across_transport_chunks() {
        let mut observer = ProtocolObserver::new();
        assert_eq!(
            observer
                .observe(b"event: response.completed\ndata: {\"type\":\"res")
                .terminal,
            None
        );
        let observed = observer.observe(b"ponse.completed\",\"response\":{\"model\":\"gpt-5\",\"usage\":{\"input_tokens\":3}}}\n\n");

        assert!(observed.activity);
        assert_eq!(observed.terminal, Some(Outcome::Success));
        assert_eq!(observer.usage().response_model.as_deref(), Some("gpt-5"));
        assert_eq!(observer.usage().usage.get("input_tokens"), Some(&json!(3)));
    }

    #[test]
    fn invalid_json_does_not_count_as_activity_or_terminal() {
        let mut observer = ProtocolObserver::new();
        let observed = observer.observe(b"event: error\ndata: {not-json}\n\n");
        assert_eq!(observed.terminal, None);
        assert!(!observed.activity);
        assert_eq!(observer.outcome(), None);
    }

    #[test]
    fn incomplete_lines_remain_buffered_until_terminated() {
        let mut observer = ProtocolObserver::new();
        assert_eq!(observer.observe(b"data: [DONE]").terminal, None);
        assert_eq!(observer.outcome(), None);

        let observed = observer.observe(b"\n\n");
        assert!(observed.activity);
        assert_eq!(observed.terminal, Some(Outcome::Success));
    }

    #[test]
    fn protocol_heartbeats_are_activity_but_not_terminal() {
        let mut observer = ProtocolObserver::new();
        assert_eq!(observer.observe(b": upstream alive\n").terminal, None);
        let heartbeat = observer.observe(b"event: ping\n\n");
        assert!(heartbeat.activity);
        assert_eq!(heartbeat.terminal, None);
        assert_eq!(observer.outcome(), None);
    }

    #[test]
    fn messages_delta_corrects_only_explicit_input_counts_before_stop() {
        let mut observer = ProtocolObserver::new();
        let stream = concat!(
            "data: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":106,\"cache_read_input_tokens\":4}}}\n\n",
            "data: {\"type\":\"message_delta\",\"usage\":{\"input_tokens\":53,\"output_tokens\":7}}\n\n",
            "data: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":8}}\n\n",
            "data: {\"type\":\"other\",\"nested\":{\"type\":\"message_delta\",\"usage\":{\"input_tokens\":999}}}\n\n",
        );
        for chunk in stream.as_bytes().chunks(7) {
            observer.observe(chunk);
        }
        assert_eq!(observer.usage().usage["input_tokens"], 53);
        assert_eq!(observer.usage().usage["cache_read_input_tokens"], 4);
        assert_eq!(observer.usage().usage["output_tokens"], 8);
        observer.observe(
            b"event: ping\ndata: {\"type\":\"message_delta\",\"usage\":{\"input_tokens\":997}}\n\n",
        );
        assert_eq!(observer.usage().usage["input_tokens"], 53);
        observer.observe(b"data: {\"type\":\"message_delta\",\"usage\":{\"input_tokens\":-1}}\n\n");
        assert_eq!(observer.usage().usage["input_tokens"], 53);
        observer.observe(b"data: {\"type\":\"message_stop\"}\n\n");
        observer
            .observe(b"data: {\"type\":\"message_delta\",\"usage\":{\"input_tokens\":998}}\n\n");
        assert_eq!(observer.usage().usage["input_tokens"], 53);
    }

    #[test]
    fn usage_is_merged_as_cumulative_raw_provider_data() {
        let mut observer = ProtocolObserver::new();
        observer.observe(
            br#"data: {"model":"claude","usage":{"input_tokens":10,"cache":{"five":2}}}

"#,
        );
        observer.observe(
            br#"data: {"usage":{"input_tokens":8,"output_tokens":3,"cache":{"one_hour":4}}}

"#,
        );

        assert_eq!(observer.usage().response_model.as_deref(), Some("claude"));
        assert_eq!(
            observer.usage().usage,
            json!({
                "input_tokens": 10,
                "output_tokens": 3,
                "cache": {"five": 2, "one_hour": 4}
            })
            .as_object()
            .unwrap()
            .clone()
        );
    }

    #[test]
    fn native_supply_sse_accepts_only_protocol_owned_usage() {
        let mut chat = ProtocolObserver::new_native_text(NativeTextProtocol::Chat);
        chat.observe(b"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"usage\":{\"prompt_tokens\":99,\"completion_tokens\":99}}]}}]}\n\n");
        assert!(chat.usage().usage.is_empty());
        chat.observe(b"data: {\"model\":\"chat\",\"usage\":{\"prompt_tokens\":4,\"completion_tokens\":2}}\n\n");
        assert_eq!(chat.usage().usage["prompt_tokens"], 4);

        let mut responses = ProtocolObserver::new_native_text(NativeTextProtocol::Responses);
        responses.observe(b"data: {\"type\":\"response.output_item.done\",\"item\":{\"usage\":{\"input_tokens\":99}}}\n\n");
        assert!(responses.usage().usage.is_empty());
        assert!(!responses.native_usage_ready());
        responses.observe(b"data: {\"type\":\"response.completed\",\"response\":{\"model\":\"responses\",\"usage\":{\"input_tokens\":4,\"output_tokens\":2}}}\n\n");
        assert!(responses.native_usage_ready());
        assert_eq!(responses.usage().usage["input_tokens"], 4);

        let mut messages = ProtocolObserver::new_native_text(NativeTextProtocol::Messages);
        messages.observe(b"data: {\"type\":\"message_start\",\"message\":{\"model\":\"messages\",\"usage\":{\"input_tokens\":4,\"output_tokens\":0}}}\n\n");
        messages.observe(b"data: {\"type\":\"content_block_delta\",\"delta\":{\"usage\":{\"output_tokens\":99}}}\n\n");
        assert!(!messages.native_usage_ready());
        messages.observe(b"data: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":2}}\n\n");
        assert!(messages.native_usage_ready());
        assert_eq!(messages.usage().usage["output_tokens"], 2);

        let mut gemini = ProtocolObserver::new_native_text(NativeTextProtocol::Gemini);
        gemini.observe(b"data: {\"candidates\":[{\"content\":{\"usageMetadata\":{\"promptTokenCount\":99}}}]}\n\n");
        assert!(gemini.usage().usage.is_empty());
        gemini.observe(
            b"data: {\"usageMetadata\":{\"promptTokenCount\":4,\"candidatesTokenCount\":2}}\n\n",
        );
        assert_eq!(gemini.usage().usage["promptTokenCount"], 4);
    }

    #[test]
    fn native_supply_final_usage_is_not_filled_or_changed_by_other_frames() {
        let mut responses = ProtocolObserver::new_native_text(NativeTextProtocol::Responses);
        responses.observe(b"data: {\"type\":\"response.created\",\"response\":{\"usage\":{\"input_tokens\":8,\"output_tokens\":2}}}\n\n");
        responses
            .observe(b"data: {\"type\":\"response.completed\",\"response\":{\"usage\":{}}}\n\n");
        assert!(!responses.native_usage_ready());
        responses.observe(b"data: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":99,\"output_tokens\":99}}}\n\n");
        assert!(!responses.native_usage_ready());
        assert_eq!(responses.usage().usage["input_tokens"], 8);

        let mut responses = ProtocolObserver::new_native_text(NativeTextProtocol::Responses);
        responses.observe(b"data: {\"type\":\"response.created\",\"response\":{\"usage\":{\"input_tokens\":99,\"output_tokens\":99}}}\n\n");
        responses.observe(b"data: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":8,\"output_tokens\":2}}}\n\n");
        responses.observe(b"data: {\"type\":\"response.in_progress\",\"response\":{\"usage\":{\"input_tokens\":100}}}\n\n");
        assert!(responses.native_usage_ready());
        assert_eq!(responses.usage().usage["input_tokens"], 8);

        let mut chat = ProtocolObserver::new_native_text(NativeTextProtocol::Chat);
        chat.observe(b"data: {\"choices\":[{\"finish_reason\":\"stop\"}]}\n\n");
        chat.observe(
            b"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":8,\"completion_tokens\":2}}\n\n",
        );
        chat.observe(b"data: {\"usage\":{\"prompt_tokens\":99,\"completion_tokens\":99}}\n\n");
        assert!(chat.native_usage_ready());
        assert_eq!(chat.usage().usage["prompt_tokens"], 8);

        let mut gemini = ProtocolObserver::new_native_text(NativeTextProtocol::Gemini);
        gemini.observe(b"data: {\"candidates\":[{\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":8,\"candidatesTokenCount\":2}}\n\n");
        gemini.observe(b"data: {\"usageMetadata\":{\"promptTokenCount\":99}}\n\n");
        assert!(gemini.native_usage_ready());
        assert_eq!(gemini.usage().usage["promptTokenCount"], 8);

        let mut messages = ProtocolObserver::new_native_text(NativeTextProtocol::Messages);
        messages.observe(b"data: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":8,\"output_tokens\":0}}}\n\n");
        messages.observe(b"data: [DONE]\n\n");
        assert_eq!(messages.outcome(), None);
        messages.observe(b"data: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":2}}\n\n");
        messages.observe(b"data: {\"type\":\"content_block_delta\",\"choices\":[{\"finish_reason\":\"stop\"}],\"candidates\":[{\"finishReason\":\"STOP\"}]}\n\n");
        assert_eq!(messages.outcome(), None);
        messages.observe(b"data: {\"type\":\"message_stop\"}\n\n");
        assert_eq!(messages.outcome(), Some(Outcome::Success));
    }

    #[test]
    fn native_supply_protocol_terminal_and_failure_usage_are_independent() {
        for (protocol, foreign) in [
            (
                NativeTextProtocol::Chat,
                b"data: {\"type\":\"response.completed\"}\n\n".as_slice(),
            ),
            (
                NativeTextProtocol::Responses,
                b"data: {\"choices\":[{\"finish_reason\":\"stop\"}]}\n\n".as_slice(),
            ),
            (
                NativeTextProtocol::Messages,
                b"data: {\"choices\":[{\"finish_reason\":\"stop\"}]}\n\n".as_slice(),
            ),
            (
                NativeTextProtocol::Gemini,
                b"data: {\"choices\":[{\"finish_reason\":\"stop\"}]}\n\n".as_slice(),
            ),
        ] {
            let mut observer = ProtocolObserver::new_native_text(protocol);
            observer.observe(foreign);
            assert_eq!(observer.outcome(), None, "{protocol:?}");
        }
        for (tail, ready, expected_input) in [
            (b"data: {\"type\":\"response.failed\",\"response\":{\"usage\":{}}}\n\n".as_slice(), false, 8),
            (b"data: {\"type\":\"response.failed\",\"response\":{\"usage\":{\"input_tokens\":4,\"output_tokens\":2}}}\n\n".as_slice(), true, 4),
            (b"data: {\"type\":\"response.incomplete\",\"response\":{\"usage\":{\"input_tokens\":4}}}\n\n".as_slice(), false, 8),
        ] {
            let mut observer = ProtocolObserver::new_native_text(NativeTextProtocol::Responses);
            observer.observe(b"data: {\"type\":\"response.created\",\"response\":{\"usage\":{\"input_tokens\":8,\"output_tokens\":3}}}\n\n");
            observer.observe(tail);
            assert_eq!(observer.outcome(), Some(Outcome::UpstreamError));
            assert_eq!(observer.native_failure_usage_ready(), ready);
            assert_eq!(observer.usage().usage["input_tokens"], expected_input);
        }
    }

    #[test]
    fn first_terminal_is_authoritative() {
        let mut observer = ProtocolObserver::new();
        let observed = observer.observe(b"data: [DONE]\n\nevent: error\ndata: {}\n\n");
        assert_eq!(observed.terminal, Some(Outcome::Success));
        assert_eq!(observer.outcome(), Some(Outcome::Success));
    }
}
