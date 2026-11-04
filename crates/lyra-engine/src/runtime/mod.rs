//! Supervise two processes in one container; drain and record facts before TERM/reap.
mod control;
mod environment;
mod process;
mod supervisor;

pub use control::{Control, HTTPControl, State};
pub use environment::{export_runtime_env, runtime_environments};
pub use process::{Child, NativeProcess, Process};
pub use supervisor::Supervisor;

use std::time::Duration;

/// Single-binary startup configuration; child roles must override the parent's combined role to prevent recursive supervision.
pub const STARTUP_MODE_ENV: &str = "AI_GATEWAY_MODE";

/// Source: Go runtime/supervisor.go: normal drain 600s + abort 40s + TERM 15s + reap 5s.
pub const SHUTDOWN_BUDGET: Duration = Duration::from_secs(660);
pub(super) const GRACEFUL_BUDGET: Duration = Duration::from_secs(600);
pub(super) const ABORT_BUDGET: Duration = Duration::from_secs(40);
pub(super) const TERM_BUDGET: Duration = Duration::from_secs(15);
pub(super) const REAP_BUDGET: Duration = Duration::from_secs(5);
/// Source: Go runtime/supervisor.go management-state polling interval.
pub(super) const POLL_INTERVAL: Duration = Duration::from_millis(200);

#[derive(Debug, thiserror::Error)]
#[error("{0}")]
pub struct RuntimeError(pub String);

impl From<std::io::Error> for RuntimeError {
    fn from(value: std::io::Error) -> Self {
        Self(value.to_string())
    }
}
