//! Public Lyra forwarding creates a bounded, signed trust context; it never settles member usage.
use crate::{
    delegation::{Delegation, signing::hmac_sha256},
    gateway::{GatewayBody, RequestMetadata, protocol_error},
    identity::ApiKeySnapshot,
    provider::transport::ReplayableRequest,
};
use base64::{Engine as _, encoded_len, engine::general_purpose::URL_SAFE_NO_PAD};
use bytes::Bytes;
use futures_util::TryStreamExt;
use http_body_util::{BodyExt, StreamBody};
use hyper::{
    Response, StatusCode,
    body::{Body, Frame, SizeHint},
};
use serde_json::{Value, json};
use std::{
    collections::BTreeSet,
    error::Error,
    pin::Pin,
    sync::Arc,
    task::{Context, Poll},
    time::Duration,
};
use tokio::sync::{OwnedSemaphorePermit, Semaphore};

// Match the Engine public context/body limits and maximum published execution timeout.
const MAX_CONTEXT_BYTES: usize = 256 << 10;
const MAX_BODY_BYTES: usize = 8 << 20;
const MAX_EXECUTION_SECONDS: i64 = 1_200;
const DEFAULT_EXECUTION_SECONDS: i64 = 270;
const CONNECT_TIMEOUT: Duration = Duration::from_secs(5);
const PROVIDER_ID: &str = "lyra";
type BoxError = Box<dyn Error + Send + Sync>;

#[derive(Clone)]
pub(crate) struct LyraProxy {
    transport: EngineTransport,
    signing_key: Arc<[u8]>,
    executions: Arc<Semaphore>,
}

#[derive(Clone)]
enum EngineTransport {
    Remote {
        base: reqwest::Url,
        token: Arc<str>,
        client: reqwest::Client,
    },
    Local(Arc<lyra_engine::server::Options>),
}

struct Prepared {
    context: Vec<u8>,
    parent_request_id: String,
    timeout: Duration,
}

impl LyraProxy {
    pub(crate) fn new(
        base: &str,
        token: &str,
        signing_key: &[u8],
        max_executions: usize,
    ) -> Result<Self, BoxError> {
        let base = reqwest::Url::parse(base)?;
        if !matches!(base.scheme(), "http" | "https")
            || base.host_str().is_none()
            || !base.username().is_empty()
            || base.password().is_some()
            || base.path() != "/"
            || base.query().is_some()
            || base.fragment().is_some()
            || token.is_empty()
            || signing_key.len() < 32
            || max_executions == 0
        {
            return Err("invalid Lyra proxy configuration".into());
        }
        let client = reqwest::Client::builder()
            .no_proxy()
            .redirect(reqwest::redirect::Policy::none())
            .connect_timeout(CONNECT_TIMEOUT)
            .pool_max_idle_per_host(0)
            .build()?;
        Ok(Self {
            transport: EngineTransport::Remote {
                base,
                token: Arc::from(token),
                client,
            },
            signing_key: Arc::from(signing_key),
            executions: Arc::new(Semaphore::new(max_executions)),
        })
    }

    pub(crate) fn local(
        engine: Arc<lyra_engine::server::Options>,
        signing_key: &[u8],
        max_executions: usize,
    ) -> Self {
        Self {
            transport: EngineTransport::Local(engine),
            signing_key: Arc::from(signing_key),
            executions: Arc::new(Semaphore::new(max_executions)),
        }
    }

    pub(crate) async fn forward(
        &self,
        snapshot: &ApiKeySnapshot,
        path: &str,
        request: ReplayableRequest,
        metadata: &RequestMetadata,
    ) -> Response<GatewayBody> {
        if request.body().len() > MAX_BODY_BYTES {
            return rejection(
                path,
                metadata,
                StatusCode::PAYLOAD_TOO_LARGE,
                "Lyra request exceeds the size limit",
                "request_too_large",
            );
        }
        let permit = match self.executions.clone().try_acquire_owned() {
            Ok(permit) => permit,
            Err(_) => {
                return rejection(
                    path,
                    metadata,
                    StatusCode::TOO_MANY_REQUESTS,
                    "Lyra execution capacity reached",
                    "lyra_capacity_exceeded",
                );
            }
        };
        let prepared = match self.prepare(snapshot, path, &request, metadata) {
            Ok(prepared) => prepared,
            Err(code) => {
                return rejection(
                    path,
                    metadata,
                    StatusCode::BAD_REQUEST,
                    "Lyra model configuration is unavailable for this request",
                    code,
                );
            }
        };
        let mut headers = hyper::HeaderMap::new();
        headers.insert(
            "content-type",
            hyper::header::HeaderValue::from_static("application/json"),
        );
        if let Ok(value) = hyper::header::HeaderValue::from_str(&prepared.parent_request_id) {
            headers.insert("x-request-id", value);
        }
        // Only public protocol/session hints may cross this boundary; caller trust headers are never copied.
        for name in [
            "accept",
            "anthropic-version",
            "anthropic-beta",
            "x-lyra-session-id",
            "session-id",
            "x-claude-code-session-id",
            "x-claude-code-agent-id",
            "x-claude-code-parent-agent-id",
        ] {
            if let Some(value) = request.headers().get(name) {
                headers.insert(name, value.clone());
            }
        }
        let response = match &self.transport {
            EngineTransport::Remote {
                base,
                token,
                client,
            } => {
                let mut url = base.clone();
                url.set_path(path);
                client
                    .post(url)
                    .bearer_auth(token.as_ref())
                    .header("connection", "close")
                    .header(
                        "x-gateway-provider-context",
                        URL_SAFE_NO_PAD.encode(&prepared.context),
                    )
                    .headers(headers)
                    .timeout(prepared.timeout)
                    .body(request.body().clone())
                    .send()
                    .await
                    .ok()
                    .map(|response| {
                        let status = response.status();
                        let headers = response.headers().clone();
                        let stream = response
                            .bytes_stream()
                            .map_ok(Frame::data)
                            .map_err(|error| Box::new(error) as BoxError);
                        (
                            status,
                            headers,
                            StreamBody::new(Box::pin(stream)).boxed_unsync(),
                        )
                    })
            }
            EngineTransport::Local(engine) => {
                let Some(context) = lyra_engine::server::LocalContext::from_json(&prepared.context)
                else {
                    return rejection(
                        path,
                        metadata,
                        StatusCode::BAD_REQUEST,
                        "Lyra model configuration is unavailable for this request",
                        "invalid_lyra_context",
                    );
                };
                tokio::time::timeout(
                    prepared.timeout,
                    lyra_engine::server::execute_local(
                        engine.clone(),
                        path,
                        headers,
                        context,
                        request.body(),
                    ),
                )
                .await
                .ok()
                .map(|response| {
                    let (parts, body) = response.into_parts();
                    (
                        parts.status,
                        parts.headers,
                        body.map_err(|error| Box::new(error) as BoxError)
                            .boxed_unsync(),
                    )
                })
            }
        };
        let Some((status, headers, inner)) = response else {
            return rejection(
                path,
                metadata,
                StatusCode::BAD_GATEWAY,
                "Lyra Engine is unavailable",
                "lyra_engine_unavailable",
            );
        };
        let mut result = Response::new(crate::server::full_body(Bytes::new()));
        *result.status_mut() = status;
        for name in [
            "content-type",
            "cache-control",
            "x-accel-buffering",
            "request-id",
        ] {
            if let Some(value) = headers.get(name) {
                result
                    .headers_mut()
                    .insert(hyper::header::HeaderName::from_static(name), value.clone());
            }
        }
        if let Ok(value) = hyper::header::HeaderValue::from_str(&metadata.request_id) {
            result.headers_mut().insert("x-request-id", value);
        }
        *result.body_mut() = ExecutionBody {
            inner,
            _permit: permit,
        }
        .boxed_unsync();
        result
    }

    fn prepare(
        &self,
        snapshot: &ApiKeySnapshot,
        path: &str,
        request: &ReplayableRequest,
        metadata: &RequestMetadata,
    ) -> Result<Prepared, &'static str> {
        let protocol = match path {
            "/v1/chat/completions" => "openai_chat_completions",
            "/v1/responses" => "openai_responses",
            "/v1/messages" => "anthropic_messages",
            _ => return Err("unsupported_lyra_protocol"),
        };
        if !snapshot.config.lyra_enabled {
            return Err("lyra_disabled");
        }
        // Keep the public trace ID on the response. The delegation, report and member
        // usage share a PostgreSQL UUID, including when the caller uses an opaque ID.
        let parent_request_id = uuid::Uuid::parse_str(&metadata.request_id)
            .unwrap_or_else(|_| uuid::Uuid::now_v7())
            .to_string();
        let root: Value = serde_json::from_slice(request.body()).map_err(|_| "invalid_request")?;
        let model = root["model"].as_str().ok_or("invalid_request")?;
        let definitions: Value = serde_json::from_str(&snapshot.config.lyra_models_raw)
            .map_err(|_| "invalid_lyra_catalog")?;
        let mut definition = definitions
            .get(model)
            .filter(|v| v.is_object())
            .cloned()
            .ok_or("lyra_model_unavailable")?;
        let model_version = definition["version"]
            .as_i64()
            .filter(|v| *v > 0)
            .ok_or("invalid_lyra_catalog")?;
        // A protocol-specific grant must not carry unrelated compositions that require other models.
        if let Some(compositions) = definition.get("protocol_compositions") {
            let selected = compositions
                .get(protocol)
                .cloned()
                .ok_or("unsupported_lyra_protocol")?;
            definition["protocol_compositions"] = json!({protocol:selected});
        }
        let allowed = selected_models(&definition, protocol)?;
        let auto = definition["mode"] == "auto_v1";
        let allowed: Vec<_> = allowed
            .into_iter()
            .filter(|model| {
                snapshot.config.allows_authorized_model(model)
                    && snapshot.config.allows_model(model)
                    && (!auto || auto_member_has_protocol(snapshot, model, protocol))
            })
            .collect();
        if allowed.is_empty()
            || auto
                && (!snapshot.config.supports_protocol(model, protocol)
                    || auto_router(&definition, protocol)
                        .is_none_or(|router| !allowed.iter().any(|model| model == router)))
        {
            return Err("lyra_model_unavailable");
        }
        let max_calls = call_budget(&definition, protocol)?;
        let seconds = definition["execution_timeout_ms"]
            .as_i64()
            .filter(|ms| *ms >= 1_000)
            .map(|ms| ms.saturating_add(999) / 1_000)
            .unwrap_or(DEFAULT_EXECUTION_SECONDS)
            .min(MAX_EXECUTION_SECONDS);
        let now = chrono::Utc::now();
        let grant = Delegation {
            version: 1,
            api_key_id: snapshot.apikey_id,
            workspace_id: snapshot.config.workspace_id.clone(),
            provider_id: PROVIDER_ID.into(),
            parent_request_id: parent_request_id.clone(),
            lyra_model: model.into(),
            lyra_model_version: model_version,
            lyra_protocol: protocol.into(),
            client_ip: metadata.client_ip.clone(),
            audience: "gateway-model-call".into(),
            issued_at: now,
            expires_at: now + chrono::Duration::seconds(seconds),
            nonce: uuid::Uuid::now_v7().to_string(),
            allowed_models: allowed.clone(),
            max_calls,
        };
        let delegation = grant
            .sign(&self.signing_key)
            .map_err(|_| "invalid_lyra_context")?;
        let affinity = hmac_sha256(
            &self.signing_key,
            format!(
                "lyra-affinity-v1:{}:{}",
                snapshot.config.workspace_id, snapshot.apikey_id
            )
            .as_bytes(),
        );
        let model_protocols: serde_json::Map<_, _> = allowed
            .iter()
            .filter_map(|m| {
                snapshot.config.model_protocols.get(m).map(|protocols| {
                    (
                        m.clone(),
                        json!(
                            protocols
                                .iter()
                                .filter(|p| lyra_engine::server::supports_context_protocol(p))
                                .collect::<Vec<_>>()
                        ),
                    )
                })
            })
            .collect();
        let model_metadata: serde_json::Map<_, _> = allowed
            .iter()
            .filter_map(|m| {
                let metadata = snapshot.config.model_metadata.get(m)?;
                let projected = if auto {
                    // Price display fields and other protocols are not needed in
                    // the bounded trust header for a single Auto request.
                    let mut value = json!({"capabilities":metadata.capabilities});
                    if let Some(limits) = &metadata.protocol_limits {
                        value["protocol_limits"] = match limits.get(protocol) {
                            Some(offers) => json!({protocol:offers}),
                            None => json!({}),
                        };
                    }
                    value
                } else {
                    let mut value = json!(metadata);
                    if let Some(fields) = value.as_object_mut() {
                        fields.remove("protocol_limits");
                    }
                    value
                };
                Some((m.clone(), projected))
            })
            .collect();
        let context = json!({"version":1,"provider_id":PROVIDER_ID,"request_id":parent_request_id,"api_key_id":snapshot.apikey_id,"workspace_id":snapshot.config.workspace_id,"client_ip":metadata.client_ip,"authorized_models":allowed,"model_protocols":model_protocols,"model_metadata":model_metadata,"max_output_tokens":snapshot.config.max_output_tokens,"delegation":delegation,"affinity_key":URL_SAFE_NO_PAD.encode(affinity),"configuration":{"lyra_enabled":true,"lyra_enabled_present":true,"lyra_models_raw":{model:definition},"lyra_policy_raw":snapshot.config.lyra_policy_raw}});
        let context = serde_json::to_vec(&context).map_err(|_| "invalid_lyra_context")?;
        if encoded_len(context.len(), false).is_none_or(|len| len > MAX_CONTEXT_BYTES) {
            return Err("lyra_context_too_large");
        }
        Ok(Prepared {
            context,
            parent_request_id,
            timeout: Duration::from_secs(seconds as u64),
        })
    }
}

#[derive(Clone, Copy, Debug, Eq, PartialEq)]
pub(crate) enum GrantMode {
    Auto,
    Configured,
}

pub(crate) fn current_grant_mode(
    snapshot: &ApiKeySnapshot,
    grant: &Delegation,
) -> Option<GrantMode> {
    if !snapshot.config.lyra_enabled
        || !snapshot.config.allows_model(&grant.lyra_model)
        || !snapshot.config.allows_authorized_model(&grant.lyra_model)
        || !snapshot
            .config
            .supports_protocol(&grant.lyra_model, &grant.lyra_protocol)
    {
        return None;
    }
    let definitions: Value = serde_json::from_str(&snapshot.config.lyra_models_raw).ok()?;
    let definition = definitions.get(&grant.lyra_model)?;
    if definition["version"].as_i64() != Some(grant.lyra_model_version) {
        return None;
    }
    Some(if definition["mode"] == "auto_v1" {
        GrantMode::Auto
    } else {
        GrantMode::Configured
    })
}

/// The old snapshot only advertised entry protocols. A new snapshot lists
/// native offers explicitly, including an empty map for conversion-only supply.
pub(crate) fn auto_member_has_protocol(
    snapshot: &ApiKeySnapshot,
    model: &str,
    protocol: &str,
) -> bool {
    snapshot.config.supports_protocol(model, protocol)
        && snapshot
            .config
            .model_metadata
            .get(model)
            .and_then(|metadata| metadata.protocol_limits.as_ref())
            .is_none_or(|limits| limits.contains_key(protocol))
}

fn auto_router<'a>(definition: &'a Value, protocol: &str) -> Option<&'a str> {
    let auto = &definition["auto"];
    if auto["router_models"].is_null() {
        auto["router_model"].as_str()
    } else {
        auto["router_models"][protocol].as_str()
    }
}

fn selected_models(definition: &Value, protocol: &str) -> Result<BTreeSet<String>, &'static str> {
    let mut models: BTreeSet<String> = BTreeSet::new();
    if definition["mode"] == "auto_v1" {
        if let Some(router) = auto_router(definition, protocol) {
            models.insert(router.into());
        }
        for candidate in definition["auto"]["candidate_models"]
            .as_array()
            .ok_or("invalid_lyra_catalog")?
        {
            if candidate["api_protocols"]
                .as_array()
                .is_some_and(|p| p.iter().any(|p| p == protocol))
                && let Some(model) = candidate["model"].as_str()
            {
                models.insert(model.into());
            }
        }
    } else {
        let composition = definition
            .get("protocol_compositions")
            .and_then(|v| v.get(protocol))
            .unwrap_or(definition);
        for model in composition["candidate_models"]
            .as_array()
            .ok_or("invalid_lyra_catalog")?
        {
            models.insert(model.as_str().ok_or("invalid_lyra_catalog")?.into());
        }
        models.insert(
            composition["synthesizer_model"]
                .as_str()
                .ok_or("invalid_lyra_catalog")?
                .into(),
        );
    }
    if models
        .iter()
        .any(|m| m.is_empty() || m.starts_with("lyra/") || m.starts_with("apigo/lyra-"))
    {
        return Err("invalid_lyra_catalog");
    }
    Ok(models)
}

fn call_budget(definition: &Value, protocol: &str) -> Result<i64, &'static str> {
    if definition["mode"] == "auto_v1" {
        return Ok(3);
    }
    let composition = definition
        .get("protocol_compositions")
        .and_then(|v| v.get(protocol))
        .unwrap_or(definition);
    let count = composition["candidate_models"]
        .as_array()
        .ok_or("invalid_lyra_catalog")?
        .len();
    if count > 4 {
        return Err("invalid_lyra_catalog");
    }
    Ok(count as i64 + 1)
}

fn rejection(
    path: &str,
    metadata: &RequestMetadata,
    status: StatusCode,
    message: &str,
    code: &str,
) -> Response<GatewayBody> {
    protocol_error(path, status, message, code, &metadata.request_id).map(|body| {
        body.map_err(|never| -> BoxError { match never {} })
            .boxed_unsync()
    })
}

struct ExecutionBody {
    inner: GatewayBody,
    _permit: OwnedSemaphorePermit,
}
impl Body for ExecutionBody {
    type Data = Bytes;
    type Error = BoxError;
    fn poll_frame(
        self: Pin<&mut Self>,
        cx: &mut Context<'_>,
    ) -> Poll<Option<Result<Frame<Bytes>, BoxError>>> {
        Pin::new(&mut self.get_mut().inner).poll_frame(cx)
    }
    fn is_end_stream(&self) -> bool {
        self.inner.is_end_stream()
    }
    fn size_hint(&self) -> SizeHint {
        self.inner.size_hint()
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::identity::ApiKeySnapshotWire;
    use http_body_util::Full;
    use hyper::{Request, header::HeaderValue};
    use tokio::io::{AsyncReadExt, AsyncWriteExt};

    fn definition() -> Value {
        json!({"version":1,"source":"custom","protocol_compositions":{
            "openai_chat_completions":{"candidate_models":["a","b"],"synthesizer_model":"a"},
            "openai_responses":{"candidate_models":[],"synthesizer_model":"a"},
            "anthropic_messages":{"candidate_models":["b"],"synthesizer_model":"a"}
        }})
    }
    fn snapshot() -> ApiKeySnapshot {
        let wire: ApiKeySnapshotWire = serde_json::from_value(json!({"apikey_id":7,"config":{
            "status":"active","user_id":"user","supply_enabled":true,"workspace_id":"platform",
            "lyra_enabled":true,"lyra_models_raw":json!({"lyra/team":definition()}).to_string(),
            "authorized_models":["a","b","not-selected","lyra/team"],"authorized_models_present":true,
            "model_protocols":{"lyra/team":["openai_chat_completions","openai_responses","anthropic_messages"],"lyra/auto":["openai_responses"],"a":["openai_chat_completions","openai_responses","anthropic_messages"],"b":["openai_chat_completions","anthropic_messages"]},
            "upstream_base_url":"","upstream_api_key":"","rate_limit_contract_version":2,"rate_limit_version":1,
            "apikey_rpm_limit":0,"apikey_tpm_limit":0,"apikey_concurrency_limit":1,"generation":1
        }})).unwrap();
        wire.try_into().unwrap()
    }
    #[test]
    fn grant_requires_current_parent_model_and_protocol() {
        let mut snapshot = snapshot();
        snapshot.config.lyra_models_raw =
            json!({"lyra/team":definition(), "lyra/auto":definition()}).to_string();
        let now = chrono::Utc::now();
        let grant = Delegation {
            version: 1,
            api_key_id: 7,
            workspace_id: "platform".into(),
            provider_id: "lyra".into(),
            parent_request_id: "parent".into(),
            lyra_model: "lyra/team".into(),
            lyra_model_version: 1,
            lyra_protocol: "openai_responses".into(),
            client_ip: String::new(),
            audience: "gateway-model-call".into(),
            issued_at: now,
            expires_at: now + chrono::Duration::minutes(1),
            nonce: "nonce".into(),
            allowed_models: vec!["a".into()],
            max_calls: 1,
        };
        assert_eq!(
            current_grant_mode(&snapshot, &grant),
            Some(GrantMode::Configured)
        );
        snapshot.config.lyra_models_raw = json!({"lyra/auto":definition()}).to_string();
        assert!(snapshot.config.lyra_enabled);
        assert_eq!(current_grant_mode(&snapshot, &grant), None);
        let mut changed = definition();
        changed["version"] = json!(2);
        snapshot.config.lyra_models_raw =
            json!({"lyra/team":changed, "lyra/auto":definition()}).to_string();
        assert_eq!(current_grant_mode(&snapshot, &grant), None);
        snapshot.config.lyra_models_raw =
            json!({"lyra/team":definition(), "lyra/auto":definition()}).to_string();
        snapshot.config.model_protocols.remove("lyra/team");
        assert_eq!(current_grant_mode(&snapshot, &grant), None);
    }
    fn metadata() -> RequestMetadata {
        RequestMetadata {
            request_id: uuid::Uuid::now_v7().to_string(),
            client_ip: "127.0.0.1".into(),
            trace_id: None,
            lyra_execution_id: String::new(),
            lyra_parent_request_id: String::new(),
        }
    }
    async fn request(path: &str) -> ReplayableRequest {
        let payload = if path == "/v1/responses" {
            json!({"model":"lyra/team","input":"hello","max_output_tokens":100})
        } else {
            json!({"model":"lyra/team","messages":[{"role":"user","content":"hello"}],"max_tokens":100})
        };
        ReplayableRequest::capture(
            Request::builder()
                .method("POST")
                .uri(path)
                .header("x-gateway-provider-context", "untrusted")
                .header("x-gateway-delegation", "untrusted")
                .header("authorization", "Bearer customer-secret")
                .body(Full::new(Bytes::from(payload.to_string())))
                .unwrap(),
        )
        .await
        .unwrap()
    }
    #[tokio::test]
    async fn context_is_scoped_signed_and_uses_protocol_budget() {
        let proxy = LyraProxy::new("http://127.0.0.1:1", "engine-secret", &[9; 32], 1).unwrap();
        let metadata = metadata();
        for (path, count) in [
            ("/v1/chat/completions", 3),
            ("/v1/responses", 1),
            ("/v1/messages", 2),
        ] {
            let prepared = proxy
                .prepare(&snapshot(), path, &request(path).await, &metadata)
                .unwrap();
            let context: Value = serde_json::from_slice(&prepared.context).unwrap();
            let grant = Delegation::verify(
                context["delegation"].as_str().unwrap(),
                &[9; 32],
                chrono::Utc::now(),
            )
            .unwrap();
            assert_eq!(grant.max_calls, count);
            assert_eq!(grant.api_key_id, 7);
            assert_eq!(grant.parent_request_id, metadata.request_id);
            assert!(!grant.allowed_models.contains(&"not-selected".into()));
            assert!(context["configuration"]["lyra_models_raw"]["lyra/team"].is_object());
            let text = String::from_utf8(prepared.context).unwrap();
            assert!(!text.contains("customer-secret"));
            assert!(!text.contains("engine-secret"));
            assert!(!text.contains("untrusted"));
        }
    }
    #[tokio::test]
    async fn auto_grants_only_current_native_supply_and_projects_one_protocol() {
        let proxy = LyraProxy::new("http://127.0.0.1:1", "engine", &[9; 32], 1).unwrap();
        let mut snapshot = snapshot();
        let protocol = "anthropic_messages";
        let responses = "openai_responses";
        snapshot.config.lyra_models_raw = json!({"lyra/team":{
            "version":1,"mode":"auto_v1","auto":{"router_models":{protocol:"a"},"candidate_models":[
                {"model":"a","api_protocols":[protocol,responses]},
                {"model":"b","api_protocols":[protocol,responses]}
            ]}
        }})
        .to_string();
        let messages_offer = json!({"max_input_tokens":4096,"max_output_tokens":100});
        let responses_offer = json!({"max_input_tokens":2048,"max_output_tokens":200});
        snapshot.config.model_metadata.insert("a".into(), serde_json::from_value(json!({
            "capabilities":["coding"], "protocol_limits":{protocol:[messages_offer],responses:[responses_offer]}
        })).unwrap());
        snapshot.config.model_metadata.insert(
            "b".into(),
            serde_json::from_value(json!({
                "protocol_limits":{responses:[responses_offer]}
            }))
            .unwrap(),
        );
        let path = "/v1/messages";
        let request = request(path).await;
        let prepared = proxy
            .prepare(&snapshot, path, &request, &metadata())
            .unwrap();
        let context: Value = serde_json::from_slice(&prepared.context).unwrap();
        assert_eq!(context["authorized_models"], json!(["a"]));
        assert_eq!(
            context["model_metadata"],
            json!({
                "a":{"capabilities":["coding"],"protocol_limits":{protocol:[messages_offer]}}
            })
        );
        snapshot
            .config
            .model_metadata
            .get_mut("a")
            .unwrap()
            .protocol_limits = Some(Default::default());
        assert_eq!(
            proxy.prepare(&snapshot, path, &request, &metadata()).err(),
            Some("lyra_model_unavailable")
        );
    }

    struct Answer;
    #[async_trait::async_trait]
    impl lyra_engine::engine::ModelInvoker for Answer {
        async fn invoke(
            &self,
            _: lyra_engine::engine::RunContext,
            invocation: lyra_engine::engine::Invocation,
        ) -> lyra_engine::engine::InvocationOutcome {
            lyra_engine::engine::InvocationOutcome {
                response: lyra_engine::engine::ModelResponse {
                    output: "answer".into(),
                    native_response: json!({"id":"resp_fixture","object":"response","status":"completed","model":invocation.model,"output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"answer"}]}],"usage":{"input_tokens":1,"output_tokens":2}}),
                    usage: lyra_engine::engine::Usage {
                        provider: "fixture".into(),
                        native: json!({"input_tokens":1,"output_tokens":2}),
                    },
                    ..Default::default()
                },
                error: None,
            }
        }
    }
    #[tokio::test]
    async fn protocol_specific_context_is_accepted_by_the_real_engine_router() {
        use tower::ServiceExt;
        let runner = lyra_engine::engine::Engine::new(
            Arc::new(Answer),
            Arc::new(lyra_engine::adapters::memory::MemoryJournal::new()),
            Arc::new(|| Ok(uuid::Uuid::now_v7().to_string())),
            Arc::new(chrono::Utc::now),
        );
        let router = lyra_engine::server::router(lyra_engine::server::Options {
            runner: Some(Arc::new(runner)),
            service_token: "engine".into(),
            ..Default::default()
        });
        let proxy = LyraProxy::new("http://127.0.0.1:1", "engine", &[9; 32], 1).unwrap();
        let inbound = request("/v1/responses").await;
        let prepared = proxy
            .prepare(&snapshot(), "/v1/responses", &inbound, &metadata())
            .unwrap();
        let response = router
            .oneshot(
                Request::post("/v1/responses")
                    .header("authorization", "Bearer engine")
                    .header(
                        "x-gateway-provider-context",
                        URL_SAFE_NO_PAD.encode(prepared.context),
                    )
                    .header("content-type", "application/json")
                    .body(Full::new(inbound.body().clone()))
                    .unwrap(),
            )
            .await
            .unwrap();
        let status = response.status();
        let bytes = response.into_body().collect().await.unwrap().to_bytes();
        assert_eq!(
            status,
            StatusCode::OK,
            "{}",
            String::from_utf8_lossy(&bytes)
        );
        let value: Value = serde_json::from_slice(&bytes).unwrap();
        assert_eq!(value["output"][0]["content"][0]["text"], "answer");
    }
    #[tokio::test]
    async fn local_forward_invokes_engine_without_http_credentials_or_listener() {
        let runner = lyra_engine::engine::Engine::live(
            Arc::new(Answer),
            Arc::new(|| Ok(uuid::Uuid::now_v7().to_string())),
            Arc::new(chrono::Utc::now),
        );
        let engine = Arc::new(lyra_engine::server::Options {
            runner: Some(Arc::new(runner)),
            ..Default::default()
        });
        let proxy = LyraProxy::local(engine.clone(), &[9; 32], 1);
        let path = "/v1/responses";
        let metadata = metadata();
        let response = proxy
            .forward(&snapshot(), path, request(path).await, &metadata)
            .await;
        assert_eq!(response.status(), StatusCode::OK);
        assert_eq!(response.headers()["x-request-id"], metadata.request_id);
        assert_eq!(proxy.executions.available_permits(), 0);
        let bytes = response.into_body().collect().await.unwrap().to_bytes();
        let value: Value = serde_json::from_slice(&bytes).unwrap();
        assert_eq!(value["output"][0]["content"][0]["text"], "answer");
        assert_eq!(proxy.executions.available_permits(), 1);
        engine.drain.detach();
        let response = proxy
            .forward(&snapshot(), path, request(path).await, &metadata)
            .await;
        assert_eq!(response.status(), StatusCode::SERVICE_UNAVAILABLE);
    }

    #[test]
    fn auto_and_composition_budgets_are_independent_of_candidate_selection() {
        let auto = json!({"mode":"auto_v1","auto":{"router_models":{"openai_responses":"router"},"candidate_models":[{"model":"a","api_protocols":["openai_responses"]},{"model":"b","api_protocols":["anthropic_messages"]}]}});
        assert_eq!(call_budget(&auto, "openai_responses"), Ok(3));
        assert_eq!(
            selected_models(&auto, "openai_responses").unwrap(),
            BTreeSet::from(["a".into(), "router".into()])
        );
        let recursive = json!({"candidate_models":["lyra/other"],"synthesizer_model":"a"});
        assert!(selected_models(&recursive, "openai_responses").is_err());
    }
    #[tokio::test]
    async fn proxy_replaces_trust_headers_and_holds_capacity_until_body_is_released() {
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let addr = listener.local_addr().unwrap();
        let server = tokio::spawn(async move {
            let (mut socket, _) = listener.accept().await.unwrap();
            let mut wire = Vec::new();
            loop {
                let mut buf = [0; 4096];
                let n = socket.read(&mut buf).await.unwrap();
                assert_ne!(n, 0);
                wire.extend_from_slice(&buf[..n]);
                if wire.windows(4).any(|v| v == b"\r\n\r\n") {
                    break;
                }
            }
            let headers = String::from_utf8_lossy(&wire).to_ascii_lowercase();
            assert!(headers.contains("authorization: bearer engine-secret"));
            assert!(!headers.contains("untrusted"));
            assert!(!headers.contains("customer-secret"));
            assert!(headers.contains("x-gateway-provider-context:"));
            socket.write_all(b"HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\nContent-Length: 12\r\nConnection: close\r\n\r\ndata: done\n\n").await.unwrap();
        });
        let proxy =
            LyraProxy::new(&format!("http://{addr}"), "engine-secret", &[9; 32], 1).unwrap();
        let metadata = metadata();
        let first = proxy
            .forward(
                &snapshot(),
                "/v1/chat/completions",
                request("/v1/chat/completions").await,
                &metadata,
            )
            .await;
        assert_eq!(first.status(), StatusCode::OK);
        assert_eq!(
            first.headers()["content-type"],
            HeaderValue::from_static("text/event-stream")
        );
        let second = proxy
            .forward(
                &snapshot(),
                "/v1/chat/completions",
                request("/v1/chat/completions").await,
                &metadata,
            )
            .await;
        assert_eq!(second.status(), StatusCode::TOO_MANY_REQUESTS);
        let bytes = first.into_body().collect().await.unwrap().to_bytes();
        assert_eq!(&bytes[..], b"data: done\n\n");
        assert_eq!(proxy.executions.available_permits(), 1);
        server.await.unwrap();
    }
}
