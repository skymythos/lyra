use std::collections::{BTreeSet, HashMap};
use std::sync::Arc;
use std::sync::atomic::{AtomicBool, AtomicI64, Ordering};
use std::time::{Duration, SystemTime, UNIX_EPOCH};

use parking_lot::{Mutex, MutexGuard};
use thiserror::Error;
use tokio::sync::{Notify, watch};

use super::types::{
    Admission, CONTRACT_VERSION, Decision, DecisionMode, Dimension, EmergencyReason, Grant, Layer,
    LocalUsageSnapshot, Permit, PermitLayer, PermitState, Scope, SyncEntry, SyncRequest,
    SyncResponse,
};

const SHARD_COUNT: usize = 256;
const MAX_SYNC_ENTRIES: usize = 512;
const DEFAULT_WINDOW_MS: i64 = 60_000;
const DEFAULT_GRANT_HORIZON_MS: i64 = 3_000;
const ACTIVE_GRANT_RETENTION_MS: i64 = 10_000;
const IDLE_CONCURRENCY_SHRINK_MS: i64 = 2_000;
const MINIMUM_WARM_CONCURRENCY: i64 = 1;
const DEFAULT_ADMISSION_WAIT_TIMEOUT: Duration = Duration::from_millis(600);

type NowFn = Arc<dyn Fn() -> i64 + Send + Sync>;

/// Local quota tuning. The clock returns Unix milliseconds and is injectable
/// so lease and retry invariants can be tested deterministically.
#[derive(Clone)]
pub struct ManagerConfig {
    pub instance_id: String,
    pub window_ms: i64,
    pub grant_horizon_ms: i64,
    pub low_watermark: f64,
    pub admission_wait_timeout: Duration,
    now: NowFn,
}

impl ManagerConfig {
    pub fn new(instance_id: impl Into<String>) -> Self {
        Self {
            instance_id: instance_id.into(),
            window_ms: DEFAULT_WINDOW_MS,
            grant_horizon_ms: DEFAULT_GRANT_HORIZON_MS,
            low_watermark: 0.3,
            admission_wait_timeout: DEFAULT_ADMISSION_WAIT_TIMEOUT,
            now: Arc::new(system_time_ms),
        }
    }

    #[cfg(test)]
    pub fn with_clock<F>(mut self, now: F) -> Self
    where
        F: Fn() -> i64 + Send + Sync + 'static,
    {
        self.now = Arc::new(now);
        self
    }
}

fn system_time_ms() -> i64 {
    let duration = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .unwrap_or_default();
    i64::try_from(duration.as_millis()).unwrap_or(i64::MAX)
}

#[derive(Clone, Debug, Eq, Hash, Ord, PartialEq, PartialOrd)]
pub(crate) struct StateKey {
    scope: Scope,
    identity: String,
    generation: i64,
}

#[derive(Debug, Default)]
struct QuotaState {
    authority_identity: String,
    rpm_limit: i64,
    tpm_limit: i64,
    concurrency_limit: i64,

    available_rpm: i64,
    available_tpm: i64,
    rpm_capacity: i64,
    tpm_capacity: i64,
    allocated_concurrency: i64,
    available_overdraft_rpm: i64,
    available_overdraft_tpm: i64,
    overdraft_rpm_capacity: i64,
    overdraft_tpm_capacity: i64,
    overdraft_concurrency: i64,
    inflight: i64,
    rpm_expires_at_ms: i64,
    tpm_expires_at_ms: i64,
    concurrency_expires_at_ms: i64,

    used_requests_delta: i64,
    observed_requests_delta: i64,
    estimated_tokens_delta: i64,
    actual_tokens_delta: i64,
    refund_tokens_delta: i64,
    debt_tokens_delta: i64,
    overdraft_requests_delta: i64,
    overdraft_tokens_delta: i64,
    overdraft_refund_delta: i64,
    overdraft_debt_delta: i64,
    reserved_rpm: i64,
    reserved_tpm: i64,
    reserved_overdraft_rpm: i64,
    reserved_overdraft_tpm: i64,
    demand_requests: i64,
    demand_tokens: i64,
    demand_input_tokens: i64,
    concurrency_demand: i64,
    concurrency_demand_at_ms: i64,

    generation_mismatch: bool,
    coordinator_usage: Option<super::types::CoordinatorUsageSnapshot>,
    last_activity_ms: i64,
}

#[derive(Debug, Default)]
struct Shard {
    states: HashMap<StateKey, QuotaState>,
    dirty: BTreeSet<StateKey>,
}

#[derive(Debug)]
struct SyncState {
    next_sequence: u64,
    pending: Option<SyncRequest>,
    collect_cursor: usize,
}

impl Default for SyncState {
    fn default() -> Self {
        Self {
            next_sequence: 1,
            pending: None,
            collect_cursor: 0,
        }
    }
}

#[derive(Debug, Error, Eq, PartialEq)]
pub enum SyncStateError {
    #[error("no local quota sync request is pending")]
    NoPendingRequest,
    #[error("quota ack sequence {actual} does not match pending {expected}")]
    AckSequenceMismatch { expected: u64, actual: u64 },
    #[error("quota contract version {actual} does not match required {expected}")]
    ContractVersionMismatch { expected: u32, actual: u32 },
}

/// Outcome of bounded waiting after a recoverable local capacity shortage.
///
/// Immediate admission or rejection returns `None`, so requests that never
/// waited are not counted as wait failures.
#[derive(Clone, Copy, Debug, Eq, PartialEq)]
pub enum AdmissionWaitOutcome {
    Recovered,
    Rejected,
    TimedOut,
}

impl AdmissionWaitOutcome {
    pub const fn as_str(self) -> &'static str {
        match self {
            Self::Recovered => "recovered",
            Self::Rejected => "rejected",
            Self::TimedOut => "timeout",
        }
    }
}

/// Owns 256 independent local quota partitions.
///
/// Admission locks all touched shards in ascending index order, performs a
/// complete preflight, and only then debits. This makes multi-layer admission
/// all-or-none while avoiding lock-order deadlocks.
pub struct Manager {
    instance_id: String,
    window_ms: i64,
    grant_horizon_ms: i64,
    low_watermark: f64,
    admission_wait_timeout: Duration,
    now: NowFn,
    shards: [Mutex<Shard>; SHARD_COUNT],
    sync: Mutex<SyncState>,
    last_sync_failure_ms: AtomicI64,
    sync_actor_started: AtomicBool,
    sync_wake: Notify,
    sync_changes: watch::Sender<u64>,
}

impl Manager {
    pub fn new(mut config: ManagerConfig) -> Self {
        if config.window_ms <= 0 {
            config.window_ms = DEFAULT_WINDOW_MS;
        }
        if config.grant_horizon_ms <= 0 {
            config.grant_horizon_ms = DEFAULT_GRANT_HORIZON_MS;
        }
        if !(0.0..1.0).contains(&config.low_watermark) || config.low_watermark == 0.0 {
            config.low_watermark = 0.3;
        }
        if config.admission_wait_timeout.is_zero() {
            config.admission_wait_timeout = DEFAULT_ADMISSION_WAIT_TIMEOUT;
        }
        let (sync_changes, _) = watch::channel(0_u64);
        Self {
            instance_id: config.instance_id.trim().to_owned(),
            window_ms: config.window_ms,
            grant_horizon_ms: config.grant_horizon_ms,
            low_watermark: config.low_watermark,
            admission_wait_timeout: config.admission_wait_timeout,
            now: config.now,
            shards: std::array::from_fn(|_| Mutex::new(Shard::default())),
            sync: Mutex::new(SyncState::default()),
            last_sync_failure_ms: AtomicI64::new(0),
            sync_actor_started: AtomicBool::new(false),
            sync_wake: Notify::new(),
            sync_changes,
        }
    }

    /// Performs an all-or-none local debit. This method never performs I/O.
    #[cfg(test)]
    pub fn admit(&self, admission: Admission) -> (Permit, Decision) {
        self.admit_inner(admission, true)
    }

    /// Wake the single quota actor on a recoverable local grant shortage and wait
    /// for at most one coordination window. Request tasks never access Platform;
    /// initial demand is recorded once and wake-up retries do not count it again.
    pub async fn admit_with_wait(
        &self,
        admission: Admission,
    ) -> (Permit, Decision, Option<AdmissionWaitOutcome>) {
        let mut changes = self.sync_changes.subscribe();
        let (mut permit, mut decision) = self.admit_inner(admission.clone(), true);
        if !self.should_wait_for_grant(&admission, &decision) {
            return (permit, decision, None);
        }

        self.request_sync();
        let deadline = tokio::time::Instant::now() + self.admission_wait_timeout;
        loop {
            tokio::select! {
                changed = changes.changed() => {
                    if changed.is_err() {
                        return (permit, decision, Some(AdmissionWaitOutcome::Rejected));
                    }
                    let (next_permit, next_decision, demand_pending) =
                        self.retry_admission_after_sync(&admission);
                    (permit, decision) = (next_permit, next_decision);
                    if !decision.rejected() {
                        return (permit, decision, Some(AdmissionWaitOutcome::Recovered));
                    }
                    if !self.should_wait_for_grant(&admission, &decision) {
                        return (permit, decision, Some(AdmissionWaitOutcome::Rejected));
                    }
                    if self.should_finish_admission_wait(&mut decision, demand_pending) {
                        return (permit, decision, Some(AdmissionWaitOutcome::Rejected));
                    }
                    self.request_sync();
                }
                _ = tokio::time::sleep_until(deadline) => {
                    return (permit, decision, Some(AdmissionWaitOutcome::TimedOut));
                }
            }
        }
    }

    /// The quota-sync actor is the sole consumer of this coalesced wake signal.
    pub(crate) async fn wait_for_sync_wake(&self) {
        self.sync_wake.notified().await;
    }

    /// QuotaSyncActor sets this for its complete run lifetime. A request must
    /// never spend the admission wait budget when no actor can service its wake.
    pub(crate) fn set_sync_actor_started(&self, started: bool) {
        self.sync_actor_started.store(started, Ordering::Release);
    }

    /// True when an immutable batch already exists and must be retried before
    /// a wake-originated demand batch can be collected.
    pub(crate) fn has_pending_sync_request(&self) -> bool {
        self.sync.lock().pending.is_some()
    }

    fn admit_inner(&self, admission: Admission, record_demand: bool) -> (Permit, Decision) {
        let layers = match normalize_layers(admission.layers) {
            Ok(layers) => layers,
            Err(()) => {
                return (
                    Permit::default(),
                    Decision {
                        mode: DecisionMode::Rejected,
                        reason: Some(EmergencyReason::InvalidLayer),
                        scope: None,
                        dimension: None,
                        retry_after_seconds: 1,
                        usage: None,
                        local_usage: None,
                    },
                );
            }
        };
        let estimated_input = admission.estimated_input_tokens.max(0);
        let estimated_total = admission.estimated_total_tokens.max(estimated_input).max(0);
        let keys: Vec<_> = layers.iter().map(StateKey::from).collect();
        let indexes = self.shard_indexes(&keys);
        let mut guards = self.lock_shards(&indexes);
        let now = self.now_ms();

        for (layer, key) in layers.iter().zip(&keys) {
            let state = state_mut(&mut guards, self.shard_index(key), key);
            state.authority_identity = layer.authority_identity.trim().to_owned();
            state.rpm_limit = layer.rpm_limit;
            state.tpm_limit = layer.tpm_limit;
            state.concurrency_limit = layer.concurrency_limit;
            state.last_activity_ms = now;
        }

        let mut mode = DecisionMode::Allocated;
        let mut reason = None;
        let mut exhausted_scope = None;
        let mut exhausted_dimension = None;

        for (layer, key) in layers.iter().zip(&keys) {
            let state = state_mut(&mut guards, self.shard_index(key), key);
            if expire_capacity(state, now) && reason.is_none() {
                reason = Some(EmergencyReason::GrantExpired);
            }
            if state.generation_mismatch {
                mode = DecisionMode::Rejected;
                reason = Some(EmergencyReason::GenerationMismatch);
                exhausted_scope = Some(layer.scope);
            }
            if layer.rpm_limit > 0 && state.available_rpm < 1 {
                if state.available_rpm + state.available_overdraft_rpm >= 1
                    && mode != DecisionMode::Rejected
                {
                    if mode != DecisionMode::InputFallback {
                        mode = DecisionMode::Overdraft;
                    }
                    set_first_exhaustion(
                        &mut exhausted_scope,
                        &mut exhausted_dimension,
                        layer.scope,
                        Dimension::Rpm,
                    );
                } else {
                    mode = DecisionMode::Rejected;
                    if reason.is_none() {
                        reason = Some(EmergencyReason::InsufficientCapacity);
                        exhausted_scope = Some(layer.scope);
                        exhausted_dimension = Some(Dimension::Rpm);
                    }
                }
            }
            if layer.tpm_limit > 0 {
                if estimated_input > 0 && state.available_overdraft_tpm < estimated_input {
                    mode = DecisionMode::Rejected;
                    if reason.is_none() {
                        reason = Some(EmergencyReason::InsufficientCapacity);
                        exhausted_scope = Some(layer.scope);
                        exhausted_dimension = Some(Dimension::Tpm);
                    }
                } else if estimated_total > 0
                    && state.available_tpm < estimated_total
                    && mode != DecisionMode::Rejected
                {
                    mode = DecisionMode::InputFallback;
                    set_first_exhaustion(
                        &mut exhausted_scope,
                        &mut exhausted_dimension,
                        layer.scope,
                        Dimension::Tpm,
                    );
                }
            }
            if layer.concurrency_limit > 0 && state.inflight >= state.allocated_concurrency {
                if state.inflight < state.allocated_concurrency + state.overdraft_concurrency
                    && mode != DecisionMode::Rejected
                {
                    if mode != DecisionMode::InputFallback {
                        mode = DecisionMode::Overdraft;
                    }
                    set_first_exhaustion(
                        &mut exhausted_scope,
                        &mut exhausted_dimension,
                        layer.scope,
                        Dimension::Concurrency,
                    );
                } else {
                    mode = DecisionMode::Rejected;
                    if reason.is_none() {
                        reason = Some(EmergencyReason::InsufficientCapacity);
                        exhausted_scope = Some(layer.scope);
                        exhausted_dimension = Some(Dimension::Concurrency);
                    }
                }
            }
        }

        let allowed = mode != DecisionMode::Rejected;
        let mut permit_layers = Vec::with_capacity(layers.len());
        for (layer, key) in layers.iter().zip(&keys) {
            let state = state_mut(&mut guards, self.shard_index(key), key);
            let mut normal_rpm_used = 0;
            let mut overdraft_rpm_used = 0;
            let mut normal_tpm_used = 0;
            let mut overdraft_tpm_used = 0;
            if matches!(
                mode,
                DecisionMode::Allocated | DecisionMode::Overdraft | DecisionMode::InputFallback
            ) {
                if layer.rpm_limit > 0 {
                    if state.available_rpm > 0 {
                        state.available_rpm -= 1;
                        normal_rpm_used = 1;
                        state.reserved_rpm += 1;
                    } else {
                        state.available_overdraft_rpm -= 1;
                        overdraft_rpm_used = 1;
                        state.reserved_overdraft_rpm += 1;
                    }
                }
                if layer.tpm_limit > 0 {
                    if mode != DecisionMode::InputFallback && estimated_total > 0 {
                        normal_tpm_used = estimated_total;
                    }
                    if estimated_input > 0 {
                        overdraft_tpm_used = estimated_input;
                    }
                    state.available_tpm -= normal_tpm_used;
                    state.available_overdraft_tpm -= overdraft_tpm_used;
                    state.reserved_tpm += normal_tpm_used;
                    state.reserved_overdraft_tpm += overdraft_tpm_used;
                }
            }
            if allowed {
                state.observed_requests_delta += 1;
                state.inflight += 1;
            }
            if record_demand {
                state.demand_requests += 1;
                state.demand_tokens += estimated_total;
                state.demand_input_tokens += estimated_input;
                if layer.concurrency_limit > 0 {
                    if state.concurrency_demand_at_ms == 0
                        || now.saturating_sub(state.concurrency_demand_at_ms)
                            > IDLE_CONCURRENCY_SHRINK_MS
                    {
                        state.concurrency_demand = 0;
                    }
                    state.concurrency_demand += 1;
                    state.concurrency_demand_at_ms = now;
                }
            }
            if record_demand || allowed {
                dirty_insert(&mut guards, self.shard_index(key), key.clone());
            }
            if allowed {
                permit_layers.push(PermitLayer {
                    key: key.clone(),
                    normal_rpm_used,
                    overdraft_rpm_used,
                    tracks_inflight: true,
                    normal_tpm_used,
                    overdraft_tpm_used,
                });
            }
        }

        let exhausted_usage = if self.sync_failure_active(now) {
            None
        } else {
            exhausted_scope
                .zip(exhausted_dimension)
                .and_then(|(scope, dimension)| {
                    layers
                        .iter()
                        .zip(&keys)
                        .find(|(layer, _)| layer.scope == scope)
                        .and_then(|(_, key)| {
                            state_mut(&mut guards, self.shard_index(key), key)
                                .coordinator_usage
                                .as_ref()
                                .map(|usage| usage.dimension(dimension))
                        })
                })
        };
        let local_usage =
            exhausted_scope
                .zip(exhausted_dimension)
                .and_then(|(scope, dimension)| {
                    layers
                        .iter()
                        .zip(&keys)
                        .find(|(layer, _)| layer.scope == scope)
                        .map(|(_, key)| {
                            local_usage_snapshot(
                                state_ref(&guards, self.shard_index(key), key),
                                dimension,
                            )
                        })
                });
        let retry_after_seconds = retry_after_seconds(
            &layers,
            exhausted_scope,
            exhausted_dimension,
            estimated_input,
        );
        let permit = Permit::new(PermitState::new(
            permit_layers,
            matches!(
                mode,
                DecisionMode::Allocated | DecisionMode::Overdraft | DecisionMode::InputFallback
            ),
        ));
        (
            permit,
            Decision {
                mode,
                reason,
                scope: exhausted_scope,
                dimension: exhausted_dimension,
                retry_after_seconds,
                usage: exhausted_usage,
                local_usage,
            },
        )
    }

    fn should_wait_for_grant(&self, admission: &Admission, decision: &Decision) -> bool {
        if !self.sync_actor_started.load(Ordering::Acquire)
            || !decision.rejected()
            || !matches!(
                decision.reason,
                Some(EmergencyReason::InsufficientCapacity | EmergencyReason::GrantExpired)
            )
        {
            return false;
        }
        let estimated = admission.estimated_input_tokens.max(0);
        admission
            .layers
            .iter()
            .all(|layer| layer.tpm_limit <= 0 || estimated <= layer.tpm_limit)
    }

    fn request_sync(&self) {
        self.sync_wake.notify_one();
    }

    /// A failure can arrive after the admission snapshot was captured. Clear
    /// that older authority before returning so transport uncertainty stays 503.
    fn should_finish_admission_wait(&self, decision: &mut Decision, demand_pending: bool) -> bool {
        if self.sync_failure_active(self.now_ms()) {
            decision.usage = None;
            return true;
        }
        !demand_pending
    }

    /// Check the decision and outstanding demand under the sync-to-shard lock
    /// order used by collection and acknowledgement. Moving demand into a frozen
    /// batch does not make a rejection authoritative: that batch must be acked.
    fn retry_admission_after_sync(&self, admission: &Admission) -> (Permit, Decision, bool) {
        let sync = self.sync.lock();
        let (permit, decision) = self.admit_inner(admission.clone(), false);
        let demand_pending = admission.layers.iter().any(|layer| {
            let key = StateKey {
                scope: layer.scope,
                identity: layer.identity.trim().to_owned(),
                generation: layer.generation,
            };
            let shard = self.shards[self.shard_index(&key)].lock();
            let unsent = shard.states.get(&key).is_some_and(|state| {
                state.demand_requests > 0
                    || state.demand_tokens > 0
                    || state.demand_input_tokens > 0
            });
            unsent
                || sync.pending.as_ref().is_some_and(|pending| {
                    pending.entries.iter().any(|entry| {
                        entry.scope == key.scope
                            && entry.identity.trim() == key.identity
                            && entry.generation == key.generation
                            && (entry.demand_requests > 0
                                || entry.demand_tokens > 0
                                || entry.demand_input_tokens > 0)
                    })
                })
        });
        (permit, decision, demand_pending)
    }

    fn notify_sync_change(&self) {
        self.sync_changes.send_modify(|generation| {
            *generation = generation.wrapping_add(1);
        });
    }

    /// Releases only local concurrency occupancy. Safe to call repeatedly and
    /// independently from settlement.
    pub fn release(&self, permit: &Permit) {
        let Some(permit) = &permit.state else {
            return;
        };
        if !permit.begin_release() {
            return;
        }
        let keys: Vec<_> = permit
            .layers
            .iter()
            .map(|layer| layer.key.clone())
            .collect();
        let indexes = self.shard_indexes(&keys);
        let mut guards = self.lock_shards(&indexes);
        let now = self.now_ms();
        for layer in &permit.layers {
            if !layer.tracks_inflight {
                continue;
            }
            let index = self.shard_index(&layer.key);
            let Some(state) = state_mut_opt(&mut guards, index, &layer.key) else {
                continue;
            };
            state.last_activity_ms = now;
            state.inflight = (state.inflight - 1).max(0);
            dirty_insert(&mut guards, index, layer.key.clone());
        }
    }

    /// Finalizes an accountable request when provider usage is unavailable.
    pub fn commit(&self, permit: &Permit) {
        self.settle(permit, None, false);
    }

    /// Finalizes an accountable request with actual input+output provider usage.
    pub fn reconcile(&self, permit: &Permit, actual_tokens: i64) {
        self.settle(permit, Some(actual_tokens.max(0)), false);
    }

    /// Cancels RPM/TPM reservations for a request that never formed an
    /// accountable upstream execution. Concurrency is released separately.
    pub fn rollback(&self, permit: &Permit) {
        self.settle(permit, None, true);
    }

    fn settle(&self, permit: &Permit, actual_tokens: Option<i64>, rollback: bool) {
        let Some(permit) = &permit.state else {
            return;
        };
        if !permit.begin_settlement() {
            return;
        }
        let keys: Vec<_> = permit
            .layers
            .iter()
            .map(|layer| layer.key.clone())
            .collect();
        let indexes = self.shard_indexes(&keys);
        let mut guards = self.lock_shards(&indexes);
        let now = self.now_ms();
        for layer in &permit.layers {
            let index = self.shard_index(&layer.key);
            let Some(state) = state_mut_opt(&mut guards, index, &layer.key) else {
                continue;
            };
            state.last_activity_ms = now;
            match (permit.allocated, rollback) {
                (true, true) => settle_allocated_reservation(state, layer, false),
                (true, false) => {
                    settle_allocated_reservation(state, layer, true);
                    if let Some(actual) = actual_tokens {
                        state.actual_tokens_delta += actual;
                        reconcile_allocated_tpm(state, layer, actual);
                    }
                }
                _ => {}
            }
            dirty_insert(&mut guards, index, layer.key.clone());
        }
    }

    /// Returns the current immutable pending request, or creates one by moving
    /// at most 512 dirty state deltas into a new sequence. Until acknowledged,
    /// every call returns an identical clone byte-for-byte.
    pub fn prepare_sync_request(&self) -> Option<SyncRequest> {
        let mut sync = self.sync.lock();
        if let Some(pending) = &sync.pending {
            return Some(pending.clone());
        }
        let request = self.collect_request(&mut sync);
        if request.entries.is_empty() {
            return None;
        }
        sync.pending = Some(request.clone());
        Some(request)
    }

    /// Acknowledges exactly the pending sequence and applies grant snapshots.
    /// A mismatched ack/version leaves the pending request untouched for retry.
    pub fn acknowledge_sync(&self, response: SyncResponse) -> Result<(), SyncStateError> {
        let mut sync = self.sync.lock();
        let pending = sync
            .pending
            .as_ref()
            .ok_or(SyncStateError::NoPendingRequest)?
            .clone();
        if response.ack_sequence != pending.sequence {
            self.note_sync_failure();
            return Err(SyncStateError::AckSequenceMismatch {
                expected: pending.sequence,
                actual: response.ack_sequence,
            });
        }
        if response.contract_version != CONTRACT_VERSION {
            self.note_sync_failure();
            return Err(SyncStateError::ContractVersionMismatch {
                expected: CONTRACT_VERSION,
                actual: response.contract_version,
            });
        }
        self.apply_grants(&response.grants, response.server_time_ms, &pending.entries);
        self.last_sync_failure_ms.store(0, Ordering::Release);
        sync.pending = None;
        drop(sync);
        self.notify_sync_change();
        Ok(())
    }

    /// Records a transport failure and wakes pending admissions. Contract v4
    /// never creates process-local emergency capacity.
    pub fn note_sync_failure(&self) {
        self.last_sync_failure_ms
            .store(self.now_ms(), Ordering::Release);
        self.notify_sync_change();
    }

    fn collect_request(&self, sync: &mut SyncState) -> SyncRequest {
        let mut entries = Vec::with_capacity(MAX_SYNC_ENTRIES);
        let now = self.now_ms();
        let start = sync.collect_cursor;
        for offset in 0..SHARD_COUNT {
            if entries.len() >= MAX_SYNC_ENTRIES {
                break;
            }
            let index = (start + offset) % SHARD_COUNT;
            let mut shard = self.shards[index].lock();
            let keys: Vec<_> = shard.dirty.iter().cloned().collect();
            for key in keys {
                if entries.len() >= MAX_SYNC_ENTRIES {
                    break;
                }
                let Some(existing) = shard.states.get(&key) else {
                    shard.dirty.remove(&key);
                    continue;
                };
                if existing.generation_mismatch {
                    let inflight = existing.inflight;
                    shard.dirty.remove(&key);
                    if inflight == 0 {
                        shard.states.remove(&key);
                    }
                    continue;
                }
                let state = shard
                    .states
                    .get_mut(&key)
                    .expect("state existence checked above");
                expire_capacity(state, now);
                entries.push(self.entry_for_state(&key, state, now));
                reset_collected_deltas(state);
                shard.dirty.remove(&key);
            }
            sync.collect_cursor = (index + 1) % SHARD_COUNT;
        }
        entries.sort_by(|left, right| {
            (&left.scope, &left.identity, left.generation).cmp(&(
                &right.scope,
                &right.identity,
                right.generation,
            ))
        });
        let request = SyncRequest {
            contract_version: CONTRACT_VERSION,
            instance_id: self.instance_id.clone(),
            sequence: sync.next_sequence,
            sent_at_ms: now,
            entries,
        };
        if !request.entries.is_empty() {
            sync.next_sequence += 1;
        }
        request
    }

    fn entry_for_state(&self, key: &StateKey, state: &QuotaState, now: i64) -> SyncEntry {
        let mut entry = SyncEntry {
            scope: key.scope,
            identity: key.identity.clone(),
            authority_identity: state.authority_identity.clone(),
            generation: key.generation,
            rpm_limit: state.rpm_limit,
            tpm_limit: state.tpm_limit,
            concurrency_limit: state.concurrency_limit,
            used_requests_delta: state.used_requests_delta,
            observed_requests_delta: state.observed_requests_delta,
            estimated_tokens_delta: state.estimated_tokens_delta,
            actual_tokens_delta: state.actual_tokens_delta,
            emergency_requests_delta: 0,
            emergency_tokens_delta: 0,
            inflight: state.inflight,
            demand_requests: state.demand_requests,
            demand_tokens: state.demand_tokens,
            demand_input_tokens: state.demand_input_tokens,
            available_rpm: state.available_rpm + state.reserved_rpm,
            available_tpm: state.available_tpm + state.reserved_tpm,
            allocated_concurrency: state.allocated_concurrency,
            available_overdraft_rpm: state.available_overdraft_rpm + state.reserved_overdraft_rpm,
            available_overdraft_tpm: state.available_overdraft_tpm + state.reserved_overdraft_tpm,
            overdraft_concurrency: state.overdraft_concurrency,
            overdraft_requests_delta: state.overdraft_requests_delta,
            overdraft_tokens_delta: state.overdraft_tokens_delta,
            overdraft_refund_delta: state.overdraft_refund_delta,
            overdraft_debt_delta: state.overdraft_debt_delta,
            refund_tokens_delta: state.refund_tokens_delta,
            debt_tokens_delta: state.debt_tokens_delta,
            ..SyncEntry::default()
        };
        let recently_active = state.last_activity_ms > 0
            && now.saturating_sub(state.last_activity_ms) < ACTIVE_GRANT_RETENTION_MS;
        if state.demand_requests > state.available_rpm
            || needs_more(
                state.available_rpm,
                state.rpm_capacity,
                state.rpm_limit,
                self.low_watermark,
            )
            || should_renew(state.rpm_expires_at_ms, state.last_activity_ms, now)
            || recently_active
        {
            entry.want_rpm =
                desired_for_horizon(state.rpm_limit, self.grant_horizon_ms, self.window_ms)
                    .max(state.demand_requests)
                    .min(percentage_ceil(state.rpm_limit, 25));
        }
        if state.demand_tokens > state.available_tpm
            || needs_more(
                state.available_tpm,
                state.tpm_capacity,
                state.tpm_limit,
                self.low_watermark,
            )
            || should_renew(state.tpm_expires_at_ms, state.last_activity_ms, now)
            || recently_active
        {
            entry.want_tpm =
                desired_for_horizon(state.tpm_limit, self.grant_horizon_ms, self.window_ms)
                    .max(state.demand_tokens)
                    .min(state.tpm_limit.max(0));
        }
        entry.want_rpm = entry
            .want_rpm
            .max(state.reserved_rpm + state.reserved_overdraft_rpm);
        entry.want_tpm = entry.want_tpm.max(state.reserved_tpm);
        if state.demand_input_tokens > state.available_overdraft_tpm
            || needs_more(
                state.available_overdraft_tpm,
                state.overdraft_tpm_capacity,
                state.tpm_limit,
                self.low_watermark,
            )
            || should_renew(state.tpm_expires_at_ms, state.last_activity_ms, now)
            || recently_active
        {
            entry.want_input_tpm =
                desired_for_horizon(state.tpm_limit, self.grant_horizon_ms, self.window_ms)
                    .max(state.demand_input_tokens)
                    .min(percentage_ceil(state.tpm_limit, 105));
        }
        entry.want_input_tpm = entry.want_input_tpm.max(state.reserved_overdraft_tpm);
        if state.concurrency_limit > 0 {
            let granted = state.allocated_concurrency + state.overdraft_concurrency;
            let idle_for = now.saturating_sub(state.last_activity_ms);
            let recent_demand = if state.concurrency_demand_at_ms > 0
                && now.saturating_sub(state.concurrency_demand_at_ms) <= IDLE_CONCURRENCY_SHRINK_MS
            {
                state.concurrency_demand
            } else {
                0
            };
            entry.want_concurrency =
                if state.inflight > 0 || state.demand_requests > 0 || recent_demand > 0 {
                    state.concurrency_limit.min(
                        1.max(recent_demand)
                            .max(state.inflight + 1)
                            .max(state.demand_requests),
                    )
                } else if granted > 0 && idle_for < IDLE_CONCURRENCY_SHRINK_MS {
                    granted
                } else if granted > 0 && idle_for < ACTIVE_GRANT_RETENTION_MS {
                    MINIMUM_WARM_CONCURRENCY
                } else {
                    0
                };
        }
        entry
    }

    fn apply_grants(&self, grants: &[Grant], server_time_ms: i64, requested: &[SyncEntry]) {
        let now = self.now_ms();
        let mut requested_generations: HashMap<(Scope, String), Vec<i64>> = HashMap::new();
        for entry in requested {
            requested_generations
                .entry((entry.scope, entry.identity.trim().to_owned()))
                .or_default()
                .push(entry.generation);
        }
        for grant in grants {
            let key = StateKey {
                scope: grant.scope,
                identity: grant.identity.trim().to_owned(),
                generation: grant.generation,
            };
            let index = self.shard_index(&key);
            let remaining_ms = if server_time_ms > 0 {
                grant.expires_at_ms.saturating_sub(server_time_ms)
            } else {
                grant.expires_at_ms.saturating_sub(now)
            };
            {
                let mut shard = self.shards[index].lock();
                if let Some(state) = shard.states.get_mut(&key)
                    && remaining_ms > 0
                {
                    let expires_at = now.saturating_add(remaining_ms);
                    let requested_entry = requested.iter().find(|entry| {
                        entry.scope == grant.scope
                            && entry.identity.trim() == grant.identity.trim()
                            && entry.generation == grant.generation
                    });
                    if grant.rpm > 0 || requested_entry.is_some_and(|entry| entry.available_rpm > 0)
                    {
                        let prior = requested_entry.map_or(0, |entry| entry.available_rpm);
                        state.available_rpm = (state.available_rpm + grant.rpm - prior).max(0);
                        state.rpm_capacity = state.rpm_capacity.max(grant.rpm);
                        state.rpm_expires_at_ms = expires_at;
                    }
                    if grant.tpm > 0 || requested_entry.is_some_and(|entry| entry.available_tpm > 0)
                    {
                        let prior = requested_entry.map_or(0, |entry| entry.available_tpm);
                        state.available_tpm = (state.available_tpm + grant.tpm - prior).max(0);
                        state.tpm_capacity = state.tpm_capacity.max(grant.tpm);
                        state.tpm_expires_at_ms = expires_at;
                    }
                    if grant.overdraft_rpm > 0
                        || requested_entry.is_some_and(|entry| entry.available_overdraft_rpm > 0)
                    {
                        let prior =
                            requested_entry.map_or(0, |entry| entry.available_overdraft_rpm);
                        state.available_overdraft_rpm =
                            (state.available_overdraft_rpm + grant.overdraft_rpm - prior).max(0);
                        state.overdraft_rpm_capacity =
                            state.overdraft_rpm_capacity.max(grant.overdraft_rpm);
                        state.rpm_expires_at_ms = expires_at;
                    }
                    if grant.overdraft_tpm > 0
                        || requested_entry.is_some_and(|entry| entry.available_overdraft_tpm > 0)
                    {
                        let prior =
                            requested_entry.map_or(0, |entry| entry.available_overdraft_tpm);
                        state.available_overdraft_tpm =
                            (state.available_overdraft_tpm + grant.overdraft_tpm - prior).max(0);
                        state.overdraft_tpm_capacity =
                            state.overdraft_tpm_capacity.max(grant.overdraft_tpm);
                        state.tpm_expires_at_ms = expires_at;
                    }
                    if state.concurrency_limit > 0 {
                        state.allocated_concurrency = grant.concurrency.max(0);
                        state.overdraft_concurrency = grant.overdraft_concurrency.max(0);
                        state.concurrency_expires_at_ms = expires_at;
                    }
                    state.generation_mismatch = false;
                    state.coordinator_usage.clone_from(&grant.usage);
                }
            }
            if let Some(generations) =
                requested_generations.get(&(grant.scope, grant.identity.trim().to_owned()))
            {
                for generation in generations {
                    if *generation != grant.generation {
                        self.mark_generation_mismatch(
                            grant.scope,
                            grant.identity.trim(),
                            *generation,
                        );
                    }
                }
            }
        }
    }

    fn mark_generation_mismatch(&self, scope: Scope, identity: &str, generation: i64) {
        let key = StateKey {
            scope,
            identity: identity.trim().to_owned(),
            generation,
        };
        let index = self.shard_index(&key);
        let mut shard = self.shards[index].lock();
        if let Some(state) = shard.states.get_mut(&key) {
            state.generation_mismatch = true;
            shard.dirty.insert(key);
        }
    }

    fn now_ms(&self) -> i64 {
        (self.now)()
    }

    fn sync_failure_active(&self, now: i64) -> bool {
        let failed_at = self.last_sync_failure_ms.load(Ordering::Acquire);
        failed_at > 0 && now.saturating_sub(failed_at) <= 3_000
    }

    fn shard_index(&self, key: &StateKey) -> usize {
        let mut hash = 2_166_136_261_u32;
        for byte in scope_bytes(key.scope)
            .iter()
            .copied()
            .chain([0])
            .chain(key.identity.as_bytes().iter().copied())
            .chain([b'/'])
            .chain(key.generation.to_string().bytes())
        {
            hash ^= u32::from(byte);
            hash = hash.wrapping_mul(16_777_619);
        }
        hash as usize % SHARD_COUNT
    }

    fn shard_indexes(&self, keys: &[StateKey]) -> Vec<usize> {
        keys.iter()
            .map(|key| self.shard_index(key))
            .collect::<BTreeSet<_>>()
            .into_iter()
            .collect()
    }

    fn lock_shards<'a>(&'a self, indexes: &[usize]) -> Vec<(usize, MutexGuard<'a, Shard>)> {
        indexes
            .iter()
            .map(|index| (*index, self.shards[*index].lock()))
            .collect()
    }
}

impl From<&Layer> for StateKey {
    fn from(layer: &Layer) -> Self {
        Self {
            scope: layer.scope,
            identity: layer.identity.clone(),
            generation: layer.generation,
        }
    }
}

fn normalize_layers(input: Vec<Layer>) -> Result<Vec<Layer>, ()> {
    if input.is_empty() {
        return Err(());
    }
    let mut layers = Vec::with_capacity(input.len());
    let mut seen = BTreeSet::new();
    for mut layer in input {
        layer.identity = layer.identity.trim().to_owned();
        if layer.identity.is_empty()
            || layer.generation < 0
            || layer.rpm_limit < 0
            || layer.tpm_limit < 0
            || layer.concurrency_limit < 0
        {
            return Err(());
        }
        let key = StateKey::from(&layer);
        if !seen.insert(key) {
            return Err(());
        }
        layers.push(layer);
    }
    Ok(layers)
}

fn scope_bytes(_: Scope) -> &'static [u8] {
    b"apikey"
}

fn state_mut<'a>(
    guards: &'a mut [(usize, MutexGuard<'_, Shard>)],
    index: usize,
    key: &StateKey,
) -> &'a mut QuotaState {
    let shard = guards
        .iter_mut()
        .find(|(candidate, _)| *candidate == index)
        .expect("all state shards are locked");
    shard.1.states.entry(key.clone()).or_default()
}

fn state_ref<'a>(
    guards: &'a [(usize, MutexGuard<'_, Shard>)],
    index: usize,
    key: &StateKey,
) -> &'a QuotaState {
    guards
        .iter()
        .find(|(candidate, _)| *candidate == index)
        .expect("all state shards are locked")
        .1
        .states
        .get(key)
        .expect("quota state exists before a rejection can be observed")
}

fn state_mut_opt<'a>(
    guards: &'a mut [(usize, MutexGuard<'_, Shard>)],
    index: usize,
    key: &StateKey,
) -> Option<&'a mut QuotaState> {
    guards
        .iter_mut()
        .find(|(candidate, _)| *candidate == index)
        .and_then(|(_, shard)| shard.states.get_mut(key))
}

fn dirty_insert(guards: &mut [(usize, MutexGuard<'_, Shard>)], index: usize, key: StateKey) {
    guards
        .iter_mut()
        .find(|(candidate, _)| *candidate == index)
        .expect("all state shards are locked")
        .1
        .dirty
        .insert(key);
}

fn set_first_exhaustion(
    scope: &mut Option<Scope>,
    dimension: &mut Option<Dimension>,
    exhausted_scope: Scope,
    exhausted_dimension: Dimension,
) {
    if scope.is_none() {
        *scope = Some(exhausted_scope);
        *dimension = Some(exhausted_dimension);
    }
}

fn retry_after_seconds(
    layers: &[Layer],
    scope: Option<Scope>,
    dimension: Option<Dimension>,
    estimated: i64,
) -> i64 {
    let Some(layer) = layers.iter().find(|layer| Some(layer.scope) == scope) else {
        return 1;
    };
    match dimension {
        Some(Dimension::Rpm) if layer.rpm_limit > 0 => div_ceil(60, layer.rpm_limit).max(1),
        Some(Dimension::Tpm) if layer.tpm_limit > 0 => {
            div_ceil(estimated.saturating_mul(60), layer.tpm_limit).max(1)
        }
        _ => 1,
    }
}

fn local_usage_snapshot(state: &QuotaState, dimension: Dimension) -> LocalUsageSnapshot {
    let (threshold, available, overdraft_available, current_value) = match dimension {
        Dimension::Rpm => {
            let threshold = state
                .rpm_capacity
                .saturating_add(state.overdraft_rpm_capacity);
            let available = state
                .available_rpm
                .saturating_add(state.available_overdraft_rpm);
            (
                threshold,
                available,
                state.available_overdraft_rpm,
                threshold.saturating_sub(available).max(0),
            )
        }
        Dimension::Tpm => {
            // Quota v4 hard-rejects TPM only when the input guard is exhausted.
            // The normal TPM pool protects estimated total usage and may instead
            // select input-only fallback, so it must not inflate rejection data.
            let threshold = state.overdraft_tpm_capacity;
            let available = state.available_overdraft_tpm;
            (
                threshold,
                available,
                state.available_overdraft_tpm,
                threshold.saturating_sub(available).max(0),
            )
        }
        Dimension::Concurrency => {
            let threshold = state
                .allocated_concurrency
                .saturating_add(state.overdraft_concurrency);
            let available = threshold.saturating_sub(state.inflight).max(0);
            let overdraft_available = threshold
                .saturating_sub(state.inflight.max(state.allocated_concurrency))
                .max(0);
            (
                threshold,
                available,
                overdraft_available,
                state.inflight.max(0),
            )
        }
    };
    LocalUsageSnapshot {
        current_value,
        threshold,
        available,
        overdraft_available,
    }
}

fn settle_allocated_reservation(state: &mut QuotaState, layer: &PermitLayer, commit: bool) {
    state.reserved_rpm = (state.reserved_rpm - layer.normal_rpm_used).max(0);
    state.reserved_overdraft_rpm = (state.reserved_overdraft_rpm - layer.overdraft_rpm_used).max(0);
    state.reserved_tpm = (state.reserved_tpm - layer.normal_tpm_used).max(0);
    state.reserved_overdraft_tpm = (state.reserved_overdraft_tpm - layer.overdraft_tpm_used).max(0);
    if commit {
        state.used_requests_delta += layer.normal_rpm_used;
        state.overdraft_requests_delta += layer.overdraft_rpm_used;
        state.estimated_tokens_delta += layer.normal_tpm_used;
        state.overdraft_tokens_delta += layer.overdraft_tpm_used;
    } else {
        state.available_rpm = state
            .rpm_capacity
            .min(state.available_rpm + layer.normal_rpm_used);
        state.available_overdraft_rpm = state
            .overdraft_rpm_capacity
            .min(state.available_overdraft_rpm + layer.overdraft_rpm_used);
        state.available_tpm = state
            .tpm_capacity
            .min(state.available_tpm + layer.normal_tpm_used);
        state.available_overdraft_tpm = state
            .overdraft_tpm_capacity
            .min(state.available_overdraft_tpm + layer.overdraft_tpm_used);
    }
}

fn reconcile_allocated_tpm(state: &mut QuotaState, layer: &PermitLayer, actual: i64) {
    if layer.normal_tpm_used <= 0 {
        return;
    }
    let difference = layer.normal_tpm_used - actual;
    if difference > 0 {
        state.available_tpm = state.tpm_capacity.min(state.available_tpm + difference);
        state.refund_tokens_delta += difference;
    } else if difference < 0 {
        let debt = -difference;
        let normal_debt = state.available_tpm.min(debt);
        state.available_tpm -= normal_debt;
        state.debt_tokens_delta += debt;
    }
}

fn reset_collected_deltas(state: &mut QuotaState) {
    state.used_requests_delta = 0;
    state.observed_requests_delta = 0;
    state.estimated_tokens_delta = 0;
    state.actual_tokens_delta = 0;
    state.refund_tokens_delta = 0;
    state.debt_tokens_delta = 0;
    state.overdraft_requests_delta = 0;
    state.overdraft_tokens_delta = 0;
    state.overdraft_refund_delta = 0;
    state.overdraft_debt_delta = 0;
    state.demand_requests = 0;
    state.demand_tokens = 0;
    state.demand_input_tokens = 0;
}

fn expire_capacity(state: &mut QuotaState, now: i64) -> bool {
    let mut expired = false;
    if state.rpm_expires_at_ms > 0 && now >= state.rpm_expires_at_ms {
        state.available_rpm = 0;
        state.rpm_capacity = 0;
        state.available_overdraft_rpm = 0;
        state.overdraft_rpm_capacity = 0;
        state.rpm_expires_at_ms = 0;
        expired = true;
    }
    if state.tpm_expires_at_ms > 0 && now >= state.tpm_expires_at_ms {
        state.available_tpm = 0;
        state.tpm_capacity = 0;
        state.available_overdraft_tpm = 0;
        state.overdraft_tpm_capacity = 0;
        state.tpm_expires_at_ms = 0;
        expired = true;
    }
    if state.concurrency_expires_at_ms > 0 && now >= state.concurrency_expires_at_ms {
        state.allocated_concurrency = 0;
        state.overdraft_concurrency = 0;
        state.concurrency_expires_at_ms = 0;
        expired = true;
    }
    expired
}

fn needs_more(available: i64, capacity: i64, limit: i64, watermark: f64) -> bool {
    if limit <= 0 {
        return false;
    }
    capacity <= 0 || available as f64 <= capacity as f64 * watermark
}

fn should_renew(expires_at: i64, last_activity: i64, now: i64) -> bool {
    expires_at > 0
        && expires_at.saturating_sub(now) <= 6_000
        && now.saturating_sub(last_activity) < ACTIVE_GRANT_RETENTION_MS
}

fn desired_for_horizon(limit: i64, horizon_ms: i64, window_ms: i64) -> i64 {
    if limit <= 0 || horizon_ms <= 0 || window_ms <= 0 {
        return 0;
    }
    div_ceil(limit.saturating_mul(horizon_ms), window_ms).max(1)
}

fn percentage_ceil(limit: i64, percent: i64) -> i64 {
    if limit <= 0 || percent <= 0 {
        return 0;
    }
    div_ceil(limit.saturating_mul(percent), 100)
}

fn div_ceil(numerator: i64, denominator: i64) -> i64 {
    if numerator <= 0 || denominator <= 0 {
        return 0;
    }
    1 + (numerator - 1) / denominator
}

#[cfg(test)]
#[path = "tests.rs"]
mod tests;
