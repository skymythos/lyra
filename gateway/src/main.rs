#![forbid(unsafe_code)]

use std::ffi::OsString;
use std::process::ExitCode;

use lyra_engine::LaunchMode;
use lyra_engine::runtime::STARTUP_MODE_ENV;

#[derive(Debug, PartialEq, Eq)]
enum StartupMode {
    Gateway,
    Engine,
}

impl StartupMode {
    fn parse(value: Option<OsString>) -> Result<Self, String> {
        let Some(value) = value else {
            return Ok(Self::Gateway);
        };
        match value.to_str() {
            Some("gateway") => Ok(Self::Gateway),
            Some("engine") => Ok(Self::Engine),
            _ => Err(format!(
                "{STARTUP_MODE_ENV} must be gateway or engine; combined is unavailable in this edition, so run Gateway and Engine separately"
            )),
        }
    }
}

#[tokio::main]
async fn main() -> ExitCode {
    match run().await {
        Ok(()) => ExitCode::SUCCESS,
        Err(error) => {
            eprintln!("{error}");
            ExitCode::FAILURE
        }
    }
}

async fn run() -> Result<(), String> {
    // Reject unsupported roles before initializing logging, signals, or listeners.
    match StartupMode::parse(std::env::var_os(STARTUP_MODE_ENV))? {
        StartupMode::Gateway => ai_gateway::run().await.map_err(|error| {
            tracing::error!(target: "gateway", error = %error, "gateway stopped");
            error.to_string()
        }),
        StartupMode::Engine => lyra_engine::run(LaunchMode::Engine).await,
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn absent_mode_keeps_gateway_entrypoint() {
        assert_eq!(StartupMode::parse(None), Ok(StartupMode::Gateway));
    }

    #[test]
    fn explicit_modes_choose_one_role() {
        for (value, mode) in [
            ("gateway", StartupMode::Gateway),
            ("engine", StartupMode::Engine),
        ] {
            assert_eq!(StartupMode::parse(Some(value.into())), Ok(mode));
        }
    }

    #[test]
    fn empty_or_unknown_mode_is_an_error() {
        for value in ["", "runtime", "combined", "Combined", " gateway"] {
            assert!(StartupMode::parse(Some(value.into())).is_err());
        }
    }

    #[cfg(unix)]
    #[test]
    fn non_unicode_mode_is_an_error() {
        use std::os::unix::ffi::OsStringExt;
        assert!(StartupMode::parse(Some(OsString::from_vec(vec![u8::MAX]))).is_err());
    }
}
