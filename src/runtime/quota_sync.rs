//! Single-instance quota coordination actor.
//!
//! The request hot path only updates local sharded state in [`Manager`].
//! This actor sends frozen batches to the coordinator, retrying the same
//! `(instance_id, sequence)` on failure and keeping new deltas for the next batch.

use std::{sync::Arc, time::Duration};

use async_trait::async_trait;
use thiserror::Error;
use tokio::time::{self, MissedTickBehavior};
use tokio_util::sync::CancellationToken;

use crate::{
    adapters::redis_quota::RedisQuotaCoordinator,
    metrics::GatewayMetrics,
    quota::{Manager, SyncRequest, SyncResponse},
};

#[cfg(test)]
const DEFAULT_SYNC_INTERVAL: Duration = Duration::from_millis(20);

/// Remote boundary used by the background actor.
///
/// Only immutable batches cross this boundary, preventing sequence or delta
/// changes before acknowledgement. Production and test adapters implement it.
#[async_trait]
pub(crate) trait QuotaSyncTransport: Send + Sync {
    async fn post_sync(
        &self,
        request: &SyncRequest,
    ) -> Result<SyncResponse, QuotaSyncTransportError>;
}

/// Quota sync failure categories without payloads, URLs or credentials.
#[derive(Clone, Copy, Debug, Error, Eq, PartialEq)]
pub(crate) enum QuotaSyncTransportError {
    #[error("Redis quota coordination transport failed")]
    Transport,
}

#[async_trait]
impl QuotaSyncTransport for RedisQuotaCoordinator {
    async fn post_sync(
        &self,
        request: &SyncRequest,
    ) -> Result<SyncResponse, QuotaSyncTransportError> {
        self.sync(request)
            .await
            .map_err(|_| QuotaSyncTransportError::Transport)
    }
}

/// The single quota synchronization ticker for a Gateway process.
pub(crate) struct QuotaSyncActor<T> {
    manager: Arc<Manager>,
    transport: T,
    interval: Duration,
    metrics: Option<Arc<GatewayMetrics>>,
}

impl<T> QuotaSyncActor<T>
where
    T: QuotaSyncTransport,
{
    pub(crate) fn new(manager: Arc<Manager>, transport: T, interval: Duration) -> Self {
        Self {
            manager,
            transport,
            interval,
            metrics: None,
        }
    }

    pub(crate) fn with_metrics(mut self, metrics: Arc<GatewayMetrics>) -> Self {
        self.metrics = Some(metrics);
        self
    }

    /// Run until cancelled.
    ///
    /// After cancellation, attempt the frozen pending batch once without waiting
    /// for another tick. That final attempt is not cancelled, so shutdown does not
    /// silently discard it; the coordinator timeout bounds the shutdown attempt.
    pub(crate) async fn run(self, cancellation: CancellationToken) {
        self.manager.set_sync_actor_started(true);
        let _started = SyncActorStartedGuard(&self.manager);
        let mut ticker = time::interval(self.interval);
        ticker.set_missed_tick_behavior(MissedTickBehavior::Skip);

        loop {
            tokio::select! {
                _ = cancellation.cancelled() => {
                    sync_once_observed(&self.manager, &self.transport, self.metrics.as_deref()).await;
                    break;
                }
                _ = ticker.tick() => {
                    sync_once_observed(&self.manager, &self.transport, self.metrics.as_deref()).await;
                }
                _ = self.manager.wait_for_sync_wake() => {
                    sync_after_wake(&self.manager, &self.transport, self.metrics.as_deref()).await;
                }
            }
        }
    }
}

struct SyncActorStartedGuard<'a>(&'a Manager);

impl Drop for SyncActorStartedGuard<'_> {
    fn drop(&mut self) {
        self.0.set_sync_actor_started(false);
    }
}

async fn sync_after_wake<T>(manager: &Manager, transport: &T, metrics: Option<&GatewayMetrics>)
where
    T: QuotaSyncTransport,
{
    let had_pending_batch = manager.has_pending_sync_request();
    if sync_once_observed(manager, transport, metrics).await == SyncAttempt::Acknowledged
        && had_pending_batch
    {
        // A wake may first acknowledge a pre-existing immutable batch. Run one
        // immediate collection pass so the demand that triggered this wake does
        // not wait until the regular ticker.
        sync_once_observed(manager, transport, metrics).await;
    }
}

#[derive(Clone, Copy, Debug, Eq, PartialEq)]
enum SyncAttempt {
    Idle,
    Acknowledged,
    TransportFailed,
    ProtocolFailed,
}

async fn sync_once_observed<T>(
    manager: &Manager,
    transport: &T,
    metrics: Option<&GatewayMetrics>,
) -> SyncAttempt
where
    T: QuotaSyncTransport,
{
    let started = std::time::Instant::now();
    let attempt = sync_once(manager, transport).await;
    let outcome = match attempt {
        SyncAttempt::Idle => return attempt,
        SyncAttempt::Acknowledged => "success",
        SyncAttempt::TransportFailed => "transport_error",
        SyncAttempt::ProtocolFailed => "protocol_error",
    };
    if let Some(metrics) = metrics {
        metrics.observe_local_quota_sync(outcome, started.elapsed());
    }
    attempt
}

/// Perform one coordination attempt without internal retries.
///
/// The ticker controls retries, allowing at most one outbound sync per process.
/// `prepare_sync_request` returns the same immutable batch until acknowledged.
async fn sync_once<T>(manager: &Manager, transport: &T) -> SyncAttempt
where
    T: QuotaSyncTransport,
{
    let Some(request) = manager.prepare_sync_request() else {
        return SyncAttempt::Idle;
    };

    let response = match transport.post_sync(&request).await {
        Ok(response) => response,
        Err(_) => {
            manager.note_sync_failure();
            return SyncAttempt::TransportFailed;
        }
    };

    if manager.acknowledge_sync(response).is_ok() {
        SyncAttempt::Acknowledged
    } else {
        // Treat sequence/version mismatch as failure and retry the unchanged batch.
        // Preserve emergency semantics for future acknowledgement rejection cases.
        manager.note_sync_failure();
        SyncAttempt::ProtocolFailed
    }
}

#[cfg(test)]
mod tests {
    use std::{collections::VecDeque, sync::Mutex};

    use super::*;
    use crate::quota::{Admission, CONTRACT_VERSION, DecisionMode, Layer, Scope};

    #[derive(Clone, Copy)]
    enum ScriptedOutcome {
        TransportFailure,
        Ack,
    }

    #[derive(Default)]
    struct ScriptedState {
        outcomes: Mutex<VecDeque<ScriptedOutcome>>,
        requests: Mutex<Vec<SyncRequest>>,
    }

    #[derive(Clone, Default)]
    struct ScriptedTransport {
        state: Arc<ScriptedState>,
    }

    impl ScriptedTransport {
        fn with_outcomes(outcomes: impl IntoIterator<Item = ScriptedOutcome>) -> Self {
            Self {
                state: Arc::new(ScriptedState {
                    outcomes: Mutex::new(outcomes.into_iter().collect()),
                    requests: Mutex::new(Vec::new()),
                }),
            }
        }

        fn requests(&self) -> Vec<SyncRequest> {
            self.state
                .requests
                .lock()
                .expect("scripted requests lock")
                .clone()
        }
    }

    #[async_trait]
    impl QuotaSyncTransport for ScriptedTransport {
        async fn post_sync(
            &self,
            request: &SyncRequest,
        ) -> Result<SyncResponse, QuotaSyncTransportError> {
            self.state
                .requests
                .lock()
                .expect("scripted requests lock")
                .push(request.clone());
            match self
                .state
                .outcomes
                .lock()
                .expect("scripted outcomes lock")
                .pop_front()
                .unwrap_or(ScriptedOutcome::Ack)
            {
                ScriptedOutcome::TransportFailure => Err(QuotaSyncTransportError::Transport),
                ScriptedOutcome::Ack => Ok(SyncResponse {
                    contract_version: CONTRACT_VERSION,
                    ack_sequence: request.sequence,
                    server_time_ms: request.sent_at_ms,
                    grants: Vec::new(),
                }),
            }
        }
    }

    fn dirty_manager() -> Arc<Manager> {
        let manager = Arc::new(Manager::new(crate::quota::ManagerConfig::new(
            "gateway/boot",
        )));
        let layer = Layer {
            scope: Scope::ApiKey,
            identity: "apikey:1".to_owned(),
            authority_identity: "apikey:1".to_owned(),
            generation: 1,
            rpm_limit: 60,
            tpm_limit: 600,
            concurrency_limit: 1,
        };
        let (permit, decision) = manager.admit(Admission {
            estimated_input_tokens: 1,
            estimated_total_tokens: 1,
            layers: vec![layer],
        });
        assert_eq!(decision.mode, DecisionMode::Rejected);
        manager.commit(&permit);
        manager.release(&permit);
        manager
    }

    #[tokio::test]
    async fn retries_exact_pending_batch_and_delays_new_delta() {
        let manager = dirty_manager();
        let transport = ScriptedTransport::with_outcomes([
            ScriptedOutcome::TransportFailure,
            ScriptedOutcome::Ack,
        ]);

        assert_eq!(
            sync_once(&manager, &transport).await,
            SyncAttempt::TransportFailed
        );

        // New demand after failure belongs to the next sequence, never the frozen batch.
        let layer = Layer {
            scope: Scope::Workspace,
            identity: "workspace:1".to_owned(),
            authority_identity: "apikey:1".to_owned(),
            generation: 1,
            rpm_limit: 60,
            tpm_limit: 600,
            concurrency_limit: 1,
        };
        let (permit, _) = manager.admit(Admission {
            estimated_input_tokens: 1,
            estimated_total_tokens: 1,
            layers: vec![layer],
        });
        manager.commit(&permit);
        manager.release(&permit);

        assert_eq!(
            sync_once(&manager, &transport).await,
            SyncAttempt::Acknowledged
        );

        let requests = transport.requests();
        assert_eq!(requests.len(), 2);
        assert_eq!(requests[0], requests[1]);
        let next = manager
            .prepare_sync_request()
            .expect("new delta must wait for next batch");
        assert_eq!(next.sequence, requests[0].sequence + 1);
        assert!(
            next.entries
                .iter()
                .any(|entry| entry.scope == Scope::Workspace && entry.identity == "workspace:1")
        );
    }

    #[tokio::test]
    async fn wake_acknowledges_old_pending_then_immediately_collects_new_delta() {
        let manager = dirty_manager();
        let old_pending = manager
            .prepare_sync_request()
            .expect("initial pending batch");
        let layer = Layer {
            scope: Scope::Workspace,
            identity: "workspace:wake".to_owned(),
            authority_identity: "apikey:1".to_owned(),
            generation: 1,
            rpm_limit: 60,
            tpm_limit: 600,
            concurrency_limit: 1,
        };
        let (permit, _) = manager.admit(Admission {
            estimated_input_tokens: 1,
            estimated_total_tokens: 1,
            layers: vec![layer],
        });
        manager.commit(&permit);
        manager.release(&permit);
        let transport =
            ScriptedTransport::with_outcomes([ScriptedOutcome::Ack, ScriptedOutcome::Ack]);

        sync_after_wake(&manager, &transport, None).await;

        let requests = transport.requests();
        assert_eq!(requests.len(), 2);
        assert_eq!(requests[0], old_pending);
        assert_eq!(requests[1].sequence, old_pending.sequence + 1);
        assert!(
            requests[1]
                .entries
                .iter()
                .any(|entry| entry.scope == Scope::Workspace && entry.identity == "workspace:wake")
        );
    }

    #[tokio::test]
    async fn cancellation_attempts_one_last_pending_batch_then_exits() {
        let manager = dirty_manager();
        let transport = ScriptedTransport::with_outcomes([ScriptedOutcome::Ack]);
        let cancellation = CancellationToken::new();
        cancellation.cancel();

        tokio::time::timeout(
            Duration::from_millis(100),
            QuotaSyncActor::new(
                Arc::clone(&manager),
                transport.clone(),
                DEFAULT_SYNC_INTERVAL,
            )
            .run(cancellation),
        )
        .await
        .expect("actor must exit after its final attempt");

        assert_eq!(transport.requests().len(), 1);
        assert!(manager.prepare_sync_request().is_none());
    }
}
