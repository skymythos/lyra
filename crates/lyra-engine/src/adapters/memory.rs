//! In-memory Journal that atomically records snapshots and events for local execution and interface tests.
use crate::engine::{EngineError, Event, Execution, Journal, RunContext};
use async_trait::async_trait;
use std::collections::HashMap;
use std::sync::RwLock;

#[derive(Default)]
pub struct MemoryJournal {
    state: RwLock<HashMap<String, (Execution, Vec<Event>)>>,
}

impl MemoryJournal {
    pub fn new() -> Self {
        Self::default()
    }

    /// Return an independently owned snapshot so caller changes cannot contaminate recorded usage.
    pub fn latest(&self, id: &str) -> Option<Execution> {
        self.state.read().ok()?.get(id).map(|value| value.0.clone())
    }

    pub fn events(&self, id: &str) -> Vec<Event> {
        self.state
            .read()
            .ok()
            .and_then(|state| state.get(id).map(|v| v.1.clone()))
            .unwrap_or_default()
    }
}

#[async_trait]
impl Journal for MemoryJournal {
    async fn record(
        &self,
        _ctx: RunContext,
        execution: Execution,
        event: Event,
    ) -> Result<(), EngineError> {
        let mut state = self
            .state
            .write()
            .map_err(|_| EngineError::Journal("memory journal lock poisoned".into()))?;
        let entry = state
            .entry(execution.id.clone())
            .or_insert_with(|| (execution.clone(), Vec::new()));
        entry.0 = execution;
        entry.1.push(event);
        Ok(())
    }
}
