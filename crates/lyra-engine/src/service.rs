//! The binary assembly layer does not participate in product policy or billing calculations.
use crate::{
    adapters::{
        gateway::GatewayInvoker,
        memory::MemoryJournal,
        platform::{Reporter, Resolver},
        sessionredis::RedisStore,
    },
    config::Config,
    engine::{Engine, EngineError},
    server::{DrainState, Options},
};
use std::{path::PathBuf, sync::Arc};
use tokio_util::sync::CancellationToken;

mod http;

pub async fn run(cfg: Config, stop: CancellationToken) -> Result<(), String> {
    let background = CancellationToken::new();
    let options = assemble(&cfg, background.clone())
        .await
        .map_err(|error| error.to_string())?;
    let reporter = options.reporter.clone();
    let listener = http::bind(&cfg.addr)
        .await
        .map_err(|error| error.to_string())?;
    tracing::info!(service = "lyra-engine", addr = %cfg.addr, "lyra-engine listening");
    let result = http::serve(listener, options, stop, cfg.shutdown_timeout).await;
    if let Some(reporter) = reporter {
        reporter.close().await;
    }
    background.cancel();
    result
}

async fn assemble(cfg: &Config, background: CancellationToken) -> Result<Options, EngineError> {
    let mut options = Options {
        runner: None,
        service_token: String::new(),
        reporter: None,
        drain: Arc::new(DrainState::default()),
    };
    if !cfg.integration_enabled() {
        return Ok(options);
    }
    let client = reqwest::Client::builder()
        .no_proxy()
        .build()
        .map_err(|_| EngineError::Internal("initialize callback HTTP transport".into()))?;
    let invoker = GatewayInvoker::new(
        &cfg.gateway_internal_url,
        &cfg.gateway_token,
        client.clone(),
    )?;
    let resolver = Resolver::new(
        &cfg.platform_internal_url,
        &cfg.platform_token,
        reqwest::Client::new(),
    )?;
    let mut engine = Engine::new(
        Arc::new(invoker),
        Arc::new(MemoryJournal::new()),
        Arc::new(crate::idgen::new),
        Arc::new(chrono::Utc::now),
    )
    .with_snapshot_resolver(Arc::new(resolver));
    if !cfg.session_redis_addr.is_empty() {
        let store = Arc::new(RedisStore::new(&redis_url(cfg)?)?);
        engine = engine
            .with_session_store(store.clone())
            .with_client_session_store(store);
    }
    options.reporter = Some(
        Reporter::new(
            background,
            &cfg.execution_report_url,
            &cfg.execution_report_token,
            PathBuf::from(&cfg.report_outbox_dir),
            client,
        )
        .await?,
    );
    options.runner = Some(Arc::new(engine));
    options.service_token = cfg.engine_token.clone();
    Ok(options)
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
