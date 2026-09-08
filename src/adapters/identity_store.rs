use async_trait::async_trait;
use serde::{Deserialize, Serialize};

use super::{platform_http::PlatformHttpClient, redis_identity::RedisIdentityStore};
use crate::identity::{
    ApiKeyId, ApiKeySnapshotWire, IdentityStore, IdentityStoreError, WorkspaceRuntimeWire,
};

#[derive(Clone)]
pub(crate) struct RuntimeIdentityStore {
    redis: RedisIdentityStore,
    platform: PlatformHttpClient,
    hydrate_url: String,
}

impl RuntimeIdentityStore {
    pub(crate) fn new(
        redis: RedisIdentityStore,
        platform: PlatformHttpClient,
        hydrate_url: impl Into<String>,
    ) -> Self {
        Self {
            redis,
            platform,
            hydrate_url: hydrate_url.into().trim().to_owned(),
        }
    }
}

#[derive(Serialize)]
struct HydrateRequest {
    apikey_sha256: String,
}

#[derive(Deserialize)]
struct PlatformSuccess<T> {
    data: T,
}

#[derive(Deserialize)]
struct HydrateData {
    apikey_id: i64,
}

#[async_trait]
impl IdentityStore for RuntimeIdentityStore {
    async fn lookup_apikey_id(
        &self,
        key_hash: [u8; 32],
    ) -> Result<Option<ApiKeyId>, IdentityStoreError> {
        self.redis.lookup_apikey_id(key_hash).await
    }

    async fn load_snapshot(
        &self,
        apikey_id: ApiKeyId,
    ) -> Result<Option<ApiKeySnapshotWire>, IdentityStoreError> {
        self.redis.load_snapshot(apikey_id).await
    }

    async fn hydrate_apikey_id(
        &self,
        key_hash: [u8; 32],
    ) -> Result<Option<ApiKeyId>, IdentityStoreError> {
        if self.hydrate_url.is_empty() {
            return Ok(None);
        }
        let response = self
            .platform
            .post_json(
                &self.hydrate_url,
                &HydrateRequest {
                    apikey_sha256: hex_digest(key_hash),
                },
                None,
            )
            .await
            .map_err(|_| IdentityStoreError)?;
        if response.status == hyper::StatusCode::NOT_FOUND {
            return Ok(None);
        }
        if !response.status.is_success() {
            return Err(IdentityStoreError);
        }
        let hydrated: PlatformSuccess<HydrateData> =
            serde_json::from_slice(&response.body).map_err(|_| IdentityStoreError)?;
        (hydrated.data.apikey_id > 0)
            .then_some(hydrated.data.apikey_id)
            .ok_or(IdentityStoreError)
            .map(Some)
    }

    async fn load_workspace_runtime(
        &self,
        workspace_id: &str,
    ) -> Result<Option<WorkspaceRuntimeWire>, IdentityStoreError> {
        self.redis.load_workspace_runtime(workspace_id).await
    }
}

fn hex_digest(digest: [u8; 32]) -> String {
    use std::fmt::Write;
    let mut encoded = String::with_capacity(64);
    for byte in digest {
        write!(&mut encoded, "{byte:02x}").expect("writing to String cannot fail");
    }
    encoded
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn hydrate_response_accepts_platform_success_envelope() {
        let decoded = serde_json::from_slice::<PlatformSuccess<HydrateData>>(
            br#"{"code":0,"data":{"apikey_id":42,"hydrated":true},"message":"success"}"#,
        )
        .expect("Platform success envelope must decode");

        assert_eq!(decoded.data.apikey_id, 42);
    }
}
