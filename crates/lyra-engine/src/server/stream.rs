//! Serialize streaming output under one lock; defer native terminal state until reporting and usage aggregation complete.
use super::{drain::Guard, projection, wire::*};
use crate::engine::{EngineError, Event, Execution, RunContext, RunRequest};
use axum::{
    body::Bytes,
    http::{HeaderValue, StatusCode},
    response::Response,
};
use base64::{Engine as _, engine::general_purpose::STANDARD};
use serde_json::{Value, json};
use std::{
    collections::{BTreeMap, BTreeSet},
    sync::{Arc, Mutex},
};
use tokio::sync::mpsc;
/// Go public streams allow 32 MiB and native frames 16 MiB; reserve separate space for errors/member terminal states.
const MAX_STREAM_BYTES: usize = 32 << 20;
const MAX_FRAME_BYTES: usize = 16 << 20;
const TERMINAL_BYTES: usize = 4096;
const MEMBER_TERMINAL_BYTES: usize = 1 << 20;
/// Allow at most 64 encoded frames per connection to prevent unbounded memory growth from slow clients.
const CHANNEL_CAPACITY: usize = 64;
#[derive(Clone)]
pub(super) struct Stream {
    pub state: Arc<Mutex<State>>,
}
pub(super) struct State {
    pub(super) sender: mpsc::Sender<Bytes>,
    pub(super) cancel: tokio_util::sync::CancellationToken,
    pub(super) path: String,
    pub(super) model: String,
    pub(super) execution_id: String,
    pub(super) private: bool,
    pub(super) collaboration: bool,
    pub(super) members: bool,
    pub(super) progress: bool,
    pub(super) native_final: bool,
    pub(super) closed: bool,
    pub(super) started: bool,
    pub(super) final_output: bool,
    pub(super) error: Option<EngineError>,
    pub(super) business_bytes: usize,
    pub(super) sequence: u64,
    pub(super) created: i64,
    pub(super) native_buf: Vec<u8>,
    pub(super) native_terminal: Option<(String, Value)>,
    pub(super) message_started: bool,
    pub(super) message_closed: bool,
    pub(super) tool_indexes: BTreeSet<i64>,
    pub(super) running: BTreeSet<String>,
    pub(super) member_states: BTreeMap<String, Value>,
    pub(super) member_order: Vec<String>,
    pub(super) member_sequence: u64,
    pub(super) response_started: bool,
    pub(super) response_text: String,
    pub(super) response_reasoning: String,
    pub(super) text_index: Option<usize>,
    pub(super) reasoning_index: Option<usize>,
    pub(super) next_index: usize,
}
pub(super) struct BodyState {
    receiver: mpsc::Receiver<Bytes>,
    guard: Arc<Guard>,
    bytes: usize,
    first: Option<Bytes>,
    log: Option<super::request_logging::RequestLog>,
    completed: bool,
}
impl Drop for BodyState {
    fn drop(&mut self) {
        self.guard.cancel.cancel();
        if let Some(log) = &self.log
            && !self.completed
        {
            log.fail("response_write_failed");
            log.finish(200, self.bytes, "interrupted");
        }
    }
}
impl Stream {
    pub(super) fn new(
        path: &str,
        model: &str,
        cancel: tokio_util::sync::CancellationToken,
        private: bool,
    ) -> (Self, mpsc::Receiver<Bytes>) {
        let (sender, receiver) = mpsc::channel(CHANNEL_CAPACITY);
        let state = State {
            sender,
            cancel,
            path: path.into(),
            model: model.into(),
            execution_id: String::new(),
            private,
            collaboration: false,
            members: false,
            progress: false,
            native_final: false,
            closed: false,
            started: false,
            final_output: false,
            error: None,
            business_bytes: 0,
            sequence: 0,
            created: 0,
            native_buf: Vec::new(),
            native_terminal: None,
            message_started: false,
            message_closed: false,
            tool_indexes: BTreeSet::new(),
            running: BTreeSet::new(),
            member_states: BTreeMap::new(),
            member_order: Vec::new(),
            member_sequence: 0,
            response_started: false,
            response_text: String::new(),
            response_reasoning: String::new(),
            text_index: None,
            reasoning_index: None,
            next_index: 0,
        };
        (
            Self {
                state: Arc::new(Mutex::new(state)),
            },
            receiver,
        )
    }
    pub(super) fn with<T>(&self, f: impl FnOnce(&mut State) -> T) -> Result<T, EngineError> {
        self.state
            .lock()
            .map(|mut s| f(&mut s))
            .map_err(|_| EngineError::Internal("stream_lock_failed".into()))
    }
    pub(super) fn attach(&self, ctx: &mut RunContext, request: &mut RunRequest) {
        let stream = self.clone();
        ctx.observer = Some(Arc::new(move |execution, event| {
            stream.with(|s| s.observe(&execution, &event))?
        }));
        let stream = self.clone();
        request.on_output = Some(Arc::new(move |delta| {
            let value = serde_json::to_value(delta)
                .map_err(|_| EngineError::Internal("output_encoding_failed".into()))?;
            stream.with(|s| s.output(value))?
        }));
        let stream = self.clone();
        request.on_native_output = Some(Arc::new(move |delta| {
            let value = serde_json::to_value(delta)
                .map_err(|_| EngineError::Internal("output_encoding_failed".into()))?;
            stream.with(|s| s.native(value))?
        }));
    }
    pub(super) fn response(
        receiver: mpsc::Receiver<Bytes>,
        guard: Arc<Guard>,
        members: bool,
        log: Option<super::request_logging::RequestLog>,
    ) -> Response {
        Self::response_with_first(receiver, guard, members, None, log)
    }
    pub(super) fn response_with_first(
        receiver: mpsc::Receiver<Bytes>,
        guard: Arc<Guard>,
        members: bool,
        first: Option<Bytes>,
        log: Option<super::request_logging::RequestLog>,
    ) -> Response {
        let body = futures_util::stream::unfold(
            BodyState {
                receiver,
                guard,
                bytes: 0,
                first,
                log,
                completed: false,
            },
            |mut state| async move {
                if let Some(first) = state.first.take() {
                    state.bytes += first.len();
                    return Some((Ok::<_, std::convert::Infallible>(first), state));
                }
                match state.receiver.recv().await {
                    Some(bytes) => {
                        state.bytes += bytes.len();
                        Some((Ok::<_, std::convert::Infallible>(bytes), state))
                    }
                    None => {
                        state.completed = true;
                        if let Some(log) = &state.log {
                            log.finish(200, state.bytes, "completed");
                        }
                        None
                    }
                }
            },
        );
        let mut response = Response::new(axum::body::Body::from_stream(body));
        *response.status_mut() = StatusCode::OK;
        for (key, value) in [
            ("content-type", "text/event-stream"),
            ("cache-control", "no-cache"),
            ("x-content-type-options", "nosniff"),
        ] {
            response
                .headers_mut()
                .insert(key, HeaderValue::from_static(value));
        }
        if members {
            response
                .headers_mut()
                .insert("x-lyra-members", HeaderValue::from_static("1"));
        }
        response
    }
}
impl State {
    pub(super) fn reserve(&self) -> usize {
        if self.members {
            MEMBER_TERMINAL_BYTES
        } else {
            TERMINAL_BYTES
        }
    }
    fn failure(&mut self, code: &str) -> EngineError {
        let error = EngineError::Internal(code.into());
        self.error = Some(error.clone());
        self.cancel.cancel();
        error
    }
    pub(super) fn write(&mut self, bytes: Vec<u8>, business: bool) -> Result<(), EngineError> {
        if let Some(error) = &self.error {
            return Err(error.clone());
        }
        if self.closed {
            return Err(EngineError::Internal("output_after_terminal".into()));
        }
        if business
            && bytes.len()
                > MAX_STREAM_BYTES
                    .saturating_sub(self.reserve())
                    .saturating_sub(self.business_bytes)
        {
            return Err(self.failure("public_stream_limit"));
        }
        let length = bytes.len();
        if self.sender.try_send(Bytes::from(bytes)).is_err() {
            return Err(self.failure("response_write_failed"));
        }
        if business {
            self.business_bytes += length;
        }
        self.started = true;
        Ok(())
    }
    pub(super) fn emit(&mut self, name: &str, mut value: Value) -> Result<(), EngineError> {
        if self.path == "/v1/responses" && name != "lyra.member" && value.is_object() {
            value["sequence_number"] = json!(self.sequence);
            self.sequence += 1;
        }
        let prefix = if name.is_empty() {
            String::new()
        } else {
            format!("event: {name}\n")
        };
        self.write(format!("{prefix}data: {value}\n\n").into_bytes(), true)
    }
    pub(super) fn heartbeat(&mut self) -> Result<(), EngineError> {
        self.write(b": keep-alive\n\n".to_vec(), false)
    }
    pub(super) fn observe(
        &mut self,
        execution: &Execution,
        event: &Event,
    ) -> Result<(), EngineError> {
        if self.private {
            self.emit("progress", projection::progress(execution, event))?;
            if let Some(a) = execution.attempts.iter().find(|a| a.id == event.attempt_id) {
                if a.status.as_str() == "running" {
                    self.running.insert(a.id.clone());
                } else {
                    self.running.remove(&a.id);
                }
            }
            return Ok(());
        }
        if !self.members || event.attempt_id.is_empty() {
            return Ok(());
        }
        let Some(attempt) = execution.attempts.iter().find(|a| {
            a.id == event.attempt_id
                && matches!(a.role.as_str(), "panel" | "synthesizer" | "answer")
        }) else {
            return Ok(());
        };
        if event.event_type == "attempt.started" && !self.member_states.contains_key(&attempt.id) {
            let value = json!({"version":1,"execution_id":execution.id,"member_id":attempt.id,"attempt_id":attempt.id,"role":attempt.role,"model":attempt.model,"phase":attempt.role,"status":"running"});
            self.member_states.insert(attempt.id.clone(), value.clone());
            self.member_order.push(attempt.id.clone());
            self.emit_member(value, "member.started", "running")?;
        } else if self
            .member_states
            .get(&attempt.id)
            .is_some_and(|v| text(v, "status") == "running")
            && attempt.status.as_str() != "running"
        {
            self.end_member(&attempt.id, attempt.status.as_str())?;
        }
        Ok(())
    }
    fn emit_member(
        &mut self,
        mut value: Value,
        typ: &str,
        status: &str,
    ) -> Result<(), EngineError> {
        value["type"] = json!(typ);
        value["sequence"] = json!(self.member_sequence + 1);
        if status.is_empty() {
            if let Some(v) = value.as_object_mut() {
                v.remove("status");
            }
        } else {
            value["status"] = json!(status);
        }
        if value.to_string().len() > MAX_FRAME_BYTES {
            return Err(self.failure("native_frame_limit"));
        }
        self.emit("lyra.member", value)?;
        self.member_sequence += 1;
        Ok(())
    }
    fn end_member(&mut self, id: &str, status: &str) -> Result<(), EngineError> {
        let Some(mut value) = self.member_states.get(id).cloned() else {
            return Ok(());
        };
        let (typ, status) = match status {
            "succeeded" => ("member.completed", "succeeded"),
            "cancelled" => ("member.cancelled", "cancelled"),
            _ => ("member.failed", "failed"),
        };
        self.emit_member(value.clone(), typ, status)?;
        value["status"] = json!(status);
        self.member_states.insert(id.into(), value);
        Ok(())
    }
    pub(super) fn reconcile(
        &mut self,
        execution: &Execution,
        error: Option<&EngineError>,
    ) -> Result<(), EngineError> {
        for id in self.member_order.clone() {
            if self
                .member_states
                .get(&id)
                .is_none_or(|v| text(v, "status") != "running")
            {
                continue;
            }
            let status = execution
                .attempts
                .iter()
                .find(|a| a.id == id && a.status.as_str() != "running")
                .map(|a| a.status.as_str())
                .unwrap_or(if error.is_some_and(EngineError::is_cancelled) {
                    "cancelled"
                } else {
                    "failed"
                });
            self.end_member(&id, status)?;
        }
        Ok(())
    }
    fn output(&mut self, delta: Value) -> Result<(), EngineError> {
        if self.private {
            if number(&delta, "version") == 2 && !self.running.contains(text(&delta, "attempt_id"))
            {
                return Err(self.failure("output_before_attempt_running"));
            }
            return self.emit("output", delta);
        }
        self.execution_id = text(&delta, "execution_id").into();
        if self.members {
            let mut member = self
                .member_states
                .get(text(&delta, "attempt_id"))
                .cloned()
                .ok_or_else(|| self.failure("invalid_member_output_lifecycle"))?;
            if text(&member, "status") != "running"
                || member["execution_id"] != delta["execution_id"]
                || member["role"] != delta["role"]
                || member["model"] != delta["model"]
                || !["content", "reasoning"].contains(&text(&delta, "kind"))
                || text(&delta, "delta").is_empty()
            {
                return Err(self.failure("invalid_member_output_lifecycle"));
            }
            member["channel"] = delta["kind"].clone();
            member["delta"] = delta["delta"].clone();
            self.emit_member(member, "member.delta", "")?;
        }
        if self.collaboration && !["synthesizer", "answer"].contains(&text(&delta, "role"))
            || self.native_final
        {
            return Ok(());
        }
        self.final_output = true;
        self.standard_delta(text(&delta, "kind"), text(&delta, "delta"))
    }
    fn native(&mut self, delta: Value) -> Result<(), EngineError> {
        if self.private {
            return self.emit("native_output", delta);
        }
        self.execution_id = text(&delta, "execution_id").into();
        self.native_final = true;
        self.final_output = true;
        let encoded = text(&delta, "data");
        if encoded.len().saturating_mul(3) / 4 > MAX_FRAME_BYTES {
            return Err(self.failure("native_frame_limit"));
        }
        let raw = STANDARD
            .decode(encoded)
            .map_err(|_| self.failure("native_decode_failed"))?;
        self.native_buf.extend(raw);
        while let Some((index, width)) = frame_end(&self.native_buf) {
            if index + width > MAX_FRAME_BYTES {
                return Err(self.failure("native_frame_limit"));
            }
            let remainder = self.native_buf.split_off(index + width);
            let frame = std::mem::replace(&mut self.native_buf, remainder);
            self.native_frame(frame)?;
        }
        if self.native_buf.len() > MAX_FRAME_BYTES {
            return Err(self.failure("native_frame_limit"));
        }
        Ok(())
    }
    fn native_frame(&mut self, frame: Vec<u8>) -> Result<(), EngineError> {
        let raw = String::from_utf8_lossy(&frame);
        let mut event = String::new();
        let mut data = Vec::new();
        for line in raw.trim().lines() {
            let line = line.trim_end_matches('\r');
            if let Some(v) = line.strip_prefix("event:") {
                event = v.trim().into();
            }
            if let Some(v) = line.strip_prefix("data:") {
                data.push(v.strip_prefix(' ').unwrap_or(v));
            }
        }
        let data = data.join("\n");
        if data == "[DONE]" || event == "message_stop" {
            return Ok(());
        }
        let Ok(mut value) = serde_json::from_str::<Value>(&data) else {
            return self.write(frame, true);
        };
        if event.is_empty() && self.path != "/v1/chat/completions" {
            event = text(&value, "type").into();
        }
        if event == "message_stop" {
            return Ok(());
        }
        if self.path == "/v1/messages"
            && self.message_started
            && !self.adjust_message_frame(&event, &mut value)?
        {
            return Ok(());
        }
        let terminal = event == "response.completed"
            || self.path == "/v1/messages"
                && event == "message_delta"
                && !value["delta"]["stop_reason"].is_null()
            || self.path == "/v1/chat/completions"
                && value["choices"]
                    .as_array()
                    .and_then(|v| v.first())
                    .is_some_and(|v| !v["finish_reason"].is_null());
        self.rewrite_native(&mut value);
        if terminal && value.is_object() {
            self.native_terminal = Some((event, value));
            return Ok(());
        }
        let prefix = if event.is_empty() {
            String::new()
        } else {
            format!("event: {event}\n")
        };
        self.write(format!("{prefix}data: {value}\n\n").into_bytes(), true)
    }
    fn rewrite_native(&mut self, value: &mut Value) {
        if !value.is_object() {
            return;
        }
        self.rewrite_native_root(value);
        for key in ["response", "message"] {
            if let Some(root) = value.get_mut(key) {
                self.rewrite_native_root(root);
            }
        }
        if self.path == "/v1/chat/completions" {
            if self.created == 0 {
                self.created = chrono::Utc::now().timestamp();
            }
            value["created"] = json!(self.created);
        }
    }
    fn rewrite_native_root(&self, value: &mut Value) {
        if let Some(root) = value.as_object_mut() {
            if root.contains_key("model") {
                root.insert("model".into(), json!(self.model));
            }
            if root.contains_key("id") {
                root.insert("id".into(), json!(self.execution_id));
            }
        }
    }
    fn adjust_message_frame(
        &mut self,
        event: &str,
        value: &mut Value,
    ) -> Result<bool, EngineError> {
        if event == "message_start" {
            return Ok(false);
        }
        let index = number(value, "index");
        if event == "content_block_start" {
            if text(&value["content_block"], "type") != "tool_use" {
                return Ok(false);
            }
            self.close_message()?;
            self.tool_indexes.insert(index);
            value["index"] = json!(index + 1);
        } else if self.tool_indexes.contains(&index) {
            value["index"] = json!(index + 1);
        } else if event == "content_block_stop" {
            if self.message_closed {
                return Ok(false);
            }
            self.message_closed = true;
            value["index"] = json!(0);
        }
        Ok(true)
    }
}
fn frame_end(value: &[u8]) -> Option<(usize, usize)> {
    let lf = value.windows(2).position(|v| v == b"\n\n").map(|v| (v, 2));
    let crlf = value
        .windows(4)
        .position(|v| v == b"\r\n\r\n")
        .map(|v| (v, 4));
    match (lf, crlf) {
        (Some(a), Some(b)) => Some(if a.0 <= b.0 { a } else { b }),
        (a, b) => a.or(b),
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::engine::{Attempt, AttemptStatus, Role, RunResult};
    fn frames(receiver: &mut mpsc::Receiver<Bytes>) -> Vec<Value> {
        let mut values = Vec::new();
        while let Ok(frame) = receiver.try_recv() {
            for line in String::from_utf8_lossy(&frame).lines() {
                if let Some(data) = line.strip_prefix("data: ")
                    && let Ok(value) = serde_json::from_str(data)
                {
                    values.push(value);
                }
            }
        }
        values
    }
    #[test]
    fn responses_reasoning_and_text_have_ordered_complete_items() {
        let (stream, mut receiver) = Stream::new(
            "/v1/responses",
            "product",
            tokio_util::sync::CancellationToken::new(),
            false,
        );
        stream
            .with(|state| {
                state.execution_id = "e".into();
                state.standard_delta("reasoning", "why").unwrap();
                state.standard_delta("content", "answer").unwrap();
                state
                    .finish(
                        &RunResult::default(),
                        &json!({"prompt_tokens":3,"completion_tokens":4,"total_tokens":7}),
                        "",
                    )
                    .unwrap();
            })
            .unwrap();
        let values = frames(&mut receiver);
        for (index, value) in values.iter().enumerate() {
            assert_eq!(value["sequence_number"], index);
        }
        let completed = values.last().unwrap();
        assert_eq!(completed["type"], "response.completed");
        assert_eq!(completed["response"]["output"][0]["type"], "reasoning");
        assert_eq!(
            completed["response"]["output"][1]["content"][0]["text"],
            "answer"
        );
    }
    #[test]
    fn native_terminal_waits_for_aggregate_usage() {
        let (stream, mut receiver) = Stream::new(
            "/v1/chat/completions",
            "product",
            tokio_util::sync::CancellationToken::new(),
            false,
        );
        let data=b"data: {\"id\":\"upstream\",\"model\":\"real\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\"}],\"usage\":{\"prompt_tokens\":1}}\n\ndata: [DONE]\n\n";
        stream
            .with(|s| s.native(json!({"execution_id":"e","data":STANDARD.encode(data)})))
            .unwrap()
            .unwrap();
        assert!(receiver.try_recv().is_err());
        stream
            .with(|s| {
                s.finish(
                    &RunResult::default(),
                    &json!({"prompt_tokens":8,"completion_tokens":9,"total_tokens":17}),
                    "",
                )
            })
            .unwrap()
            .unwrap();
        let values = frames(&mut receiver);
        assert_eq!(values.len(), 1);
        assert_eq!(values[0]["model"], "product");
        assert_eq!(values[0]["id"], "e");
        assert_eq!(values[0]["usage"]["total_tokens"], 17);
    }
    #[test]
    fn members_keep_partial_output_before_failure_and_reject_late_delta() {
        let (stream, mut receiver) = Stream::new(
            "/v1/messages",
            "product",
            tokio_util::sync::CancellationToken::new(),
            false,
        );
        let mut execution = Execution {
            id: "e".into(),
            attempts: vec![Attempt {
                id: "a".into(),
                role: Role::Panel,
                model: "model".into(),
                ..Attempt::default()
            }],
            ..Execution::default()
        };
        let event = Event {
            execution_id: "e".into(),
            attempt_id: "a".into(),
            event_type: "attempt.started".into(),
            ..Event::default()
        };
        stream
            .with(|s| {
                s.members = true;
                s.collaboration = true;
                s.observe(&execution, &event)
            })
            .unwrap()
            .unwrap();
        let delta = json!({"version":2,"execution_id":"e","attempt_id":"a","role":"panel","model":"model","kind":"content","delta":"partial"});
        stream.with(|s| s.output(delta.clone())).unwrap().unwrap();
        execution.attempts[0].status = AttemptStatus::Failed;
        stream
            .with(|s| s.reconcile(&execution, None))
            .unwrap()
            .unwrap();
        assert!(stream.with(|s| s.output(delta)).unwrap().is_err());
        let values = frames(&mut receiver);
        assert_eq!(
            values.iter().map(|v| text(v, "type")).collect::<Vec<_>>(),
            vec!["member.started", "member.delta", "member.failed"]
        );
        assert_eq!(values[1]["delta"], "partial");
        assert_eq!(values[2]["sequence"], 3);
    }
    #[test]
    fn native_frames_preserve_absent_fields_and_only_deferred_terminal_gets_sequence() {
        let (stream, mut receiver) = Stream::new(
            "/v1/responses",
            "product",
            tokio_util::sync::CancellationToken::new(),
            false,
        );
        let raw=b"event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"r\",\"model\":\"m\"}}\n\nevent: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"answer\"}\n\nevent: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"r\",\"model\":\"m\"}}\n\n";
        stream
            .with(|s| s.native(json!({"execution_id":"e","data":STANDARD.encode(raw)})))
            .unwrap()
            .unwrap();
        let mut values = frames(&mut receiver);
        assert_eq!(values.len(), 2);
        assert!(values[0].get("message").is_none());
        assert!(values[1].get("response").is_none());
        assert!(values.iter().all(|v| v.get("sequence_number").is_none()));
        stream
            .with(|s| {
                s.finish(
                    &RunResult::default(),
                    &json!({"prompt_tokens":1,"completion_tokens":2,"total_tokens":3}),
                    "",
                )
            })
            .unwrap()
            .unwrap();
        values.extend(frames(&mut receiver));
        assert_eq!(values[2]["sequence_number"], 0);
    }
    #[test]
    fn slow_receiver_cancels_without_silent_drop() {
        let cancel = tokio_util::sync::CancellationToken::new();
        let (stream, _receiver) = Stream::new("", "", cancel.clone(), true);
        for _ in 0..CHANNEL_CAPACITY {
            stream
                .with(|s| s.emit("progress", json!({})))
                .unwrap()
                .unwrap();
        }
        assert!(
            stream
                .with(|s| s.emit("progress", json!({})))
                .unwrap()
                .is_err()
        );
        assert!(cancel.is_cancelled());
    }
}
