#![forbid(unsafe_code)]

use std::time::Duration;

use clap::Parser;
use mock_llm_provider::{ProviderConfig, listen, normalize_listen_addr};
use tokio::net::TcpListener;

#[derive(Debug, Parser)]
#[command(about = "Gateway-only high-performance mock LLM provider")]
struct Args {
    #[arg(long, default_value = ":18080")]
    addr: String,
    #[arg(long, default_value = "0s", value_parser = humantime_parse)]
    first_token_delay: Duration,
    #[arg(long, default_value = "0s", value_parser = humantime_parse)]
    token_interval: Duration,
    #[arg(long, default_value_t = 1, value_parser = clap::value_parser!(u32).range(1..))]
    output_tokens: u32,
}

fn humantime_parse(value: &str) -> Result<Duration, String> {
    humantime::parse_duration(value).map_err(|error| error.to_string())
}

#[tokio::main]
async fn main() {
    tracing_subscriber::fmt().json().init();
    let args = Args::parse();
    let address = match normalize_listen_addr(&args.addr) {
        Ok(address) => address,
        Err(error) => {
            tracing::error!(%error, addr = %args.addr, "invalid configuration");
            std::process::exit(2);
        }
    };
    let listener = match TcpListener::bind(address).await {
        Ok(listener) => listener,
        Err(error) => {
            tracing::error!(%error, %address, "mock LLM provider failed to bind");
            std::process::exit(1);
        }
    };
    let config = ProviderConfig {
        first_token_delay: args.first_token_delay,
        token_interval: args.token_interval,
        output_tokens: args.output_tokens,
    };
    tracing::info!(
        %address,
        first_token_delay_ms = config.first_token_delay.as_millis(),
        token_interval_ms = config.token_interval.as_millis(),
        output_tokens = config.output_tokens,
        "mock LLM provider listening"
    );
    if let Err(error) = listen(listener, config, shutdown_signal()).await {
        tracing::error!(%error, "mock LLM provider stopped");
        std::process::exit(1);
    }
}

async fn shutdown_signal() {
    #[cfg(unix)]
    {
        let mut terminate =
            tokio::signal::unix::signal(tokio::signal::unix::SignalKind::terminate())
                .expect("SIGTERM handler must be installable");
        tokio::select! {
            result = tokio::signal::ctrl_c() => {
                if let Err(error) = result {
                    tracing::error!(%error, "failed to listen for Ctrl-C");
                }
            }
            _ = terminate.recv() => {}
        }
    }
    #[cfg(not(unix))]
    if let Err(error) = tokio::signal::ctrl_c().await {
        tracing::error!(%error, "failed to listen for Ctrl-C");
    }
}
