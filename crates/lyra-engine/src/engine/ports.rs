//! Replaceable side-effect ports; failed calls still return usage, and cancellation must not discard cleanup of started attempts.
use super::*;
use async_trait::async_trait;
use std::{sync::Arc, time::Duration};
use tokio_util::sync::CancellationToken;

#[derive(Clone)]
pub struct RunContext {
    pub cancel: CancellationToken,
    pub deadline: Option<tokio::time::Instant>,
    pub observer: Option<EventObserver>,
}
impl Default for RunContext {
    fn default() -> Self {
        Self {
            cancel: CancellationToken::new(),
            deadline: None,
            observer: None,
        }
    }
}
impl RunContext {
    pub fn child(&self) -> Self {
        Self {
            cancel: self.cancel.child_token(),
            ..self.clone()
        }
    }
    /// Terminal-state auditing is independent of request cancellation; the Journal bounds its own I/O budget.
    pub fn detached(&self) -> Self {
        Self::default()
    }
    pub fn with_timeout(&self, duration: Duration) -> Self {
        let mut c = self.clone();
        let end = tokio::time::Instant::now() + duration;
        c.deadline = Some(self.deadline.map_or(end, |v| v.min(end)));
        c
    }
    pub fn error(&self) -> Option<EngineError> {
        if self.cancel.is_cancelled() {
            Some(EngineError::Cancelled)
        } else if self
            .deadline
            .is_some_and(|d| tokio::time::Instant::now() >= d)
        {
            Some(EngineError::DeadlineExceeded)
        } else {
            None
        }
    }
    pub async fn cancelled(&self) -> EngineError {
        match self.deadline {
            Some(deadline) => {
                tokio::select! {_ = self.cancel.cancelled()=>EngineError::Cancelled,_ = tokio::time::sleep_until(deadline)=>EngineError::DeadlineExceeded}
            }
            None => {
                self.cancel.cancelled().await;
                EngineError::Cancelled
            }
        }
    }
}
#[async_trait]
pub trait ModelInvoker: Send + Sync {
    async fn invoke(&self, ctx: RunContext, invocation: Invocation) -> InvocationOutcome;
}
#[async_trait]
pub trait Journal: Send + Sync {
    async fn record(
        &self,
        ctx: RunContext,
        execution: Execution,
        event: Event,
    ) -> Result<(), EngineError>;
}
#[async_trait]
pub trait SnapshotResolver: Send + Sync {
    async fn resolve(&self, ctx: RunContext, reference: SnapshotRef) -> Result<Plan, EngineError>;
}
#[async_trait]
pub trait SessionStore: Send + Sync {
    async fn claim(
        &self,
        ctx: RunContext,
        reference: SessionRef,
    ) -> Result<SessionRecord, EngineError>;
    async fn finish(
        &self,
        ctx: RunContext,
        reference: SessionRef,
        record: SessionRecord,
    ) -> Result<(), EngineError>;
}
#[async_trait]
pub trait ClientSessionStore: Send + Sync {
    async fn claim_client(
        &self,
        ctx: RunContext,
        reference: ClientSessionRef,
        owner: String,
        lease: Duration,
    ) -> Result<ClientSessionRecord, EngineError>;
    async fn finish_client(
        &self,
        ctx: RunContext,
        reference: ClientSessionRef,
        owner: String,
        record: ClientSessionRecord,
    ) -> Result<(), EngineError>;
}
/// A runtime instance holds only ports and stateless policies; each run owns its execution state independently.
#[derive(Clone)]
pub struct Engine {
    pub(crate) invoker: Arc<dyn ModelInvoker>,
    pub(crate) content_writer: Option<Arc<dyn content::ContentWriter>>,
    pub(crate) journal: Option<Arc<dyn Journal>>,
    pub(crate) ids: IDGenerator,
    pub(crate) clock: Clock,
    pub(crate) sessions: Option<Arc<dyn SessionStore>>,
    pub(crate) client_sessions: Option<Arc<dyn ClientSessionStore>>,
    pub(crate) snapshots: Option<Arc<dyn SnapshotResolver>>,
    pub(crate) composition_tool_candidate_max_output_tokens: u32,
}
impl Engine {
    pub fn new(
        invoker: Arc<dyn ModelInvoker>,
        journal: Arc<dyn Journal>,
        ids: IDGenerator,
        clock: Clock,
    ) -> Self {
        Self {
            journal: Some(journal),
            ..Self::live(invoker, ids, clock)
        }
    }
    pub fn live(invoker: Arc<dyn ModelInvoker>, ids: IDGenerator, clock: Clock) -> Self {
        Self {
            invoker,
            content_writer: None,
            journal: None,
            ids,
            clock,
            sessions: None,
            client_sessions: None,
            snapshots: None,
            composition_tool_candidate_max_output_tokens:
                crate::config::DEFAULT_COMPOSITION_TOOL_CANDIDATE_MAX_OUTPUT_TOKENS,
        }
    }
    pub fn with_session_store(mut self, store: Arc<dyn SessionStore>) -> Self {
        self.sessions = Some(store);
        self
    }
    pub fn with_client_session_store(mut self, store: Arc<dyn ClientSessionStore>) -> Self {
        self.client_sessions = Some(store);
        self
    }
    pub fn with_snapshot_resolver(mut self, resolver: Arc<dyn SnapshotResolver>) -> Self {
        self.snapshots = Some(resolver);
        self
    }
    pub(crate) fn with_content_writer(mut self, writer: Arc<dyn content::ContentWriter>) -> Self {
        self.content_writer = Some(writer);
        self
    }
    pub(crate) fn with_composition_tool_candidate_max_output_tokens(mut self, limit: u32) -> Self {
        self.composition_tool_candidate_max_output_tokens = limit;
        self
    }
}
