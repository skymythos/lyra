//! Process configuration wires service dependencies only; Platform publishes product policy.
use std::{collections::HashMap, time::Duration};

use thiserror::Error;

mod duration;
pub use duration::parse_go_duration;

/// Use the Go Engine default listen port.
const DEFAULT_ADDR: &str = ":8080";
/// Use the Go Engine local HTTP shutdown budget; see runtime for the overall supervision budget.
const DEFAULT_SHUTDOWN: Duration = Duration::from_secs(10);
/// Existing Engine's independent durable report path; the combined image overrides it through an environment variable.
const DEFAULT_OUTBOX: &str = "/var/lib/lyra-engine/lyra-report-outbox";
/// Redis standalone supports the DB range allowed by the existing Go configuration.
const MAX_REDIS_DB: u8 = 15;

#[derive(Clone, Default)]
pub struct Overrides {
    pub addr: Option<String>,
    pub shutdown_timeout: Option<Duration>,
}

// Credentials do not derive Debug, preventing startup errors from accidentally printing the entire configuration.
#[derive(Clone)]
pub struct Config {
    pub addr: String,
    pub shutdown_timeout: Duration,
    pub gateway_internal_url: String,
    pub gateway_token: String,
    pub engine_token: String,
    pub platform_internal_url: String,
    pub platform_token: String,
    pub execution_report_url: String,
    pub execution_report_token: String,
    pub report_outbox_dir: String,
    pub session_redis_addr: String,
    pub session_redis_password: String,
    pub session_redis_db: u8,
    pub session_redis_tls: bool,
}

#[derive(Debug, Error)]
#[error("{0}")]
pub struct ConfigError(String);

impl Config {
    pub fn from_env(overrides: Overrides) -> Result<Self, ConfigError> {
        Self::from_values(&std::env::vars().collect(), overrides)
    }

    /// Validate explicit arguments before environment variables; startup accepts either all six integration settings or none.
    pub fn from_values(
        values: &HashMap<String, String>,
        overrides: Overrides,
    ) -> Result<Self, ConfigError> {
        let value = |key: &str| values.get(key).cloned().unwrap_or_default();
        let platform_internal_url = value("PLATFORM_INTERNAL_URL");
        let mut execution_report_url = value("LYRA_EXECUTION_REPORT_URL");
        if execution_report_url.is_empty() && !platform_internal_url.is_empty() {
            execution_report_url = format!(
                "{}/inner/api/v1/gateway/lyra/executions",
                platform_internal_url.trim_end_matches('/')
            );
        }
        let cfg = Self {
            addr: overrides
                .addr
                .unwrap_or_else(|| nonempty(value("ADDR"), DEFAULT_ADDR)),
            shutdown_timeout: shutdown_timeout(values, overrides.shutdown_timeout)?,
            gateway_internal_url: value("GATEWAY_INTERNAL_URL"),
            gateway_token: value("LYRA_GATEWAY_TOKEN"),
            engine_token: value("LYRA_ENGINE_TOKEN"),
            platform_internal_url,
            platform_token: value("LYRA_PLATFORM_TOKEN"),
            execution_report_url,
            execution_report_token: value("LYRA_EXECUTION_REPORT_TOKEN"),
            report_outbox_dir: nonempty(value("LYRA_REPORT_OUTBOX_DIR"), DEFAULT_OUTBOX),
            session_redis_addr: value("LYRA_SESSION_REDIS_ADDR"),
            session_redis_password: value("LYRA_SESSION_REDIS_PASSWORD"),
            session_redis_db: parse_db(&value("LYRA_SESSION_REDIS_DB"))?,
            session_redis_tls: parse_bool(&value("LYRA_SESSION_REDIS_TLS"))?,
        };
        cfg.validate()?;
        Ok(cfg)
    }

    pub fn integration_enabled(&self) -> bool {
        self.integration_values()
            .iter()
            .all(|value| !value.is_empty())
    }

    fn integration_values(&self) -> [&str; 6] {
        [
            &self.gateway_internal_url,
            &self.gateway_token,
            &self.engine_token,
            &self.platform_internal_url,
            &self.platform_token,
            &self.execution_report_token,
        ]
    }

    fn validate(&self) -> Result<(), ConfigError> {
        if self.addr.trim().is_empty() || self.shutdown_timeout.is_zero() {
            return Err(ConfigError(
                "ADDR and SHUTDOWN_TIMEOUT must be positive/nonempty".into(),
            ));
        }
        let configured = self
            .integration_values()
            .iter()
            .filter(|v| !v.is_empty())
            .count();
        if configured != 0 && !self.integration_enabled() {
            return Err(ConfigError("Gateway, Engine, and Platform Lyra integration settings, including LYRA_EXECUTION_REPORT_TOKEN, must be configured together".into()));
        }
        if !self.gateway_internal_url.is_empty() {
            validate_gateway_url(&self.gateway_internal_url)?;
        }
        Ok(())
    }

    pub fn listen_addr(&self) -> String {
        if self.addr.starts_with(':') {
            format!("[::]{}", self.addr)
        } else {
            self.addr.clone()
        }
    }
}

fn nonempty(value: String, default: &str) -> String {
    if value.is_empty() {
        default.into()
    } else {
        value
    }
}

fn shutdown_timeout(
    values: &HashMap<String, String>,
    override_value: Option<Duration>,
) -> Result<Duration, ConfigError> {
    if let Some(value) = override_value {
        return Ok(value);
    }
    match values.get("SHUTDOWN_TIMEOUT").filter(|s| !s.is_empty()) {
        None => Ok(DEFAULT_SHUTDOWN),
        Some(value) => {
            parse_go_duration(value).map_err(|_| ConfigError("invalid SHUTDOWN_TIMEOUT".into()))
        }
    }
}

fn parse_db(value: &str) -> Result<u8, ConfigError> {
    if value.is_empty() {
        return Ok(0);
    }
    value
        .parse::<u8>()
        .ok()
        .filter(|db| *db <= MAX_REDIS_DB)
        .ok_or_else(|| ConfigError("invalid LYRA_SESSION_REDIS_DB".into()))
}

fn parse_bool(value: &str) -> Result<bool, ConfigError> {
    match value {
        "" | "0" | "f" | "F" | "false" | "FALSE" | "False" => Ok(false),
        "1" | "t" | "T" | "true" | "TRUE" | "True" => Ok(true),
        _ => Err(ConfigError("invalid LYRA_SESSION_REDIS_TLS".into())),
    }
}

fn validate_gateway_url(value: &str) -> Result<(), ConfigError> {
    let invalid =
        || ConfigError("GATEWAY_INTERNAL_URL must be an absolute listener root URL".into());
    let parsed = url::Url::parse(value.trim()).map_err(|_| invalid())?;
    if !matches!(parsed.scheme(), "http" | "https")
        || parsed.host_str().is_none()
        || !matches!(parsed.path(), "" | "/")
        || parsed.query().is_some()
        || parsed.fragment().is_some()
    {
        return Err(invalid());
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;

    fn complete() -> HashMap<String, String> {
        [
            ("GATEWAY_INTERNAL_URL", "http://gateway.internal"),
            ("LYRA_GATEWAY_TOKEN", "gateway"),
            ("LYRA_ENGINE_TOKEN", "engine"),
            ("PLATFORM_INTERNAL_URL", "http://platform.internal"),
            ("LYRA_PLATFORM_TOKEN", "catalog"),
            ("LYRA_EXECUTION_REPORT_TOKEN", "report"),
        ]
        .into_iter()
        .map(|(k, v)| (k.into(), v.into()))
        .collect()
    }

    #[test]
    fn partial_integration_and_invalid_listener_fail_before_start() {
        let mut values = complete();
        values.remove("LYRA_EXECUTION_REPORT_TOKEN");
        assert!(Config::from_values(&values, Overrides::default()).is_err());
        let mut values = complete();
        values.insert(
            "GATEWAY_INTERNAL_URL".into(),
            "http://gateway/private".into(),
        );
        assert!(Config::from_values(&values, Overrides::default()).is_err());
    }

    #[test]
    fn explicit_timeout_overrides_invalid_environment_and_report_token_is_distinct() {
        let mut values = complete();
        values.insert("SHUTDOWN_TIMEOUT".into(), "later".into());
        let overrides = Overrides {
            addr: Some("127.0.0.1:0".into()),
            shutdown_timeout: Some(Duration::from_secs(20)),
        };
        let cfg = Config::from_values(&values, overrides).unwrap();
        assert!(cfg.integration_enabled());
        assert_eq!(cfg.execution_report_token, "report");
        assert_eq!(cfg.platform_token, "catalog");
        assert_eq!(
            cfg.execution_report_url,
            "http://platform.internal/inner/api/v1/gateway/lyra/executions"
        );
    }

    #[test]
    fn redis_and_boolean_validation_follow_go_contract() {
        assert_eq!(parse_db("15").unwrap(), 15);
        assert!(parse_db("16").is_err());
        assert!(parse_db("-1").is_err());
        assert!(parse_bool("TRUE").unwrap());
        assert!(!parse_bool("False").unwrap());
        assert!(parse_bool("yes").is_err());
    }
}
