//! Lyra startup assembly for the single product binary; the root application owns Gateway initialization.
use crate::{
    config::{Config, Overrides},
    runtime::{
        Child, HTTPControl, NativeProcess, Supervisor, export_runtime_env, runtime_environments,
    },
};
use clap::{Parser, error::ErrorKind};
use std::{ffi::OsString, sync::Arc, time::Duration};
use tokio_util::sync::CancellationToken;

/// The binary selects one role; combined mode keeps the two service processes isolated.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum LaunchMode {
    Engine,
    Combined,
}

/// Source: the existing combined-runtime contract; Engine's private listener and HTTP shutdown budget do not inherit Gateway settings.
const ENGINE_ARGUMENTS: [&str; 2] = ["--addr=127.0.0.1:8082", "--shutdown-timeout=10s"];

#[derive(Parser)]
#[command(
    name = "tclaw-gateway",
    about = "Run the APIGO multi-model orchestration engine (AI_GATEWAY_MODE=engine)"
)]
struct EngineArgs {
    #[arg(long)]
    addr: Option<String>,
    #[arg(long, value_parser = parse_duration)]
    shutdown_timeout: Option<Duration>,
}

#[derive(Parser)]
#[command(
    name = "tclaw-gateway",
    about = "Supervise Gateway and Lyra Engine (AI_GATEWAY_MODE=combined)"
)]
struct CombinedArgs {}

/// Start the Engine service or supervise two subprocesses of this binary without creating a Gateway application.
/// Valid Engine CLI/environment configuration runs until a signal; invalid arguments fail before logging, listening, or subprocess creation.
/// `--help` prints usage for the selected role and returns success; combined mode rejects Engine listener overrides.
/// # Errors
/// Returns argument/configuration, listener, supervision, or drain errors; started processes are reaped under the Supervisor contract.
pub async fn run(mode: LaunchMode) -> Result<(), String> {
    let Some(overrides) = parse_args(mode, std::env::args_os())? else {
        return Ok(());
    };
    initialize_logging()?;
    let stop = CancellationToken::new();
    let signals = stop.clone();
    let signal_task = tokio::spawn(async move {
        if let Err(error) = wait_signal().await {
            tracing::error!(error_kind = "signal_setup_failed", %error);
        }
        signals.cancel();
    });
    let result = match mode {
        LaunchMode::Engine => run_engine(stop, overrides).await,
        LaunchMode::Combined => run_combined(stop).await,
    };
    signal_task.abort();
    let _ = signal_task.await;
    result
}

fn parse_args<I, T>(mode: LaunchMode, args: I) -> Result<Option<Overrides>, String>
where
    I: IntoIterator<Item = T>,
    T: Into<OsString> + Clone,
{
    let parsed = match mode {
        LaunchMode::Engine => EngineArgs::try_parse_from(args).map(|args| Overrides {
            addr: args.addr,
            shutdown_timeout: args.shutdown_timeout,
        }),
        LaunchMode::Combined => CombinedArgs::try_parse_from(args).map(|_| Overrides::default()),
    };
    match parsed {
        Ok(overrides) => Ok(Some(overrides)),
        Err(error)
            if matches!(
                error.kind(),
                ErrorKind::DisplayHelp | ErrorKind::DisplayVersion
            ) =>
        {
            error.print().map_err(|error| error.to_string())?;
            Ok(None)
        }
        Err(error) => Err(error.to_string()),
    }
}

fn parse_duration(value: &str) -> Result<Duration, String> {
    let duration = crate::config::parse_go_duration(value)
        .map_err(|_| "invalid shutdown timeout".to_owned())?;
    if duration.is_zero() {
        return Err("--shutdown-timeout must be positive".into());
    }
    Ok(duration)
}

fn initialize_logging() -> Result<(), String> {
    // Mode dispatch in the shared main must precede application initialization; repeated calls return an error instead of panicking.
    let _ = rustls::crypto::aws_lc_rs::default_provider().install_default();
    tracing_subscriber::fmt()
        .json()
        .flatten_event(true)
        .with_current_span(false)
        .with_span_list(false)
        // Go Engine always logs at INFO; Gateway's RUST_LOG must not suppress execution correlation logs.
        .with_max_level(tracing::Level::INFO)
        .with_writer(std::io::stderr)
        .try_init()
        .map_err(|error| format!("initialize Lyra logging: {error}"))
}

async fn run_engine(stop: CancellationToken, overrides: Overrides) -> Result<(), String> {
    let cfg = Config::from_env(overrides).map_err(|error| error.to_string())?;
    crate::service::run(cfg, stop).await
}

async fn wait_signal() -> std::io::Result<()> {
    use tokio::signal::unix::{SignalKind, signal};
    let mut interrupt = signal(SignalKind::interrupt())?;
    let mut terminate = signal(SignalKind::terminate())?;
    tokio::select! { _ = interrupt.recv() => {}, _ = terminate.recv() => {} }
    Ok(())
}

async fn run_combined(stop: CancellationToken) -> Result<(), String> {
    // Configuration export and both services run the current binary; roles are set in the Command environment, never globally.
    let binary = std::env::current_exe().map_err(|error| error.to_string())?;
    let exported = export_runtime_env(stop.clone(), &binary)
        .await
        .map_err(|error| error.to_string())?;
    let (gateway_env, engine_env) = runtime_environments(std::env::vars().collect(), exported);
    let token = engine_env
        .get("LYRA_ENGINE_TOKEN")
        .cloned()
        .unwrap_or_default();
    let supervisor = Supervisor::new(Arc::new(
        HTTPControl::new(token).map_err(|error| error.to_string())?,
    ));
    let engine = NativeProcess::start(&binary, &ENGINE_ARGUMENTS, &engine_env)
        .map_err(|error| format!("start lyra-engine: {error}"))?;
    let engine = Child::new("lyra-engine", Box::new(engine));
    let gateway = match NativeProcess::start(&binary, &[], &gateway_env) {
        Ok(process) => Child::new("tclaw-gateway", Box::new(process)),
        Err(error) => {
            let _ = supervisor.engine_start_cleanup(engine).await;
            return Err(format!("start tclaw-gateway: {error}"));
        }
    };
    supervisor
        .run(stop, engine, gateway)
        .await
        .map_err(|error| error.to_string())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn engine_keeps_listen_and_go_duration_overrides() {
        let parsed = parse_args(
            LaunchMode::Engine,
            [
                "tclaw-gateway",
                "--addr=127.0.0.1:0",
                "--shutdown-timeout=.5s",
            ],
        )
        .unwrap()
        .unwrap();
        assert_eq!(parsed.addr.as_deref(), Some("127.0.0.1:0"));
        assert_eq!(parsed.shutdown_timeout, Some(Duration::from_millis(500)));
        assert!(parse_args(LaunchMode::Engine, ["tclaw-gateway", "--unknown"]).is_err());
        assert!(parse_args(LaunchMode::Engine, ["tclaw-gateway", "runtime"]).is_err());
    }

    #[test]
    fn combined_accepts_only_supervisor_help_without_engine_flags() {
        assert!(
            parse_args(LaunchMode::Combined, ["tclaw-gateway"])
                .unwrap()
                .is_some()
        );
        for args in [
            vec!["tclaw-gateway", "--addr=:8080"],
            vec!["tclaw-gateway", "--shutdown-timeout=1s"],
            vec!["tclaw-gateway", "runtime"],
        ] {
            assert!(parse_args(LaunchMode::Combined, args).is_err());
        }
        assert!(
            parse_args(LaunchMode::Combined, ["tclaw-gateway", "--help"])
                .unwrap()
                .is_none()
        );
        assert!(
            parse_args(LaunchMode::Engine, ["tclaw-gateway", "--help"])
                .unwrap()
                .is_none()
        );
    }
}
