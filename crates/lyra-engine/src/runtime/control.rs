use async_trait::async_trait;
use reqwest::{Client, Method};
use serde::{Deserialize, de::DeserializeOwned};
use std::time::Duration;

use super::RuntimeError;

/// Source: Go runtime/control.go; local management requests must fail fast to allow retries within the overall budget.
const CONTROL_TIMEOUT: Duration = Duration::from_secs(2);
/// Source: Go runtime/control.go; limits the management snapshot body.
const MAX_CONTROL_BYTES: usize = 64 << 10;

#[derive(Clone, Copy, Default)]
pub struct State {
    pub gateway_quiescent: bool,
    pub active_executions: usize,
    pub pending_reports: usize,
}

impl State {
    pub fn idle(self) -> bool {
        self.gateway_quiescent && self.active_executions == 0 && self.pending_reports == 0
    }
}

#[async_trait]
pub trait Control: Send + Sync {
    async fn gateway_detach(&self) -> Result<(), RuntimeError>;
    async fn gateway_quiesce(&self) -> Result<(), RuntimeError>;
    async fn gateway_abort(&self) -> Result<(), RuntimeError>;
    async fn gateway_engine_exited(&self) -> Result<(), RuntimeError>;
    async fn engine_detach(&self) -> Result<(), RuntimeError>;
    async fn engine_abort(&self) -> Result<(), RuntimeError>;
    async fn state(&self, engine_alive: bool, gateway_alive: bool) -> Result<State, RuntimeError>;
}

pub struct HTTPControl {
    client: Client,
    engine_token: String,
    gateway_url: String,
    engine_url: String,
}

impl HTTPControl {
    pub fn new(engine_token: String) -> Result<Self, RuntimeError> {
        Self::with_urls(
            engine_token,
            "http://127.0.0.1:9090".into(),
            "http://127.0.0.1:8082".into(),
        )
    }

    pub fn with_urls(
        engine_token: String,
        gateway_url: String,
        engine_url: String,
    ) -> Result<Self, RuntimeError> {
        let client = Client::builder()
            .no_proxy()
            .timeout(CONTROL_TIMEOUT)
            .build()
            .map_err(|_| RuntimeError("initialize local control client".into()))?;
        Ok(Self {
            client,
            engine_token,
            gateway_url,
            engine_url,
        })
    }

    async fn body(
        &self,
        method: Method,
        url: String,
        engine: bool,
    ) -> Result<Vec<u8>, RuntimeError> {
        let mut request = self.client.request(method, url);
        if engine {
            request = request.bearer_auth(&self.engine_token);
        }
        let mut response = request
            .send()
            .await
            .map_err(|_| RuntimeError("runtime control transport failed".into()))?;
        if response.status() != reqwest::StatusCode::OK {
            return Err(RuntimeError(format!(
                "runtime control status {}",
                response.status()
            )));
        }
        let mut body = Vec::new();
        while let Some(chunk) = response
            .chunk()
            .await
            .map_err(|_| RuntimeError("runtime control body failed".into()))?
        {
            if body.len().saturating_add(chunk.len()) > MAX_CONTROL_BYTES {
                return Err(RuntimeError("runtime control response too large".into()));
            }
            body.extend_from_slice(&chunk);
        }
        Ok(body)
    }

    async fn request<T: DeserializeOwned>(
        &self,
        method: Method,
        url: String,
        engine: bool,
    ) -> Result<T, RuntimeError> {
        let body = self.body(method, url, engine).await?;
        serde_json::from_slice(&body)
            .map_err(|_| RuntimeError("runtime drain status is incomplete".into()))
    }

    async fn action(&self, suffix: &str, engine: bool) -> Result<(), RuntimeError> {
        let base = if engine {
            &self.engine_url
        } else {
            &self.gateway_url
        };
        self.body(
            Method::POST,
            format!("{base}/internal/drain/{suffix}"),
            engine,
        )
        .await?;
        Ok(())
    }
}

#[async_trait]
impl Control for HTTPControl {
    async fn gateway_detach(&self) -> Result<(), RuntimeError> {
        self.action("detach", false).await
    }
    async fn gateway_quiesce(&self) -> Result<(), RuntimeError> {
        self.action("quiesce", false).await
    }
    async fn gateway_abort(&self) -> Result<(), RuntimeError> {
        self.action("abort", false).await
    }
    async fn gateway_engine_exited(&self) -> Result<(), RuntimeError> {
        self.action("engine-exited", false).await
    }
    async fn engine_detach(&self) -> Result<(), RuntimeError> {
        self.action("detach", true).await
    }
    async fn engine_abort(&self) -> Result<(), RuntimeError> {
        self.action("abort", true).await
    }

    async fn state(&self, engine_alive: bool, gateway_alive: bool) -> Result<State, RuntimeError> {
        #[derive(Deserialize)]
        struct Gateway {
            state: String,
        }
        #[derive(Deserialize)]
        struct Engine {
            active_executions: usize,
            pending_reports: usize,
        }
        let gateway_quiescent = if gateway_alive {
            let gateway: Gateway = self
                .request(
                    Method::GET,
                    format!("{}/internal/drain/status", self.gateway_url),
                    false,
                )
                .await?;
            if gateway.state.is_empty() {
                return Err(RuntimeError("runtime drain status is incomplete".into()));
            }
            gateway.state == "quiescent"
        } else {
            true
        };
        let mut state = State {
            gateway_quiescent,
            ..State::default()
        };
        if engine_alive {
            let engine: Engine = self
                .request(
                    Method::GET,
                    format!("{}/internal/drain/status", self.engine_url),
                    true,
                )
                .await?;
            state.active_executions = engine.active_executions;
            state.pending_reports = engine.pending_reports;
        }
        Ok(state)
    }
}
