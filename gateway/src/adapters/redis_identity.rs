//! Redis-backed identity projection compatible with the Go Gateway contract.
//!
//! This adapter deliberately owns only Redis reads. Hydration is an HTTP concern
//! and is left to the store which composes this adapter with the Platform client.

use std::{collections::HashMap, fmt, time::Duration};

use async_trait::async_trait;
use base64::{Engine as _, engine::general_purpose::URL_SAFE_NO_PAD};
use chrono::{DateTime, Days, Utc};
use chrono_tz::Tz;
use redis::{FromRedisValue, IntoConnectionInfo as _};
use thiserror::Error;
use tokio::time::timeout;
use url::Url;

use crate::identity::{
    ApiKeyConfigWire, ApiKeyId, ApiKeySnapshotWire, FallbackChainWire, FallbackMode, IdentityStore,
    IdentityStoreError, SpendWire, WorkspaceRuntimeWire,
};

const BY_HASH_PREFIX: &str = "rl:apikey:by_hash:";
const WEB_SEARCH_RUNTIME_KEY: &str = "rl:gateway:websearch:cfg";
const WEB_SEARCH_PROVIDERS_FIELD: &str = "providers_json";
const SPEND_FIELD: &str = "spent_cents";
const SPEND_PROJECTION_VERSION_FIELD: &str = "spend_projection_version";
const WORKSPACE_SPEND_TIMEZONE_FIELD: &str = "timezone";
const WORKSPACE_QUOTA_PROBE_FIELD: &str = "quota_probe_enabled";
const GENERATION_FIELD: &str = "generation";
const ROLLING_D7_DAYS: usize = 7;
const ROLLING_D30_DAYS: usize = 30;
const SNAPSHOT_READ_ATTEMPTS: usize = 3;
const DEFAULT_CONNECTION_TIMEOUT: Duration = Duration::from_secs(3);
const DEFAULT_COMMAND_TIMEOUT: Duration = Duration::from_millis(500);

/// A clonable Redis reader. Both variants route the same commands through the
/// same parsing and generation-fence code.
#[derive(Clone)]
pub(crate) struct RedisIdentityStore {
    pub(super) backend: Backend,
}

impl fmt::Debug for RedisIdentityStore {
    fn fmt(&self, formatter: &mut fmt::Formatter<'_>) -> fmt::Result {
        formatter
            .debug_struct("RedisIdentityStore")
            .field("mode", &self.backend.mode())
            .finish_non_exhaustive()
    }
}

#[derive(Clone)]
pub(super) enum Backend {
    Standalone(redis::aio::ConnectionManager),
    Cluster(redis::cluster_async::ClusterConnection),
}

impl Backend {
    fn mode(&self) -> &'static str {
        match self {
            Self::Standalone(_) => "standalone",
            Self::Cluster(_) => "cluster",
        }
    }

    pub(super) async fn command<T: FromRedisValue>(
        &self,
        command: &mut redis::Cmd,
    ) -> redis::RedisResult<T> {
        match self {
            Self::Standalone(connection) => {
                let mut connection = connection.clone();
                command.query_async(&mut connection).await
            }
            Self::Cluster(connection) => {
                let mut connection = connection.clone();
                command.query_async(&mut connection).await
            }
        }
    }

    pub(super) async fn atomic_commands<T: FromRedisValue>(
        &self,
        commands: Vec<redis::Cmd>,
    ) -> redis::RedisResult<T> {
        let mut pipeline = redis::pipe();
        pipeline.atomic();
        for command in commands {
            pipeline.add_command(command);
        }
        match self {
            Self::Standalone(connection) => {
                let mut connection = connection.clone();
                pipeline.query_async(&mut connection).await
            }
            Self::Cluster(connection) => {
                let mut connection = connection.clone();
                pipeline.query_async(&mut connection).await
            }
        }
    }

    async fn hget_many(
        &self,
        requests: &[(String, &'static str)],
    ) -> redis::RedisResult<Vec<Option<String>>> {
        match self {
            Self::Standalone(connection) => {
                let mut pipeline = redis::pipe();
                for (key, field) in requests {
                    pipeline.cmd("HGET").arg(key).arg(field);
                }
                let mut connection = connection.clone();
                pipeline.query_async(&mut connection).await
            }
            Self::Cluster(connection) => {
                // redis-rs Cluster pipelines reject commands spanning slots.
                // Concurrent routed commands retain one logical batch while
                // allowing each spend bucket to reach its owning shard.
                futures_util::future::try_join_all(requests.iter().map(|(key, field)| {
                    let mut connection = connection.clone();
                    async move {
                        redis::cmd("HGET")
                            .arg(key)
                            .arg(field)
                            .query_async(&mut connection)
                            .await
                    }
                }))
                .await
            }
        }
    }
}

#[derive(Clone, Copy, Debug, Error, Eq, PartialEq)]
pub(crate) enum RedisIdentityInitError {
    #[error("redis address is empty")]
    EmptyAddress,
    #[error("redis seed is invalid")]
    InvalidSeed,
    #[error("Redis Cluster only supports database 0")]
    ClusterDatabase,
    #[error("redis client setup failed")]
    ClientSetup,
    #[error("redis connection failed")]
    Connect,
    #[error("redis startup PING failed")]
    Ping,
}

impl RedisIdentityStore {
    /// Loads the single Platform-authored global WebSearch registry. Provider
    /// credentials stay inside this adapter and the WebSearch backend; callers
    /// only receive the canonical JSON long enough to validate it.
    pub(crate) async fn load_web_search_registry(
        &self,
    ) -> Result<Option<(i64, String)>, IdentityStoreError> {
        let raw: HashMap<String, String> = self
            .backend
            .command(redis::cmd("HGETALL").arg(WEB_SEARCH_RUNTIME_KEY))
            .await
            .map_err(store_error)?;
        if raw.is_empty() {
            return Ok(None);
        }
        let generation =
            required_positive_i64(&raw, GENERATION_FIELD).map_err(|_| IdentityStoreError)?;
        let providers =
            required_text(&raw, WEB_SEARCH_PROVIDERS_FIELD).map_err(|_| IdentityStoreError)?;
        Ok(Some((generation, providers)))
    }

    pub(crate) async fn connect(
        address: &str,
        password: &str,
        database: i64,
        tls: bool,
    ) -> Result<Self, RedisIdentityInitError> {
        Self::connect_with_timeouts(
            address,
            password,
            database,
            tls,
            DEFAULT_CONNECTION_TIMEOUT,
            DEFAULT_COMMAND_TIMEOUT,
        )
        .await
    }

    pub(crate) async fn connect_with_timeouts(
        address: &str,
        password: &str,
        database: i64,
        tls: bool,
        connection_timeout: Duration,
        command_timeout: Duration,
    ) -> Result<Self, RedisIdentityInitError> {
        let raw_seeds: Vec<_> = address
            .split(',')
            .map(str::trim)
            .filter(|seed| !seed.is_empty())
            .collect();
        if raw_seeds.is_empty() {
            return Err(RedisIdentityInitError::EmptyAddress);
        }
        if raw_seeds.len() > 1 && database != 0 {
            return Err(RedisIdentityInitError::ClusterDatabase);
        }

        let mut connection_infos = Vec::with_capacity(raw_seeds.len());
        for seed in raw_seeds {
            let normalized = normalize_seed(seed, tls)?;
            let mut info = normalized
                .as_str()
                .into_connection_info()
                .map_err(|_| RedisIdentityInitError::InvalidSeed)?;
            let mut settings = info.redis_settings().clone().set_db(database);
            if !password.is_empty() {
                settings = settings.set_password(password);
            }
            info = info.set_redis_settings(settings);
            connection_infos.push(info);
        }

        let connect_deadline = connection_timeout.saturating_add(command_timeout);
        let backend = if connection_infos.len() == 1 {
            let client = redis::Client::open(
                connection_infos
                    .pop()
                    .expect("one Redis seed was checked above"),
            )
            .map_err(|_| RedisIdentityInitError::ClientSetup)?;
            let manager_config = redis::aio::ConnectionManagerConfig::new()
                .set_connection_timeout(Some(connection_timeout))
                .set_response_timeout(Some(command_timeout));
            let manager = timeout(
                connect_deadline,
                redis::aio::ConnectionManager::new_with_config(client, manager_config),
            )
            .await
            .map_err(|_| RedisIdentityInitError::Connect)?
            .map_err(|_| RedisIdentityInitError::Connect)?;
            Backend::Standalone(manager)
        } else {
            let client = redis::cluster::ClusterClient::builder(connection_infos)
                .connection_timeout(connection_timeout)
                .response_timeout(command_timeout)
                .overall_response_timeout(Some(command_timeout))
                .build()
                .map_err(|_| RedisIdentityInitError::ClientSetup)?;
            let connection = timeout(connect_deadline, client.get_async_connection())
                .await
                .map_err(|_| RedisIdentityInitError::Connect)?
                .map_err(|_| RedisIdentityInitError::Connect)?;
            Backend::Cluster(connection)
        };

        let store = Self { backend };
        let pong: String = timeout(connect_deadline, async {
            store.backend.command(&mut redis::cmd("PING")).await
        })
        .await
        .map_err(|_| RedisIdentityInitError::Ping)?
        .map_err(|_| RedisIdentityInitError::Ping)?;
        if pong != "PONG" {
            return Err(RedisIdentityInitError::Ping);
        }
        Ok(store)
    }

    async fn lookup(&self, key_hash: [u8; 32]) -> Result<Option<ApiKeyId>, IdentityStoreError> {
        let key = format!("{BY_HASH_PREFIX}{}", hex_digest(key_hash));
        let value: Option<String> = self
            .backend
            .command(redis::cmd("GET").arg(key))
            .await
            .map_err(store_error)?;
        value
            .map(|value| parse_number(value.trim()).map_err(|_| IdentityStoreError))
            .transpose()
    }

    async fn snapshot(
        &self,
        apikey_id: ApiKeyId,
    ) -> Result<Option<ApiKeySnapshotWire>, IdentityStoreError> {
        let cfg_key = cfg_key(apikey_id);
        let now = Utc::now();
        for _ in 0..SNAPSHOT_READ_ATTEMPTS {
            let raw_cfg: HashMap<String, String> = self
                .backend
                .command(redis::cmd("HGETALL").arg(&cfg_key))
                .await
                .map_err(store_error)?;
            if raw_cfg.is_empty() {
                return Ok(None);
            }
            let mut config = parse_config(&raw_cfg).map_err(|_| IdentityStoreError)?;

            let projection_key = workspace_spend_projection_key(&config.workspace_id);
            let projection: HashMap<String, String> = self
                .backend
                .command(redis::cmd("HGETALL").arg(&projection_key))
                .await
                .map_err(store_error)?;
            let active_projection = if projection.is_empty() {
                false
            } else {
                let version = required_positive_i64(&projection, SPEND_PROJECTION_VERSION_FIELD)
                    .map_err(|_| IdentityStoreError)?;
                // Go treats an absent/empty projection timezone as legacy UTC
                // during the rolling upgrade, even when the version is active.
                let timezone = optional_text(&projection, WORKSPACE_SPEND_TIMEZONE_FIELD);
                validate_timezone(&timezone).map_err(|_| IdentityStoreError)?;
                config.spend_projection_version = version;
                config.spend_timezone = timezone;
                true
            };

            let spend_keys = spend_window_keys(apikey_id, now, &config.spend_timezone)
                .map_err(|_| IdentityStoreError)?;
            let spend_requests = spend_keys
                .into_iter()
                .map(|key| (key, SPEND_FIELD))
                .collect::<Vec<_>>();
            let raw_spend: Vec<Option<String>> = self
                .backend
                .hget_many(&spend_requests)
                .await
                .map_err(store_error)?;

            // This is intentionally a second round trip. In Cluster mode the
            // spend pipeline is split by slot; verifying afterwards fences all
            // bucket reads rather than merely one shard's reads.
            let mut verify_requests = vec![(cfg_key.clone(), GENERATION_FIELD)];
            if active_projection {
                verify_requests.push((projection_key.clone(), SPEND_PROJECTION_VERSION_FIELD));
            }
            let verification: Vec<Option<String>> = self
                .backend
                .hget_many(&verify_requests)
                .await
                .map_err(store_error)?;
            let generation =
                parse_required_pipeline_number(&verification, 0).map_err(|_| IdentityStoreError)?;
            if generation != config.generation {
                continue;
            }
            if active_projection {
                let projection_version = parse_required_pipeline_number(&verification, 1)
                    .map_err(|_| IdentityStoreError)?;
                if projection_version != config.spend_projection_version {
                    continue;
                }
            }

            return Ok(Some(ApiKeySnapshotWire {
                apikey_id,
                config,
                spend: aggregate_spend(&raw_spend),
            }));
        }
        Err(IdentityStoreError)
    }

    pub(crate) async fn workspace_runtime(
        &self,
        workspace_id: &str,
    ) -> Result<Option<WorkspaceRuntimeWire>, IdentityStoreError> {
        let raw: HashMap<String, String> = self
            .backend
            .command(redis::cmd("HGETALL").arg(workspace_runtime_key(workspace_id)))
            .await
            .map_err(store_error)?;
        if raw.is_empty() {
            return Ok(None);
        }
        let generation =
            required_positive_i64(&raw, GENERATION_FIELD).map_err(|_| IdentityStoreError)?;
        let quota_probe_enabled =
            required_bool(&raw, WORKSPACE_QUOTA_PROBE_FIELD).map_err(|_| IdentityStoreError)?;
        Ok(Some(WorkspaceRuntimeWire {
            quota_probe_enabled,
            generation,
        }))
    }
}

#[async_trait]
impl IdentityStore for RedisIdentityStore {
    async fn lookup_apikey_id(
        &self,
        key_hash: [u8; 32],
    ) -> Result<Option<ApiKeyId>, IdentityStoreError> {
        self.lookup(key_hash).await
    }

    async fn load_snapshot(
        &self,
        apikey_id: ApiKeyId,
    ) -> Result<Option<ApiKeySnapshotWire>, IdentityStoreError> {
        self.snapshot(apikey_id).await
    }

    async fn hydrate_apikey_id(
        &self,
        _key_hash: [u8; 32],
    ) -> Result<Option<ApiKeyId>, IdentityStoreError> {
        // Platform hydration belongs to the future composite store. Redis reads
        // must never silently acquire an outbound HTTP side effect.
        Ok(None)
    }

    async fn load_workspace_runtime(
        &self,
        workspace_id: &str,
    ) -> Result<Option<WorkspaceRuntimeWire>, IdentityStoreError> {
        self.workspace_runtime(workspace_id).await
    }
}

#[derive(Clone, Copy, Debug, Eq, Error, PartialEq)]
enum DecodeError {
    #[error("required Redis field is missing")]
    Missing,
    #[error("Redis field is invalid")]
    Invalid,
}

fn parse_config(raw: &HashMap<String, String>) -> Result<ApiKeyConfigWire, DecodeError> {
    let supply = if raw.contains_key("workspace_supply_enabled") {
        required_bool(raw, "workspace_supply_enabled")?
    } else {
        false
    };
    Ok(ApiKeyConfigWire {
        workspace_supply_enabled: supply,
        status: required_text(raw, "status")?,
        workspace_id: required_text(raw, "workspace_id")?,
        member_id: optional_text(raw, "member_id"),
        balance_positive: required_bool(raw, "balance_positive")?,
        user_id: optional_text(raw, "user_id"),
        api_key_id: optional_text(raw, "api_key_id"),
        upstream_base_url: if supply {
            optional_text(raw, "upstream_base_url")
        } else {
            required_text(raw, "upstream_base_url")?
        },
        upstream_api_key: if supply {
            optional_text(raw, "upstream_api_key")
        } else {
            required_text(raw, "upstream_api_key")?
        },
        authorized_models: split_csv(raw.get("authorized_models").map(String::as_str)),
        authorized_models_present: raw.contains_key("authorized_models"),
        allowed_models: split_csv(raw.get("allowed_models").map(String::as_str)),
        fallback_mode: parse_fallback_mode(raw.get("fallback_mode").map(String::as_str))?,
        fallback_chains: parse_fallback_chains(raw.get("fallback_chains").map(String::as_str)),
        fallback_models: split_csv(raw.get("fallback_models").map(String::as_str)),
        routing_policy_id: optional_text(raw, "routing_policy_id"),
        routing_policy_name: optional_text(raw, "routing_policy_name"),
        routing_policy_version: optional_i64(raw, "routing_policy_version")?,
        model_protocols: optional_json(raw, "model_protocols")?,
        model_web_search_adapters: optional_json(raw, "model_web_search_adapters")?,
        max_output_tokens: optional_i64(raw, "max_output_tokens")?,
        rate_limit_contract_version: required_number(raw, "rate_limit_contract_version")?,
        rate_limit_version: required_i64(raw, "rate_limit_version")?,
        apikey_rpm_limit: required_i64(raw, "apikey_rpm_limit")?,
        apikey_tpm_limit: required_i64(raw, "apikey_tpm_limit")?,
        apikey_concurrency_limit: required_i64(raw, "apikey_concurrency_limit")?,
        workspace_rpm_limit: required_i64(raw, "workspace_rpm_limit")?,
        workspace_tpm_limit: required_i64(raw, "workspace_tpm_limit")?,
        workspace_concurrency_limit: required_i64(raw, "workspace_concurrency_limit")?,
        day_limit_cents: optional_i64(raw, "day_limit_cents")?,
        d7_limit_cents: optional_i64(raw, "d7_limit_cents")?,
        d30_limit_cents: optional_i64(raw, "d30_limit_cents")?,
        spend_timezone: optional_text(raw, "spend_timezone"),
        spend_projection_version: optional_i64(raw, SPEND_PROJECTION_VERSION_FIELD)?,
        generation: required_i64(raw, GENERATION_FIELD)?,
    })
}

fn required_text(
    raw: &HashMap<String, String>,
    field: &'static str,
) -> Result<String, DecodeError> {
    raw.get(field)
        .ok_or(DecodeError::Missing)
        .map(|value| value.trim().to_owned())
        .and_then(|value| {
            (!value.is_empty())
                .then_some(value)
                .ok_or(DecodeError::Invalid)
        })
}

fn optional_text(raw: &HashMap<String, String>, field: &'static str) -> String {
    raw.get(field)
        .map(|value| value.trim().to_owned())
        .unwrap_or_default()
}

fn required_bool(raw: &HashMap<String, String>, field: &'static str) -> Result<bool, DecodeError> {
    let value = raw.get(field).ok_or(DecodeError::Missing)?;
    value.trim().parse().map_err(|_| DecodeError::Invalid)
}

fn required_i64(raw: &HashMap<String, String>, field: &'static str) -> Result<i64, DecodeError> {
    let value = raw.get(field).ok_or(DecodeError::Missing)?;
    parse_number(value.trim())
}

fn required_positive_i64(
    raw: &HashMap<String, String>,
    field: &'static str,
) -> Result<i64, DecodeError> {
    let value = required_i64(raw, field)?;
    (value > 0).then_some(value).ok_or(DecodeError::Invalid)
}

fn required_number<T: std::str::FromStr>(
    raw: &HashMap<String, String>,
    field: &'static str,
) -> Result<T, DecodeError> {
    let value = raw.get(field).ok_or(DecodeError::Missing)?;
    parse_number(value.trim())
}

fn parse_number<T: std::str::FromStr>(value: &str) -> Result<T, DecodeError> {
    if value.is_empty() {
        return Err(DecodeError::Invalid);
    }
    value.parse().map_err(|_| DecodeError::Invalid)
}

fn optional_i64(raw: &HashMap<String, String>, field: &'static str) -> Result<i64, DecodeError> {
    raw.get(field)
        .map(|value| parse_number(value.trim()))
        .transpose()
        .map(Option::unwrap_or_default)
}

fn optional_json<T: serde::de::DeserializeOwned + Default>(
    raw: &HashMap<String, String>,
    field: &'static str,
) -> Result<T, DecodeError> {
    raw.get(field)
        .map(|value| serde_json::from_str(value).map_err(|_| DecodeError::Invalid))
        .transpose()
        .map(Option::unwrap_or_default)
}

fn parse_fallback_mode(value: Option<&str>) -> Result<Option<FallbackMode>, DecodeError> {
    match value.map(str::trim).filter(|value| !value.is_empty()) {
        None => Ok(None),
        Some("auto") => Ok(Some(FallbackMode::Auto)),
        Some("explicit") => Ok(Some(FallbackMode::Explicit)),
        Some(_) => Err(DecodeError::Invalid),
    }
}

fn parse_fallback_chains(value: Option<&str>) -> Option<Vec<FallbackChainWire>> {
    value.map(|value| {
        serde_json::from_str::<Option<Vec<FallbackChainWire>>>(value)
            .ok()
            .flatten()
            .unwrap_or_default()
    })
}

fn split_csv(value: Option<&str>) -> Vec<String> {
    value
        .unwrap_or_default()
        .split(',')
        .map(str::trim)
        .filter(|value| !value.is_empty())
        .map(str::to_owned)
        .collect()
}

fn aggregate_spend(values: &[Option<String>]) -> SpendWire {
    let parsed: Vec<i64> = values
        .iter()
        .map(|value| {
            value
                .as_deref()
                .and_then(|value| value.trim().parse().ok())
                .unwrap_or_default()
        })
        .collect();
    SpendWire {
        day_cents: parsed.first().copied().unwrap_or_default(),
        d7_cents: parsed.iter().take(ROLLING_D7_DAYS).sum(),
        d30_cents: parsed.iter().take(ROLLING_D30_DAYS).sum(),
    }
}

fn parse_required_pipeline_number(
    values: &[Option<String>],
    index: usize,
) -> Result<i64, DecodeError> {
    values
        .get(index)
        .and_then(Option::as_deref)
        .ok_or(DecodeError::Missing)
        .and_then(|value| parse_number(value.trim()))
}

fn spend_window_keys(
    apikey_id: ApiKeyId,
    now: DateTime<Utc>,
    timezone: &str,
) -> Result<Vec<String>, DecodeError> {
    let timezone = timezone.trim();
    let (date, encoded_timezone) = if timezone.is_empty() {
        (now.date_naive(), None)
    } else {
        let parsed_timezone: Tz = timezone.parse().map_err(|_| DecodeError::Invalid)?;
        (
            now.with_timezone(&parsed_timezone).date_naive(),
            Some(URL_SAFE_NO_PAD.encode(timezone.as_bytes())),
        )
    };
    let mut keys = Vec::with_capacity(ROLLING_D30_DAYS);
    for offset in 0..ROLLING_D30_DAYS {
        let local_date = date
            .checked_sub_days(Days::new(offset as u64))
            .ok_or(DecodeError::Invalid)?;
        let key = match &encoded_timezone {
            Some(encoded) => format!(
                "rl:apikey:{apikey_id}:spend_tz:{encoded}:{}",
                local_date.format("%Y-%m-%d")
            ),
            None => format!(
                "rl:apikey:{apikey_id}:spend:{}",
                local_date.format("%Y-%m-%d")
            ),
        };
        keys.push(key);
    }
    Ok(keys)
}

fn validate_timezone(timezone: &str) -> Result<(), DecodeError> {
    let timezone = timezone.trim();
    if timezone.is_empty() {
        return Ok(());
    }
    timezone
        .parse::<Tz>()
        .map(|_| ())
        .map_err(|_| DecodeError::Invalid)
}

fn normalize_seed(seed: &str, tls: bool) -> Result<String, RedisIdentityInitError> {
    let seed = seed.trim();
    let candidate = if seed.contains("://") {
        seed.to_owned()
    } else {
        format!("redis://{seed}")
    };
    let url = Url::parse(&candidate).map_err(|_| RedisIdentityInitError::InvalidSeed)?;
    if !matches!(url.scheme(), "redis" | "rediss")
        || url.host_str().is_none()
        || !url.username().is_empty()
        || url.password().is_some()
    {
        return Err(RedisIdentityInitError::InvalidSeed);
    }
    let host = match url.host().ok_or(RedisIdentityInitError::InvalidSeed)? {
        url::Host::Domain(host) => host.to_owned(),
        url::Host::Ipv4(host) => host.to_string(),
        url::Host::Ipv6(host) => format!("[{host}]"),
    };
    let scheme = if tls { "rediss" } else { "redis" };
    Ok(format!("{scheme}://{host}:{}/", url.port().unwrap_or(6379)))
}

fn hex_digest(digest: [u8; 32]) -> String {
    use fmt::Write as _;
    digest
        .iter()
        .fold(String::with_capacity(64), |mut out, byte| {
            write!(&mut out, "{byte:02x}").expect("write to String cannot fail");
            out
        })
}

fn cfg_key(apikey_id: ApiKeyId) -> String {
    format!("rl:apikey:{apikey_id}:cfg")
}

fn workspace_runtime_key(workspace_id: &str) -> String {
    format!("rl:workspace:{{{workspace_id}}}:cfg")
}

fn workspace_spend_projection_key(workspace_id: &str) -> String {
    format!("rl:workspace:{{{workspace_id}}}:spend_projection")
}

fn store_error(_: redis::RedisError) -> IdentityStoreError {
    IdentityStoreError
}

#[cfg(test)]
mod tests {
    use std::collections::BTreeMap;

    use chrono::TimeZone as _;

    use super::*;

    #[test]
    fn parses_complete_cfg_and_preserves_canonical_fallback_presence() {
        let mut raw = valid_config();
        raw.insert(
            "fallback_chains".into(),
            r#"[{"primary_model":"primary","fallback_models":["one","two"]}]"#.into(),
        );
        raw.insert("model_protocols".into(), r#"{"primary":["openai"]}"#.into());
        raw.insert("authorized_models".into(), "alpha,beta".into());
        raw.insert(
            "model_web_search_adapters".into(),
            r#"{"alpha":"openai_chat"}"#.into(),
        );
        let config = parse_config(&raw).expect("valid cfg");
        assert_eq!(config.rate_limit_contract_version, 2);
        assert_eq!(config.allowed_models, ["alpha", "beta"]);
        assert_eq!(config.authorized_models, ["alpha", "beta"]);
        assert!(config.authorized_models_present);
        assert_eq!(config.model_web_search_adapters["alpha"], "openai_chat");
        assert_eq!(
            config.fallback_chains.expect("canonical field")[0].primary_model,
            "primary"
        );
        assert_eq!(
            config.model_protocols,
            BTreeMap::from([("primary".into(), vec!["openai".into()])])
        );

        raw.insert("fallback_chains".into(), "not-json".into());
        assert_eq!(
            parse_config(&raw)
                .expect("malformed canonical chain fails closed")
                .fallback_chains,
            Some(vec![])
        );
    }

    #[test]
    fn rejects_partial_or_malformed_cfg_without_echoing_secrets() {
        let mut raw = valid_config();
        raw.remove("workspace_tpm_limit");
        assert!(matches!(parse_config(&raw), Err(DecodeError::Missing)));

        let mut raw = valid_config();
        raw.insert("balance_positive".into(), "1".into());
        assert!(matches!(parse_config(&raw), Err(DecodeError::Invalid)));

        let mut raw = valid_config();
        raw.insert("upstream_api_key".into(), "provider-super-secret".into());
        raw.insert("generation".into(), "bad".into());
        let error = match parse_config(&raw) {
            Err(error) => error,
            Ok(_) => panic!("malformed generation must fail"),
        };
        assert!(!error.to_string().contains("provider-super-secret"));
    }

    #[test]
    fn computes_local_rolling_windows_and_go_compatible_keys() {
        let now = Utc
            .with_ymd_and_hms(2026, 1, 1, 0, 30, 0)
            .single()
            .expect("date");
        let keys = spend_window_keys(7, now, "America/Los_Angeles").expect("timezone");
        let encoded = URL_SAFE_NO_PAD.encode(b"America/Los_Angeles");
        assert_eq!(
            keys[0],
            format!("rl:apikey:7:spend_tz:{encoded}:2025-12-31")
        );
        assert_eq!(
            keys[29],
            format!("rl:apikey:7:spend_tz:{encoded}:2025-12-02")
        );
        assert_eq!(
            spend_window_keys(7, now, "").expect("legacy UTC")[0],
            "rl:apikey:7:spend:2026-01-01"
        );
        assert_eq!(
            spend_window_keys(7, now, "Local"),
            Err(DecodeError::Invalid)
        );
    }

    #[test]
    fn aggregates_missing_and_malformed_spend_as_zero_like_go() {
        let values = (0..ROLLING_D30_DAYS)
            .map(|index| match index {
                0 => Some("10".into()),
                1 => Some("bad".into()),
                7 => Some("30".into()),
                _ => None,
            })
            .collect::<Vec<_>>();
        assert_eq!(
            aggregate_spend(&values),
            SpendWire {
                day_cents: 10,
                d7_cents: 10,
                d30_cents: 40,
            }
        );
    }

    #[test]
    fn normalizes_standalone_and_cluster_seeds_without_credentials() {
        assert_eq!(
            normalize_seed(" redis.internal:6380 ", true).expect("TLS seed"),
            "rediss://redis.internal:6380/"
        );
        assert_eq!(
            normalize_seed("rediss://redis.internal", false).expect("plain seed"),
            "redis://redis.internal:6379/"
        );
        assert_eq!(
            normalize_seed("redis://user:secret@redis.internal", true),
            Err(RedisIdentityInitError::InvalidSeed)
        );
    }

    fn valid_config() -> HashMap<String, String> {
        [
            ("status", "active"),
            ("workspace_id", "workspace"),
            ("balance_positive", "true"),
            ("upstream_base_url", "https://provider.example"),
            ("upstream_api_key", "provider-key"),
            ("allowed_models", "alpha, beta"),
            ("fallback_mode", "explicit"),
            ("rate_limit_contract_version", "2"),
            ("rate_limit_version", "3"),
            ("apikey_rpm_limit", "1"),
            ("apikey_tpm_limit", "2"),
            ("apikey_concurrency_limit", "3"),
            ("workspace_rpm_limit", "4"),
            ("workspace_tpm_limit", "5"),
            ("workspace_concurrency_limit", "6"),
            ("generation", "9"),
        ]
        .into_iter()
        .map(|(key, value)| (key.into(), value.into()))
        .collect()
    }
}
