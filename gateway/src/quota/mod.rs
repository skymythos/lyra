//! Quota Contract v4 Gateway-local admission state.
//!
//! The request path remains network-I/O free: a recoverable admission miss may
//! wake and wait for the single background coordinator, while settlement and
//! concurrency release stay entirely local. Coordination transports retry the immutable batch returned by
//! [`Manager::prepare_sync_request`] and acknowledge it with
//! [`Manager::acknowledge_sync`].

mod diagnostics;
mod manager;
mod types;

pub(crate) use diagnostics::{RejectionLogContext, log_rejection};

#[allow(
    unused_imports,
    reason = "quota regression tests consume the error type through this facade"
)]
pub use manager::{AdmissionWaitOutcome, Manager, ManagerConfig, SyncStateError};
#[allow(
    unused_imports,
    reason = "quota regression tests consume wire helpers through this facade"
)]
pub use types::{
    Admission, CONTRACT_VERSION, CoordinatorUsageSnapshot, Decision, DecisionMode, Dimension,
    EmergencyReason, Grant, Layer, LocalUsageSnapshot, Permit, ResourceUsageSnapshot, Scope,
    SyncEntry, SyncRequest, SyncResponse,
};
