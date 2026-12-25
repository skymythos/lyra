//! Lyra multi-model execution core, separating durable state from transient bodies.
mod affinity;
mod auto;
pub(crate) mod content;
mod error;
mod execution;
mod native;
mod panels;
mod ports;
mod runner;
mod session;
mod types;
mod validation;
pub use auto::candidate_json;
#[doc(hidden)]
pub use content::InvocationContent;
pub use error::*;
pub use native::{NativeToolState, validate_native_request, validate_native_tool_request};
pub use ports::*;
pub use session::SESSION_TTL;
pub use types::*;
pub use validation::{supports_member_output, validate_request};
#[cfg(test)]
mod tests;
