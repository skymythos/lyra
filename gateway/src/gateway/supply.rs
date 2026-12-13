//! Platform supply reservations. Prices and monetary decisions stay in
//! Control Plane; only the frozen target and reservation identity cross here.
use super::decision_adapter::wire::{self, PreparedDecision};
use super::protocol_adapter::{
    AdapterKind, MAX_CONVERTED_REQUEST_BYTES, MAX_UPSTREAM_MODEL_BYTES, RequestProfile,
    ResponseContext, convert_request, preflight_with_stream,
};
use crate::provider::transport::{ProviderProtocol, ProviderTarget, ReplayableRequest};
use crate::{
    adapters::platform_http::PlatformHttpClient,
    identity::{ApiKeySnapshot, SupplyRequestBudget},
};
use bytes::Bytes;
use http_body_util::Full;
use hyper::{Request, StatusCode, body::Body};
use serde::Deserialize;
use serde_json::{Value, json};
use std::sync::Arc;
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
    contract_version: u32,
    entry_protocol: String,
    upstream_protocol: String,
    conversion_contract: String,
    #[serde(default)]
    budget_mode: String,
    stream: bool,
    reservation_id: String,
    provider_id: String,
    offer_id: String,
    attempt: u32,
    affinity_version: i64,
    replayed: bool,
    protocol: String,
    base_url: String,
    api_key: String,
    upstream_model: String,
    max_input_tokens: i64,
    max_output_tokens: i64,
}

// The prepared HTTP request may contain credentials, so these types intentionally
// do not implement Debug. Each attempt gets fresh bytes from the frozen plan.
pub(super) struct SupplyDispatch {
    pub(super) request: Option<Request<Full<Bytes>>>,
    pub(super) conversion: Option<ResponseConversion>,
    pub(super) decision: Option<DecisionDispatch>,
    plan: Option<Arc<SupplyRequestPlan>>,
}

#[derive(Clone)]
pub(super) struct DecisionDispatch {
    pub(super) prepared: PreparedDecision,
    pub(super) input_ceiling: i64,
    pub(super) upstream_protocol: String,
}

#[derive(Clone)]
pub(super) struct ResponseConversion {
    pub(super) kind: AdapterKind,
    pub(super) context: Option<ResponseContext>,
}

pub(super) enum SupplyRouting {
    NativeOnly,
    TextConversion { stream_enabled: bool },
}

struct SupplyRequestPlan {
    original: ReplayableRequest,
    path: String,
    entry_protocol: &'static str,
    profile: RequestProfile,
    input_bound: i64,
    requested_output: Option<i64>,
    stream: bool,
    require_affinity: bool,
}

impl SupplyRequestPlan {
    fn new(
        path: &str,
        original: &ReplayableRequest,
        routing: SupplyRouting,
    ) -> Result<Self, SupplyError> {
        let body: Value = serde_json::from_slice(original.body())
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
        let entry_protocol = super::request_protocol(path);
        if native_supply_family(entry_protocol).is_none() {
            return Err(SupplyError(
                StatusCode::BAD_REQUEST,
                "invalid_supply_request",
            ));
        }
        let stream = crate::usage::is_stream_request(
            crate::usage::detect_family(path),
            path,
            original.body(),
        );
        let require_affinity = request_requires_affinity(original.body());
        let mut profile = preflight_with_stream(
            path,
            original.body(),
            matches!(
                routing,
                SupplyRouting::TextConversion {
                    stream_enabled: true
                }
            ),
        );
        if matches!(routing, SupplyRouting::NativeOnly)
            || require_affinity
            || !original.supports_text_conversion()
        {
            profile.restrict_to_native();
        }
        let input_bound = profile.input_bound(original.body().len());
        let output = crate::usage::estimate_output_budget(original.body());
        Ok(Self {
            original: original.clone(),
            path: path.to_owned(),
            entry_protocol,
            profile,
            input_bound,
            requested_output: (output > 0).then_some(output),
            stream,
            require_affinity,
        })
    }
}

pub(super) struct SupplyError(pub StatusCode, pub &'static str);

impl SupplyError {
    fn reservation(status: StatusCode, body: &[u8]) -> Self {
        let status = match status.as_u16() {
            400 | 403 | 404 | 409 | 422 | 402 => status,
            _ => StatusCode::SERVICE_UNAVAILABLE,
        };
        let reason = serde_json::from_slice::<Value>(body).ok();
        let reason = reason
            .as_ref()
            .and_then(|value| value.get("details"))
            .and_then(|details| details.get("reason"))
            .and_then(Value::as_str);
        let code = match (status.as_u16(), reason) {
            (403, Some("model_protocol_unsupported")) => "model_protocol_unsupported",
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
        Self(status, code)
    }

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
            "model_protocol_unsupported" => "This model does not expose the requested protocol",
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
            "supply_dispatch_unavailable" => {
                "Supplier dispatch could not be confirmed; no inference was sent"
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
        url.set_path(&format!("{prefix}/supply/reserve-v2"));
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
        replayable: &ReplayableRequest,
        routing: SupplyRouting,
    ) -> Result<SupplyDispatch, SupplyError> {
        let plan = Arc::new(SupplyRequestPlan::new(path, replayable, routing)?);
        tracing::debug!(
            target: "gateway.route", event = "route.preflight",
            request_profile = plan.profile.classification(),
            candidate_count = plan.profile.candidate_count(),
            "supplier request preflight completed"
        );
        self.reserve_attempt(snapshot, request_id, model, plan, None)
            .await
    }

    pub(super) async fn reserve_decision(
        &self,
        snapshot: &mut ApiKeySnapshot,
        request_id: &str,
        model: &str,
        path: &str,
        original: &ReplayableRequest,
    ) -> Result<SupplyDispatch, SupplyError> {
        let entry = super::request_protocol(path);
        if !matches!(entry, "openai_decisions" | "typesafe_systemone")
            || !original.supports_text_conversion()
            || uuid::Uuid::parse_str(request_id).is_err()
        {
            return Err(SupplyError(
                StatusCode::BAD_REQUEST,
                "invalid_supply_request",
            ));
        }
        let body: Value = serde_json::from_slice(original.body())
            .map_err(|_| SupplyError(StatusCode::BAD_REQUEST, "invalid_supply_request"))?;
        wire::prepare(entry, entry, &body, model)
            .map_err(|_| SupplyError(StatusCode::BAD_REQUEST, "invalid_supply_request"))?;
        let alternate = if entry == "openai_decisions" {
            "typesafe_systemone"
        } else {
            "openai_decisions"
        };
        let mut candidates = vec![entry];
        if original.body().len() <= MAX_CONVERTED_REQUEST_BYTES
            && wire::prepare(entry, alternate, &body, "probe").is_ok()
        {
            candidates.push(alternate);
        }
        let conversion_contract = if candidates.len() == 2 {
            "decision-text-v1"
        } else {
            ""
        };
        let cache_write_ttl = if candidates.contains(&"openai_decisions") {
            "30m"
        } else {
            ""
        };
        let payload = json!({
            "apikey_id": snapshot.apikey_id,
            "request_id": request_id,
            "model": model,
            "entry_protocol": entry,
            "candidate_protocols": candidates,
            "conversion_contract": conversion_contract,
            "budget_mode": "decision_input",
            "cache_write_ttl": cache_write_ttl,
            "stream": false,
            "input_bound": null,
            "max_output_tokens": null,
            "require_affinity": false,
        });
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
            return Err(SupplyError::reservation(response.status, &response.body));
        }
        let envelope: Envelope = serde_json::from_slice(&response.body)
            .map_err(|_| SupplyError(StatusCode::BAD_GATEWAY, "invalid_supply_reservation"))?;
        let reservation = envelope.data.ok_or(SupplyError(
            StatusCode::BAD_GATEWAY,
            "invalid_supply_reservation",
        ))?;
        let family = decision_supply_family(&reservation.upstream_protocol);
        if envelope.code != 0
            || reservation.contract_version != 2
            || reservation.budget_mode != "decision_input"
            || reservation.entry_protocol != entry
            || !candidates
                .iter()
                .any(|candidate| *candidate == reservation.upstream_protocol)
            || reservation.conversion_contract != conversion_contract
            || reservation.stream
            || reservation.protocol != family.unwrap_or_default()
            || uuid::Uuid::parse_str(&reservation.reservation_id).is_err()
            || reservation
                .provider_id
                .parse::<i64>()
                .ok()
                .is_none_or(|id| id <= 0)
            || reservation
                .offer_id
                .parse::<i64>()
                .ok()
                .is_none_or(|id| id <= 0)
            || reservation.attempt != 1
            || reservation.affinity_version <= 0
            || reservation.replayed
            || reservation.api_key.trim().is_empty()
            || !valid_supply_target(&reservation.base_url)
            || reservation.upstream_model.trim().is_empty()
            || reservation.upstream_model.len() > MAX_UPSTREAM_MODEL_BYTES
            || reservation.max_input_tokens <= 0
            || reservation.max_output_tokens != 0
        {
            return Err(SupplyError(
                StatusCode::BAD_GATEWAY,
                "invalid_supply_reservation",
            ));
        }
        snapshot.config.upstream_base_url = reservation.base_url.clone();
        snapshot.config.upstream_api_key =
            crate::identity::ProviderCredential::new(reservation.api_key.clone());
        snapshot.config.supply_reservation_id = reservation.reservation_id;
        snapshot.config.supply_upstream_model = reservation.upstream_model.clone();
        snapshot.config.supply_provider_id = reservation.provider_id;
        snapshot.config.supply_offer_id = reservation.offer_id;
        snapshot.config.supply_attempt = reservation.attempt;
        snapshot.config.supply_affinity_version = reservation.affinity_version;
        let prepared = wire::prepare(
            entry,
            &reservation.upstream_protocol,
            &body,
            &reservation.upstream_model,
        )
        .map_err(|_| SupplyError(StatusCode::BAD_GATEWAY, "invalid_supply_conversion"))?;
        let encoded = serde_json::to_vec(&prepared.body)
            .map_err(|_| SupplyError(StatusCode::BAD_GATEWAY, "invalid_supply_conversion"))?;
        if reservation.upstream_protocol != entry && encoded.len() > MAX_CONVERTED_REQUEST_BYTES {
            return Err(SupplyError(
                StatusCode::BAD_GATEWAY,
                "invalid_supply_conversion",
            ));
        }
        let target_protocol =
            ProviderProtocol::classify(&reservation.upstream_protocol, prepared.upstream_path);
        let request = original
            .converted(
                prepared.upstream_path,
                Bytes::from(encoded),
                target_protocol,
            )
            .and_then(|request| {
                request.attempt(
                    ProviderTarget {
                        base_url: &reservation.base_url,
                        credential: &reservation.api_key,
                        user_id: &snapshot.config.user_id,
                        protocol: target_protocol,
                        request_id: None,
                    },
                    None,
                )
            })
            .map_err(|_| SupplyError(StatusCode::BAD_GATEWAY, "invalid_supply_conversion"))?;
        Ok(SupplyDispatch {
            request: Some(request),
            conversion: None,
            decision: Some(DecisionDispatch {
                prepared,
                input_ceiling: reservation.max_input_tokens,
                upstream_protocol: reservation.upstream_protocol,
            }),
            plan: None,
        })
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
            .strip_suffix("/reserve-v2")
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
        if response.status == StatusCode::FORBIDDEN {
            return Err(SupplyError::reservation(response.status, &response.body));
        }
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
        previous: &SupplyDispatch,
        previous_status: StatusCode,
    ) -> Result<SupplyDispatch, SupplyError> {
        if snapshot.config.supply_reservation_id.is_empty()
            || snapshot.config.supply_request_budget.is_none()
            || previous.plan.is_none()
            || !matches!(previous_status.as_u16(), 429 | 503)
        {
            return Err(SupplyError(StatusCode::BAD_REQUEST, "invalid_supply_retry"));
        }
        self.reserve_attempt(
            snapshot,
            request_id,
            model,
            previous
                .plan
                .as_ref()
                .expect("normal retry has a plan")
                .clone(),
            Some(previous_status),
        )
        .await
    }

    async fn reserve_attempt(
        &self,
        snapshot: &mut ApiKeySnapshot,
        request_id: &str,
        model: &str,
        plan: Arc<SupplyRequestPlan>,
        previous_status: Option<StatusCode>,
    ) -> Result<SupplyDispatch, SupplyError> {
        if uuid::Uuid::parse_str(request_id).is_err() {
            return Err(SupplyError(
                StatusCode::BAD_REQUEST,
                "supply_request_id_must_be_uuid",
            ));
        }
        let protocol = plan.entry_protocol;
        let input_bound = plan.input_bound;
        let requested_output = plan.requested_output;
        let previous_budget = if previous_status.is_some() {
            let budget = snapshot
                .config
                .supply_request_budget
                .clone()
                .ok_or(SupplyError(StatusCode::BAD_REQUEST, "invalid_supply_retry"))?;
            if budget.input_bound != input_bound
                || budget.requested_max_output_tokens != requested_output
            {
                return Err(SupplyError(StatusCode::BAD_REQUEST, "invalid_supply_retry"));
            }
            Some(budget)
        } else {
            None
        };
        let mut payload = json!({
            "apikey_id": snapshot.apikey_id, "request_id": request_id, "model": model,
            "entry_protocol": protocol, "candidate_protocols": plan.profile.candidates(),
            "conversion_contract": plan.profile.conversion_contract(), "stream": plan.stream,
            "max_output_tokens": requested_output, "input_bound": input_bound,
            "require_affinity": plan.require_affinity,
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
            // A missing route and a business-level 404 are indistinguishable on
            // old control planes. Never retry v1 after a v2 rejection: that could
            // bypass authorization or reserve the same request twice.
            return Err(SupplyError::reservation(response.status, &response.body));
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
        let upstream_protocol = plan
            .profile
            .candidates()
            .iter()
            .copied()
            .find(|candidate| *candidate == reservation.upstream_protocol)
            .ok_or(SupplyError(
                StatusCode::BAD_GATEWAY,
                "invalid_supply_reservation",
            ))?;
        let family = native_supply_family(upstream_protocol).ok_or(SupplyError(
            StatusCode::BAD_GATEWAY,
            "invalid_supply_reservation",
        ))?;
        if reservation.contract_version != 2
            || !reservation.budget_mode.is_empty()
            || reservation.entry_protocol != protocol
            || reservation.conversion_contract != plan.profile.conversion_contract()
            || reservation.stream != plan.stream
            || reservation.protocol != family
            || uuid::Uuid::parse_str(&reservation.reservation_id).is_err()
            || reservation
                .provider_id
                .parse::<i64>()
                .ok()
                .filter(|id| *id > 0)
                .is_none()
            || reservation
                .offer_id
                .parse::<i64>()
                .ok()
                .filter(|id| *id > 0)
                .is_none()
            || reservation.attempt != snapshot.config.supply_attempt.saturating_add(1)
            || reservation.affinity_version <= 0
            || reservation.api_key.trim().is_empty()
            || !valid_supply_target(&reservation.base_url)
            || reservation.upstream_model.trim().is_empty()
            || (!plan.profile.conversion_contract().is_empty()
                && reservation.upstream_model.len() > MAX_UPSTREAM_MODEL_BYTES)
            || reservation.max_input_tokens != input_bound
            || reservation.max_output_tokens <= 0
            || requested_output.is_some_and(|limit| limit != reservation.max_output_tokens)
            || previous_budget.as_ref().is_some_and(|budget| {
                budget.resolved_max_output_tokens != reservation.max_output_tokens
            })
        {
            return Err(SupplyError(
                StatusCode::BAD_GATEWAY,
                "invalid_supply_reservation",
            ));
        }
        if reservation.replayed {
            return Err(SupplyError(
                StatusCode::CONFLICT,
                "supply_request_already_reserved",
            ));
        }
        // Complete every fallible encoding/auth/URL rewrite before claiming
        // this reservation, then publish the new dispatch target atomically.
        let mut body: Value = serde_json::from_slice(plan.original.body())
            .map_err(|_| SupplyError(StatusCode::BAD_REQUEST, "invalid_supply_request"))?;
        set_output_limit(
            &mut body,
            &plan.path,
            reservation.max_output_tokens,
            requested_output.unwrap_or(0),
        );
        let encoded = serde_json::to_vec(&body)
            .map_err(|_| SupplyError(StatusCode::BAD_REQUEST, "invalid_supply_request"))?;
        let target_protocol = ProviderProtocol::classify(upstream_protocol, &plan.path);
        let adapter = plan.profile.adapter_for(upstream_protocol);
        let (prepared, conversion) = if let Some(kind) = adapter {
            let converted = convert_request(kind, &encoded)
                .map_err(|_| SupplyError(StatusCode::BAD_GATEWAY, "invalid_supply_conversion"))?;
            if converted.body.len() > MAX_CONVERTED_REQUEST_BYTES {
                return Err(SupplyError(
                    StatusCode::BAD_GATEWAY,
                    "invalid_supply_conversion",
                ));
            }
            let request = plan
                .original
                .converted(kind.upstream_path(), converted.body, target_protocol)
                .map_err(|_| SupplyError(StatusCode::BAD_GATEWAY, "invalid_supply_conversion"))?;
            (
                request,
                Some(ResponseConversion {
                    kind,
                    context: converted.response_context,
                }),
            )
        } else {
            if upstream_protocol != protocol {
                return Err(SupplyError(
                    StatusCode::BAD_GATEWAY,
                    "invalid_supply_conversion",
                ));
            }
            let mut request = plan.original.clone();
            request.replace_body(Bytes::from(encoded));
            (request, None)
        };
        let request = prepared
            .attempt(
                ProviderTarget {
                    base_url: &reservation.base_url,
                    credential: &reservation.api_key,
                    user_id: &snapshot.config.user_id,
                    protocol: target_protocol,
                    request_id: None,
                },
                Some(&reservation.upstream_model),
            )
            .map_err(|_| SupplyError(StatusCode::BAD_GATEWAY, "invalid_supply_reservation"))?;
        if !plan.profile.conversion_contract().is_empty()
            && request
                .body()
                .size_hint()
                .exact()
                .is_none_or(|size| size > input_bound as u64)
        {
            return Err(SupplyError(
                StatusCode::BAD_GATEWAY,
                "invalid_supply_conversion",
            ));
        }
        tracing::info!(
            target: "gateway.route", event = "route.selected", request_id,
            client_protocol = protocol, upstream_protocol,
            execution_mode = if conversion.is_some() { "converted" } else { "native" },
            provider_id = reservation.provider_id.as_str(), offer_id = reservation.offer_id.as_str(),
            "supplier route selected"
        );
        snapshot.config.upstream_base_url = reservation.base_url;
        snapshot.config.upstream_api_key =
            crate::identity::ProviderCredential::new(reservation.api_key);
        snapshot.config.supply_reservation_id = reservation.reservation_id;
        snapshot.config.supply_upstream_model = reservation.upstream_model;
        snapshot.config.supply_provider_id = reservation.provider_id;
        snapshot.config.supply_offer_id = reservation.offer_id;
        snapshot.config.supply_attempt = reservation.attempt;
        snapshot.config.supply_affinity_version = reservation.affinity_version;
        snapshot.config.supply_request_budget = Some(SupplyRequestBudget {
            input_bound,
            requested_max_output_tokens: requested_output,
            resolved_max_output_tokens: reservation.max_output_tokens,
        });
        Ok(SupplyDispatch {
            request: Some(request),
            conversion,
            decision: None,
            plan: Some(plan),
        })
    }
}

fn native_supply_family(protocol: &str) -> Option<&'static str> {
    match protocol {
        "openai_chat_completions" | "openai_responses" | "openai_embeddings" => Some("openai"),
        "anthropic_messages" => Some("anthropic"),
        "gemini_generate_content" => Some("gemini"),
        _ => None,
    }
}

fn decision_supply_family(protocol: &str) -> Option<&'static str> {
    match protocol {
        "openai_decisions" => Some("openai"),
        "typesafe_systemone" => Some("typesafe"),
        _ => None,
    }
}

fn valid_supply_target(raw: &str) -> bool {
    Url::parse(raw).is_ok_and(|url| {
        matches!(url.scheme(), "http" | "https")
            && url.host_str().is_some()
            && url.username().is_empty()
            && url.password().is_none()
            && url.query().is_none()
            && url.fragment().is_none()
    })
}

/// Existing upstream resources require a previously established supplier.
pub(super) fn request_requires_affinity(body: &[u8]) -> bool {
    serde_json::from_slice::<Value>(body).is_ok_and(|value| has_provider_state(&value, false))
}

fn has_provider_state(value: &Value, include_creation: bool) -> bool {
    state_fields(value, include_creation, true)
}

fn state_fields(value: &Value, include_creation: bool, root: bool) -> bool {
    match value {
        Value::Object(fields) => fields.iter().any(|(key, value)| {
            if root
                && ((key == "text" && fields.contains_key("input"))
                    || (key == "output_config" && fields.contains_key("messages")))
                && let Some(options) = value.as_object()
                && let Some(format) = options.get("format").and_then(Value::as_object)
                && format.get("type").and_then(Value::as_str) == Some("json_schema")
            {
                return options.iter().any(|(name, v)| {
                    if name == "format" {
                        format
                            .iter()
                            .any(|(k, v)| k != "schema" && state_field(k, v, include_creation))
                    } else {
                        state_field(name, v, include_creation)
                    }
                });
            }
            if root
                && key == "client_metadata"
                && fields.contains_key("input")
                && let Some(metadata) = value.as_object()
            {
                return metadata.iter().any(|(name, v)| {
                    !(name == "thread_id" && v.is_string())
                        && state_field(name, v, include_creation)
                });
            }
            state_field(key, value, include_creation)
        }),
        Value::Array(values) => values
            .iter()
            .any(|v| state_fields(v, include_creation, false)),
        _ => false,
    }
}

fn state_field(key: &str, value: &Value, include_creation: bool) -> bool {
    (matches!(
        key,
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
            && matches!(key, "background" | "store")
            && value == &Value::Bool(true))
        || state_fields(value, include_creation, false)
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
    use http_body_util::BodyExt;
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
                    assert_eq!(request.uri().path(), "/inner/api/v1/supply/reserve-v2");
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
        json!({"code":0,"data": {"contract_version":2, "entry_protocol":"openai_chat_completions", "upstream_protocol":"openai_chat_completions", "conversion_contract":"", "stream":false, "replayed":false, "reservation_id":"00000000-0000-4000-8000-000000000001", "provider_id":"1", "offer_id":"2", "attempt":1, "affinity_version":1, "protocol":"openai", "base_url":"https://upstream.example", "api_key":"fixture-credential", "upstream_model":"upstream-model", "max_input_tokens":request_fixture().body().len(),"max_output_tokens":4096}})
    }
    fn request_fixture() -> ReplayableRequest {
        request_fixture_for_path("/v1/chat/completions")
    }

    fn request_fixture_for_path(path: &str) -> ReplayableRequest {
        let (parts, _) = hyper::Request::builder()
            .uri(path)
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

    #[test]
    fn stream_dispatch_requires_explicit_opt_in() {
        let (parts, _) = hyper::Request::builder()
            .method("POST")
            .uri("/v1/responses")
            .header("content-type", "application/json")
            .body(())
            .unwrap()
            .into_parts();
        let request = ReplayableRequest::from_parts(
            parts,
            Bytes::from_static(br#"{"model":"m","input":"hello","stream":true}"#),
        );
        let disabled = SupplyRequestPlan::new(
            "/v1/responses",
            &request,
            SupplyRouting::TextConversion {
                stream_enabled: false,
            },
        )
        .unwrap_or_else(|_| panic!("valid request plan"));
        assert_eq!(disabled.profile.candidates(), &["openai_responses"]);
        let native = SupplyRequestPlan::new("/v1/responses", &request, SupplyRouting::NativeOnly)
            .unwrap_or_else(|_| panic!("valid native request plan"));
        assert_eq!(native.profile.candidates(), &["openai_responses"]);
        assert_ne!(native.profile.conversion_contract(), "text-v1");
        let plan = SupplyRequestPlan::new(
            "/v1/responses",
            &request,
            SupplyRouting::TextConversion {
                stream_enabled: true,
            },
        )
        .ok()
        .expect("valid request plan");
        assert!(plan.stream);
        assert_eq!(
            plan.profile.candidates(),
            &[
                "openai_responses",
                "anthropic_messages",
                "openai_chat_completions"
            ]
        );
        assert_eq!(plan.profile.conversion_contract(), "text-v1");
    }

    #[tokio::test]
    async fn decision_reservations_use_offer_input_budget_and_actual_supplier_protocol() {
        for (entry, upstream, path, body) in [
            (
                "openai_decisions",
                "openai_decisions",
                "/v1/decisions",
                json!({"model":"public-model","input":"ticket","questions":[{"type":"predicate","name":"urgent","instructions":"urgent?"}]}),
            ),
            (
                "openai_decisions",
                "typesafe_systemone",
                "/v1/decisions",
                json!({"model":"public-model","input":"ticket","questions":[{"type":"predicate","name":"urgent","instructions":"urgent?"}]}),
            ),
            (
                "typesafe_systemone",
                "typesafe_systemone",
                "/v1/systemone",
                json!({"model":"public-model","state":"ticket","questions":{"urgent":{"type":"noul","instructions":"urgent?"}}}),
            ),
            (
                "typesafe_systemone",
                "openai_decisions",
                "/v1/systemone",
                json!({"model":"public-model","state":"ticket","questions":{"urgent":{"type":"noul","instructions":"urgent?"}}}),
            ),
        ] {
            let contract = "decision-text-v1";
            let family = decision_supply_family(upstream).unwrap();
            let response = json!({"code":0,"data":{
                "contract_version":2,"entry_protocol":entry,"upstream_protocol":upstream,
                "conversion_contract":contract,"budget_mode":"decision_input","stream":false,
                "replayed":false,"reservation_id":"00000000-0000-4000-8000-000000000001",
                "provider_id":"1","offer_id":"2","attempt":1,"affinity_version":1,
                "protocol":family,"base_url":"https://upstream.example","api_key":"fixture-credential",
                "upstream_model":"upstream-model","max_input_tokens":5000,"max_output_tokens":0
            }});
            let (client, captured) = reserve_fixture(StatusCode::OK, response).await;
            let (parts, _) = hyper::Request::builder()
                .method("POST")
                .uri(path)
                .body(())
                .unwrap()
                .into_parts();
            let replayable = ReplayableRequest::from_parts(
                parts,
                Bytes::from(serde_json::to_vec(&body).unwrap()),
            );
            let mut snapshot = crate::identity::valid_snapshot(7, "12", 1, 0);
            let mut dispatch = client
                .reserve_decision(
                    &mut snapshot,
                    "11111111-1111-4111-8111-111111111111",
                    "public-model",
                    path,
                    &replayable,
                )
                .await
                .ok()
                .expect("valid decision reservation");
            let payload = captured.await.unwrap();
            assert_eq!(payload["budget_mode"], "decision_input");
            assert!(payload["input_bound"].is_null());
            assert!(payload["max_output_tokens"].is_null());
            assert_eq!(payload["cache_write_ttl"], "30m");
            assert_eq!(payload["conversion_contract"], "decision-text-v1");
            assert_eq!(
                payload["candidate_protocols"],
                json!([
                    entry,
                    if entry == "openai_decisions" {
                        "typesafe_systemone"
                    } else {
                        "openai_decisions"
                    }
                ])
            );
            assert!(snapshot.config.supply_request_budget.is_none());
            assert_eq!(dispatch.decision.as_ref().unwrap().input_ceiling, 5000);
            assert_eq!(
                dispatch.decision.as_ref().unwrap().upstream_protocol,
                upstream
            );
            let request = dispatch.request.take().unwrap();
            assert_eq!(
                request.uri().path(),
                if upstream == "openai_decisions" {
                    "/v1/decisions"
                } else {
                    "/v1/systemone"
                }
            );
            let sent: Value =
                serde_json::from_slice(&request.into_body().collect().await.unwrap().to_bytes())
                    .unwrap();
            assert_eq!(sent["model"], "upstream-model");
            if entry != upstream {
                assert!(sent.get("questions").is_some());
            }
        }
    }

    #[tokio::test]
    async fn decision_requests_without_text_conversion_keep_native_candidate_only() {
        for (entry, path, body, ttl) in [
            (
                "openai_decisions",
                "/v1/decisions",
                json!({"model":"public-model","input":[{"role":"user","content":[{"type":"input_text","text":"ticket"}]}],"questions":[{"type":"predicate","name":"urgent","instructions":"urgent?"}]}),
                "30m",
            ),
            (
                "typesafe_systemone",
                "/v1/systemone",
                json!({"model":"public-model","state":{"ticket":"help"},"questions":{"urgent":{"type":"noul","instructions":"urgent?"}}}),
                "",
            ),
        ] {
            let response = json!({"code":0,"data":{
                "contract_version":2,"entry_protocol":entry,"upstream_protocol":entry,
                "conversion_contract":"","budget_mode":"decision_input","stream":false,
                "replayed":false,"reservation_id":"00000000-0000-4000-8000-000000000001",
                "provider_id":"1","offer_id":"2","attempt":1,"affinity_version":1,
                "protocol":decision_supply_family(entry).unwrap(),"base_url":"https://upstream.example",
                "api_key":"fixture-credential","upstream_model":"upstream-model",
                "max_input_tokens":5000,"max_output_tokens":0
            }});
            let (client, captured) = reserve_fixture(StatusCode::OK, response).await;
            let (parts, _) = hyper::Request::builder()
                .method("POST")
                .uri(path)
                .body(())
                .unwrap()
                .into_parts();
            let replayable = ReplayableRequest::from_parts(
                parts,
                Bytes::from(serde_json::to_vec(&body).unwrap()),
            );
            let mut snapshot = crate::identity::valid_snapshot(7, "12", 1, 0);
            let dispatch = client
                .reserve_decision(
                    &mut snapshot,
                    "11111111-1111-4111-8111-111111111111",
                    "public-model",
                    path,
                    &replayable,
                )
                .await
                .ok()
                .expect("native decision reservation");
            let payload = captured.await.unwrap();
            assert_eq!(payload["candidate_protocols"], json!([entry]));
            assert_eq!(payload["conversion_contract"], "");
            assert_eq!(payload["cache_write_ttl"], ttl);
            assert!(dispatch.decision.is_some());
        }
    }

    #[tokio::test]
    async fn forged_decision_budget_or_protocol_never_prepares_dispatch() {
        let body = json!({"model":"public-model","input":"ticket","questions":[{"type":"predicate","name":"urgent","instructions":"urgent?"}]});
        for (field, value) in [
            ("budget_mode", json!("")),
            ("max_input_tokens", json!(0)),
            ("max_output_tokens", json!(1)),
            ("upstream_protocol", json!("anthropic_messages")),
            ("conversion_contract", json!("text-v1")),
            ("protocol", json!("typesafe")),
        ] {
            let mut response = json!({"code":0,"data":{
                "contract_version":2,"entry_protocol":"openai_decisions","upstream_protocol":"openai_decisions",
                "conversion_contract":"decision-text-v1","budget_mode":"decision_input","stream":false,
                "replayed":false,"reservation_id":"00000000-0000-4000-8000-000000000001",
                "provider_id":"1","offer_id":"2","attempt":1,"affinity_version":1,
                "protocol":"openai","base_url":"https://upstream.example","api_key":"fixture-credential",
                "upstream_model":"upstream-model","max_input_tokens":5000,"max_output_tokens":0
            }});
            response["data"][field] = value;
            let (client, _) = reserve_fixture(StatusCode::OK, response).await;
            let (parts, _) = hyper::Request::builder()
                .method("POST")
                .uri("/v1/decisions")
                .body(())
                .unwrap()
                .into_parts();
            let request = ReplayableRequest::from_parts(
                parts,
                Bytes::from(serde_json::to_vec(&body).unwrap()),
            );
            let mut snapshot = crate::identity::valid_snapshot(7, "12", 1, 0);
            let error = client
                .reserve_decision(
                    &mut snapshot,
                    "11111111-1111-4111-8111-111111111111",
                    "public-model",
                    "/v1/decisions",
                    &request,
                )
                .await
                .err()
                .expect("forged reservation rejected");
            assert_eq!(error.0, StatusCode::BAD_GATEWAY, "{field}");
            assert!(snapshot.config.supply_reservation_id.is_empty());
        }
    }
    #[tokio::test]
    async fn freezes_target_on_request_clone_and_sends_trusted_platform() {
        let (client, captured) = reserve_fixture(StatusCode::OK, reservation_fixture()).await;
        let original = crate::identity::valid_snapshot(7, "12", 1, 0);
        let mut snapshot = original.clone();
        let request = request_fixture();
        let mut dispatch = client
            .reserve(
                &mut snapshot,
                "11111111-1111-4111-8111-111111111111",
                "public-model",
                "/v1/chat/completions",
                &request,
                SupplyRouting::TextConversion {
                    stream_enabled: false,
                },
            )
            .await
            .ok()
            .expect("valid reservation fixture");
        let body = captured.await.unwrap();
        assert_eq!(body["apikey_id"], 7);
        assert_eq!(body["entry_protocol"], "openai_chat_completions");
        assert_eq!(
            body["candidate_protocols"],
            json!(["openai_chat_completions"])
        );
        assert!(body["max_output_tokens"].is_null());
        assert_eq!(body["input_bound"], request_fixture().body().len());
        assert_eq!(
            snapshot.config.supply_reservation_id,
            "00000000-0000-4000-8000-000000000001"
        );
        assert_eq!(snapshot.config.supply_upstream_model, "upstream-model");
        assert_eq!(
            original.config.upstream_base_url,
            "https://provider.example"
        );
        assert!(!format!("{snapshot:?}").contains("fixture-credential"));
        assert_eq!(request.body(), request_fixture().body());
        let sent = dispatch
            .request
            .take()
            .unwrap()
            .into_body()
            .collect()
            .await
            .unwrap()
            .to_bytes();
        assert_eq!(
            serde_json::from_slice::<Value>(&sent).unwrap()["max_completion_tokens"],
            4096
        );
    }
    #[tokio::test]
    async fn propagates_protocol_and_budget_rejections() {
        for (status, reason) in [
            (StatusCode::PAYMENT_REQUIRED, "member_spend_limit_reached"),
            (StatusCode::PAYMENT_REQUIRED, "apikey_spend_limit_reached"),
            (StatusCode::FORBIDDEN, "model_protocol_unsupported"),
        ] {
            let (client, _) = reserve_fixture(
                status,
                json!({"code":status.as_u16(),"details":{"reason":reason,"period_days":7}}),
            )
            .await;
            let mut snapshot = crate::identity::valid_snapshot(7, "12", 1, 0);
            let request = request_fixture();
            let error = client
                .reserve(
                    &mut snapshot,
                    "11111111-1111-4111-8111-111111111111",
                    "public-model",
                    "/v1/chat/completions",
                    &request,
                    SupplyRouting::TextConversion {
                        stream_enabled: false,
                    },
                )
                .await
                .err()
                .unwrap();
            assert_eq!(error.0, status);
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
            let request = request_fixture();
            let result = client
                .reserve(
                    &mut snapshot,
                    "11111111-1111-4111-8111-111111111111",
                    "public-model",
                    "/v1/chat/completions",
                    &request,
                    SupplyRouting::TextConversion {
                        stream_enabled: false,
                    },
                )
                .await;
            assert_eq!(result.err().unwrap().0, expected);
            assert!(snapshot.config.supply_reservation_id.is_empty());
        }
    }

    #[tokio::test]
    async fn forged_v2_contracts_never_mutate_the_dispatch_target_or_request() {
        let input_bound = request_fixture().body().len();
        let cases = [
            ("contract_version", json!(1)),
            ("contract_version", Value::Null),
            ("entry_protocol", json!("openai_responses")),
            ("upstream_protocol", json!("openai_responses")),
            ("upstream_protocol", json!("anthropic_messages")),
            ("conversion_contract", json!("text-v1")),
            ("conversion_contract", Value::Null),
            ("stream", json!(true)),
            ("stream", Value::Null),
            ("protocol", json!("anthropic")),
            ("reservation_id", json!("not-a-uuid")),
            ("provider_id", json!("0")),
            ("provider_id", json!("18446744073709551615")),
            ("offer_id", json!("-1")),
            ("attempt", json!(2)),
            ("affinity_version", json!(0)),
            ("api_key", json!("")),
            ("api_key", json!("credential\ninvalid")),
            ("upstream_model", json!(" ")),
            ("base_url", json!("ftp://upstream.example")),
            ("base_url", json!("https://user:password@upstream.example")),
            ("base_url", json!("https://upstream.example?key=untrusted")),
            ("base_url", json!("https://upstream.example#fragment")),
            ("max_input_tokens", json!(input_bound - 1)),
            ("max_input_tokens", json!(input_bound + 1)),
            ("max_output_tokens", json!(0)),
            ("replayed", Value::Null),
        ];
        for (field, value) in cases {
            let mut response = reservation_fixture();
            response["data"][field] = value;
            let (client, captured) = reserve_fixture(StatusCode::OK, response).await;
            let original = crate::identity::valid_snapshot(7, "12", 1, 0);
            let mut snapshot = original.clone();
            let request = request_fixture();
            let original_body = request.body().clone();
            let error = client
                .reserve(
                    &mut snapshot,
                    "11111111-1111-4111-8111-111111111111",
                    "public-model",
                    "/v1/chat/completions",
                    &request,
                    SupplyRouting::TextConversion {
                        stream_enabled: false,
                    },
                )
                .await
                .err()
                .unwrap();
            assert_eq!(error.0, StatusCode::BAD_GATEWAY, "{field}");
            assert_eq!(snapshot, original, "{field}");
            assert_eq!(request.body(), &original_body, "{field}");
            captured.await.unwrap();
        }
    }

    #[tokio::test]
    async fn explicit_output_limits_are_frozen_exactly() {
        for returned_limit in [63, 64, 65] {
            let mut request = request_fixture();
            let mut body: Value = serde_json::from_slice(request.body()).unwrap();
            body["max_completion_tokens"] = json!(64);
            request.replace_body(Bytes::from(serde_json::to_vec(&body).unwrap()));
            let mut response = reservation_fixture();
            response["data"]["max_input_tokens"] = json!(request.body().len());
            response["data"]["max_output_tokens"] = json!(returned_limit);
            let (client, captured) = reserve_fixture(StatusCode::OK, response).await;
            let mut snapshot = crate::identity::valid_snapshot(7, "12", 1, 0);
            let result = client
                .reserve(
                    &mut snapshot,
                    "11111111-1111-4111-8111-111111111111",
                    "public-model",
                    "/v1/chat/completions",
                    &request,
                    SupplyRouting::TextConversion {
                        stream_enabled: false,
                    },
                )
                .await;
            assert_eq!(result.is_ok(), returned_limit == 64);
            assert_eq!(captured.await.unwrap()["max_output_tokens"], 64);
        }
    }

    #[tokio::test]
    async fn all_native_protocols_keep_offer_defaults_without_opening_conversion() {
        for (path, protocol, family, output_field) in [
            (
                "/v1/chat/completions",
                "openai_chat_completions",
                "openai",
                "/max_completion_tokens",
            ),
            (
                "/v1/responses",
                "openai_responses",
                "openai",
                "/max_output_tokens",
            ),
            ("/v1/embeddings", "openai_embeddings", "openai", ""),
            (
                "/v1/messages",
                "anthropic_messages",
                "anthropic",
                "/max_tokens",
            ),
            (
                "/v1beta/models/public-model:generateContent",
                "gemini_generate_content",
                "gemini",
                "/generationConfig/maxOutputTokens",
            ),
        ] {
            let mut response = reservation_fixture();
            response["data"]["entry_protocol"] = json!(protocol);
            response["data"]["upstream_protocol"] = json!(protocol);
            response["data"]["protocol"] = json!(family);
            response["data"]["max_output_tokens"] = json!(8192);
            let (client, captured) = reserve_fixture(StatusCode::OK, response).await;
            let mut snapshot = crate::identity::valid_snapshot(7, "12", 1, 0);
            let request = request_fixture_for_path(path);
            let mut dispatch = client
                .reserve(
                    &mut snapshot,
                    "11111111-1111-4111-8111-111111111111",
                    "public-model",
                    path,
                    &request,
                    SupplyRouting::TextConversion {
                        stream_enabled: false,
                    },
                )
                .await
                .ok()
                .expect("valid reservation fixture");
            let payload = captured.await.unwrap();
            assert_eq!(payload["entry_protocol"], protocol);
            assert_eq!(payload["candidate_protocols"], json!([protocol]));
            assert!(payload["max_output_tokens"].is_null());
            let sent = dispatch
                .request
                .take()
                .unwrap()
                .into_body()
                .collect()
                .await
                .unwrap()
                .to_bytes();
            let patched: Value = serde_json::from_slice(&sent).unwrap();
            if output_field.is_empty() {
                assert!(patched.get("max_output_tokens").is_none());
                assert!(patched.get("max_completion_tokens").is_none());
            } else {
                assert_eq!(patched.pointer(output_field).unwrap(), &json!(8192));
            }
            let budget = snapshot.config.supply_request_budget.unwrap();
            assert_eq!(budget.requested_max_output_tokens, None);
            assert_eq!(budget.resolved_max_output_tokens, 8192);
        }
    }

    #[tokio::test]
    async fn retry_reuses_original_bounds_and_rejects_changed_resolved_ceiling() {
        for limit in [4096, 8192] {
            let mut snapshot = crate::identity::valid_snapshot(7, "12", 1, 0);
            let request = request_fixture();
            let original_input_bound = request.body().len();
            let (client, captured) = reserve_fixture(StatusCode::OK, reservation_fixture()).await;
            let mut dispatch = client
                .reserve(
                    &mut snapshot,
                    "11111111-1111-4111-8111-111111111111",
                    "public-model",
                    "/v1/chat/completions",
                    &request,
                    SupplyRouting::TextConversion {
                        stream_enabled: false,
                    },
                )
                .await
                .ok()
                .expect("valid reservation fixture");
            captured.await.unwrap();
            assert_eq!(request.body().len(), original_input_bound);
            assert!(dispatch.request.take().is_some());
            let original_snapshot = snapshot.clone();
            let mut response = reservation_fixture();
            response["data"]["reservation_id"] = json!("00000000-0000-4000-8000-000000000002");
            response["data"]["attempt"] = json!(2);
            response["data"]["max_output_tokens"] = json!(limit);
            let (client, captured) = reserve_fixture(StatusCode::OK, response).await;
            let result = client
                .retry(
                    &mut snapshot,
                    "11111111-1111-4111-8111-111111111111",
                    "public-model",
                    &dispatch,
                    StatusCode::SERVICE_UNAVAILABLE,
                )
                .await;
            assert_eq!(result.is_ok(), limit == 4096);
            let payload = captured.await.unwrap();
            assert_eq!(payload["input_bound"], original_input_bound);
            assert!(payload["max_output_tokens"].is_null());
            assert_eq!(
                payload["previous_reservation_id"],
                original_snapshot.config.supply_reservation_id
            );
            assert_eq!(payload["previous_status"], 503);
            if limit != 4096 {
                assert_eq!(snapshot, original_snapshot);
            }
        }
    }
}
#[test]
fn structured_output_field_names_do_not_bind_provider_state() {
    let format = json!({"type":"json_schema","schema":{"type":"object","properties":{
        "file_id":{"type":"string"},"thread_id":{"type":"integer"},"conversation":{"type":"boolean"}
    },"required":["file_id","thread_id","conversation"],"additionalProperties":false}});
    for mut body in [
        json!({"input":"hello","text":{"format":format}}),
        json!({"messages":[{"role":"user","content":"hello"}],"output_config":{"format":format}}),
    ] {
        let bytes = serde_json::to_vec(&body).unwrap();
        assert!(!request_requires_affinity(&bytes));
        assert!(request_can_failover(&bytes));
        body["previous_response_id"] = json!("real-provider-reference");
        let bytes = serde_json::to_vec(&body).unwrap();
        assert!(request_requires_affinity(&bytes));
        assert!(!request_can_failover(&bytes));
    }
}

#[test]
fn provider_state_requires_existing_binding_and_disallows_failover() {
    let local = br#"{"input":"hi","client_metadata":{"thread_id":"local-session"}}"#;
    assert!(!request_requires_affinity(local));
    assert!(request_can_failover(local));
    for body in [
        json!({"previous_response_id":"resp-1"}),
        json!({"conversation":"conv-1"}),
        json!({"input":"hi","thread_id":"provider-thread"}),
        json!({"input":"hi","client_metadata":{"thread_id":"local","file_id":"upstream"}}),
        json!({"input":[{"client_metadata":{"thread_id":"nested"}}]}),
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
