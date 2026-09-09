//! Redis Pub/Sub invalidation runtime.
//!
//! Redis Cluster's regular `PUBLISH` is cluster-wide, so this subscriber keeps
//! one dedicated RESP2 Pub/Sub connection to one configured seed.  On failure
//! it rotates through every seed.  This intentionally does not use sharded
//! Pub/Sub (`SSUBSCRIBE`), which would be incompatible with Platform's existing
//! three regular channels.

use std::{sync::Arc, time::Duration};

use futures_util::StreamExt as _;
use redis::{ConnectionAddr, ConnectionInfo, IntoConnectionInfo as _};
use serde::Deserialize;
use serde_json::Value;
use thiserror::Error;
use tokio_util::sync::CancellationToken;

use crate::identity::ShardedL1;

const APIKEY_INVALIDATE_CHANNEL: &str = "apikey:invalidate";
const WORKSPACE_PROJECTION_INVALIDATE_CHANNEL: &str = "workspace:spend_projection:invalidate";
const WORKSPACE_RUNTIME_INVALIDATE_CHANNEL: &str = "workspace:runtime:invalidate";
const CHANNELS: [&str; 3] = [
    APIKEY_INVALIDATE_CHANNEL,
    WORKSPACE_PROJECTION_INVALIDATE_CHANNEL,
    WORKSPACE_RUNTIME_INVALIDATE_CHANNEL,
];

const INITIAL_BACKOFF: Duration = Duration::from_millis(200);
const MAX_BACKOFF: Duration = Duration::from_secs(30);

/// Safe startup errors: variants deliberately exclude Redis addresses,
/// credentials, and parser details.
#[derive(Clone, Copy, Debug, Error, Eq, PartialEq)]
pub(crate) enum InvalidationInitError {
    #[error("redis invalidation address is empty")]
    EmptyAddress,
    #[error("redis invalidation seed is invalid")]
    InvalidSeed,
    #[error("Redis Cluster invalidation only supports database 0")]
    ClusterDatabase,
}

/// Configuration for a long-lived invalidation subscriber.  No `Debug`
/// implementation is provided because `ConnectionInfo` owns the password.
#[derive(Clone)]
pub(crate) struct InvalidationSubscriber {
    seeds: Box<[ConnectionInfo]>,
    cache: Arc<ShardedL1>,
}

impl InvalidationSubscriber {
    pub(crate) fn new(
        address: &str,
        password: &str,
        database: i64,
        tls: bool,
        cache: Arc<ShardedL1>,
    ) -> Result<Self, InvalidationInitError> {
        let raw_seeds = address
            .split(',')
            .map(str::trim)
            .filter(|seed| !seed.is_empty())
            .collect::<Vec<_>>();
        if raw_seeds.is_empty() {
            return Err(InvalidationInitError::EmptyAddress);
        }
        if raw_seeds.len() > 1 && database != 0 {
            return Err(InvalidationInitError::ClusterDatabase);
        }

        let seeds = raw_seeds
            .into_iter()
            .map(|seed| connection_info(seed, password, database, tls))
            .collect::<Result<Vec<_>, _>>()?;
        Ok(Self {
            seeds: seeds.into_boxed_slice(),
            cache,
        })
    }

    /// Runs until cancellation. Connect, authentication, subscription, and
    /// backoff waits are all cancellation-aware, so shutdown never waits for a
    /// Redis deadline or the current retry delay.
    pub(crate) async fn run(self, cancel: CancellationToken) {
        let mut next_seed = 0usize;
        let mut backoff = INITIAL_BACKOFF;
        loop {
            if cancel.is_cancelled() {
                return;
            }

            let seed = self.seeds[next_seed].clone();
            next_seed = (next_seed + 1) % self.seeds.len();
            match consume_seed(seed, &self.cache, &cancel).await {
                SessionEnd::Cancelled => return,
                SessionEnd::Disconnected { subscribed } => {
                    if subscribed {
                        backoff = INITIAL_BACKOFF;
                    }
                    tracing::warn!(
                        retry_in_ms = backoff.as_millis() as u64,
                        "redis invalidation subscription disconnected"
                    );
                    if wait_for_retry(&cancel, backoff).await == WaitEnd::Cancelled {
                        return;
                    }
                    backoff = next_backoff(backoff);
                }
            }
        }
    }
}

#[derive(Clone, Copy, Debug, Eq, PartialEq)]
enum SessionEnd {
    Cancelled,
    Disconnected { subscribed: bool },
}

async fn consume_seed(
    seed: ConnectionInfo,
    cache: &ShardedL1,
    cancel: &CancellationToken,
) -> SessionEnd {
    let client = match redis::Client::open(seed) {
        Ok(client) => client,
        Err(_) => return SessionEnd::Disconnected { subscribed: false },
    };
    let mut pubsub = tokio::select! {
        biased;
        _ = cancel.cancelled() => return SessionEnd::Cancelled,
        result = client.get_async_pubsub() => match result {
            Ok(pubsub) => pubsub,
            Err(_) => return SessionEnd::Disconnected { subscribed: false },
        },
    };
    let subscribed = tokio::select! {
        biased;
        _ = cancel.cancelled() => return SessionEnd::Cancelled,
        result = pubsub.subscribe(&CHANNELS) => result.is_ok(),
    };
    if !subscribed {
        return SessionEnd::Disconnected { subscribed: false };
    }

    let mut messages = pubsub.into_on_message();
    loop {
        let message = tokio::select! {
            biased;
            _ = cancel.cancelled() => return SessionEnd::Cancelled,
            message = messages.next() => match message {
                Some(message) => message,
                None => return SessionEnd::Disconnected { subscribed: true },
            },
        };
        let channel = message.get_channel_name();
        let payload = match message.get_payload::<String>() {
            Ok(payload) => payload,
            Err(_) => {
                tracing::warn!(channel, "redis invalidation payload is not text");
                continue;
            }
        };
        if let Err(error) = dispatch(cache, channel, &payload) {
            tracing::warn!(
                channel,
                payload_bytes = payload.len(),
                error = %error,
                "redis invalidation payload rejected"
            );
        }
    }
}

#[derive(Clone, Copy, Debug, Error, Eq, PartialEq)]
enum PayloadError {
    #[error("invalid JSON")]
    Json,
    #[error("required positive integer field is missing or invalid")]
    InvalidField,
    #[error("unknown invalidation channel")]
    UnknownChannel,
}

#[derive(Deserialize)]
struct ApiKeyMessage {
    #[serde(alias = "ApikeyID", alias = "APIKeyID")]
    apikey_id: Value,
    #[serde(alias = "Generation")]
    generation: Value,
}

#[derive(Deserialize)]
struct WorkspaceProjectionMessage {
    #[serde(alias = "WorkspaceID")]
    workspace_id: Value,
    #[serde(alias = "SpendProjectionVersion")]
    spend_projection_version: Value,
}

#[derive(Deserialize)]
struct WorkspaceRuntimeMessage {
    #[serde(alias = "WorkspaceID")]
    workspace_id: Value,
    #[serde(alias = "Generation")]
    generation: Value,
}

fn dispatch(cache: &ShardedL1, channel: &str, payload: &str) -> Result<(), PayloadError> {
    match channel {
        APIKEY_INVALIDATE_CHANNEL => {
            let message: ApiKeyMessage =
                serde_json::from_str(payload).map_err(|_| PayloadError::Json)?;
            let apikey_id = positive_i64(&message.apikey_id)?;
            let generation = positive_i64(&message.generation)?;
            cache.invalidate_apikey(apikey_id, generation);
        }
        WORKSPACE_PROJECTION_INVALIDATE_CHANNEL => {
            let message: WorkspaceProjectionMessage =
                serde_json::from_str(payload).map_err(|_| PayloadError::Json)?;
            let workspace_id = positive_i64(&message.workspace_id)?.to_string();
            let version = positive_i64(&message.spend_projection_version)?;
            cache.invalidate_workspace_projection(&workspace_id, version);
        }
        WORKSPACE_RUNTIME_INVALIDATE_CHANNEL => {
            let message: WorkspaceRuntimeMessage =
                serde_json::from_str(payload).map_err(|_| PayloadError::Json)?;
            let workspace_id = positive_i64(&message.workspace_id)?.to_string();
            let generation = positive_i64(&message.generation)?;
            cache.invalidate_workspace_runtime(&workspace_id, generation);
        }
        _ => return Err(PayloadError::UnknownChannel),
    }
    Ok(())
}

/// Platform historically emitted IDs and generations as either JSON integers
/// or decimal strings. Fractions, exponent notation, booleans, signs without a
/// value, overflow, zero, and negative values are rejected rather than rounded.
fn positive_i64(value: &Value) -> Result<i64, PayloadError> {
    let parsed = match value {
        Value::Number(number) => number.as_i64(),
        Value::String(raw) => raw.trim().parse::<i64>().ok(),
        _ => None,
    };
    parsed
        .filter(|value| *value > 0)
        .ok_or(PayloadError::InvalidField)
}

fn connection_info(
    seed: &str,
    password: &str,
    database: i64,
    tls: bool,
) -> Result<ConnectionInfo, InvalidationInitError> {
    let normalized = if seed.contains("://") {
        seed.to_owned()
    } else if tls {
        format!("rediss://{seed}")
    } else {
        format!("redis://{seed}")
    };
    let mut info = normalized
        .as_str()
        .into_connection_info()
        .map_err(|_| InvalidationInitError::InvalidSeed)?;

    // `REDIS_TLS=true` wins over a plain redis:// seed, matching the Go
    // UniversalClient configuration where TLS is an independent option.
    if tls && let ConnectionAddr::Tcp(host, port) = info.addr().clone() {
        info = info.set_addr(ConnectionAddr::TcpTls {
            host,
            port,
            insecure: false,
            tls_params: None,
        });
    }
    let mut settings = info.redis_settings().clone().set_db(database);
    if !password.is_empty() {
        settings = settings.set_password(password);
    }
    Ok(info.set_redis_settings(settings))
}

#[derive(Clone, Copy, Debug, Eq, PartialEq)]
enum WaitEnd {
    Elapsed,
    Cancelled,
}

async fn wait_for_retry(cancel: &CancellationToken, delay: Duration) -> WaitEnd {
    tokio::select! {
        biased;
        _ = cancel.cancelled() => WaitEnd::Cancelled,
        _ = tokio::time::sleep(delay) => WaitEnd::Elapsed,
    }
}

fn next_backoff(current: Duration) -> Duration {
    current.saturating_mul(2).min(MAX_BACKOFF)
}

#[cfg(test)]
mod tests {
    use std::collections::BTreeMap;

    use super::*;
    use crate::identity::{
        ApiKeyConfigWire, ApiKeySnapshot, ApiKeySnapshotWire, L1Ttls,
        REDIS_RATE_LIMIT_CONTRACT_VERSION, SpendWire, WorkspaceRuntime,
    };

    fn cache() -> ShardedL1 {
        ShardedL1::new(L1Ttls::uniform(Duration::from_secs(60)))
    }

    fn valid_snapshot(
        apikey_id: i64,
        workspace_id: &str,
        generation: i64,
        projection: i64,
    ) -> ApiKeySnapshot {
        ApiKeySnapshot::try_from(ApiKeySnapshotWire {
            apikey_id,
            config: ApiKeyConfigWire {
                workspace_supply_enabled: false,
                status: "active".into(),
                workspace_id: workspace_id.into(),
                member_id: String::new(),
                balance_positive: true,
                user_id: String::new(),
                api_key_id: String::new(),
                upstream_base_url: "https://provider.example".into(),
                upstream_api_key: "provider-secret".into(),
                authorized_models: vec![],
                authorized_models_present: false,
                allowed_models: vec![],
                fallback_mode: None,
                fallback_chains: None,
                fallback_models: vec![],
                routing_policy_id: String::new(),
                routing_policy_name: String::new(),
                routing_policy_version: 0,
                model_protocols: BTreeMap::new(),
                model_web_search_adapters: BTreeMap::new(),
                max_output_tokens: 0,
                rate_limit_contract_version: REDIS_RATE_LIMIT_CONTRACT_VERSION,
                rate_limit_version: 1,
                apikey_rpm_limit: 0,
                apikey_tpm_limit: 0,
                apikey_concurrency_limit: 0,
                workspace_rpm_limit: 0,
                workspace_tpm_limit: 0,
                workspace_concurrency_limit: 0,
                day_limit_cents: 0,
                d7_limit_cents: 0,
                d30_limit_cents: 0,
                spend_timezone: String::new(),
                spend_projection_version: projection,
                generation,
            },
            spend: SpendWire::default(),
        })
        .expect("valid test snapshot")
    }

    #[test]
    fn dispatches_all_three_generation_fenced_channels() {
        let cache = cache();
        assert!(cache.set_snapshot(valid_snapshot(42, "7", 1, 1)));
        assert!(cache.set_snapshot(valid_snapshot(43, "8", 1, 1)));
        assert!(cache.set_workspace_runtime(
            "7",
            WorkspaceRuntime {
                quota_probe_enabled: true,
                generation: 1,
            },
        ));

        dispatch(
            &cache,
            APIKEY_INVALIDATE_CHANNEL,
            r#"{"apikey_id":"42","generation":2}"#,
        )
        .expect("API key dispatch");
        assert!(cache.get_snapshot(42).is_none());
        assert!(cache.get_snapshot(43).is_some());

        dispatch(
            &cache,
            WORKSPACE_PROJECTION_INVALIDATE_CHANNEL,
            r#"{"workspace_id":8,"spend_projection_version":"2"}"#,
        )
        .expect("Workspace projection dispatch");
        assert!(cache.get_snapshot(43).is_none());

        dispatch(
            &cache,
            WORKSPACE_RUNTIME_INVALIDATE_CHANNEL,
            r#"{"workspace_id":"7","generation":2}"#,
        )
        .expect("Workspace runtime dispatch");
        assert!(cache.get_workspace_runtime("7").is_none());
    }

    #[test]
    fn strict_fences_reject_fraction_missing_zero_and_overflow() {
        let cache = cache();
        assert!(cache.set_snapshot(valid_snapshot(42, "7", 1, 1)));
        for payload in [
            r#"{"apikey_id":42,"generation":1.5}"#,
            r#"{"apikey_id":42}"#,
            r#"{"apikey_id":42,"generation":0}"#,
            r#"{"apikey_id":"9223372036854775808","generation":2}"#,
        ] {
            assert!(dispatch(&cache, APIKEY_INVALIDATE_CHANNEL, payload).is_err());
            assert!(cache.get_snapshot(42).is_some());
        }
    }

    #[test]
    fn accepts_go_compatible_camel_case_and_integer_strings() {
        let cache = cache();
        assert!(cache.set_snapshot(valid_snapshot(42, "7", 1, 1)));
        dispatch(
            &cache,
            APIKEY_INVALIDATE_CHANNEL,
            r#"{"ApikeyID":"42","Generation":"2"}"#,
        )
        .expect("camel-case payload");
        assert!(cache.get_snapshot(42).is_none());
    }

    #[test]
    fn connection_configuration_supports_tls_password_database_and_seed_rotation() {
        let shared_cache = Arc::new(cache());
        let subscriber = InvalidationSubscriber::new(
            "redis-a:6379, redis-b:6380",
            "sensitive-password",
            0,
            true,
            shared_cache,
        )
        .expect("cluster subscriber config");
        assert_eq!(subscriber.seeds.len(), 2);
        assert!(matches!(
            subscriber.seeds[0].addr(),
            ConnectionAddr::TcpTls { .. }
        ));
        assert_eq!(
            subscriber.seeds[0].redis_settings().password(),
            Some("sensitive-password")
        );
        assert_eq!(subscriber.seeds[0].redis_settings().db(), 0);

        assert_eq!(
            InvalidationSubscriber::new(
                "redis-a:6379,redis-b:6380",
                "",
                1,
                false,
                Arc::new(cache()),
            )
            .err(),
            Some(InvalidationInitError::ClusterDatabase),
        );
    }

    #[tokio::test]
    async fn cancellation_interrupts_long_backoff_immediately() {
        let cancel = CancellationToken::new();
        let child = cancel.clone();
        let waiter =
            tokio::spawn(async move { wait_for_retry(&child, Duration::from_secs(30)).await });
        tokio::task::yield_now().await;
        cancel.cancel();
        let result = tokio::time::timeout(Duration::from_secs(1), waiter)
            .await
            .expect("cancellation must not wait for retry delay")
            .expect("wait task");
        assert_eq!(result, WaitEnd::Cancelled);
    }

    #[test]
    fn retry_delay_is_bounded() {
        assert_eq!(next_backoff(INITIAL_BACKOFF), Duration::from_millis(400));
        assert_eq!(next_backoff(Duration::from_secs(20)), MAX_BACKOFF);
        assert_eq!(next_backoff(MAX_BACKOFF), MAX_BACKOFF);
    }
}
