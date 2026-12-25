//! External system adapters preserving existing Gateway, Platform, and Redis wire protocols.
pub(crate) mod content;
mod content_redaction;
pub mod gateway;
pub mod memory;
pub mod platform;
pub mod sessionredis;

use crate::engine::{EngineError, RunContext};
use std::future::Future;

/// Request-scoped external I/O obeys cancellation and deadlines; durable reporting has an independent lifecycle.
async fn bounded<T>(
    ctx: &RunContext,
    future: impl Future<Output = Result<T, EngineError>>,
) -> Result<T, EngineError> {
    if let Some(deadline) = ctx.deadline {
        tokio::select! {
            biased;
            () = ctx.cancel.cancelled() => Err(EngineError::Cancelled),
            () = tokio::time::sleep_until(deadline) => Err(EngineError::DeadlineExceeded),
            result = future => result,
        }
    } else {
        tokio::select! {
            biased;
            () = ctx.cancel.cancelled() => Err(EngineError::Cancelled),
            result = future => result,
        }
    }
}

fn sha256_hex(value: &[u8]) -> String {
    use sha2::{Digest, Sha256};
    Sha256::digest(value)
        .iter()
        .map(|byte| format!("{byte:02x}"))
        .collect()
}
