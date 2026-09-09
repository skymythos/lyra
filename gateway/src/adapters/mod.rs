//! Production adapters for remote seams.

pub(crate) mod platform_http;
pub(crate) mod redis_identity;
pub(crate) mod redis_quota;
pub(crate) mod runtime_secret;

mod identity_store;
pub(crate) use identity_store::RuntimeIdentityStore;
