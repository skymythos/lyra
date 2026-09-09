//! Workspace-owned supply reservations. Prices and monetary decisions stay in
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
            "supplier_permission_denied" => {
                "This API key cannot use the requested Workspace supply"
            }
            "supply_model_unavailable" => "No compatible supplier is configured for this model",
            "supply_request_already_reserved" | "supply_request_conflict" => {
                "This request already has a supplier reservation; use a new request ID for a new inference"
            }
            "supplier_token_limit_exceeded" => {
                "The request exceeds the configured supplier token limit"
            }
            "supply_managed_search_not_supported" => {
                "Workspace supply currently supports one inference per reservation; managed multi-call WebSearch is unavailable"
            }
            "supply_requires_single_completion" => {
                "Workspace supply supports one completion per request"
            }
            "supply_request_id_must_be_uuid" => {
                "Workspace supply requires a UUID request ID; omit X-Request-ID to generate one"
            }
            "invalid_supply_request" => "The request is invalid for Workspace supply",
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
        url.set_path(&format!("{prefix}/workspace-supply/reserve"));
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
        let response = self.client.post_json(&self.reserve_url, &json!({
            "workspace_id": snapshot.config.workspace_id.parse::<i64>().map_err(|_| SupplyError(StatusCode::BAD_GATEWAY, "invalid_workspace_identity"))?,
            "apikey_id": snapshot.apikey_id, "request_id": request_id, "model": model,
            "protocol": protocol, "max_output_tokens": requested_output, "input_bound": input_bound,
        }), Some(request_id)).await.map_err(|_| SupplyError(StatusCode::SERVICE_UNAVAILABLE, "supply_reservation_unavailable"))?;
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
        Ok(())
    }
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
                    assert_eq!(
                        request.uri().path(),
                        "/inner/api/v1/workspace-supply/reserve"
                    );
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
        json!({"code":0,"data": {"reservation_id":"fixture-reservation", "protocol":"openai", "base_url":"https://upstream.example", "api_key":"fixture-credential", "upstream_model":"upstream-model", "max_input_tokens":128000,"max_output_tokens":4096}})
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
    async fn freezes_target_on_request_clone_and_sends_trusted_workspace() {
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
        assert_eq!(body["workspace_id"], 12);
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
