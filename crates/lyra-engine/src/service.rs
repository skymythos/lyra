//! The binary assembly layer does not participate in product policy or billing calculations.
use crate::{
    adapters::{
        content::RedisContentWriter,
        gateway::GatewayInvoker,
        platform::{Reporter, Resolver},
        sessionredis::RedisStore,
    },
    config::{Config, ListenerConfig},
    engine::{Engine, EngineError, ModelInvoker},
    server::{DrainState, Options},
};
use std::{sync::Arc, time::Duration};
use tokio_util::sync::CancellationToken;

mod http;

pub async fn run(
    cfg: Config,
    listener: ListenerConfig,
    stop: CancellationToken,
) -> Result<(), String> {
    let socket = http::bind(&listener.addr)
        .await
        .map_err(|error| error.to_string())?;
    let client = client().map_err(|error| error.to_string())?;
    let invoker = GatewayInvoker::new(&listener.gateway_url, &listener.gateway_token, client)
        .map_err(|error| error.to_string())?;
    let background = CancellationToken::new();
    let mut options = assemble(&cfg, Arc::new(invoker), background.clone())
        .await
        .map_err(|error| error.to_string())?;
    options.service_token = listener.engine_token;
    let reporter = options.reporter.clone();
    tracing::info!(service = "lyra-engine", addr = %listener.addr, "lyra-engine listening");
    let result = http::serve(socket, options, stop, listener.shutdown_timeout).await;
    if let Some(reporter) = reporter {
        reporter.close().await;
    }
    background.cancel();
    result
}

pub async fn assemble(
    cfg: &Config,
    invoker: Arc<dyn ModelInvoker>,
    background: CancellationToken,
) -> Result<Options, EngineError> {
    let client = client()?;
    let resolver = Resolver::from_endpoint(
        &cfg.platform_version_url,
        &cfg.platform_token,
        client.clone(),
    )?;
    let store = Arc::new(RedisStore::new(&redis_url(cfg)?)?);
    store.check_ready().await?;
    let mut engine = Engine::live(
        invoker,
        Arc::new(crate::idgen::new),
        Arc::new(chrono::Utc::now),
    )
    .with_composition_tool_candidate_max_output_tokens(
        cfg.composition_tool_candidate_max_output_tokens,
    )
    .with_snapshot_resolver(Arc::new(resolver))
    .with_session_store(store.clone())
    .with_client_session_store(store.clone());
    if let Some(writer) = RedisContentWriter::new(store, cfg.content_capture_ttl_seconds) {
        engine = engine.with_content_writer(Arc::new(writer));
    }
    let reporter = Reporter::new(
        background,
        &cfg.execution_report_url,
        &cfg.execution_report_token,
        cfg.report_outbox_dir.clone(),
        client,
    )
    .await?;
    Ok(Options {
        runner: Some(Arc::new(engine)),
        service_token: String::new(),
        reporter: Some(reporter),
        drain: Arc::new(DrainState::default()),
    })
}

pub async fn shutdown_local(options: &Options, timeout: Duration) -> Result<(), String> {
    options.drain.detach();
    let result = http::wait_executions(
        &options.drain,
        options.reporter.as_deref(),
        tokio::time::Instant::now() + timeout,
    )
    .await;
    if let Some(reporter) = &options.reporter {
        reporter.close().await;
    }
    result
}

fn client() -> Result<reqwest::Client, EngineError> {
    reqwest::Client::builder()
        .no_proxy()
        .redirect(reqwest::redirect::Policy::none())
        .build()
        .map_err(|_| EngineError::Internal("initialize Engine HTTP transport".into()))
}

fn redis_url(cfg: &Config) -> Result<String, EngineError> {
    let scheme = if cfg.session_redis_tls {
        "rediss"
    } else {
        "redis"
    };
    let mut url = url::Url::parse(&format!(
        "{scheme}://{}/{}",
        cfg.session_redis_addr, cfg.session_redis_db
    ))
    .map_err(|_| EngineError::SessionStoreUnavailable)?;
    if !cfg.session_redis_password.is_empty() {
        url.set_password(Some(&cfg.session_redis_password))
            .map_err(|()| EngineError::SessionStoreUnavailable)?;
    }
    Ok(url.into())
}
