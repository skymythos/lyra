use std::fmt;
/// Error categories support boundary mapping; upstream bodies do not enter public errors or lifecycle events.
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum EngineError {
    InvalidRequest,
    QuorumNotMet,
    AttemptBudgetExceeded,
    RequiredStageFailed,
    SearchFailed,
    SnapshotUnavailable,
    ModelOutputLimitMissing,
    SessionConflict,
    SessionParentUnavailable,
    SessionStoreUnavailable,
    Cancelled,
    DeadlineExceeded,
    RetryableInvocation { retryable: bool },
    Journal(String),
    Invocation(String),
    Internal(String),
}
impl EngineError {
    pub fn is_cancelled(&self) -> bool {
        matches!(self, Self::Cancelled | Self::DeadlineExceeded)
    }
    pub fn code(&self) -> &str {
        match self {
            Self::InvalidRequest => "invalid run request",
            Self::QuorumNotMet => "panel quorum not met",
            Self::AttemptBudgetExceeded => "attempt budget exceeded",
            Self::RequiredStageFailed => "required deliberation stage failed",
            Self::SearchFailed => "web search failed",
            Self::SnapshotUnavailable => "published snapshot unavailable",
            Self::ModelOutputLimitMissing => "model output limit missing",
            Self::SessionConflict => "session_conflict",
            Self::SessionParentUnavailable => "session_parent_unavailable",
            Self::SessionStoreUnavailable => "session_store_unavailable",
            Self::Cancelled => "context canceled",
            Self::DeadlineExceeded => "context deadline exceeded",
            Self::RetryableInvocation { .. } => "gateway_invocation_failed",
            Self::Journal(_) => "journal_record_failed",
            Self::Invocation(_) => "model_invocation_failed",
            Self::Internal(message) => message,
        }
    }
}
impl fmt::Display for EngineError {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(self.code())
    }
}
impl std::error::Error for EngineError {}
