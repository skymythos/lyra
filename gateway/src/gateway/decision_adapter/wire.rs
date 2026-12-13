//! Bounded, explicit preparation and accounting for decision protocol dispatch.
//! The caller owns the frozen supplier budget and usage acknowledgement.

use super::{
    Context, Error, jev_to_openai_request, jev_to_openai_response, openai_to_jev_request,
    openai_to_jev_response,
};
use hyper::HeaderMap;
use serde_json::{Map, Value};

#[derive(Clone, Debug)]
pub struct PreparedDecision {
    pub upstream_path: &'static str,
    pub body: Value,
    conversion: Conversion,
}

#[derive(Clone, Debug)]
enum Conversion {
    Native,
    JevToOpenAi(Context),
    OpenAiToJev(Context),
}

#[derive(Debug)]
pub struct CompletedDecision {
    pub body: Value,
    pub native_usage: Map<String, Value>,
    pub response_model: String,
    pub upstream_request_id: String,
}

/// Failure after provider dispatch retains the raw usage, model, and request ID.
#[derive(Debug)]
pub struct WireError {
    pub reason: Error,
    pub native_usage: Option<Value>,
    pub response_model: Option<String>,
    pub upstream_request_id: Option<String>,
}

/// Prepare native requests or a supported text-only conversion in either direction.
pub fn prepare(
    entry_protocol: &str,
    upstream_protocol: &str,
    body: &Value,
    upstream_model: &str,
) -> Result<PreparedDecision, Error> {
    let object = body.as_object().ok_or(Error("expected object"))?;
    if object.get("stream").is_some() {
        return Err(Error("streaming decisions unsupported"));
    }
    if object
        .get("model")
        .and_then(Value::as_str)
        .is_none_or(str::is_empty)
        || upstream_model.is_empty()
    {
        return Err(Error("empty model"));
    }
    let (upstream_path, body, conversion) = match (entry_protocol, upstream_protocol) {
        ("openai_decisions", "openai_decisions") => {
            let mut native = body.clone();
            native["model"] = Value::String(upstream_model.to_owned());
            ("/v1/decisions", native, Conversion::Native)
        }
        ("typesafe_systemone", "typesafe_systemone") => {
            let mut native = body.clone();
            native["model"] = Value::String(upstream_model.to_owned());
            ("/v1/systemone", native, Conversion::Native)
        }
        ("typesafe_systemone", "openai_decisions") => {
            let (converted, context) = jev_to_openai_request(body, upstream_model)?;
            ("/v1/decisions", converted, Conversion::JevToOpenAi(context))
        }
        ("openai_decisions", "typesafe_systemone") => {
            let (converted, context) = openai_to_jev_request(body, upstream_model)?;
            ("/v1/systemone", converted, Conversion::OpenAiToJev(context))
        }
        _ => return Err(Error("unsupported decision protocol pair")),
    };
    Ok(PreparedDecision {
        upstream_path,
        body,
        conversion,
    })
}

/// Complete a successful provider response after its HTTP request ID is known.
/// Raw usage remains available in every error; callers must report it even if
/// the client response is rejected or conversion fails.
#[cfg(test)]
pub fn finish(
    prepared: &PreparedDecision,
    response: &Value,
    headers: &HeaderMap,
) -> Result<CompletedDecision, WireError> {
    finish_for_dispatch(prepared, response, headers, "")
}

pub fn provider_request_id<'a>(
    prepared: &PreparedDecision,
    headers: &'a HeaderMap,
    gateway_request_id: &str,
) -> Option<&'a str> {
    let name = if prepared.upstream_path == "/v1/decisions" {
        "x-request-id"
    } else {
        "request-id"
    };
    crate::gateway::proxy_headers::provider_id_header(headers, name, gateway_request_id)
}

pub fn finish_for_dispatch(
    prepared: &PreparedDecision,
    response: &Value,
    headers: &HeaderMap,
    gateway_request_id: &str,
) -> Result<CompletedDecision, WireError> {
    let upstream_request_id = provider_request_id(prepared, headers, gateway_request_id);
    let native_usage = response.get("usage").cloned();
    let response_model = response
        .get("model")
        .and_then(Value::as_str)
        .map(str::to_owned);
    let error = |reason| WireError {
        reason,
        native_usage: native_usage.clone(),
        response_model: response_model.clone(),
        upstream_request_id: upstream_request_id.map(str::to_owned),
    };
    let Some(upstream_request_id) = upstream_request_id else {
        return Err(error(Error("missing provider request ID")));
    };
    let usage = native_usage
        .as_ref()
        .and_then(Value::as_object)
        .ok_or_else(|| error(Error("missing provider usage")))?;
    let family = if prepared.upstream_path == "/v1/decisions" {
        crate::usage::Family::OpenAi
    } else {
        crate::usage::Family::TypeSafe
    };
    if !crate::usage::decision_usage_fields_known(family, usage) {
        return Err(error(Error("unexpected provider usage fields")));
    }
    let input = usage
        .get("input_tokens")
        .and_then(Value::as_u64)
        .ok_or_else(|| error(Error("missing input token count")))?;
    let output = usage
        .get("output_tokens")
        .and_then(Value::as_u64)
        .ok_or_else(|| error(Error("missing output token count")))?;
    if input
        .checked_add(output)
        .is_none_or(|total| total > i64::MAX as u64)
    {
        return Err(error(Error("invalid provider token counts")));
    }
    if prepared.upstream_path == "/v1/decisions" {
        let details = usage
            .get("input_tokens_details")
            .and_then(Value::as_object)
            .ok_or_else(|| error(Error("missing OpenAI input details")))?;
        let cached = details
            .get("cached_tokens")
            .and_then(Value::as_u64)
            .ok_or_else(|| error(Error("missing OpenAI input details")))?;
        let write = details
            .get("cache_write_tokens")
            .and_then(Value::as_u64)
            .ok_or_else(|| error(Error("missing OpenAI input details")))?;
        let reasoning = usage
            .get("output_tokens_details")
            .and_then(Value::as_object)
            .and_then(|details| details.get("reasoning_tokens"))
            .and_then(Value::as_u64)
            .ok_or_else(|| error(Error("missing OpenAI output details")))?;
        if cached.checked_add(write).is_none_or(|total| total > input) || reasoning > output {
            return Err(error(Error("provider token details exceed totals")));
        }
        if input.checked_add(output) != usage.get("total_tokens").and_then(Value::as_u64) {
            return Err(error(Error("inconsistent total tokens")));
        }
    }
    let model = response_model
        .as_ref()
        .filter(|value| !value.trim().is_empty())
        .cloned()
        .ok_or_else(|| error(Error("missing provider model")))?;
    let answers_valid = if prepared.upstream_path == "/v1/decisions" {
        response.get("answers").is_some_and(Value::is_array)
    } else {
        response.get("answers").is_some_and(Value::is_object)
    };
    if !answers_valid {
        return Err(error(Error("missing provider answers")));
    }
    let body =
        match &prepared.conversion {
            Conversion::Native => response.clone(),
            Conversion::JevToOpenAi(context) => openai_to_jev_response(response, context)
                .map_err(|failure| error(failure.reason))?,
            Conversion::OpenAiToJev(context) => jev_to_openai_response(response, context)
                .map_err(|failure| error(failure.reason))?,
        };
    Ok(CompletedDecision {
        body,
        native_usage: usage.clone(),
        response_model: model,
        upstream_request_id: upstream_request_id.to_owned(),
    })
}

#[cfg(test)]
mod tests {
    use super::*;
    use hyper::header::HeaderValue;
    use serde_json::json;

    #[test]
    fn both_text_only_conversion_directions_are_prepared() {
        let jev = json!({"model":"jev-latest","state":"ticket","questions":{"urgent":{"type":"noul","instructions":"urgent?"}}});
        let prepared =
            prepare("typesafe_systemone", "openai_decisions", &jev, "gpt-6-luna").unwrap();
        assert_eq!(prepared.upstream_path, "/v1/decisions");
        assert_eq!(prepared.body["model"], "gpt-6-luna");
        assert_eq!(prepared.body["questions"][0]["name"], "urgent");
        let openai = json!({"model":"gpt-6-luna","input":"ticket","questions":[{"type":"predicate","name":"urgent","instructions":"urgent?"}]});
        let reverse = prepare(
            "openai_decisions",
            "typesafe_systemone",
            &openai,
            "jev-latest",
        )
        .unwrap();
        assert_eq!(reverse.upstream_path, "/v1/systemone");
        assert_eq!(reverse.body["questions"]["urgent"]["type"], "noul");
        let mut streamed = jev.clone();
        streamed["stream"] = json!(true);
        assert_eq!(
            prepare(
                "typesafe_systemone",
                "typesafe_systemone",
                &streamed,
                "jev-latest"
            )
            .unwrap_err()
            .0,
            "streaming decisions unsupported"
        );
    }

    #[test]
    fn completed_conversion_preserves_provider_facts_on_success_and_failure() {
        let jev = json!({"model":"jev-latest","state":"ticket","questions":{"urgent":{"type":"noul","instructions":"urgent?"}}});
        let prepared =
            prepare("typesafe_systemone", "openai_decisions", &jev, "gpt-6-luna").unwrap();
        let mut response = json!({"model":"gpt-6-luna-2026","answers":[{"type":"predicate","name":"urgent","probability":0.9}],"usage":{"input_tokens":10,"input_tokens_details":{"cached_tokens":0,"cache_write_tokens":0},"output_tokens":2,"output_tokens_details":{"reasoning_tokens":0},"total_tokens":12}});
        let mut headers = HeaderMap::new();
        headers.insert("x-request-id", HeaderValue::from_static("upstream-1"));
        let completed = finish(&prepared, &response, &headers).unwrap();
        assert_eq!(completed.body["model"], "gpt-6-luna-2026");
        assert_eq!(completed.body["answers"]["urgent"]["noul"], 0.9);
        assert_eq!(
            completed.native_usage,
            response["usage"].as_object().unwrap().clone()
        );
        assert_eq!(completed.upstream_request_id, "upstream-1");
        response["answers"][0] = json!({"type":"refusal","name":"urgent"});
        let error = finish(&prepared, &response, &headers).unwrap_err();
        assert_eq!(error.native_usage, Some(response["usage"].clone()));
        assert_eq!(error.response_model.as_deref(), Some("gpt-6-luna-2026"));
        assert_eq!(error.upstream_request_id.as_deref(), Some("upstream-1"));
        assert!(finish(&prepared, &response, &HeaderMap::new()).is_err());
    }

    #[test]
    fn native_decisions_keep_exact_provider_body_and_usage() {
        let jev = json!({"model":"jev-latest","state":{"ticket":"help"},"questions":{"team":{"type":"choice","instructions":"select team","criteria":{"billing":"payment","technical":"bugs"}}}});
        let prepared = prepare(
            "typesafe_systemone",
            "typesafe_systemone",
            &jev,
            "jev-1.14.0",
        )
        .unwrap();
        assert_eq!(prepared.body["model"], "jev-1.14.0");
        assert_eq!(prepared.body["state"], jev["state"]);
        assert_eq!(prepared.body["questions"], jev["questions"]);
        let response = json!({"model":"jev-1.14.0","answers":{"team":{"type":"choice","choice":"technical","confidence":0.9,"probabilities":{"billing":0.1,"technical":0.9}}},"usage":{"input_tokens":17,"output_tokens":3}});
        let mut headers = HeaderMap::new();
        headers.insert("request-id", HeaderValue::from_static("typesafe-actual-1"));
        let completed = finish(&prepared, &response, &headers).unwrap();
        assert_eq!(completed.body, response);
        assert_eq!(completed.native_usage["input_tokens"], 17);
        assert_eq!(completed.response_model, "jev-1.14.0");
        assert_eq!(completed.upstream_request_id, "typesafe-actual-1");
        let missing_id = finish(&prepared, &response, &HeaderMap::new()).unwrap_err();
        assert_eq!(missing_id.reason, Error("missing provider request ID"));
        assert_eq!(missing_id.native_usage, Some(response["usage"].clone()));
        assert!(missing_id.upstream_request_id.is_none());
        headers.insert("x-request-id", HeaderValue::from_static("irrelevant"));
        assert!(provider_request_id(&prepared, &headers, "TYPESAFE-ACTUAL-1").is_none());
        headers.append("request-id", HeaderValue::from_static("other"));
        assert!(provider_request_id(&prepared, &headers, "gateway-id").is_none());
    }

    #[test]
    fn native_openai_requires_real_details_but_keeps_cache_write_usage() {
        let request = json!({"model":"gpt-6-luna","input":"ticket","questions":[{"type":"predicate","name":"urgent","instructions":"urgent?"}]});
        let prepared = prepare(
            "openai_decisions",
            "openai_decisions",
            &request,
            "gpt-6-luna",
        )
        .unwrap();
        let mut response = json!({"model":"gpt-6-luna-2026","answers":[{"type":"predicate","name":"urgent","probability":0.9}],"usage":{"input_tokens":10,"input_tokens_details":{"cached_tokens":2,"cache_write_tokens":3},"output_tokens":2,"output_tokens_details":{"reasoning_tokens":1},"total_tokens":12}});
        let mut headers = HeaderMap::new();
        headers.insert("x-request-id", HeaderValue::from_static("openai-actual-1"));
        let completed = finish(&prepared, &response, &headers).unwrap();
        assert_eq!(completed.body, response);
        assert_eq!(
            completed.native_usage["input_tokens_details"]["cache_write_tokens"],
            3
        );
        response["usage"]["input_tokens_details"]
            .as_object_mut()
            .unwrap()
            .remove("cache_write_tokens");
        let error = finish(&prepared, &response, &headers).unwrap_err();
        assert_eq!(error.reason, Error("missing OpenAI input details"));
        assert_eq!(error.native_usage, Some(response["usage"].clone()));
    }

    #[test]
    fn native_usage_bounds_match_strict_parser() {
        let request = json!({"model":"gpt-6-luna","input":"ticket","questions":[{"type":"predicate","name":"urgent","instructions":"urgent?"}]});
        let prepared = prepare(
            "openai_decisions",
            "openai_decisions",
            &request,
            "gpt-6-luna",
        )
        .unwrap();
        let mut headers = HeaderMap::new();
        headers.insert("x-request-id", HeaderValue::from_static("openai-actual-2"));
        let base = json!({"model":"gpt-6-luna","answers":[{"type":"predicate","name":"urgent","probability":0.9}],"usage":{"input_tokens":10,"input_tokens_details":{"cached_tokens":8,"cache_write_tokens":2},"output_tokens":2,"output_tokens_details":{"reasoning_tokens":2},"total_tokens":12}});
        let parsed = crate::usage::parse_decision_body(
            prepared.upstream_path,
            &serde_json::to_vec(&base).unwrap(),
        )
        .unwrap();
        assert_eq!(
            finish(&prepared, &base, &headers).unwrap().native_usage,
            parsed.usage
        );

        for (field, value) in [("cache_write_tokens", 3), ("reasoning_tokens", 3)] {
            let mut response = base.clone();
            if field == "reasoning_tokens" {
                response["usage"]["output_tokens_details"][field] = json!(value);
            } else {
                response["usage"]["input_tokens_details"][field] = json!(value);
            }
            assert!(
                crate::usage::parse_decision_body(
                    prepared.upstream_path,
                    &serde_json::to_vec(&response).unwrap(),
                )
                .is_none()
            );
            let failure = finish(&prepared, &response, &headers).unwrap_err();
            assert_eq!(
                failure.reason,
                Error("provider token details exceed totals")
            );
            assert_eq!(failure.native_usage, Some(response["usage"].clone()));
        }

        for (field, value) in [
            ("prompt_tokens", json!(1)),
            ("completion_tokens", json!(1)),
            ("prompt_tokens_details", json!({"cached_tokens":0})),
            ("future_billable_tokens", json!(1)),
        ] {
            let mut response = base.clone();
            response["usage"][field] = value;
            assert!(
                crate::usage::parse_decision_body(
                    prepared.upstream_path,
                    &serde_json::to_vec(&response).unwrap(),
                )
                .is_none()
            );
            let failure = finish(&prepared, &response, &headers).unwrap_err();
            assert_eq!(failure.reason, Error("unexpected provider usage fields"));
            assert_eq!(failure.native_usage, Some(response["usage"].clone()));
        }

        let mut nested_unknown = base.clone();
        nested_unknown["usage"]["input_tokens_details"]["future_cache_tokens"] = json!(1);
        assert!(
            crate::usage::parse_decision_body(
                prepared.upstream_path,
                &serde_json::to_vec(&nested_unknown).unwrap(),
            )
            .is_none()
        );
        let failure = finish(&prepared, &nested_unknown, &headers).unwrap_err();
        assert_eq!(failure.reason, Error("unexpected provider usage fields"));
        assert_eq!(failure.native_usage, Some(nested_unknown["usage"].clone()));

        let mut overflow = base.clone();
        overflow["usage"]["input_tokens"] = json!(i64::MAX);
        overflow["usage"]["output_tokens"] = json!(1);
        overflow["usage"]["output_tokens_details"]["reasoning_tokens"] = json!(1);
        overflow["usage"]["total_tokens"] = json!(i64::MAX as u64 + 1);
        assert!(
            crate::usage::parse_decision_body(
                prepared.upstream_path,
                &serde_json::to_vec(&overflow).unwrap(),
            )
            .is_none()
        );
        let failure = finish(&prepared, &overflow, &headers).unwrap_err();
        assert_eq!(failure.reason, Error("invalid provider token counts"));
        assert_eq!(failure.native_usage, Some(overflow["usage"].clone()));
    }

    #[test]
    fn jev_upstream_usage_stays_native_when_client_details_are_null() {
        let request = json!({"model":"gpt-6-luna","input":"ticket","questions":[{"type":"predicate","name":"urgent","instructions":"urgent?"}]});
        let prepared = prepare(
            "openai_decisions",
            "typesafe_systemone",
            &request,
            "jev-latest",
        )
        .unwrap();
        let mut response = json!({"model":"jev-1.14.0","answers":{"urgent":{"type":"noul","noul":0.9}},"usage":{"input_tokens":17,"output_tokens":3}});
        let mut headers = HeaderMap::new();
        headers.insert("request-id", HeaderValue::from_static("jev-actual-1"));
        let completed = finish(&prepared, &response, &headers).unwrap();
        assert_eq!(completed.body["usage"]["input_tokens"], 17);
        assert_eq!(completed.body["usage"]["total_tokens"], 20);
        assert!(completed.body["usage"]["input_tokens_details"]["cached_tokens"].is_null());
        assert!(completed.body["usage"]["input_tokens_details"]["cache_write_tokens"].is_null());
        assert!(completed.body["usage"]["output_tokens_details"]["reasoning_tokens"].is_null());
        assert_eq!(
            completed.native_usage,
            response["usage"].as_object().unwrap().clone()
        );
        assert_eq!(completed.upstream_request_id, "jev-actual-1");
        response["answers"]["urgent"]["noul"] = json!(1.5);
        let error = finish(&prepared, &response, &headers).unwrap_err();
        assert_eq!(error.native_usage, Some(response["usage"].clone()));
        assert_eq!(error.upstream_request_id.as_deref(), Some("jev-actual-1"));
    }
}
