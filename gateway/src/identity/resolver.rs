use std::{
    collections::HashMap,
    sync::Arc,
    time::{Duration, Instant},
};

use parking_lot::Mutex;
use thiserror::Error;

use super::{
    ApiKeyId, ApiKeySnapshot, ApiKeySnapshotWire, Credential, IdentityStore, IdentityStoreError,
    ShardedL1, SnapshotValidationError, WorkspaceRuntime,
};

const MAX_HYDRATE_COOLDOWNS: usize = 4_096;
const POST_HYDRATE_LOOKUP_ATTEMPTS: usize = 2;
const SNAPSHOT_STORE_ATTEMPTS: usize = 3;
const IDENTITY_STORE_RETRY_DELAY: Duration = Duration::from_millis(5);

type Clock = dyn Fn() -> Instant + Send + Sync;

pub(crate) struct Resolver<S> {
    store: Arc<S>,
    cache: Arc<ShardedL1>,
    hydrate_cooldown: Duration,
    hydrate_claims: Mutex<HashMap<[u8; 32], Instant>>,
    now: Arc<Clock>,
}

#[derive(Clone, Copy, Debug, Error, Eq, PartialEq)]
pub(crate) enum ResolveError {
    #[error("API key is invalid")]
    InvalidKey,
    #[error("API key hydrate is cooling down")]
    HydrateCoolingDown,
    #[error("identity state is unavailable")]
    StoreUnavailable,
    #[error("identity snapshot violates the runtime contract")]
    InvalidSnapshot,
}

impl<S: IdentityStore> Resolver<S> {
    pub(crate) fn new(store: Arc<S>, cache: Arc<ShardedL1>, hydrate_cooldown: Duration) -> Self {
        Self {
            store,
            cache,
            hydrate_cooldown,
            hydrate_claims: Mutex::new(HashMap::new()),
            now: Arc::new(Instant::now),
        }
    }

    #[cfg(test)]
    fn with_clock(
        store: Arc<S>,
        cache: Arc<ShardedL1>,
        hydrate_cooldown: Duration,
        now: Arc<Clock>,
    ) -> Self {
        Self {
            store,
            cache,
            hydrate_cooldown,
            hydrate_claims: Mutex::new(HashMap::new()),
            now,
        }
    }

    pub(crate) async fn resolve(
        &self,
        credential: &Credential,
    ) -> Result<ApiKeySnapshot, ResolveError> {
        let key_hash = credential.sha256();
        let (apikey_id, hydrated) = self.resolve_apikey_id(key_hash).await?;

        if let Some(snapshot) = self.cache.get_snapshot(apikey_id) {
            return Ok(snapshot);
        }

        let wire = match self.load_snapshot(apikey_id).await? {
            Some(wire) => wire,
            None if hydrated => return Err(ResolveError::StoreUnavailable),
            None => {
                let hydrated_id = self.hydrate(key_hash).await.map_err(|error| match error {
                    // The hash binding already established this credential's
                    // identity. A temporarily missing projection must not
                    // downgrade the same credential to InvalidKey.
                    ResolveError::InvalidKey => ResolveError::StoreUnavailable,
                    other => other,
                })?;
                self.cache.set_apikey_id(key_hash, hydrated_id);
                self.load_snapshot(hydrated_id)
                    .await?
                    .ok_or(ResolveError::StoreUnavailable)?
            }
        };
        let snapshot = ApiKeySnapshot::try_from(wire).map_err(map_validation_error)?;
        // Matching Go semantics: an invalidation watermark may reject this
        // value from L1 while the freshly fenced Redis read is still valid for
        // the request that loaded it. Cache admission is therefore best effort.
        self.cache.set_snapshot(snapshot.clone());
        Ok(snapshot)
    }

    async fn resolve_apikey_id(
        &self,
        key_hash: [u8; 32],
    ) -> Result<(ApiKeyId, bool), ResolveError> {
        let resolved = if let Some(apikey_id) = self.cache.get_apikey_id(&key_hash) {
            (apikey_id, false)
        } else if let Some(apikey_id) = self
            .store
            .lookup_apikey_id(key_hash)
            .await
            .map_err(map_store_error)?
        {
            self.cache.set_apikey_id(key_hash, apikey_id);
            (apikey_id, false)
        } else {
            let apikey_id = match self.hydrate(key_hash).await {
                Ok(apikey_id) => apikey_id,
                Err(ResolveError::InvalidKey) => {
                    return self
                        .reload_apikey_id_after_invalid_hydrate(key_hash)
                        .await
                        .map(|apikey_id| (apikey_id, true));
                }
                Err(error) => return Err(error),
            };
            self.cache.set_apikey_id(key_hash, apikey_id);
            (apikey_id, true)
        };
        Ok(resolved)
    }

    async fn reload_apikey_id_after_invalid_hydrate(
        &self,
        key_hash: [u8; 32],
    ) -> Result<ApiKeyId, ResolveError> {
        // An invalidation clears L1's hash binding before Redis/Platform
        // projection writers necessarily become observable to this request.
        // Recheck only L1/Redis: repeating hydrate would bypass its cooldown
        // intent and amplify random invalid-key traffic toward Platform.
        let mut store_failed = false;
        for _ in 0..POST_HYDRATE_LOOKUP_ATTEMPTS {
            tokio::time::sleep(IDENTITY_STORE_RETRY_DELAY).await;
            if let Some(apikey_id) = self.cache.get_apikey_id(&key_hash) {
                return Ok(apikey_id);
            }
            match self.store.lookup_apikey_id(key_hash).await {
                Ok(Some(apikey_id)) => {
                    self.cache.set_apikey_id(key_hash, apikey_id);
                    return Ok(apikey_id);
                }
                Ok(None) => {}
                Err(_) => store_failed = true,
            }
        }
        if store_failed {
            Err(ResolveError::StoreUnavailable)
        } else {
            Err(ResolveError::InvalidKey)
        }
    }

    async fn load_snapshot(
        &self,
        apikey_id: ApiKeyId,
    ) -> Result<Option<ApiKeySnapshotWire>, ResolveError> {
        for attempt in 0..SNAPSHOT_STORE_ATTEMPTS {
            match self.store.load_snapshot(apikey_id).await {
                Ok(wire) => return Ok(wire),
                Err(_) if attempt + 1 < SNAPSHOT_STORE_ATTEMPTS => {
                    tokio::time::sleep(IDENTITY_STORE_RETRY_DELAY).await;
                }
                Err(_) => return Err(ResolveError::StoreUnavailable),
            }
        }
        Err(ResolveError::StoreUnavailable)
    }

    pub(crate) async fn workspace_runtime(
        &self,
        workspace_id: &str,
    ) -> Result<Option<WorkspaceRuntime>, ResolveError> {
        if let Some(runtime) = self.cache.get_workspace_runtime(workspace_id) {
            return Ok(Some(runtime));
        }
        let Some(wire) = self
            .store
            .load_workspace_runtime(workspace_id)
            .await
            .map_err(map_store_error)?
        else {
            return Ok(None);
        };
        let runtime = WorkspaceRuntime::try_from(wire).map_err(map_validation_error)?;
        // As with snapshots above, a generation fence may reject this value
        // from L1 while the freshly fenced Redis read remains valid for the
        // request that loaded it. Cache admission is therefore best effort.
        self.cache
            .set_workspace_runtime(workspace_id.to_owned(), runtime.clone());
        Ok(Some(runtime))
    }

    async fn hydrate(&self, key_hash: [u8; 32]) -> Result<i64, ResolveError> {
        let now = (self.now)();
        {
            let mut claims = self.hydrate_claims.lock();
            if claims
                .get(&key_hash)
                .is_some_and(|last| now.saturating_duration_since(*last) < self.hydrate_cooldown)
            {
                return Err(ResolveError::HydrateCoolingDown);
            }
            if claims.len() >= MAX_HYDRATE_COOLDOWNS {
                let cutoff = now.checked_sub(self.hydrate_cooldown).unwrap_or(now);
                claims.retain(|_, last| *last >= cutoff);
            }
            claims.insert(key_hash, now);
        }
        self.store
            .hydrate_apikey_id(key_hash)
            .await
            .map_err(map_store_error)?
            .filter(|id| *id > 0)
            .ok_or(ResolveError::InvalidKey)
    }
}

fn map_store_error(_: IdentityStoreError) -> ResolveError {
    ResolveError::StoreUnavailable
}

fn map_validation_error(_: SnapshotValidationError) -> ResolveError {
    ResolveError::InvalidSnapshot
}

#[cfg(test)]
mod tests {
    use std::sync::atomic::{AtomicBool, AtomicUsize, Ordering};

    use async_trait::async_trait;

    use super::*;
    use crate::identity::{
        ApiKeyConfigWire, ApiKeySnapshotWire, L1Ttls, SpendWire, WorkspaceRuntimeWire,
    };

    struct Store {
        id: Option<i64>,
        hydrated: Option<i64>,
        workspace_runtime: Option<WorkspaceRuntimeWire>,
        hydrate_calls: AtomicUsize,
    }

    struct RecoveringToolLoopStore {
        lookup_calls: AtomicUsize,
        hydrate_calls: AtomicUsize,
        snapshot_loads: AtomicUsize,
    }

    struct MissingIdentityStore {
        fail_reloads: bool,
        lookup_calls: AtomicUsize,
        hydrate_calls: AtomicUsize,
    }

    struct FlakySnapshotStore {
        load_calls: AtomicUsize,
        succeed_on_call: Option<usize>,
    }

    struct MissingSnapshotStore {
        load_calls: AtomicUsize,
    }

    #[async_trait]
    impl IdentityStore for RecoveringToolLoopStore {
        async fn lookup_apikey_id(&self, _: [u8; 32]) -> Result<Option<i64>, IdentityStoreError> {
            let call = self.lookup_calls.fetch_add(1, Ordering::SeqCst) + 1;
            Ok(match call {
                1 | 3 => Some(7),
                _ => None,
            })
        }

        async fn load_snapshot(
            &self,
            apikey_id: i64,
        ) -> Result<Option<ApiKeySnapshotWire>, IdentityStoreError> {
            self.snapshot_loads.fetch_add(1, Ordering::SeqCst);
            Ok(Some(snapshot(apikey_id)))
        }

        async fn hydrate_apikey_id(&self, _: [u8; 32]) -> Result<Option<i64>, IdentityStoreError> {
            self.hydrate_calls.fetch_add(1, Ordering::SeqCst);
            Ok(None)
        }

        async fn load_workspace_runtime(
            &self,
            _: &str,
        ) -> Result<Option<WorkspaceRuntimeWire>, IdentityStoreError> {
            Ok(None)
        }
    }

    #[async_trait]
    impl IdentityStore for MissingIdentityStore {
        async fn lookup_apikey_id(&self, _: [u8; 32]) -> Result<Option<i64>, IdentityStoreError> {
            let call = self.lookup_calls.fetch_add(1, Ordering::SeqCst) + 1;
            if self.fail_reloads && call > 1 {
                return Err(IdentityStoreError);
            }
            Ok(None)
        }

        async fn load_snapshot(
            &self,
            _: i64,
        ) -> Result<Option<ApiKeySnapshotWire>, IdentityStoreError> {
            unreachable!("an unresolved identity must not load a snapshot")
        }

        async fn hydrate_apikey_id(&self, _: [u8; 32]) -> Result<Option<i64>, IdentityStoreError> {
            self.hydrate_calls.fetch_add(1, Ordering::SeqCst);
            Ok(None)
        }

        async fn load_workspace_runtime(
            &self,
            _: &str,
        ) -> Result<Option<WorkspaceRuntimeWire>, IdentityStoreError> {
            Ok(None)
        }
    }

    #[async_trait]
    impl IdentityStore for FlakySnapshotStore {
        async fn lookup_apikey_id(&self, _: [u8; 32]) -> Result<Option<i64>, IdentityStoreError> {
            Ok(Some(7))
        }

        async fn load_snapshot(
            &self,
            apikey_id: i64,
        ) -> Result<Option<ApiKeySnapshotWire>, IdentityStoreError> {
            let call = self.load_calls.fetch_add(1, Ordering::SeqCst) + 1;
            if self.succeed_on_call == Some(call) {
                return Ok(Some(snapshot(apikey_id)));
            }
            Err(IdentityStoreError)
        }

        async fn hydrate_apikey_id(&self, _: [u8; 32]) -> Result<Option<i64>, IdentityStoreError> {
            Ok(None)
        }

        async fn load_workspace_runtime(
            &self,
            _: &str,
        ) -> Result<Option<WorkspaceRuntimeWire>, IdentityStoreError> {
            Ok(None)
        }
    }

    #[async_trait]
    impl IdentityStore for MissingSnapshotStore {
        async fn lookup_apikey_id(&self, _: [u8; 32]) -> Result<Option<i64>, IdentityStoreError> {
            Ok(Some(7))
        }

        async fn load_snapshot(
            &self,
            _: i64,
        ) -> Result<Option<ApiKeySnapshotWire>, IdentityStoreError> {
            self.load_calls.fetch_add(1, Ordering::SeqCst);
            Ok(None)
        }

        async fn hydrate_apikey_id(&self, _: [u8; 32]) -> Result<Option<i64>, IdentityStoreError> {
            Ok(None)
        }

        async fn load_workspace_runtime(
            &self,
            _: &str,
        ) -> Result<Option<WorkspaceRuntimeWire>, IdentityStoreError> {
            Ok(None)
        }
    }

    #[async_trait]
    impl IdentityStore for Store {
        async fn lookup_apikey_id(&self, _: [u8; 32]) -> Result<Option<i64>, IdentityStoreError> {
            Ok(self.id)
        }

        async fn load_snapshot(
            &self,
            apikey_id: i64,
        ) -> Result<Option<ApiKeySnapshotWire>, IdentityStoreError> {
            Ok(Some(snapshot(apikey_id)))
        }

        async fn hydrate_apikey_id(&self, _: [u8; 32]) -> Result<Option<i64>, IdentityStoreError> {
            self.hydrate_calls.fetch_add(1, Ordering::SeqCst);
            Ok(self.hydrated)
        }

        async fn load_workspace_runtime(
            &self,
            _: &str,
        ) -> Result<Option<WorkspaceRuntimeWire>, IdentityStoreError> {
            Ok(self.workspace_runtime.clone())
        }
    }

    struct RecoveringStore {
        snapshot_available: AtomicBool,
        hydrate_calls: AtomicUsize,
        snapshot_loads: AtomicUsize,
    }

    #[async_trait]
    impl IdentityStore for RecoveringStore {
        async fn lookup_apikey_id(&self, _: [u8; 32]) -> Result<Option<i64>, IdentityStoreError> {
            Ok(Some(7))
        }

        async fn load_snapshot(
            &self,
            apikey_id: i64,
        ) -> Result<Option<ApiKeySnapshotWire>, IdentityStoreError> {
            self.snapshot_loads.fetch_add(1, Ordering::SeqCst);
            Ok(self
                .snapshot_available
                .load(Ordering::SeqCst)
                .then(|| snapshot(apikey_id)))
        }

        async fn hydrate_apikey_id(&self, _: [u8; 32]) -> Result<Option<i64>, IdentityStoreError> {
            self.hydrate_calls.fetch_add(1, Ordering::SeqCst);
            self.snapshot_available.store(true, Ordering::SeqCst);
            Ok(Some(7))
        }

        async fn load_workspace_runtime(
            &self,
            _: &str,
        ) -> Result<Option<WorkspaceRuntimeWire>, IdentityStoreError> {
            Ok(None)
        }
    }

    #[tokio::test]
    async fn resolves_lookup_then_reuses_both_l1_layers() {
        let store = Arc::new(Store {
            id: Some(7),
            hydrated: None,
            workspace_runtime: None,
            hydrate_calls: AtomicUsize::new(0),
        });
        let cache = Arc::new(ShardedL1::new(L1Ttls::uniform(Duration::from_secs(30))));
        let resolver = Resolver::new(store.clone(), cache, Duration::from_secs(30));
        let credential = credential("sk-test");
        assert_eq!(
            resolver
                .resolve(&credential)
                .await
                .expect("snapshot")
                .apikey_id,
            7
        );
        assert_eq!(
            resolver
                .resolve(&credential)
                .await
                .expect("cached")
                .apikey_id,
            7
        );
        assert_eq!(store.hydrate_calls.load(Ordering::SeqCst), 0);
    }

    #[tokio::test]
    async fn hydrates_and_reloads_when_hash_mapping_outlives_snapshot() {
        let store = Arc::new(RecoveringStore {
            snapshot_available: AtomicBool::new(false),
            hydrate_calls: AtomicUsize::new(0),
            snapshot_loads: AtomicUsize::new(0),
        });
        let cache = Arc::new(ShardedL1::new(L1Ttls::uniform(Duration::from_secs(30))));
        let resolver = Resolver::new(store.clone(), cache, Duration::from_secs(30));

        let resolved = resolver
            .resolve(&credential("sk-orphaned-hash-mapping"))
            .await
            .expect("Platform hydration should restore the missing snapshot");

        assert_eq!(resolved.apikey_id, 7);
        assert_eq!(store.hydrate_calls.load(Ordering::SeqCst), 1);
        assert_eq!(store.snapshot_loads.load(Ordering::SeqCst), 2);
    }

    #[tokio::test]
    async fn recovers_same_credential_after_tool_loop_hash_miss_and_invalid_hydrate() {
        let store = Arc::new(RecoveringToolLoopStore {
            lookup_calls: AtomicUsize::new(0),
            hydrate_calls: AtomicUsize::new(0),
            snapshot_loads: AtomicUsize::new(0),
        });
        let cache = Arc::new(ShardedL1::new(L1Ttls::uniform(Duration::from_secs(30))));
        let resolver = Resolver::new(store.clone(), cache.clone(), Duration::from_secs(30));
        let credential = credential("sk-tool-loop-stable");

        assert_eq!(
            resolver
                .resolve(&credential)
                .await
                .expect("first model round")
                .apikey_id,
            7
        );
        cache.invalidate_apikey(7, 1);

        let second = resolver
            .resolve(&credential)
            .await
            .expect("the same credential must survive a recoverable hash miss");

        assert_eq!(second.apikey_id, 7);
        assert_eq!(store.lookup_calls.load(Ordering::SeqCst), 3);
        assert_eq!(store.hydrate_calls.load(Ordering::SeqCst), 1);
        assert_eq!(store.snapshot_loads.load(Ordering::SeqCst), 2);
    }

    #[tokio::test]
    async fn keeps_unknown_credential_invalid_without_repeating_hydrate() {
        let store = Arc::new(MissingIdentityStore {
            fail_reloads: false,
            lookup_calls: AtomicUsize::new(0),
            hydrate_calls: AtomicUsize::new(0),
        });
        let cache = Arc::new(ShardedL1::new(L1Ttls::uniform(Duration::from_secs(30))));
        let resolver = Resolver::new(store.clone(), cache, Duration::from_secs(30));

        let error = resolver
            .resolve(&credential("sk-unknown"))
            .await
            .expect_err("a genuinely unknown credential must remain invalid");

        assert_eq!(error, ResolveError::InvalidKey);
        assert_eq!(store.lookup_calls.load(Ordering::SeqCst), 3);
        assert_eq!(store.hydrate_calls.load(Ordering::SeqCst), 1);
    }

    #[tokio::test]
    async fn maps_post_hydrate_lookup_failures_to_store_unavailable() {
        let store = Arc::new(MissingIdentityStore {
            fail_reloads: true,
            lookup_calls: AtomicUsize::new(0),
            hydrate_calls: AtomicUsize::new(0),
        });
        let cache = Arc::new(ShardedL1::new(L1Ttls::uniform(Duration::from_secs(30))));
        let resolver = Resolver::new(store.clone(), cache, Duration::from_secs(30));

        let error = resolver
            .resolve(&credential("sk-store-failure"))
            .await
            .expect_err("Redis uncertainty must not be reported as an invalid key");

        assert_eq!(error, ResolveError::StoreUnavailable);
        assert_eq!(store.lookup_calls.load(Ordering::SeqCst), 3);
        assert_eq!(store.hydrate_calls.load(Ordering::SeqCst), 1);
    }

    #[tokio::test]
    async fn retries_transient_snapshot_store_failures_before_rejecting_request() {
        let store = Arc::new(FlakySnapshotStore {
            load_calls: AtomicUsize::new(0),
            succeed_on_call: Some(3),
        });
        let cache = Arc::new(ShardedL1::new(L1Ttls::uniform(Duration::from_secs(30))));
        let resolver = Resolver::new(store.clone(), cache, Duration::from_secs(30));

        let resolved = resolver
            .resolve(&credential("sk-transient-store"))
            .await
            .expect("a bounded retry should recover the snapshot");

        assert_eq!(resolved.apikey_id, 7);
        assert_eq!(store.load_calls.load(Ordering::SeqCst), 3);
    }

    #[tokio::test]
    async fn bounds_persistent_snapshot_store_failures() {
        let store = Arc::new(FlakySnapshotStore {
            load_calls: AtomicUsize::new(0),
            succeed_on_call: None,
        });
        let cache = Arc::new(ShardedL1::new(L1Ttls::uniform(Duration::from_secs(30))));
        let resolver = Resolver::new(store.clone(), cache, Duration::from_secs(30));

        let error = resolver
            .resolve(&credential("sk-persistent-store"))
            .await
            .expect_err("persistent store failures must remain unavailable");

        assert_eq!(error, ResolveError::StoreUnavailable);
        assert_eq!(
            store.load_calls.load(Ordering::SeqCst),
            SNAPSHOT_STORE_ATTEMPTS
        );
    }

    #[tokio::test]
    async fn does_not_retry_a_missing_snapshot() {
        let store = Arc::new(MissingSnapshotStore {
            load_calls: AtomicUsize::new(0),
        });
        let cache = Arc::new(ShardedL1::new(L1Ttls::uniform(Duration::from_secs(30))));
        let resolver = Resolver::new(store.clone(), cache, Duration::from_secs(30));

        let error = resolver
            .resolve(&credential("sk-missing-snapshot"))
            .await
            .expect_err("a missing snapshot must remain unavailable");

        assert_eq!(error, ResolveError::StoreUnavailable);
        assert_eq!(store.load_calls.load(Ordering::SeqCst), 1);
    }

    #[tokio::test]
    async fn returns_fresh_snapshot_when_invalidation_watermark_rejects_l1_population() {
        let store = Arc::new(Store {
            id: Some(7),
            hydrated: None,
            workspace_runtime: None,
            hydrate_calls: AtomicUsize::new(0),
        });
        let cache = Arc::new(ShardedL1::new(L1Ttls::uniform(Duration::from_secs(30))));
        cache.invalidate_apikey(7, 1);
        let resolver = Resolver::new(store, cache.clone(), Duration::from_secs(30));

        let resolved = resolver
            .resolve(&credential("sk-after-invalidation"))
            .await
            .expect("a fresh Redis snapshot remains valid for this request");

        assert_eq!(resolved.apikey_id, 7);
        assert!(cache.get_snapshot(7).is_none());
    }

    #[tokio::test]
    async fn returns_fresh_workspace_runtime_when_invalidation_rejects_l1_population() {
        let store = Arc::new(Store {
            id: None,
            hydrated: None,
            workspace_runtime: Some(WorkspaceRuntimeWire {
                quota_probe_enabled: true,
                generation: 2,
            }),
            hydrate_calls: AtomicUsize::new(0),
        });
        let cache = Arc::new(ShardedL1::new(L1Ttls::uniform(Duration::from_secs(30))));
        cache.invalidate_workspace_runtime("workspace", 2);
        let resolver = Resolver::new(store, cache.clone(), Duration::from_secs(30));

        let runtime = resolver
            .workspace_runtime("workspace")
            .await
            .expect("a fresh Redis runtime remains valid for this request")
            .expect("workspace runtime");

        assert!(runtime.quota_probe_enabled);
        assert_eq!(runtime.generation, 2);
        assert!(cache.get_workspace_runtime("workspace").is_none());
    }

    #[tokio::test]
    async fn claims_hydrate_before_await_and_enforces_cooldown() {
        let store = Arc::new(Store {
            id: None,
            hydrated: Some(9),
            workspace_runtime: None,
            hydrate_calls: AtomicUsize::new(0),
        });
        let cache = Arc::new(ShardedL1::new(L1Ttls::uniform(Duration::from_secs(30))));
        let now = Arc::new(Instant::now());
        let clock: Arc<Clock> = {
            let now = now.clone();
            Arc::new(move || *now)
        };
        let resolver = Resolver::with_clock(store.clone(), cache, Duration::from_secs(30), clock);
        let credential = credential("sk-hydrate");
        let key_hash = credential.sha256();
        assert_eq!(resolver.hydrate(key_hash).await.expect("hydrated"), 9);
        let error = resolver.hydrate(key_hash).await.expect_err("cooldown");
        assert_eq!(error, ResolveError::HydrateCoolingDown);
        assert_eq!(store.hydrate_calls.load(Ordering::SeqCst), 1);
    }

    fn credential(value: &str) -> Credential {
        let mut headers = hyper::HeaderMap::new();
        headers.insert("authorization", format!("Bearer {value}").parse().unwrap());
        Credential::extract(&headers, "/v1/chat/completions", None).unwrap()
    }

    fn snapshot(apikey_id: i64) -> ApiKeySnapshotWire {
        ApiKeySnapshotWire {
            apikey_id,
            config: ApiKeyConfigWire {
                workspace_supply_enabled: false,
                status: "active".into(),
                workspace_id: "workspace".into(),
                member_id: String::new(),
                balance_positive: true,
                user_id: String::new(),
                api_key_id: apikey_id.to_string(),
                upstream_base_url: "https://provider.example".into(),
                upstream_api_key: "provider-key".into(),
                authorized_models: vec![],
                authorized_models_present: false,
                allowed_models: vec![],
                fallback_mode: None,
                fallback_chains: None,
                fallback_models: vec![],
                routing_policy_id: String::new(),
                routing_policy_name: String::new(),
                routing_policy_version: 0,
                model_protocols: Default::default(),
                model_web_search_adapters: Default::default(),
                max_output_tokens: 0,
                rate_limit_contract_version: 2,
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
                spend_projection_version: 0,
                generation: 1,
            },
            spend: SpendWire::default(),
        }
    }
}
