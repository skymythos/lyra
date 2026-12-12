#![forbid(unsafe_code)]

mod adapters;
mod config;
mod delegation;
mod drain;
mod gateway;
mod identity;
mod logging;
mod lyra;
mod metrics;
mod observability;
mod provider;
mod quota;
mod relay;
mod runtime;
mod server;
mod usage;
mod web_search;

pub use provider::{
    Observation as ProviderObservation, Outcome as ProviderOutcome, ProtocolObserver,
    UsageSnapshot as ProviderUsageSnapshot,
};
use std::{error::Error, path::Path};
use tokio_util::sync::CancellationToken;

pub const DEFAULT_CONFIG_PATH: &str = config::DEFAULT_PATH;

pub fn check_config(path: &Path) -> Result<(), Box<dyn Error + Send + Sync>> {
    config::load(path)?;
    Ok(())
}

pub fn run(path: &Path) -> Result<(), Box<dyn Error + Send + Sync>> {
    let startup = config::load(path)?;
    tokio::runtime::Builder::new_multi_thread()
        .enable_all()
        .build()?
        .block_on(run_process(startup))
}

async fn run_process(startup: config::Startup) -> Result<(), Box<dyn Error + Send + Sync>> {
    use config::Role;
    use runtime::Orchestration;

    let _ = rustls::crypto::aws_lc_rs::default_provider().install_default();
    let provider = logging::init(startup.log_level, startup.observability.otlp_endpoint)?;
    let shutdown = CancellationToken::new();
    let signal_task = tokio::spawn(wait_for_shutdown_signal(shutdown.clone()));
    let metrics_addr = startup.observability.metrics_addr;
    let result = match startup.role {
        Role::Gateway(config, remote) => {
            let orchestration = remote.map_or(Orchestration::Disabled, Orchestration::Remote);
            runtime::run(config, orchestration, metrics_addr, shutdown).await
        }
        Role::Engine(config, listener) => lyra_engine::service::run(config, listener, shutdown)
            .await
            .map_err(Into::into),
        Role::All(config, engine) => {
            runtime::run(config, Orchestration::Local(engine), metrics_addr, shutdown).await
        }
    };
    signal_task.abort();
    if let Some(provider) = provider
        && tokio::task::spawn_blocking(move || provider.shutdown())
            .await
            .map_or(true, |result| result.is_err())
    {
        tracing::warn!(
            error_kind = "exporter_shutdown_failed",
            "OTel trace shutdown failed"
        );
    }
    result
}

async fn wait_for_shutdown_signal(shutdown: CancellationToken) {
    #[cfg(unix)]
    {
        let Ok(mut terminate) =
            tokio::signal::unix::signal(tokio::signal::unix::SignalKind::terminate())
        else {
            tracing::error!(
                error_kind = "signal_setup_failed",
                "cannot install SIGTERM handler"
            );
            shutdown.cancel();
            return;
        };
        tokio::select! {
            _ = tokio::signal::ctrl_c() => {}
            _ = terminate.recv() => {}
        }
    }
    #[cfg(not(unix))]
    let _ = tokio::signal::ctrl_c().await;
    shutdown.cancel();
}
