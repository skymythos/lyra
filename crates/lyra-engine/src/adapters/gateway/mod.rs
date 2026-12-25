//! Gateway atomic calls for three protocols; delegated credentials pass only through explicitly allowlisted headers.
mod output;
mod request;
mod stream;
#[cfg(test)]
mod tests;
mod usage;

use crate::{
    adapters::bounded,
    engine::{
        EngineError, Invocation, InvocationOutcome, ModelDelta, ModelInvoker, ModelResponse,
        RunContext, Usage,
    },
};
use async_trait::async_trait;
use base64::{Engine as _, engine::general_purpose::URL_SAFE_NO_PAD};
use serde::Serialize;
use serde_json::{Value, json};

// Source: Go maxResponseBodyBytes/provider identity length limits and failed-response read limit.
const MAX_RESPONSE_BYTES: usize = 16 << 20;
const MAX_PROVIDER_BYTES: usize = 256;
const MAX_FAILURE_BYTES: usize = (64 << 10) + 8192;

#[async_trait]
pub trait LocalGateway: Send + Sync {
    async fn call(
        &self,
        invocation: &Invocation,
        path: &'static str,
        body: Value,
        stream: bool,
    ) -> Result<reqwest::Response, EngineError>;
}

enum Transport {
    Local(std::sync::Arc<dyn LocalGateway>),
    Remote {
        base: reqwest::Url,
        token: String,
        client: reqwest::Client,
    },
}
pub struct GatewayInvoker(Transport);
impl GatewayInvoker {
    /// The base allows only an HTTP(S) origin so path prefixes cannot alter Gateway's fixed public routes.
    pub fn new(base: &str, token: &str, client: reqwest::Client) -> Result<Self, EngineError> {
        let url = reqwest::Url::parse(base.trim())
            .map_err(|_| output::error("gateway base URL must be an absolute HTTP URL"))?;
        if !matches!(url.scheme(), "http" | "https")
            || url.host_str().is_none()
            || (url.path() != "/" && !url.path().is_empty())
            || url.query().is_some()
            || url.fragment().is_some()
        {
            return Err(output::error("invalid gateway base URL"));
        }
        if token.trim().is_empty() {
            return Err(output::error("gateway service token is required"));
        }
        Ok(Self(Transport::Remote {
            base: url,
            token: token.into(),
            client,
        }))
    }

    pub fn local(gateway: std::sync::Arc<dyn LocalGateway>) -> Self {
        Self(Transport::Local(gateway))
    }
    async fn send(
        &self,
        ctx: &RunContext,
        invocation: &Invocation,
    ) -> Result<reqwest::Response, EngineError> {
        if [
            &invocation.provider_id,
            &invocation.execution_id,
            &invocation.attempt_id,
            &invocation.parent_request_id,
            &invocation.delegation,
        ]
        .iter()
        .any(|value| value.is_empty())
        {
            return Err(output::error("gateway invocation identity is incomplete"));
        }
        let body = request::build(invocation)?;
        if let Some(capture) = &invocation.content_capture {
            capture.record_request(&body);
        }
        let path = match request::protocol(invocation) {
            "openai_chat_completions" => "/v1/chat/completions",
            "openai_responses" => "/v1/responses",
            "anthropic_messages" => "/v1/messages",
            _ => return Err(output::error("unsupported provider protocol")),
        };
        let (mut url, token, client) = match &self.0 {
            Transport::Local(gateway) => {
                return bounded(
                    ctx,
                    gateway.call(invocation, path, body, request::requires_stream(invocation)),
                )
                .await;
            }
            Transport::Remote {
                base,
                token,
                client,
            } => (base.clone(), token, client),
        };
        url.set_path(path);
        #[derive(Serialize)]
        struct Context<'a> {
            version: i32,
            provider_id: &'a str,
            execution_id: &'a str,
            call_id: &'a str,
            parent_request_id: &'a str,
            settlement_kind: &'a str,
            labels: Value,
        }
        let context = Context {
            version: 1,
            provider_id: &invocation.provider_id,
            execution_id: &invocation.execution_id,
            call_id: &invocation.attempt_id,
            parent_request_id: &invocation.parent_request_id,
            settlement_kind: "lyra_execution",
            labels: json!({"role":invocation.role}),
        };
        let context = serde_json::to_string(&context)
            .map_err(|_| output::error("encode gateway call context"))?;
        let context = context
            .replace('&', "\\u0026")
            .replace('<', "\\u003c")
            .replace('>', "\\u003e")
            .replace('\u{2028}', "\\u2028")
            .replace('\u{2029}', "\\u2029");
        let mut request = client
            .post(url)
            .bearer_auth(token)
            .header("X-Gateway-Delegation", &invocation.delegation)
            .header("X-Gateway-Call-Context", URL_SAFE_NO_PAD.encode(context))
            .header("X-Request-ID", &invocation.attempt_id)
            .json(&body);
        for (key, value) in &invocation.native_headers {
            if matches!(
                key.to_ascii_lowercase().as_str(),
                "anthropic-version" | "anthropic-beta"
            ) {
                request = request.header(key, value);
            }
        }
        if request::requires_stream(invocation) {
            request = request.header("Accept", "text/event-stream");
        }
        bounded(ctx, async {
            request
                .send()
                .await
                .map_err(|_| output::error("call gateway invocation"))
        })
        .await
    }
}
#[async_trait]
impl ModelInvoker for GatewayInvoker {
    async fn invoke(&self, ctx: RunContext, mut invocation: Invocation) -> InvocationOutcome {
        if invocation.protocol.is_empty() {
            invocation.protocol = "openai_chat_completions".into();
        }
        let log = crate::invocation_logging::AttemptLog::new(&invocation);
        let outcome = self.invoke_inner(ctx, invocation).await;
        log.finish(outcome.error.as_ref());
        outcome
    }
}
impl GatewayInvoker {
    async fn invoke_inner(&self, ctx: RunContext, mut invocation: Invocation) -> InvocationOutcome {
        if invocation.protocol.is_empty() {
            invocation.protocol = "openai_chat_completions".into();
        }
        let response = match self.send(&ctx, &invocation).await {
            Ok(response) => response,
            Err(error) => return failed(error),
        };
        let status = response.status().as_u16();
        if !(200..300).contains(&status) {
            let bytes = read_body(response, &ctx, MAX_FAILURE_BYTES)
                .await
                .unwrap_or_default();
            return failed(failure(status, &bytes));
        }
        let provider = response
            .headers()
            .get("X-Gateway-Provider")
            .and_then(|value| value.to_str().ok())
            .unwrap_or_default()
            .trim()
            .to_owned();
        if provider.is_empty() || provider.len() > MAX_PROVIDER_BYTES {
            return failed(output::error("gateway provider identity is missing"));
        }
        let sse = response
            .headers()
            .get("Content-Type")
            .and_then(|v| v.to_str().ok())
            .is_some_and(|value| value.to_ascii_lowercase().starts_with("text/event-stream"));
        if request::requires_stream(&invocation) && sse {
            return stream::consume(response, &ctx, &invocation, provider).await;
        }
        let bytes = match read_body(response, &ctx, MAX_RESPONSE_BYTES).await {
            Ok(bytes) => bytes,
            Err(error) => return failed(error),
        };
        parse_json(&bytes, &invocation, provider)
    }
}
fn failed(error: EngineError) -> InvocationOutcome {
    InvocationOutcome {
        error: Some(error),
        ..Default::default()
    }
}
fn failure(status: u16, bytes: &[u8]) -> EngineError {
    let value = serde_json::from_slice::<Value>(bytes).unwrap_or(Value::Null);
    let code = value["error"]["code"].as_str();
    if code == Some("model_output_limit_missing")
        || value["error"]["type"] == "model_output_limit_missing"
        || value["type"] == "model_output_limit_missing"
    {
        return EngineError::ModelOutputLimitMissing;
    }
    // Gateway uses these exact pairs for model-specific supply failures. Other
    // 404/422 responses can represent a missing route or invalid request.
    let supply_exhausted = matches!(
        (status, code),
        (404, Some("supply_model_unavailable")) | (422, Some("supplier_token_limit_exceeded"))
    );
    EngineError::RetryableInvocation {
        retryable: supply_exhausted || status == 408 || status == 429 || status >= 500,
    }
}
async fn read_body(
    mut response: reqwest::Response,
    ctx: &RunContext,
    limit: usize,
) -> Result<Vec<u8>, EngineError> {
    let mut bytes = Vec::new();
    loop {
        let chunk = bounded(ctx, async {
            response
                .chunk()
                .await
                .map_err(|_| output::error("decode gateway invocation response"))
        })
        .await?;
        let Some(chunk) = chunk else {
            return Ok(bytes);
        };
        if bytes.len() + chunk.len() > limit {
            return Err(output::error("decode gateway invocation response"));
        }
        bytes.extend_from_slice(&chunk);
    }
}
fn parse_json(raw: &[u8], invocation: &Invocation, provider: String) -> InvocationOutcome {
    let value: Value = match serde_json::from_slice(raw) {
        Ok(value) => value,
        Err(_) => return failed(output::error("gateway invocation response is incomplete")),
    };
    if !usage::original_size_valid(raw) || !usage::valid(&value["usage"]) {
        return failed(output::error("gateway invocation response is incomplete"));
    }
    let (mut content, mut reasoning) = output::snapshot(&value, &invocation.protocol);
    if invocation.protocol == "openai_chat_completions"
        && !value["choices"][0]["message"]["content"].is_string()
    {
        content.clear();
    }
    if invocation.role.as_str() != "answer" && invocation.protocol == "openai_chat_completions" {
        reasoning.clear();
    }
    let responses = invocation.protocol == "openai_responses";
    let incomplete_details =
        (responses && value["status"] == "incomplete").then(|| value["incomplete_details"].clone());
    let tool = output::tool_output(&value, &invocation.protocol);
    let mut response = ModelResponse {
        output: content,
        reasoning,
        has_native_tool_output: invocation.allow_native_tools && tool,
        output_limit_reached: output_limit_reached(&value, &invocation.protocol),
        responses_incomplete_details: incomplete_details,
        usage: Usage {
            provider,
            native: value["usage"].clone(),
        },
        ..Default::default()
    };
    let mut error = if responses && (value["status"] == "failed" || !value["error"].is_null()) {
        Some(output::error("provider response failed"))
    } else {
        (response.output.trim().is_empty()
            && response.responses_incomplete_details.is_none()
            && !response.has_native_tool_output)
            .then(|| output::error("provider response has no assistant output"))
    };
    if matches!(invocation.role.as_str(), "answer" | "synthesizer") && error.is_none() {
        if invocation.allow_native_tools {
            response.native_response = value;
        } else if !invocation.search {
            error = output::TextGuard::default()
                .push(&response.output, true)
                .err();
            if tool {
                error = Some(output::error(output::TOOL_OUTPUT));
            }
        }
    }
    if invocation.require_live_output && error.is_none() {
        error = Some(output::error("provider did not return live output"));
    }
    if error.is_none()
        && let Some(observer) = &invocation.on_delta
    {
        for (kind, text) in [
            ("reasoning", &response.reasoning),
            ("content", &response.output),
        ] {
            if !text.is_empty()
                && let Err(err) = observer(ModelDelta {
                    kind: kind.into(),
                    delta: text.clone(),
                })
            {
                error = Some(err);
                break;
            }
        }
    }
    InvocationOutcome { response, error }
}

fn output_limit_reached(value: &Value, protocol: &str) -> bool {
    match protocol {
        "openai_chat_completions" => value["choices"][0]["finish_reason"] == "length",
        "anthropic_messages" => {
            value["stop_reason"] == "max_tokens" || value["delta"]["stop_reason"] == "max_tokens"
        }
        _ => false,
    }
}
