//! Authentication and replay protection for Lyra's model calls.
use std::sync::Arc;

use bytes::Bytes;
use http_body_util::{BodyExt, Full, Limited};
use hyper::{Request, Response, StatusCode, body::Body};
use sha2::{Digest, Sha256};

use super::{GatewayBody, protocol_error, with_request_id};
use crate::{
    adapters::redis_identity::RedisIdentityStore,
    delegation::{CALL_CONTEXT_HEADER, DELEGATION_HEADER, Delegation, ExecutionContext, signing},
    usage::{detect_family, extract_model},
};

pub(super) const MAX_INTERNAL_BODY: usize = 20 * 1024 * 1024;
// Both keys carry the API-key hash tag so cluster Redis executes this atomically.
const CLAIM_SCRIPT: &str = r#"
if redis.call('EXISTS', KEYS[2]) == 1 then return 1 end
local count = tonumber(redis.call('GET', KEYS[1]) or '0')
if count >= tonumber(ARGV[1]) then return 2 end
redis.call('INCR', KEYS[1])
redis.call('EXPIRE', KEYS[1], ARGV[2])
redis.call('SET', KEYS[2], '1', 'EX', ARGV[2])
return 0
"#;

#[derive(Clone)]
pub(crate) struct InternalRuntime {
    pub service_token: Arc<str>,
    pub delegation_key: Arc<[u8]>,
    pub redis: RedisIdentityStore,
}

#[derive(Clone, Debug)]
pub(crate) struct InternalCall {
    pub grant: Delegation,
    pub context: ExecutionContext,
}

impl InternalCall {
    pub(super) fn validate_model(
        &self,
        path: &str,
        body: &[u8],
    ) -> Result<(), (StatusCode, &'static str)> {
        let model = extract_model(detect_family(path), path, body);
        let canonical_model = model.to_ascii_lowercase();
        if canonical_model.starts_with("lyra/")
            || canonical_model.starts_with("apigo/lyra-")
            || !self.grant.allows(&model, &self.context)
        {
            return Err((StatusCode::FORBIDDEN, "delegated_model_not_allowed"));
        }
        Ok(())
    }
}

impl InternalRuntime {
    pub(crate) async fn authorize<B>(
        &self,
        request: Request<B>,
    ) -> Result<(Request<Full<Bytes>>, InternalCall), Response<GatewayBody>>
    where
        B: Body<Data = Bytes> + Unpin,
        B::Error: Into<Box<dyn std::error::Error + Send + Sync>>,
    {
        let path = request.uri().path().to_owned();
        let fail = |status, code| error(&path, status, code);
        if request.method() != hyper::Method::POST
            || !matches!(
                path.as_str(),
                "/v1/chat/completions" | "/v1/responses" | "/v1/messages"
            )
        {
            return Err(fail(StatusCode::NOT_FOUND, "internal_path_not_found"));
        }
        if ["authorization", DELEGATION_HEADER, CALL_CONTEXT_HEADER]
            .iter()
            .any(|name| request.headers().get_all(*name).iter().count() != 1)
        {
            return Err(fail(
                StatusCode::UNAUTHORIZED,
                "invalid_internal_authorization",
            ));
        }
        let header = |name| {
            request
                .headers()
                .get(name)
                .and_then(|v| v.to_str().ok())
                .unwrap_or_default()
        };
        let bearer = header("authorization")
            .strip_prefix("Bearer ")
            .unwrap_or_default();
        if self.service_token.is_empty()
            || !signing::constant_time_equal(bearer.as_bytes(), self.service_token.as_bytes())
        {
            return Err(fail(
                StatusCode::UNAUTHORIZED,
                "invalid_internal_authorization",
            ));
        }
        let grant = Delegation::verify(
            header(DELEGATION_HEADER),
            &self.delegation_key,
            chrono::Utc::now(),
        )
        .map_err(|_| fail(StatusCode::FORBIDDEN, "invalid_delegation"))?;
        let context = ExecutionContext::decode(header(CALL_CONTEXT_HEADER))
            .map_err(|_| fail(StatusCode::BAD_REQUEST, "invalid_call_context"))?;
        let (mut parts, body) = request.into_parts();
        let body = Limited::new(body, MAX_INTERNAL_BODY)
            .collect()
            .await
            .map_err(|_| fail(StatusCode::BAD_REQUEST, "invalid_body"))?
            .to_bytes();
        let call = InternalCall { grant, context };
        call.validate_model(&path, &body)
            .map_err(|(status, code)| fail(status, code))?;
        let names: Vec<_> = parts
            .headers
            .keys()
            .filter(|name| {
                let n = name.as_str();
                n.starts_with("x-gateway-") || n.starts_with("x-lyra-")
            })
            .cloned()
            .collect();
        for name in names {
            parts.headers.remove(name);
        }
        parts.headers.remove(hyper::header::AUTHORIZATION);
        if let Ok(id) = call.context.call_id.parse() {
            parts.headers.insert("x-request-id", id);
        }
        Ok((Request::from_parts(parts, Full::new(body)), call))
    }

    /// Claim only after fresh identity and policy checks; a Redis failure never
    /// allows an unbudgeted attempt. Call IDs are unique within each grant.
    pub(crate) async fn claim(&self, call: &InternalCall) -> Result<(), Response<GatewayBody>> {
        // Reading the body and refreshing identity can outlive the signed grant.
        call.grant
            .validate(chrono::Utc::now())
            .map_err(|_| error("/internal", StatusCode::FORBIDDEN, "invalid_delegation"))?;
        let slot = call.grant.api_key_id;
        let nonce = Sha256::digest(call.grant.nonce.as_bytes())
            .iter()
            .map(|byte| format!("{byte:02x}"))
            .collect::<String>();
        let prefix = format!("lyra:{{{slot}}}:{nonce}");
        let ttl = (call.grant.expires_at - chrono::Utc::now())
            .num_seconds()
            .saturating_add(1)
            .max(1);
        let mut cmd = redis::cmd("EVAL");
        cmd.arg(CLAIM_SCRIPT)
            .arg(2)
            .arg(format!("{prefix}:budget"))
            .arg(format!("{prefix}:call:{}", call.context.call_id))
            .arg(call.grant.max_calls)
            .arg(ttl);
        let result: i64 = self.redis.backend.command(&mut cmd).await.map_err(|_| {
            error(
                "/internal",
                StatusCode::SERVICE_UNAVAILABLE,
                "call_claim_unavailable",
            )
        })?;
        match result {
            0 => Ok(()),
            1 => Err(error("/internal", StatusCode::CONFLICT, "call_replayed")),
            _ => Err(error(
                "/internal",
                StatusCode::CONFLICT,
                "call_budget_exhausted",
            )),
        }
    }
}

fn error(path: &str, status: StatusCode, code: &str) -> Response<GatewayBody> {
    with_request_id(
        protocol_error(path, status, code, code, "internal-call"),
        "internal-call",
    )
}

#[cfg(test)]
mod tests {
    use super::*;
    use base64::{Engine as _, engine::general_purpose::URL_SAFE_NO_PAD};
    use std::collections::BTreeMap;
    use testcontainers::{
        GenericImage,
        core::{IntoContainerPort, WaitFor},
        runners::AsyncRunner,
    };

    fn call() -> InternalCall {
        let now = chrono::Utc::now();
        InternalCall {
            grant: Delegation {
                version: 1,
                api_key_id: 123,
                workspace_id: "platform".into(),
                provider_id: "lyra".into(),
                parent_request_id: "parent".into(),
                lyra_model: "lyra/team".into(),
                lyra_model_version: 1,
                lyra_protocol: "openai_responses".into(),
                client_ip: String::new(),
                audience: "gateway-model-call".into(),
                issued_at: now,
                expires_at: now + chrono::Duration::minutes(2),
                nonce: uuid::Uuid::now_v7().to_string(),
                allowed_models: vec!["model".into()],
                max_calls: 2,
            },
            context: ExecutionContext {
                version: 1,
                provider_id: "lyra".into(),
                settlement_kind: "lyra_execution".into(),
                execution_id: "execution".into(),
                call_id: uuid::Uuid::now_v7().to_string(),
                parent_request_id: "parent".into(),
                labels: BTreeMap::from([("role".into(), "member".into())]),
            },
        }
    }

    fn request(call: &InternalCall, key: &[u8]) -> Request<Full<Bytes>> {
        Request::builder()
            .method("POST")
            .uri("/v1/chat/completions")
            .header("authorization", "Bearer service")
            .header(DELEGATION_HEADER, call.grant.sign(key).unwrap())
            .header(
                CALL_CONTEXT_HEADER,
                URL_SAFE_NO_PAD.encode(serde_json::to_vec(&call.context).unwrap()),
            )
            .body(Full::new(Bytes::from_static(br#"{"model":"model"}"#)))
            .unwrap()
    }

    #[tokio::test]
    async fn signed_calls_are_fenced_by_redis_and_fail_closed_on_failure() {
        let redis = GenericImage::new("redis", "7-alpine")
            .with_exposed_port(6379.tcp())
            .with_wait_for(WaitFor::message_on_stdout("Ready to accept connections"))
            .start()
            .await
            .unwrap();
        let host = redis.get_host().await.unwrap();
        let port = redis.get_host_port_ipv4(6379).await.unwrap();
        let address = format!("{host}:{port}");
        let store = tokio::time::timeout(std::time::Duration::from_secs(10), async {
            loop {
                if let Ok(store) = RedisIdentityStore::connect(&address, "", 0, false).await {
                    break store;
                }
                tokio::time::sleep(std::time::Duration::from_millis(100)).await;
            }
        })
        .await
        .expect("Redis port became reachable");
        let key = b"01234567890123456789012345678901";
        let runtime = InternalRuntime {
            service_token: Arc::from("service"),
            delegation_key: Arc::from(key.as_slice()),
            redis: store,
        };
        let first = call();
        let (_, verified) = runtime.authorize(request(&first, key)).await.unwrap();
        runtime.claim(&verified).await.unwrap();
        assert_eq!(
            runtime.claim(&verified).await.unwrap_err().status(),
            StatusCode::CONFLICT
        );
        let mut second = first.clone();
        second.context.call_id = uuid::Uuid::now_v7().to_string();
        runtime.claim(&second).await.unwrap();
        let mut third = second.clone();
        third.context.call_id = uuid::Uuid::now_v7().to_string();
        assert_eq!(
            runtime.claim(&third).await.unwrap_err().status(),
            StatusCode::CONFLICT
        );
        let mut wrong_parent = first.clone();
        wrong_parent.context.parent_request_id = "other".into();
        assert_eq!(
            runtime
                .authorize(request(&wrong_parent, key))
                .await
                .unwrap_err()
                .status(),
            StatusCode::FORBIDDEN
        );
        let mut bad_token = request(&first, key);
        bad_token
            .headers_mut()
            .insert("authorization", "Bearer wrong".parse().unwrap());
        assert_eq!(
            runtime.authorize(bad_token).await.unwrap_err().status(),
            StatusCode::UNAUTHORIZED
        );
        let duplicate = call();
        let claims =
            futures_util::future::join_all((0..8).map(|_| runtime.claim(&duplicate))).await;
        assert_eq!(claims.iter().filter(|result| result.is_ok()).count(), 1);
        assert!(
            claims
                .iter()
                .filter_map(|result| result.as_ref().err())
                .all(|response| response.status() == StatusCode::CONFLICT)
        );
        let budget = call();
        let calls: Vec<_> = (0..8)
            .map(|_| {
                let mut attempt = budget.clone();
                attempt.context.call_id = uuid::Uuid::now_v7().to_string();
                attempt
            })
            .collect();
        let claims =
            futures_util::future::join_all(calls.iter().map(|attempt| runtime.claim(attempt)))
                .await;
        assert_eq!(claims.iter().filter(|result| result.is_ok()).count(), 2);
        assert!(
            claims
                .iter()
                .filter_map(|result| result.as_ref().err())
                .all(|response| response.status() == StatusCode::CONFLICT)
        );
        redis.stop().await.unwrap();
        assert_eq!(
            runtime.claim(&call()).await.unwrap_err().status(),
            StatusCode::SERVICE_UNAVAILABLE
        );
    }
}
