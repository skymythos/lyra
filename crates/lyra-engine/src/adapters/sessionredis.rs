//! Use the same hash tags, keys, and Lua as Go for compatibility with existing DAG and client session records.
use super::sha256_hex;
use crate::engine::{
    ClientSessionRecord, ClientSessionRef, ClientSessionStore, EngineError, RunContext,
    SessionRecord, SessionRef, SessionStore,
};
use async_trait::async_trait;
use serde_json::json;
use std::time::Duration;

// Source: Go engine.SessionTTL=24h; client claim lease is at least 30s.
const SESSION_TTL_SECONDS: u64 = 24 * 60 * 60;
const MIN_CLIENT_LEASE_SECONDS: u64 = 30;
const CLAIM: &str = r#"
if redis.call('EXISTS',KEYS[1]) == 1 then return {'conflict',''} end
local parent = ''
if ARGV[1] ~= '' then
 parent = redis.call('GET',KEYS[2])
 if not parent then return {'parent',''} end
 local decoded = cjson.decode(parent)
 if decoded.status ~= 'succeeded' then return {'parent',''} end
end
redis.call('SET',KEYS[1],ARGV[2],'EX',ARGV[3],'NX')
return {'ok',parent}
"#;
const FINISH: &str = r#"
local raw = redis.call('GET',KEYS[1])
if not raw then return 0 end
local old = cjson.decode(raw)
if old.status ~= 'inflight' or old.parent_turn_id ~= ARGV[1] then
 if old.status == 'inflight' and old.parent_turn_id == nil and ARGV[1] == '' then else return 0 end
end
redis.call('SET',KEYS[1],ARGV[2],'KEEPTTL')
return 1
"#;
const CLAIM_CLIENT: &str = r#"
local raw = redis.call('GET',KEYS[1])
if raw then
 local decoded = cjson.decode(raw)
 if decoded.status == 'succeeded' then redis.call('EXPIRE',KEYS[1],ARGV[3]); return {'bound',raw} end
 if decoded.status == 'inflight' then return {'conflict',''} end
end
redis.call('SET',KEYS[1],ARGV[1],'EX',ARGV[2],'NX')
return {'claimed',''}
"#;
const FINISH_CLIENT: &str = r#"
local raw = redis.call('GET',KEYS[1])
if not raw then return 0 end
local old = cjson.decode(raw)
if old.status ~= 'inflight' or old.owner ~= ARGV[1] then return 0 end
local next = cjson.decode(ARGV[2])
if next.status == 'failed' then redis.call('DEL',KEYS[1]); return 1 end
redis.call('SET',KEYS[1],ARGV[2],'EX',ARGV[3])
return 1
"#;

// Retry only the startup probe. Commands that change a session must never be replayed here.
async fn probe_session_store(
    mut ping: impl AsyncFnMut() -> redis::RedisResult<String>,
) -> Result<(), EngineError> {
    tokio::time::timeout(Duration::from_secs(3), async {
        for delay_ms in [0, 100, 200, 400, 800, 1000] {
            if delay_ms > 0 {
                tokio::time::sleep(Duration::from_millis(delay_ms)).await;
            }
            match ping().await {
                Ok(reply) if reply == "PONG" => return Ok(()),
                Err(err) if err.is_connection_dropped() || err.is_timeout() => continue,
                _ => break,
            }
        }
        Err(EngineError::SessionStoreUnavailable)
    })
    .await
    .unwrap_or(Err(EngineError::SessionStoreUnavailable))
}

pub struct RedisStore {
    client: redis::Client,
}
impl RedisStore {
    /// redis:// and rediss:// use the redis crate's certificate/hostname verification without insecure settings.
    pub fn new(url: &str) -> Result<Self, EngineError> {
        Ok(Self {
            client: redis::Client::open(url).map_err(|_| EngineError::SessionStoreUnavailable)?,
        })
    }
    /// Tests or private-CA environments explicitly supply trust roots; TLS still verifies hostnames and certificate chains.
    pub fn with_root_certificate(url: &str, certificate: Vec<u8>) -> Result<Self, EngineError> {
        let certificates = redis::TlsCertificates {
            client_tls: None,
            root_cert: Some(certificate),
        };
        Ok(Self {
            client: redis::Client::build_with_tls(url, certificates)
                .map_err(|_| EngineError::SessionStoreUnavailable)?,
        })
    }
    pub(crate) async fn check_ready(&self) -> Result<(), EngineError> {
        probe_session_store(async || {
            let mut connection = self.client.get_multiplexed_async_connection().await?;
            redis::cmd("PING")
                .query_async::<String>(&mut connection)
                .await
        })
        .await
    }

    pub(crate) async fn write_content(
        &self,
        key: &str,
        value: &[u8],
        ttl_seconds: u32,
    ) -> redis::RedisResult<()> {
        let mut connection = self.client.get_multiplexed_async_connection().await?;
        redis::cmd("SET")
            .arg(key)
            .arg(value)
            .arg("EX")
            .arg(ttl_seconds)
            .query_async(&mut connection)
            .await
    }

    async fn connection(
        &self,
        ctx: &RunContext,
    ) -> Result<redis::aio::MultiplexedConnection, EngineError> {
        session_io(ctx, async {
            self.client
                .get_multiplexed_async_connection()
                .await
                .map_err(|_| EngineError::SessionStoreUnavailable)
        })
        .await
    }
}
fn digest(scope: &str, session: &str) -> String {
    sha256_hex(format!("{scope}\0{session}").as_bytes())
}
fn keys(reference: &SessionRef) -> (String, String) {
    let prefix = format!(
        "lyra:session:{{{}}}:",
        digest(&reference.scope_id, &reference.session_id)
    );
    (
        format!("{prefix}{}", reference.turn_id),
        format!("{prefix}{}", reference.parent_turn_id),
    )
}
fn client_key(reference: &ClientSessionRef) -> String {
    format!(
        "lyra:client-session:{{{}}}",
        digest(&reference.scope_id, &reference.session_id)
    )
}
#[async_trait]
impl SessionStore for RedisStore {
    async fn claim(
        &self,
        ctx: RunContext,
        reference: SessionRef,
    ) -> Result<SessionRecord, EngineError> {
        let (key, parent) = keys(&reference);
        let raw =
            json!({"status":"inflight","parent_turn_id":reference.parent_turn_id}).to_string();
        let mut connection = self.connection(&ctx).await?;
        let values: Vec<String> = session_io(&ctx, async {
            redis::Script::new(CLAIM)
                .key(key)
                .key(parent)
                .arg(&reference.parent_turn_id)
                .arg(raw)
                .arg(SESSION_TTL_SECONDS)
                .invoke_async(&mut connection)
                .await
                .map_err(|_| EngineError::SessionStoreUnavailable)
        })
        .await?;
        if values.len() != 2 {
            return Err(EngineError::SessionStoreUnavailable);
        }
        match values[0].as_str() {
            "conflict" => Err(EngineError::SessionConflict),
            "parent" => Err(EngineError::SessionParentUnavailable),
            _ if values[1].is_empty() => Ok(SessionRecord::default()),
            _ => serde_json::from_str(&values[1]).map_err(|_| EngineError::SessionStoreUnavailable),
        }
    }
    async fn finish(
        &self,
        ctx: RunContext,
        reference: SessionRef,
        mut record: SessionRecord,
    ) -> Result<(), EngineError> {
        record.parent_turn_id.clone_from(&reference.parent_turn_id);
        let raw =
            serde_json::to_string(&record).map_err(|_| EngineError::SessionStoreUnavailable)?;
        let mut connection = self.connection(&ctx).await?;
        let result: i32 = session_io(&ctx, async {
            redis::Script::new(FINISH)
                .key(keys(&reference).0)
                .arg(&reference.parent_turn_id)
                .arg(raw)
                .invoke_async(&mut connection)
                .await
                .map_err(|_| EngineError::SessionStoreUnavailable)
        })
        .await?;
        if result == 1 {
            Ok(())
        } else {
            Err(EngineError::SessionStoreUnavailable)
        }
    }
}
#[async_trait]
impl ClientSessionStore for RedisStore {
    async fn claim_client(
        &self,
        ctx: RunContext,
        reference: ClientSessionRef,
        owner: String,
        lease: Duration,
    ) -> Result<ClientSessionRecord, EngineError> {
        let raw = json!({"status":"inflight","owner":owner}).to_string();
        let seconds = lease
            .as_secs()
            .saturating_add(u64::from(lease.subsec_nanos() != 0))
            .max(MIN_CLIENT_LEASE_SECONDS);
        let mut connection = self.connection(&ctx).await?;
        let values: Vec<String> = session_io(&ctx, async {
            redis::Script::new(CLAIM_CLIENT)
                .key(client_key(&reference))
                .arg(raw)
                .arg(seconds)
                .arg(SESSION_TTL_SECONDS)
                .invoke_async(&mut connection)
                .await
                .map_err(|_| EngineError::SessionStoreUnavailable)
        })
        .await?;
        if values.len() != 2 {
            return Err(EngineError::SessionStoreUnavailable);
        }
        match values[0].as_str() {
            "conflict" => Err(EngineError::SessionConflict),
            "bound" => {
                serde_json::from_str(&values[1]).map_err(|_| EngineError::SessionStoreUnavailable)
            }
            _ => Ok(ClientSessionRecord {
                status: "inflight".into(),
                ..Default::default()
            }),
        }
    }
    async fn finish_client(
        &self,
        ctx: RunContext,
        reference: ClientSessionRef,
        owner: String,
        record: ClientSessionRecord,
    ) -> Result<(), EngineError> {
        let raw =
            serde_json::to_string(&record).map_err(|_| EngineError::SessionStoreUnavailable)?;
        let mut connection = self.connection(&ctx).await?;
        let result: i32 = session_io(&ctx, async {
            redis::Script::new(FINISH_CLIENT)
                .key(client_key(&reference))
                .arg(owner)
                .arg(raw)
                .arg(SESSION_TTL_SECONDS)
                .invoke_async(&mut connection)
                .await
                .map_err(|_| EngineError::SessionStoreUnavailable)
        })
        .await?;
        if result == 1 {
            Ok(())
        } else {
            Err(EngineError::SessionStoreUnavailable)
        }
    }
}
async fn session_io<T>(
    ctx: &RunContext,
    future: impl std::future::Future<Output = Result<T, EngineError>>,
) -> Result<T, EngineError> {
    crate::adapters::bounded(ctx, future)
        .await
        .map_err(|_| EngineError::SessionStoreUnavailable)
}

#[cfg(test)]
mod tests;
