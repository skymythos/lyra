//! Planned Pod drain state and authoritative in-process activity counters.
//!
//! A fixed timeout is never used as proof that a Pod is safe to delete. The
//! release controller first detaches the Pod from Kubernetes traffic, then
//! asks the proxy listener to quiesce, and finally waits for this module to
//! report that every tracked activity reached zero.

use std::sync::{
    Arc,
    atomic::{AtomicU8, AtomicU64, AtomicUsize, Ordering},
};

use serde::Serialize;
use tokio_util::sync::CancellationToken;

const SERVING: u8 = 0;
const DETACHING: u8 = 1;
const QUIESCING: u8 = 2;
const QUIESCENT: u8 = 3;

#[derive(Clone)]
pub(crate) struct DrainController {
    inner: Arc<Inner>,
}

struct Inner {
    phase: AtomicU8,
    active_connections: AtomicUsize,
    inflight_requests: AtomicUsize,
    inflight_streams: AtomicUsize,
    upstream_body_drains: AtomicUsize,
    usage_persistence_failures: AtomicU64,
    admitted_requests: AtomicU64,
    quiesce: CancellationToken,
}

#[derive(Clone, Copy, Debug, Eq, PartialEq)]
enum Activity {
    Connection,
    Request,
    Stream,
    UpstreamBodyDrain,
}

pub(crate) struct ActivityGuard {
    controller: DrainController,
    activity: Activity,
}

#[derive(Clone, Copy, Debug, Eq, PartialEq)]
pub(crate) enum Transition {
    Started,
    AlreadyApplied,
    DetachRequired,
}

#[derive(Debug, Serialize)]
pub(crate) struct DrainStatus {
    pub(crate) state: &'static str,
    pub(crate) ready: bool,
    pub(crate) accepting_new_requests: bool,
    pub(crate) active_connections: usize,
    pub(crate) inflight_requests: usize,
    pub(crate) inflight_streams: usize,
    pub(crate) upstream_body_drains: usize,
    pub(crate) usage_report_queue_depth: usize,
    pub(crate) usage_persistence_failures: u64,
    pub(crate) admitted_requests: u64,
}

impl DrainController {
    #[must_use]
    pub(crate) fn new() -> Self {
        Self {
            inner: Arc::new(Inner {
                phase: AtomicU8::new(SERVING),
                active_connections: AtomicUsize::new(0),
                inflight_requests: AtomicUsize::new(0),
                inflight_streams: AtomicUsize::new(0),
                upstream_body_drains: AtomicUsize::new(0),
                usage_persistence_failures: AtomicU64::new(0),
                admitted_requests: AtomicU64::new(0),
                quiesce: CancellationToken::new(),
            }),
        }
    }

    #[must_use]
    pub(crate) fn is_ready(&self) -> bool {
        self.inner.phase.load(Ordering::Acquire) == SERVING
    }

    #[must_use]
    pub(crate) fn is_quiescing(&self) -> bool {
        self.inner.phase.load(Ordering::Acquire) >= QUIESCING
    }

    #[must_use]
    pub(crate) fn quiesce_token(&self) -> CancellationToken {
        self.inner.quiesce.clone()
    }

    pub(crate) fn begin_detach(&self) -> Transition {
        match self.inner.phase.compare_exchange(
            SERVING,
            DETACHING,
            Ordering::AcqRel,
            Ordering::Acquire,
        ) {
            Ok(_) => {
                tracing::info!(
                    target: "gateway.runtime.drain",
                    state = "detaching",
                    "gateway drain state changed"
                );
                Transition::Started
            }
            Err(_) => Transition::AlreadyApplied,
        }
    }

    pub(crate) fn begin_quiesce(&self) -> Transition {
        loop {
            let phase = self.inner.phase.load(Ordering::Acquire);
            match phase {
                SERVING => return Transition::DetachRequired,
                DETACHING => {
                    if self
                        .inner
                        .phase
                        .compare_exchange(DETACHING, QUIESCING, Ordering::AcqRel, Ordering::Acquire)
                        .is_ok()
                    {
                        self.inner.quiesce.cancel();
                        tracing::info!(
                            target: "gateway.runtime.drain",
                            state = "quiescing",
                            "gateway drain state changed"
                        );
                        return Transition::Started;
                    }
                }
                QUIESCING | QUIESCENT => return Transition::AlreadyApplied,
                _ => return Transition::AlreadyApplied,
            }
        }
    }

    pub(crate) fn track_connection(&self) -> ActivityGuard {
        self.track(Activity::Connection)
    }

    pub(crate) fn admit_request(&self) -> Option<ActivityGuard> {
        let phase = self.inner.phase.load(Ordering::Acquire);
        if phase >= QUIESCING {
            return None;
        }
        let guard = self.track(Activity::Request);
        if self.inner.phase.load(Ordering::Acquire) >= QUIESCING {
            drop(guard);
            return None;
        }
        self.inner.admitted_requests.fetch_add(1, Ordering::AcqRel);
        Some(guard)
    }

    pub(crate) fn track_stream(&self) -> ActivityGuard {
        self.track(Activity::Stream)
    }

    pub(crate) fn track_upstream_body_drain(&self) -> ActivityGuard {
        self.track(Activity::UpstreamBodyDrain)
    }

    pub(crate) fn record_usage_persistence_failure(&self) {
        self.inner
            .usage_persistence_failures
            .fetch_add(1, Ordering::AcqRel);
    }

    #[must_use]
    pub(crate) fn status(&self, usage_report_queue_depth: usize) -> DrainStatus {
        let active_connections = self.inner.active_connections.load(Ordering::Acquire);
        let inflight_requests = self.inner.inflight_requests.load(Ordering::Acquire);
        let inflight_streams = self.inner.inflight_streams.load(Ordering::Acquire);
        let upstream_body_drains = self.inner.upstream_body_drains.load(Ordering::Acquire);
        let usage_persistence_failures = self
            .inner
            .usage_persistence_failures
            .load(Ordering::Acquire);
        let mut phase = self.inner.phase.load(Ordering::Acquire);
        if phase == QUIESCING
            && active_connections == 0
            && inflight_requests == 0
            && inflight_streams == 0
            && upstream_body_drains == 0
            && usage_report_queue_depth == 0
            && usage_persistence_failures == 0
            && self
                .inner
                .phase
                .compare_exchange(QUIESCING, QUIESCENT, Ordering::AcqRel, Ordering::Acquire)
                .is_ok()
        {
            phase = QUIESCENT;
            tracing::info!(
                target: "gateway.runtime.drain",
                state = "quiescent",
                "gateway drain state changed"
            );
        }
        DrainStatus {
            state: phase_name(phase),
            ready: phase == SERVING,
            accepting_new_requests: phase < QUIESCING,
            active_connections,
            inflight_requests,
            inflight_streams,
            upstream_body_drains,
            usage_report_queue_depth,
            usage_persistence_failures,
            admitted_requests: self.inner.admitted_requests.load(Ordering::Acquire),
        }
    }

    fn track(&self, activity: Activity) -> ActivityGuard {
        counter(&self.inner, activity).fetch_add(1, Ordering::AcqRel);
        ActivityGuard {
            controller: self.clone(),
            activity,
        }
    }
}

impl Drop for ActivityGuard {
    fn drop(&mut self) {
        counter(&self.controller.inner, self.activity).fetch_sub(1, Ordering::AcqRel);
    }
}

fn counter(inner: &Inner, activity: Activity) -> &AtomicUsize {
    match activity {
        Activity::Connection => &inner.active_connections,
        Activity::Request => &inner.inflight_requests,
        Activity::Stream => &inner.inflight_streams,
        Activity::UpstreamBodyDrain => &inner.upstream_body_drains,
    }
}

const fn phase_name(phase: u8) -> &'static str {
    match phase {
        SERVING => "serving",
        DETACHING => "detaching",
        QUIESCING => "quiescing",
        QUIESCENT => "quiescent",
        _ => "unknown",
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn detach_keeps_existing_admission_open_but_fails_readiness() {
        let drain = DrainController::new();
        assert_eq!(drain.begin_detach(), Transition::Started);
        assert!(!drain.is_ready());
        let request = drain
            .admit_request()
            .expect("detaching still serves residual traffic");
        assert_eq!(drain.status(0).inflight_requests, 1);
        drop(request);
    }

    #[test]
    fn quiescent_requires_every_activity_and_usage_to_reach_zero() {
        let drain = DrainController::new();
        let connection = drain.track_connection();
        let request = drain.admit_request().expect("serving admission");
        let stream = drain.track_stream();
        let upstream = drain.track_upstream_body_drain();
        assert_eq!(drain.begin_detach(), Transition::Started);
        assert_eq!(drain.begin_quiesce(), Transition::Started);
        assert!(drain.admit_request().is_none());
        assert_eq!(drain.status(1).state, "quiescing");
        drop((connection, request, stream, upstream));
        assert_eq!(drain.status(1).state, "quiescing");
        assert_eq!(drain.status(0).state, "quiescent");
    }

    #[test]
    fn persistence_failure_permanently_blocks_quiescent_proof() {
        let drain = DrainController::new();
        drain.begin_detach();
        drain.begin_quiesce();
        drain.record_usage_persistence_failure();
        let status = drain.status(0);
        assert_eq!(status.state, "quiescing");
        assert_eq!(status.usage_persistence_failures, 1);
    }
}
