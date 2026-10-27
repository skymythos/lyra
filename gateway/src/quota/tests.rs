use std::sync::Arc;
use std::sync::atomic::{AtomicI64, Ordering};
use std::thread;
use std::time::Duration;

use super::*;

#[derive(Clone)]
struct ManualClock(Arc<AtomicI64>);

impl ManualClock {
    fn new(now: i64) -> Self {
        Self(Arc::new(AtomicI64::new(now)))
    }

    fn advance(&self, millis: i64) {
        self.0.fetch_add(millis, Ordering::AcqRel);
    }

    fn now(&self) -> i64 {
        self.0.load(Ordering::Acquire)
    }
}

fn manager(clock: &ManualClock) -> Manager {
    let clock = clock.clone();
    Manager::new(ManagerConfig::new("gateway-test/boot").with_clock(move || clock.now()))
}

fn waiting_manager(clock: &ManualClock, timeout: Duration) -> Manager {
    let clock = clock.clone();
    let mut config = ManagerConfig::new("gateway-wait/boot").with_clock(move || clock.now());
    config.admission_wait_timeout = timeout;
    Manager::new(config)
}

fn layer(scope: Scope, identity: &str, generation: i64, rpm: i64, tpm: i64, cc: i64) -> Layer {
    Layer {
        scope,
        identity: identity.to_owned(),
        authority_identity: "apikey:authority".to_owned(),
        generation,
        rpm_limit: rpm,
        tpm_limit: tpm,
        concurrency_limit: cc,
    }
}

fn admission(tokens: i64, layers: &[Layer]) -> Admission {
    Admission {
        estimated_input_tokens: tokens,
        estimated_total_tokens: tokens,
        layers: layers.to_vec(),
    }
}

fn admission_with_total(input: i64, total: i64, layers: &[Layer]) -> Admission {
    Admission {
        estimated_input_tokens: input,
        estimated_total_tokens: total,
        layers: layers.to_vec(),
    }
}

fn grant(layer: &Layer, rpm: i64, tpm: i64, concurrency: i64, expires: i64) -> Grant {
    Grant {
        grant_id: format!("{}-{expires}", layer.identity),
        scope: layer.scope,
        identity: layer.identity.clone(),
        generation: layer.generation,
        rpm,
        tpm,
        concurrency,
        overdraft_rpm: 0,
        overdraft_tpm: tpm,
        overdraft_concurrency: 0,
        expires_at_ms: expires,
        usage: None,
    }
}

fn acknowledge(manager: &Manager, request: &SyncRequest, now: i64, grants: Vec<Grant>) {
    manager
        .acknowledge_sync(SyncResponse {
            contract_version: CONTRACT_VERSION,
            ack_sequence: request.sequence,
            server_time_ms: now,
            grants,
        })
        .unwrap();
}

fn bootstrap_then_grant(
    manager: &Manager,
    clock: &ManualClock,
    layers: &[Layer],
    rpm: i64,
    tpm: i64,
    concurrency: i64,
    lease_ms: i64,
) {
    let (_, decision) = manager.admit(admission(1, layers));
    assert_eq!(decision.mode, DecisionMode::Rejected);
    let request = manager.prepare_sync_request().unwrap();
    acknowledge(
        manager,
        &request,
        clock.now(),
        layers
            .iter()
            .map(|layer| grant(layer, rpm, tpm, concurrency, clock.now() + lease_ms))
            .collect(),
    );
}

#[test]
fn rejected_dimensions_expose_local_current_and_threshold() {
    let cases = [
        (Dimension::Rpm, 10, 0, 0, 1, 0, 0, 1, 1),
        (Dimension::Tpm, 0, 1_000, 0, 0, 100, 0, 200, 100),
        (Dimension::Concurrency, 0, 0, 10, 0, 0, 1, 1, 1),
    ];

    for (
        dimension,
        rpm,
        tpm,
        concurrency,
        grant_rpm,
        grant_tpm,
        grant_concurrency,
        requested,
        expected_current,
    ) in cases
    {
        let clock = ManualClock::new(1_000_000);
        let manager = manager(&clock);
        let layers = [layer(
            Scope::ApiKey,
            "apikey:diagnostic",
            1,
            rpm,
            tpm,
            concurrency,
        )];
        bootstrap_then_grant(
            &manager,
            &clock,
            &layers,
            grant_rpm,
            grant_tpm,
            grant_concurrency,
            10_000,
        );

        let (first, admitted) = manager.admit(admission(expected_current, &layers));
        assert_eq!(admitted.mode, DecisionMode::Allocated);
        manager.commit(&first);
        if dimension != Dimension::Concurrency {
            manager.release(&first);
        }

        let (_, rejected) = manager.admit(admission(requested, &layers));
        assert_eq!(rejected.dimension, Some(dimension));
        let local = rejected
            .local_usage
            .expect("rejected dimension must retain the local admission snapshot");
        assert_eq!(local.current_value, expected_current);
        assert_eq!(local.threshold, expected_current);
        assert_eq!(local.available, 0);

        manager.release(&first);
    }
}

#[tokio::test]
async fn waits_once_for_demand_sized_grant_without_double_counting_demand() {
    let clock = ManualClock::new(1_000_000);
    let manager = Arc::new(waiting_manager(&clock, Duration::from_secs(1)));
    manager.set_sync_actor_started(true);
    let layers = [layer(Scope::ApiKey, "apikey:wait", 1, 10, 1_000, 1)];
    bootstrap_then_grant(&manager, &clock, &layers, 10, 100, 1, 10_000);

    let (spent, decision) = manager.admit(admission(100, &layers));
    assert_eq!(decision.mode, DecisionMode::Allocated);
    manager.commit(&spent);
    manager.release(&spent);
    let old_pending = manager
        .prepare_sync_request()
        .expect("old batch must be frozen");

    let waiter = {
        let manager = Arc::clone(&manager);
        let layers = layers.clone();
        tokio::spawn(async move { manager.admit_with_wait(admission(600, &layers)).await })
    };

    manager.wait_for_sync_wake().await;
    acknowledge(&manager, &old_pending, clock.now(), Vec::new());

    // The wake-originated request is immediately available in the next sequence;
    // it is not held until the normal ticker, and its demand was recorded once.
    let demand = manager
        .prepare_sync_request()
        .expect("demand must be collected immediately after old ack");
    assert_eq!(demand.sequence, old_pending.sequence + 1);
    assert_eq!(demand.entries[0].demand_requests, 1);
    assert_eq!(demand.entries[0].demand_tokens, 600);
    acknowledge(
        &manager,
        &demand,
        clock.now(),
        vec![grant(&layers[0], 10, 600, 1, clock.now() + 10_000)],
    );

    let (permit, decision, outcome) = waiter.await.expect("waiter must finish");
    assert_eq!(decision.mode, DecisionMode::Allocated);
    assert_eq!(outcome, Some(AdmissionWaitOutcome::Recovered));
    manager.rollback(&permit);
    manager.release(&permit);
}

#[tokio::test]
async fn unrelated_ack_keeps_target_demand_waiting_until_its_own_batch_ack() {
    let clock = ManualClock::new(1_000_000);
    let manager = waiting_manager(&clock, Duration::from_secs(1));
    manager.set_sync_actor_started(true);
    let unrelated = [layer(Scope::ApiKey, "apikey:unrelated", 1, 1, 0, 0)];
    let target = [layer(Scope::ApiKey, "apikey:target", 1, 1, 0, 0)];

    assert!(manager.admit(admission(0, &unrelated)).1.rejected());
    let old_pending = manager.prepare_sync_request().unwrap();
    let waiter = manager.admit_with_wait(admission(0, &target));
    tokio::pin!(waiter);
    assert!(futures_util::poll!(&mut waiter).is_pending());

    // An unrelated acknowledgement wakes the global watch. The actor can
    // collect target demand before the waiter resumes, but has not received
    // target's authoritative result yet.
    acknowledge(&manager, &old_pending, clock.now(), Vec::new());
    let target_pending = manager.prepare_sync_request().unwrap();
    assert_eq!(target_pending.entries.len(), 1);
    assert_eq!(target_pending.entries[0].identity, target[0].identity);
    assert_eq!(target_pending.entries[0].demand_requests, 1);
    assert!(
        futures_util::poll!(&mut waiter).is_pending(),
        "an unrelated ack must not reject demand still awaiting its own batch ack"
    );

    let mut exhausted = grant(&target[0], 0, 0, 0, clock.now() + 10_000);
    exhausted.usage = Some(crate::quota::CoordinatorUsageSnapshot {
        snapshot_at_ms: clock.now(),
        rpm: crate::quota::ResourceUsageSnapshot {
            total_limit: 1,
            current_usage: 1,
            observed_usage: Some(1),
            ..Default::default()
        },
        ..Default::default()
    });
    acknowledge(&manager, &target_pending, clock.now(), vec![exhausted]);
    let (_, decision, outcome) = waiter.await;
    assert!(decision.rejected());
    assert_eq!(decision.dimension, Some(Dimension::Rpm));
    assert_eq!(decision.usage.unwrap().current_usage, 1);
    assert_eq!(outcome, Some(AdmissionWaitOutcome::Rejected));
}

#[tokio::test]
async fn failed_inflight_demand_rejects_without_an_authoritative_usage_snapshot() {
    let clock = ManualClock::new(1_000_000);
    let manager = waiting_manager(&clock, Duration::from_secs(1));
    manager.set_sync_actor_started(true);
    let layers = [layer(Scope::ApiKey, "apikey:transport-failure", 1, 1, 0, 0)];
    let waiter = manager.admit_with_wait(admission(0, &layers));
    tokio::pin!(waiter);
    assert!(futures_util::poll!(&mut waiter).is_pending());
    let pending = manager.prepare_sync_request().unwrap();

    manager.note_sync_failure();
    let (_, decision, outcome) = waiter.await;
    assert!(decision.rejected());
    assert!(
        decision.usage.is_none(),
        "transport failure must remain a 503"
    );
    assert_eq!(outcome, Some(AdmissionWaitOutcome::Rejected));
    assert_eq!(manager.prepare_sync_request().unwrap(), pending);
}

#[test]
fn failure_after_admission_recheck_invalidates_the_prior_authoritative_snapshot() {
    let clock = ManualClock::new(1_000_000);
    let manager = waiting_manager(&clock, Duration::from_secs(1));
    let layers = [layer(
        Scope::ApiKey,
        "apikey:failure-after-recheck",
        1,
        1,
        0,
        0,
    )];
    manager.admit(admission(0, &layers));
    let pending = manager.prepare_sync_request().unwrap();
    let mut exhausted = grant(&layers[0], 0, 0, 0, clock.now() + 10_000);
    exhausted.usage = Some(crate::quota::CoordinatorUsageSnapshot {
        snapshot_at_ms: clock.now(),
        rpm: crate::quota::ResourceUsageSnapshot {
            total_limit: 1,
            current_usage: 1,
            ..Default::default()
        },
        ..Default::default()
    });
    acknowledge(&manager, &pending, clock.now(), vec![exhausted]);

    manager.admit(admission(0, &layers));
    let (_, mut decision, demand_pending) =
        manager.retry_admission_after_sync(&admission(0, &layers));
    assert!(decision.rejected());
    assert!(decision.usage.is_some());
    assert!(demand_pending);

    // Another thread can record a coordinator failure after the recheck but
    // before the waiter decides to return. Its prior 429 snapshot is now stale.
    manager.note_sync_failure();
    assert!(manager.should_finish_admission_wait(&mut decision, demand_pending));
    assert!(
        decision.usage.is_none(),
        "a failure observed after recheck must produce a 503, not the prior 429"
    );
}

#[tokio::test(start_paused = true)]
async fn unrelated_ack_does_not_extend_the_inflight_demand_wait_budget() {
    let clock = ManualClock::new(1_000_000);
    let budget = Duration::from_secs(1);
    let manager = waiting_manager(&clock, budget);
    manager.set_sync_actor_started(true);
    let unrelated = [layer(Scope::ApiKey, "apikey:unrelated-timeout", 1, 1, 0, 0)];
    let target = [layer(Scope::ApiKey, "apikey:target-timeout", 1, 1, 0, 0)];
    manager.admit(admission(0, &unrelated));
    let old_pending = manager.prepare_sync_request().unwrap();
    let started = tokio::time::Instant::now();
    let waiter = manager.admit_with_wait(admission(0, &target));
    tokio::pin!(waiter);
    assert!(futures_util::poll!(&mut waiter).is_pending());

    acknowledge(&manager, &old_pending, clock.now(), Vec::new());
    let pending = manager.prepare_sync_request().unwrap();
    tokio::time::advance(Duration::from_millis(900)).await;
    assert!(futures_util::poll!(&mut waiter).is_pending());
    tokio::time::advance(Duration::from_millis(100)).await;
    let (_, decision, outcome) = waiter.await;
    assert!(decision.rejected());
    assert!(decision.usage.is_none());
    assert_eq!(outcome, Some(AdmissionWaitOutcome::TimedOut));
    assert_eq!(started.elapsed(), budget);
    assert_eq!(manager.prepare_sync_request().unwrap(), pending);
}

#[tokio::test]
async fn insufficient_demand_grant_is_rejected_promptly_after_ack() {
    let clock = ManualClock::new(1_000_000);
    let manager = Arc::new(waiting_manager(&clock, Duration::from_secs(1)));
    manager.set_sync_actor_started(true);
    let layers = [layer(Scope::ApiKey, "apikey:insufficient", 1, 10, 1_000, 1)];
    bootstrap_then_grant(&manager, &clock, &layers, 10, 100, 1, 10_000);
    let (spent, _) = manager.admit(admission(100, &layers));
    manager.commit(&spent);
    manager.release(&spent);
    let old_pending = manager
        .prepare_sync_request()
        .expect("old batch must be frozen");

    let waiter = {
        let manager = Arc::clone(&manager);
        let layers = layers.clone();
        tokio::spawn(async move { manager.admit_with_wait(admission(600, &layers)).await })
    };

    manager.wait_for_sync_wake().await;
    acknowledge(&manager, &old_pending, clock.now(), Vec::new());
    let demand = manager
        .prepare_sync_request()
        .expect("demand batch must follow the old acknowledgement");
    acknowledge(
        &manager,
        &demand,
        clock.now(),
        vec![grant(&layers[0], 10, 100, 1, clock.now() + 10_000)],
    );

    let (_, decision, outcome) = tokio::time::timeout(Duration::from_millis(100), waiter)
        .await
        .expect("an authoritative insufficient grant must not consume the wait timeout")
        .expect("waiter must finish");
    assert!(decision.rejected());
    assert_eq!(outcome, Some(AdmissionWaitOutcome::Rejected));
}

#[tokio::test]
async fn demand_over_authoritative_tpm_is_rejected_without_waiting() {
    let clock = ManualClock::new(1_000_000);
    let manager = waiting_manager(&clock, Duration::from_secs(1));
    manager.set_sync_actor_started(true);
    let layers = [layer(Scope::ApiKey, "apikey:over-limit", 1, 10, 500, 1)];
    bootstrap_then_grant(&manager, &clock, &layers, 10, 100, 1, 10_000);

    let (_, decision, outcome) = manager.admit_with_wait(admission(501, &layers)).await;
    assert!(decision.rejected());
    assert_eq!(decision.dimension, Some(Dimension::Tpm));
    assert_eq!(outcome, None);
}

#[tokio::test]
async fn demand_wait_timeout_keeps_original_rejection() {
    let clock = ManualClock::new(1_000_000);
    let manager = waiting_manager(&clock, Duration::from_millis(5));
    manager.set_sync_actor_started(true);
    let layers = [layer(Scope::ApiKey, "apikey:timeout", 1, 10, 1_000, 1)];
    bootstrap_then_grant(&manager, &clock, &layers, 10, 100, 1, 10_000);
    let (spent, _) = manager.admit(admission(100, &layers));
    manager.commit(&spent);
    manager.release(&spent);
    let old_pending = manager
        .prepare_sync_request()
        .expect("old batch must be frozen");

    let (_, decision, outcome) = manager.admit_with_wait(admission(600, &layers)).await;
    assert!(decision.rejected());
    assert_eq!(outcome, Some(AdmissionWaitOutcome::TimedOut));
    acknowledge(&manager, &old_pending, clock.now(), Vec::new());
    let pending = manager
        .prepare_sync_request()
        .expect("timed-out demand must remain pending for the next sequence");
    assert_eq!(pending.entries[0].demand_requests, 1);
    assert_eq!(pending.entries[0].demand_tokens, 600);
}

#[tokio::test]
async fn recoverable_miss_without_running_actor_is_immediately_rejected() {
    let clock = ManualClock::new(1_000_000);
    let manager = waiting_manager(&clock, Duration::from_secs(1));
    let layers = [layer(Scope::ApiKey, "apikey:no-actor", 1, 10, 1_000, 1)];
    bootstrap_then_grant(&manager, &clock, &layers, 10, 100, 1, 10_000);
    let (spent, _) = manager.admit(admission(100, &layers));
    manager.commit(&spent);
    manager.release(&spent);

    let (_, decision, outcome) = manager.admit_with_wait(admission(600, &layers)).await;
    assert!(decision.rejected());
    assert_eq!(outcome, None);
}

#[test]
fn admission_wait_outcomes_have_closed_metric_labels() {
    assert_eq!(AdmissionWaitOutcome::Recovered.as_str(), "recovered");
    assert_eq!(AdmissionWaitOutcome::Rejected.as_str(), "rejected");
    assert_eq!(AdmissionWaitOutcome::TimedOut.as_str(), "timeout");
}

#[test]
fn decodes_quota_v4_coordinator_usage_snapshot() {
    let response: SyncResponse = serde_json::from_value(serde_json::json!({
        "contract_version": 4,
        "ack_sequence": 1,
        "server_time_ms": 1_786_908_000_000_i64,
        "grants": [{
            "grant_id": "grant-1", "scope": "apikey", "identity": "apikey:9",
            "generation": 40, "rpm": 1, "tpm": 100, "concurrency": 1,
            "overdraft_rpm": 0, "overdraft_tpm": 0, "overdraft_concurrency": 0,
            "expires_at_ms": 1_786_908_010_000_i64,
            "usage": {
                "snapshot_at_ms": 1_786_908_000_000_i64,
                "rpm": {"total_limit": 10, "current_usage": 2, "observed_usage": 3, "available": 8, "reserved": 1},
                "tpm": {"total_limit": 200000, "current_usage": 89136, "observed_usage": 157800, "available": 110864, "reserved": 44979},
                "concurrency": {"total_limit": 5, "current_usage": 1, "available": 4, "reserved": 3}
            }
        }]
    }))
    .expect("quota coordinator response");

    let usage = response.grants[0].usage.as_ref().expect("usage snapshot");
    assert_eq!(usage.snapshot_at_ms, 1_786_908_000_000);
    assert_eq!(usage.tpm.current_usage, 89_136);
    assert_eq!(usage.tpm.observed_usage, Some(157_800));
    assert_eq!(usage.concurrency.observed_usage, None);
}

#[test]
fn rejects_missing_duplicate_and_invalid_layers() {
    let clock = ManualClock::new(1_000_000);
    let manager = manager(&clock);
    let (_, missing) = manager.admit(admission(1, &[]));
    assert_eq!(missing.reason, Some(EmergencyReason::InvalidLayer));

    let one = layer(Scope::ApiKey, "apikey:1", 1, 0, 0, 0);
    let (_, duplicate) = manager.admit(admission(1, &[one.clone(), one]));
    assert_eq!(duplicate.reason, Some(EmergencyReason::InvalidLayer));

    let invalid = layer(Scope::ApiKey, " ", 1, 1, 1, 1);
    let (_, invalid) = manager.admit(admission(1, &[invalid]));
    assert_eq!(invalid.reason, Some(EmergencyReason::InvalidLayer));
}

#[test]
fn unlimited_layers_observe_usage_without_requesting_capacity() {
    let clock = ManualClock::new(1_000_000);
    let manager = manager(&clock);
    let layers = [
        layer(Scope::ApiKey, "apikey:1", 1, 0, 0, 0),
        layer(Scope::ApiKey, "apikey:2", 2, 0, 0, 0),
    ];
    let (permit, decision) = manager.admit(admission(0, &layers));
    assert_eq!(decision.mode, DecisionMode::Allocated);
    manager.reconcile(&permit, 900);
    manager.release(&permit);

    let request = manager.prepare_sync_request().unwrap();
    assert_eq!(request.entries.len(), 2);
    for entry in request.entries {
        assert_eq!(entry.observed_requests_delta, 1);
        assert_eq!(entry.actual_tokens_delta, 900);
        assert_eq!(
            (entry.want_rpm, entry.want_tpm, entry.want_concurrency),
            (0, 0, 0)
        );
    }
}

#[test]
fn consumes_multiple_layers_atomically_and_reconciles_once() {
    let clock = ManualClock::new(1_000_000);
    let manager = manager(&clock);
    let layers = [
        layer(Scope::ApiKey, "apikey:1", 1, 10, 1_000, 2),
        layer(Scope::ApiKey, "apikey:2", 2, 10, 1_000, 2),
    ];
    bootstrap_then_grant(&manager, &clock, &layers, 1, 100, 2, 10_000);

    let (first, decision) = manager.admit(admission(40, &layers));
    assert_eq!(decision.mode, DecisionMode::Allocated);
    manager.reconcile(&first, 25);
    manager.reconcile(&first, 1);
    manager.release(&first);
    manager.release(&first);

    let (_, rejected) = manager.admit(admission(1, &layers));
    assert!(rejected.rejected());
    let request = manager.prepare_sync_request().unwrap();
    assert_eq!(request.entries.len(), 2);
    for entry in request.entries {
        assert_eq!(entry.used_requests_delta, 1);
        assert_eq!(entry.estimated_tokens_delta, 40);
        assert_eq!(entry.actual_tokens_delta, 25);
        assert_eq!(entry.refund_tokens_delta, 15);
    }
}

#[test]
fn output_debt_switches_next_request_to_input_fallback() {
    let clock = ManualClock::new(1_000_000);
    let manager = manager(&clock);
    let layers = [layer(Scope::ApiKey, "apikey:debt", 1, 10, 100, 1)];
    bootstrap_then_grant(&manager, &clock, &layers, 10, 100, 1, 10_000);

    let (permit, decision) = manager.admit(admission(20, &layers));
    assert_eq!(decision.mode, DecisionMode::Allocated);
    manager.reconcile(&permit, 80);
    manager.release(&permit);
    let request = manager.prepare_sync_request().unwrap();
    let entry = &request.entries[0];
    assert_eq!(entry.estimated_tokens_delta, 20);
    assert_eq!(entry.actual_tokens_delta, 80);
    assert_eq!(entry.debt_tokens_delta, 60);
    assert_eq!(entry.available_tpm, 20);

    let (_, next) = manager.admit(admission(21, &layers));
    assert_eq!(next.mode, DecisionMode::InputFallback);
}

#[test]
fn refund_returns_unused_tpm_to_the_same_capacity_class() {
    let clock = ManualClock::new(1_000_000);
    let manager = manager(&clock);
    let layers = [layer(Scope::ApiKey, "apikey:refund", 1, 10, 100, 1)];
    bootstrap_then_grant(&manager, &clock, &layers, 10, 100, 1, 10_000);

    let (permit, _) = manager.admit(admission(80, &layers));
    manager.reconcile(&permit, 30);
    manager.release(&permit);
    let request = manager.prepare_sync_request().unwrap();
    assert_eq!(request.entries[0].refund_tokens_delta, 50);
    assert_eq!(request.entries[0].available_tpm, 70);
}

#[test]
fn commit_rollback_and_reconcile_are_mutually_exclusive_and_idempotent() {
    let clock = ManualClock::new(1_000_000);
    let manager = manager(&clock);
    let layers = [layer(Scope::ApiKey, "apikey:commit", 1, 10, 100, 1)];
    bootstrap_then_grant(&manager, &clock, &layers, 10, 100, 1, 10_000);

    let (permit, _) = manager.admit(admission(25, &layers));
    manager.commit(&permit);
    manager.commit(&permit);
    manager.rollback(&permit);
    manager.reconcile(&permit, 1);
    manager.release(&permit);
    let request = manager.prepare_sync_request().unwrap();
    let entry = &request.entries[0];
    assert_eq!(entry.used_requests_delta, 1);
    assert_eq!(entry.estimated_tokens_delta, 25);
    assert_eq!(entry.actual_tokens_delta, 0);
}

#[test]
fn rollback_during_pending_retry_keeps_request_stable_without_overfill() {
    let clock = ManualClock::new(1_000_000);
    let manager = manager(&clock);
    let layers = [layer(Scope::ApiKey, "apikey:rollback", 1, 10, 100, 1)];
    bootstrap_then_grant(&manager, &clock, &layers, 10, 100, 1, 10_000);

    let (permit, _) = manager.admit(admission(40, &layers));
    let pending = manager.prepare_sync_request().unwrap();
    manager.rollback(&permit);
    manager.release(&permit);
    assert_eq!(manager.prepare_sync_request().unwrap(), pending);
    acknowledge(
        &manager,
        &pending,
        clock.now(),
        vec![grant(&layers[0], 10, 100, 1, clock.now() + 10_000)],
    );

    let (full_capacity, decision) = manager.admit(admission(100, &layers));
    assert_eq!(decision.mode, DecisionMode::Allocated);
    manager.rollback(&full_capacity);
    manager.release(&full_capacity);
    let next = manager.prepare_sync_request().unwrap();
    assert_eq!(next.sequence, pending.sequence + 1);
}

#[test]
fn retry_sequence_and_body_remain_identical_until_valid_ack() {
    let clock = ManualClock::new(1_000_000);
    let manager = manager(&clock);
    let layers = [layer(Scope::ApiKey, "apikey:sequence", 1, 10, 100, 1)];
    let (first, _) = manager.admit(admission(10, &layers));
    manager.reconcile(&first, 8);
    manager.release(&first);
    let pending = manager.prepare_sync_request().unwrap();

    manager.note_sync_failure();
    let (second, _) = manager.admit(admission(10, &layers));
    manager.reconcile(&second, 15);
    manager.release(&second);
    assert_eq!(manager.prepare_sync_request().unwrap(), pending);
    let mismatch = manager.acknowledge_sync(SyncResponse {
        contract_version: CONTRACT_VERSION,
        ack_sequence: pending.sequence + 1,
        server_time_ms: clock.now(),
        grants: vec![],
    });
    assert!(matches!(
        mismatch,
        Err(SyncStateError::AckSequenceMismatch { .. })
    ));
    assert_eq!(manager.prepare_sync_request().unwrap(), pending);

    acknowledge(&manager, &pending, clock.now(), vec![]);
    let next = manager.prepare_sync_request().unwrap();
    assert_eq!(next.sequence, pending.sequence + 1);
    assert_eq!(next.entries[0].emergency_requests_delta, 0);
    assert_eq!(next.entries[0].emergency_tokens_delta, 0);
}

#[test]
fn release_immediately_reuses_concurrency_and_is_idempotent() {
    let clock = ManualClock::new(1_000_000);
    let manager = manager(&clock);
    let layers = [layer(Scope::ApiKey, "apikey:cc", 1, 0, 0, 1)];
    bootstrap_then_grant(&manager, &clock, &layers, 0, 0, 1, 10_000);

    let (first, first_decision) = manager.admit(admission(0, &layers));
    assert_eq!(first_decision.mode, DecisionMode::Allocated);
    let (_, blocked) = manager.admit(admission(0, &layers));
    assert!(blocked.rejected());
    manager.release(&first);
    manager.release(&first);
    let (_, reopened) = manager.admit(admission(0, &layers));
    assert_eq!(reopened.mode, DecisionMode::Allocated);
}

#[test]
fn uncoordinated_requests_are_rejected_across_api_keys() {
    let clock = ManualClock::new(1_000_000);
    let manager = manager(&clock);
    let api_key = layer(Scope::ApiKey, "apikey:shared", 1, 30, 20_000, 20);
    let first_layers = [
        layer(Scope::ApiKey, "apikey:a", 1, 10, 10_000, 5),
        api_key.clone(),
    ];
    let (_, first) = manager.admit(admission(10, &first_layers));
    assert_eq!(first.mode, DecisionMode::Rejected);

    let second_layers = [layer(Scope::ApiKey, "apikey:b", 1, 10, 10_000, 5), api_key];
    let (_, second) = manager.admit(admission(10, &second_layers));
    assert!(second.rejected());
}

#[test]
fn sync_failure_never_creates_per_instance_emergency_capacity() {
    let clock = ManualClock::new(1_000_000);
    let manager = manager(&clock);
    let layers = [layer(Scope::ApiKey, "apikey:emergency", 1, 10, 100, 1)];
    let (_, first) = manager.admit(admission(1, &layers));
    assert_eq!(first.mode, DecisionMode::Rejected);
    manager.note_sync_failure();
    let (_, after_failure) = manager.admit(admission(1, &layers));
    assert_eq!(after_failure.mode, DecisionMode::Rejected);
    let (_, second) = manager.admit(admission(1, &layers));
    assert!(second.rejected());
    clock.advance(3_001);
    let (_, expired) = manager.admit(admission(1, &layers));
    assert!(expired.rejected());
}

#[test]
fn coordinated_cycle_expiry_requires_a_fresh_grant() {
    let clock = ManualClock::new(1_000_000);
    let manager = manager(&clock);
    let layers = [layer(Scope::ApiKey, "apikey:cycle", 1, 100, 200_000, 15)];
    let (_, first) = manager.admit(admission(16, &layers));
    assert_eq!(first.mode, DecisionMode::Rejected);
    let pending = manager.prepare_sync_request().unwrap();
    acknowledge(
        &manager,
        &pending,
        clock.now(),
        vec![grant(&layers[0], 1, 100, 1, clock.now() + 1_000)],
    );
    let (allocated, decision) = manager.admit(admission(16, &layers));
    assert_eq!(decision.mode, DecisionMode::Allocated);
    manager.commit(&allocated);
    manager.release(&allocated);
    clock.advance(1_001);

    let (_, decision) = manager.admit(admission(16, &layers));
    assert_eq!(decision.mode, DecisionMode::Rejected);
    let (_, once) = manager.admit(admission(16, &layers));
    assert!(once.rejected());
}

#[test]
fn expired_cycle_stays_closed_after_inflight_release() {
    let clock = ManualClock::new(1_000_000);
    let manager = manager(&clock);
    let layers = [layer(
        Scope::ApiKey,
        "apikey:inflight-cycle",
        1,
        100,
        1_000,
        1,
    )];
    let (_, decision) = manager.admit(admission(10, &layers));
    assert_eq!(decision.mode, DecisionMode::Rejected);
    let pending = manager.prepare_sync_request().unwrap();
    acknowledge(
        &manager,
        &pending,
        clock.now(),
        vec![grant(&layers[0], 1, 100, 1, clock.now() + 1_000)],
    );
    clock.advance(1_001);

    let (_, while_inflight) = manager.admit(admission(10, &layers));
    assert!(while_inflight.rejected());
    let active = manager.admit(admission(10, &layers)).0;
    manager.release(&active);
    let (_, after_release) = manager.admit(admission(10, &layers));
    assert_eq!(after_release.mode, DecisionMode::Rejected);
}

#[test]
fn partial_grant_does_not_reopen_bootstrap_cycle() {
    let clock = ManualClock::new(1_000_000);
    let manager = manager(&clock);
    let layers = [layer(Scope::ApiKey, "apikey:partial", 1, 100, 1_000, 1)];
    let (bootstrap, _) = manager.admit(admission(10, &layers));
    manager.commit(&bootstrap);
    manager.release(&bootstrap);
    let pending = manager.prepare_sync_request().unwrap();
    acknowledge(
        &manager,
        &pending,
        clock.now(),
        vec![grant(&layers[0], 1, 0, 1, clock.now() + 1_000)],
    );
    clock.advance(1_001);
    let (_, rejected) = manager.admit(admission(10, &layers));
    assert!(rejected.rejected());
}

#[test]
fn server_relative_expiry_ignores_gateway_clock_skew() {
    let clock = ManualClock::new(9_000_000);
    let manager = manager(&clock);
    let layers = [layer(Scope::ApiKey, "apikey:skew", 1, 10, 100, 1)];
    let (bootstrap, _) = manager.admit(admission(1, &layers));
    manager.rollback(&bootstrap);
    manager.release(&bootstrap);
    let pending = manager.prepare_sync_request().unwrap();
    acknowledge(
        &manager,
        &pending,
        1_000_000,
        vec![grant(&layers[0], 1, 100, 1, 1_001_000)],
    );
    let (_, decision) = manager.admit(admission(1, &layers));
    assert_eq!(decision.mode, DecisionMode::Allocated);
}

#[test]
fn mismatched_generation_fails_closed() {
    let clock = ManualClock::new(1_000_000);
    let manager = manager(&clock);
    let layers = [layer(Scope::ApiKey, "apikey:generation", 7, 10, 100, 1)];
    let (bootstrap, _) = manager.admit(admission(1, &layers));
    manager.commit(&bootstrap);
    manager.release(&bootstrap);
    let pending = manager.prepare_sync_request().unwrap();
    let mut wrong = grant(&layers[0], 10, 100, 1, clock.now() + 10_000);
    wrong.generation = 8;
    acknowledge(&manager, &pending, clock.now(), vec![wrong]);

    let (_, decision) = manager.admit(admission(1, &layers));
    assert_eq!(decision.mode, DecisionMode::Rejected);
    assert_eq!(decision.reason, Some(EmergencyReason::GenerationMismatch));
}

#[test]
fn concurrent_multilayer_admission_never_partially_debits() {
    assert_eq!(SHARD_COUNT, 256);
    let clock = ManualClock::new(1_000_000);
    let manager = Arc::new(manager(&clock));
    let layers = [
        layer(Scope::ApiKey, "apikey:atomic-primary", 1, 100, 10_000, 0),
        layer(Scope::ApiKey, "apikey:atomic-secondary", 1, 100, 10_000, 0),
    ];
    bootstrap_then_grant(&manager, &clock, &layers, 100, 10_000, 0, 10_000);

    let mut workers = Vec::new();
    for _ in 0..8 {
        let manager = manager.clone();
        let layers = layers.clone();
        workers.push(thread::spawn(move || {
            let mut admitted = 0;
            for _ in 0..25 {
                let (permit, decision) = manager.admit(admission(1, &layers));
                if !decision.rejected() {
                    admitted += 1;
                    manager.commit(&permit);
                    manager.release(&permit);
                }
            }
            admitted
        }));
    }
    let admitted: i64 = workers
        .into_iter()
        .map(|worker| worker.join().unwrap())
        .sum();
    assert_eq!(admitted, 100);

    let request = manager.prepare_sync_request().unwrap();
    assert_eq!(request.entries.len(), 2);
    for entry in request.entries {
        assert_eq!(entry.used_requests_delta, 100);
        assert_eq!(entry.estimated_tokens_delta, 100);
    }
}

#[test]
fn grant_snapshot_replaces_remaining_balance_instead_of_extending_it() {
    let clock = ManualClock::new(1_000_000);
    let manager = manager(&clock);
    let layers = [layer(Scope::ApiKey, "apikey:snapshot", 1, 10, 1_000, 0)];
    bootstrap_then_grant(&manager, &clock, &layers, 2, 200, 0, 10_000);

    let (spent, _) = manager.admit(admission(100, &layers));
    manager.commit(&spent);
    manager.release(&spent);
    let pending = manager.prepare_sync_request().unwrap();
    acknowledge(
        &manager,
        &pending,
        clock.now(),
        vec![grant(&layers[0], 2, 200, 0, clock.now() + 10_000)],
    );

    for _ in 0..2 {
        let (permit, decision) = manager.admit(admission(100, &layers));
        assert_eq!(decision.mode, DecisionMode::Allocated);
        manager.commit(&permit);
        manager.release(&permit);
    }
    let (_, exhausted) = manager.admit(admission(1, &layers));
    assert!(exhausted.rejected());
}

#[test]
fn input_fallback_only_consumes_the_input_guard() {
    let clock = ManualClock::new(1_000_000);
    let manager = manager(&clock);
    let layers = [layer(Scope::ApiKey, "apikey:overdraft", 1, 10, 1_000, 0)];
    let (bootstrap, _) = manager.admit(admission(1, &layers));
    manager.commit(&bootstrap);
    manager.release(&bootstrap);
    let pending = manager.prepare_sync_request().unwrap();
    let mut capacity = grant(&layers[0], 2, 100, 0, clock.now() + 10_000);
    capacity.overdraft_rpm = 1;
    capacity.overdraft_tpm = 25;
    acknowledge(&manager, &pending, clock.now(), vec![capacity]);

    let (permit, decision) = manager.admit(admission_with_total(10, 110, &layers));
    assert_eq!(decision.mode, DecisionMode::InputFallback);
    manager.reconcile(&permit, 50);
    manager.release(&permit);
    let request = manager.prepare_sync_request().unwrap();
    let entry = &request.entries[0];
    assert_eq!(entry.overdraft_tokens_delta, 10);
    assert_eq!(entry.overdraft_refund_delta, 0);
    assert_eq!(entry.refund_tokens_delta, 0);
    assert_eq!(entry.available_overdraft_tpm, 15);
    assert_eq!(entry.available_tpm, 100);
}

#[test]
fn sync_batch_is_capped_and_uses_exact_wire_names() {
    let clock = ManualClock::new(1_000_000);
    let manager = manager(&clock);
    for identity in 0..513 {
        let layer = layer(Scope::ApiKey, &format!("apikey:{identity:03}"), 1, 0, 0, 0);
        let (permit, decision) = manager.admit(admission(0, &[layer]));
        assert_eq!(decision.mode, DecisionMode::Allocated);
        manager.commit(&permit);
        manager.release(&permit);
    }
    let first = manager.prepare_sync_request().unwrap();
    assert_eq!(first.entries.len(), 512);
    let json = serde_json::to_value(&first).unwrap();
    assert_eq!(json["contract_version"], CONTRACT_VERSION);
    assert_eq!(json["entries"][0]["scope"], "apikey");
    assert!(json["entries"][0].get("estimated_tokens_delta").is_some());
    acknowledge(&manager, &first, clock.now(), vec![]);
    let second = manager.prepare_sync_request().unwrap();
    assert_eq!(second.entries.len(), 1);
    assert_eq!(second.sequence, first.sequence + 1);
}
