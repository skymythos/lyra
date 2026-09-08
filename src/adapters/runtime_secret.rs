use std::time::Duration;

use aws_config::BehaviorVersion;
use aws_sdk_secretsmanager::Client;
use serde::Deserialize;
use thiserror::Error;
use tokio::time::timeout;
use zeroize::Zeroizing;

use crate::config::Config;

const LOAD_TIMEOUT: Duration = Duration::from_secs(10);

#[derive(Debug)]
pub(crate) struct RuntimeSecret {
    redis_addr: String,
    redis_password: String,
    platform_gateway_token: String,
}

#[derive(Debug, Deserialize)]
struct RuntimeSecretPayload {
    #[serde(rename = "redis-addr")]
    redis_addr: Option<String>,
    #[serde(rename = "redis-password")]
    redis_password: Option<String>,
    #[serde(rename = "gateway-token")]
    platform_gateway_token: Option<String>,
}

#[derive(Debug, Error)]
pub(crate) enum RuntimeSecretError {
    #[error("get Gateway runtime secret {secret_id:?} failed")]
    Get { secret_id: String },
    #[error("get Gateway runtime secret {secret_id:?}: empty payload")]
    Empty { secret_id: String },
    #[error("decode Gateway runtime secret {secret_id:?} failed")]
    Decode { secret_id: String },
    #[error("Gateway runtime secret {secret_id:?} is missing required fields")]
    MissingFields { secret_id: String },
    #[error("Gateway runtime secret {secret_id:?} has an empty redis-addr")]
    EmptyRedisAddress { secret_id: String },
    #[error("Gateway runtime secret {secret_id:?} has an empty gateway-token")]
    EmptyGatewayToken { secret_id: String },
}

pub(crate) async fn apply(config: &mut Config) -> Result<(), RuntimeSecretError> {
    let Some(secret_id) = config
        .runtime_secret_id
        .as_deref()
        .map(str::trim)
        .filter(|id| !id.is_empty())
    else {
        return Ok(());
    };
    let secret = load(secret_id).await?;
    config.redis_addr = Some(secret.redis_addr);
    config.redis_password = secret.redis_password;
    config.platform_gateway_token = secret.platform_gateway_token;
    Ok(())
}

async fn load(secret_id: &str) -> Result<RuntimeSecret, RuntimeSecretError> {
    let sdk_config = aws_config::defaults(BehaviorVersion::v2026_01_12())
        .load()
        .await;
    let client = Client::new(&sdk_config);
    let output = timeout(
        LOAD_TIMEOUT,
        client.get_secret_value().secret_id(secret_id).send(),
    )
    .await
    .map_err(|_| RuntimeSecretError::Get {
        secret_id: secret_id.to_owned(),
    })?
    .map_err(|_| RuntimeSecretError::Get {
        secret_id: secret_id.to_owned(),
    })?;

    let raw = if let Some(secret) = output.secret_string() {
        Zeroizing::new(secret.as_bytes().to_vec())
    } else if let Some(secret) = output.secret_binary() {
        Zeroizing::new(secret.as_ref().to_vec())
    } else {
        return Err(RuntimeSecretError::Empty {
            secret_id: secret_id.to_owned(),
        });
    };
    decode(secret_id, raw.as_slice())
}

fn decode(secret_id: &str, raw: &[u8]) -> Result<RuntimeSecret, RuntimeSecretError> {
    if raw.is_empty() {
        return Err(RuntimeSecretError::Empty {
            secret_id: secret_id.to_owned(),
        });
    }
    let payload: RuntimeSecretPayload =
        serde_json::from_slice(raw).map_err(|_| RuntimeSecretError::Decode {
            secret_id: secret_id.to_owned(),
        })?;
    let (Some(redis_addr), Some(redis_password), Some(platform_gateway_token)) = (
        payload.redis_addr,
        payload.redis_password,
        payload.platform_gateway_token,
    ) else {
        return Err(RuntimeSecretError::MissingFields {
            secret_id: secret_id.to_owned(),
        });
    };
    let redis_addr = redis_addr.trim().to_owned();
    if redis_addr.is_empty() {
        return Err(RuntimeSecretError::EmptyRedisAddress {
            secret_id: secret_id.to_owned(),
        });
    }
    let platform_gateway_token = platform_gateway_token.trim().to_owned();
    if platform_gateway_token.is_empty() {
        return Err(RuntimeSecretError::EmptyGatewayToken {
            secret_id: secret_id.to_owned(),
        });
    }
    Ok(RuntimeSecret {
        redis_addr,
        redis_password,
        platform_gateway_token,
    })
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn decodes_exact_runtime_projection() {
        let secret = decode(
            "runtime",
            br#"{"redis-addr":" redis:6379 ","redis-password":"","gateway-token":" token "}"#,
        )
        .expect("decode secret");
        assert_eq!(secret.redis_addr, "redis:6379");
        assert_eq!(secret.redis_password, "");
        assert_eq!(secret.platform_gateway_token, "token");
    }

    #[test]
    fn rejects_missing_or_empty_required_fields_without_echoing_payload() {
        let missing =
            decode("runtime", br#"{"redis-addr":"redis:6379"}"#).expect_err("must reject");
        assert!(matches!(missing, RuntimeSecretError::MissingFields { .. }));

        let empty = decode(
            "runtime",
            br#"{"redis-addr":" ","redis-password":"super-sensitive-password","gateway-token":"token"}"#,
        )
        .expect_err("must reject");
        assert!(matches!(
            empty,
            RuntimeSecretError::EmptyRedisAddress { .. }
        ));
        assert!(!empty.to_string().contains("super-sensitive-password"));
    }
}
