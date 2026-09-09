package biz

import "context"

// APIKeyCacheWriter is the biz-facing port for the Redis-first v1 gateway
// contract (Discussion #36). Data-layer implementations (internal/data)
// hydrate the join set and call the low-level Redis writer under the hood.
// All methods are fire-and-forget from biz's perspective: transient Redis
// failures do NOT bubble up (gateway will re-hydrate on cache miss).
type APIKeyCacheWriter interface {
	// OnAPIKeyChange rebuilds one apikey's :cfg after any lifecycle mutation
	// (create / update_limits / set_status / rotate). Idempotent.
	OnAPIKeyChange(ctx context.Context, apikeyID int64)

	// OnWorkspaceChange rebuilds every non-deleted key in the workspace.
	// Called on runtime workspace settings and workspace-scoped guards updates.
	// API-key default limit template changes do not touch existing key snapshots.
	OnWorkspaceChange(ctx context.Context, workspaceID int64)

	// RefreshWorkspace performs the same rebuild but reports failures. Routing
	// policy mutations use this strict variant so the control plane never
	// reports successful propagation while a stale winner remains in Redis.
	RefreshWorkspace(ctx context.Context, workspaceID int64) error

	// HydrateBySecretHash resolves an apikey by sha256 hash and rebuilds its
	// :cfg. Backs the POST /inner/api/v1/apikey/hydrate endpoint (gateway
	// cold-start fallback). Returns (id,true) on success, (0,false,nil) if
	// the hash is unknown.
	HydrateBySecretHash(ctx context.Context, secretHash string) (int64, bool, error)

	// DeleteByHashes removes an apikey's :cfg and by_hash pointers. Called by
	// SoftDelete after PG commit (the repo knows the current secret hash;
	// history hashes will expire naturally).
	DeleteByHashes(ctx context.Context, apikeyID int64, hashes []string)

	// HydrateAll iterates every non-deleted apikey and rewrites its :cfg —
	// used at startup to warm a cold Redis (Discussion #36 Q5). Errors on
	// individual rows are logged, not returned.
	HydrateAll(ctx context.Context) (int, error)
}
