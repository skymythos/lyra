use std::{
    fs::{self, File},
    io::Read,
    net::SocketAddr,
    path::{Path, PathBuf},
    time::Duration,
};

use serde::Deserialize;
use serde_yaml_ng::Value;
use thiserror::Error;
use url::Url;

mod duration;

pub(crate) const DEFAULT_PATH: &str = "/etc/lyra/gateway.yaml";

pub(crate) struct Startup {
    pub role: Role,
    pub observability: Observability,
    pub log_level: tracing::Level,
}

pub(crate) enum Role {
    Gateway(Config, Option<Remote>),
    Engine(
        lyra_engine::config::Config,
        lyra_engine::config::ListenerConfig,
    ),
    All(Config, lyra_engine::config::Config),
}

pub(crate) struct Remote {
    pub engine_url: String,
    pub callback_listen: String,
    pub engine_token: String,
    pub gateway_token: String,
}

pub(crate) struct Observability {
    pub metrics_addr: Option<String>,
    pub otlp_endpoint: Option<Url>,
}

pub(crate) struct Config {
    pub addr: String,
    pub redis_addr: String,
    pub redis_password: String,
    pub redis_db: i64,
    pub redis_tls: bool,
    pub platform_gateway_token: String,
    pub usage_report_url: String,
    pub supply_default_report_url: String,
    pub hydrate_url: String,
    pub quota_instance_prefix: String,
    pub lyra_max_executions: usize,
    pub lyra_delegation_key: String,
    pub quota_sync_interval: Duration,
    pub quota_admission_wait_timeout: Duration,
    pub rate_limit_window: Duration,
    pub stream_idle_timeout: Duration,
    pub text_stream_conversion_enabled: bool,
    pub decision_routing_enabled: bool,
    pub l1_ttl: Duration,
    pub hydrate_cooldown: Duration,
    pub trusted_xff_hops: usize,
    pub token_metric_workers: usize,
    pub token_metric_queue_size: usize,
    pub token_metric_max_observation_bytes: usize,
    pub shutdown_timeout: Duration,
}

#[derive(Clone, Copy, Default, Deserialize)]
enum Mode {
    #[default]
    #[serde(rename = "ai-gateway", alias = "gateway")]
    Gateway,
    #[serde(rename = "lyra-engine", alias = "engine")]
    Engine,
    #[serde(rename = "all")]
    All,
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct Document {
    version: u32,
    #[serde(default)]
    mode: Mode,
    gateway: Option<Gateway>,
    redis: Redis,
    control_plane: ControlPlane,
    engine: Option<Engine>,
    remote: Option<RemoteFields>,
    #[serde(default)]
    log: Log,
    #[serde(default)]
    observability: ObservabilityFields,
}

#[derive(Deserialize)]
#[serde(default, deny_unknown_fields)]
struct Gateway {
    listen: String,
    instance_prefix: String,
    delegation_key_file: Option<PathBuf>,
    lyra_max_executions: usize,
    quota_sync_interval: String,
    quota_admission_wait_timeout: String,
    rate_limit_window: String,
    stream_idle_timeout: String,
    text_stream_conversion_enabled: bool,
    decision_routing_enabled: bool,
    l1_ttl: String,
    hydrate_cooldown: String,
    trusted_xff_hops: usize,
    token_metric_workers: usize,
    token_metric_queue_size: usize,
    token_metric_max_observation_bytes: usize,
    shutdown_timeout: String,
}

impl Default for Gateway {
    fn default() -> Self {
        Self {
            listen: ":8080".into(),
            instance_prefix: "gateway".into(),
            delegation_key_file: None,
            lyra_max_executions: 64,
            quota_sync_interval: "20ms".into(),
            quota_admission_wait_timeout: "600ms".into(),
            rate_limit_window: "1m".into(),
            stream_idle_timeout: "10m".into(),
            text_stream_conversion_enabled: true,
            decision_routing_enabled: true,
            l1_ttl: "30s".into(),
            hydrate_cooldown: "30s".into(),
            trusted_xff_hops: 0,
            token_metric_workers: 4,
            token_metric_queue_size: 4096,
            token_metric_max_observation_bytes: 65_536,
            shutdown_timeout: "10s".into(),
        }
    }
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct Redis {
    addr: String,
    password_file: Option<PathBuf>,
    #[serde(default)]
    db: u8,
    #[serde(default)]
    tls: bool,
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct ControlPlane {
    base_url: String,
    callback_token_file: Option<PathBuf>,
    usage_report_url: Option<String>,
    hydrate_url: Option<String>,
    #[serde(default = "enabled")]
    hydrate_enabled: bool,
}

fn enabled() -> bool {
    true
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct Engine {
    listen: Option<String>,
    shutdown_timeout: Option<String>,
    #[serde(default)]
    content_capture_ttl_seconds: u32,
    composition_tool_candidate_max_output_tokens: Option<u32>,
    version_url: Option<String>,
    catalog_token_file: PathBuf,
    report_token_file: PathBuf,
    report_url: Option<String>,
    report_dir: Option<PathBuf>,
    session_redis: Option<Redis>,
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct RemoteFields {
    engine_url: Option<String>,
    gateway_url: Option<String>,
    callback_listen: Option<String>,
    engine_token_file: PathBuf,
    gateway_token_file: PathBuf,
}

#[derive(Deserialize)]
#[serde(default, deny_unknown_fields)]
struct Log {
    level: String,
}

impl Default for Log {
    fn default() -> Self {
        Self {
            level: "info".into(),
        }
    }
}

#[derive(Default, Deserialize)]
#[serde(deny_unknown_fields)]
struct ObservabilityFields {
    metrics_enabled: Option<bool>,
    metrics_listen: Option<String>,
    otlp: Option<Otlp>,
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct Otlp {
    traces_endpoint: String,
}

#[derive(Debug, Error)]
#[error("{file}: {field}: {reason}")]
pub(crate) struct ConfigError {
    file: PathBuf,
    field: String,
    reason: &'static str,
}

struct Source<'a>(&'a Path);

pub(crate) fn load(path: &Path) -> Result<Startup, ConfigError> {
    let source = Source(path);
    let input = fs::read_to_string(path)
        .map_err(|_| source.error("configuration", "cannot read YAML file"))?;
    let value: Value = serde_yaml_ng::from_str(&input).map_err(|error| {
        let field = error.location().map_or_else(
            || "configuration".into(),
            |loc| format!("line {}, column {}", loc.line(), loc.column()),
        );
        source.error(field, "invalid YAML or duplicate key")
    })?;
    validate_values(&source, &value, "configuration")?;
    let document: Document = serde_path_to_error::deserialize(value).map_err(|error| {
        let reason = match error.inner().to_string() {
            message if message.starts_with("unknown field") => "unknown field",
            message if message.starts_with("missing field") => "missing required field",
            message if message.starts_with("unknown variant") => "unknown value",
            _ => "invalid field type or value",
        };
        source.error(error.path().to_string(), reason)
    })?;
    if document.version != 1 {
        return Err(source.error("version", "unsupported configuration version"));
    }
    document.resolve(&source)
}

fn validate_values(source: &Source<'_>, value: &Value, field: &str) -> Result<(), ConfigError> {
    match value {
        Value::Null => Err(source.error(field, "empty values are not allowed")),
        Value::Tagged(_) => Err(source.error(field, "YAML tags are not allowed")),
        Value::String(s) if s.trim().is_empty() => {
            Err(source.error(field, "empty values are not allowed"))
        }
        Value::String(s) if s.contains("${") || s.contains("$(") => {
            Err(source.error(field, "environment placeholders are not allowed"))
        }
        Value::Mapping(map) => {
            for (key, value) in map {
                let Some(key) = key.as_str().filter(|key| {
                    !key.is_empty()
                        && key.len() <= 64
                        && key.bytes().all(|c| c.is_ascii_alphanumeric() || c == b'_')
                }) else {
                    return Err(source.error(field, "invalid field name"));
                };
                validate_values(source, value, &format!("{field}.{key}"))?;
            }
            Ok(())
        }
        _ => Ok(()),
    }
}

impl Document {
    fn resolve(self, source: &Source<'_>) -> Result<Startup, ConfigError> {
        let log_level = self.log.level.parse().map_err(|_| {
            source.error("log.level", "expected trace, debug, info, warn, or error")
        })?;
        let gateway_enabled = !matches!(self.mode, Mode::Engine);
        let observability = self.observability.resolve(source, gateway_enabled)?;
        let base_url = source.url(
            "control_plane.base_url",
            &self.control_plane.base_url,
            false,
        )?;
        let role = match self.mode {
            Mode::Gateway => {
                source.forbidden("engine", self.engine.is_some())?;
                let remote = self
                    .remote
                    .map(|remote| remote.gateway(source))
                    .transpose()?;
                Role::Gateway(
                    self.gateway.unwrap_or_default().resolve(
                        source,
                        &self.redis,
                        &self.control_plane,
                        &base_url,
                        remote.is_some(),
                    )?,
                    remote,
                )
            }
            Mode::Engine => {
                source.forbidden("gateway", self.gateway.is_some())?;
                source.forbidden(
                    "control_plane.callback_token_file",
                    self.control_plane.callback_token_file.is_some(),
                )?;
                source.forbidden(
                    "control_plane.usage_report_url",
                    self.control_plane.usage_report_url.is_some(),
                )?;
                source.forbidden(
                    "control_plane.hydrate_url",
                    self.control_plane.hydrate_url.is_some(),
                )?;
                let engine = source.required("engine", self.engine)?;
                let listen = source.required("engine.listen", engine.listen.as_deref())?;
                let addr = source.listen("engine.listen", listen)?;
                let shutdown_timeout = duration::parse_go_duration(
                    engine.shutdown_timeout.as_deref().unwrap_or("10s"),
                )
                .ok()
                .filter(|duration| !duration.is_zero())
                .ok_or_else(|| {
                    source.error("engine.shutdown_timeout", "expected a positive duration")
                })?;
                let remote = source.required("remote", self.remote)?;
                let listener = remote.engine(source, addr, shutdown_timeout)?;
                let engine = engine.resolve(source, &self.redis, &base_url)?;
                Role::Engine(engine, listener)
            }
            Mode::All => {
                source.forbidden("remote", self.remote.is_some())?;
                let engine = source.required("engine", self.engine)?;
                source.forbidden("engine.listen", engine.listen.is_some())?;
                source.forbidden("engine.shutdown_timeout", engine.shutdown_timeout.is_some())?;
                let gateway = self.gateway.unwrap_or_default().resolve(
                    source,
                    &self.redis,
                    &self.control_plane,
                    &base_url,
                    true,
                )?;
                Role::All(gateway, engine.resolve(source, &self.redis, &base_url)?)
            }
        };
        Ok(Startup {
            role,
            observability,
            log_level,
        })
    }
}

impl ObservabilityFields {
    fn resolve(
        &self,
        source: &Source<'_>,
        gateway_enabled: bool,
    ) -> Result<Observability, ConfigError> {
        let enabled = self.metrics_enabled.unwrap_or(gateway_enabled);
        source.forbidden("observability.metrics_enabled", !gateway_enabled && enabled)?;
        if !enabled && self.metrics_listen.is_some() {
            return Err(source.error("observability.metrics_listen", "metrics are disabled"));
        }
        let metrics_addr = enabled
            .then(|| {
                source.listen(
                    "observability.metrics_listen",
                    self.metrics_listen.as_deref().unwrap_or(":9090"),
                )
            })
            .transpose()?;
        let otlp_endpoint = self
            .otlp
            .as_ref()
            .map(|otlp| {
                source.url(
                    "observability.otlp.traces_endpoint",
                    &otlp.traces_endpoint,
                    false,
                )
            })
            .transpose()?;
        Ok(Observability {
            metrics_addr,
            otlp_endpoint,
        })
    }
}

impl Gateway {
    fn resolve(
        self,
        source: &Source<'_>,
        redis: &Redis,
        plane: &ControlPlane,
        base: &Url,
        lyra: bool,
    ) -> Result<Config, ConfigError> {
        let addr = source.listen("gateway.listen", &self.listen)?;
        if self.instance_prefix.len() > 128
            || !self
                .instance_prefix
                .bytes()
                .all(|c| c.is_ascii_alphanumeric() || b"._-".contains(&c))
        {
            return Err(source.error("gateway.instance_prefix", "expected a name of at most 128 alphanumeric, dot, hyphen, or underscore characters"));
        }
        for (field, value) in [
            ("gateway.lyra_max_executions", self.lyra_max_executions),
            ("gateway.token_metric_workers", self.token_metric_workers),
            (
                "gateway.token_metric_queue_size",
                self.token_metric_queue_size,
            ),
            (
                "gateway.token_metric_max_observation_bytes",
                self.token_metric_max_observation_bytes,
            ),
        ] {
            if value == 0 || value > tokio::sync::Semaphore::MAX_PERMITS {
                return Err(source.error(field, "must be a positive supported limit"));
            }
        }
        let usage_url = source.endpoint(
            "control_plane.usage_report_url",
            plane.usage_report_url.as_deref(),
            base,
            "/inner/api/v1/gateway/usage/report",
        )?;
        if !plane.hydrate_enabled && plane.hydrate_url.is_some() {
            return Err(source.error("control_plane.hydrate_url", "hydration is disabled"));
        }
        let hydrate_url = if plane.hydrate_enabled {
            source.endpoint(
                "control_plane.hydrate_url",
                plane.hydrate_url.as_deref(),
                base,
                "/inner/api/v1/apikey/hydrate",
            )?
        } else {
            String::new()
        };
        let redis_addr = redis.validate(source, "redis", true)?;
        let key_file = self.delegation_key_file.as_deref();
        if lyra {
            source.required("gateway.delegation_key_file", key_file)?;
        }
        let key = if let Some(key_file) = key_file {
            let key = source.secret("gateway.delegation_key_file", key_file)?;
            if key.len() < 32 {
                return Err(source.error(
                    "gateway.delegation_key_file",
                    "signing key must be at least 32 bytes",
                ));
            }
            key
        } else {
            String::new()
        };
        let token_file = source.required(
            "control_plane.callback_token_file",
            plane.callback_token_file.as_deref(),
        )?;
        Ok(Config {
            addr,
            redis_addr,
            redis_password: redis.password(source, "redis")?,
            redis_db: i64::from(redis.db),
            redis_tls: redis.tls,
            platform_gateway_token: source
                .token("control_plane.callback_token_file", token_file)?,
            usage_report_url: usage_url,
            supply_default_report_url: format!(
                "{}/inner/api/v1/gateway/usage/report",
                base.as_str().trim_end_matches('/')
            ),
            hydrate_url,
            quota_instance_prefix: self.instance_prefix,
            lyra_max_executions: self.lyra_max_executions,
            lyra_delegation_key: key,
            quota_sync_interval: source
                .duration("gateway.quota_sync_interval", &self.quota_sync_interval)?,
            quota_admission_wait_timeout: source.duration(
                "gateway.quota_admission_wait_timeout",
                &self.quota_admission_wait_timeout,
            )?,
            rate_limit_window: source
                .duration("gateway.rate_limit_window", &self.rate_limit_window)?,
            stream_idle_timeout: source
                .duration("gateway.stream_idle_timeout", &self.stream_idle_timeout)?,
            text_stream_conversion_enabled: self.text_stream_conversion_enabled,
            decision_routing_enabled: self.decision_routing_enabled,
            l1_ttl: source.duration("gateway.l1_ttl", &self.l1_ttl)?,
            hydrate_cooldown: source
                .duration("gateway.hydrate_cooldown", &self.hydrate_cooldown)?,
            trusted_xff_hops: self.trusted_xff_hops,
            token_metric_workers: self.token_metric_workers,
            token_metric_queue_size: self.token_metric_queue_size,
            token_metric_max_observation_bytes: self.token_metric_max_observation_bytes,
            shutdown_timeout: source
                .duration("gateway.shutdown_timeout", &self.shutdown_timeout)?,
        })
    }
}

impl Engine {
    fn resolve(
        self,
        source: &Source<'_>,
        redis: &Redis,
        base: &Url,
    ) -> Result<lyra_engine::config::Config, ConfigError> {
        if self.content_capture_ttl_seconds > 86400 {
            return Err(source.error(
                "engine.content_capture_ttl_seconds",
                "expected 0 to 86400 seconds",
            ));
        }
        redis.validate(source, "redis", true)?;
        let (redis, group) = self
            .session_redis
            .as_ref()
            .map_or((redis, "redis"), |redis| (redis, "engine.session_redis"));
        let session_redis_addr = redis.validate(source, group, false)?;
        let platform_version_url = source.endpoint(
            "engine.version_url",
            self.version_url.as_deref(),
            base,
            "/inner/api/v1/admin/lyra_modes/version/get",
        )?;
        let execution_report_url = source.endpoint(
            "engine.report_url",
            self.report_url.as_deref(),
            base,
            "/inner/api/v1/gateway/lyra/executions",
        )?;
        let report_dir = self
            .report_dir
            .as_deref()
            .unwrap_or(Path::new("/var/lib/lyra-engine/lyra-report-outbox"));
        let report_outbox_dir = source.resolve_path("engine.report_dir", report_dir)?;
        Ok(lyra_engine::config::Config {
            content_capture_ttl_seconds: self.content_capture_ttl_seconds,
            composition_tool_candidate_max_output_tokens: self
                .composition_tool_candidate_max_output_tokens
                .unwrap_or(
                    lyra_engine::config::DEFAULT_COMPOSITION_TOOL_CANDIDATE_MAX_OUTPUT_TOKENS,
                ),
            platform_version_url,
            platform_token: source.token("engine.catalog_token_file", &self.catalog_token_file)?,
            execution_report_url,
            execution_report_token: source
                .token("engine.report_token_file", &self.report_token_file)?,
            report_outbox_dir,
            session_redis_addr,
            session_redis_password: redis.password(source, group)?,
            session_redis_db: redis.db,
            session_redis_tls: redis.tls,
        })
    }
}

impl RemoteFields {
    fn gateway(self, source: &Source<'_>) -> Result<Remote, ConfigError> {
        source.forbidden("remote.gateway_url", self.gateway_url.is_some())?;
        let engine_url = source.required("remote.engine_url", self.engine_url.as_deref())?;
        let listen = source.required("remote.callback_listen", self.callback_listen.as_deref())?;
        Ok(Remote {
            engine_url: source.url("remote.engine_url", engine_url, true)?.into(),
            callback_listen: source.listen("remote.callback_listen", listen)?,
            engine_token: source.token("remote.engine_token_file", &self.engine_token_file)?,
            gateway_token: source.token("remote.gateway_token_file", &self.gateway_token_file)?,
        })
    }

    fn engine(
        self,
        source: &Source<'_>,
        addr: String,
        shutdown_timeout: Duration,
    ) -> Result<lyra_engine::config::ListenerConfig, ConfigError> {
        source.forbidden("remote.engine_url", self.engine_url.is_some())?;
        source.forbidden("remote.callback_listen", self.callback_listen.is_some())?;
        let gateway_url = source.required("remote.gateway_url", self.gateway_url.as_deref())?;
        Ok(lyra_engine::config::ListenerConfig {
            addr,
            shutdown_timeout,
            gateway_url: source.url("remote.gateway_url", gateway_url, true)?.into(),
            engine_token: source.token("remote.engine_token_file", &self.engine_token_file)?,
            gateway_token: source.token("remote.gateway_token_file", &self.gateway_token_file)?,
        })
    }
}

impl Redis {
    fn validate(
        &self,
        source: &Source<'_>,
        group: &str,
        allow_cluster: bool,
    ) -> Result<String, ConfigError> {
        if self.db > 15 {
            return Err(source.error(
                format!("{group}.db"),
                "expected a Redis database from 0 through 15",
            ));
        }
        let field = format!("{group}.addr");
        let seeds = self.addr.split(',').map(str::trim).collect::<Vec<_>>();
        if seeds.len() > 1 && (!allow_cluster || self.db != 0) {
            return Err(source.error(field, "multiple Redis seeds require a gateway Redis cluster at database 0; configure a standalone engine.session_redis for sessions"));
        }
        let addresses = seeds
            .into_iter()
            .map(|seed| {
                if seed.contains("://") {
                    return Err(source.error(
                        &field,
                        "use host:port without a URL scheme and set tls explicitly",
                    ));
                }
                let raw = format!("redis://{seed}");
                let valid = Url::parse(&raw).ok().filter(|url| {
                    url.port() != Some(0)
                        && url.username().is_empty()
                        && url.password().is_none()
                        && matches!(url.path(), "" | "/")
                        && url.query().is_none()
                        && url.fragment().is_none()
                        && !seed.contains(char::is_whitespace)
                });
                valid
                    .and_then(|url| {
                        Some(format!(
                            "{}:{}",
                            url.host_str()?,
                            url.port().unwrap_or(6379)
                        ))
                    })
                    .ok_or_else(|| {
                        source.error(
                            &field,
                            "expected Redis host or host:port without credentials",
                        )
                    })
            })
            .collect::<Result<Vec<_>, _>>()?;
        Ok(addresses.join(","))
    }

    fn password(&self, source: &Source<'_>, group: &str) -> Result<String, ConfigError> {
        self.password_file
            .as_deref()
            .map(|file| source.secret(&format!("{group}.password_file"), file))
            .transpose()
            .map(Option::unwrap_or_default)
    }
}

impl Source<'_> {
    fn error(&self, field: impl Into<String>, reason: &'static str) -> ConfigError {
        ConfigError {
            file: self.0.to_owned(),
            field: field.into(),
            reason,
        }
    }

    fn required<T>(&self, field: &str, value: Option<T>) -> Result<T, ConfigError> {
        value.ok_or_else(|| self.error(field, "required for this mode"))
    }

    fn forbidden(&self, field: &str, present: bool) -> Result<(), ConfigError> {
        if present {
            return Err(self.error(field, "not allowed in this mode"));
        }
        Ok(())
    }

    fn listen(&self, field: &str, value: &str) -> Result<String, ConfigError> {
        let normalized = if value.starts_with(':') {
            format!("0.0.0.0{value}")
        } else {
            value.into()
        };
        normalized
            .parse::<SocketAddr>()
            .ok()
            .filter(|addr| {
                addr.port() != 0
                    || (addr.ip().is_loopback()
                        && matches!(field, "gateway.listen" | "observability.metrics_listen"))
            })
            .map(|_| value.to_owned())
            .ok_or_else(|| self.error(field, "expected a numeric listen address with a valid port"))
    }

    fn duration(&self, field: &str, value: &str) -> Result<Duration, ConfigError> {
        humantime::parse_duration(value)
            .ok()
            .filter(|d| d.as_millis() > 0 && d.as_secs() <= 365 * 24 * 60 * 60)
            .ok_or_else(|| self.error(field, "expected a duration from 1ms through 365d"))
    }

    fn url(&self, field: &str, value: &str, root: bool) -> Result<Url, ConfigError> {
        Url::parse(value)
            .ok()
            .filter(|url| {
                matches!(url.scheme(), "http" | "https")
                    && url.host_str().is_some()
                    && url.port() != Some(0)
                    && !value.contains(char::is_whitespace)
                    && url.username().is_empty()
                    && url.password().is_none()
                    && url.fragment().is_none()
                    && url.query().is_none()
                    && (!root || url.path() == "/")
            })
            .ok_or_else(|| {
                self.error(
                    field,
                    "expected an absolute HTTP(S) URL without credentials, query, or fragment",
                )
            })
    }

    fn endpoint(
        &self,
        field: &str,
        configured: Option<&str>,
        base: &Url,
        route: &str,
    ) -> Result<String, ConfigError> {
        if let Some(value) = configured {
            return self.url(field, value, false).map(Into::into);
        }
        Ok(format!("{}{route}", base.as_str().trim_end_matches('/')))
    }

    fn resolve_path(&self, field: &str, path: &Path) -> Result<PathBuf, ConfigError> {
        if path.as_os_str().as_encoded_bytes().contains(&0) {
            return Err(self.error(field, "invalid file path"));
        }
        Ok(self.0.parent().unwrap_or(Path::new(".")).join(path))
    }

    fn token(&self, field: &str, path: &Path) -> Result<String, ConfigError> {
        let token = self.secret(field, path)?;
        if !token.bytes().all(|c| c.is_ascii_graphic()) {
            return Err(self.error(field, "token must contain visible ASCII without whitespace"));
        }
        Ok(token)
    }

    fn secret(&self, field: &str, path: &Path) -> Result<String, ConfigError> {
        const LIMIT: u64 = 64 * 1024;
        let path = self.resolve_path(field, path)?;
        let invalid = || {
            self.error(
                field,
                "secret reference must be a readable, nonempty regular file",
            )
        };
        let metadata = fs::metadata(&path).map_err(|_| invalid())?;
        if !metadata.is_file() {
            return Err(invalid());
        }
        let file = File::open(path).map_err(|_| invalid())?;
        let metadata = file.metadata().map_err(|_| invalid())?;
        if !metadata.is_file() {
            return Err(invalid());
        }
        #[cfg(unix)]
        {
            use std::os::unix::fs::PermissionsExt;
            if metadata.permissions().mode() & 0o137 != 0 {
                return Err(self.error(field, "secret file permissions must restrict access to its owner and optional group read"));
            }
        }
        let mut value = String::new();
        file.take(LIMIT + 1)
            .read_to_string(&mut value)
            .map_err(|_| invalid())?;
        if value.len() as u64 > LIMIT {
            return Err(invalid());
        }
        let value = value.trim_end_matches(['\r', '\n']);
        if value.trim().is_empty() || value.contains('\0') {
            return Err(invalid());
        }
        Ok(value.to_owned())
    }
}
