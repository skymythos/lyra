#![forbid(unsafe_code)]

use std::{path::PathBuf, process::ExitCode};

use clap::Parser;

#[derive(Parser)]
#[command(name = "tclaw-gateway", about = "Run the Lyra data plane")]
struct Args {
    #[arg(long, default_value = ai_gateway::DEFAULT_CONFIG_PATH)]
    config: PathBuf,
    #[arg(long)]
    check_config: bool,
}

fn main() -> ExitCode {
    let args = Args::parse();
    let result = if args.check_config {
        ai_gateway::check_config(&args.config)
    } else {
        ai_gateway::run(&args.config)
    };
    match result {
        Ok(()) => ExitCode::SUCCESS,
        Err(error) => {
            eprintln!("{error}");
            ExitCode::FAILURE
        }
    }
}
