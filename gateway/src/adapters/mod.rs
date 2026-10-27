//! Production adapters for remote seams.

pub(crate) mod platform_http;
pub(crate) mod redis_identity;
pub(crate) mod redis_quota;
#[cfg(feature = "aws-runtime-secret")]
pub(crate) mod runtime_secret;
#[cfg(not(feature = "aws-runtime-secret"))]
#[path = "runtime_secret_disabled.rs"]
pub(crate) mod runtime_secret;

mod identity_store;
pub(crate) use identity_store::RuntimeIdentityStore;
