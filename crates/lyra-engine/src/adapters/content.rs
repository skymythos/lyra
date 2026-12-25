use super::{content_redaction, sessionredis::RedisStore};
use crate::engine::content::{
    ContentSnapshot, ContentWriter, MAX_CONTENT_BYTES, fits_content_bytes,
};
use std::{
    sync::{Arc, Mutex},
    time::{Duration, Instant},
};
use tokio::sync::Semaphore;

const MAX_TTL_SECONDS: u32 = 86400;
const WRITE_TIMEOUT: Duration = Duration::from_millis(100);
const MAX_CONCURRENT_WRITES: usize = 32;

pub(crate) struct RedisContentWriter {
    store: Arc<RedisStore>,
    ttl_seconds: u32,
    writes: Arc<Semaphore>,
}

impl RedisContentWriter {
    pub(crate) fn new(store: Arc<RedisStore>, ttl_seconds: u32) -> Option<Self> {
        (1..=MAX_TTL_SECONDS).contains(&ttl_seconds).then(|| Self {
            store,
            ttl_seconds,
            writes: Arc::new(Semaphore::new(MAX_CONCURRENT_WRITES)),
        })
    }
}

impl ContentWriter for RedisContentWriter {
    fn write(&self, snapshot: ContentSnapshot) {
        let Ok(permit) = Arc::clone(&self.writes).try_acquire_owned() else {
            log_write_failure("capacity");
            return;
        };
        let store = Arc::clone(&self.store);
        let ttl_seconds = self.ttl_seconds;
        tokio::spawn(async move {
            let _permit = permit;
            let Some((key, value)) = encode(snapshot) else {
                return;
            };
            match tokio::time::timeout(
                WRITE_TIMEOUT,
                store.write_content(&key, &value, ttl_seconds),
            )
            .await
            {
                Ok(Ok(())) => (),
                Ok(Err(_)) => log_write_failure("redis_error"),
                Err(_) => log_write_failure("redis_timeout"),
            }
        });
    }
}

fn log_write_failure(reason: &'static str) {
    static LAST_REPORTED: Mutex<Option<Instant>> = Mutex::new(None);
    if let Ok(mut last) = LAST_REPORTED.try_lock()
        && last.is_none_or(|time| time.elapsed() >= Duration::from_secs(60))
    {
        *last = Some(Instant::now());
        drop(last);
        tracing::warn!(reason, "Lyra content snapshot write skipped");
    }
}

fn encode(snapshot: ContentSnapshot) -> Option<(String, Vec<u8>)> {
    if !fits_content_bytes(&snapshot) {
        return None;
    }
    let identity = &snapshot.identity;
    let key = format!(
        "lyra:content:v1:{}:{}:{}",
        identity.api_key_id, identity.execution_id, identity.request_id
    );
    let mut value = serde_json::to_value(&snapshot).ok()?;
    let redacted = content_redaction::redact(&mut value);
    if !value["request"].is_object()
        || !value["output"].is_string()
        || (snapshot.original_request.is_some() && !value["original_request"].is_object())
        || value["api_key_id"].as_u64() != Some(identity.api_key_id)
        || value["execution_id"].as_str() != Some(&identity.execution_id)
        || value["request_id"].as_str() != Some(&identity.request_id)
        || value["parent_request_id"].as_str() != Some(&identity.parent_request_id)
        || value["model"].as_str() != Some(&identity.model)
        || value["role"].as_str() != Some(identity.role.as_str())
        || snapshot.candidates.as_ref().is_some_and(|candidates| {
            value["candidates"].as_array().is_none_or(|saved| {
                saved.len() != candidates.len()
                    || saved.iter().zip(candidates).any(|(entry, candidate)| {
                        entry["request_id"].as_str() != Some(&candidate.identity.request_id)
                            || entry["model"].as_str() != Some(&candidate.identity.model)
                            || !entry["output"].is_string()
                    })
            })
        })
    {
        return None;
    }
    value["redacted"] = redacted.into();
    let bytes = serde_json::to_vec(&value).ok()?;
    (bytes.len() <= MAX_CONTENT_BYTES).then_some((key, bytes))
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::engine::{Role, content::ContentIdentity};
    use serde_json::{Value, json};

    fn panel() -> ContentSnapshot {
        ContentSnapshot {
            identity: ContentIdentity {
                api_key_id: 9_007_199_254_740_993,
                execution_id: "execution".into(),
                parent_request_id: "parent".into(),
                request_id: "request".into(),
                model: "model".into(),
                role: Role::Panel,
            },
            request: json!({"max_output_tokens":120}),
            output: String::new(),
            redacted: false,
            original_request: None,
            candidates: None,
        }
    }

    #[test]
    fn capture_ttl_requires_an_explicit_bounded_value() {
        let store = Arc::new(RedisStore::new("redis://127.0.0.1:1").unwrap());
        assert!(RedisContentWriter::new(store.clone(), 0).is_none());
        assert!(RedisContentWriter::new(store.clone(), 1).is_some());
        assert!(RedisContentWriter::new(store.clone(), 86400).is_some());
        assert!(RedisContentWriter::new(store, 86401).is_none());
    }

    #[test]
    fn panel_wire_uses_exact_identity_and_redacted_content() {
        let mut snapshot = panel();
        snapshot.request["metadata"] = json!({"authorization":"Bearer fixture-token"});
        snapshot.output = "Bearer fixture-token".into();
        let (key, data) = encode(snapshot).unwrap();
        assert_eq!(key, "lyra:content:v1:9007199254740993:execution:request");
        let value: Value = serde_json::from_slice(&data).unwrap();
        assert_eq!(
            value,
            json!({
                "api_key_id":9_007_199_254_740_993_u64, "execution_id":"execution", "parent_request_id":"parent",
            "request_id":"request", "model":"model", "role":"panel", "output":"[REDACTED]", "redacted":true,
                "request":{"max_output_tokens":120,"metadata":{"authorization":"[REDACTED]"}}
            })
        );
    }

    #[test]
    fn drops_snapshots_outside_the_byte_budget_before_or_after_redaction() {
        let mut snapshot = panel();
        let overhead = serde_json::to_vec(&snapshot).unwrap().len();
        snapshot.output = "a".repeat(MAX_CONTENT_BYTES - overhead);
        assert_eq!(encode(snapshot).unwrap().1.len(), MAX_CONTENT_BYTES);

        let mut snapshot = panel();
        snapshot.output = format!(
            "data:application/octet-stream,{}",
            "a".repeat(MAX_CONTENT_BYTES)
        );
        assert!(encode(snapshot).is_none());

        let mut snapshot = panel();
        snapshot.request["password"] = json!("fixture");
        snapshot.request["other"] = json!("");
        let overhead = serde_json::to_vec(&snapshot).unwrap().len();
        snapshot.request["other"] = json!("a".repeat(MAX_CONTENT_BYTES - overhead));
        assert!(encode(snapshot).is_none());
    }

    #[tokio::test]
    async fn stalled_redis_releases_write_capacity() {
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let redis_addr = format!("redis://{}", listener.local_addr().unwrap());
        let store = Arc::new(RedisStore::new(&redis_addr).unwrap());
        let writer = RedisContentWriter::new(store, 1).unwrap();
        writer.write(panel());
        assert_eq!(writer.writes.available_permits(), MAX_CONCURRENT_WRITES - 1);
        let (_blackhole, _) = tokio::time::timeout(Duration::from_secs(2), listener.accept())
            .await
            .unwrap()
            .unwrap();
        let restored = tokio::time::timeout(
            Duration::from_secs(2),
            writer.writes.acquire_many(MAX_CONCURRENT_WRITES as u32),
        )
        .await
        .unwrap();
        assert!(restored.is_ok());
    }

    #[tokio::test]
    #[ignore = "requires LYRA_TEST_CONTENT_REDIS_URL pointing at disposable Redis"]
    async fn snapshot_is_written_with_expiry_to_real_redis() {
        let url = std::env::var("LYRA_TEST_CONTENT_REDIS_URL").unwrap();
        let store = Arc::new(RedisStore::new(&url).unwrap());
        let writer = RedisContentWriter::new(store, 1).unwrap();
        let client = redis::Client::open(url).unwrap();
        let mut connection = client.get_multiplexed_async_connection().await.unwrap();
        let mut snapshot = panel();
        snapshot.identity.execution_id = crate::idgen::new().unwrap();
        let key = format!(
            "lyra:content:v1:9007199254740993:{}:request",
            snapshot.identity.execution_id
        );
        writer.write(snapshot);
        let written = tokio::time::timeout(Duration::from_millis(750), async {
            loop {
                let value: Option<Vec<u8>> = redis::cmd("GET")
                    .arg(&key)
                    .query_async(&mut connection)
                    .await
                    .unwrap();
                if let Some(value) = value {
                    break value;
                }
                tokio::time::sleep(Duration::from_millis(10)).await;
            }
        })
        .await
        .unwrap();
        let decoded: Value = serde_json::from_slice(&written).unwrap();
        assert_eq!(decoded["request"]["max_output_tokens"], 120);
        let millis: i64 = redis::cmd("PTTL")
            .arg(&key)
            .query_async(&mut connection)
            .await
            .unwrap();
        assert!((1..=1000).contains(&millis));
        tokio::time::timeout(Duration::from_secs(2), async {
            loop {
                let exists: bool = redis::cmd("EXISTS")
                    .arg(&key)
                    .query_async(&mut connection)
                    .await
                    .unwrap();
                if !exists {
                    break;
                }
                tokio::time::sleep(Duration::from_millis(10)).await;
            }
        })
        .await
        .unwrap();
    }
}
