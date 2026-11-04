//! One lock coordinates admission and detach; an explicit guard retains admitted requests through the body lifecycle.
use crate::adapters::platform::Reporter;
use serde_json::{Value, json};
use std::{
    collections::BTreeMap,
    sync::{Arc, Mutex},
};
use tokio_util::sync::CancellationToken;
#[derive(Default)]
struct State {
    detached: bool,
    next: u64,
    active: BTreeMap<u64, CancellationToken>,
}
/// In-process drain state; detach leaves current executions running, while abort cancels all admitted executions.
#[derive(Default)]
pub struct DrainState {
    state: Mutex<State>,
}
/// The guard covers the entire body lifecycle; Drop releases local resources only and performs no async persistence.
pub(super) struct Guard {
    drain: Arc<DrainState>,
    id: u64,
    pub cancel: CancellationToken,
}
impl Drop for Guard {
    fn drop(&mut self) {
        self.cancel.cancel();
        if let Ok(mut state) = self.drain.state.lock() {
            state.active.remove(&self.id);
        }
    }
}
impl DrainState {
    pub fn detach(&self) {
        if let Ok(mut state) = self.state.lock() {
            state.detached = true;
        }
    }
    pub fn abort(&self) {
        if let Ok(mut state) = self.state.lock() {
            state.detached = true;
            for cancel in state.active.values() {
                cancel.cancel();
            }
        }
    }
    pub fn detached(&self) -> bool {
        self.state.lock().map_or(true, |s| s.detached)
    }
    pub(super) fn enter(
        self: &Arc<Self>,
        reporter: Option<&Reporter>,
    ) -> Result<Guard, &'static str> {
        let mut state = self.state.lock().map_err(|_| "engine_draining")?;
        if state.detached {
            return Err("engine_draining");
        }
        if reporter.is_some_and(|r| !r.storage_ready()) {
            return Err("engine_report_storage_unavailable");
        }
        state.next = state.next.wrapping_add(1);
        let id = state.next;
        let cancel = CancellationToken::new();
        state.active.insert(id, cancel.clone());
        Ok(Guard {
            drain: self.clone(),
            id,
            cancel,
        })
    }
    pub fn status(&self, reporter: Option<&Reporter>) -> Value {
        let (detached, active) = self
            .state
            .lock()
            .map_or((true, 0), |s| (s.detached, s.active.len()));
        let mut status = json!({"phase":if detached {"detaching"} else {"serving"},"active_executions":active,"pending_reports":0,"durable_reports":0,"persistence_failures":0,"storage_blocked":false});
        if let Some(reporter) = reporter {
            let stats = reporter.report_stats();
            status["pending_reports"] = json!(stats.pending_reports);
            status["durable_reports"] = json!(stats.durable_reports);
            status["persistence_failures"] = json!(stats.persistence_failures);
            status["storage_blocked"] = json!(stats.storage_blocked);
        }
        if detached && active == 0 && status["pending_reports"] == 0 {
            status["phase"] = json!("quiescent");
        }
        status
    }
}
