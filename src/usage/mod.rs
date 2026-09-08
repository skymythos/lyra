//! Provider-native usage extraction, Platform usage-report wire types, and
//! JSONL backfill compatible with the Go gateway.
//!
//! This module deliberately does not calculate prices or normalize provider
//! token dialects. Platform remains the owner of billing and settlement.

mod outbox;

pub(crate) use outbox::{DurableUsageOutbox, OutboxError, PendingUsageReport};

use std::{
    error::Error,
    fs::{self, OpenOptions},
    io::{self, Write},
    path::{Path, PathBuf},
};

use serde::{Deserialize, Serialize};
use serde_json::{Map, Value};
use thiserror::Error;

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

impl ToolExecution {
    #[must_use]
    pub(crate) fn succeeded(
        sequence: u32,
        started_at: String,
        duration_ms: u64,
        result_count: usize,
    ) -> Self {
        Self {
            sequence,
            status: ToolExecutionStatus::Succeeded,
            started_at,
            duration_ms,
            result_count: Some(u32::try_from(result_count).unwrap_or(u32::MAX)),
            error_code: String::new(),
        }
    }

    #[must_use]
    pub(crate) fn failed(
        sequence: u32,
        started_at: String,
        duration_ms: u64,
        attempted: bool,
        error_code: &str,
    ) -> Self {
        Self {
            sequence,
            status: if attempted {
                ToolExecutionStatus::Failed
            } else {
                ToolExecutionStatus::Skipped
            },
            started_at,
            duration_ms,
            result_count: None,
            error_code: error_code.into(),
        }
    }
}

impl ToolFacts {
    #[must_use]
    pub(crate) fn web_search(model_call_count: usize) -> Self {
        Self {
            version: 1,
            entries: vec![ToolFact {
                tool_type: "web_search".into(),
                model_call_count: u32::try_from(model_call_count).unwrap_or(u32::MAX),
                provider_attempts: Vec::new(),
                executions: Vec::new(),
            }],
        }
    }

    pub(crate) fn record_web_search_execution(
        &mut self,
        provider: Option<&str>,
        attempted: bool,
        usage: Option<&Map<String, Value>>,
        execution: ToolExecution,
    ) {
        self.version = 2;
        let fact = &mut self.entries[0];
        if let Some(provider) = provider.filter(|_| attempted) {
            let attempts = if let Some(index) = fact
                .provider_attempts
                .iter()
                .position(|attempts| attempts.provider == provider)
            {
                &mut fact.provider_attempts[index]
            } else {
                fact.provider_attempts.push(ToolProviderAttempts {
                    provider: provider.into(),
                    attempted_count: 0,
                    succeeded_count: 0,
                    provider_usage: Vec::new(),
                });
                fact.provider_attempts
                    .last_mut()
                    .expect("attempt was inserted")
            };
            attempts.attempted_count = attempts.attempted_count.saturating_add(1);
            if let Some(usage) = usage {
                attempts.succeeded_count = attempts.succeeded_count.saturating_add(1);
                if !usage.is_empty() {
                    attempts.provider_usage.push(usage.clone());
                }
            }
        }
        fact.executions.push(execution);
    }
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

impl UsageReport {
    /// Repairs reports written by the early Rust canary, which grouped all
    /// client errors as `http_4xx`. Platform requires an exact 3xx/4xx code;
    /// the original code is already unavailable, and 400 is the conservative
    /// non-success value used only to make the durable record replayable.
    pub(crate) fn normalize_legacy_backfill_status(&mut self) {
        if self.status == "http_4xx" {
            self.status = "http_400".into();
        }
    }
}

/// Result of parsing a response body or the accumulated SSE data frames.
#[derive(Clone, Debug, Default, PartialEq)]
pub struct ParseResult {
    pub family: Family,
    pub usage: Map<String, Value>,
    pub response_model: String,
}

/// Maps a gateway-facing request path to the corresponding provider dialect.
#[must_use]
pub fn detect_family(path: &str) -> Family {
    let path = path.trim();
    match path {
        "/v1/messages" => Family::Anthropic,
        "/v1/chat/completions" | "/v1/responses" | "/v1/embeddings" => Family::OpenAi,
        _ if path.starts_with("/v1beta/")
            || path.starts_with("/v1alpha/")
            || path.starts_with("/upload/v1/")
            || path.starts_with("/upload/v1beta/")
            || path.starts_with("/upload/v1alpha/") =>
        {
            Family::Gemini
        }
        _ if path.starts_with("/v1/models/")
            && !path.trim_start_matches("/v1/models/").is_empty() =>
        {
            Family::Gemini
        }
        _ => Family::Unknown,
    }
}

/// Whether a Gemini request path denotes its streaming RPC.
#[must_use]
pub fn is_streaming_by_path(path: &str) -> bool {
    path.ends_with(":streamGenerateContent")
}

/// Determines streaming from the client request contract, even if its
/// upstream response later becomes a non-SSE error body.
#[must_use]
pub fn is_stream_request(family: Family, path: &str, body: &[u8]) -> bool {
    if family == Family::Gemini {
        return is_streaming_by_path(path);
    }
    if !matches!(family, Family::OpenAi | Family::Anthropic) {
        return false;
    }
    serde_json::from_slice::<Value>(body)
        .ok()
        .and_then(|value| value.get("stream").and_then(Value::as_bool))
        .unwrap_or(false)
}

/// Parses a complete non-streaming body, retaining only usage names valid for
/// its family and preserving their native nested shape.
#[must_use]
pub fn parse_body(family: Family, body: &[u8]) -> ParseResult {
    let mut result = ParseResult {
        family,
        ..ParseResult::default()
    };
    if body.iter().all(u8::is_ascii_whitespace) {
        return result;
    }
    if let Ok(value) = serde_json::from_slice(body) {
        walk_usage(&value, family, &mut result);
    }
    result
}

/// Folds one stripped SSE `data:` payload into a cumulative parse result.
/// Invalid JSON and `[DONE]` intentionally carry no usage information.
#[cfg(test)]
pub fn parse_sse_data(family: Family, payload: &[u8], result: &mut ParseResult) {
    if result.family == Family::Unknown {
        result.family = family;
    }
    let payload = trim_ascii(payload);
    if payload.is_empty() || payload == b"[DONE]" {
        return;
    }
    if let Ok(value) = serde_json::from_slice(payload) {
        walk_usage(&value, family, result);
    }
}

/// Extracts the requested model from a JSON request, using Gemini's model RPC
/// path when the request body does not repeat it.
#[must_use]
pub fn extract_model(family: Family, path: &str, body: &[u8]) -> String {
    let body_model = serde_json::from_slice::<Value>(body)
        .ok()
        .and_then(|value| {
            value
                .get("model")
                .and_then(Value::as_str)
                .map(str::trim)
                .filter(|model| !model.is_empty())
                .map(ToOwned::to_owned)
        });
    body_model.unwrap_or_else(|| {
        if family == Family::Gemini {
            model_from_gemini_path(path)
        } else {
            String::new()
        }
    })
}

/// Cheap byte/4 input estimate used only for local TPM admission. Encoded
/// media is excluded; Platform later reconciles against provider-native usage.
#[must_use]
pub fn estimate_input_tokens(body: &[u8]) -> i64 {
    if body.is_empty() {
        return 0;
    }
    let bytes = serde_json::from_slice::<Value>(body)
        .ok()
        .map_or(body.len(), |value| estimated_text_bytes(&value));
    i64::try_from(bytes.saturating_add(3) / 4).unwrap_or(i64::MAX)
}

/// Largest output budget declared in any supported provider dialect.
#[must_use]
pub fn estimate_output_budget(body: &[u8]) -> i64 {
    let Ok(value) = serde_json::from_slice::<Value>(body) else {
        return 0;
    };
    let mut candidates = vec![
        int_field(&value, "max_output_tokens"),
        int_field(&value, "maxOutputTokens"),
        int_field(&value, "max_completion_tokens"),
        int_field(&value, "max_tokens"),
    ];
    for container in ["generation_config", "generationConfig", "thinking"] {
        if let Some(value) = value.get(container) {
            for field in [
                "max_output_tokens",
                "maxOutputTokens",
                "max_tokens",
                "maxTokens",
                "budget_tokens",
                "budgetTokens",
            ] {
                candidates.push(int_field(value, field));
            }
        }
    }
    candidates.into_iter().max().unwrap_or(0).max(0)
}

fn estimated_text_bytes(value: &Value) -> usize {
    match value {
        Value::String(value) => {
            let normalized = value.trim().to_ascii_lowercase();
            if normalized.starts_with("data:") && normalized.contains(";base64,") {
                0
            } else {
                value.len()
            }
        }
        Value::Array(values) => values.iter().map(estimated_text_bytes).sum(),
        Value::Object(object) => {
            if object
                .get("type")
                .and_then(Value::as_str)
                .is_some_and(|kind| kind.trim().eq_ignore_ascii_case("base64"))
            {
                return 0;
            }
            object
                .iter()
                .filter(|(key, _)| {
                    !matches!(
                        key.to_ascii_lowercase().replace('_', "").as_str(),
                        "filedata" | "imagedata" | "imageurl" | "inlinedata"
                    )
                })
                .map(|(_, value)| estimated_text_bytes(value))
                .sum()
        }
        _ => 0,
    }
}

fn int_field(value: &Value, field: &str) -> i64 {
    value
        .get(field)
        .and_then(|value| {
            value
                .as_i64()
                .or_else(|| value.as_u64().and_then(|value| i64::try_from(value).ok()))
                .or_else(|| value.as_f64().map(|value| value as i64))
        })
        .unwrap_or(0)
}

fn model_from_gemini_path(path: &str) -> String {
    for marker in ["/models/", "/tunedModels/"] {
        let Some((_, tail)) = path.split_once(marker) else {
            continue;
        };
        let model = tail.split(['/', ':']).next().unwrap_or_default().trim();
        if !model.is_empty() {
            return model.to_owned();
        }
    }
    String::new()
}

fn walk_usage(value: &Value, family: Family, result: &mut ParseResult) {
    match value {
        Value::Object(object) => {
            if result.response_model.is_empty() {
                result.response_model = ["model", "modelVersion", "model_version"]
                    .into_iter()
                    .find_map(|key| object.get(key).and_then(Value::as_str))
                    .map(str::trim)
                    .filter(|model| !model.is_empty())
                    .unwrap_or_default()
                    .to_owned();
            }
            merge_usage_from_object(object, family, &mut result.usage);
            for child in object.values() {
                walk_usage(child, family, result);
            }
        }
        Value::Array(values) => {
            for child in values {
                walk_usage(child, family, result);
            }
        }
        _ => {}
    }
}

fn merge_usage_from_object(
    object: &Map<String, Value>,
    family: Family,
    destination: &mut Map<String, Value>,
) {
    let usage = match family {
        Family::Gemini => object
            .get("usageMetadata")
            .or_else(|| object.get("usage_metadata")),
        Family::Anthropic | Family::OpenAi | Family::Unknown => object.get("usage"),
    };
    if let Some(Value::Object(usage)) = usage {
        merge_native_usage(destination, usage);
    }
}

/// Deep-merges provider-native cumulative usage. Numeric values use the
/// greatest observed value, exactly like Go, while all other leaves are
/// replaced by the most recent value.
pub fn merge_native_usage(destination: &mut Map<String, Value>, source: &Map<String, Value>) {
    for (key, source_value) in source {
        match (destination.get_mut(key), source_value) {
            (Some(Value::Object(existing)), Value::Object(next)) => {
                merge_native_usage(existing, next)
            }
            (Some(existing), Value::Number(next)) => {
                if existing
                    .as_f64()
                    .zip(next.as_f64())
                    .is_none_or(|(current, candidate)| candidate > current)
                {
                    *existing = source_value.clone();
                }
            }
            _ => {
                destination.insert(key.clone(), source_value.clone());
            }
        }
    }
}

fn trim_ascii(bytes: &[u8]) -> &[u8] {
    let start = bytes
        .iter()
        .position(|byte| !byte.is_ascii_whitespace())
        .unwrap_or(bytes.len());
    let end = bytes
        .iter()
        .rposition(|byte| !byte.is_ascii_whitespace())
        .map_or(start, |index| index + 1);
    &bytes[start..end]
}

/// Synchronous port for reporting a queued JSON object. A Hyper-based uploader
/// belongs to the transport adapter; this core preserves every failed line.
pub trait UsageReportUploader {
    fn upload(&self, body: &[u8]) -> Result<(), Box<dyn Error + Send + Sync>>;

    fn upload_batch(&self, bodies: &[Vec<u8>]) -> Vec<bool> {
        bodies
            .iter()
            .map(|body| self.upload(body).is_ok())
            .collect()
    }
}

/// Compatibility JSONL queue rooted at Go's `USAGE_BACKFILL_DIR` path.
#[derive(Clone, Debug)]
pub struct BackfillQueue {
    directory: PathBuf,
}

#[derive(Debug, Error)]
pub enum BackfillError {
    #[error("backfill I/O failed: {0}")]
    Io(#[from] io::Error),
    #[error("usage report JSON serialization failed: {0}")]
    Json(#[from] serde_json::Error),
}

/// Facts from one file replay. Upload errors are deliberately represented as
/// retained records, not returned errors, because their report must survive.
#[derive(Clone, Copy, Debug, Default, Eq, PartialEq)]
pub struct ReplayResult {
    pub uploaded: usize,
    pub retained: usize,
}

impl BackfillQueue {
    #[must_use]
    pub fn new(directory: impl Into<PathBuf>) -> Self {
        Self {
            directory: directory.into(),
        }
    }

    #[must_use]
    pub fn directory(&self) -> &Path {
        &self.directory
    }

    /// Test fixture helper for creating Go-compatible legacy JSONL input.
    #[cfg(test)]
    pub fn append_json_at(&self, utc_day: &str, body: &[u8]) -> Result<(), BackfillError> {
        if !is_daily_filename(utc_day) {
            return Err(BackfillError::Io(io::Error::new(
                io::ErrorKind::InvalidInput,
                "backfill day must be YYYY-MM-DD",
            )));
        }
        fs::create_dir_all(&self.directory)?;
        let path = self.directory.join(format!("{utc_day}.jsonl"));
        append_line(&path, body)
    }

    /// Replays every normal `.jsonl` file. Before that, it recovers a `.tmp`
    /// left by a process death after Go-compatible rename, so a report is not
    /// silently abandoned between sweeps.
    #[cfg(test)]
    pub fn replay_once<U: UsageReportUploader>(
        &self,
        uploader: &U,
    ) -> Result<ReplayResult, BackfillError> {
        self.replay_once_batched(uploader, 1, usize::MAX)
    }

    pub fn replay_once_batched<U: UsageReportUploader>(
        &self,
        uploader: &U,
        batch_size: usize,
        batch_max_bytes: usize,
    ) -> Result<ReplayResult, BackfillError> {
        if !self.directory.exists() {
            return Ok(ReplayResult::default());
        }
        self.recover_temps()?;
        let mut total = ReplayResult::default();
        for entry in fs::read_dir(&self.directory)? {
            let entry = entry?;
            if entry.file_type()?.is_file() && is_jsonl(&entry.file_name()) {
                let result =
                    self.replay_file_batched(&entry.path(), uploader, batch_size, batch_max_bytes)?;
                total.uploaded += result.uploaded;
                total.retained += result.retained;
            }
        }
        Ok(total)
    }

    /// Performs Go's replay transaction: atomically rename `*.jsonl` to
    /// `*.jsonl.tmp`, upload each nonblank line, then append only failures to
    /// a fresh `*.jsonl`. Failed uploads never become a returned error.
    fn replay_file_batched<U: UsageReportUploader>(
        &self,
        path: &Path,
        uploader: &U,
        batch_size: usize,
        batch_max_bytes: usize,
    ) -> Result<ReplayResult, BackfillError> {
        if !is_jsonl_path(path) {
            return Err(BackfillError::Io(io::Error::new(
                io::ErrorKind::InvalidInput,
                "backfill replay requires a .jsonl file",
            )));
        }
        let temp = temp_path(path);
        match fs::rename(path, &temp) {
            Ok(()) => {}
            Err(error) if error.kind() == io::ErrorKind::NotFound => {
                return Ok(ReplayResult::default());
            }
            Err(error) => return Err(error.into()),
        }

        let data = match fs::read(&temp) {
            Ok(data) => data,
            Err(error) => {
                self.restore_temp(&temp, path)?;
                return Err(error.into());
            }
        };
        let mut reports = Vec::new();
        for line in data.split(|byte| *byte == b'\n') {
            if trim_ascii(line).is_empty() {
                continue;
            }
            reports.push(line.to_vec());
        }
        let mut result = ReplayResult::default();
        let mut leftovers = Vec::new();
        let batch_size = batch_size.max(1);
        let batch_max_bytes = batch_max_bytes.max(1);
        while !reports.is_empty() {
            let mut count = 0;
            let mut bytes = 0usize;
            while count < reports.len() && count < batch_size {
                let next = reports[count].len();
                if count > 0 && bytes.saturating_add(next) > batch_max_bytes {
                    break;
                }
                bytes = bytes.saturating_add(next);
                count += 1;
            }
            let batch: Vec<_> = reports.drain(..count).collect();
            let outcomes = uploader.upload_batch(&batch);
            if outcomes.len() != batch.len() {
                leftovers.extend(batch);
                continue;
            }
            for (line, uploaded) in batch.into_iter().zip(outcomes) {
                if uploaded {
                    result.uploaded += 1;
                } else {
                    leftovers.push(line);
                }
            }
        }
        result.retained = leftovers.len();
        if !leftovers.is_empty() {
            // Keep the temp file until every leftover has been made durable in
            // the normal queue. A later recovery may duplicate an already
            // appended idempotent report, but it cannot lose one.
            let mut output = OpenOptions::new().create(true).append(true).open(path)?;
            for line in leftovers {
                if let Err(error) = output
                    .write_all(&line)
                    .and_then(|()| output.write_all(b"\n"))
                {
                    return Err(error.into());
                }
            }
            output.flush()?;
        }
        fs::remove_file(temp)?;
        Ok(result)
    }

    fn recover_temps(&self) -> Result<(), BackfillError> {
        for entry in fs::read_dir(&self.directory)? {
            let entry = entry?;
            let temp = entry.path();
            if !entry.file_type()?.is_file() {
                continue;
            }
            let original = if is_temp_jsonl_path(&temp) {
                original_path(&temp).expect("validated .jsonl.tmp path")
            } else if let Some(original) = go_replay_original_path(&temp) {
                original
            } else {
                continue;
            };
            self.restore_temp(&temp, &original)?;
        }
        Ok(())
    }

    fn restore_temp(&self, temp: &Path, original: &Path) -> Result<(), BackfillError> {
        if !original.exists() {
            fs::rename(temp, original)?;
            return Ok(());
        }
        let temp_data = fs::read(temp)?;
        let mut original_file = OpenOptions::new().append(true).open(original)?;
        original_file.write_all(&temp_data)?;
        original_file.flush()?;
        fs::remove_file(temp)?;
        Ok(())
    }
}

#[cfg(test)]
fn append_line(path: &Path, body: &[u8]) -> Result<(), BackfillError> {
    let mut file = OpenOptions::new().create(true).append(true).open(path)?;
    file.write_all(body)?;
    file.write_all(b"\n")?;
    file.flush()?;
    Ok(())
}

#[cfg(test)]
fn is_daily_filename(day: &str) -> bool {
    day.len() == 10
        && day.as_bytes().get(4) == Some(&b'-')
        && day.as_bytes().get(7) == Some(&b'-')
        && day
            .bytes()
            .enumerate()
            .all(|(index, byte)| matches!(index, 4 | 7) || byte.is_ascii_digit())
}

fn is_jsonl(name: &std::ffi::OsStr) -> bool {
    name.to_str().is_some_and(|name| name.ends_with(".jsonl"))
}

fn is_jsonl_path(path: &Path) -> bool {
    path.file_name().is_some_and(is_jsonl)
}

fn temp_path(path: &Path) -> PathBuf {
    let nonce = std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map_or(0, |duration| duration.as_nanos());
    PathBuf::from(format!("{}.replay-{nonce}", path.display()))
}

fn is_temp_jsonl_path(path: &Path) -> bool {
    path.file_name()
        .and_then(std::ffi::OsStr::to_str)
        .is_some_and(|name| name.ends_with(".jsonl.tmp"))
}

fn original_path(temp: &Path) -> Option<PathBuf> {
    let value = temp.to_str()?.strip_suffix(".tmp")?;
    Some(PathBuf::from(value))
}

fn go_replay_original_path(path: &Path) -> Option<PathBuf> {
    let name = path.file_name()?.to_str()?;
    let marker = name.find(".jsonl.replay-")?;
    let original = &name[..marker + ".jsonl".len()];
    Some(path.with_file_name(original))
}

#[cfg(test)]
mod tests {
    use std::{cell::RefCell, io, rc::Rc};

    use super::*;

    #[test]
    fn legacy_grouped_client_error_is_replayable_as_non_success() {
        let mut report = UsageReport {
            status: "http_4xx".into(),
            ..UsageReport::default()
        };

        report.normalize_legacy_backfill_status();

        assert_eq!(report.status, "http_400");
    }
    use tempfile::tempdir;

    #[test]
    fn usage_report_wire_matches_go_omission_rules() {
        let report = UsageReport {
            apikey_id: 42,
            request_id: "req-0007".into(),
            ts: "2026-08-16T21:34:56.123456789Z".into(),
            model: "gpt-5.5".into(),
            is_stream: false,
            status: "success".into(),
            token_detail: TokenDetail {
                family: Family::OpenAi,
                usage: serde_json::json!({"input_tokens": 4})
                    .as_object()
                    .unwrap()
                    .clone(),
            },
            ..UsageReport::default()
        };
        let value = serde_json::to_value(report).unwrap();
        assert_eq!(value["apikey_id"], 42);
        assert_eq!(value["is_stream"], false);
        assert_eq!(value["ts"], "2026-08-16T21:34:56.123456789Z");
        assert!(value.get("upstream_request_id").is_none());
        assert!(value.get("first_token_latency_ms").is_none());
        assert_eq!(value["token_detail"]["family"], "openai");
        assert!(value.get("tool_facts").is_none());
    }

    #[test]
    fn tool_facts_preserve_call_attempt_success_and_native_usage() {
        let mut facts = ToolFacts::web_search(3);
        let aliyun_usage = serde_json::json!({"costCredits": 2.5})
            .as_object()
            .unwrap()
            .clone();
        facts.record_web_search_execution(
            Some("aliyun_websearch"),
            true,
            Some(&aliyun_usage),
            ToolExecution::succeeded(1, "2026-08-30T02:00:00.000Z".into(), 120, 5),
        );
        facts.record_web_search_execution(
            Some("aliyun_websearch"),
            true,
            Some(&Map::new()),
            ToolExecution::succeeded(2, "2026-08-30T02:00:00.120Z".into(), 90, 0),
        );
        facts.record_web_search_execution(
            Some("aliyun_websearch"),
            true,
            None,
            ToolExecution::failed(
                3,
                "2026-08-30T02:00:00.210Z".into(),
                80,
                true,
                "provider_error",
            ),
        );

        let value = serde_json::to_value(UsageReport {
            tool_facts: Some(facts),
            ..UsageReport::default()
        })
        .unwrap();

        let fact = &value["tool_facts"]["entries"][0];
        assert_eq!(value["tool_facts"]["version"], 2);
        assert_eq!(fact["tool_type"], "web_search");
        assert_eq!(fact["model_call_count"], 3);
        assert_eq!(fact["provider_attempts"][0]["provider"], "aliyun_websearch");
        assert_eq!(fact["provider_attempts"][0]["attempted_count"], 3);
        assert_eq!(fact["provider_attempts"][0]["succeeded_count"], 2);
        assert_eq!(
            fact["provider_attempts"][0]["provider_usage"][0]["costCredits"],
            2.5
        );
        assert_eq!(
            fact["provider_attempts"][0]["provider_usage"]
                .as_array()
                .unwrap()
                .len(),
            1
        );
        assert_eq!(fact["executions"][0]["status"], "succeeded");
        assert_eq!(fact["executions"][0]["result_count"], 5);
        assert_eq!(fact["executions"][1]["result_count"], 0);
        assert_eq!(fact["executions"][2]["status"], "failed");
        assert_eq!(fact["executions"][2]["error_code"], "provider_error");
        assert!(fact["executions"][0].get("provider").is_none());
        assert!(fact["executions"][0].get("query").is_none());
    }

    #[test]
    fn v3_usage_report_wire_separates_resource_delivery_and_deferred_billing() {
        let report = UsageReport {
            schema_version: 3,
            apikey_id: 42,
            request_id: "request-client-cancel".into(),
            model: "gpt-5.5".into(),
            is_stream: true,
            status: "success".into(),
            delivery_status: "cancelled_by_client".into(),
            ..UsageReport::default()
        };

        let value = serde_json::to_value(report).unwrap();
        assert_eq!(value["schema_version"], 3);
        assert_eq!(value["status"], "success");
        assert_eq!(value["delivery_status"], "cancelled_by_client");
    }

    #[test]
    fn legacy_usage_report_without_timestamp_remains_decodable_and_omitted() {
        let mut value = serde_json::to_value(UsageReport {
            apikey_id: 42,
            request_id: "legacy-request".into(),
            model: "gpt-5.5".into(),
            is_stream: false,
            status: "success".into(),
            token_detail: TokenDetail {
                family: Family::OpenAi,
                usage: Map::new(),
            },
            ..UsageReport::default()
        })
        .unwrap();
        value.as_object_mut().unwrap().remove("ts");

        let report: UsageReport = serde_json::from_value(value).unwrap();

        assert!(report.ts.is_empty());
        assert!(serde_json::to_value(report).unwrap().get("ts").is_none());
    }

    #[test]
    fn route_trace_wire_matches_go_field_names() {
        let trace = RouteTrace {
            version: 1,
            policy_id: "policy-a".into(),
            policy_name: "fallback".into(),
            policy_version: 2,
            fallback_mode: "same-family".into(),
            requested_model: "gpt-a".into(),
            final_model: "gpt-b".into(),
            model_rewritten: true,
            truncated: false,
            steps: vec![RouteTraceStep {
                sequence: 1,
                kind: "fallback".into(),
                outcome: "selected".into(),
                model: String::new(),
                reason_code: "quota".into(),
            }],
        };
        let value = serde_json::to_value(trace).unwrap();
        assert_eq!(value["policy_id"], "policy-a");
        assert_eq!(value["model_rewritten"], true);
        assert!(value["steps"][0].get("model").is_none());
        assert_eq!(value["steps"][0]["reason_code"], "quota");
    }

    #[test]
    fn parses_and_deep_merges_all_provider_dialects() {
        let mut anthropic = ParseResult::default();
        parse_sse_data(
            Family::Anthropic,
            br#"{"usage":{"input_tokens":10,"cache_creation":{"ephemeral_5m_input_tokens":2}}}"#,
            &mut anthropic,
        );
        parse_sse_data(
            Family::Anthropic,
            br#"{"usage":{"input_tokens":8,"cache_creation":{"ephemeral_1h_input_tokens":3}}}"#,
            &mut anthropic,
        );
        assert_eq!(anthropic.usage["input_tokens"], 10);
        assert_eq!(
            anthropic.usage["cache_creation"]["ephemeral_5m_input_tokens"],
            2
        );
        assert_eq!(
            anthropic.usage["cache_creation"]["ephemeral_1h_input_tokens"],
            3
        );

        let openai = parse_body(
            Family::OpenAi,
            br#"{"response":{"model":"gpt-5.5","usage":{"input_tokens":7,"input_tokens_details":{"cached_tokens":5}}}}"#,
        );
        assert_eq!(openai.response_model, "gpt-5.5");
        assert_eq!(openai.usage["input_tokens_details"]["cached_tokens"], 5);

        let gemini = parse_body(
            Family::Gemini,
            br#"{"modelVersion":"gemini-2.5","usageMetadata":{"promptTokenCount":3,"thoughtsTokenCount":2}}"#,
        );
        assert_eq!(gemini.response_model, "gemini-2.5");
        assert_eq!(gemini.usage["promptTokenCount"], 3);
        assert_eq!(gemini.usage["thoughtsTokenCount"], 2);
    }

    #[test]
    fn family_and_model_extraction_match_gateway_paths() {
        assert_eq!(detect_family(" /v1/messages "), Family::Anthropic);
        assert_eq!(detect_family("/v1/responses"), Family::OpenAi);
        assert_eq!(
            detect_family("/v1beta/models/gemini:generateContent"),
            Family::Gemini
        );
        assert!(is_stream_request(
            Family::Gemini,
            "/v1beta/models/gemini:streamGenerateContent",
            b"{}"
        ));
        assert_eq!(
            extract_model(
                Family::Gemini,
                "/v1/models/gemini-2.5-pro:generateContent",
                b"{}"
            ),
            "gemini-2.5-pro"
        );
    }

    #[derive(Clone, Default)]
    struct RecordingUploader {
        accepted: Rc<RefCell<Vec<Vec<u8>>>>,
        fail_on: Option<Vec<u8>>,
    }

    impl UsageReportUploader for RecordingUploader {
        fn upload(&self, body: &[u8]) -> Result<(), Box<dyn Error + Send + Sync>> {
            if self.fail_on.as_deref() == Some(body) {
                return Err(Box::new(io::Error::other("offline")));
            }
            self.accepted.borrow_mut().push(body.to_vec());
            Ok(())
        }
    }

    #[test]
    fn reads_go_legacy_jsonl_and_requeues_only_failed_lines() {
        let directory = tempdir().unwrap();
        let queue = BackfillQueue::new(directory.path());
        let path = directory.path().join("2026-08-15.jsonl");
        fs::write(
            &path,
            b"{\"request_id\":\"ok\"}\n{\"request_id\":\"retry\"}\n",
        )
        .unwrap();
        let uploader = RecordingUploader {
            fail_on: Some(br#"{"request_id":"retry"}"#.to_vec()),
            ..RecordingUploader::default()
        };

        let replay = queue.replay_once(&uploader).unwrap();
        assert_eq!(
            replay,
            ReplayResult {
                uploaded: 1,
                retained: 1
            }
        );
        assert_eq!(
            uploader.accepted.borrow().as_slice(),
            [br#"{"request_id":"ok"}"#.to_vec()]
        );
        assert_eq!(fs::read(&path).unwrap(), b"{\"request_id\":\"retry\"}\n");
        assert!(!path.with_extension("jsonl.tmp").exists());
    }

    #[test]
    fn recovers_tmp_left_by_interrupted_rename_before_replay() {
        let directory = tempdir().unwrap();
        let queue = BackfillQueue::new(directory.path());
        let temp = directory.path().join("2026-08-15.jsonl.tmp");
        fs::write(&temp, b"{\"request_id\":\"legacy\"}\n").unwrap();
        let uploader = RecordingUploader::default();

        assert_eq!(queue.replay_once(&uploader).unwrap().uploaded, 1);
        assert_eq!(
            uploader.accepted.borrow().as_slice(),
            [br#"{"request_id":"legacy"}"#.to_vec()]
        );
        assert!(!temp.exists());
    }

    #[test]
    fn recovers_go_replay_file_left_by_interrupted_batch_replay() {
        let directory = tempdir().unwrap();
        let queue = BackfillQueue::new(directory.path());
        let detached = directory.path().join("2026-08-15.jsonl.replay-12345");
        fs::write(&detached, b"{\"request_id\":\"detached\"}\n").unwrap();
        let uploader = RecordingUploader::default();

        assert_eq!(queue.replay_once(&uploader).unwrap().uploaded, 1);
        assert_eq!(
            uploader.accepted.borrow().as_slice(),
            [br#"{"request_id":"detached"}"#.to_vec()]
        );
        assert!(!detached.exists());
    }

    #[derive(Default)]
    struct BatchRecordingUploader {
        batches: RefCell<Vec<usize>>,
    }

    impl UsageReportUploader for BatchRecordingUploader {
        fn upload(&self, _body: &[u8]) -> Result<(), Box<dyn Error + Send + Sync>> {
            Ok(())
        }

        fn upload_batch(&self, bodies: &[Vec<u8>]) -> Vec<bool> {
            self.batches.borrow_mut().push(bodies.len());
            vec![true; bodies.len()]
        }
    }

    #[test]
    fn replays_backfill_through_bounded_batches() {
        let directory = tempdir().unwrap();
        let queue = BackfillQueue::new(directory.path());
        fs::write(
            directory.path().join("2026-08-15.jsonl"),
            b"{\"request_id\":\"one\"}\n{\"request_id\":\"two\"}\n{\"request_id\":\"three\"}\n",
        )
        .unwrap();
        let uploader = BatchRecordingUploader::default();

        assert_eq!(
            queue
                .replay_once_batched(&uploader, 2, 512 * 1024)
                .unwrap()
                .uploaded,
            3
        );
        assert_eq!(*uploader.batches.borrow(), vec![2, 1]);
    }

    #[test]
    fn appends_go_compatible_daily_jsonl() {
        let directory = tempdir().unwrap();
        let queue = BackfillQueue::new(directory.path());
        queue
            .append_json_at("2026-08-15", br#"{"request_id":"go-compatible"}"#)
            .unwrap();
        assert_eq!(
            fs::read(directory.path().join("2026-08-15.jsonl")).unwrap(),
            b"{\"request_id\":\"go-compatible\"}\n"
        );
    }
}
