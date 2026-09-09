use std::sync::Arc;
use std::sync::atomic::{AtomicBool, Ordering};

use serde::{Deserialize, Serialize};

use super::manager::StateKey;

/// The only supported Gateway/Redis quota coordination protocol.
pub const CONTRACT_VERSION: u32 = 4;

/// A quota ownership boundary.
#[derive(
    Clone, Copy, Debug, Default, Deserialize, Eq, Hash, Ord, PartialEq, PartialOrd, Serialize,
)]
#[serde(rename_all = "lowercase")]
pub enum Scope {
    #[default]
    ApiKey,
    Workspace,
}

/// One independently configured API-key or Workspace limit.
#[derive(Clone, Debug, Eq, PartialEq)]
pub struct Layer {
    pub scope: Scope,
    pub identity: String,
    pub authority_identity: String,
    pub generation: i64,
    pub rpm_limit: i64,
    pub tpm_limit: i64,
    pub concurrency_limit: i64,
}

/// The request input estimated for local TPM admission.
///
/// This estimate must contain input tokens only. Output usage is accounted for
/// by [`Manager::reconcile`](crate::quota::Manager::reconcile) after the
/// provider finishes and must never interrupt a response already in progress.
#[derive(Clone, Debug, Eq, PartialEq)]
pub struct Admission {
    pub estimated_input_tokens: i64,
    pub estimated_total_tokens: i64,
    pub layers: Vec<Layer>,
}

#[derive(Clone, Copy, Debug, Eq, PartialEq)]
pub enum DecisionMode {
    Allocated,
    Overdraft,
    InputFallback,
    Rejected,
}

#[derive(Clone, Copy, Debug, Eq, PartialEq)]
pub enum Dimension {
    Rpm,
    Tpm,
    Concurrency,
}

#[derive(Clone, Copy, Debug, Eq, PartialEq)]
pub enum EmergencyReason {
    InsufficientCapacity,
    GenerationMismatch,
    GrantExpired,
    InvalidLayer,
}

#[derive(Clone, Debug, Eq, PartialEq)]
pub struct Decision {
    pub mode: DecisionMode,
    pub reason: Option<EmergencyReason>,
    pub scope: Option<Scope>,
    pub dimension: Option<Dimension>,
    pub retry_after_seconds: i64,
    pub usage: Option<ResourceUsageSnapshot>,
    pub local_usage: Option<LocalUsageSnapshot>,
}

impl Decision {
    pub fn rejected(&self) -> bool {
        self.mode == DecisionMode::Rejected
    }
}

#[derive(Clone, Debug)]
pub(crate) struct PermitLayer {
    pub(crate) key: StateKey,
    pub(crate) normal_rpm_used: i64,
    pub(crate) overdraft_rpm_used: i64,
    pub(crate) tracks_inflight: bool,
    pub(crate) normal_tpm_used: i64,
    pub(crate) overdraft_tpm_used: i64,
}

#[derive(Debug)]
pub(crate) struct PermitState {
    pub(crate) layers: Vec<PermitLayer>,
    pub(crate) allocated: bool,
    released: AtomicBool,
    settled: AtomicBool,
}

impl PermitState {
    pub(crate) fn new(layers: Vec<PermitLayer>, allocated: bool) -> Self {
        Self {
            layers,
            allocated,
            released: AtomicBool::new(false),
            settled: AtomicBool::new(false),
        }
    }

    pub(crate) fn begin_release(&self) -> bool {
        self.released
            .compare_exchange(false, true, Ordering::AcqRel, Ordering::Acquire)
            .is_ok()
    }

    pub(crate) fn begin_settlement(&self) -> bool {
        self.settled
            .compare_exchange(false, true, Ordering::AcqRel, Ordering::Acquire)
            .is_ok()
    }
}

/// An opaque, copy-safe request handle.
///
/// Clones share the same atomic lifecycle. `release` is independent of the
/// mutually-exclusive `commit`/`reconcile`/`rollback` settlement operation.
#[derive(Clone, Debug, Default)]
pub struct Permit {
    pub(crate) state: Option<Arc<PermitState>>,
}

impl Permit {
    pub(crate) fn new(state: PermitState) -> Self {
        Self {
            state: Some(Arc::new(state)),
        }
    }
}

/// One immutable, idempotent Gateway-wide coordination batch.
#[derive(Clone, Debug, Deserialize, Eq, PartialEq, Serialize)]
pub struct SyncRequest {
    pub contract_version: u32,
    pub instance_id: String,
    pub sequence: u64,
    pub sent_at_ms: i64,
    pub entries: Vec<SyncEntry>,
}

#[derive(Clone, Debug, Default, Deserialize, Eq, PartialEq, Serialize)]
pub struct SyncEntry {
    pub scope: Scope,
    pub identity: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub authority_identity: String,
    pub generation: i64,
    pub rpm_limit: i64,
    pub tpm_limit: i64,
    pub concurrency_limit: i64,
    pub used_requests_delta: i64,
    pub observed_requests_delta: i64,
    pub estimated_tokens_delta: i64,
    pub actual_tokens_delta: i64,
    pub emergency_requests_delta: i64,
    pub emergency_tokens_delta: i64,
    pub inflight: i64,
    pub demand_requests: i64,
    pub demand_tokens: i64,
    pub demand_input_tokens: i64,
    pub available_rpm: i64,
    pub available_tpm: i64,
    pub allocated_concurrency: i64,
    pub available_overdraft_rpm: i64,
    pub available_overdraft_tpm: i64,
    pub overdraft_concurrency: i64,
    pub overdraft_requests_delta: i64,
    pub overdraft_tokens_delta: i64,
    pub overdraft_refund_delta: i64,
    pub overdraft_debt_delta: i64,
    pub refund_tokens_delta: i64,
    pub debt_tokens_delta: i64,
    pub want_rpm: i64,
    pub want_tpm: i64,
    pub want_input_tpm: i64,
    pub want_concurrency: i64,
}

#[derive(Clone, Debug, Deserialize, Eq, PartialEq, Serialize)]
pub struct SyncResponse {
    pub contract_version: u32,
    pub ack_sequence: u64,
    pub server_time_ms: i64,
    pub grants: Vec<Grant>,
}

/// The coordinator's stable-owner capacity snapshot for one generation.
#[derive(Clone, Debug, Deserialize, Eq, PartialEq, Serialize)]
pub struct Grant {
    pub grant_id: String,
    pub scope: Scope,
    pub identity: String,
    pub generation: i64,
    pub rpm: i64,
    pub tpm: i64,
    pub concurrency: i64,
    pub overdraft_rpm: i64,
    pub overdraft_tpm: i64,
    pub overdraft_concurrency: i64,
    pub expires_at_ms: i64,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub usage: Option<CoordinatorUsageSnapshot>,
}

/// Coordinator-authoritative capacity view captured atomically with a grant.
#[derive(Clone, Debug, Default, Deserialize, Eq, PartialEq, Serialize)]
pub struct CoordinatorUsageSnapshot {
    pub snapshot_at_ms: i64,
    pub rpm: ResourceUsageSnapshot,
    pub tpm: ResourceUsageSnapshot,
    pub concurrency: ResourceUsageSnapshot,
}

impl CoordinatorUsageSnapshot {
    pub(crate) fn dimension(&self, dimension: Dimension) -> ResourceUsageSnapshot {
        let mut usage = match dimension {
            Dimension::Rpm => self.rpm.clone(),
            Dimension::Tpm => self.tpm.clone(),
            Dimension::Concurrency => self.concurrency.clone(),
        };
        usage.snapshot_at_ms = self.snapshot_at_ms;
        usage
    }
}

/// One quota dimension at the instant Redis allocated the grant.
#[derive(Clone, Debug, Default, Deserialize, Eq, PartialEq, Serialize)]
pub struct ResourceUsageSnapshot {
    pub total_limit: i64,
    pub current_usage: i64,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub observed_usage: Option<i64>,
    pub available: i64,
    pub reserved: i64,
    #[serde(skip)]
    pub snapshot_at_ms: i64,
}

/// Gateway-local capacity view captured at the exact admission decision.
///
/// This is deliberately separate from [`ResourceUsageSnapshot`]: local grant
/// capacity explains an immediate decision on one Gateway instance, while the
/// coordinator snapshot remains the authority for Workspace/API-key totals.
#[derive(Clone, Debug, Default, Eq, PartialEq)]
pub struct LocalUsageSnapshot {
    pub current_value: i64,
    pub threshold: i64,
    pub available: i64,
    pub overdraft_available: i64,
}
