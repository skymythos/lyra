use super::*;
use chrono::{DateTime, Utc};
impl Execution {
    /// Create received and the first fact with sequence=1 without allocating or persisting the body.
    pub fn new(id: String, now: DateTime<Utc>) -> (Self, Event) {
        let execution = Self {
            id,
            status: Status::Received,
            created_at: now,
            updated_at: now,
            attempts: Vec::new(),
            sequence: 1,
        };
        let event = execution.event("execution.received".into(), now);
        (execution, event)
    }
    fn event(&self, event_type: String, now: DateTime<Utc>) -> Event {
        Event {
            execution_id: self.id.clone(),
            sequence: self.sequence,
            event_type,
            status: self.status,
            occurred_at: now,
            ..Event::default()
        }
    }
    pub fn transition(&mut self, to: Status, now: DateTime<Utc>) -> Result<Event, EngineError> {
        if !allowed_transition(self.status, to) {
            return Err(EngineError::Internal(format!(
                "invalid execution transition {} -> {}",
                self.status.as_str(),
                to.as_str()
            )));
        }
        self.status = to;
        self.updated_at = now;
        self.sequence += 1;
        Ok(self.event(format!("execution.{}", to.as_str()), now))
    }
    /// Only roles in the current stage may start; duplicate IDs are rejected without changing state.
    pub fn start_attempt(
        &mut self,
        attempt: Attempt,
        now: DateTime<Utc>,
    ) -> Result<Event, EngineError> {
        if !role_allowed(attempt.role, self.status)
            || attempt.id.is_empty()
            || attempt.model.is_empty()
            || self.attempts.iter().any(|a| a.id == attempt.id)
        {
            return Err(EngineError::Internal("invalid attempt start".into()));
        }
        let id = attempt.id.clone();
        self.attempts.push(Attempt {
            status: AttemptStatus::Running,
            started_at: now,
            ..attempt
        });
        self.updated_at = now;
        self.sequence += 1;
        let mut event = self.event("attempt.started".into(), now);
        event.attempt_id = id;
        Ok(event)
    }
    /// Running → one terminal state; failures and cancellations still copy provider-native usage.
    pub fn finish_attempt(
        &mut self,
        id: &str,
        status: AttemptStatus,
        usage: Usage,
        code: &str,
        now: DateTime<Utc>,
    ) -> Result<Event, EngineError> {
        if status == AttemptStatus::Running {
            return Err(EngineError::Internal(
                "invalid terminal attempt status".into(),
            ));
        }
        let attempt = self
            .attempts
            .iter_mut()
            .find(|a| a.id == id)
            .ok_or_else(|| EngineError::Internal("attempt not found".into()))?;
        if attempt.status != AttemptStatus::Running {
            return Err(EngineError::Internal("attempt already terminal".into()));
        }
        attempt.status = status;
        attempt.usage = usage;
        attempt.error_code = code.into();
        attempt.ended_at = now;
        self.updated_at = now;
        self.sequence += 1;
        let mut event = self.event(format!("attempt.{}", status.as_str()), now);
        event.attempt_id = id.into();
        Ok(event)
    }
    pub fn record_decision(
        &mut self,
        insight: DecisionInsight,
        now: DateTime<Utc>,
    ) -> Result<Event, EngineError> {
        if insight.phase != "router" || insight.route != "direct" {
            return Err(EngineError::InvalidRequest);
        }
        self.updated_at = now;
        self.sequence += 1;
        let mut event = self.event("execution.route_decided".into(), now);
        event.insight = Some(insight);
        Ok(event)
    }
}
fn role_allowed(role: Role, status: Status) -> bool {
    match role {
        Role::Panel | Role::Researcher => status == Status::PanelsRunning,
        Role::Analyst | Role::Verifier => status == Status::Analyzing,
        Role::Router => status == Status::Routing,
        Role::Answer | Role::Synthesizer => status == Status::Synthesizing,
    }
}
fn allowed_transition(from: Status, to: Status) -> bool {
    if from.is_terminal() {
        return false;
    }
    if matches!(to, Status::Cancelled | Status::Failed) {
        return true;
    }
    match from {
        Status::Received => to == Status::Planned,
        Status::Planned => matches!(to, Status::PanelsRunning | Status::Routing),
        Status::Routing => to == Status::Synthesizing,
        Status::PanelsRunning => matches!(to, Status::Analyzing | Status::Synthesizing),
        Status::Analyzing => to == Status::Synthesizing,
        Status::Synthesizing => matches!(to, Status::Completed | Status::Degraded),
        _ => false,
    }
}
