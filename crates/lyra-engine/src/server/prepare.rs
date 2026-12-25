//! Pre-execution projection of Gateway trust context and public product requests.
use super::{affinity, definitions, input, wire::*};
use crate::engine::content::fits_content_bytes;
use axum::http::HeaderMap;
use base64::{Engine as _, engine::general_purpose::URL_SAFE_NO_PAD};
use serde_json::{Value, json};
use std::{collections::BTreeSet, sync::Arc, time::Duration};
const CONTEXT_KEYS: &[&str] = &[
    "version",
    "provider_id",
    "request_id",
    "api_key_id",
    "workspace_id",
    "client_ip",
    "authorized_models",
    "model_protocols",
    "model_metadata",
    "max_output_tokens",
    "configuration",
    "delegation",
    "affinity_key",
    "preview",
    "preview_attempted",
];
const CONFIG_KEYS: &[&str] = &[
    "lyra_enabled",
    "lyra_enabled_present",
    "lyra_models_raw",
    "lyra_policy_raw",
    "lyra_web_search_enabled",
    "lyra_web_search_enabled_present",
    "lyra_web_search_policy_version",
    "lyra_web_search_max_attempts",
];
/// Go defaults: public execution 270 seconds, research 600 seconds, and each search attempt 240 seconds.
const DEFAULT_TIMEOUT: Duration = Duration::from_secs(270);
const RESEARCH_TIMEOUT: Duration = Duration::from_secs(600);
const SEARCH_TIMEOUT_MS: u64 = 240_000;
pub(super) struct Prepared {
    pub started: std::time::Instant,
    pub run: crate::engine::RunRequest,
    pub model: String,
    pub preset: String,
    pub definition_model: String,
    pub version: i64,
    pub stream: bool,
    pub affinity: Option<affinity::Affinity>,
    pub preview: bool,
    pub effort: String,
    pub markup: String,
    pub minimum: String,
    pub timeout: Duration,
}
pub(super) fn decode_context(raw: &str) -> Result<Value, &'static str> {
    if raw.is_empty() || raw.len() > CONTEXT_BYTES {
        return Err("size");
    }
    let bytes = URL_SAFE_NO_PAD.decode(raw).map_err(|_| "encoding")?;
    decode_context_json(&bytes)
}

pub(super) fn decode_context_json(bytes: &[u8]) -> Result<Value, &'static str> {
    if bytes.is_empty() || bytes.len() > CONTEXT_BYTES {
        return Err("size");
    }
    let mut value: Value = super::strict_json::parse(bytes).map_err(|_| "encoding")?;
    preserve_definition_bytes(bytes, &mut value)?;
    if !keys(&value, CONTEXT_KEYS)
        || !keys(&value["configuration"], CONFIG_KEYS)
        || number(&value, "version") != 1
        || value["api_key_id"].as_u64().unwrap_or_default() == 0
        || number(&value, "max_output_tokens") < 0
    {
        return Err("contract");
    }
    for (key, max) in [
        ("provider_id", 256),
        ("request_id", 128),
        ("workspace_id", 256),
    ] {
        if text(&value, key).is_empty() || text(&value, key).len() > max {
            return Err("contract");
        }
    }
    if text(&value, "delegation").is_empty()
        || URL_SAFE_NO_PAD
            .decode(text(&value, "affinity_key"))
            .map_or(true, |v| v.len() != 32)
    {
        return Err("contract");
    }
    if !context_types(&value) {
        return Err("contract");
    }
    let models = array(&value, "authorized_models");
    if models.is_empty() || models.len() > 256 {
        return Err("models");
    }
    let mut seen = BTreeSet::new();
    for model in &models {
        let model = model.as_str().ok_or("models")?;
        if model.is_empty() || model.len() > 256 || !seen.insert(model) {
            return Err("models");
        }
    }
    for key in ["model_protocols", "model_metadata"] {
        if value[key].as_object().is_some_and(|v| v.len() > 256) {
            return Err("contract");
        }
    }
    if let Some(catalog) = value["model_protocols"].as_object() {
        for (model, protocols) in catalog {
            let protocols = protocols
                .as_array()
                .filter(|v| !v.is_empty() && v.len() <= 8)
                .ok_or("protocols")?;
            if !seen.contains(model.as_str())
                || protocols.iter().any(|v| {
                    v.as_str()
                        .is_none_or(|v| !super::supports_context_protocol(v))
                })
            {
                return Err("protocols");
            }
        }
    }
    Ok(value)
}
fn product_effort(root: &Value) -> Result<String, &'static str> {
    let ext = &root["lyra"];
    // Member calls reserve and settle independently. Reject an explicit parent
    // cap before execution until a shared reservation can enforce it.
    if ext.get("hard_cost_cap_usd").is_some() {
        return Err("lyra_cost_cap_unsupported");
    }
    if !ext["effort"].is_null() && !ext["effort"].is_string() {
        return Err("lyra");
    }
    let effort = match text(ext, "effort") {
        "" => "medium",
        v => v,
    };
    if !["low", "medium", "high"].contains(&effort) {
        return Err("effort");
    }
    Ok(effort.into())
}
fn effective_model<'a>(model: &'a str, preset: &str) -> &'a str {
    if model != "apigo/lyra-auto" {
        return model;
    }
    match preset {
        "quality" => "apigo/lyra-quality",
        "budget" => "apigo/lyra-budget",
        "fast" => "apigo/lyra-fast",
        _ => model,
    }
}
fn definition(
    root: &Value,
    context: &Value,
    model: &str,
    selected: &str,
) -> Result<Value, &'static str> {
    let authorized = array(context, "authorized_models");
    // The original catalog must remain valid and parseable even when preview overrides the current model.
    let selected = definitions::selected(
        &context["configuration"]["lyra_models_raw"],
        selected,
        &authorized,
    )?;
    if !flag(context, "preview_attempted") {
        return Ok(selected);
    }
    let preview = &context["preview"];
    if !keys(preview, &["model_id", "definition"])
        || text(preview, "model_id") != model
        || !definitions::validate(&preview["definition"], &authorized)
    {
        return Err("preview");
    }
    let _ = root;
    Ok(preview["definition"].clone())
}
pub(super) fn prepare(
    path: &str,
    headers: &HeaderMap,
    context: &Value,
    mut root: Value,
    capture_enabled: bool,
) -> Result<Prepared, &'static str> {
    let model = text(&root, "model").to_owned();
    let protocol = protocol(path);
    if model.is_empty() || !flag(&context["configuration"], "lyra_enabled") {
        return Err("model");
    }
    let (input, preset) = input::normalize(&root, protocol)?;
    let effort = product_effort(&root)?;
    let definition_model = effective_model(&model, &preset).to_owned();
    let definition = definition(&root, context, &model, &definition_model)?;
    let (mut plan, protocols) = definitions::plan(&definition, protocol, context)?;
    let is_auto = plan["auto"].is_object();
    let capture_api_key_id = if capture_enabled && !is_auto && flag(&plan, "composition_mode") {
        context["api_key_id"].as_u64().filter(|&id| id > 0)
    } else {
        None
    };
    let capture_original_request =
        (capture_api_key_id.is_some() && fits_content_bytes(&root)).then(|| Arc::new(root.clone()));
    if is_auto {
        plan["auto"]["preset"] = json!(preset);
    }
    let search = input::take_search(&mut root, protocol)?;
    if search {
        enable_search(&mut plan, &definition, context)?;
    }
    let (affinity, hint) = affinity::prepare(&root, context, (&model, &preset, protocol))?;
    let client = if affinity.is_some() {
        Value::Null
    } else {
        affinity::client_session(headers, context, (protocol, &model, &preset))
    };
    let mut native_headers = json!({});
    if protocol == "anthropic_messages" {
        for key in ["anthropic-version", "anthropic-beta"] {
            let value = header(headers, key);
            if !value.is_empty() && value.len() <= 4096 && !value.contains(['\r', '\n']) {
                native_headers[key] = json!(value);
            }
        }
    }
    let stream = flag(&root, "stream");
    let limit = input::output_limit(&root);
    if let Some(root) = root.as_object_mut() {
        root.remove("lyra");
    }
    let synth = text(&plan, "synthesizer_model");
    let version =
        if definition["auto"].is_null() && !synth.is_empty() && text(&protocols, synth) != protocol
        {
            8
        } else {
            9
        };
    let native = crate::engine::validate_native_tool_request(protocol, &root)
        .map_err(|_| "invalid_request")?;
    if version != 9 && native.tools {
        return Err("invalid_request");
    }
    let generated = if is_auto {
        json!({})
    } else {
        preferred_protocols(context, &protocols)
    };
    let mut run = json!({"execution_version":version,"provider_id":context["provider_id"],"public_protocol":protocol,"native_request":if version == 9 {root} else {Value::Null},"affinity":hint,"client_session":client,"native_headers":native_headers,"parent_request_id":context["request_id"],"delegation":context["delegation"],"input":input,"search_requested":search,"attempt_protocols":protocols,"generated_text_protocols":generated,"plan":plan,"max_output_tokens":limit,"use_model_output_defaults":limit == 0});
    if text(&definition, "mode") == "accuracy_research_v2" {
        run["snapshot"] = json!({"composition_id":definition_model,"version":definition["version"],"hash":definition["snapshot_hash"]});
    }
    let mut run: crate::engine::RunRequest =
        serde_json::from_value(run).map_err(|_| "invalid_request")?;
    run.native_request_bytes = 0;
    run.capture_api_key_id = capture_api_key_id;
    run.capture_original_request = capture_original_request;
    if is_auto {
        run.auto_protocol_limits = Some(definitions::auto_protocol_limits(context, &protocols));
    } else if version == 9 && run.plan.composition_mode && native.tools {
        let key_limit = number(context, "max_output_tokens");
        run.tool_candidate_output_limits = run
            .plan
            .candidate_models
            .iter()
            .filter_map(|model| {
                let model_limit = number(&context["model_metadata"][model], "max_output_tokens");
                (model_limit > 0).then(|| {
                    let limit = if key_limit > 0 {
                        model_limit.min(key_limit)
                    } else {
                        model_limit
                    };
                    (model.clone(), limit)
                })
            })
            .collect();
    }
    let timeout = if (definition["auto"].is_object()
        || text(&definition, "mode") == "accuracy_research_v2")
        && number(&definition, "execution_timeout_ms") > 0
    {
        Duration::from_millis(number(&definition, "execution_timeout_ms") as u64)
    } else if preset == "research" {
        RESEARCH_TIMEOUT
    } else {
        DEFAULT_TIMEOUT
    };
    Ok(Prepared {
        started: std::time::Instant::now(),
        run,
        model,
        preset,
        definition_model,
        version: number(&definition, "version"),
        stream,
        affinity,
        preview: flag(context, "preview_attempted"),
        effort,
        markup: text(&definition["auto"], "markup_percent").into(),
        minimum: text(&definition["auto"], "minimum_fee_usd").into(),
        timeout,
    })
}
fn enable_search(
    plan: &mut Value,
    definition: &Value,
    context: &Value,
) -> Result<(), &'static str> {
    if !flag(&context["configuration"], "lyra_web_search_enabled")
        || text(definition, "mode") == "auto_v1"
    {
        return Err("web search unavailable");
    }
    if text(definition, "mode") != "accuracy_research_v2" {
        let replacement = (array(plan, "candidate_models").len() > 1).then_some(1);
        let attempts = if replacement.is_some() { 2 } else { 1 };
        plan["search"] = json!({"version":4,"enabled":true,"require_evidence":false,"primary_panel_index":0,"replacement_panel_index":replacement,"max_attempts":attempts,"attempt_timeout_ms":SEARCH_TIMEOUT_MS});
        plan["budget"]["max_attempts"] = json!(number(&plan["budget"], "max_attempts") + attempts);
    }
    Ok(())
}
fn preferred_protocols(context: &Value, bound: &Value) -> Value {
    let mut result = json!({});
    if let Some(bound) = bound.as_object() {
        for model in bound.keys() {
            if text(&context["model_metadata"][model], "family").eq_ignore_ascii_case("OpenAI")
                && array(&context["model_protocols"], model)
                    .iter()
                    .any(|v| v == "openai_responses")
            {
                result[model] = json!("openai_responses");
            }
        }
    }
    result
}

fn preserve_definition_bytes(bytes: &[u8], context: &mut Value) -> Result<(), &'static str> {
    #[derive(serde::Deserialize)]
    struct Config {
        #[serde(default)]
        lyra_models_raw: Option<Box<serde_json::value::RawValue>>,
    }
    #[derive(serde::Deserialize)]
    struct Context {
        configuration: Config,
    }
    let raw: Context = serde_json::from_slice(bytes).map_err(|_| "contract")?;
    if let Some(raw) = raw.configuration.lyra_models_raw
        && !raw.get().starts_with('"')
    {
        context["configuration"]["lyra_models_raw"] = json!(raw.get());
    }
    Ok(())
}

fn context_types(value: &Value) -> bool {
    if !value["max_output_tokens"].is_null() && value["max_output_tokens"].as_i64().is_none() {
        return false;
    }
    for key in ["client_ip", "affinity_key"] {
        if !value[key].is_null() && !value[key].is_string() {
            return false;
        }
    }
    for key in ["preview_attempted"] {
        if !value[key].is_null() && !value[key].is_boolean() {
            return false;
        }
    }
    for key in ["model_protocols", "model_metadata"] {
        if !value[key].is_null() && !value[key].is_object() {
            return false;
        }
    }
    let config = &value["configuration"];
    for key in [
        "lyra_enabled",
        "lyra_enabled_present",
        "lyra_web_search_enabled",
        "lyra_web_search_enabled_present",
    ] {
        if !config[key].is_null() && !config[key].is_boolean() {
            return false;
        }
    }
    for key in [
        "lyra_web_search_policy_version",
        "lyra_web_search_max_attempts",
    ] {
        if !config[key].is_null() && config[key].as_i64().is_none() {
            return false;
        }
    }
    true
}
