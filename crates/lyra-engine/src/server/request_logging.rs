//! Log only bounded scalars; bodies, credentials, delegation, and session tokens never enter logs.
use super::wire::*;
use crate::engine::RunOutcome;
use axum::http::HeaderMap;
use std::time::Instant;
/// Match the byte limits of Go observability.SafeLogID / SafeLogLabel.
const ID_BYTES: usize = 128;
const LABEL_BYTES: usize = 256;
fn safe(value: &str, max: usize) -> (String, bool) {
    if value.len() > max || value.trim() != value || value.chars().any(char::is_control) {
        (String::new(), true)
    } else {
        (value.into(), false)
    }
}
pub(super) struct LogState {
    request_id: String,
    header_id: String,
    root_id: String,
    workspace_id: String,
    execution_id: String,
    path: String,
    execution_outcome: String,
    error_kind: String,
    trusted: bool,
    limited: bool,
    mismatch: bool,
    started: Instant,
    finished: bool,
    interrupted: bool,
}
impl LogState {
    pub(super) fn new(path: &str, headers: &HeaderMap) -> Self {
        let (id, limited) = safe(header(headers, "x-request-id"), ID_BYTES);
        let value = Self {
            request_id: id.clone(),
            header_id: id,
            root_id: String::new(),
            workspace_id: String::new(),
            execution_id: String::new(),
            path: path.into(),
            execution_outcome: "unknown".into(),
            error_kind: String::new(),
            trusted: false,
            limited,
            mismatch: false,
            started: Instant::now(),
            finished: false,
            interrupted: false,
        };
        value.emit("lyra request received", 0, 0, "", "completed");
        value
    }
    pub(super) fn bind(&mut self, root: &str, workspace: &str) {
        let (root, limited) = safe(root, ID_BYTES);
        let (workspace, workspace_limited) = safe(workspace, LABEL_BYTES);
        self.trusted = !root.is_empty();
        self.mismatch = !self.header_id.is_empty() && !root.is_empty() && self.header_id != root;
        self.request_id.clone_from(&root);
        self.root_id = root;
        self.workspace_id = workspace;
        self.limited |= limited || workspace_limited;
    }
    pub(super) fn execution(&mut self, outcome: &RunOutcome) {
        let (id, limited) = safe(&outcome.result.execution.id, ID_BYTES);
        self.execution_id = id;
        self.limited |= limited;
        self.execution_outcome = outcome.result.execution.status.as_str().into();
        if let Some(error) = &outcome.error {
            let kind = if error.is_cancelled() {
                if matches!(error, crate::engine::EngineError::DeadlineExceeded) {
                    "request_timeout"
                } else {
                    "request_cancelled"
                }
            } else {
                super::projection::error_code(error)
            };
            self.fail(kind);
        }
    }
    pub(super) fn fail(&mut self, kind: &str) {
        if self.error_kind.is_empty() {
            self.error_kind = kind.into();
        }
    }
    pub(super) fn finish(&mut self, status: u16, bytes: usize, delivery: &str) {
        if self.finished {
            return;
        }
        self.finished = true;
        let delivery = if self.interrupted {
            "interrupted"
        } else {
            delivery
        };
        if status >= 400 && self.error_kind.is_empty() {
            self.fail("http_error");
        }
        let failed = status >= 400
            || !self.error_kind.is_empty()
            || delivery != "completed"
            || matches!(self.execution_outcome.as_str(), "failed" | "cancelled");
        self.emit(
            "lyra request finished",
            status,
            bytes,
            delivery,
            if failed { "failed" } else { "completed" },
        );
    }
    fn emit(&self, message: &str, status: u16, bytes: usize, delivery: &str, outcome: &str) {
        if outcome == "failed" {
            self.emit_error(message, status, bytes, delivery, outcome);
        } else {
            self.emit_info(message, status, bytes, delivery, outcome);
        }
    }
    fn emit_error(&self, message: &str, status: u16, bytes: usize, delivery: &str, outcome: &str) {
        macro_rules! emit {
            ($level:expr) => {
                tracing::event!(
                    $level,
                    msg = message,
                    service = "lyra-engine",
                    request_id = self.request_id,
                    root_request_id = self.root_id,
                    workspace_id = self.workspace_id,
                    execution_id = self.execution_id,
                    request_path = self.path,
                    execution_outcome = self.execution_outcome,
                    error_kind = self.error_kind,
                    correlation_trusted = self.trusted,
                    correlation_limited = self.limited,
                    request_id_mismatch = self.mismatch,
                    status_code = status,
                    duration_ms = self.started.elapsed().as_millis() as u64,
                    response_bytes = bytes,
                    delivery_outcome = delivery,
                    outcome
                );
            };
        }
        emit!(tracing::Level::ERROR);
    }
    fn emit_info(&self, message: &str, status: u16, bytes: usize, delivery: &str, outcome: &str) {
        macro_rules! emit {
            ($level:expr) => {
                tracing::event!(
                    $level,
                    msg = message,
                    service = "lyra-engine",
                    request_id = self.request_id,
                    root_request_id = self.root_id,
                    workspace_id = self.workspace_id,
                    execution_id = self.execution_id,
                    request_path = self.path,
                    execution_outcome = self.execution_outcome,
                    error_kind = self.error_kind,
                    correlation_trusted = self.trusted,
                    correlation_limited = self.limited,
                    request_id_mismatch = self.mismatch,
                    status_code = status,
                    duration_ms = self.started.elapsed().as_millis() as u64,
                    response_bytes = bytes,
                    delivery_outcome = delivery,
                    outcome
                );
            };
        }
        emit!(tracing::Level::INFO);
    }
}
impl Drop for LogState {
    fn drop(&mut self) {
        if !self.finished {
            self.fail("handler_aborted");
            self.finish(0, 0, "cancelled");
        }
    }
}

/// The streaming handler and body lifecycle share scalar records; emit the final log only when the body completes or is dropped.
#[derive(Clone)]
pub(super) struct RequestLog(std::sync::Arc<std::sync::Mutex<LogState>>);
impl RequestLog {
    pub(super) fn new(path: &str, headers: &HeaderMap) -> Self {
        Self(std::sync::Arc::new(std::sync::Mutex::new(LogState::new(
            path, headers,
        ))))
    }
    pub(super) fn bind(&self, root: &str, workspace: &str) {
        if let Ok(mut state) = self.0.lock() {
            state.bind(root, workspace);
        }
    }
    pub(super) fn execution(&self, outcome: &RunOutcome) {
        if let Ok(mut state) = self.0.lock() {
            state.execution(outcome);
        }
    }
    pub(super) fn fail(&self, kind: &str) {
        if let Ok(mut state) = self.0.lock() {
            state.fail(kind);
        }
    }
    pub(super) fn interrupt(&self, code: &str) {
        if let Ok(mut state) = self.0.lock() {
            state.fail(code);
            state.interrupted = true;
        }
    }
    pub(super) fn finish(&self, status: u16, bytes: usize, delivery: &str) {
        if let Ok(mut state) = self.0.lock() {
            state.finish(status, bytes, delivery);
        }
    }
}
