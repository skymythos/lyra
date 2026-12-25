//! Orchestration domain objects; input and output bodies exist only in transient types, never Execution/Event.
use super::EngineError;
use chrono::{DateTime, Utc};
use serde::{Deserialize, Serialize};
use serde_json::Value;
use std::{collections::BTreeMap, sync::Arc};

pub type PlanMode = String;
pub const PLAN_MODE_AUTO_V1: &str = "auto_v1";
pub const PLAN_MODE_ACCURACY_RESEARCH_V2: &str = "accuracy_research_v2";
/// Source: Go AutoSchemaVersion, independent of the execution wire version.
pub const AUTO_SCHEMA_VERSION: i32 = 5;
pub type OutputObserver = Arc<dyn Fn(OutputDelta) -> Result<(), EngineError> + Send + Sync>;
pub type NativeOutputObserver =
    Arc<dyn Fn(NativeOutputDelta) -> Result<(), EngineError> + Send + Sync>;
pub type DeltaObserver = Arc<dyn Fn(ModelDelta) -> Result<(), EngineError> + Send + Sync>;
pub type NativeDeltaObserver = Arc<dyn Fn(Vec<u8>) -> Result<(), EngineError> + Send + Sync>;
/// Observe committed facts; an error only triggers context cancellation, without undoing the commit or replacing the Journal result.
pub type EventObserver = Arc<dyn Fn(Execution, Event) -> Result<(), EngineError> + Send + Sync>;
pub type IDGenerator = Arc<dyn Fn() -> Result<String, EngineError> + Send + Sync>;
pub type Clock = Arc<dyn Fn() -> DateTime<Utc> + Send + Sync>;

macro_rules! string_enum {
    ($name:ident { $default:ident $(,$variant:ident)* $(,)? }) => {
        #[derive(Clone, Copy, Debug, Default, PartialEq, Eq, PartialOrd, Ord, Serialize, Deserialize)]
        #[serde(rename_all = "snake_case")]
        pub enum $name { #[default] $default, $($variant),* }

    };
}
// as_str must use wire spelling so Rust enum casing does not leak into the protocol.
string_enum!(Status {
    Received,
    Planned,
    PanelsRunning,
    Routing,
    Analyzing,
    Synthesizing,
    Completed,
    Degraded,
    Cancelled,
    Failed
});
string_enum!(Role {
    Panel,
    Researcher,
    Analyst,
    Verifier,
    Synthesizer,
    Router,
    Answer
});
string_enum!(AttemptStatus {
    Running,
    Succeeded,
    Failed,
    Cancelled
});
impl std::fmt::Display for Role {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        let value = serde_json::to_value(self).map_err(|_| std::fmt::Error)?;
        f.write_str(value.as_str().ok_or(std::fmt::Error)?)
    }
}
impl Status {
    pub fn is_terminal(self) -> bool {
        matches!(
            self,
            Self::Completed | Self::Degraded | Self::Cancelled | Self::Failed
        )
    }
}

#[derive(Clone, Debug, Default, Serialize, Deserialize, PartialEq)]
#[serde(default)]
pub struct Usage {
    pub provider: String,
    pub native: Value,
}
#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct Citation {
    pub id: String,
    pub url: String,
    pub title: String,
    pub domain: String,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub excerpt: String,
    pub excerpt_observable: bool,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub claim: String,
    pub claim_observable: bool,
    pub provider: String,
    pub attempt_id: String,
    pub retrieved_at: DateTime<Utc>,
    pub tool_execution_id: String,
}
#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct Budget {
    pub max_attempts: usize,
    pub max_parallel_panels: usize,
}
#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct SearchPolicy {
    pub version: i32,
    pub enabled: bool,
    pub require_evidence: bool,
    pub primary_panel_index: usize,
    pub primary_adapter: String,
    pub replacement_panel_index: Option<usize>,
    pub replacement_adapter: String,
    pub max_attempts: usize,
    pub attempt_timeout_ms: u64,
    pub researcher_adapters: Vec<String>,
    pub verifier_adapters: Vec<String>,
    pub researcher_search: Vec<bool>,
    pub verifier_search: Vec<bool>,
}
#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct RolePrompts {
    pub researcher: String,
    pub verifier: String,
    pub synthesizer: String,
}
#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct Plan {
    pub mode: PlanMode,
    pub composition_mode: bool,
    pub candidate_models: Vec<String>,
    pub researcher_models: Vec<String>,
    pub panel_models: Vec<String>,
    pub analyst_model: String,
    pub verifier_model: String,
    pub verification_rounds: usize,
    pub synthesizer_model: String,
    pub quorum: usize,
    pub budget: Budget,
    pub search: SearchPolicy,
    pub prompts: RolePrompts,
    pub auto: Option<AutoPlan>,
}
/// Serialized field order matches the Platform/Go schema5 candidate hash; Option retains null/[].
#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct CandidateModel {
    pub model: String,
    pub description: String,
    pub api_protocols: Option<Vec<String>>,
    pub modality_input: Option<Vec<String>>,
    pub modality_output: Option<Vec<String>>,
    pub capabilities: Option<Vec<String>>,
    pub context_window: i64,
    pub max_input_tokens: i64,
    pub max_output_tokens: i64,
    pub input_usd_per_1m: String,
    pub output_usd_per_1m: String,
}
#[derive(Clone, Copy, Debug, Deserialize)]
pub(crate) struct AutoOfferLimits {
    pub(crate) max_input_tokens: i64,
    pub(crate) max_output_tokens: i64,
}
#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct RoutingPolicy {
    pub version: i32,
    pub profile: String,
    pub fallback_enabled: bool,
    pub session_affinity_enabled: bool,
}
#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct AutoPlan {
    pub routing_policy: Option<RoutingPolicy>,
    pub schema_version: i32,
    pub candidate_source: String,
    pub candidate_snapshot_hash: String,
    pub candidate_models: Vec<CandidateModel>,
    pub router_model: String,
    pub router_models: BTreeMap<String, String>,
    pub api_protocol: String,
    pub preset: String,
    pub router_prompt: String,
}
#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct DecisionMetadata {
    #[serde(skip_serializing_if = "is_zero")]
    pub policy_version: i32,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub task_type: String,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub difficulty: String,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub selection_reason: String,
    #[serde(skip_serializing_if = "is_false")]
    pub advisor_used: bool,
    #[serde(skip_serializing_if = "is_false")]
    pub fallback_used: bool,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub quality_source: String,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub latency_source: String,
}
#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct RunMetadata {
    #[serde(flatten)]
    pub decision: DecisionMetadata,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub selected_model: String,
    pub mode: String,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub preset: String,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub route: String,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub stop_reason: String,
}
#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct TaskFeatures {
    pub task_type: String,
    pub difficulty: String,
    pub continuity: String,
    pub preferred_capabilities: Vec<String>,
    pub uncertainty: String,
}
#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct Affinity {
    pub version: i32,
    pub mode: PlanMode,
    pub protocol: String,
    pub bindings: BTreeMap<String, String>,
}
#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct SnapshotRef {
    pub composition_id: String,
    pub version: i32,
    pub hash: String,
}
#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct SessionRef {
    pub scope_id: String,
    pub session_id: String,
    pub turn_id: String,
    pub parent_turn_id: String,
}
#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct SessionRecord {
    pub status: String,
    pub model: String,
    pub protocol: String,
    pub policy_version: i32,
    pub parent_turn_id: String,
}
#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct ClientSessionRef {
    pub version: i32,
    pub scope_id: String,
    pub session_id: String,
}
#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct ClientSessionRecord {
    pub status: String,
    pub model: String,
    pub protocol: String,
    pub mode: PlanMode,
    pub affinity: Option<Affinity>,
}
#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct Attempt {
    pub id: String,
    pub role: Role,
    pub model: String,
    pub status: AttemptStatus,
    pub search_requested: bool,
    pub usage: Usage,
    pub error_code: String,
    pub started_at: DateTime<Utc>,
    pub ended_at: DateTime<Utc>,
}
#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct Execution {
    pub id: String,
    pub status: Status,
    pub created_at: DateTime<Utc>,
    pub updated_at: DateTime<Utc>,
    pub attempts: Vec<Attempt>,
    #[serde(skip)]
    pub(crate) sequence: u64,
}
#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct DecisionInsight {
    #[serde(flatten)]
    pub decision: DecisionMetadata,
    pub phase: String,
    pub selected_model: String,
    pub route: String,
    pub reasons: Vec<String>,
}
#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct Event {
    pub execution_id: String,
    pub sequence: u64,
    #[serde(rename = "type")]
    pub event_type: String,
    pub status: Status,
    pub occurred_at: DateTime<Utc>,
    pub attempt_id: String,
    pub insight: Option<DecisionInsight>,
}
#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct ModelResponse {
    pub reasoning: String,
    pub output: String,
    pub usage: Usage,
    pub citations: Vec<Citation>,
    pub native_response: Value,
    pub native_stream_response: String,
    #[serde(skip)]
    pub has_native_tool_output: bool,
    #[serde(skip)]
    pub output_limit_reached: bool,
    /// Present when a Responses invocation ends with the protocol's incomplete terminal state.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub responses_incomplete_details: Option<Value>,
}
#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct ModelDelta {
    pub kind: String,
    pub delta: String,
}
#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct OutputDelta {
    pub version: i32,
    pub execution_id: String,
    pub attempt_id: String,
    pub role: Role,
    pub model: String,
    pub kind: String,
    pub delta: String,
}
#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct NativeOutputDelta {
    pub version: i32,
    pub execution_id: String,
    pub attempt_id: String,
    pub role: Role,
    pub model: String,
    pub protocol: String,
    pub data: String,
}
#[derive(Clone, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct RunRequest {
    pub execution_version: i32,
    pub provider_id: String,
    pub public_protocol: String,
    pub affinity: Option<Affinity>,
    pub native_request: Value,
    /// Raw UTF-8 length is only used for Go's conservative admission estimate; 0 means the caller did not provide it.
    #[serde(skip)]
    pub native_request_bytes: usize,
    /// Public plans use live offer projections as ranking hints. None preserves private schema5 admission.
    #[serde(skip)]
    pub(crate) auto_protocol_limits: Option<BTreeMap<String, Vec<AutoOfferLimits>>>,
    #[serde(skip)]
    pub(crate) tool_candidate_output_limits: BTreeMap<String, i64>,
    #[serde(skip)]
    pub(crate) capture_api_key_id: Option<u64>,
    #[serde(skip)]
    pub(crate) capture_original_request: Option<Arc<Value>>,
    pub session: Option<SessionRef>,
    pub client_session: Option<ClientSessionRef>,
    pub native_headers: BTreeMap<String, String>,
    #[serde(skip)]
    pub on_output: Option<OutputObserver>,
    pub member_output: bool,
    #[serde(skip)]
    pub on_native_output: Option<NativeOutputObserver>,
    pub output_version: i32,
    pub max_output_tokens: i64,
    pub use_model_output_defaults: bool,
    pub execution_id: String,
    pub parent_request_id: String,
    pub delegation: String,
    pub input: String,
    pub search_requested: Option<bool>,
    pub attempt_protocols: Option<BTreeMap<String, String>>,
    pub generated_text_protocols: BTreeMap<String, String>,
    pub snapshot: Option<SnapshotRef>,
    pub plan: Plan,
    #[serde(skip)]
    pub(crate) client_binding: ClientSessionRecord,
    #[serde(skip)]
    pub(crate) client_claimed: bool,
}
#[derive(Clone, Default)]
pub struct Invocation {
    pub provider_id: String,
    pub native_request: Value,
    pub native_headers: BTreeMap<String, String>,
    pub allow_native_tools: bool,
    pub on_native_delta: Option<NativeDeltaObserver>,
    pub max_output_tokens: i64,
    pub use_model_output_defaults: bool,
    pub non_reasoning_json: bool,
    pub require_live_output: bool,
    pub on_delta: Option<DeltaObserver>,
    pub execution_id: String,
    pub attempt_id: String,
    pub parent_request_id: String,
    pub delegation: String,
    pub role: Role,
    pub role_prompt: String,
    pub model: String,
    pub protocol: String,
    pub input: String,
    pub panel_outputs: Vec<String>,
    pub analysis: String,
    pub search: bool,
    pub citations: Vec<Citation>,
    pub instruction: String,
    #[doc(hidden)]
    pub content_capture: Option<Arc<super::InvocationContent>>,
}
#[derive(Clone, Debug, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct RunResult {
    pub reasoning: String,
    pub execution: Execution,
    pub output: String,
    pub citations: Vec<Citation>,
    pub metadata: RunMetadata,
    pub affinity: Option<Affinity>,
    pub native_response: Value,
    pub native_stream_response: String,
    /// Present when a Responses invocation ends with the protocol's incomplete terminal state.
    #[serde(skip_serializing_if = "Option::is_none")]
    pub responses_incomplete_details: Option<Value>,
}
#[derive(Clone, Debug, Default)]
pub struct RunOutcome {
    pub result: RunResult,
    pub error: Option<EngineError>,
}
#[derive(Clone, Debug, Default)]
pub struct InvocationOutcome {
    pub response: ModelResponse,
    pub error: Option<EngineError>,
}

impl Status {
    pub fn as_str(&self) -> &'static str {
        match self {
            Self::Received => "received",
            Self::Planned => "planned",
            Self::PanelsRunning => "panels_running",
            Self::Routing => "routing",
            Self::Analyzing => "analyzing",
            Self::Synthesizing => "synthesizing",
            Self::Completed => "completed",
            Self::Degraded => "degraded",
            Self::Cancelled => "cancelled",
            Self::Failed => "failed",
        }
    }
}

impl Role {
    pub fn as_str(&self) -> &'static str {
        match self {
            Self::Panel => "panel",
            Self::Researcher => "researcher",
            Self::Analyst => "analyst",
            Self::Verifier => "verifier",
            Self::Synthesizer => "synthesizer",
            Self::Router => "router",
            Self::Answer => "answer",
        }
    }
}

impl AttemptStatus {
    pub fn as_str(&self) -> &'static str {
        match self {
            Self::Running => "running",
            Self::Succeeded => "succeeded",
            Self::Failed => "failed",
            Self::Cancelled => "cancelled",
        }
    }
}

fn is_zero(value: &i32) -> bool {
    *value == 0
}
fn is_false(value: &bool) -> bool {
    !*value
}
