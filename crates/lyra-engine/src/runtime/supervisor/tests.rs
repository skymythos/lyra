use super::*;
use crate::runtime::{Process, State};
use async_trait::async_trait;
use std::sync::{
    Mutex,
    atomic::{AtomicBool, Ordering},
};

#[derive(Default)]
struct FakeControl {
    log: Arc<Mutex<Vec<String>>>,
    idle: AtomicBool,
}

impl FakeControl {
    fn record(&self, value: &str) {
        self.log.lock().unwrap().push(value.into());
    }
}

#[async_trait]
impl Control for FakeControl {
    async fn gateway_detach(&self) -> Result<(), RuntimeError> {
        self.record("gateway:detach");
        Ok(())
    }
    async fn gateway_quiesce(&self) -> Result<(), RuntimeError> {
        self.record("gateway:quiesce");
        Ok(())
    }
    async fn gateway_abort(&self) -> Result<(), RuntimeError> {
        self.record("gateway:abort");
        self.idle.store(true, Ordering::Release);
        Ok(())
    }
    async fn gateway_engine_exited(&self) -> Result<(), RuntimeError> {
        self.record("gateway:engine-exited");
        Ok(())
    }
    async fn engine_detach(&self) -> Result<(), RuntimeError> {
        self.record("engine:detach");
        Ok(())
    }
    async fn engine_abort(&self) -> Result<(), RuntimeError> {
        self.record("engine:abort");
        self.idle.store(true, Ordering::Release);
        Ok(())
    }
    async fn state(&self, _engine: bool, _gateway: bool) -> Result<State, RuntimeError> {
        self.record("state");
        let idle = self.idle.load(Ordering::Acquire);
        Ok(State {
            gateway_quiescent: idle,
            active_executions: usize::from(!idle),
            pending_reports: 0,
        })
    }
}

struct FakeProcess {
    name: &'static str,
    log: Arc<Mutex<Vec<String>>>,
    running: bool,
    success: bool,
    ignores_term: bool,
}

impl Process for FakeProcess {
    fn poll_exit(&mut self) -> Result<Option<bool>, RuntimeError> {
        Ok(if self.running {
            None
        } else {
            Some(self.success)
        })
    }
    fn terminate(&mut self) -> Result<(), RuntimeError> {
        self.log.lock().unwrap().push(format!("{}:TERM", self.name));
        if !self.ignores_term {
            self.running = false;
        }
        Ok(())
    }
    fn kill(&mut self) -> Result<(), RuntimeError> {
        self.log.lock().unwrap().push(format!("{}:KILL", self.name));
        self.running = false;
        self.success = false;
        Ok(())
    }
}

fn child(name: &'static str, control: &FakeControl, running: bool, ignores_term: bool) -> Child {
    Child::new(
        name,
        Box::new(FakeProcess {
            name,
            log: control.log.clone(),
            running,
            success: true,
            ignores_term,
        }),
    )
}

#[tokio::test(start_paused = true)]
async fn graceful_waits_for_idle_then_stops_engine_before_gateway() {
    let control = Arc::new(FakeControl::default());
    control.idle.store(true, Ordering::Release);
    let stop = CancellationToken::new();
    stop.cancel();
    Supervisor::new(control.clone())
        .run(
            stop,
            child("engine", &control, true, false),
            child("gateway", &control, true, false),
        )
        .await
        .unwrap();
    assert_eq!(
        *control.log.lock().unwrap(),
        [
            "gateway:detach",
            "gateway:quiesce",
            "state",
            "engine:detach",
            "engine:TERM",
            "gateway:TERM"
        ]
    );
}

#[tokio::test(start_paused = true)]
async fn engine_exit_clears_gateway_fence_only_after_wait_confirmation() {
    let control = Arc::new(FakeControl::default());
    let result = Supervisor::new(control.clone())
        .run(
            CancellationToken::new(),
            child("engine", &control, false, false),
            child("gateway", &control, true, false),
        )
        .await;
    assert!(result.is_err());
    assert_eq!(
        *control.log.lock().unwrap(),
        [
            "gateway:engine-exited",
            "gateway:abort",
            "state",
            "gateway:TERM"
        ]
    );
}

#[tokio::test(start_paused = true)]
async fn gateway_exit_aborts_and_reaps_engine_without_pretending_graceful() {
    let control = Arc::new(FakeControl::default());
    let result = Supervisor::new(control.clone())
        .run(
            CancellationToken::new(),
            child("engine", &control, true, false),
            child("gateway", &control, false, false),
        )
        .await;
    assert!(result.is_err());
    assert_eq!(
        *control.log.lock().unwrap(),
        ["engine:abort", "state", "engine:TERM"]
    );
}

#[tokio::test(start_paused = true)]
async fn stubborn_engine_gets_term_budget_before_kill_and_reap() {
    let control = Arc::new(FakeControl::default());
    control.idle.store(true, Ordering::Release);
    let stop = CancellationToken::new();
    stop.cancel();
    let start = Instant::now();
    let result = Supervisor::new(control.clone())
        .run(
            stop,
            child("engine", &control, true, true),
            child("gateway", &control, true, false),
        )
        .await;
    assert!(result.is_err());
    assert!(start.elapsed() >= TERM_BUDGET);
    let log = control.log.lock().unwrap();
    let term = log.iter().position(|v| v == "engine:TERM").unwrap();
    let kill = log.iter().position(|v| v == "engine:KILL").unwrap();
    assert!(term < kill);
}

#[tokio::test(start_paused = true)]
async fn failed_gateway_start_still_cancels_and_waits_for_engine() {
    let control = Arc::new(FakeControl::default());
    Supervisor::new(control.clone())
        .engine_start_cleanup(child("engine", &control, true, false))
        .await
        .unwrap();
    assert_eq!(
        *control.log.lock().unwrap(),
        ["engine:abort", "state", "engine:TERM"]
    );
}
