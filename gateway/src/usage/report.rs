//! Shared usage-report wire contract for delivery and offline migration.
//! Keep validation identical while migration preserves the original encoded bytes.

use serde::{Deserialize, Serialize};
use serde_json::{Map, Value};

/// Provider dialect carried with raw usage instead of a gateway-normalized
/// token schema.
#[derive(Clone, Copy, Debug, Default, Deserialize, Eq, PartialEq, Serialize)]
pub enum Family {
    #[serde(rename = "anthropic")]
    Anthropic,
    #[serde(rename = "openai")]
    OpenAi,
    #[serde(rename = "gemini")]
    Gemini,
    #[serde(rename = "typesafe")]
    TypeSafe,
    #[default]
    #[serde(rename = "")]
    Unknown,
}

/// Native token usage payload sent to Platform.
#[derive(Clone, Debug, Default, Deserialize, PartialEq, Serialize)]
pub struct TokenDetail {
    pub family: Family,
    #[serde(default)]
    pub usage: Map<String, Value>,
}

/// A bounded, credential-free record of routing policy work for one request.
#[derive(Clone, Debug, Default, Deserialize, Eq, PartialEq, Serialize)]
pub struct RouteTrace {
    pub version: i64,
    pub policy_id: String,
    pub policy_name: String,
    pub policy_version: i64,
    pub fallback_mode: String,
    pub requested_model: String,
    pub final_model: String,
    pub model_rewritten: bool,
    pub truncated: bool,
    pub steps: Vec<RouteTraceStep>,
}

/// One closed-enum routing decision. The gateway never includes body,
/// authorization, or upstream URL data in a route trace.
#[derive(Clone, Debug, Default, Deserialize, Eq, PartialEq, Serialize)]
pub struct RouteTraceStep {
    pub sequence: i64,
    pub kind: String,
    pub outcome: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub model: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub reason_code: String,
}

/// Bounded raw facts for tools executed by Gateway during one logical request.
/// The payload intentionally excludes tool arguments, results, credentials,
/// pricing, and any inferred billing amount.
#[derive(Clone, Debug, Deserialize, Eq, PartialEq, Serialize)]
pub struct ToolFacts {
    pub version: i64,
    pub entries: Vec<ToolFact>,
}

/// Aggregate for one canonical tool type. `model_call_count` counts calls
/// emitted by the model even when no external provider request was made.
#[derive(Clone, Debug, Deserialize, Eq, PartialEq, Serialize)]
pub struct ToolFact {
    pub tool_type: String,
    pub model_call_count: u32,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub provider_attempts: Vec<ToolProviderAttempts>,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub executions: Vec<ToolExecution>,
}

/// Provider attempts and provider-native numeric usage for one tool type.
#[derive(Clone, Debug, Deserialize, Eq, PartialEq, Serialize)]
pub struct ToolProviderAttempts {
    pub provider: String,
    pub attempted_count: u32,
    pub succeeded_count: u32,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub provider_usage: Vec<Map<String, Value>>,
}

/// One privacy-safe managed-tool execution. It deliberately excludes the
/// provider, query, results, request/response bodies, credentials, and price.
#[derive(Clone, Debug, Deserialize, Eq, PartialEq, Serialize)]
pub struct ToolExecution {
    pub sequence: u32,
    pub status: ToolExecutionStatus,
    pub started_at: String,
    pub duration_ms: u64,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub result_count: Option<u32>,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub error_code: String,
}

#[derive(Clone, Copy, Debug, Deserialize, Eq, PartialEq, Serialize)]
#[serde(rename_all = "snake_case")]
pub enum ToolExecutionStatus {
    Succeeded,
    Failed,
    Skipped,
}

/// Exact POST body for Platform's `gateway/usage/report` endpoint.
///
/// The field names and omission rules intentionally match Go's `usage.Report`.
#[derive(Clone, Debug, Default, Deserialize, PartialEq, Serialize)]
pub struct UsageReport {
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub supply_reservation_id: String,
    #[serde(default, skip_serializing_if = "is_zero")]
    pub schema_version: i64,
    pub apikey_id: i64,
    pub request_id: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub lyra_execution_id: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub lyra_parent_request_id: String,
    /// UTC request-start instant. Empty is retained only when replaying legacy
    /// durable records created before this field existed.
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub ts: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub upstream_request_id: String,
    pub model: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub response_model: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub client_ip: String,
    /// This must not be skipped when false; Platform's Go decoder expects an
    /// explicit non-streaming value too.
    pub is_stream: bool,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub request_path: String,
    pub latency_ms: i64,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub first_token_latency_ms: Option<i64>,
    pub status: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub delivery_status: String,
    pub token_detail: TokenDetail,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub route_trace: Option<RouteTrace>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub quota_detail: Option<QuotaDetail>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub tool_facts: Option<ToolFacts>,
}

/// Bounded, customer-explainable context for a terminal local quota 429.
#[derive(Clone, Debug, Default, Deserialize, Eq, PartialEq, Serialize)]
pub struct QuotaDetail {
    pub version: i64,
    pub code: String,
    pub reason: String,
    pub scope: String,
    pub dimension: String,
    pub requested: i64,
    pub retry_after_seconds: i64,
    pub generation: i64,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub source: String,
    #[serde(default, skip_serializing_if = "is_zero")]
    pub snapshot_at_ms: i64,
    pub total_limit: i64,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub current_usage: Option<i64>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub observed_usage: Option<i64>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub available: Option<i64>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub reserved: Option<i64>,
}

fn is_zero(value: &i64) -> bool {
    *value == 0
}
