//! Sharded, generation-fenced L1 identity cache.

use std::collections::{HashMap, HashSet};
use std::sync::Arc;
use std::time::{Duration, Instant};

use parking_lot::Mutex;

use super::snapshot::{ApiKeyId, ApiKeySnapshot, Generation, WorkspaceRuntime};

const DEFAULT_SHARDS: usize = 32;

type Clock = dyn Fn() -> Instant + Send + Sync;

/// Cache TTLs.  A disabled TTL (zero) is a valid explicit configuration for
/// tests and causes every get to miss rather than retaining stale state.
#[derive(Clone, Copy, Debug, Eq, PartialEq)]
pub(crate) struct L1Ttls {
    pub snapshot: Duration,
    pub hash_to_id: Duration,
    pub workspace_runtime: Duration,
}

impl L1Ttls {
    pub(crate) fn uniform(ttl: Duration) -> Self {
        Self {
            snapshot: ttl,
            hash_to_id: ttl,
            workspace_runtime: ttl,
        }
    }
}

/// A thread-safe cache whose API-key state is striped by ID.  Workspace
/// metadata is kept separately so one projection activation can invalidate all
/// relevant keys through its reverse index without scanning every shard.
pub(crate) struct ShardedL1 {
    shards: Box<[Mutex<ApiKeyShard>]>,
    hash_shards: Box<[Mutex<HashShard>]>,
    workspace: Mutex<WorkspaceState>,
    ttls: L1Ttls,
    now: Arc<Clock>,
}

struct ApiKeyShard {
    snapshots: HashMap<ApiKeyId, SnapshotEntry>,
    invalidated_through: HashMap<ApiKeyId, Generation>,
}

#[derive(Clone)]
struct SnapshotEntry {
    snapshot: ApiKeySnapshot,
    expires_at: Instant,
}

struct HashShard {
    entries: HashMap<[u8; 32], HashEntry>,
}

#[derive(Clone, Copy)]
struct HashEntry {
    apikey_id: ApiKeyId,
    expires_at: Instant,
}

struct WorkspaceState {
    /// The projection watermark precedes eviction.  A stale read that started
    /// before an activation cannot repopulate L1 after this has advanced.
    projection_invalidated_through: HashMap<String, Generation>,
    runtime_invalidated_through: HashMap<String, Generation>,
    runtime: HashMap<String, RuntimeEntry>,
    /// Only live snapshot IDs are retained; removal on TTL and eviction keeps
    /// the reverse index bounded by the cache's actual contents.
    apikeys_by_workspace: HashMap<String, HashSet<ApiKeyId>>,
}

#[derive(Clone)]
struct RuntimeEntry {
    value: WorkspaceRuntime,
    expires_at: Instant,
}

impl ShardedL1 {
    pub(crate) fn new(ttls: L1Ttls) -> Self {
        Self::with_shards_and_clock(DEFAULT_SHARDS, ttls, Arc::new(Instant::now))
    }

    #[cfg(test)]
    fn with_clock(ttls: L1Ttls, now: Arc<Clock>) -> Self {
        Self::with_shards_and_clock(4, ttls, now)
    }

    fn with_shards_and_clock(shard_count: usize, ttls: L1Ttls, now: Arc<Clock>) -> Self {
        assert!(shard_count > 0, "L1 requires at least one shard");
        Self {
            shards: (0..shard_count)
                .map(|_| {
                    Mutex::new(ApiKeyShard {
                        snapshots: HashMap::new(),
                        invalidated_through: HashMap::new(),
                    })
                })
                .collect(),
            hash_shards: (0..shard_count)
                .map(|_| {
                    Mutex::new(HashShard {
                        entries: HashMap::new(),
                    })
                })
                .collect(),
            workspace: Mutex::new(WorkspaceState {
                projection_invalidated_through: HashMap::new(),
                runtime_invalidated_through: HashMap::new(),
                runtime: HashMap::new(),
                apikeys_by_workspace: HashMap::new(),
            }),
            ttls,
            now,
        }
    }

    /// Returns the independently cached `sha256(key) -> apikey_id` lookup.
    pub(crate) fn get_apikey_id(&self, key_hash: &[u8; 32]) -> Option<ApiKeyId> {
        if self.ttls.hash_to_id.is_zero() {
            return None;
        }
        let now = self.now();
        let shard_index = self.hash_shard_index(key_hash);
        let entry = self.hash_shards[shard_index]
            .lock()
            .entries
            .get(key_hash)
            .copied();
        match entry {
            Some(entry) if now < entry.expires_at => Some(entry.apikey_id),
            Some(entry) => {
                let mut shard = self.hash_shards[shard_index].lock();
                if shard.entries.get(key_hash).is_some_and(|current| {
                    current.expires_at == entry.expires_at && now >= current.expires_at
                }) {
                    shard.entries.remove(key_hash);
                }
                None
            }
            None => None,
        }
    }

    pub(crate) fn set_apikey_id(&self, key_hash: [u8; 32], apikey_id: ApiKeyId) {
        if self.ttls.hash_to_id.is_zero() || apikey_id <= 0 {
            return;
        }
        let expires_at = self.now() + self.ttls.hash_to_id;
        self.hash_shards[self.hash_shard_index(&key_hash)]
            .lock()
            .entries
            .insert(
                key_hash,
                HashEntry {
                    apikey_id,
                    expires_at,
                },
            );
    }

    pub(crate) fn get_snapshot(&self, apikey_id: ApiKeyId) -> Option<ApiKeySnapshot> {
        if self.ttls.snapshot.is_zero() || apikey_id <= 0 {
            return None;
        }
        let shard_index = self.snapshot_shard_index(apikey_id);
        let entry = self.shards[shard_index]
            .lock()
            .snapshots
            .get(&apikey_id)
            .cloned();
        match entry {
            Some(entry) if self.now() < entry.expires_at => Some(entry.snapshot),
            Some(entry) => {
                self.remove_expired_snapshot(
                    apikey_id,
                    &entry.snapshot.config.workspace_id,
                    entry.expires_at,
                );
                None
            }
            None => None,
        }
    }

    /// Caches a trusted snapshot unless a newer API-key or Workspace
    /// invalidation has already advanced its watermark.
    pub(crate) fn set_snapshot(&self, snapshot: ApiKeySnapshot) -> bool {
        if self.ttls.snapshot.is_zero() || snapshot.apikey_id <= 0 {
            return false;
        }
        let apikey_id = snapshot.apikey_id;
        let workspace_id = snapshot.config.workspace_id.clone();
        let generation = snapshot.config.generation;
        let projection = snapshot.config.spend_projection_version;
        let shard_index = self.snapshot_shard_index(apikey_id);
        let expires_at = self.now() + self.ttls.snapshot;

        // This order is global Workspace state -> one stripe everywhere.  It
        // makes watermark advancement and late snapshot population linearizable.
        let mut workspaces = self.workspace.lock();
        if workspaces
            .projection_invalidated_through
            .get(&workspace_id)
            .is_some_and(|watermark| projection < *watermark)
        {
            return false;
        }
        let mut shard = self.shards[shard_index].lock();
        if shard
            .invalidated_through
            .get(&apikey_id)
            .is_some_and(|watermark| generation <= *watermark)
        {
            return false;
        }
        if let Some(previous) = shard.snapshots.insert(
            apikey_id,
            SnapshotEntry {
                snapshot,
                expires_at,
            },
        ) && previous.snapshot.config.workspace_id != workspace_id
        {
            remove_workspace_member(
                &mut workspaces.apikeys_by_workspace,
                &previous.snapshot.config.workspace_id,
                apikey_id,
            );
        }
        workspaces
            .apikeys_by_workspace
            .entry(workspace_id)
            .or_default()
            .insert(apikey_id);
        true
    }

    /// Advances the API-key watermark before eviction, preventing a stale
    /// in-flight load from reviving the removed snapshot.
    pub(crate) fn invalidate_apikey(&self, apikey_id: ApiKeyId, generation: Generation) {
        if apikey_id <= 0 {
            return;
        }
        let shard_index = self.snapshot_shard_index(apikey_id);
        let mut workspaces = self.workspace.lock();
        let mut shard = self.shards[shard_index].lock();
        if generation > 0 {
            let watermark = shard.invalidated_through.entry(apikey_id).or_default();
            *watermark = (*watermark).max(generation);
        }
        if let Some(entry) = shard.snapshots.remove(&apikey_id) {
            remove_workspace_member(
                &mut workspaces.apikeys_by_workspace,
                &entry.snapshot.config.workspace_id,
                apikey_id,
            );
        }
        drop(shard);
        drop(workspaces);
        // by_hash has an independent TTL, but proactively clearing stale IDs
        // makes a revoked API key fail closed without waiting for it.
        for hash_shard in &self.hash_shards {
            hash_shard
                .lock()
                .entries
                .retain(|_, entry| entry.apikey_id != apikey_id);
        }
    }

    /// Atomically records a Workspace projection activation and evicts all of
    /// its cached API-key snapshots through the reverse index.
    pub(crate) fn invalidate_workspace_projection(
        &self,
        workspace_id: &str,
        generation: Generation,
    ) {
        if workspace_id.is_empty() || generation <= 0 {
            return;
        }
        let mut workspaces = self.workspace.lock();
        let watermark = workspaces
            .projection_invalidated_through
            .entry(workspace_id.to_owned())
            .or_default();
        *watermark = (*watermark).max(generation);

        // The watermark is now visible while the same lock prevents a new Set
        // from entering until all pre-existing reverse-index members are gone.
        let apikey_ids = workspaces
            .apikeys_by_workspace
            .remove(workspace_id)
            .unwrap_or_default();
        for apikey_id in apikey_ids {
            let mut shard = self.shards[self.snapshot_shard_index(apikey_id)].lock();
            if shard
                .snapshots
                .get(&apikey_id)
                .is_some_and(|entry| entry.snapshot.config.workspace_id == workspace_id)
            {
                shard.snapshots.remove(&apikey_id);
            }
        }
    }

    pub(crate) fn get_workspace_runtime(&self, workspace_id: &str) -> Option<WorkspaceRuntime> {
        if self.ttls.workspace_runtime.is_zero() || workspace_id.is_empty() {
            return None;
        }
        let now = self.now();
        let entry = self.workspace.lock().runtime.get(workspace_id).cloned();
        match entry {
            Some(entry) if now < entry.expires_at => Some(entry.value),
            Some(entry) => {
                let mut workspaces = self.workspace.lock();
                if workspaces.runtime.get(workspace_id).is_some_and(|current| {
                    current.expires_at == entry.expires_at && now >= current.expires_at
                }) {
                    workspaces.runtime.remove(workspace_id);
                }
                None
            }
            None => None,
        }
    }

    pub(crate) fn set_workspace_runtime(
        &self,
        workspace_id: impl Into<String>,
        value: WorkspaceRuntime,
    ) -> bool {
        if self.ttls.workspace_runtime.is_zero() || value.generation <= 0 {
            return false;
        }
        let workspace_id = workspace_id.into();
        if workspace_id.is_empty() {
            return false;
        }
        let mut workspaces = self.workspace.lock();
        if workspaces
            .runtime_invalidated_through
            .get(&workspace_id)
            .is_some_and(|watermark| value.generation <= *watermark)
        {
            return false;
        }
        workspaces.runtime.insert(
            workspace_id,
            RuntimeEntry {
                value,
                expires_at: self.now() + self.ttls.workspace_runtime,
            },
        );
        true
    }

    /// Advances the runtime-generation fence before dropping the opt-in
    /// Workspace projection, so an older read cannot re-enable diagnostics.
    pub(crate) fn invalidate_workspace_runtime(&self, workspace_id: &str, generation: Generation) {
        if workspace_id.is_empty() || generation <= 0 {
            return;
        }
        let mut workspaces = self.workspace.lock();
        let watermark = workspaces
            .runtime_invalidated_through
            .entry(workspace_id.to_owned())
            .or_default();
        *watermark = (*watermark).max(generation);
        workspaces.runtime.remove(workspace_id);
    }

    #[cfg(test)]
    fn snapshot_len(&self) -> usize {
        self.shards
            .iter()
            .map(|shard| shard.lock().snapshots.len())
            .sum()
    }

    fn remove_expired_snapshot(
        &self,
        apikey_id: ApiKeyId,
        workspace_id: &str,
        expires_at: Instant,
    ) {
        let mut workspaces = self.workspace.lock();
        let mut shard = self.shards[self.snapshot_shard_index(apikey_id)].lock();
        if shard
            .snapshots
            .get(&apikey_id)
            .is_some_and(|entry| entry.expires_at == expires_at && self.now() >= entry.expires_at)
        {
            shard.snapshots.remove(&apikey_id);
            remove_workspace_member(
                &mut workspaces.apikeys_by_workspace,
                workspace_id,
                apikey_id,
            );
        }
    }

    fn snapshot_shard_index(&self, apikey_id: ApiKeyId) -> usize {
        (apikey_id as u64 as usize) % self.shards.len()
    }

    fn hash_shard_index(&self, key_hash: &[u8; 32]) -> usize {
        let mut value = 0usize;
        for byte in key_hash.iter().take(std::mem::size_of::<usize>()) {
            value = value.rotate_left(5) ^ usize::from(*byte);
        }
        value % self.hash_shards.len()
    }

    fn now(&self) -> Instant {
        (self.now)()
    }
}

fn remove_workspace_member(
    index: &mut HashMap<String, HashSet<ApiKeyId>>,
    workspace_id: &str,
    apikey_id: ApiKeyId,
) {
    let empty = if let Some(ids) = index.get_mut(workspace_id) {
        ids.remove(&apikey_id);
        ids.is_empty()
    } else {
        false
    };
    if empty {
        index.remove(workspace_id);
    }
}

#[cfg(test)]
mod tests {
    use std::sync::atomic::{AtomicU64, Ordering};

    use super::*;
    use crate::identity::snapshot::valid_snapshot;

    fn cache() -> ShardedL1 {
        ShardedL1::new(L1Ttls::uniform(Duration::from_secs(60)))
    }

    #[test]
    fn apikey_invalidation_advances_watermark_before_late_set() {
        let cache = cache();
        cache.invalidate_apikey(42, 8);
        assert!(!cache.set_snapshot(valid_snapshot(42, "workspace-7", 7, 1)));
        assert!(cache.get_snapshot(42).is_none());

        assert!(cache.set_snapshot(valid_snapshot(42, "workspace-7", 9, 1)));
        assert_eq!(
            cache
                .get_snapshot(42)
                .expect("new snapshot")
                .config
                .generation,
            9
        );
    }

    #[test]
    fn workspace_projection_eviction_uses_reverse_index_and_fences_late_loads() {
        let cache = cache();
        assert!(cache.set_snapshot(valid_snapshot(41, "workspace-7", 1, 1)));
        assert!(cache.set_snapshot(valid_snapshot(42, "workspace-7", 1, 1)));
        assert!(cache.set_snapshot(valid_snapshot(99, "workspace-else", 1, 1)));

        cache.invalidate_workspace_projection("workspace-7", 2);
        assert_eq!(cache.snapshot_len(), 1, "only another Workspace remains");
        assert!(cache.get_snapshot(41).is_none());
        assert!(cache.get_snapshot(42).is_none());
        assert!(cache.get_snapshot(99).is_some());
        assert!(!cache.set_snapshot(valid_snapshot(41, "workspace-7", 2, 1)));
        assert!(cache.set_snapshot(valid_snapshot(41, "workspace-7", 2, 2)));
    }

    #[test]
    fn workspace_runtime_generation_fence_rejects_late_old_set() {
        let cache = cache();
        cache.invalidate_workspace_runtime("workspace-7", 2);
        assert!(!cache.set_workspace_runtime(
            "workspace-7",
            WorkspaceRuntime {
                quota_probe_enabled: true,
                generation: 1,
            },
        ));
        assert!(cache.get_workspace_runtime("workspace-7").is_none());
        assert!(cache.set_workspace_runtime(
            "workspace-7",
            WorkspaceRuntime {
                quota_probe_enabled: true,
                generation: 3,
            },
        ));
        assert_eq!(
            cache.get_workspace_runtime("workspace-7"),
            Some(WorkspaceRuntime {
                quota_probe_enabled: true,
                generation: 3,
            })
        );
    }

    #[test]
    fn hash_to_id_has_its_own_ttl() {
        let tick = Arc::new(AtomicU64::new(0));
        let start = Instant::now();
        let clock_tick = Arc::clone(&tick);
        let cache = ShardedL1::with_clock(
            L1Ttls {
                snapshot: Duration::from_secs(60),
                hash_to_id: Duration::from_secs(1),
                workspace_runtime: Duration::from_secs(60),
            },
            Arc::new(move || start + Duration::from_secs(clock_tick.load(Ordering::Relaxed))),
        );
        let hash = [7; 32];
        cache.set_apikey_id(hash, 42);
        assert_eq!(cache.get_apikey_id(&hash), Some(42));
        tick.store(1, Ordering::Relaxed);
        assert_eq!(cache.get_apikey_id(&hash), None);
    }

    #[test]
    fn apikey_invalidation_removes_hash_binding() {
        let cache = cache();
        let hash = [7; 32];
        cache.set_apikey_id(hash, 42);
        cache.invalidate_apikey(42, 3);
        assert_eq!(cache.get_apikey_id(&hash), None);
    }
}
