use std::{collections::BTreeMap, sync::Arc};

use async_trait::async_trait;
use bytes::Bytes;
use http_body_util::{BodyExt, Full};
use hyper::{Request, StatusCode};
use lyra_engine::{
    adapters::gateway::{GatewayInvoker, LocalGateway},
    engine::{EngineError, Invocation, ModelInvoker},
};
use serde_json::Value;

use super::{
    GatewayEngine,
    internal::{InternalCall, InternalRuntime, MAX_INTERNAL_BODY},
    protocol_error, with_request_id,
};
use crate::{
    delegation::{Delegation, ExecutionContext},
    identity::IdentityStore,
};

struct LocalInvoker<S> {
    engine: Arc<GatewayEngine<S>>,
    runtime: Arc<InternalRuntime>,
}

pub(crate) fn invoker<S: IdentityStore + 'static>(
    engine: Arc<GatewayEngine<S>>,
    runtime: Arc<InternalRuntime>,
) -> Arc<dyn ModelInvoker> {
    Arc::new(GatewayInvoker::local(Arc::new(LocalInvoker {
        engine,
        runtime,
    })))
}

type PreparedCall = (Request<Full<Bytes>>, InternalCall);

fn prepare(
    invocation: &Invocation,
    path: &str,
    body: Value,
    stream: bool,
    key: &[u8],
) -> Result<PreparedCall, (StatusCode, &'static str)> {
    let grant = Delegation::verify(&invocation.delegation, key, chrono::Utc::now())
        .map_err(|_| (StatusCode::FORBIDDEN, "invalid_delegation"))?;
    let context = ExecutionContext {
        version: 1,
        provider_id: invocation.provider_id.clone(),
        settlement_kind: "lyra_execution".into(),
        execution_id: invocation.execution_id.clone(),
        call_id: invocation.attempt_id.clone(),
        parent_request_id: invocation.parent_request_id.clone(),
        labels: BTreeMap::from([("role".into(), invocation.role.as_str().into())]),
    };
    let call = InternalCall { grant, context };
    let body = serde_json::to_vec(&body).map_err(|_| (StatusCode::BAD_REQUEST, "invalid_body"))?;
    if body.len() > MAX_INTERNAL_BODY {
        return Err((StatusCode::BAD_REQUEST, "invalid_body"));
    }
    call.validate_model(path, &body)?;
    let mut builder = Request::post(path)
        .header("content-type", "application/json")
        .header("x-request-id", &invocation.attempt_id);
    if stream {
        builder = builder.header("accept", "text/event-stream");
    }
    for (name, value) in &invocation.native_headers {
        if matches!(
            name.to_ascii_lowercase().as_str(),
            "anthropic-version" | "anthropic-beta"
        ) {
            builder = builder.header(name, value);
        }
    }
    let request = builder
        .body(Full::new(Bytes::from(body)))
        .map_err(|_| (StatusCode::BAD_REQUEST, "invalid_call_context"))?;
    Ok((request, call))
}

#[async_trait]
impl<S: IdentityStore + 'static> LocalGateway for LocalInvoker<S> {
    async fn call(
        &self,
        invocation: &Invocation,
        path: &'static str,
        body: Value,
        stream: bool,
    ) -> Result<reqwest::Response, EngineError> {
        let response = match prepare(invocation, path, body, stream, &self.runtime.delegation_key) {
            Ok((request, call)) => {
                self.engine
                    .handle_with_internal(request, Some((self.runtime.clone(), call)))
                    .await
            }
            Err((status, code)) => with_request_id(
                protocol_error(path, status, code, code, &invocation.attempt_id),
                &invocation.attempt_id,
            ),
        };
        Ok(response
            .map(|body| reqwest::Body::wrap_stream(body.into_data_stream()))
            .into())
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    #[test]
    fn local_calls_verify_the_grant_and_allow_only_native_headers() {
        let now = chrono::Utc::now();
        let grant = Delegation {
            version: 1,
            api_key_id: 1,
            workspace_id: "platform".into(),
            provider_id: "lyra".into(),
            parent_request_id: "parent".into(),
            lyra_model: "lyra/team".into(),
            lyra_model_version: 1,
            lyra_protocol: "anthropic_messages".into(),
            client_ip: String::new(),
            audience: "gateway-model-call".into(),
            issued_at: now,
            expires_at: now + chrono::Duration::minutes(1),
            nonce: "once".into(),
            allowed_models: vec![
                "atomic".into(),
                "lyra/recursive".into(),
                "apigo/lyra-auto".into(),
            ],
            max_calls: 1,
        };
        let mut invocation = Invocation {
            attempt_id: uuid::Uuid::now_v7().to_string(),
            execution_id: "execution".into(),
            parent_request_id: "parent".into(),
            provider_id: "lyra".into(),
            delegation: grant.sign(b"key").unwrap(),
            native_headers: BTreeMap::from([
                ("authorization".into(), "forged".into()),
                ("x-gateway-delegation".into(), "forged".into()),
                ("anthropic-version".into(), "2023-06-01".into()),
            ]),
            ..Invocation::default()
        };
        let call = |i: &Invocation, model: &str| {
            prepare(i, "/v1/messages", json!({"model":model}), true, b"key")
        };
        let (request, trusted) = call(&invocation, "atomic").unwrap();
        assert_eq!(trusted.context.call_id, invocation.attempt_id);
        assert_eq!(request.headers()["x-request-id"], invocation.attempt_id);
        assert_eq!(request.headers()["accept"], "text/event-stream");
        assert_eq!(request.headers()["anthropic-version"], "2023-06-01");
        assert!(!request.headers().contains_key("authorization"));
        assert!(!request.headers().contains_key("x-gateway-delegation"));
        for model in ["other", "lyra/recursive", "apigo/lyra-auto"] {
            assert_eq!(
                call(&invocation, model).unwrap_err().0,
                StatusCode::FORBIDDEN
            );
        }
        invocation.parent_request_id = "foreign".into();
        assert!(call(&invocation, "atomic").is_err());
        invocation.parent_request_id = "parent".into();
        invocation.delegation.push('x');
        assert!(call(&invocation, "atomic").is_err());
    }
}
