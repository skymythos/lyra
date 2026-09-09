use std::{env, path::PathBuf, time::Duration};

use clap::Parser;
use thiserror::Error;

#[derive(Debug, Clone, Parser)]
#[command(
    name = "tclaw-gateway",
    about = "Run the TClaw AI gateway proxy",
    disable_version_flag = true
)]
pub(crate) struct Config {
    #[arg(long, env = "ADDR", default_value = ":8080")]
    pub addr: String,
    #[arg(long = "metrics.addr", env = "METRICS_ADDR", default_value = ":9090")]
    pub metrics_addr: String,
    #[arg(long = "redis.addr", env = "REDIS_ADDR")]
    pub redis_addr: Option<String>,
    #[arg(long = "redis.password", env = "REDIS_PASSWORD", default_value = "")]
    pub redis_password: String,
    #[arg(long = "redis.db", env = "REDIS_DB", default_value_t = 0)]
    pub redis_db: i64,
    #[arg(long = "redis.tls", env = "REDIS_TLS", default_value_t = false)]
    pub redis_tls: bool,
    #[arg(
        long = "platform.gateway-token",
        env = "PLATFORM_GATEWAY_TOKEN",
        default_value = ""
    )]
    pub platform_gateway_token: String,
    #[arg(long = "platform.usage-report-url", env = "PLATFORM_USAGE_REPORT_URL")]
    pub usage_report_url: Option<String>,
    #[arg(
        long = "platform.usage-batch-report-url",
        env = "PLATFORM_USAGE_BATCH_REPORT_URL",
        default_value = ""
    )]
    pub usage_batch_report_url: String,
    #[arg(
        long = "platform.hydrate-url",
        env = "PLATFORM_HYDRATE_URL",
        default_value = ""
    )]
    pub hydrate_url: String,
    #[arg(long = "quota.instance-id", env = "GATEWAY_INSTANCE_ID")]
    pub quota_instance_id: Option<String>,
    #[arg(long = "quota.sync-interval", env = "QUOTA_SYNC_INTERVAL", default_value = "20ms", value_parser = parse_duration)]
    pub quota_sync_interval: Duration,
    #[arg(long = "quota.admission-wait-timeout", env = "QUOTA_ADMISSION_WAIT_TIMEOUT", default_value = "600ms", value_parser = parse_duration)]
    pub quota_admission_wait_timeout: Duration,
    #[arg(long = "ratelimit.window", env = "RATE_LIMIT_WINDOW", default_value = "1m", value_parser = parse_duration)]
    pub rate_limit_window: Duration,
    #[arg(long = "stream.idle-timeout", env = "STREAM_IDLE_TIMEOUT", default_value = "10m", value_parser = parse_duration)]
    pub stream_idle_timeout: Duration,
    #[arg(long = "cache.l1-ttl", env = "L1_CACHE_TTL", default_value = "30s", value_parser = parse_duration)]
    pub l1_ttl: Duration,
    #[arg(
        long = "usage.backfill-dir",
        env = "USAGE_BACKFILL_DIR",
        default_value = "logs/usage-backfill"
    )]
    pub backfill_dir: PathBuf,
    #[arg(
        long = "usage.outbox-dir",
        env = "USAGE_OUTBOX_DIR",
        default_value = "logs/usage-outbox"
    )]
    pub usage_outbox_dir: PathBuf,
    #[arg(long = "usage.backfill-interval", env = "USAGE_BACKFILL_INTERVAL", default_value = "2m", value_parser = parse_duration)]
    pub backfill_interval: Duration,
    #[arg(
        long = "usage.report-workers",
        env = "USAGE_REPORT_WORKERS",
        default_value_t = 16
    )]
    pub usage_report_workers: usize,
    #[arg(
        long = "usage.report-queue-size",
        env = "USAGE_REPORT_QUEUE_SIZE",
        default_value_t = 16_384
    )]
    pub usage_report_queue_size: usize,
    #[arg(
        long = "usage.report-batch-size",
        env = "USAGE_REPORT_BATCH_SIZE",
        default_value_t = 64
    )]
    pub usage_report_batch_size: usize,
    #[arg(long = "usage.report-batch-wait", env = "USAGE_REPORT_BATCH_WAIT", default_value = "10ms", value_parser = parse_duration)]
    pub usage_report_batch_wait: Duration,
    #[arg(
        long = "usage.report-batch-max-bytes",
        env = "USAGE_REPORT_BATCH_MAX_BYTES",
        default_value_t = 512 * 1024
    )]
    pub usage_report_batch_max_bytes: usize,
    #[arg(long = "platform.hydrate-cooldown", env = "HYDRATE_COOLDOWN", default_value = "30s", value_parser = parse_duration)]
    pub hydrate_cooldown: Duration,
    #[arg(
        long = "proxy.trusted-xff-hops",
        env = "TRUSTED_XFF_HOPS",
        default_value_t = 0
    )]
    pub trusted_xff_hops: i32,
    #[arg(
        long = "token-metrics.workers",
        env = "TOKEN_METRICS_WORKERS",
        default_value_t = 4
    )]
    pub token_metric_workers: usize,
    #[arg(
        long = "token-metrics.queue-size",
        env = "TOKEN_METRICS_QUEUE_SIZE",
        default_value_t = 4096
    )]
    pub token_metric_queue_size: usize,
    #[arg(
        long = "token-metrics.max-observation-bytes",
        env = "TOKEN_METRICS_MAX_OBSERVATION_BYTES",
        default_value_t = 65_536
    )]
    pub token_metric_max_observation_bytes: usize,
    #[arg(long = "shutdown-timeout", default_value = "10s", value_parser = parse_duration)]
    pub shutdown_timeout: Duration,
    #[arg(skip)]
    pub runtime_secret_id: Option<String>,
}

#[derive(Debug, Error, PartialEq, Eq)]
pub(crate) enum ConfigError {
    #[error("redis.addr / REDIS_ADDR is required")]
    RedisAddressRequired,
    #[error("platform.usage-report-url / PLATFORM_USAGE_REPORT_URL is required")]
    UsageReportUrlRequired,
    #[error("quota.instance-id / GATEWAY_INSTANCE_ID (or POD_NAME + POD_UID) is required")]
    QuotaInstanceIdRequired,
    #[error("proxy.trusted-xff-hops / TRUSTED_XFF_HOPS must be non-negative")]
    TrustedXffHopsNegative,
    #[error("stream.idle-timeout / STREAM_IDLE_TIMEOUT must be positive")]
    StreamIdleTimeoutNotPositive,
    #[error("quota.sync-interval / QUOTA_SYNC_INTERVAL must be positive")]
    QuotaSyncIntervalNotPositive,
    #[error("quota.admission-wait-timeout / QUOTA_ADMISSION_WAIT_TIMEOUT must be positive")]
    QuotaAdmissionWaitTimeoutNotPositive,
    #[error("token metrics workers, queue size, and max observation bytes must be positive")]
    TokenMetricsInvalid,
    #[error("usage report workers and queue size must be positive")]
    UsageReporterCapacityInvalid,
    #[error("usage report batch size must be 1..64 and batch wait/max bytes must be positive")]
    UsageReporterBatchInvalid,
    #[error("usage.outbox-dir / USAGE_OUTBOX_DIR must not be empty")]
    UsageOutboxDirectoryEmpty,
}

impl Config {
    pub(crate) fn from_process() -> Result<Self, ConfigError> {
        let mut config = Self::parse();
        config.runtime_secret_id = nonempty(env::var("GATEWAY_RUNTIME_SECRET_ID").ok());
        if nonempty(config.quota_instance_id.clone()).is_none() {
            config.quota_instance_id = instance_id_from_parts(
                env::var("POD_NAME").ok().as_deref(),
                env::var("POD_UID").ok().as_deref(),
            );
        }
        config.validate()?;
        Ok(config)
    }

    pub(crate) fn validate(&self) -> Result<(), ConfigError> {
        if nonempty(self.redis_addr.clone()).is_none()
            && nonempty(self.runtime_secret_id.clone()).is_none()
        {
            return Err(ConfigError::RedisAddressRequired);
        }
        if nonempty(self.usage_report_url.clone()).is_none() {
            return Err(ConfigError::UsageReportUrlRequired);
        }
        if nonempty(self.quota_instance_id.clone()).is_none() {
            return Err(ConfigError::QuotaInstanceIdRequired);
        }
        if self.trusted_xff_hops < 0 {
            return Err(ConfigError::TrustedXffHopsNegative);
        }
        if self.stream_idle_timeout.is_zero() {
            return Err(ConfigError::StreamIdleTimeoutNotPositive);
        }
        if self.quota_sync_interval.is_zero() {
            return Err(ConfigError::QuotaSyncIntervalNotPositive);
        }
        if self.quota_admission_wait_timeout.is_zero() {
            return Err(ConfigError::QuotaAdmissionWaitTimeoutNotPositive);
        }
        if self.token_metric_workers == 0
            || self.token_metric_queue_size == 0
            || self.token_metric_max_observation_bytes == 0
        {
            return Err(ConfigError::TokenMetricsInvalid);
        }
        if self.usage_report_workers == 0 || self.usage_report_queue_size == 0 {
            return Err(ConfigError::UsageReporterCapacityInvalid);
        }
        if self.usage_outbox_dir.as_os_str().is_empty() {
            return Err(ConfigError::UsageOutboxDirectoryEmpty);
        }
        if self.usage_report_batch_size == 0
            || self.usage_report_batch_size > 64
            || self.usage_report_batch_wait.is_zero()
            || self.usage_report_batch_max_bytes == 0
        {
            return Err(ConfigError::UsageReporterBatchInvalid);
        }
        Ok(())
    }
}

fn nonempty(value: Option<String>) -> Option<String> {
    value.and_then(|value| {
        let trimmed = value.trim();
        (!trimmed.is_empty()).then(|| trimmed.to_owned())
    })
}

fn instance_id_from_parts(pod_name: Option<&str>, pod_uid: Option<&str>) -> Option<String> {
    match (pod_name.map(str::trim), pod_uid.map(str::trim)) {
        (Some(name), Some(uid)) if !name.is_empty() && !uid.is_empty() => {
            Some(format!("{name}/{uid}"))
        }
        (Some(name), _) if !name.is_empty() => Some(name.to_owned()),
        _ => None,
    }
}

fn parse_duration(raw: &str) -> Result<Duration, String> {
    humantime::parse_duration(raw).map_err(|error| error.to_string())
}

#[cfg(test)]
mod tests {
    use super::*;

    fn valid() -> Config {
        Config::try_parse_from([
            "tclaw-gateway",
            "--redis.addr",
            "127.0.0.1:6379",
            "--platform.usage-report-url",
            "http://platform/usage/report",
            "--quota.instance-id",
            "gateway-0/uid",
        ])
        .expect("parse config")
    }

    #[test]
    fn removed_private_runtime_flags_are_rejected() {
        for flag in [
            "--lyra.gateway-token",
            "--lyra.delegation-key",
            "--lyra.engine-url",
            "--lyra.engine-token",
            "--platform.attempt-report-url",
            "--platform.lyra-execution-report-url",
        ] {
            let error = Config::try_parse_from(["tclaw-gateway", flag, "unused"])
                .expect_err("removed private runtime option must not be accepted");
            assert_eq!(error.kind(), clap::error::ErrorKind::UnknownArgument);
        }
    }

    #[test]
    fn parses_go_compatible_defaults_and_dotted_flags() {
        let config = valid();
        assert_eq!(config.addr, ":8080");
        assert_eq!(config.metrics_addr, ":9090");
        assert_eq!(config.quota_sync_interval, Duration::from_millis(20));
        assert_eq!(
            config.quota_admission_wait_timeout,
            Duration::from_millis(600)
        );
        assert_eq!(config.rate_limit_window, Duration::from_secs(60));
        assert_eq!(config.stream_idle_timeout, Duration::from_secs(10 * 60));
        assert_eq!(config.backfill_interval, Duration::from_secs(120));
        assert_eq!(config.usage_outbox_dir, PathBuf::from("logs/usage-outbox"));
        assert_eq!(config.usage_report_workers, 16);
        assert_eq!(config.usage_report_queue_size, 16_384);
        assert_eq!(config.usage_report_batch_size, 64);
        assert_eq!(config.usage_report_batch_wait, Duration::from_millis(10));
        assert_eq!(config.usage_report_batch_max_bytes, 512 * 1024);
        assert_eq!(config.token_metric_max_observation_bytes, 65_536);
        assert_eq!(config.validate(), Ok(()));
    }

    #[test]
    fn derives_instance_id_using_go_precedence() {
        assert_eq!(
            instance_id_from_parts(Some("gateway-0"), Some("uid")),
            Some("gateway-0/uid".into())
        );
        assert_eq!(
            instance_id_from_parts(Some("gateway-0"), None),
            Some("gateway-0".into())
        );
        assert_eq!(instance_id_from_parts(None, Some("uid")), None);
    }

    #[test]
    fn rejects_invalid_operational_values() {
        let mut config = valid();
        config.trusted_xff_hops = -1;
        assert_eq!(config.validate(), Err(ConfigError::TrustedXffHopsNegative));
        config.trusted_xff_hops = 0;
        config.quota_admission_wait_timeout = Duration::ZERO;
        assert_eq!(
            config.validate(),
            Err(ConfigError::QuotaAdmissionWaitTimeoutNotPositive)
        );
        config.quota_admission_wait_timeout = Duration::from_millis(600);
        config.token_metric_workers = 0;
        assert_eq!(config.validate(), Err(ConfigError::TokenMetricsInvalid));
    }
}
