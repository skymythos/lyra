//! Production adapters for remote seams.

mod identity_store;
pub(crate) mod platform_http;
pub(crate) mod redis_identity;
pub(crate) mod redis_quota;
pub(crate) use identity_store::RuntimeIdentityStore;
