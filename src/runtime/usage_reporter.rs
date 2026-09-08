//! Crash-durable usage-report delivery backed by RocksDB.
//!
//! `submit` synchronously crosses the durability barrier. A single scheduler
//! periodically leases ordered records from RocksDB and bounds concurrent batch
//! delivery. Records are acknowledged only after Platform records them.
//! Volatile leases intentionally disappear on restart, giving at-least-once
//! delivery fenced by Platform's `request_id` idempotency key.

use std::{
    error::Error,
    future::Future,
    panic::AssertUnwindSafe,
    sync::{
        Arc, Mutex,
        atomic::{AtomicUsize, Ordering},
    },
    time::Duration,
};

use super::supervisor;
use async_trait::async_trait;
use futures_util::FutureExt;
use serde::{Deserialize, Serialize};
use thiserror::Error;
use tokio::{
    sync::watch,
    task::{JoinHandle, JoinSet},
    time::{Instant, sleep, sleep_until},
};

use crate::{
    adapters::platform_http::PlatformHttpClient,
    metrics::GatewayMetrics,
    usage::{DurableUsageOutbox, OutboxError, PendingUsageReport, UsageReport},
};

const RETRY_DELAYS: [Duration; 2] = [Duration::from_millis(200), Duration::from_millis(400)];
const IDLE_SWEEP_INTERVAL: Duration = Duration::from_secs(1);

#[async_trait]
pub(crate) trait UsageReportUploadPort: Send + Sync + 'static {
    async fn upload(&self, report: &UsageReport) -> Result<(), UploadError>;

    async fn upload_batch(
        &self,
        _reports: &[UsageReport],
    ) -> Result<BatchUploadResult, UploadError> {
        Ok(BatchUploadResult::Unsupported)
    }
}

#[derive(Clone, Copy, Debug, Eq, PartialEq)]
pub(crate) enum BatchItemOutcome {
    Recorded,
    Retryable,
    Permanent,
}

#[derive(Clone, Debug, Eq, PartialEq)]
pub(crate) enum BatchUploadResult {
    Results(Vec<BatchItemOutcome>),
    Unsupported,
}

#[derive(Clone, Copy, Debug)]
pub(crate) struct UsageReporterConfig {
    /// Retained for the Go-compatible metric/config contract. The durable
    /// outbox itself is disk bounded rather than memory-channel bounded.
    pub(crate) capacity: usize,
    /// Maximum number of batch uploads scheduled concurrently by the single
    /// RocksDB drainer.
    pub(crate) workers: usize,
    /// Whether startup capability discovery selected the batch endpoint.
    pub(crate) batch_enabled: bool,
    pub(crate) batch_size: usize,
    pub(crate) batch_wait: Duration,
    pub(crate) batch_max_bytes: usize,
}

impl Default for UsageReporterConfig {
    fn default() -> Self {
        Self {
            capacity: 16_384,
            workers: 16,
            batch_enabled: true,
            batch_size: 64,
            batch_wait: Duration::from_millis(10),
            batch_max_bytes: 512 * 1024,
        }
    }
}

pub(crate) type UploadError = Box<dyn Error + Send + Sync>;

#[derive(Clone)]
pub(crate) struct PlatformUsageUploader {
    client: PlatformHttpClient,
    url: String,
    batch_url: String,
}

impl PlatformUsageUploader {
    pub(crate) fn new(client: PlatformHttpClient, url: impl Into<String>) -> Self {
        Self {
            client,
            url: url.into().trim().to_owned(),
            batch_url: String::new(),
        }
    }

    pub(crate) fn with_batch_url(mut self, batch_url: impl Into<String>) -> Self {
        self.batch_url = batch_url.into().trim().to_owned();
        self
    }
}

#[derive(Serialize)]
struct BatchReportRequest<'a> {
    reports: &'a [UsageReport],
}

#[derive(Deserialize)]
struct BatchReportResponse {
    results: Vec<BatchReportItem>,
}

#[derive(Deserialize)]
struct BatchReportItem {
    index: usize,
    request_id: String,
    recorded: bool,
    retryable: bool,
}

#[async_trait]
impl UsageReportUploadPort for PlatformUsageUploader {
    async fn upload(&self, report: &UsageReport) -> Result<(), UploadError> {
        let response = self
            .client
            .post_json(&self.url, report, Some(&report.request_id))
            .await
            .map_err(|error| -> UploadError { Box::new(error) })?;
        if response.status.is_success() {
            // Supply settlement cannot treat an HTTP-200 business error as an
            // acknowledgement: keep the durable report until persistence is explicit.
            if !report.supply_reservation_id.is_empty() {
                let body: serde_json::Value =
                    serde_json::from_slice(&response.body).map_err(|_| -> UploadError {
                        "invalid supply usage acknowledgement".into()
                    })?;
                if body.get("recorded").and_then(serde_json::Value::as_bool) != Some(true)
                    || body.get("request_id").and_then(serde_json::Value::as_str)
                        != Some(report.request_id.as_str())
                {
                    return Err("supply usage report was not recorded".into());
                }
            }
            Ok(())
        } else {
            Err("Platform usage report returned non-success status".into())
        }
    }

    async fn upload_batch(
        &self,
        reports: &[UsageReport],
    ) -> Result<BatchUploadResult, UploadError> {
        if self.batch_url.is_empty() {
            return Ok(BatchUploadResult::Unsupported);
        }
        let response = self
            .client
            .post_json(&self.batch_url, &BatchReportRequest { reports }, None)
            .await
            .map_err(|error| -> UploadError { Box::new(error) })?;
        if matches!(response.status.as_u16(), 404 | 405) {
            return Ok(BatchUploadResult::Unsupported);
        }
        if !response.status.is_success() {
            return Err("Platform usage batch report returned non-success status".into());
        }
        let decoded: BatchReportResponse = serde_json::from_slice(&response.body)
            .map_err(|_| -> UploadError { "invalid Platform usage batch response".into() })?;
        if decoded.results.len() != reports.len() {
            return Err("Platform usage batch result count mismatch".into());
        }
        let mut ordered = vec![None; reports.len()];
        for item in decoded.results {
            if item.index >= reports.len()
                || ordered[item.index].is_some()
                || item.request_id != reports[item.index].request_id
                || (item.recorded && item.retryable)
            {
                return Err("invalid Platform usage batch item".into());
            }
            ordered[item.index] = Some(if item.recorded {
                BatchItemOutcome::Recorded
            } else if item.retryable {
                BatchItemOutcome::Retryable
            } else {
                BatchItemOutcome::Permanent
            });
        }
        ordered
            .into_iter()
            .collect::<Option<Vec<_>>>()
            .map(BatchUploadResult::Results)
            .ok_or_else(|| "missing Platform usage batch item".into())
    }
}

#[derive(Clone, Copy, Debug, Eq, PartialEq)]
pub(crate) enum SubmitOutcome {
    Durable,
}

#[derive(Debug, Error)]
#[error("usage report could not be committed to the durable outbox: {source}")]
pub(crate) struct UsageReporterError {
    pub(crate) report: UsageReport,
    #[source]
    pub(crate) source: OutboxError,
}

#[derive(Clone, Copy, Debug, Default, Eq, PartialEq)]
pub(crate) struct ShutdownResult {
    pub(crate) uploaded: usize,
    pub(crate) spilled: usize,
    pub(crate) deadline_reached: bool,
}

#[derive(Debug, Error)]
pub(crate) enum ShutdownError {
    #[error("usage reporter worker task failed: {0}")]
    Join(#[from] tokio::task::JoinError),
}

#[derive(Clone)]
pub(crate) struct UsageReporter {
    shared: Arc<Shared>,
}

struct Shared {
    outbox: DurableUsageOutbox,
    shutdown: watch::Sender<Option<Instant>>,
    tasks: Mutex<Vec<JoinHandle<()>>>,
    uploaded: Arc<AtomicUsize>,
    metrics: Option<Arc<GatewayMetrics>>,
}

impl UsageReporter {
    #[must_use]
    #[cfg(test)]
    pub(crate) fn start<U>(uploader: U, outbox: DurableUsageOutbox, capacity: usize) -> Self
    where
        U: UsageReportUploadPort + Clone,
    {
        Self::start_inner(
            uploader,
            outbox,
            UsageReporterConfig {
                capacity,
                workers: 1,
                batch_size: 1,
                ..UsageReporterConfig::default()
            },
            None,
        )
    }

    #[cfg(test)]
    pub(crate) fn start_observed<U>(
        uploader: U,
        outbox: DurableUsageOutbox,
        capacity: usize,
        metrics: Arc<GatewayMetrics>,
    ) -> Self
    where
        U: UsageReportUploadPort + Clone,
    {
        Self::start_inner(
            uploader,
            outbox,
            UsageReporterConfig {
                capacity,
                workers: 1,
                batch_size: 1,
                ..UsageReporterConfig::default()
            },
            Some(metrics),
        )
    }

    #[cfg(test)]
    pub(crate) fn start_batched<U>(
        uploader: U,
        outbox: DurableUsageOutbox,
        config: UsageReporterConfig,
    ) -> Self
    where
        U: UsageReportUploadPort + Clone,
    {
        Self::start_inner(uploader, outbox, config, None)
    }

    pub(crate) fn start_batched_observed<U>(
        uploader: U,
        outbox: DurableUsageOutbox,
        config: UsageReporterConfig,
        metrics: Arc<GatewayMetrics>,
    ) -> Self
    where
        U: UsageReportUploadPort + Clone,
    {
        Self::start_inner(uploader, outbox, config, Some(metrics))
    }

    fn start_inner<U>(
        uploader: U,
        outbox: DurableUsageOutbox,
        config: UsageReporterConfig,
        metrics: Option<Arc<GatewayMetrics>>,
    ) -> Self
    where
        U: UsageReportUploadPort + Clone,
    {
        let (shutdown, shutdown_rx) = watch::channel(None);
        let uploaded = Arc::new(AtomicUsize::new(0));
        let tasks = vec![tokio::spawn(run_supervised_worker(
            uploader,
            outbox.clone(),
            shutdown_rx,
            uploaded.clone(),
            metrics.clone(),
            config,
        ))];
        if let Some(metrics) = &metrics {
            metrics.set_usage_report_queue_capacity(config.capacity.max(1));
            metrics.set_usage_report_queue_depth(outbox.depth());
        }
        Self {
            shared: Arc::new(Shared {
                outbox,
                shutdown,
                tasks: Mutex::new(tasks),
                uploaded,
                metrics,
            }),
        }
    }

    #[allow(
        clippy::result_large_err,
        reason = "durability failure returns the exact report to the finalizer"
    )]
    pub(crate) fn submit(&self, report: UsageReport) -> Result<SubmitOutcome, UsageReporterError> {
        if let Err(source) = self.shared.outbox.append(&report) {
            if let Some(metrics) = &self.shared.metrics {
                metrics.observe_usage_report("persistence_error");
            }
            tracing::error!(
                request_id = %report.request_id,
                error = %source,
                "usage report durable commit failed"
            );
            return Err(UsageReporterError { report, source });
        }
        if let Some(metrics) = &self.shared.metrics {
            metrics.set_usage_report_queue_depth(self.shared.outbox.depth());
        }
        Ok(SubmitOutcome::Durable)
    }

    #[must_use]
    pub(crate) fn pending(&self) -> usize {
        self.shared.outbox.depth()
    }

    pub(crate) async fn shutdown(
        &self,
        timeout: Duration,
    ) -> Result<ShutdownResult, ShutdownError> {
        let deadline = Instant::now() + timeout;
        let _ = self.shared.shutdown.send(Some(deadline));
        let tasks = {
            let mut tasks = self
                .shared
                .tasks
                .lock()
                .expect("usage reporter task mutex poisoned");
            std::mem::take(&mut *tasks)
        };
        for task in tasks {
            task.await?;
        }
        let _ = self.shared.outbox.release_all();
        let pending = self.shared.outbox.depth();
        if let Some(metrics) = &self.shared.metrics {
            metrics.set_usage_report_queue_depth(pending);
        }
        Ok(ShutdownResult {
            uploaded: self.shared.uploaded.load(Ordering::Acquire),
            spilled: 0,
            deadline_reached: pending > 0,
        })
    }
}

async fn run_supervised_worker<U>(
    uploader: U,
    outbox: DurableUsageOutbox,
    mut shutdown: watch::Receiver<Option<Instant>>,
    uploaded: Arc<AtomicUsize>,
    metrics: Option<Arc<GatewayMetrics>>,
    config: UsageReporterConfig,
) where
    U: UsageReportUploadPort + Clone,
{
    loop {
        let outcome = AssertUnwindSafe(run_worker(
            uploader.clone(),
            outbox.clone(),
            shutdown.clone(),
            uploaded.clone(),
            metrics.clone(),
            config,
        ))
        .catch_unwind()
        .await;
        if shutdown.borrow().is_some() {
            return;
        }
        let outcome = if outcome.is_err() {
            "panic"
        } else {
            "unexpected_exit"
        };
        if let Err(error) = outbox.release_all() {
            tracing::error!(
                target: "gateway.runtime.supervisor",
                actor = "usage_reporter",
                error = %error,
                "usage reporter leases could not be released after actor exit"
            );
        }
        if let Some(metrics) = &metrics {
            metrics.observe_background_actor_event("usage_reporter", outcome);
        }
        tracing::error!(
            target: "gateway.runtime.supervisor",
            actor = "usage_reporter",
            outcome,
            restart_in_ms = supervisor::DEFAULT_RESTART_DELAY.as_millis() as u64,
            "background actor stopped unexpectedly"
        );
        tokio::select! {
            result = shutdown.changed() => {
                if result.is_err() || shutdown.borrow().is_some() {
                    return;
                }
            }
            _ = sleep(supervisor::DEFAULT_RESTART_DELAY) => {}
        }
        if let Some(metrics) = &metrics {
            metrics.observe_background_actor_event("usage_reporter", "restart");
        }
        tracing::warn!(
            target: "gateway.runtime.supervisor",
            actor = "usage_reporter",
            "background actor restarting"
        );
    }
}

async fn run_worker<U>(
    uploader: U,
    outbox: DurableUsageOutbox,
    mut shutdown: watch::Receiver<Option<Instant>>,
    uploaded: Arc<AtomicUsize>,
    metrics: Option<Arc<GatewayMetrics>>,
    config: UsageReporterConfig,
) where
    U: UsageReportUploadPort + Clone,
{
    let mut deliveries = JoinSet::new();
    let mut draining = false;
    loop {
        if deadline_reached(&shutdown) {
            deliveries.abort_all();
            return;
        }

        if deliveries.is_empty() && !draining {
            if shutdown.borrow().is_some() && outbox.depth() == 0 {
                return;
            }
            wait_for_sweep(&mut shutdown, IDLE_SWEEP_INTERVAL).await;
            if config.batch_enabled && config.batch_size > 1 && shutdown.borrow().is_none() {
                wait_for_sweep(&mut shutdown, config.batch_wait).await;
            }
            if deadline_reached(&shutdown) {
                return;
            }
            draining = true;
        }

        while deliveries.len() < config.workers.max(1) {
            let batch = match outbox.lease_batch(config.batch_size, config.batch_max_bytes) {
                Ok(batch) => batch,
                Err(error) => {
                    tracing::error!(error = %error, "usage outbox lease failed");
                    break;
                }
            };
            if batch.is_empty() {
                break;
            }
            let delivery_uploader = uploader.clone();
            let delivery_outbox = outbox.clone();
            let delivery_shutdown = shutdown.clone();
            let delivery_uploaded = uploaded.clone();
            let delivery_metrics = metrics.clone();
            let batch_enabled = config.batch_enabled;
            deliveries.spawn(async move {
                deliver_batch(
                    batch,
                    batch_enabled,
                    &delivery_uploader,
                    &delivery_outbox,
                    &delivery_shutdown,
                    &delivery_uploaded,
                    &delivery_metrics,
                )
                .await;
            });
        }

        if deliveries.is_empty() {
            draining = false;
            continue;
        }
        match deliveries.join_next().await {
            Some(Ok(())) => {}
            Some(Err(error)) => panic!("usage delivery task failed: {error}"),
            None => continue,
        }
        if let Some(metrics) = &metrics {
            metrics.set_usage_report_queue_depth(outbox.depth());
        }
    }
}

async fn deliver_batch<U>(
    mut pending: Vec<PendingUsageReport>,
    batch_enabled: bool,
    uploader: &U,
    outbox: &DurableUsageOutbox,
    shutdown: &watch::Receiver<Option<Instant>>,
    uploaded: &AtomicUsize,
    metrics: &Option<Arc<GatewayMetrics>>,
) where
    U: UsageReportUploadPort,
{
    if !batch_enabled {
        for item in pending {
            deliver_single(item, uploader, outbox, shutdown, uploaded, metrics).await;
        }
        return;
    }
    for attempt in 0..=RETRY_DELAYS.len() {
        if deadline_reached(shutdown) {
            release_pending(outbox, &pending);
            return;
        }
        let reports = pending
            .iter()
            .map(|item| item.report.clone())
            .collect::<Vec<_>>();
        match upload_batch_until(uploader, &reports, shutdown).await {
            Some(Ok(BatchUploadResult::Unsupported)) => {
                if let Some(metrics) = metrics {
                    metrics.observe_usage_report_batch("unsupported", pending.len());
                }
                for item in pending {
                    deliver_single(item, uploader, outbox, shutdown, uploaded, metrics).await;
                }
                return;
            }
            Some(Ok(BatchUploadResult::Results(results))) if results.len() == pending.len() => {
                if let Some(metrics) = metrics {
                    metrics.observe_usage_report_batch("success", pending.len());
                }
                let mut recorded = Vec::new();
                let mut permanent = Vec::new();
                let mut retryable = Vec::new();
                for (item, outcome) in pending.into_iter().zip(results) {
                    match outcome {
                        BatchItemOutcome::Recorded => recorded.push(item),
                        BatchItemOutcome::Retryable => retryable.push(item),
                        BatchItemOutcome::Permanent => permanent.push(item),
                    }
                }
                acknowledge_recorded(outbox, &recorded, uploaded, metrics);
                if let Err(error) = outbox.dead_letter(&permanent, "platform_permanent_rejection") {
                    tracing::error!(error = %error, "usage outbox dead-letter commit failed");
                    release_pending(outbox, &permanent);
                } else {
                    observe(metrics, "failed", permanent.len());
                }
                pending = retryable;
                if pending.is_empty() {
                    return;
                }
            }
            Some(Ok(BatchUploadResult::Results(_))) | Some(Err(_)) => {
                if let Some(metrics) = metrics {
                    metrics.observe_usage_report_batch("error", pending.len());
                }
            }
            None => {
                release_pending(outbox, &pending);
                return;
            }
        }
        if let Some(delay) = RETRY_DELAYS.get(attempt) {
            wait_for_delay(shutdown, *delay).await;
        }
    }
    wait_for_delay(shutdown, IDLE_SWEEP_INTERVAL).await;
    release_pending(outbox, &pending);
}

async fn deliver_single<U>(
    item: PendingUsageReport,
    uploader: &U,
    outbox: &DurableUsageOutbox,
    shutdown: &watch::Receiver<Option<Instant>>,
    uploaded: &AtomicUsize,
    metrics: &Option<Arc<GatewayMetrics>>,
) where
    U: UsageReportUploadPort,
{
    for attempt in 0..=RETRY_DELAYS.len() {
        match upload_until(uploader, &item.report, shutdown).await {
            Some(Ok(())) => {
                acknowledge_recorded(outbox, std::slice::from_ref(&item), uploaded, metrics);
                return;
            }
            Some(Err(_)) => {}
            None => {
                release_pending(outbox, std::slice::from_ref(&item));
                return;
            }
        }
        if let Some(delay) = RETRY_DELAYS.get(attempt) {
            wait_for_delay(shutdown, *delay).await;
        }
    }
    wait_for_delay(shutdown, IDLE_SWEEP_INTERVAL).await;
    release_pending(outbox, std::slice::from_ref(&item));
}

fn acknowledge_recorded(
    outbox: &DurableUsageOutbox,
    recorded: &[PendingUsageReport],
    uploaded: &AtomicUsize,
    metrics: &Option<Arc<GatewayMetrics>>,
) {
    let sequences = recorded
        .iter()
        .map(|item| item.sequence)
        .collect::<Vec<_>>();
    match outbox.acknowledge(&sequences) {
        Ok(()) => {
            uploaded.fetch_add(recorded.len(), Ordering::AcqRel);
            observe(metrics, "success", recorded.len());
        }
        Err(error) => {
            tracing::error!(error = %error, "usage outbox acknowledgement failed");
            release_pending(outbox, recorded);
        }
    }
}

fn release_pending(outbox: &DurableUsageOutbox, pending: &[PendingUsageReport]) {
    let sequences = pending.iter().map(|item| item.sequence).collect::<Vec<_>>();
    if let Err(error) = outbox.release(&sequences) {
        tracing::error!(error = %error, "usage outbox lease release failed");
    }
}

fn observe(metrics: &Option<Arc<GatewayMetrics>>, result: &str, count: usize) {
    if let Some(metrics) = metrics {
        for _ in 0..count {
            metrics.observe_usage_report(result);
        }
    }
}

async fn upload_batch_until<U>(
    uploader: &U,
    reports: &[UsageReport],
    shutdown: &watch::Receiver<Option<Instant>>,
) -> Option<Result<BatchUploadResult, UploadError>>
where
    U: UsageReportUploadPort,
{
    until_deadline(uploader.upload_batch(reports), shutdown).await
}

async fn upload_until<U>(
    uploader: &U,
    report: &UsageReport,
    shutdown: &watch::Receiver<Option<Instant>>,
) -> Option<Result<(), UploadError>>
where
    U: UsageReportUploadPort,
{
    until_deadline(uploader.upload(report), shutdown).await
}

async fn until_deadline<F, T>(future: F, shutdown: &watch::Receiver<Option<Instant>>) -> Option<T>
where
    F: Future<Output = T>,
{
    let shutdown_deadline = *shutdown.borrow();
    if let Some(deadline) = shutdown_deadline {
        tokio::select! {
            output = future => Some(output),
            _ = sleep_until(deadline) => None,
        }
    } else {
        Some(future.await)
    }
}

fn deadline_reached(shutdown: &watch::Receiver<Option<Instant>>) -> bool {
    shutdown
        .borrow()
        .is_some_and(|deadline| Instant::now() >= deadline)
}

async fn wait_for_sweep(shutdown: &mut watch::Receiver<Option<Instant>>, delay: Duration) {
    let wait = sleep(delay);
    tokio::pin!(wait);
    tokio::select! {
        _ = &mut wait => {}
        _ = shutdown.changed() => {}
    }
}

async fn wait_for_delay(shutdown: &watch::Receiver<Option<Instant>>, delay: Duration) {
    let wait = sleep(delay);
    tokio::pin!(wait);
    let shutdown_deadline = *shutdown.borrow();
    if let Some(deadline) = shutdown_deadline {
        tokio::select! {
            _ = &mut wait => {}
            _ = sleep_until(deadline) => {}
        }
    } else {
        wait.await;
    }
}

#[cfg(test)]
mod tests {
    use std::{
        collections::VecDeque,
        convert::Infallible,
        io,
        net::SocketAddr,
        sync::{
            Mutex,
            atomic::{AtomicUsize, Ordering as AtomicOrdering},
        },
    };

    use bytes::Bytes;
    use http_body_util::{BodyExt, Full};
    use hyper::{Request, Response, body::Incoming, service::service_fn};
    use hyper_util::rt::TokioIo;
    use prometheus_client::{encoding::text::encode, registry::Registry};
    use tempfile::tempdir;
    use tokio::{
        net::TcpListener,
        sync::{Notify, oneshot},
    };

    use super::*;

    #[derive(Default)]
    struct ScriptedUploader {
        outcomes: Mutex<VecDeque<bool>>,
        attempts: Mutex<Vec<String>>,
        first_started: Mutex<Option<oneshot::Sender<()>>>,
        release_first: Option<Arc<Notify>>,
    }

    impl ScriptedUploader {
        fn scripted(outcomes: impl IntoIterator<Item = bool>) -> Self {
            Self {
                outcomes: Mutex::new(outcomes.into_iter().collect()),
                ..Self::default()
            }
        }

        fn blocking(first_started: oneshot::Sender<()>, release_first: Arc<Notify>) -> Self {
            Self {
                first_started: Mutex::new(Some(first_started)),
                release_first: Some(release_first),
                ..Self::default()
            }
        }
    }

    #[async_trait]
    impl UsageReportUploadPort for Arc<ScriptedUploader> {
        async fn upload(&self, report: &UsageReport) -> Result<(), UploadError> {
            self.attempts
                .lock()
                .expect("attempts mutex")
                .push(report.request_id.clone());
            let started = self.first_started.lock().expect("started mutex").take();
            if let Some(started) = started {
                let _ = started.send(());
                self.release_first
                    .as_ref()
                    .expect("release gate")
                    .notified()
                    .await;
            }
            if self
                .outcomes
                .lock()
                .expect("outcomes mutex")
                .pop_front()
                .unwrap_or(true)
            {
                Ok(())
            } else {
                Err(Box::new(io::Error::other("scripted failure")))
            }
        }
    }

    #[derive(Default)]
    struct PartialBatchUploader {
        attempts: AtomicUsize,
    }

    #[derive(Default)]
    struct RecordingBatchUploader {
        batches: Mutex<Vec<Vec<String>>>,
        delivered: Notify,
    }

    #[derive(Default)]
    struct PanicOnceUploader {
        attempts: AtomicUsize,
        delivered: Notify,
    }

    #[async_trait]
    impl UsageReportUploadPort for Arc<PanicOnceUploader> {
        async fn upload(&self, _report: &UsageReport) -> Result<(), UploadError> {
            if self.attempts.fetch_add(1, AtomicOrdering::SeqCst) == 0 {
                panic!("injected usage reporter panic");
            }
            self.delivered.notify_waiters();
            Ok(())
        }
    }

    #[async_trait]
    impl UsageReportUploadPort for Arc<PartialBatchUploader> {
        async fn upload(&self, _report: &UsageReport) -> Result<(), UploadError> {
            Ok(())
        }

        async fn upload_batch(
            &self,
            reports: &[UsageReport],
        ) -> Result<BatchUploadResult, UploadError> {
            let attempt = self.attempts.fetch_add(1, AtomicOrdering::SeqCst);
            Ok(BatchUploadResult::Results(if attempt == 0 {
                vec![
                    BatchItemOutcome::Recorded,
                    BatchItemOutcome::Retryable,
                    BatchItemOutcome::Permanent,
                ]
            } else {
                vec![BatchItemOutcome::Recorded; reports.len()]
            }))
        }
    }

    #[async_trait]
    impl UsageReportUploadPort for Arc<RecordingBatchUploader> {
        async fn upload(&self, _report: &UsageReport) -> Result<(), UploadError> {
            unreachable!("batch-capable test uploader must use upload_batch")
        }

        async fn upload_batch(
            &self,
            reports: &[UsageReport],
        ) -> Result<BatchUploadResult, UploadError> {
            self.batches.lock().expect("batches mutex").push(
                reports
                    .iter()
                    .map(|report| report.request_id.clone())
                    .collect(),
            );
            self.delivered.notify_waiters();
            Ok(BatchUploadResult::Results(vec![
                BatchItemOutcome::Recorded;
                reports.len()
            ]))
        }
    }

    fn report(request_id: &str) -> UsageReport {
        UsageReport {
            apikey_id: 1,
            request_id: request_id.into(),
            model: "model".into(),
            status: "success".into(),
            ..UsageReport::default()
        }
    }

    async fn batch_response_server(
        body: &'static [u8],
    ) -> (SocketAddr, tokio::task::JoinHandle<()>) {
        let listener = TcpListener::bind("127.0.0.1:0")
            .await
            .expect("bind batch response server");
        let address = listener.local_addr().expect("batch response address");
        let server = tokio::spawn(async move {
            let (stream, _) = listener.accept().await.expect("accept batch request");
            let service = service_fn(move |_request: Request<Incoming>| async move {
                Ok::<_, Infallible>(Response::new(Full::new(Bytes::from_static(body))))
            });
            hyper::server::conn::http1::Builder::new()
                .serve_connection(TokioIo::new(stream), service)
                .await
                .expect("serve batch response");
        });
        (address, server)
    }

    async fn capturing_batch_response_server(
        body: &'static [u8],
    ) -> (
        SocketAddr,
        oneshot::Receiver<Bytes>,
        tokio::task::JoinHandle<()>,
    ) {
        let listener = TcpListener::bind("127.0.0.1:0")
            .await
            .expect("bind batch response server");
        let address = listener.local_addr().expect("batch response address");
        let (body_tx, body_rx) = oneshot::channel();
        let body_tx = Arc::new(Mutex::new(Some(body_tx)));
        let server = tokio::spawn(async move {
            let (stream, _) = listener.accept().await.expect("accept batch request");
            let service = service_fn(move |request: Request<Incoming>| {
                let body_tx = body_tx.clone();
                async move {
                    let request_body = request
                        .into_body()
                        .collect()
                        .await
                        .expect("collect batch request")
                        .to_bytes();
                    if let Some(sender) = body_tx.lock().expect("body sender mutex").take() {
                        let _ = sender.send(request_body);
                    }
                    Ok::<_, Infallible>(Response::new(Full::new(Bytes::from_static(body))))
                }
            });
            hyper::server::conn::http1::Builder::new()
                .serve_connection(TokioIo::new(stream), service)
                .await
                .expect("serve batch response");
        });
        (address, body_rx, server)
    }

    #[tokio::test]
    async fn supply_single_report_requires_explicit_matching_recorded_ack() {
        for (body, accepted) in [
            (
                br#"{"error":{"message":"model not found"}}"#.as_slice(),
                false,
            ),
            (
                br#"{"recorded":true,"request_id":"another-request"}"#.as_slice(),
                false,
            ),
            (
                br#"{"recorded":true,"request_id":"supply-request"}"#.as_slice(),
                true,
            ),
        ] {
            let (address, server) = batch_response_server(body).await;
            let client = PlatformHttpClient::new(None, Duration::from_secs(1), 4096).unwrap();
            let uploader =
                PlatformUsageUploader::new(client, format!("http://{address}/usage/report"));
            let mut payload = report("supply-request");
            payload.supply_reservation_id = "reservation-1".into();
            assert_eq!(uploader.upload(&payload).await.is_ok(), accepted);
            server.abort();
        }
    }

    #[tokio::test]
    async fn platform_batch_response_maps_recorded_retryable_and_permanent_by_index() {
        let response = br#"{"results":[
            {"index":2,"request_id":"permanent","recorded":false,"retryable":false},
            {"index":0,"request_id":"recorded","recorded":true,"retryable":false},
            {"index":1,"request_id":"retryable","recorded":false,"retryable":true}
        ]}"#;
        let (address, server) = batch_response_server(response).await;
        let client =
            PlatformHttpClient::new(None, Duration::from_secs(1), 4096).expect("Platform client");
        let uploader = PlatformUsageUploader::new(client, "")
            .with_batch_url(format!("http://{address}/usage/batchreport"));

        let result = uploader
            .upload_batch(&[report("recorded"), report("retryable"), report("permanent")])
            .await
            .expect("valid batch response");

        assert_eq!(
            result,
            BatchUploadResult::Results(vec![
                BatchItemOutcome::Recorded,
                BatchItemOutcome::Retryable,
                BatchItemOutcome::Permanent,
            ])
        );
        server.abort();
    }

    #[tokio::test]
    async fn platform_batch_request_preserves_provider_429_metadata_usage_and_quota_detail() {
        let response = br#"{"results":[
            {"index":0,"request_id":"provider-429","recorded":true,"retryable":false},
            {"index":1,"request_id":"local-429","recorded":true,"retryable":false}
        ]}"#;
        let (address, captured, server) = capturing_batch_response_server(response).await;
        let client =
            PlatformHttpClient::new(None, Duration::from_secs(1), 16_384).expect("Platform client");
        let uploader = PlatformUsageUploader::new(client, "")
            .with_batch_url(format!("http://{address}/usage/batchreport"));

        let mut provider = report("provider-429");
        provider.model = "kimi-k3".into();
        provider.response_model = "kimi-k3-202608".into();
        provider.is_stream = false;
        provider.request_path = "/v1/chat/completions".into();
        provider.status = "http_429".into();
        provider.token_detail.family = crate::usage::Family::OpenAi;
        provider.token_detail.usage.insert(
            "provider_sequence".into(),
            serde_json::json!(9_007_199_254_740_993_u64),
        );
        let mut tool_facts = crate::usage::ToolFacts::web_search(1);
        let tool_usage = serde_json::json!({"costCredits": 1})
            .as_object()
            .expect("tool usage object")
            .clone();
        tool_facts.record_web_search_execution(
            Some("aliyun_websearch"),
            true,
            Some(&tool_usage),
            crate::usage::ToolExecution::succeeded(1, "2026-08-30T02:00:00.000Z".into(), 120, 5),
        );
        provider.tool_facts = Some(tool_facts);
        let mut local = report("local-429");
        local.model = "kimi-k3".into();
        local.is_stream = true;
        local.request_path = "/v1/chat/completions".into();
        local.status = "http_429".into();
        local.quota_detail = Some(crate::usage::QuotaDetail {
            version: 1,
            code: "workspace_tpm_exceeded".into(),
            reason: "insufficient_capacity".into(),
            scope: "workspace".into(),
            dimension: "tpm".into(),
            requested: 131_594,
            retry_after_seconds: 40,
            generation: 40,
            total_limit: 200_000,
            current_usage: Some(89_136),
            observed_usage: Some(157_800),
            ..crate::usage::QuotaDetail::default()
        });

        uploader
            .upload_batch(&[provider, local])
            .await
            .expect("valid batch response");
        let body = captured.await.expect("captured batch body");
        let body = String::from_utf8(body.to_vec()).expect("UTF-8 batch body");
        for fragment in [
            r#""model":"kimi-k3""#,
            r#""response_model":"kimi-k3-202608""#,
            r#""is_stream":false"#,
            r#""request_path":"/v1/chat/completions""#,
            r#""status":"http_429""#,
            r#""provider_sequence":9007199254740993"#,
            r#""tool_type":"web_search""#,
            r#""provider":"aliyun_websearch""#,
            r#""costCredits":1"#,
            r#""code":"workspace_tpm_exceeded""#,
            r#""current_usage":89136"#,
            r#""observed_usage":157800"#,
        ] {
            assert!(
                body.contains(fragment),
                "batch body lost {fragment}: {body}"
            );
        }
        server.abort();
    }

    #[tokio::test]
    async fn submit_is_durable_before_delivery_finishes() {
        let directory = tempdir().expect("tempdir");
        let outbox = DurableUsageOutbox::open(directory.path()).expect("outbox");
        let (started, started_waiter) = oneshot::channel();
        let release = Arc::new(Notify::new());
        let reporter = UsageReporter::start(
            Arc::new(ScriptedUploader::blocking(started, release.clone())),
            outbox.clone(),
            2,
        );

        assert_eq!(
            reporter.submit(report("durable")).expect("submit"),
            SubmitOutcome::Durable
        );
        started_waiter.await.expect("upload started");
        assert_eq!(outbox.depth(), 1);
        release.notify_one();
        let result = reporter
            .shutdown(Duration::from_secs(1))
            .await
            .expect("shutdown");
        assert_eq!(result.uploaded, 1);
        assert_eq!(outbox.depth(), 0);
    }

    #[tokio::test]
    async fn submissions_within_idle_sweep_are_coalesced_into_one_batch() {
        let directory = tempdir().expect("tempdir");
        let outbox = DurableUsageOutbox::open(directory.path()).expect("outbox");
        let uploader = Arc::new(RecordingBatchUploader::default());
        let delivered = uploader.delivered.notified();
        let reporter = UsageReporter::start_batched(
            uploader.clone(),
            outbox.clone(),
            UsageReporterConfig::default(),
        );

        reporter.submit(report("first")).expect("submit first");
        tokio::time::sleep(Duration::from_millis(75)).await;
        reporter.submit(report("second")).expect("submit second");
        tokio::time::sleep(Duration::from_millis(75)).await;
        reporter.submit(report("third")).expect("submit third");
        tokio::time::sleep(Duration::from_millis(100)).await;

        assert!(
            uploader.batches.lock().expect("batches mutex").is_empty(),
            "submitting a report must not trigger an immediate upload"
        );
        tokio::time::timeout(Duration::from_secs(2), delivered)
            .await
            .expect("idle sweep delivered batch");
        reporter
            .shutdown(Duration::from_secs(1))
            .await
            .expect("shutdown");

        assert_eq!(
            *uploader.batches.lock().expect("batches mutex"),
            vec![vec![
                String::from("first"),
                String::from("second"),
                String::from("third"),
            ]]
        );
        assert_eq!(outbox.depth(), 0);
    }

    #[tokio::test]
    async fn one_sweep_drains_multiple_batches_without_waiting_for_another_tick() {
        let directory = tempdir().expect("tempdir");
        let outbox = DurableUsageOutbox::open(directory.path()).expect("outbox");
        let uploader = Arc::new(RecordingBatchUploader::default());
        let reporter = UsageReporter::start_batched(
            uploader.clone(),
            outbox.clone(),
            UsageReporterConfig {
                workers: 1,
                batch_size: 2,
                ..UsageReporterConfig::default()
            },
        );
        for request_id in ["first", "second", "third", "fourth", "fifth"] {
            reporter.submit(report(request_id)).expect("submit");
        }

        tokio::time::timeout(Duration::from_millis(1500), async {
            while outbox.depth() > 0 {
                tokio::time::sleep(Duration::from_millis(10)).await;
            }
        })
        .await
        .expect("one sweep drained all pending reports");
        reporter
            .shutdown(Duration::from_secs(1))
            .await
            .expect("shutdown");

        assert_eq!(
            *uploader.batches.lock().expect("batches mutex"),
            vec![
                vec![String::from("first"), String::from("second")],
                vec![String::from("third"), String::from("fourth")],
                vec![String::from("fifth")],
            ]
        );
    }

    #[tokio::test]
    async fn exhausted_transient_failures_remain_for_restart() {
        let directory = tempdir().expect("tempdir");
        let outbox = DurableUsageOutbox::open(directory.path()).expect("outbox");
        let uploader = Arc::new(ScriptedUploader::scripted([false, false, false]));
        let reporter = UsageReporter::start(uploader, outbox.clone(), 2);
        reporter
            .submit(report("retry-after-restart"))
            .expect("submit");
        let result = reporter
            .shutdown(Duration::from_millis(800))
            .await
            .expect("shutdown");
        assert!(result.deadline_reached);
        assert_eq!(outbox.depth(), 1);
        drop(reporter);
        drop(outbox);

        let reopened = DurableUsageOutbox::open(directory.path()).expect("reopen");
        assert_eq!(
            reopened.lease_batch(10, 1024).expect("lease")[0]
                .report
                .request_id,
            "retry-after-restart"
        );
    }

    #[tokio::test]
    async fn worker_panic_releases_lease_and_restarts_delivery() {
        let directory = tempdir().expect("tempdir");
        let outbox = DurableUsageOutbox::open(directory.path()).expect("outbox");
        let uploader = Arc::new(PanicOnceUploader::default());
        let delivered = uploader.delivered.notified();
        let mut registry = Registry::default();
        let metrics = Arc::new(GatewayMetrics::register(&mut registry));
        let reporter = UsageReporter::start_batched_observed(
            uploader.clone(),
            outbox.clone(),
            UsageReporterConfig {
                workers: 1,
                batch_size: 1,
                ..UsageReporterConfig::default()
            },
            metrics,
        );
        reporter.submit(report("panic-retry")).expect("submit");
        tokio::time::timeout(Duration::from_secs(4), delivered)
            .await
            .expect("worker restarted and delivered");
        reporter
            .shutdown(Duration::from_secs(1))
            .await
            .expect("shutdown");

        assert_eq!(uploader.attempts.load(AtomicOrdering::SeqCst), 2);
        assert_eq!(outbox.depth(), 0);
        let mut text = String::new();
        encode(&mut text, &registry).expect("metrics");
        assert!(text.contains("tclaw_gateway_background_actor_events_total{actor=\"usage_reporter\",outcome=\"panic\"} 1"));
        assert!(text.contains("tclaw_gateway_background_actor_events_total{actor=\"usage_reporter\",outcome=\"restart\"} 1"));
    }

    #[tokio::test]
    async fn partial_batch_acknowledges_retries_and_dead_letters() {
        let directory = tempdir().expect("tempdir");
        let outbox = DurableUsageOutbox::open(directory.path()).expect("outbox");
        let uploader = Arc::new(PartialBatchUploader::default());
        let reporter = UsageReporter::start_batched(
            uploader.clone(),
            outbox.clone(),
            UsageReporterConfig {
                workers: 1,
                batch_size: 3,
                batch_wait: Duration::from_millis(20),
                ..UsageReporterConfig::default()
            },
        );
        reporter.submit(report("recorded")).expect("submit");
        reporter.submit(report("retryable")).expect("submit");
        reporter.submit(report("permanent")).expect("submit");
        let result = reporter
            .shutdown(Duration::from_secs(2))
            .await
            .expect("shutdown");
        assert_eq!(result.uploaded, 2);
        assert_eq!(outbox.depth(), 0);
        assert_eq!(uploader.attempts.load(AtomicOrdering::SeqCst), 2);
    }

    #[tokio::test]
    async fn success_metric_is_emitted_only_after_durable_ack() {
        let directory = tempdir().expect("tempdir");
        let outbox = DurableUsageOutbox::open(directory.path()).expect("outbox");
        let (started, started_waiter) = oneshot::channel();
        let release = Arc::new(Notify::new());
        let mut registry = Registry::default();
        let metrics = Arc::new(GatewayMetrics::register(&mut registry));
        let reporter = UsageReporter::start_observed(
            Arc::new(ScriptedUploader::blocking(started, release.clone())),
            outbox,
            2,
            metrics,
        );
        reporter.submit(report("metrics")).expect("submit");
        started_waiter.await.expect("started");
        let mut before = String::new();
        encode(&mut before, &registry).expect("metrics");
        assert!(!before.contains("result=\"success\"} 1"));
        release.notify_one();
        reporter
            .shutdown(Duration::from_secs(1))
            .await
            .expect("shutdown");
        let mut after = String::new();
        encode(&mut after, &registry).expect("metrics");
        assert!(after.contains("result=\"success\"} 1"));
    }
}
