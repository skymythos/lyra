//! Platform supply reservations. Prices and monetary decisions stay in
//! Control Plane; only the frozen target and reservation identity cross here.
use crate::provider::transport::ReplayableRequest;
use crate::{adapters::platform_http::PlatformHttpClient, identity::ApiKeySnapshot};
use bytes::Bytes;
use hyper::StatusCode;
use serde::Deserialize;
use serde_json::{Value, json};
use url::Url;

#[derive(Clone)]
pub(crate) struct SupplyClient {
    client: PlatformHttpClient,
    reserve_url: String,
}

#[derive(Deserialize)]
struct Envelope {
    code: i64,
    data: Option<Reservation>,
}

// Intentionally no Debug: the response contains an upstream credential.
#[derive(Deserialize)]
struct Reservation {
    reservation_id: String,
    provider_id: String,
    offer_id: String,
    attempt: u32,
    affinity_version: i64,
    #[serde(default)]
    replayed: bool,
    protocol: String,
    base_url: String,
    api_key: String,
    upstream_model: String,
    max_input_tokens: i64,
    max_output_tokens: i64,
}

pub(super) struct SupplyError(pub StatusCode, pub &'static str);

impl SupplyError {
    pub(super) fn message(&self) -> &'static str {
        match self.1 {
            "member_spend_limit_reached" => {
                "The member USD spending limit has been reached; ask an administrator or wait for the fixed period to reset"
            }
            "apikey_spend_limit_reached" => {
                "The API key USD spending limit has been reached; ask an administrator or wait for the fixed period to reset"
            }
            "insufficient_supplier_balance" => {
                "No compatible supplier has sufficient available balance"
            }
            "supplier_permission_denied" => "This API key cannot use the requested platform supply",
            "supply_model_unavailable" => "No compatible supplier is configured for this model",
            "supply_request_already_reserved" | "supply_request_conflict" => {
                "This request already has a supplier reservation; use a new request ID for a new inference"
            }
            "supplier_token_limit_exceeded" => {
                "The request exceeds the configured supplier token limit"
            }
            "supply_managed_search_not_supported" => {
                "Platform supply currently supports one inference per reservation; managed multi-call WebSearch is unavailable"
            }
            "supply_requires_single_completion" => {
                "Platform supply supports one completion per request"
            }
            "supply_request_id_must_be_uuid" => {
                "Platform supply requires a UUID request ID; omit X-Request-ID to generate one"
            }
            "invalid_supply_request" => "The request is invalid for Platform supply",
            _ => "Supplier reservation could not be confirmed; no inference was sent",
        }
    }
}

impl SupplyClient {
    pub(crate) fn from_report_url(client: PlatformHttpClient, report_url: &str) -> Option<Self> {
        let mut url = Url::parse(report_url).ok()?;
        if !matches!(url.scheme(), "http" | "https") || url.host_str().is_none() {
            return None;
        }
        let prefix = url.path().strip_suffix("/gateway/usage/report")?.to_owned();
        url.set_path(&format!("{prefix}/supply/reserve"));
        url.set_query(None);
        url.set_fragment(None);
        Some(Self {
            client,
            reserve_url: url.into(),
        })
    }

    pub(super) async fn reserve(
        &self,
        snapshot: &mut ApiKeySnapshot,
        request_id: &str,
        model: &str,
        path: &str,
        replayable: &mut ReplayableRequest,
    ) -> Result<(), SupplyError> {
        self.reserve_attempt(snapshot, request_id, model, path, replayable, None)
            .await
    }

    /// A prepared reservation cannot authorize an upstream call until its
    /// current affinity generation is atomically claimed by Control Plane.
    pub(super) async fn claim(
        &self,
        snapshot: &ApiKeySnapshot,
        request_id: &str,
    ) -> Result<(), SupplyError> {
        let url = self
            .reserve_url
            .strip_suffix("/reserve")
            .ok_or(SupplyError(
                StatusCode::SERVICE_UNAVAILABLE,
                "supply_dispatch_unavailable",
            ))?;
        let response = self
            .client
            .post_json(
                &format!("{url}/claim"),
                &json!({
                    "apikey_id":snapshot.apikey_id,
                    "request_id":request_id,
                    "reservation_id":snapshot.config.supply_reservation_id,
                    "affinity_version":snapshot.config.supply_affinity_version,
                }),
                Some(request_id),
            )
            .await
            .map_err(|_| {
                SupplyError(
                    StatusCode::SERVICE_UNAVAILABLE,
                    "supply_dispatch_unavailable",
                )
            })?;
        let envelope = serde_json::from_slice::<Value>(&response.body).ok();
        if !response.status.is_success()
            || !envelope
                .as_ref()
                .is_some_and(|body| body["code"] == 0 && body["data"]["claimed"] == true)
        {
            return Err(SupplyError(
                StatusCode::SERVICE_UNAVAILABLE,
                "supply_dispatch_unavailable",
            ));
        }
        Ok(())
    }

    pub(super) async fn retry(
        &self,
        snapshot: &mut ApiKeySnapshot,
        request_id: &str,
        model: &str,
        path: &str,
        replayable: &mut ReplayableRequest,
        previous_status: StatusCode,
    ) -> Result<(), SupplyError> {
        if snapshot.config.supply_reservation_id.is_empty()
            || !matches!(previous_status.as_u16(), 429 | 503)
        {
            return Err(SupplyError(StatusCode::BAD_REQUEST, "invalid_supply_retry"));
        }
        self.reserve_attempt(
            snapshot,
            request_id,
            model,
            path,
            replayable,
            Some(previous_status),
        )
        .await
    }

    async fn reserve_attempt(
        &self,
        snapshot: &mut ApiKeySnapshot,
        request_id: &str,
        model: &str,
        path: &str,
        replayable: &mut ReplayableRequest,
        previous_status: Option<StatusCode>,
    ) -> Result<(), SupplyError> {
        if uuid::Uuid::parse_str(request_id).is_err() {
            return Err(SupplyError(
                StatusCode::BAD_REQUEST,
                "supply_request_id_must_be_uuid",
            ));
        }
        let mut body: Value = serde_json::from_slice(replayable.body())
            .map_err(|_| SupplyError(StatusCode::BAD_REQUEST, "invalid_supply_request"))?;
        if !body.is_object()
            || ["n", "best_of"]
                .iter()
                .any(|key| body.get(key).is_some_and(|v| v.as_u64() != Some(1)))
        {
            return Err(SupplyError(
                StatusCode::BAD_REQUEST,
                "supply_requires_single_completion",
            ));
        }
        let protocol = super::request_protocol(path);
        let requested_output = crate::usage::estimate_output_budget(replayable.body());
        let input_bound = i64::try_from(replayable.body().len()).unwrap_or(i64::MAX);
        let mut payload = json!({
            "apikey_id": snapshot.apikey_id, "request_id": request_id, "model": model,
            "protocol": protocol, "max_output_tokens": requested_output, "input_bound": input_bound,
            "require_affinity": request_requires_affinity(replayable.body()),
        });
        if let Some(status) = previous_status {
            payload["previous_reservation_id"] = json!(snapshot.config.supply_reservation_id);
            payload["previous_status"] = json!(status.as_u16());
        }
        let response = self
            .client
            .post_json(&self.reserve_url, &payload, Some(request_id))
            .await
            .map_err(|_| {
                SupplyError(
                    StatusCode::SERVICE_UNAVAILABLE,
                    "supply_reservation_unavailable",
                )
            })?;
        if !response.status.is_success() {
            let status = match response.status.as_u16() {
                400 | 403 | 404 | 409 | 422 | 402 => response.status,
                _ => StatusCode::SERVICE_UNAVAILABLE,
            };
            let reason = serde_json::from_slice::<Value>(&response.body).ok();
            let reason = reason
                .as_ref()
                .and_then(|value| value.get("details"))
                .and_then(|details| details.get("reason"))
                .and_then(Value::as_str);
            let code = match (status.as_u16(), reason) {
                (402, Some("member_spend_limit_reached")) => "member_spend_limit_reached",
                (402, Some("apikey_spend_limit_reached")) => "apikey_spend_limit_reached",
                _ => match status.as_u16() {
                    402 => "insufficient_supplier_balance",
                    403 => "supplier_permission_denied",
                    404 => "supply_model_unavailable",
                    409 => "supply_request_conflict",
                    422 => "supplier_token_limit_exceeded",
                    400 => "invalid_supply_request",
                    _ => "supply_reservation_unavailable",
                },
            };
            return Err(SupplyError(status, code));
        }
        let envelope: Envelope = serde_json::from_slice(&response.body)
            .map_err(|_| SupplyError(StatusCode::BAD_GATEWAY, "invalid_supply_reservation"))?;
        if envelope.code != 0 {
            return Err(SupplyError(
                StatusCode::SERVICE_UNAVAILABLE,
                "supply_reservation_rejected",
            ));
        }
        let reservation = envelope.data.ok_or(SupplyError(
            StatusCode::BAD_GATEWAY,
            "invalid_supply_reservation",
        ))?;
        if reservation.replayed {
            return Err(SupplyError(
                StatusCode::CONFLICT,
                "supply_request_already_reserved",
            ));
        }
        let compatible = match reservation.protocol.as_str() {
            "openai" => protocol.starts_with("openai_"),
            "anthropic" => protocol == "anthropic_messages",
            "gemini" => protocol == "gemini_generate_content",
            _ => false,
        };
        if reservation.reservation_id.is_empty()
            || reservation
                .provider_id
                .parse::<u64>()
                .ok()
                .filter(|id| *id > 0)
                .is_none()
            || reservation
                .offer_id
                .parse::<u64>()
                .ok()
                .filter(|id| *id > 0)
                .is_none()
            || reservation.attempt != snapshot.config.supply_attempt.saturating_add(1)
            || reservation.affinity_version <= 0
            || reservation.api_key.is_empty()
            || reservation.base_url.is_empty()
            || reservation.upstream_model.is_empty()
            || !compatible
            || reservation.max_input_tokens < input_bound
            || reservation.max_output_tokens <= 0
            || requested_output > reservation.max_output_tokens
        {
            return Err(SupplyError(
                StatusCode::BAD_GATEWAY,
                "invalid_supply_reservation",
            ));
        }
        // Enforce a provider-side output bound even when the caller omitted it.
        set_output_limit(
            &mut body,
            path,
            reservation.max_output_tokens,
            requested_output,
        );
        let encoded = serde_json::to_vec(&body)
            .map_err(|_| SupplyError(StatusCode::BAD_REQUEST, "invalid_supply_request"))?;
        replayable.replace_body(Bytes::from(encoded));
        snapshot.config.upstream_base_url = reservation.base_url;
        snapshot.config.upstream_api_key =
            crate::identity::ProviderCredential::new(reservation.api_key);
        snapshot.config.supply_reservation_id = reservation.reservation_id;
        snapshot.config.supply_upstream_model = reservation.upstream_model;
        snapshot.config.supply_provider_id = reservation.provider_id;
        snapshot.config.supply_offer_id = reservation.offer_id;
        snapshot.config.supply_attempt = reservation.attempt;
        snapshot.config.supply_affinity_version = reservation.affinity_version;
        Ok(())
    }
}

/// Existing upstream resources require a previously established supplier.
pub(super) fn request_requires_affinity(body: &[u8]) -> bool {
    serde_json::from_slice::<Value>(body).is_ok_and(|value| has_provider_state(&value, false))
}

fn has_provider_state(value: &Value, include_creation: bool) -> bool {
    match value {
        Value::Object(fields) => fields.iter().any(|(key, value)| {
            (matches!(
                key.as_str(),
                "previous_response_id"
                    | "conversation"
                    | "cachedContent"
                    | "cached_content"
                    | "file_id"
                    | "file_uri"
                    | "fileUri"
                    | "container"
                    | "assistant_id"
                    | "thread_id"
            ) && !value.is_null())
                || (include_creation
                    && matches!(key.as_str(), "background" | "store")
                    && value == &Value::Bool(true))
                || has_provider_state(value, include_creation)
        }),
        Value::Array(values) => values
            .iter()
            .any(|value| has_provider_state(value, include_creation)),
        _ => false,
    }
}

/// Provider-owned state and hosted tools cannot be moved to another supplier.
pub(super) fn request_can_failover(body: &[u8]) -> bool {
    let Ok(value) = serde_json::from_slice::<Value>(body) else {
        return false;
    };
    if has_provider_state(&value, true) {
        return false;
    }
    value
        .get("tools")
        .and_then(Value::as_array)
        .is_none_or(|tools| {
            tools.iter().all(|tool| {
                tool.get("type").and_then(Value::as_str) == Some("function")
                    || (tool.get("type").is_none() && tool.get("input_schema").is_some())
                    || (tool.get("type").is_none()
                        && tool.get("functionDeclarations").is_some()
                        && tool.as_object().is_some_and(|object| object.len() == 1))
            })
        })
}

fn set_output_limit(body: &mut Value, path: &str, ceiling: i64, requested: i64) {
    let limit = if requested > 0 {
        requested.min(ceiling)
    } else {
        ceiling
    };
    match super::request_protocol(path) {
        "openai_chat_completions" => {
            if body.get("max_tokens").is_some() {
                body["max_tokens"] = json!(limit);
            } else {
                body["max_completion_tokens"] = json!(limit);
            }
        }
        "openai_responses" => body["max_output_tokens"] = json!(limit),
        "anthropic_messages" => body["max_tokens"] = json!(limit),
        "gemini_generate_content" => {
            if !body.get("generationConfig").is_some_and(Value::is_object) {
                body["generationConfig"] = json!({});
            }
            body["generationConfig"]["maxOutputTokens"] = json!(limit);
        }
        _ => {}
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn output_limits_use_provider_dialects_and_preserve_lower_request() {
        for (path, field) in [
            ("/v1/messages", "max_tokens"),
            ("/v1/responses", "max_output_tokens"),
            ("/v1/chat/completions", "max_completion_tokens"),
        ] {
            let mut body = json!({"model":"example"});
            set_output_limit(&mut body, path, 4096, 100);
            assert_eq!(body[field], 100);
        }
        let mut body = json!({});
        set_output_limit(&mut body, "/v1beta/models/example:generateContent", 4096, 0);
        assert_eq!(body["generationConfig"]["maxOutputTokens"], 4096);
    }
    async fn reserve_fixture(
        status: StatusCode,
        response: Value,
    ) -> (SupplyClient, tokio::task::JoinHandle<Value>) {
        use http_body_util::{BodyExt, Full};
        use hyper::{Response, service::service_fn};
        use hyper_util::rt::TokioIo;
        use std::{convert::Infallible, time::Duration};
        use tokio::net::TcpListener;
        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let address = listener.local_addr().unwrap();
        let (tx, rx) = tokio::sync::oneshot::channel();
        let response = std::sync::Arc::new(response);
        let tx = std::sync::Arc::new(std::sync::Mutex::new(Some(tx)));
        tokio::spawn(async move {
            let (stream, _) = listener.accept().await.unwrap();
            let service = service_fn(move |request: hyper::Request<hyper::body::Incoming>| {
                let response = response.clone();
                let tx = tx.clone();
                async move {
                    assert_eq!(request.uri().path(), "/inner/api/v1/supply/reserve");
                    assert_eq!(request.headers()["authorization"], "Bearer fixture-token");
                    let payload = request.into_body().collect().await.unwrap().to_bytes();
                    tx.lock()
                        .unwrap()
                        .take()
                        .unwrap()
                        .send(serde_json::from_slice::<Value>(&payload).unwrap())
                        .unwrap();
                    Ok::<_, Infallible>(
                        Response::builder()
                            .status(status)
                            .body(Full::new(Bytes::from(
                                serde_json::to_vec(&*response).unwrap(),
                            )))
                            .unwrap(),
                    )
                }
            });
            let _ = hyper::server::conn::http1::Builder::new()
                .serve_connection(TokioIo::new(stream), service)
                .await;
        });
        let client =
            PlatformHttpClient::new(Some("fixture-token"), Duration::from_secs(1), 4096).unwrap();
        (
            SupplyClient::from_report_url(
                client,
                &format!("http://{address}/inner/api/v1/gateway/usage/report"),
            )
            .unwrap(),
            tokio::spawn(async move { rx.await.unwrap() }),
        )
    }

    fn reservation_fixture() -> Value {
        json!({"code":0,"data": {"reservation_id":"fixture-reservation", "provider_id":"1", "offer_id":"2", "attempt":1, "affinity_version":1, "protocol":"openai", "base_url":"https://upstream.example", "api_key":"fixture-credential", "upstream_model":"upstream-model", "max_input_tokens":128000,"max_output_tokens":4096}})
    }
    fn request_fixture() -> ReplayableRequest {
        let (parts, _) = hyper::Request::builder()
            .uri("/v1/chat/completions")
            .body(())
            .unwrap()
            .into_parts();
        ReplayableRequest::from_parts(
            parts,
            Bytes::from_static(
                br#"{"model":"public-model","messages":[{"role":"user","content":"hello"}]}"#,
            ),
        )
    }
    #[tokio::test]
    async fn freezes_target_on_request_clone_and_sends_trusted_platform() {
        let (client, captured) = reserve_fixture(StatusCode::OK, reservation_fixture()).await;
        let original = crate::identity::valid_snapshot(7, "12", 1, 0);
        let mut snapshot = original.clone();
        let mut request = request_fixture();
        assert!(
            client
                .reserve(
                    &mut snapshot,
                    "11111111-1111-4111-8111-111111111111",
                    "public-model",
                    "/v1/chat/completions",
                    &mut request
                )
                .await
                .is_ok()
        );
        let body = captured.await.unwrap();
        assert_eq!(body["apikey_id"], 7);
        assert_eq!(body["protocol"], "openai_chat_completions");
        assert_eq!(snapshot.config.supply_reservation_id, "fixture-reservation");
        assert_eq!(snapshot.config.supply_upstream_model, "upstream-model");
        assert_eq!(
            original.config.upstream_base_url,
            "https://provider.example"
        );
        assert!(!format!("{snapshot:?}").contains("fixture-credential"));
        assert_eq!(
            serde_json::from_slice::<Value>(request.body()).unwrap()["max_completion_tokens"],
            4096
        );
    }
    #[tokio::test]
    async fn propagates_member_and_key_budget_rejections() {
        for reason in ["member_spend_limit_reached", "apikey_spend_limit_reached"] {
            let (client, _) = reserve_fixture(
                StatusCode::PAYMENT_REQUIRED,
                json!({"code":402,"details":{"reason":reason,"period_days":7}}),
            )
            .await;
            let mut snapshot = crate::identity::valid_snapshot(7, "12", 1, 0);
            let mut request = request_fixture();
            let error = client
                .reserve(
                    &mut snapshot,
                    "11111111-1111-4111-8111-111111111111",
                    "public-model",
                    "/v1/chat/completions",
                    &mut request,
                )
                .await
                .err()
                .unwrap();
            assert_eq!(error.0, StatusCode::PAYMENT_REQUIRED);
            assert_eq!(error.1, reason);
            assert!(snapshot.config.supply_reservation_id.is_empty());
        }
    }

    #[tokio::test]
    async fn rejects_replay_and_low_balance_without_reusing_legacy_target() {
        for (status, body, expected) in [
            (
                StatusCode::PAYMENT_REQUIRED,
                json!({"code":402}),
                StatusCode::PAYMENT_REQUIRED,
            ),
            (
                StatusCode::OK,
                {
                    let mut x = reservation_fixture();
                    x["data"]["replayed"] = json!(true);
                    x
                },
                StatusCode::CONFLICT,
            ),
        ] {
            let (client, _) = reserve_fixture(status, body).await;
            let mut snapshot = crate::identity::valid_snapshot(7, "12", 1, 0);
            let mut request = request_fixture();
            let result = client
                .reserve(
                    &mut snapshot,
                    "11111111-1111-4111-8111-111111111111",
                    "public-model",
                    "/v1/chat/completions",
                    &mut request,
                )
                .await;
            assert_eq!(result.err().unwrap().0, expected);
            assert!(snapshot.config.supply_reservation_id.is_empty());
        }
    }
}
#[test]
fn provider_state_requires_existing_binding_and_disallows_failover() {
    for body in [
        json!({"previous_response_id":"resp-1"}),
        json!({"conversation":"conv-1"}),
        json!({"input":[{"file_id":"file-1"}]}),
        json!({"cachedContent":"cached-1"}),
    ] {
        let bytes = serde_json::to_vec(&body).unwrap();
        assert!(request_requires_affinity(&bytes));
        assert!(!request_can_failover(&bytes));
    }
    for body in [
        json!({"background":true}),
        json!({"tools":[{"type":"web_search"}]}),
    ] {
        let bytes = serde_json::to_vec(&body).unwrap();
        assert!(!request_requires_affinity(&bytes));
        assert!(!request_can_failover(&bytes));
    }
    assert!(request_can_failover(
        br#"{"tools":[{"type":"function","function":{"name":"weather"}}]}"#
    ));
}
