//! Ordinary structured logs for Gateway attempts; retain only bounded correlation scalars, never bodies or credentials.
use crate::engine::{EngineError, Invocation};
use std::time::Instant;

// Source: Go observability/logging.go; reject correlation identifiers instead of truncating them.
const ID_BYTES: usize = 128;
const LABEL_BYTES: usize = 256;

/// Bind correlation fields at invocation start; the caller explicitly records one result on completion.
pub(crate) struct AttemptLog {
    invocation: InvocationIdentity,
    started: Instant,
}
struct InvocationIdentity {
    request: String,
    execution: String,
    attempt: String,
    model: String,
    role: String,
    protocol: String,
    limited: bool,
}
macro_rules! log_attempt {
    ($this:expr, $level:ident, $kind:expr, $outcome:expr) => {{
        let identity = &$this.invocation;
        tracing::$level!(
            msg = "lyra model invocation finished",
            service = "lyra-engine",
            request_id = identity.request,
            root_request_id = identity.request,
            execution_id = identity.execution,
            attempt_id = identity.attempt,
            call_id = identity.attempt,
            model = identity.model,
            role = identity.role,
            protocol = identity.protocol,
            outcome = $outcome,
            error_kind = $kind,
            duration_ms = $this.started.elapsed().as_millis() as u64,
            correlation_trusted = !identity.request.is_empty(),
            correlation_limited = identity.limited
        );
    }};
}
impl AttemptLog {
    pub(crate) fn new(invocation: &Invocation) -> Self {
        let (request, a) = safe(&invocation.parent_request_id, ID_BYTES);
        let (execution, b) = safe(&invocation.execution_id, ID_BYTES);
        let (attempt, c) = safe(&invocation.attempt_id, ID_BYTES);
        let (model, d) = safe(&invocation.model, LABEL_BYTES);
        Self {
            invocation: InvocationIdentity {
                request: request.into(),
                execution: execution.into(),
                attempt: attempt.into(),
                model: model.into(),
                role: invocation.role.as_str().into(),
                protocol: invocation.protocol.clone(),
                limited: a || b || c || d,
            },
            started: Instant::now(),
        }
    }
    pub(crate) fn finish(&self, error: Option<&EngineError>) {
        let kind = match error {
            None => "",
            Some(EngineError::Cancelled) => "request_cancelled",
            Some(EngineError::DeadlineExceeded) => "request_timeout",
            Some(_) => "gateway_invocation_failed",
        };
        self.log_finished(error.is_some(), kind);
    }
    fn log_finished(&self, failed: bool, kind: &str) {
        if failed {
            self.log_failed(kind);
        } else {
            self.log_success();
        }
    }
    fn log_failed(&self, kind: &str) {
        log_attempt!(self, error, kind, "failed");
    }
    fn log_success(&self) {
        log_attempt!(self, info, "", "completed");
    }
}
fn safe(value: &str, limit: usize) -> (&str, bool) {
    if value.len() > limit || value.trim() != value || value.chars().any(char::is_control) {
        ("", true)
    } else {
        (value, false)
    }
}

#[cfg(test)]
mod tests;
