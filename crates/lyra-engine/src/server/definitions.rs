//! Platform public catalog projection: authorization, schema5, and model eligibility for each public protocol.
use super::{
    private::{reserved_empty, strict_auto},
    wire::*,
};
use serde_json::{Value, json};
use sha2::{Digest, Sha256};
use std::collections::BTreeSet;
const DEFINITION_KEYS: &[&str] = &[
    "version",
    "source",
    "candidate_models",
    "synthesizer_model",
    "mode",
    "snapshot_hash",
    "authorized_models",
    "max_attempts",
    "execution_timeout_ms",
    "auto",
    "protocol_compositions",
];
/// Go catalog contract: at most four candidates and an execution budget of at most 256 attempts.
const MAX_CANDIDATES: usize = 4;
const MAX_ATTEMPTS: i64 = 256;
fn validate_models(models: &[Value], authorized: &[Value]) -> bool {
    let allowed: BTreeSet<_> = authorized
        .iter()
        .filter_map(Value::as_str)
        .map(|v| v.trim().to_lowercase())
        .collect();
    let mut seen = BTreeSet::new();
    models.iter().all(|v| {
        v.as_str().is_some_and(|model| {
            let lower = model.to_lowercase();
            !model.is_empty()
                && model.trim() == model
                && !lower.starts_with("apigo/lyra-")
                && !lower.starts_with("lyra/")
                && allowed.contains(&lower)
                && seen.insert(lower)
        })
    })
}
fn valid_prompt(value: &Value) -> bool {
    let id = text(value, "id");
    let content = text(value, "content");
    !id.is_empty()
        && id.trim() == id
        && number(value, "version") >= 1
        && !content.is_empty()
        && content.trim() == content
        && content.len() <= 16000
        && text(value, "content_hash") == hex_digest(content.as_bytes())
}
pub(super) fn validate(value: &Value, authorized: &[Value]) -> bool {
    if !keys(value, DEFINITION_KEYS)
        || number(value, "version") < 1
        || !["official", "official_alias", "custom", "preview"].contains(&text(value, "source"))
    {
        return false;
    }
    let models = array(value, "candidate_models");
    let compositions = value["protocol_compositions"].as_object();
    if let Some(compositions) = compositions.filter(|v| !v.is_empty()) {
        return text(value, "mode").is_empty()
            && models.is_empty()
            && text(value, "synthesizer_model").is_empty()
            && text(value, "snapshot_hash").is_empty()
            && array(value, "authorized_models").is_empty()
            && value["auto"].is_null()
            && compositions.iter().all(|(protocol, c)| {
                valid_protocol(protocol)
                    && keys(c, &["candidate_models", "synthesizer_model"])
                    && array(c, "candidate_models").len() <= MAX_CANDIDATES
                    && !text(c, "synthesizer_model").trim().is_empty()
                    && validate_models(&array(c, "candidate_models"), authorized)
                    && validate_models(&[c["synthesizer_model"].clone()], authorized)
            });
    }
    match text(value, "mode") {
        "" => {
            models.len() <= MAX_CANDIDATES
                && !text(value, "synthesizer_model").trim().is_empty()
                && text(value, "snapshot_hash").is_empty()
                && array(value, "authorized_models").is_empty()
                && number(value, "max_attempts") == 0
                && number(value, "execution_timeout_ms") == 0
                && value["auto"].is_null()
                && validate_models(&models, authorized)
                && validate_models(&[value["synthesizer_model"].clone()], authorized)
        }
        "accuracy_research_v2" => {
            text(value, "source") == "official"
                && models.is_empty()
                && text(value, "synthesizer_model").is_empty()
                && valid_hash(text(value, "snapshot_hash"))
                && array(value, "authorized_models").len() >= 2
                && (5..=16).contains(&number(value, "max_attempts"))
                && valid_timeout(value)
                && validate_models(&array(value, "authorized_models"), authorized)
        }
        "auto_v1" => valid_auto(value),
        _ => false,
    }
}
fn valid_hash(value: &str) -> bool {
    value.len() == 64
        && value
            .bytes()
            .all(|v| v.is_ascii_digit() || (b'a'..=b'f').contains(&v))
}
fn valid_timeout(value: &Value) -> bool {
    (1000..=1_200_000).contains(&number(value, "execution_timeout_ms"))
}
fn valid_auto(value: &Value) -> bool {
    let auto = &value["auto"];
    ["official", "official_alias"].contains(&text(value, "source"))
        && array(value, "candidate_models").is_empty()
        && text(value, "synthesizer_model").is_empty()
        && text(value, "snapshot_hash").len() == 64
        && valid_timeout(value)
        && number(auto, "schema_version") == 5
        && reserved_empty(auto)
        && strict_auto(auto)
        && number(value, "max_attempts") == 3
        && number(auto, "max_attempts") == 3
        && text(auto, "candidate_source") == "workspace_available"
        && auto["router_models"]
            .as_object()
            .is_some_and(|v| !v.is_empty() && v.len() <= 3)
        && !array(auto, "candidate_models").is_empty()
        && array(auto, "candidate_models").len() <= MAX_ATTEMPTS as usize
        && valid_prompt(&auto["prompts"]["router"])
}
pub(super) fn selected(
    raw: &Value,
    model: &str,
    authorized: &[Value],
) -> Result<Value, &'static str> {
    if !super::canonical::valid(raw) {
        return Err("canonical");
    }
    let raw = match raw {
        Value::String(v) => super::strict_json::parse(v.as_bytes()).map_err(|_| "definitions")?,
        v => v.clone(),
    };
    let definitions = raw
        .as_object()
        .filter(|v| !v.is_empty())
        .ok_or("definitions")?;
    if definitions.values().any(|v| !keys(v, DEFINITION_KEYS)) {
        return Err("definition field");
    }
    let value = definitions.get(model).ok_or("definition")?;
    if !validate(value, authorized) {
        return Err("definition");
    }
    Ok(value.clone())
}
fn bind(model: &str, protocol: &str, context: &Value, strict: bool) -> Option<String> {
    if !array(context, "authorized_models")
        .iter()
        .any(|v| v == model)
    {
        return None;
    }
    let catalog = array(&context["model_protocols"], model);
    if catalog.iter().any(|v| v == protocol) {
        return Some(protocol.into());
    }
    if strict {
        return None;
    }
    catalog
        .iter()
        .filter_map(Value::as_str)
        .find(|v| valid_protocol(v) || *v == "gemini_generate_content")
        .map(str::to_owned)
}
/// Generate a shared Engine plan and model-protocol bindings without expanding catalog contents into API keys.
pub(super) fn plan(
    value: &Value,
    protocol: &str,
    context: &Value,
) -> Result<(Value, Value), &'static str> {
    if text(value, "mode") == "accuracy_research_v2" {
        return research_plan(value, protocol, context);
    }
    if text(value, "mode") == "auto_v1" {
        return auto_plan(value, protocol, context);
    }
    let compositions = value["protocol_compositions"]
        .as_object()
        .filter(|v| !v.is_empty());
    let composition = compositions
        .map(|v| v.get(protocol).ok_or("protocol composition"))
        .transpose()?
        .unwrap_or(value);
    let models = array(composition, "candidate_models");
    let synth = text(composition, "synthesizer_model");
    if synth.is_empty() || models.len() > MAX_CANDIDATES {
        return Err("composition");
    }
    let mut protocols = json!({});
    for model in models
        .iter()
        .chain(std::iter::once(&composition["synthesizer_model"]))
    {
        let model = model.as_str().ok_or("model")?;
        protocols[model] =
            json!(bind(model, protocol, context, compositions.is_some()).ok_or("unauthorized")?);
    }
    let count = models.len();
    let mut max = number(value, "max_attempts");
    if max == 0 {
        max = count as i64 + 1;
    }
    if max < count as i64 + 1 || max > MAX_ATTEMPTS {
        return Err("budget");
    }
    Ok((
        json!({"mode":"composition_v1","composition_mode":true,"candidate_models":models,"synthesizer_model":synth,"quorum":usize::from(count > 0),"budget":{"max_attempts":max,"max_parallel_panels":count}}),
        protocols,
    ))
}
fn research_plan(
    value: &Value,
    protocol: &str,
    context: &Value,
) -> Result<(Value, Value), &'static str> {
    let mut protocols = json!({});
    for model in array(value, "authorized_models") {
        let model = model.as_str().ok_or("model")?;
        if !array(context, "authorized_models")
            .iter()
            .any(|v| v == model)
        {
            return Err("unauthorized");
        }
        let catalog = array(&context["model_protocols"], model);
        let selected = catalog
            .iter()
            .find(|v| *v == protocol)
            .or_else(|| catalog.first())
            .and_then(Value::as_str)
            .ok_or("protocol")?;
        if !valid_protocol(selected) {
            return Err("protocol");
        }
        protocols[model] = json!(selected);
    }
    Ok((json!({}), protocols))
}
fn auto_plan(
    value: &Value,
    protocol: &str,
    context: &Value,
) -> Result<(Value, Value), &'static str> {
    let auto = &value["auto"];
    let routers = &auto["router_models"];
    let router = if routers.is_null() {
        text(auto, "router_model")
    } else {
        text(routers, protocol)
    };
    if router.is_empty() {
        return Err("auto");
    }
    let mut protocols = json!({});
    let mut candidates = Vec::new();
    for mut candidate in array(auto, "candidate_models") {
        let model = text(&candidate, "model").to_owned();
        let metadata = &context["model_metadata"][&model];
        if array(&candidate, "api_protocols")
            .iter()
            .any(|v| v == protocol)
            && metadata["protocol_limits"]
                .as_object()
                .is_none_or(|limits| limits.contains_key(protocol))
            && let Some(bound) = bind(&model, protocol, context, true)
        {
            candidate["api_protocols"] = json!([protocol]);
            if let Some(capabilities) = metadata["capabilities"].as_array() {
                let tags: BTreeSet<_> = capabilities
                    .iter()
                    .filter_map(Value::as_str)
                    .filter(|tag| crate::engine::CandidateModel::ranking_capability(tag))
                    .collect();
                candidate["capabilities"] = json!(tags);
            }
            protocols[&model] = json!(bound);
            candidates.push(candidate);
        }
    }
    if protocols.get(router).is_none() {
        return Err("auto router");
    }
    // CandidateModel is canonicalized by Engine's serde field order to preserve the Go hash contract.
    let typed: Vec<crate::engine::CandidateModel> =
        serde_json::from_value(json!(candidates)).map_err(|_| "auto candidates")?;
    let encoded = crate::engine::candidate_json(&typed).map_err(|_| "auto candidates")?;
    let policy = if auto["routing_policy"].is_null() {
        json!({"version":1,"profile":"balanced","fallback_enabled":true,"session_affinity_enabled":true})
    } else {
        auto["routing_policy"].clone()
    };
    Ok((
        json!({"mode":"auto_v1","budget":{"max_attempts":3,"max_parallel_panels":1},"auto":{"schema_version":5,"routing_policy":policy,"candidate_source":"workspace_available","candidate_models":typed,"candidate_snapshot_hash":hex_digest(encoded.as_bytes()),"router_model":router,"router_models":{protocol:router},"api_protocol":protocol,"router_prompt":text(&auto["prompts"]["router"],"content"),"preset":"auto"}}),
        protocols,
    ))
}

pub(super) fn auto_protocol_limits(
    context: &Value,
    protocols: &Value,
) -> std::collections::BTreeMap<String, Vec<crate::engine::AutoOfferLimits>> {
    protocols
        .as_object()
        .into_iter()
        .flatten()
        .filter_map(|(model, protocol)| {
            let limits = &context["model_metadata"][model]["protocol_limits"][protocol.as_str()?];
            let mut offers: Vec<crate::engine::AutoOfferLimits> =
                serde_json::from_value(limits.clone()).ok()?;
            offers.retain(|v| v.max_input_tokens > 0 && v.max_output_tokens > 0);
            (!offers.is_empty()).then(|| (model.clone(), offers))
        })
        .collect()
}

fn hex_digest(value: &[u8]) -> String {
    Sha256::digest(value)
        .iter()
        .map(|v| format!("{v:02x}"))
        .collect()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn auto_intersects_frozen_native_and_authorized_models() {
        let chat = "openai_chat_completions";
        let responses = "openai_responses";
        let definition = json!({"mode":"auto_v1","auto":{
            "router_models":{chat:"router"},
            "candidate_models":[
                {"model":"converted","api_protocols":[chat]},
                {"model":"denied","api_protocols":[chat]},
                {"model":"other-protocol","api_protocols":[chat]},
                {"model":"router","api_protocols":[chat,responses]},
                {"model":"valid","api_protocols":[chat,responses]}
            ]
        }});
        let mut context = json!({
            "authorized_models":["converted","new","other-protocol","router","valid"],
            "model_protocols":{
                "converted":[chat], "denied":[chat], "new":[chat],
                "other-protocol":[responses], "router":[chat], "valid":[chat,responses]
            },
            "model_metadata":{
                "converted":{"protocol_limits":{}},
                "valid":{
                    "capabilities":["coding","streaming","coding","reasoning"],
                    "protocol_limits":{
                        chat:[{"max_input_tokens":1000,"max_output_tokens":100}],
                        responses:[{"max_input_tokens":4000,"max_output_tokens":200}]
                    }
                }
            }
        });
        let (plan, protocols) = super::plan(&definition, chat, &context).unwrap();
        assert_eq!(protocols, json!({"router":chat,"valid":chat}));
        let candidates = plan["auto"]["candidate_models"].as_array().unwrap();
        assert_eq!(candidates.len(), 2);
        assert_eq!(candidates[0]["model"], "router");
        assert_eq!(candidates[1]["model"], "valid");
        assert_eq!(
            candidates[1]["capabilities"],
            json!(["coding", "reasoning"])
        );
        let limits = auto_protocol_limits(&context, &protocols);
        assert_eq!(limits.len(), 1);
        assert_eq!(limits["valid"][0].max_input_tokens, 1000);
        assert_eq!(limits["valid"][0].max_output_tokens, 100);
        context["model_protocols"]["router"] = json!([responses]);
        assert_eq!(super::plan(&definition, chat, &context), Err("auto router"));
    }
}
