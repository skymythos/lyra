use crate::adapters::sha256_hex;
use crate::engine::{EngineError, RunContext};
use serde::{Deserialize, Serialize};
use serde_json::Value;
use std::{
    collections::BTreeMap,
    fs::{self, File, OpenOptions},
    io::Write,
    path::{Path, PathBuf},
    sync::{
        Arc, Mutex,
        atomic::{AtomicU64, Ordering},
    },
    time::Duration,
};
use tokio_util::sync::CancellationToken;

// Source: Go Reporter network delivery, replay interval, and per-round record budget.
const DELIVERY_TIMEOUT: Duration = Duration::from_secs(3);
const REPLAY_INTERVAL: Duration = Duration::from_secs(5);
const REPLAY_BATCH: usize = 64;
static NEXT_FILE: AtomicU64 = AtomicU64::new(0);

#[derive(Clone, Copy, Debug, Default, Serialize, Deserialize)]
pub struct ReportStats {
    pub pending_reports: usize,
    pub durable_reports: usize,
    pub persistence_failures: u64,
    pub storage_blocked: bool,
}
#[derive(Default)]
struct State {
    pending: BTreeMap<String, Vec<u8>>,
    persistence_failures: u64,
    storage_blocked: bool,
}
/// Use fsync+rename before sending; a durable backlog does not block readiness when Platform is unavailable.
pub struct Reporter {
    endpoint: reqwest::Url,
    token: String,
    outbox: PathBuf,
    client: reqwest::Client,
    state: Mutex<State>,
    cancel: CancellationToken,
    task: tokio::sync::Mutex<Option<tokio::task::JoinHandle<()>>>,
}
impl Reporter {
    pub async fn new(
        cancel: CancellationToken,
        endpoint: &str,
        token: &str,
        outbox: PathBuf,
        client: reqwest::Client,
    ) -> Result<Arc<Self>, EngineError> {
        let endpoint = reqwest::Url::parse(endpoint.trim())
            .map_err(|_| storage_error("execution report URL must be absolute"))?;
        if endpoint.host_str().is_none() || token.is_empty() || outbox.as_os_str().is_empty() {
            return Err(storage_error(
                "execution reporter configuration is incomplete",
            ));
        }
        fs::create_dir_all(&outbox).map_err(io_error)?;
        secure_directory(&outbox).map_err(io_error)?;
        probe(&outbox).map_err(io_error)?;
        let reporter = Arc::new(Self {
            endpoint,
            token: token.into(),
            outbox,
            client,
            state: Mutex::new(State::default()),
            cancel: cancel.child_token(),
            task: tokio::sync::Mutex::new(None),
        });
        let weak = Arc::downgrade(&reporter);
        let stop = reporter.cancel.clone();
        let task = tokio::spawn(async move {
            let mut interval = tokio::time::interval_at(
                tokio::time::Instant::now() + REPLAY_INTERVAL,
                REPLAY_INTERVAL,
            );
            loop {
                tokio::select! {
                    biased;
                    () = stop.cancelled() => break,
                    _ = interval.tick() => if let Some(reporter) = weak.upgrade() { reporter.replay().await; } else { break; },
                }
            }
        });
        *reporter.task.lock().await = Some(task);
        Ok(reporter)
    }
    /// Terminal reporting is independent of caller cancellation; network delivery begins only after durable persistence.
    pub async fn report_execution(
        &self,
        _ctx: RunContext,
        report: Value,
    ) -> Result<(), EngineError> {
        let id = report["execution_id"]
            .as_str()
            .filter(|id| !id.trim().is_empty())
            .ok_or_else(|| storage_error("execution report identity is empty"))?
            .to_owned();
        let body = super::report_wire::encode(&report)?;
        {
            let mut state = self
                .state
                .lock()
                .map_err(|_| storage_error("report state lock poisoned"))?;
            if state
                .pending
                .get(&id)
                .is_some_and(|previous| previous != &body)
            {
                return Err(storage_error("conflicting execution report identity"));
            }
            state.pending.insert(id.clone(), body.clone());
        }
        self.persist_pending(&id, &body)?;
        match self.deliver(&body).await {
            Ok(()) => self.acknowledge(&self.record_path(&id)),
            Err(DeliveryError::Permanent(status)) => {
                self.quarantine(&self.record_path(&id))?;
                Err(storage_error(format!("execution report status {status}")))
            }
            Err(DeliveryError::Transient) => Ok(()),
        }
    }
    pub fn record_path(&self, id: &str) -> PathBuf {
        self.outbox
            .join(format!("{}.json", sha256_hex(id.as_bytes())))
    }
    fn persist_pending(&self, id: &str, body: &[u8]) -> Result<(), EngineError> {
        let mut state = self
            .state
            .lock()
            .map_err(|_| storage_error("report state lock poisoned"))?;
        if let Err(error) = self.spill(id, body) {
            fail_storage(&mut state);
            return Err(error);
        }
        state.pending.remove(id);
        if state.pending.is_empty() {
            state.storage_blocked = false;
        }
        Ok(())
    }
    fn spill(&self, id: &str, body: &[u8]) -> Result<(), EngineError> {
        fs::create_dir_all(&self.outbox).map_err(io_error)?;
        let target = self.record_path(id);
        match fs::read(&target) {
            Ok(previous) if previous != body => {
                return Err(storage_error("conflicting execution report identity"));
            }
            Ok(_) => return sync_directory(&self.outbox).map_err(io_error),
            Err(error) if error.kind() == std::io::ErrorKind::NotFound => {}
            Err(error) => return Err(io_error(error)),
        }
        atomic_write(&self.outbox, &target, body).map_err(io_error)
    }
    async fn deliver(&self, body: &[u8]) -> Result<(), DeliveryError> {
        let result = self
            .client
            .post(self.endpoint.clone())
            .bearer_auth(&self.token)
            .header("Content-Type", "application/json")
            .body(body.to_vec())
            .timeout(DELIVERY_TIMEOUT)
            .send()
            .await
            .map_err(|_| DeliveryError::Transient)?;
        let status = result.status().as_u16();
        match status {
            200..300 => Ok(()),
            400..500 if status != 408 && status != 429 => Err(DeliveryError::Permanent(status)),
            _ => Err(DeliveryError::Transient),
        }
    }
    fn acknowledge(&self, path: &Path) -> Result<(), EngineError> {
        self.mutate_record(|| match fs::remove_file(path) {
            Ok(()) => Ok(()),
            Err(error) if error.kind() == std::io::ErrorKind::NotFound => Ok(()),
            Err(error) => Err(error),
        })
    }
    fn quarantine(&self, path: &Path) -> Result<(), EngineError> {
        self.mutate_record(|| match fs::rename(path, path.with_extension("rejected")) {
            Ok(()) => Ok(()),
            Err(error) if error.kind() == std::io::ErrorKind::NotFound => Ok(()),
            Err(error) => Err(error),
        })
    }
    fn mutate_record(
        &self,
        mutation: impl FnOnce() -> std::io::Result<()>,
    ) -> Result<(), EngineError> {
        let mut state = self
            .state
            .lock()
            .map_err(|_| storage_error("report state lock poisoned"))?;
        if let Err(error) = mutation().and_then(|()| sync_directory(&self.outbox)) {
            fail_storage(&mut state);
            return Err(io_error(error));
        }
        Ok(())
    }
    /// A single replay round can be invoked explicitly in recovery tests; quarantine permanent rejections and continue with later records.
    pub async fn replay(&self) {
        let pending = match self.state.lock() {
            Ok(state) => state.pending.clone(),
            Err(_) => return,
        };
        for (id, body) in pending {
            let _ = self.persist_pending(&id, &body);
        }
        self.probe_recovery();
        let Ok(entries) = fs::read_dir(&self.outbox) else {
            return;
        };
        let mut paths: Vec<PathBuf> = entries
            .filter_map(Result::ok)
            .map(|entry| entry.path())
            .filter(|path| {
                path.is_file()
                    && path
                        .extension()
                        .is_some_and(|extension| extension == "json")
            })
            .collect();
        paths.sort();
        for path in paths.into_iter().take(REPLAY_BATCH) {
            if self.cancel.is_cancelled() {
                return;
            }
            let Ok(body) = fs::read(&path) else {
                continue;
            };
            match self.deliver(&body).await {
                Ok(()) => {
                    let _ = self.acknowledge(&path);
                }
                Err(DeliveryError::Permanent(_)) => {
                    let _ = self.quarantine(&path);
                }
                Err(DeliveryError::Transient) => return,
            }
        }
    }
    fn probe_recovery(&self) {
        let Ok(mut state) = self.state.lock() else {
            return;
        };
        if !state.pending.is_empty() {
            return;
        }
        if !state.storage_blocked && self.outbox.is_dir() {
            return;
        }
        state.storage_blocked = true;
        if fs::create_dir_all(&self.outbox)
            .and_then(|()| probe(&self.outbox))
            .is_ok()
        {
            state.storage_blocked = false;
        }
    }
    pub fn report_stats(&self) -> ReportStats {
        let Ok(state) = self.state.lock() else {
            return ReportStats {
                storage_blocked: true,
                ..Default::default()
            };
        };
        let mut stats = ReportStats {
            pending_reports: state.pending.len(),
            persistence_failures: state.persistence_failures,
            storage_blocked: state.storage_blocked,
            ..Default::default()
        };
        match fs::read_dir(&self.outbox) {
            Ok(entries) => {
                stats.durable_reports = entries
                    .filter_map(Result::ok)
                    .filter(|entry| {
                        entry.path().is_file()
                            && entry
                                .path()
                                .extension()
                                .is_some_and(|ext| ext == "json" || ext == "rejected")
                    })
                    .count()
            }
            Err(_) => stats.storage_blocked = true,
        }
        stats
    }
    pub fn storage_ready(&self) -> bool {
        self.state.lock().is_ok_and(|state| !state.storage_blocked) && self.outbox.is_dir()
    }
    pub async fn close(&self) {
        self.cancel.cancel();
        if let Some(task) = self.task.lock().await.take() {
            let _ = task.await;
        }
    }
}
enum DeliveryError {
    Permanent(u16),
    Transient,
}
fn fail_storage(state: &mut State) {
    state.persistence_failures += 1;
    state.storage_blocked = true;
}
fn storage_error(message: impl Into<String>) -> EngineError {
    EngineError::Internal(message.into())
}
fn io_error(error: std::io::Error) -> EngineError {
    storage_error(format!("execution report persistence: {error}"))
}
fn sync_directory(path: &Path) -> std::io::Result<()> {
    File::open(path)?.sync_all()
}
fn temporary_file(directory: &Path) -> std::io::Result<(PathBuf, File)> {
    let path = directory.join(format!(
        ".report-{}-{}.tmp",
        std::process::id(),
        NEXT_FILE.fetch_add(1, Ordering::Relaxed)
    ));
    let file = OpenOptions::new()
        .write(true)
        .create_new(true)
        .open(&path)?;
    secure_file(&file)?;
    Ok((path, file))
}
fn atomic_write(directory: &Path, target: &Path, body: &[u8]) -> std::io::Result<()> {
    let (temporary, mut file) = temporary_file(directory)?;
    let result = (|| {
        file.write_all(body)?;
        file.sync_all()?;
        drop(file);
        fs::rename(&temporary, target)?;
        sync_directory(directory)
    })();
    let _ = fs::remove_file(&temporary);
    result
}
fn probe(directory: &Path) -> std::io::Result<()> {
    let (path, mut file) = temporary_file(directory)?;
    let result = (|| {
        file.write_all(b"storage-probe")?;
        file.sync_all()?;
        drop(file);
        fs::remove_file(&path)?;
        sync_directory(directory)
    })();
    let _ = fs::remove_file(path);
    result
}
#[cfg(unix)]
fn secure_file(file: &File) -> std::io::Result<()> {
    use std::os::unix::fs::PermissionsExt;
    file.set_permissions(fs::Permissions::from_mode(0o600))
}
#[cfg(not(unix))]
fn secure_file(_file: &File) -> std::io::Result<()> {
    Ok(())
}
#[cfg(unix)]
fn secure_directory(path: &Path) -> std::io::Result<()> {
    use std::os::unix::fs::PermissionsExt;
    fs::set_permissions(path, fs::Permissions::from_mode(0o700))
}
#[cfg(not(unix))]
fn secure_directory(_path: &Path) -> std::io::Result<()> {
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    use axum::{
        Router,
        body::{Body, to_bytes},
        extract::Request,
        http::{Response, StatusCode},
    };
    use serde_json::json;
    use std::sync::atomic::AtomicU16;

    async fn fixture(
        outbox: PathBuf,
        status: Arc<AtomicU16>,
        observed: Arc<AtomicU64>,
    ) -> (Arc<Reporter>, tokio::task::JoinHandle<()>) {
        let folder = outbox.clone();
        let app = Router::new().fallback(move |request: Request| {
            let status = status.clone();
            let observed = observed.clone();
            let folder = folder.clone();
            async move {
                assert_eq!(request.headers()["Authorization"], "Bearer token");
                assert!(request.headers().get("X-Platform-Authorization").is_none());
                let bytes = to_bytes(request.into_body(), 1 << 20).await.unwrap();
                let report: Value = serde_json::from_slice(&bytes).unwrap();
                let path = folder.join(format!(
                    "{}.json",
                    sha256_hex(report["execution_id"].as_str().unwrap().as_bytes())
                ));
                assert!(path.exists(), "网络发送必须晚于耐久落盘");
                observed.fetch_add(1, Ordering::SeqCst);
                let response_status = if report["execution_id"]
                    .as_str()
                    .is_some_and(|id| id.starts_with("reject-"))
                {
                    400
                } else {
                    status.load(Ordering::SeqCst)
                };
                Response::builder()
                    .status(StatusCode::from_u16(response_status).unwrap())
                    .body(Body::empty())
                    .unwrap()
            }
        });
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let address = listener.local_addr().unwrap();
        let task = tokio::spawn(async move {
            axum::serve(listener, app).await.unwrap();
        });
        let reporter = Reporter::new(
            CancellationToken::new(),
            &format!("http://{address}"),
            "token",
            outbox,
            reqwest::Client::builder().no_proxy().build().unwrap(),
        )
        .await
        .unwrap();
        (reporter, task)
    }
    #[tokio::test]
    async fn persists_before_delivery_survives_cancellation_replays_and_quarantines() {
        let directory = tempfile::tempdir().unwrap();
        let status = Arc::new(AtomicU16::new(503));
        let observed = Arc::new(AtomicU64::new(0));
        let (reporter, task) =
            fixture(directory.path().into(), status.clone(), observed.clone()).await;
        let ctx = RunContext::default();
        ctx.cancel.cancel();
        let report = json!({"execution_id":"exec","status":"completed"});
        reporter
            .report_execution(ctx.clone(), report.clone())
            .await
            .unwrap();
        assert!(reporter.record_path("exec").exists());
        assert_eq!(reporter.report_stats().durable_reports, 1);
        reporter
            .report_execution(ctx.clone(), report)
            .await
            .unwrap();
        assert!(
            reporter
                .report_execution(ctx, json!({"execution_id":"exec","status":"failed"}))
                .await
                .is_err()
        );
        status.store(204, Ordering::SeqCst);
        reporter.replay().await;
        assert!(!reporter.record_path("exec").exists());
        status.store(400, Ordering::SeqCst);
        assert!(
            reporter
                .report_execution(
                    RunContext::default(),
                    json!({"execution_id":"rejected","status":"failed"})
                )
                .await
                .is_err()
        );
        assert!(
            reporter
                .record_path("rejected")
                .with_extension("rejected")
                .exists()
        );
        assert!(observed.load(Ordering::SeqCst) >= 4);
        reporter.close().await;
        task.abort();
    }
    #[tokio::test]
    async fn storage_failure_blocks_health_until_pending_is_durable() {
        let directory = tempfile::tempdir().unwrap();
        let outbox = directory.path().join("reports");
        let status = Arc::new(AtomicU16::new(503));
        let (reporter, task) = fixture(outbox.clone(), status, Arc::new(AtomicU64::new(0))).await;
        fs::remove_dir(&outbox).unwrap();
        fs::write(&outbox, b"blocked").unwrap();
        assert!(
            reporter
                .report_execution(
                    RunContext::default(),
                    json!({"execution_id":"pending","status":"failed"})
                )
                .await
                .is_err()
        );
        let stats = reporter.report_stats();
        assert_eq!(stats.pending_reports, 1);
        assert_eq!(stats.persistence_failures, 1);
        assert!(!reporter.storage_ready());
        fs::remove_file(&outbox).unwrap();
        reporter.replay().await;
        let stats = reporter.report_stats();
        assert_eq!(stats.pending_reports, 0);
        assert_eq!(stats.durable_reports, 1);
        assert!(reporter.storage_ready());
        reporter.close().await;
        task.abort();
    }
    #[tokio::test]
    async fn restarts_from_durable_records_and_permanent_rejection_does_not_block_later_files() {
        let directory = tempfile::tempdir().unwrap();
        let status = Arc::new(AtomicU16::new(503));
        let (reporter, task) = fixture(
            directory.path().into(),
            status.clone(),
            Arc::new(AtomicU64::new(0)),
        )
        .await;
        reporter
            .report_execution(
                RunContext::default(),
                json!({"execution_id":"a","status":"completed"}),
            )
            .await
            .unwrap();
        reporter.close().await;
        let restored = Reporter::new(
            CancellationToken::new(),
            reporter.endpoint.as_str(),
            "token",
            directory.path().into(),
            reporter.client.clone(),
        )
        .await
        .unwrap();
        let rejected = super::super::report_wire::encode(
            &json!({"execution_id":"reject-b","status":"failed"}),
        )
        .unwrap();
        restored.spill("reject-b", &rejected).unwrap();
        status.store(204, Ordering::SeqCst);
        restored.replay().await;
        assert!(!restored.record_path("a").exists());
        assert!(
            restored
                .record_path("reject-b")
                .with_extension("rejected")
                .exists()
        );
        assert_eq!(restored.report_stats().durable_reports, 1);
        restored.close().await;
        task.abort();
    }
}
