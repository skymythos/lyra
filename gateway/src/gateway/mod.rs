//! The request execution module.

use std::{convert::Infallible, error::Error};

use bytes::Bytes;
use http_body_util::{BodyExt, Full, combinators::UnsyncBoxBody};
use hyper::{
    HeaderMap, Response, StatusCode,
    header::{CONTENT_TYPE, HeaderValue},
};
use uuid::Uuid;

mod admission;
mod decision_adapter;
mod delivery;
mod engine;
mod execution;
pub(crate) mod internal;
pub(crate) mod local_invoker;
mod models;
mod protocol_adapter;
mod proxy_headers;
pub(crate) mod supply;
mod web_search;

pub(crate) use engine::{GatewayEngine, GatewayEngineConfig};

pub(super) type BoxError = Box<dyn Error + Send + Sync>;
pub(crate) type GatewayBody = UnsyncBoxBody<Bytes, BoxError>;

#[derive(Clone, Debug, Eq, PartialEq)]
pub(crate) struct RequestMetadata {
    pub request_id: String,
    pub trace_id: Option<String>,
    pub client_ip: String,
    pub lyra_execution_id: String,
    pub lyra_parent_request_id: String,
}

impl RequestMetadata {
    pub(crate) fn from_headers(headers: &HeaderMap) -> Self {
        let request_id = trimmed_header(headers, "x-request-id")
            .or_else(|| trimmed_header(headers, "idempotency-key"))
            .unwrap_or_else(|| Uuid::now_v7().to_string());
        let trace_id = trimmed_header(headers, "traceparent").and_then(|value| trace_id(&value));
        Self {
            request_id,
            trace_id,
            client_ip: String::new(),
            lyra_execution_id: String::new(),
            lyra_parent_request_id: String::new(),
        }
    }
}

pub(crate) fn json_error(status: StatusCode, message: &str, code: &str) -> Response<Full<Bytes>> {
    let mut bytes = serde_json::to_vec(&serde_json::json!({
        "error": {"message": message, "code": code}
    }))
    .expect("serializing string-only error cannot fail");
    bytes.push(b'\n');
    Response::builder()
        .status(status)
        .header(CONTENT_TYPE, "application/json")
        .body(Full::new(Bytes::from(bytes)))
        .expect("static response headers are valid")
}

pub(crate) fn protocol_error(
    path: &str,
    status: StatusCode,
    message: &str,
    code: &str,
    request_id: &str,
) -> Response<Full<Bytes>> {
    if path != "/v1/messages" {
        return json_error(status, message, code);
    }
    let error_type = match status {
        StatusCode::UNAUTHORIZED => "authentication_error",
        StatusCode::FORBIDDEN => "permission_error",
        StatusCode::NOT_FOUND => "not_found_error",
        StatusCode::PAYLOAD_TOO_LARGE => "request_too_large",
        StatusCode::TOO_MANY_REQUESTS => "rate_limit_error",
        StatusCode::GATEWAY_TIMEOUT => "timeout_error",
        status if status.as_u16() == 529 => "overloaded_error",
        status if status.is_server_error() => "api_error",
        _ => "invalid_request_error",
    };
    let mut bytes = serde_json::to_vec(&serde_json::json!({
        "type": "error",
        "error": {"type": error_type, "message": message, "code": code},
        "request_id": request_id,
    }))
    .expect("serializing string-only error cannot fail");
    bytes.push(b'\n');
    let mut response = Response::builder()
        .status(status)
        .header(CONTENT_TYPE, "application/json")
        .body(Full::new(Bytes::from(bytes)))
        .expect("static response headers are valid");
    if let Ok(value) = HeaderValue::from_str(request_id) {
        response.headers_mut().insert("request-id", value);
    }
    response
}

pub(super) fn with_request_id(
    response: Response<Full<Bytes>>,
    request_id: &str,
) -> Response<GatewayBody> {
    let (parts, body) = response.into_parts();
    let body = body
        .map_err(|never: Infallible| match never {})
        .boxed_unsync();
    let mut response = Response::from_parts(parts, body);
    if let Ok(value) = HeaderValue::from_str(request_id) {
        response.headers_mut().insert("x-request-id", value);
    }
    response
}

pub(super) fn request_protocol(path: &str) -> &'static str {
    match path {
        "/v1/decisions" => "openai_decisions",
        "/v1/systemone" => "typesafe_systemone",
        "/v1/chat/completions" => "openai_chat_completions",
        "/v1/responses" => "openai_responses",
        "/v1/embeddings" => "openai_embeddings",
        "/v1/messages" => "anthropic_messages",
        _ if path.contains("/models/")
            && (path.ends_with(":generateContent") || path.ends_with(":streamGenerateContent")) =>
        {
            "gemini_generate_content"
        }
        _ => "",
    }
}

fn trimmed_header(headers: &HeaderMap, name: &str) -> Option<String> {
    headers
        .get(name)
        .and_then(|value| value.to_str().ok())
        .map(str::trim)
        .filter(|value| !value.is_empty())
        .map(ToOwned::to_owned)
}

fn trace_id(value: &str) -> Option<String> {
    let parts: Vec<_> = value.trim().split('-').collect();
    if parts.len() != 4
        || parts[0].len() != 2
        || parts[1].len() != 32
        || parts[2].len() != 16
        || parts[3].len() != 2
        || parts[0].eq_ignore_ascii_case("ff")
        || parts[1] == "00000000000000000000000000000000"
        || parts[2] == "0000000000000000"
        || parts
            .iter()
            .any(|part| !part.bytes().all(|byte| byte.is_ascii_hexdigit()))
    {
        return None;
    }
    Some(parts[1].to_ascii_lowercase())
}

#[cfg(test)]
mod tests {
    use http_body_util::BodyExt;
    use hyper::{HeaderMap, header::HeaderValue};

    use super::*;

    #[test]
    fn request_id_precedence_and_traceparent_match_go() {
        let mut headers = HeaderMap::new();
        headers.insert("x-request-id", HeaderValue::from_static(" request-id "));
        headers.insert("idempotency-key", HeaderValue::from_static("idempotency"));
        headers.insert(
            "traceparent",
            HeaderValue::from_static("00-4BF92F3577B34DA6A3CE929D0E0E4736-00F067AA0BA902B7-01"),
        );
        let metadata = RequestMetadata::from_headers(&headers);
        assert_eq!(metadata.request_id, "request-id");
        assert_eq!(
            metadata.trace_id.as_deref(),
            Some("4bf92f3577b34da6a3ce929d0e0e4736")
        );
    }

    #[test]
    fn generated_request_id_is_uuid_v7() {
        let metadata = RequestMetadata::from_headers(&HeaderMap::new());
        let parsed = Uuid::parse_str(&metadata.request_id).expect("UUID");
        assert_eq!(parsed.get_version_num(), 7);
    }

    #[tokio::test]
    async fn json_error_matches_go_shape_and_newline() {
        let response = json_error(
            StatusCode::UNAUTHORIZED,
            "missing credential",
            "missing_platform_authorization",
        );
        assert_eq!(response.status(), StatusCode::UNAUTHORIZED);
        assert_eq!(
            response.headers().get(CONTENT_TYPE).unwrap(),
            "application/json"
        );
        let body = response
            .into_body()
            .collect()
            .await
            .expect("body")
            .to_bytes();
        assert_eq!(
            serde_json::from_slice::<serde_json::Value>(&body).expect("JSON"),
            serde_json::json!({"error":{"message":"missing credential","code":"missing_platform_authorization"}})
        );
        assert!(body.ends_with(b"\n"));
    }

    #[tokio::test]
    async fn messages_protocol_error_matches_anthropic_shape() {
        let response = protocol_error(
            "/v1/messages",
            StatusCode::BAD_REQUEST,
            "unsupported WebSearch tool",
            "unsupported_web_search_tool",
            "req-managed-search",
        );
        assert_eq!(response.status(), StatusCode::BAD_REQUEST);
        assert_eq!(
            response.headers().get("request-id").unwrap(),
            "req-managed-search"
        );
        let body = response
            .into_body()
            .collect()
            .await
            .expect("body")
            .to_bytes();
        let value: serde_json::Value = serde_json::from_slice(&body).unwrap();
        assert_eq!(value["type"], "error");
        assert_eq!(value["error"]["type"], "invalid_request_error");
        assert_eq!(value["error"]["code"], "unsupported_web_search_tool");
        assert_eq!(value["request_id"], "req-managed-search");
    }

    #[test]
    fn rejects_invalid_traceparents() {
        for value in [
            "ff-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
            "00-00000000000000000000000000000000-00f067aa0ba902b7-01",
            "00-not-hex-00f067aa0ba902b7-01",
        ] {
            assert_eq!(trace_id(value), None, "{value}");
        }
    }
}
