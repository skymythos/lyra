use std::sync::Arc;
use tokio::time::{Instant, sleep, timeout_at};
use tokio_util::sync::CancellationToken;

use super::{
    ABORT_BUDGET, Child, Control, GRACEFUL_BUDGET, POLL_INTERVAL, REAP_BUDGET, RuntimeError,
    SHUTDOWN_BUDGET, TERM_BUDGET,
};

pub struct Supervisor {
    control: Arc<dyn Control>,
}

struct Children {
    engine: Option<Child>,
    gateway: Option<Child>,
}

impl Children {
    fn alive(&mut self) -> Result<(bool, bool), RuntimeError> {
        let engine = match &mut self.engine {
            Some(child) => child.alive()?,
            None => false,
        };
        let gateway = match &mut self.gateway {
            Some(child) => child.alive()?,
            None => false,
        };
        Ok((engine, gateway))
    }

    fn exit_errors(&self) -> Vec<String> {
        [&self.engine, &self.gateway]
            .into_iter()
            .flatten()
            .filter(|child| child.unexpected || child.failed())
            .map(|child| format!("{} exited unexpectedly or unsuccessfully", child.name))
            .collect()
    }
}

impl Supervisor {
    pub fn new(control: Arc<dyn Control>) -> Self {
        Self { control }
    }

    /// When either child exits, shut down the other; external cancellation performs the full ordered drain.
    pub async fn run(
        &self,
        stop: CancellationToken,
        engine: Child,
        gateway: Child,
    ) -> Result<(), RuntimeError> {
        let mut children = Children {
            engine: Some(engine),
            gateway: Some(gateway),
        };
        loop {
            let (engine_alive, gateway_alive) = children.alive()?;
            if !engine_alive || !gateway_alive {
                return self.shutdown(&mut children, true).await;
            }
            tokio::select! {
                () = stop.cancelled() => return self.shutdown(&mut children, false).await,
                () = sleep(POLL_INTERVAL) => {},
            }
        }
    }

    /// If Gateway fails to start, cancel, wait for, and reap the already started Engine.
    pub async fn engine_start_cleanup(&self, engine: Child) -> Result<(), RuntimeError> {
        let mut children = Children {
            engine: Some(engine),
            gateway: None,
        };
        self.shutdown(&mut children, true).await
    }

    async fn shutdown(&self, children: &mut Children, forced: bool) -> Result<(), RuntimeError> {
        let overall = Instant::now() + SHUTDOWN_BUDGET;
        let mut failures = Vec::new();
        let graceful_failed = self
            .begin_shutdown(children, overall, forced, &mut failures)
            .await;
        if graceful_failed {
            tracing::warn!("runtime cancelling active work before process termination");
            if let Err(error) = self
                .abort(children, phase_deadline(overall, ABORT_BUDGET))
                .await
            {
                failures.push(error.to_string());
            }
        }
        self.terminate(
            children,
            phase_deadline(overall, TERM_BUDGET),
            &mut failures,
        )
        .await;
        self.reap(
            children,
            phase_deadline(overall, REAP_BUDGET),
            &mut failures,
        )
        .await;
        failures.extend(children.exit_errors());
        if failures.is_empty() {
            Ok(())
        } else {
            Err(RuntimeError(failures.join("; ")))
        }
    }

    async fn begin_shutdown(
        &self,
        children: &mut Children,
        overall: Instant,
        forced: bool,
        failures: &mut Vec<String>,
    ) -> bool {
        if forced {
            return true;
        }
        match self
            .graceful(children, phase_deadline(overall, GRACEFUL_BUDGET))
            .await
        {
            Ok(()) => false,
            Err(error) => {
                failures.push(error.to_string());
                true
            }
        }
    }

    async fn graceful(
        &self,
        children: &mut Children,
        deadline: Instant,
    ) -> Result<(), RuntimeError> {
        self.retry(children, deadline, Action::GatewayDetach)
            .await?;
        self.retry(children, deadline, Action::GatewayQuiesce)
            .await?;
        loop {
            let (engine, gateway) = children.alive()?;
            if !engine || !gateway {
                return Err(RuntimeError("child exited during graceful drain".into()));
            }
            if let Ok(Ok(state)) = timeout_at(deadline, self.control.state(engine, gateway)).await
                && state.idle()
            {
                break;
            }
            pause(deadline).await?;
        }
        self.retry(children, deadline, Action::EngineDetach).await
    }

    async fn retry(
        &self,
        children: &mut Children,
        deadline: Instant,
        action: Action,
    ) -> Result<(), RuntimeError> {
        loop {
            let (engine, gateway) = children.alive()?;
            if !engine || !gateway {
                return Err(RuntimeError("child exited during graceful drain".into()));
            }
            if matches!(
                timeout_at(deadline, action.execute(self.control.as_ref())).await,
                Ok(Ok(()))
            ) {
                return Ok(());
            }
            pause(deadline).await?;
        }
    }

    async fn abort(&self, children: &mut Children, deadline: Instant) -> Result<(), RuntimeError> {
        let (mut gateway_aborted, mut engine_aborted, mut exit_notified) = (false, false, false);
        loop {
            let (engine, gateway) = children.alive()?;
            if !engine && gateway && children.engine.is_some() && !exit_notified {
                exit_notified = action_ok(deadline, self.control.gateway_engine_exited()).await;
            }
            gateway_aborted = !gateway
                || gateway_aborted
                || action_ok(deadline, self.control.gateway_abort()).await;
            engine_aborted =
                !engine || engine_aborted || action_ok(deadline, self.control.engine_abort()).await;
            let fenced = engine || !gateway || children.engine.is_none() || exit_notified;
            if gateway_aborted
                && engine_aborted
                && fenced
                && let Ok(Ok(state)) =
                    timeout_at(deadline, self.control.state(engine, gateway)).await
                && state.idle()
            {
                return Ok(());
            }
            pause(deadline).await?;
        }
    }

    async fn terminate(
        &self,
        children: &mut Children,
        deadline: Instant,
        errors: &mut Vec<String>,
    ) {
        // Match Go's ordering: Engine exits and flushes to disk before Gateway stops.
        for child in [&mut children.engine, &mut children.gateway]
            .into_iter()
            .flatten()
        {
            match child.alive() {
                Ok(false) => continue,
                Err(error) => {
                    errors.push(error.to_string());
                    continue;
                }
                Ok(true) => {}
            }
            if let Err(error) = child.terminate() {
                errors.push(error.to_string());
            }
            if let Err(error) = wait_child(child, deadline).await {
                errors.push(error.to_string());
            }
        }
    }

    async fn reap(&self, children: &mut Children, deadline: Instant, errors: &mut Vec<String>) {
        for child in [&mut children.engine, &mut children.gateway]
            .into_iter()
            .flatten()
        {
            if let Err(error) = child.kill() {
                errors.push(error.to_string());
            }
        }
        for child in [&mut children.engine, &mut children.gateway]
            .into_iter()
            .flatten()
        {
            if let Err(error) = wait_child(child, deadline).await {
                errors.push(error.to_string());
            }
        }
    }
}

#[derive(Clone, Copy)]
enum Action {
    GatewayDetach,
    GatewayQuiesce,
    EngineDetach,
}

impl Action {
    async fn execute(self, control: &dyn Control) -> Result<(), RuntimeError> {
        match self {
            Self::GatewayDetach => control.gateway_detach().await,
            Self::GatewayQuiesce => control.gateway_quiesce().await,
            Self::EngineDetach => control.engine_detach().await,
        }
    }
}

fn phase_deadline(overall: Instant, budget: std::time::Duration) -> Instant {
    overall.min(Instant::now() + budget)
}

async fn action_ok(
    deadline: Instant,
    action: impl std::future::Future<Output = Result<(), RuntimeError>>,
) -> bool {
    matches!(timeout_at(deadline, action).await, Ok(Ok(())))
}

async fn pause(deadline: Instant) -> Result<(), RuntimeError> {
    timeout_at(deadline, sleep(POLL_INTERVAL))
        .await
        .map_err(|_| RuntimeError("runtime drain deadline exceeded".into()))
}

async fn wait_child(child: &mut Child, deadline: Instant) -> Result<(), RuntimeError> {
    while child.alive()? {
        pause(deadline).await?;
    }
    if child.failed() {
        Err(RuntimeError(format!(
            "{} exited unsuccessfully",
            child.name
        )))
    } else {
        Ok(())
    }
}

#[cfg(test)]
mod tests;
