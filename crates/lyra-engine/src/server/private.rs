//! Version gate for private executions; validate before creating a runtime request.
use super::wire::*;
use axum::http::HeaderMap;
use serde_json::{Value, json};

const REQUEST_KEYS: &[&str] = &[
    "provider_id",
    "public_protocol",
    "affinity",
    "native_request",
    "session",
    "client_session",
    "native_headers",
    "version",
    "parent_request_id",
    "execution_id",
    "input",
    "search_requested",
    "attempt_protocols",
    "snapshot_ref",
    "plan",
    "options",
];
const PLAN_KEYS: &[&str] = &[
    "mode",
    "candidate_models",
    "researcher_models",
    "panel_models",
    "analyst_model",
    "verifier_model",
    "synthesizer_model",
    "quorum",
    "budget",
    "search",
    "auto",
];
const SEARCH_KEYS: &[&str] = &[
    "version",
    "enabled",
    "require_evidence",
    "primary_panel_index",
    "primary_adapter",
    "replacement_panel_index",
    "replacement_adapter",
    "max_attempts",
    "attempt_timeout_ms",
    "researcher_adapters",
    "verifier_adapters",
    "researcher_search",
    "verifier_search",
];
pub(super) const AUTO_KEYS: &[&str] = &[
    "taxonomy_version",
    "expert_models",
    "finalizer_model",
    "routing_policy",
    "schema_version",
    "candidate_source",
    "candidate_snapshot_hash",
    "candidate_models",
    "router_model",
    "router_models",
    "api_protocol",
    "preset",
    "max_attempts",
    "soft_cost_target_usd",
    "hard_cost_cap_usd",
    "markup_percent",
    "minimum_fee_usd",
    "prompts",
];

pub(super) fn reserved_empty(auto: &Value) -> bool {
    number(auto, "taxonomy_version") == 0
        && array(auto, "expert_models").is_empty()
        && text(auto, "finalizer_model").is_empty()
}
pub(super) fn strict_auto(auto: &Value) -> bool {
    if auto.is_null() {
        return true;
    }
    if !keys(auto, AUTO_KEYS) {
        return false;
    }
    if let Some(candidates) = auto["candidate_models"].as_array() {
        let allowed = [
            "model",
            "description",
            "api_protocols",
            "modality_input",
            "modality_output",
            "capabilities",
            "context_window",
            "max_input_tokens",
            "max_output_tokens",
            "input_usd_per_1m",
            "output_usd_per_1m",
        ];
        if candidates.iter().any(|v| !keys(v, &allowed)) {
            return false;
        }
    }
    if !auto["routing_policy"].is_null()
        && !keys(
            &auto["routing_policy"],
            &[
                "version",
                "profile",
                "fallback_enabled",
                "session_affinity_enabled",
            ],
        )
    {
        return false;
    }
    let prompts = &auto["prompts"];
    if prompts.is_null() {
        return true;
    }
    keys(prompts, &["router"])
        && keys(
            &prompts["router"],
            &["id", "version", "content", "content_hash"],
        )
}
pub(super) fn strict_nested(value: &Value) -> bool {
    let plan = &value["plan"];
    let optional = |v: &Value, allowed: &[&str]| v.is_null() || keys(v, allowed);
    keys(value, REQUEST_KEYS)
        && keys(plan, PLAN_KEYS)
        && optional(&plan["search"], SEARCH_KEYS)
        && optional(&plan["budget"], &["max_attempts", "max_parallel_panels"])
        && strict_auto(&plan["auto"])
        && optional(
            &value["options"],
            &["max_output_tokens", "preset", "effort"],
        )
        && optional(
            &value["snapshot_ref"],
            &["composition_id", "version", "snapshot_hash"],
        )
        && optional(
            &value["session"],
            &["scope_id", "session_id", "turn_id", "parent_turn_id"],
        )
        && optional(
            &value["client_session"],
            &["version", "scope_id", "session_id"],
        )
}
fn search_version_valid(v: &Value) -> bool {
    let version = number(v, "version");
    let search = &v["plan"]["search"];
    let requested = v.get("search_requested").is_some_and(|v| !v.is_null());
    let protocols = v["attempt_protocols"].as_object().map_or(0, |v| v.len());
    if (flag(search, "enabled") && version == 1)
        || (version >= 5) != requested
        || (version >= 6) != (protocols > 0)
    {
        return false;
    }
    if text(&v["plan"], "mode") == "accuracy_research_v2" && version != 3 && version < 5 {
        return false;
    }
    if version < 5 {
        return array(search, "researcher_search").is_empty()
            && array(search, "verifier_search").is_empty();
    }
    !flag(search, "enabled")
        || number(search, "version") == 4
            && text(search, "primary_adapter").is_empty()
            && text(search, "replacement_adapter").is_empty()
            && array(search, "researcher_adapters").is_empty()
            && array(search, "verifier_adapters").is_empty()
}
fn native_version_valid(v: &Value) -> bool {
    let version = number(v, "version");
    let schema5 = number(&v["plan"]["auto"], "schema_version") == 5;
    let native = v.get("native_request").is_some();
    let affinity = v.get("affinity").is_some();
    let session = !v["session"].is_null();
    let client = !v["client_session"].is_null();
    let headers = v["native_headers"]
        .as_object()
        .is_some_and(|v| !v.is_empty());
    let protocol = text(v, "public_protocol");
    if version < 8 && (version == 7) != schema5
        || version < 7 && (native || session)
        || version == 7 && !protocol.is_empty()
    {
        return false;
    }
    if version != 8 && version != 9 && affinity || version < 9 && (client || headers) {
        return false;
    }
    if version == 8
        && ((!protocol.is_empty() || affinity) && !valid_protocol(protocol)
            || session
            || client
            || headers
            || native && !schema5)
    {
        return false;
    }
    version != 9
        || valid_protocol(protocol)
            && !session
            && !(affinity && client)
            && valid_native_headers(protocol, &v["native_headers"])
}
/// Accept only versions published by Go; reject unknown fields before model invocation and stream creation.
pub(super) fn prepare(mut value: Value, headers: &HeaderMap) -> Result<Value, &'static str> {
    if !strict_nested(&value)
        || !(1..=9).contains(&number(&value, "version"))
        || text(&value, "parent_request_id").is_empty()
        || !search_version_valid(&value)
        || !native_version_valid(&value)
    {
        return Err("invalid_request");
    }
    let mut output_version = 0;
    let output = header(headers, "x-lyra-output-version").trim();
    if !output.is_empty() {
        if output != "2"
            || number(&value, "version") != 8
            || text(&value["plan"], "mode") != "composition_v1"
            || !accepts_stream(header(headers, "accept"))
        {
            return Err("invalid_request");
        }
        output_version = 2;
    }
    if text(&value["plan"], "mode") == "auto_v1"
        && (number(&value["plan"]["auto"], "schema_version") != 5
            || !reserved_empty(&value["plan"]["auto"]))
    {
        return Err("invalid_request");
    }
    let version = number(&value, "version");
    value["execution_version"] = json!(version);
    value["delegation"] = json!(header(headers, "x-lyra-delegation"));
    value["max_output_tokens"] = value["options"]["max_output_tokens"].clone();
    if value["max_output_tokens"].is_null() {
        value["max_output_tokens"] = json!(0);
    }
    value["use_model_output_defaults"] = json!(version >= 8);
    value["output_version"] = json!(output_version);
    value["affinity"] = parse_affinity(&value["affinity"]);
    value["plan"]["composition_mode"] = json!(text(&value["plan"], "mode") == "composition_v1");
    if !value["snapshot_ref"].is_null() {
        value["snapshot"] = value["snapshot_ref"].clone();
        value["snapshot"]["hash"] = value["snapshot_ref"]["snapshot_hash"].clone();
    }
    if value["plan"]["auto"].is_object() {
        value["plan"]["auto"]["router_prompt"] =
            json!(text(&value["plan"]["auto"]["prompts"]["router"], "content"));
        if !text(&value["options"], "preset").is_empty() {
            value["plan"]["auto"]["preset"] = value["options"]["preset"].clone();
        }
    }
    Ok(value)
}
