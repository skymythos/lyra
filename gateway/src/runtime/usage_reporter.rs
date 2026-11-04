//! Synchronous, bounded delivery of usage facts to Platform.
//!
//! Each submission makes at most three attempts within ten seconds. No report is
//! persisted or retried after the caller returns or the process exits. Platform's
//! matching `recorded` acknowledgement confirms persistence, not settlement;
//! an unknown delivery may remain unsettled for reconciliation.

use std::{error::Error, sync::Arc, time::Duration};

use async_trait::async_trait;
use hyper::StatusCode;
use serde::Deserialize;
use thiserror::Error;
use tokio::{
    sync::watch,
    time::{sleep, timeout},
};

use crate::{
    adapters::platform_http::PlatformHttpClient, metrics::GatewayMetrics, usage::UsageReport,
};

const RETRY_DELAYS: [Duration; 2] = [Duration::from_millis(200), Duration::from_millis(400)];
const REPORT_TIMEOUT: Duration = Duration::from_secs(10);

pub(crate) type UploadError = Box<dyn Error + Send + Sync>;

#[async_trait]
pub(crate) trait UsageReportUploadPort: Send + Sync + 'static {
    async fn upload(&self, report: &UsageReport) -> Result<(), UploadError>;
}

#[derive(Clone)]
pub(crate) struct PlatformUsageUploader {
    client: PlatformHttpClient,
    url: String,
}

impl PlatformUsageUploader {
    pub(crate) fn new(client: PlatformHttpClient, url: impl Into<String>) -> Self {
        Self {
            client,
            url: url.into().trim().to_owned(),
        }
    }
}

#[derive(Debug, Error)]
enum PlatformUploadError {
    #[error("Platform usage report returned HTTP {0}")]
    Status(StatusCode),
    #[error("Platform usage acknowledgement is invalid or does not match the request")]
    InvalidAcknowledgement,
}

#[derive(Deserialize)]
struct Acknowledgement {
    recorded: bool,
    request_id: String,
}

#[async_trait]
impl UsageReportUploadPort for PlatformUsageUploader {
    async fn upload(&self, report: &UsageReport) -> Result<(), UploadError> {
        let response = self
            .client
            .post_json(&self.url, report, Some(&report.request_id))
            .await?;
        if !response.status.is_success() {
            return Err(Box::new(PlatformUploadError::Status(response.status)));
        }
        let ack: Acknowledgement = serde_json::from_slice(&response.body)
            .map_err(|_| PlatformUploadError::InvalidAcknowledgement)?;
        if !ack.recorded || ack.request_id != report.request_id {
            return Err(Box::new(PlatformUploadError::InvalidAcknowledgement));
        }
        Ok(())
    }
}

#[derive(Clone, Copy, Debug, Default, Eq, PartialEq)]
pub(crate) struct ShutdownResult {
    pub(crate) pending: usize,
    pub(crate) deadline_reached: bool,
}

#[derive(Clone)]
pub(crate) struct UsageReporter {
    shared: Arc<Shared>,
}

struct Shared {
    uploader: Arc<dyn UsageReportUploadPort>,
    pending: watch::Sender<usize>,
    metrics: Option<Arc<GatewayMetrics>>,
}

struct PendingGuard(Arc<Shared>);

impl PendingGuard {
    fn new(shared: Arc<Shared>) -> Self {
        shared.pending.send_modify(|count| {
            *count += 1;
            if let Some(metrics) = &shared.metrics {
                metrics.set_usage_reports_inflight(*count);
            }
        });
        Self(shared)
    }
}

impl Drop for PendingGuard {
    fn drop(&mut self) {
        self.0.pending.send_modify(|count| {
            *count -= 1;
            if let Some(metrics) = &self.0.metrics {
                metrics.set_usage_reports_inflight(*count);
            }
        });
    }
}

impl UsageReporter {
    pub(crate) fn new<U: UsageReportUploadPort>(uploader: U) -> Self {
        let (pending, _) = watch::channel(0);
        Self {
            shared: Arc::new(Shared {
                uploader: Arc::new(uploader),
                pending,
                metrics: None,
            }),
        }
    }

    pub(crate) fn new_observed<U: UsageReportUploadPort>(
        uploader: U,
        metrics: Arc<GatewayMetrics>,
    ) -> Self {
        let mut reporter = Self::new(uploader);
        Arc::get_mut(&mut reporter.shared)
            .expect("new reporter is uniquely owned")
            .metrics = Some(metrics);
        reporter
    }

    pub(crate) async fn submit(&self, report: UsageReport) -> Result<(), UploadError> {
        let _guard = PendingGuard::new(self.shared.clone());
        let result = match timeout(REPORT_TIMEOUT, self.upload_with_retry(&report)).await {
            Ok(result) => result,
            Err(_) => Err("Platform usage report deadline exceeded".into()),
        };
        if let Some(metrics) = &self.shared.metrics {
            metrics.observe_usage_report(if result.is_ok() { "success" } else { "failed" });
        }
        result
    }

    async fn upload_with_retry(&self, report: &UsageReport) -> Result<(), UploadError> {
        for delay in RETRY_DELAYS {
            match self.shared.uploader.upload(report).await {
                Ok(()) => return Ok(()),
                Err(error) if !retryable(&error) => return Err(error),
                Err(_) => sleep(delay).await,
            }
        }
        self.shared.uploader.upload(report).await
    }

    #[must_use]
    pub(crate) fn pending(&self) -> usize {
        *self.shared.pending.borrow()
    }

    pub(crate) async fn shutdown(&self, deadline: Duration) -> ShutdownResult {
        let mut receiver = self.shared.pending.subscribe();
        let wait = async {
            loop {
                if *receiver.borrow_and_update() == 0 {
                    return;
                }
                if receiver.changed().await.is_err() {
                    return;
                }
            }
        };
        let timed_out = timeout(deadline, wait).await.is_err();
        let pending = self.pending();
        ShutdownResult {
            pending,
            deadline_reached: timed_out && pending > 0,
        }
    }
}

fn retryable(error: &UploadError) -> bool {
    match error.downcast_ref::<PlatformUploadError>() {
        Some(PlatformUploadError::Status(status)) => {
            !status.is_client_error()
                || matches!(
                    *status,
                    StatusCode::REQUEST_TIMEOUT | StatusCode::TOO_MANY_REQUESTS
                )
        }
        _ => true,
    }
}

#[cfg(test)]
mod tests;
