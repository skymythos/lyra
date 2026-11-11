//! Model discovery enriches the authorized protocol inventory with display metadata.

use std::{collections::BTreeMap, convert::Infallible};

use bytes::Bytes;
use http_body_util::{BodyExt, Full};
use hyper::{
    Method, Response, StatusCode,
    header::{CONTENT_TYPE, HeaderValue},
};
use serde::Serialize;

use super::{GatewayBody, json_error, with_request_id};
use crate::identity::{ApiKeySnapshot, ApiKeyStatus, ModelMetadata};

#[derive(Serialize)]
struct ModelList<'a> {
    object: &'static str,
    catalog_version: &'static str,
    data: Vec<ModelItem<'a>>,
}

#[derive(Serialize)]
struct ModelItem<'a> {
    id: &'a str,
    object: &'static str,
    created: u64,
    owned_by: &'a str,
    capabilities: BTreeMap<String, bool>,
    tools: Vec<ModelTool>,
    #[serde(flatten)]
    details: Option<ModelDetails<'a>>,
}

#[derive(Serialize)]
struct ModelTool {
    #[serde(rename = "type")]
    tool_type: &'static str,
    execution: &'static str,
    api_protocols: Vec<&'static str>,
}

pub(super) fn models_response(
    method: &Method,
    snapshot: &ApiKeySnapshot,
    request_id: &str,
    decision_routing_enabled: bool,
) -> Response<GatewayBody> {
    if matches!(
        snapshot.config.status,
        ApiKeyStatus::Disabled | ApiKeyStatus::Rotating
    ) {
        return with_request_id(
            json_error(StatusCode::FORBIDDEN, "apikey inactive", "apikey_inactive"),
            request_id,
        );
    }
    if method != Method::GET {
        let mut response = with_request_id(
            json_error(
                StatusCode::METHOD_NOT_ALLOWED,
                "method not allowed",
                "method_not_allowed",
            ),
            request_id,
        );
        response
            .headers_mut()
            .insert("allow", HeaderValue::from_static("GET"));
        return response;
    }
    let decision_available = decision_routing_enabled && snapshot.config.supply_enabled;
    let mut models: Vec<_> = snapshot
        .config
        .model_protocols
        .iter()
        .filter(|(_, protocols)| {
            protocols.iter().any(|p| {
                supported_protocols(decision_available).any(|(_, supported)| p.trim() == supported)
            })
        })
        .filter(|(model, _)| {
            snapshot.config.allows_authorized_model(model)
                && (snapshot.config.allowed_models.is_empty()
                    || snapshot
                        .config
                        .allowed_models
                        .iter()
                        .any(|allowed| allowed.eq_ignore_ascii_case(model)))
        })
        .collect();
    models.sort_by_key(|(model, _)| model.to_ascii_lowercase());
    models.dedup_by(|(a, _), (b, _)| a.eq_ignore_ascii_case(b));
    let data = models
        .into_iter()
        .map(|(id, protocols)| model_item(snapshot, id, protocols, decision_available))
        .collect();
    let mut payload = serde_json::to_vec(&ModelList {
        object: "list",
        catalog_version: "ai-gateway.v1",
        data,
    })
    .expect("model list serialization cannot fail");
    payload.push(b'\n');
    let mut response = Response::new(
        Full::new(Bytes::from(payload))
            .map_err(|never: Infallible| match never {})
            .boxed_unsync(),
    );
    response
        .headers_mut()
        .insert(CONTENT_TYPE, HeaderValue::from_static("application/json"));
    if let Ok(value) = HeaderValue::from_str(request_id) {
        response.headers_mut().insert("x-request-id", value);
    }
    response
}

fn supported_protocols(
    decision_available: bool,
) -> impl Iterator<Item = (&'static str, &'static str)> {
    const TEXT: [(&str, &str); 5] = [
        ("chat_completions", "openai_chat_completions"),
        ("responses", "openai_responses"),
        ("embeddings", "openai_embeddings"),
        ("anthropic_messages", "anthropic_messages"),
        ("gemini_generate_content", "gemini_generate_content"),
    ];
    const DECISION: [(&str, &str); 2] = [
        ("decisions", "openai_decisions"),
        ("systemone", "typesafe_systemone"),
    ];
    TEXT.into_iter()
        .chain(DECISION.into_iter().filter(move |_| decision_available))
}

fn model_item<'a>(
    snapshot: &'a ApiKeySnapshot,
    id: &'a str,
    protocols: &[String],
    decision_available: bool,
) -> ModelItem<'a> {
    let metadata = snapshot.config.model_metadata.get(id);
    let owned_by = metadata
        .map(|m| m.owned_by.trim())
        .filter(|owner| !owner.is_empty())
        .unwrap_or("unknown");
    ModelItem {
        id,
        object: "model",
        created: metadata.map_or(0, |m| m.created),
        owned_by,
        capabilities: model_capabilities(metadata, protocols, decision_available),
        tools: model_tools(snapshot, id, protocols),
        details: metadata.map(ModelDetails),
    }
}

fn model_capabilities(
    metadata: Option<&ModelMetadata>,
    protocols: &[String],
    decision_available: bool,
) -> BTreeMap<String, bool> {
    let mut capabilities = BTreeMap::new();
    if let Some(metadata) = metadata {
        for name in &metadata.capabilities {
            let name = name.trim();
            if !name.is_empty()
                && !matches!(
                    name,
                    "decisions" | "systemone" | "openai_decisions" | "typesafe_systemone"
                )
            {
                capabilities.insert(name.into(), true);
            }
        }
        // An empty input modality list means unknown, not explicitly unsupported vision.
        if !metadata.modality_input.is_empty() {
            capabilities.insert(
                "vision".into(),
                metadata
                    .modality_input
                    .iter()
                    .any(|m| m.eq_ignore_ascii_case("image")),
            );
        }
    }
    for (name, protocol) in supported_protocols(decision_available) {
        capabilities.insert(name.into(), protocols.iter().any(|p| p.trim() == protocol));
    }
    capabilities
}

fn model_tools(snapshot: &ApiKeySnapshot, id: &str, protocols: &[String]) -> Vec<ModelTool> {
    if !snapshot.config.allows_web_search(id) {
        return vec![];
    }
    let api_protocols: Vec<_> = [
        "openai_chat_completions",
        "openai_responses",
        "anthropic_messages",
    ]
    .into_iter()
    .filter(|supported| protocols.iter().any(|p| p.trim() == *supported))
    .collect();
    if api_protocols.is_empty() {
        return vec![];
    }
    vec![ModelTool {
        tool_type: "web_search",
        execution: "gateway",
        api_protocols,
    }]
}

// Only catalog display fields are flattened. Metadata must not overwrite identity,
// protocol capabilities or tool authorization in the response.
struct ModelDetails<'a>(&'a ModelMetadata);

impl Serialize for ModelDetails<'_> {
    fn serialize<S: serde::Serializer>(&self, serializer: S) -> Result<S::Ok, S::Error> {
        use serde::ser::SerializeMap;
        let m = self.0;
        let mut map = serializer.serialize_map(None)?;
        for (name, value) in [
            ("context_window", m.context_window),
            ("max_input_tokens", m.max_input_tokens),
            ("max_output_tokens", m.max_output_tokens),
        ] {
            if value > 0 {
                map.serialize_entry(name, &value)?;
            }
        }
        map.serialize_entry("modality_input", &m.modality_input)?;
        map.serialize_entry("modality_output", &m.modality_output)?;
        map.serialize_entry("billing_unit", &m.billing_unit)?;
        map.serialize_entry("pricing_headline", &m.pricing_headline)?;
        map.serialize_entry("price_items", &m.price_items)?;
        map.serialize_entry("time_zone", &m.time_zone)?;
        map.serialize_entry("utc_offset", &m.utc_offset)?;
        map.serialize_entry("time_range_prices", &m.time_range_prices)?;
        map.end()
    }
}

#[cfg(test)]
mod tests;
