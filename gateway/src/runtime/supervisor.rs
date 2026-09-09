//! Panic-isolating supervision for long-lived background actors.

use std::{future::Future, panic::AssertUnwindSafe, sync::Arc, time::Duration};

use futures_util::FutureExt;
use tokio::time;
use tokio_util::sync::CancellationToken;

use crate::metrics::GatewayMetrics;

pub(crate) const DEFAULT_RESTART_DELAY: Duration = Duration::from_secs(1);

/// Runs one actor generation at a time and restarts only after an unexpected
/// return or panic. Process shutdown always wins over restart backoff.
pub(crate) async fn supervise_actor<F, Fut>(
    actor: &'static str,
    shutdown: CancellationToken,
    restart_delay: Duration,
    metrics: Option<Arc<GatewayMetrics>>,
    factory: F,
) where
    F: Fn(CancellationToken) -> Fut,
    Fut: Future<Output = ()>,
{
    loop {
        if shutdown.is_cancelled() {
            return;
        }
        let outcome = AssertUnwindSafe(async { factory(shutdown.clone()).await })
            .catch_unwind()
            .await;
        if shutdown.is_cancelled() {
            return;
        }
        let outcome = if outcome.is_err() {
            "panic"
        } else {
            "unexpected_exit"
        };
        if let Some(metrics) = &metrics {
            metrics.observe_background_actor_event(actor, outcome);
        }
        tracing::error!(
            target: "gateway.runtime.supervisor",
            actor,
            outcome,
            restart_in_ms = restart_delay.as_millis() as u64,
            "background actor stopped unexpectedly"
        );

        tokio::select! {
            _ = shutdown.cancelled() => return,
            _ = time::sleep(restart_delay) => {}
        }
        if let Some(metrics) = &metrics {
            metrics.observe_background_actor_event(actor, "restart");
        }
        tracing::warn!(
            target: "gateway.runtime.supervisor",
            actor,
            "background actor restarting"
        );
    }
}

#[cfg(test)]
mod tests {
    use std::sync::atomic::{AtomicUsize, Ordering};

    use prometheus_client::{encoding::text::encode, registry::Registry};

    use super::*;

    #[tokio::test(start_paused = true)]
    async fn restarts_after_panic_without_ending_supervisor() {
        let attempts = Arc::new(AtomicUsize::new(0));
        let shutdown = CancellationToken::new();
        let mut registry = Registry::default();
        let metrics = Arc::new(GatewayMetrics::register(&mut registry));
        let actor_attempts = attempts.clone();
        let task = tokio::spawn(supervise_actor(
            "quota_sync",
            shutdown.clone(),
            Duration::from_secs(1),
            Some(metrics),
            move |cancel| {
                let attempts = actor_attempts.clone();
                async move {
                    let attempt = attempts.fetch_add(1, Ordering::AcqRel);
                    if attempt == 0 {
                        panic!("injected actor panic");
                    }
                    cancel.cancelled().await;
                }
            },
        ));

        tokio::task::yield_now().await;
        assert_eq!(attempts.load(Ordering::Acquire), 1);
        time::advance(Duration::from_secs(1)).await;
        tokio::task::yield_now().await;
        assert_eq!(attempts.load(Ordering::Acquire), 2);
        assert!(!task.is_finished());

        shutdown.cancel();
        task.await.expect("supervisor exits cleanly");
    }

    #[tokio::test(start_paused = true)]
    async fn records_closed_panic_and_restart_metrics() {
        let shutdown = CancellationToken::new();
        let mut registry = Registry::default();
        let metrics = Arc::new(GatewayMetrics::register(&mut registry));
        let task = tokio::spawn(supervise_actor(
            "legacy_backfill",
            shutdown.clone(),
            Duration::from_secs(1),
            Some(metrics),
            move |cancel| async move {
                if !cancel.is_cancelled() {
                    panic!("injected actor panic");
                }
            },
        ));
        tokio::task::yield_now().await;
        time::advance(Duration::from_secs(1)).await;
        tokio::task::yield_now().await;
        shutdown.cancel();
        task.await.expect("supervisor exits cleanly");

        let mut text = String::new();
        encode(&mut text, &registry).expect("metrics encode");
        assert!(text.contains("tclaw_gateway_background_actor_events_total{actor=\"legacy_backfill\",outcome=\"panic\"}"));
        assert!(text.contains("tclaw_gateway_background_actor_events_total{actor=\"legacy_backfill\",outcome=\"restart\"}"));
    }
}
