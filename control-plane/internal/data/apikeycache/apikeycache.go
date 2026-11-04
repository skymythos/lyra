// Package apikeycache implements the Redis-first API-key config cache
// (Discussion #36 §3–§6). It is the write-side of the "gateway reads Redis,
// platform writes Redis" contract:
//
//   - rl:apikey:by_hash:{sha256(sk)}     STRING → apikey_id
//   - rl:apikey:{id}:cfg                 HASH   see CfgHash
//   - rl:apikey:{id}:spend_tz:{tz}:{day} HASH   {spent_cents,spent_version}, TTL 31d
//   - rl:apikey:{id}:spend:{YYYY-MM-DD}  HASH   legacy UTC projection during rollout
//   - apikey:invalidate                  PUBSUB {"apikey_id","generation"}
//
// Windows are ROLLING over Platform-local civil dates. PostgreSQL UTC Usage
// remains authoritative; the Redis projection is rebuilt under a timezone
// namespace when Platform timezone changes.
//
// Every :cfg write bumps `:cfg.generation` (HINCRBY) and publishes on the
// invalidate channel so gateway L1 caches flush promptly.
package apikeycache

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

// Key naming (kept in sync with tclaw-gateway internal/redisstate/types.go).
const (
	KeyByHashPrefix                       = "rl:apikey:by_hash:"
	CfgFieldGen                           = "generation"
	SpendFieldCents                       = "spent_cents"
	SpendFieldVersion                     = "spent_version"
	SpendVersionExact                     = "exact_v1"
	SpendTimezoneField                    = "spend_timezone"
	SpendProjectionVersionField           = "spend_projection_version"
	PlatformSpendTimezoneField            = "timezone"
	InvalidateChannel                     = "apikey:invalidate"
	PlatformSpendInvalidateChannel        = "platform:spend_projection:invalidate"
	DeletionGeneration              int64 = 1<<63 - 1
	GatewayRateLimitContractVersion       = 2
	GatewayRateLimitInitialVersion        = 1

	// spendTTL keeps every day bucket alive for 31 days so the rolling 30-day
	// sum always has all its inputs. 31 vs 30 gives a small clock-skew margin.
	spendTTL = 31 * 24 * time.Hour

	// RotateGraceTTL is how long a rotated-out secret hash remains valid
	// (matches biz.RotateGraceWindow).
	RotateGraceTTL      = 60 * time.Second
	clusterWriteLockTTL = 30 * time.Second
	projectionLockTTL   = 30 * time.Second
)

func keyCfg(id int64) string            { return fmt.Sprintf("rl:apikey:%d:cfg", id) }
func keyByHash(sha256Hex string) string { return KeyByHashPrefix + sha256Hex }
func KeyPlatformSpendProjection() string {
	return "rl:platform:spend_projection"
}
func keyPlatformSpendProjectionSeq() string {
	return "rl:platform:spend_projection_seq"
}

// KeySpendDay returns the legacy per-UTC-day spend key. Platform keeps this
// projection during the timezone-aware rolling upgrade for older Gateways.
func KeySpendDay(id int64, ts time.Time) string {
	return fmt.Sprintf("rl:apikey:%d:spend:%s", id, ts.UTC().Format("2006-01-02"))
}

// SpendDate resolves one instant to a Platform-local civil date.
func SpendDate(ts time.Time, timezone string) (string, error) {
	timezone = strings.TrimSpace(timezone)
	if timezone == "" || timezone == "Local" {
		return "", fmt.Errorf("invalid spend timezone %q", timezone)
	}
	loc, err := time.LoadLocation(timezone)
	if err != nil {
		return "", fmt.Errorf("invalid spend timezone %q: %w", timezone, err)
	}
	return ts.In(loc).Format("2006-01-02"), nil
}

// KeySpendDayInTimezone isolates each timezone projection so changing a
// Platform timezone cannot reuse a differently bucketed civil date.
func KeySpendDayInTimezone(id int64, ts time.Time, timezone string) (string, error) {
	day, err := SpendDate(ts, timezone)
	if err != nil {
		return "", err
	}
	return KeySpendDateInTimezone(id, day, timezone)
}

// KeySpendDateInTimezone builds a namespaced key for an already-resolved civil date.
func KeySpendDateInTimezone(id int64, day, timezone string) (string, error) {
	if _, err := time.Parse("2006-01-02", day); err != nil {
		return "", fmt.Errorf("invalid spend date %q: %w", day, err)
	}
	if _, err := SpendDate(time.Unix(0, 0), timezone); err != nil {
		return "", err
	}
	encoded := base64.RawURLEncoding.EncodeToString([]byte(strings.TrimSpace(timezone)))
	return fmt.Sprintf("rl:apikey:%d:spend_tz:%s:%s", id, encoded, day), nil
}

// CfgHash mirrors the rl:apikey:{id}:cfg HASH fields (Discussion #36 §3.3).
// generation is written by the WriteCfg call, not by the caller.
type CfgHash struct {
	Status        string // active | disabled | rotating
	WorkspaceID   string
	LyraEnabled   bool
	LyraModelsRaw string
	LyraPolicyRaw string
	// ScopeType is the owning subject kind: 'user' or 'project'. The gateway
	// ignores unknown cfg fields, so this is a self-describing additive field.
	ScopeType string
	// UserID and APIKeyID are idcodec-encoded public identifiers. UserID holds
	// the encoded owning subject: u_* for user keys, p_* for project keys. The
	// Gateway may log them; internal numeric primary keys must not be
	// substituted.
	UserID          string
	APIKeyID        string
	UpstreamBaseURL string
	UpstreamAPIKey  string
	// AuthorizedModels is the explicit Platform entitlement projection.
	// The field is always written: empty means deny all, unlike AllowedModels.
	AuthorizedModels       []string // written as CSV; empty = deny all
	SupplyEnabled          bool
	ModelWebSearchAdapters map[string]string
	AllowedModels          []string // written as CSV; empty = no routing restriction
	// FallbackMode + FallbackChains come from the routing policy bound to this
	// key. Empty mode means no active routing policy is bound.
	FallbackMode   string
	FallbackChains []FallbackChain // written as canonical JSON
	// Active routing policy identity is included for bounded route-decision
	// observability in gateway usage reports. ID is the raw decimal snowflake;
	// Platform encodes it at the external API boundary.
	RoutingPolicyID      string
	RoutingPolicyName    string
	RoutingPolicyVersion int
	// ModelMetadata contains display metadata for catalog models in the inventory.
	ModelMetadata map[string]ModelMetadata
	// ModelProtocols maps every directly allowed and fallback-only model slug to
	// its supported canonical API protocols. Gateway filters both modes against
	// the incoming request protocol.
	ModelProtocols         map[string][]string // written as JSON
	MaxOutputTokens        int                 // 0 = no override
	DayLimitCents          int64               // 0 = no limit (daily cap)
	D7LimitCents           int64               // rolling 7-day cap (seven-day cap)
	D30LimitCents          int64               // rolling 30-day cap (thirty-day cap)
	SpendTimezone          string              // IANA timezone defining spend civil-day buckets
	SpendProjectionVersion int64               // monotonic Platform projection activation version
}

type SpendProjection struct {
	Timezone string
	Version  int64
}

var nextSpendProjectionVersionLua = redis.NewScript(`
local seq = tonumber(redis.call('GET', KEYS[1]) or '0')
local active = tonumber(redis.call('HGET', KEYS[2], ARGV[1]) or '0')
local next = math.max(seq, active) + 1
redis.call('SET', KEYS[1], next)
return next
`)

func (c *Client) NextSpendProjectionVersion(ctx context.Context) (int64, error) {
	if c == nil || c.rdb == nil {
		return 0, nil
	}
	version, err := nextSpendProjectionVersionLua.Run(ctx, c.rdb,
		[]string{keyPlatformSpendProjectionSeq(), KeyPlatformSpendProjection()},
		SpendProjectionVersionField).Int64()
	if err != nil {
		return 0, fmt.Errorf("allocate platform spend projection version: %w", err)
	}
	return version, nil
}

var activateSpendProjectionLua = redis.NewScript(`
local current = tonumber(redis.call('HGET', KEYS[1], ARGV[1]) or '0')
local requested = tonumber(ARGV[3])
if current >= requested then
  return 0
end
redis.call('HSET', KEYS[1], ARGV[1], ARGV[3], ARGV[2], ARGV[4])
redis.call('PUBLISH', ARGV[5], ARGV[6])
return 1
`)

func (c *Client) ActivateSpendProjection(ctx context.Context, projection SpendProjection) error {
	if c == nil || c.rdb == nil {
		return nil
	}
	if _, err := SpendDate(time.Unix(0, 0), projection.Timezone); err != nil {
		return err
	}
	payload, _ := json.Marshal(map[string]string{
		"spend_projection_version": strconv.FormatInt(projection.Version, 10),
	})
	activated, err := activateSpendProjectionLua.Run(ctx, c.rdb, []string{KeyPlatformSpendProjection()},
		SpendProjectionVersionField, PlatformSpendTimezoneField, strconv.FormatInt(projection.Version, 10), projection.Timezone,
		PlatformSpendInvalidateChannel, string(payload)).Int64()
	if err != nil {
		return fmt.Errorf("activate platform spend projection: %w", err)
	}
	if activated != 1 {
		return fmt.Errorf("platform spend projection version %d is stale", projection.Version)
	}
	return nil
}

func (c *Client) LoadSpendProjection(ctx context.Context) (SpendProjection, bool, error) {
	if c == nil || c.rdb == nil {
		return SpendProjection{}, false, nil
	}
	values, err := c.rdb.HGetAll(ctx, KeyPlatformSpendProjection()).Result()
	if err != nil {
		return SpendProjection{}, false, err
	}
	if len(values) == 0 {
		return SpendProjection{}, false, nil
	}
	version, err := strconv.ParseInt(values[SpendProjectionVersionField], 10, 64)
	if err != nil || version <= 0 {
		return SpendProjection{}, false, fmt.Errorf("invalid platform spend projection version")
	}
	projection := SpendProjection{Timezone: values[PlatformSpendTimezoneField], Version: version}
	if _, err := SpendDate(time.Unix(0, 0), projection.Timezone); err != nil {
		return SpendProjection{}, false, err
	}
	return projection, true, nil
}

type FallbackChain struct {
	PrimaryModel   string   `json:"primary_model"`
	FallbackModels []string `json:"fallback_models"`
}

// Client is the Redis writer for the v1 gateway contract.
type Client struct {
	rdb       redis.UniversalClient
	log       *log.Helper
	isCluster bool
}

// NewClient constructs the apikey Redis writer.
func NewClient(rdb redis.UniversalClient, logger log.Logger) *Client {
	_, isCluster := rdb.(*redis.ClusterClient)
	return &Client{rdb: rdb, log: log.NewHelper(logger), isCluster: isCluster}
}

// invalidatePayload is the Pub/Sub JSON body.
type invalidatePayload struct {
	APIKeyID   string `json:"apikey_id"`
	Generation string `json:"generation"`
}

// WriteCfg upserts one apikey's :cfg HASH, points its currentHash to the
// apikey_id, bumps generation, and publishes an invalidate. Best-effort: all
// operations use a pipeline; failures are returned as a single error.
//
// currentHash is the sha256 of the apikey's ACTIVE secret. graceHashes carries
// previous hashes still within their rotation grace window (each entry keeps
// the by_hash pointer alive for `RotateGraceTTL` from now).
func (c *Client) WriteCfg(ctx context.Context, apikeyID int64, cfg CfgHash, currentHash string, graceHashes []string) (int64, error) {
	return c.writeCfg(ctx, apikeyID, cfg, currentHash, graceHashes, nil)
}

// WriteCfgReplacingHashes writes the current config while retiring hashes
// that must never receive a rotation grace window. The deletes and new cfg
// become visible in the same Redis transaction, so a reactivated key cannot
// make its pre-removal secret valid again.
func (c *Client) WriteCfgReplacingHashes(ctx context.Context, apikeyID int64, cfg CfgHash, currentHash string, graceHashes, retiredHashes []string) (int64, error) {
	return c.writeCfg(ctx, apikeyID, cfg, currentHash, graceHashes, retiredHashes)
}

func (c *Client) writeCfg(ctx context.Context, apikeyID int64, cfg CfgHash, currentHash string, graceHashes, retiredHashes []string) (int64, error) {
	if c == nil || c.rdb == nil {
		return 0, nil
	}
	if cfg.ModelMetadata == nil {
		cfg.ModelMetadata = map[string]ModelMetadata{}
	}
	if _, err := json.Marshal(cfg.ModelMetadata); err != nil {
		return 0, fmt.Errorf("marshal model metadata: %w", err)
	}
	if c.isCluster {
		return c.writeCfgCluster(ctx, apikeyID, cfg, currentHash, graceHashes, retiredHashes)
	}
	var gen int64
	for attempt := 0; attempt < 5; attempt++ {
		err := c.rdb.Watch(ctx, func(tx *redis.Tx) error {
			fields := cfgToHashFields(cfg)
			existingSpendVersion, err := tx.HGet(ctx, keyCfg(apikeyID), SpendProjectionVersionField).Int64()
			if err != nil && err != redis.Nil {
				return err
			}
			if cfg.SpendProjectionVersion < existingSpendVersion {
				delete(fields, SpendTimezoneField)
				delete(fields, SpendProjectionVersionField)
			}
			retiredSet := make(map[string]struct{}, len(retiredHashes))
			var genCmd *redis.IntCmd
			_, err = tx.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
				for _, h := range retiredHashes {
					if h == "" || h == currentHash {
						continue
					}
					retiredSet[h] = struct{}{}
					pipe.Del(ctx, keyByHash(h))
				}
				pipe.HSet(ctx, keyCfg(apikeyID), fields)
				genCmd = pipe.HIncrBy(ctx, keyCfg(apikeyID), CfgFieldGen, 1)
				if currentHash != "" {
					pipe.Set(ctx, keyByHash(currentHash), apikeyID, 0)
				}
				for _, h := range graceHashes {
					if h == "" || h == currentHash {
						continue
					}
					if _, retired := retiredSet[h]; retired {
						continue
					}
					pipe.Set(ctx, keyByHash(h), apikeyID, RotateGraceTTL)
				}
				return nil
			})
			if err != nil {
				return err
			}
			if genCmd == nil {
				return errors.New("write cfg: generation command missing")
			}
			gen = genCmd.Val()
			return nil
		}, keyCfg(apikeyID))
		if err == redis.TxFailedErr {
			continue
		}
		if err != nil {
			return 0, fmt.Errorf("write cfg: %w", err)
		}
		if err := c.publish(ctx, apikeyID, gen); err != nil {
			return gen, err
		}
		return gen, nil
	}
	return 0, fmt.Errorf("write cfg: concurrent update retries exhausted")
}

// writeCfgCluster preserves the cfg-key WATCH fence while splitting hash
// pointers into cluster-routable commands. Cross-slot atomicity is impossible
// with the legacy by_hash schema, so ordering is fail-closed: retired pointers
// disappear first, cfg is fenced next, and new pointers become visible last.
func (c *Client) writeCfgCluster(ctx context.Context, apikeyID int64, cfg CfgHash, currentHash string, graceHashes, retiredHashes []string) (int64, error) {
	unlock, err := c.acquireClusterWriteLock(ctx, apikeyID)
	if err != nil {
		return 0, err
	}
	defer unlock()

	retiredSet := make(map[string]struct{}, len(retiredHashes))
	retirePipe := c.rdb.Pipeline()
	for _, hash := range retiredHashes {
		if hash == "" || hash == currentHash {
			continue
		}
		retiredSet[hash] = struct{}{}
		retirePipe.Del(ctx, keyByHash(hash))
	}
	if _, err := retirePipe.Exec(ctx); err != nil {
		return 0, fmt.Errorf("retire cfg hashes: %w", err)
	}

	var generation int64
	for attempt := 0; attempt < 5; attempt++ {
		err := c.rdb.Watch(ctx, func(tx *redis.Tx) error {
			fields := cfgToHashFields(cfg)
			existingSpendVersion, err := tx.HGet(ctx, keyCfg(apikeyID), SpendProjectionVersionField).Int64()
			if err != nil && err != redis.Nil {
				return err
			}
			if cfg.SpendProjectionVersion < existingSpendVersion {
				delete(fields, SpendTimezoneField)
				delete(fields, SpendProjectionVersionField)
			}
			var generationCmd *redis.IntCmd
			_, err = tx.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
				pipe.HSet(ctx, keyCfg(apikeyID), fields)
				generationCmd = pipe.HIncrBy(ctx, keyCfg(apikeyID), CfgFieldGen, 1)
				return nil
			})
			if err != nil {
				return err
			}
			generation = generationCmd.Val()
			return nil
		}, keyCfg(apikeyID))
		if err == redis.TxFailedErr {
			continue
		}
		if err != nil {
			return 0, fmt.Errorf("write cfg: %w", err)
		}

		pointerPipe := c.rdb.Pipeline()
		if currentHash != "" {
			pointerPipe.Set(ctx, keyByHash(currentHash), apikeyID, 0)
		}
		for _, hash := range graceHashes {
			if hash == "" || hash == currentHash {
				continue
			}
			if _, retired := retiredSet[hash]; retired {
				continue
			}
			pointerPipe.Set(ctx, keyByHash(hash), apikeyID, RotateGraceTTL)
		}
		if _, err := pointerPipe.Exec(ctx); err != nil {
			return 0, fmt.Errorf("write cfg hash pointers: %w", err)
		}
		if err := c.publish(ctx, apikeyID, generation); err != nil {
			return generation, err
		}
		return generation, nil
	}
	return 0, fmt.Errorf("write cfg: concurrent update retries exhausted")
}

// SetGraceHash keeps an old secret hash pointing to apikey_id for
// RotateGraceTTL (Discussion #36 Q3). Used after rotate so in-flight clients
// still authenticate for a bit.
func (c *Client) SetGraceHash(ctx context.Context, oldHash string, apikeyID int64) error {
	if c == nil || c.rdb == nil || oldHash == "" {
		return nil
	}
	return c.rdb.Set(ctx, keyByHash(oldHash), apikeyID, RotateGraceTTL).Err()
}

// Delete removes an apikey's :cfg + every :by_hash pointer, then publishes.
func (c *Client) Delete(ctx context.Context, apikeyID int64, hashes []string) error {
	if c == nil || c.rdb == nil {
		return nil
	}
	if !c.isCluster {
		pipe := c.rdb.TxPipeline()
		pipe.Del(ctx, keyCfg(apikeyID))
		for _, hash := range hashes {
			if hash != "" {
				pipe.Del(ctx, keyByHash(hash))
			}
		}
		if _, err := pipe.Exec(ctx); err != nil {
			return fmt.Errorf("delete cfg: %w", err)
		}
		return c.publish(ctx, apikeyID, DeletionGeneration)
	}
	unlock, err := c.acquireClusterWriteLock(ctx, apikeyID)
	if err != nil {
		return err
	}
	defer unlock()
	pipe := c.rdb.Pipeline()
	for _, h := range hashes {
		if h == "" {
			continue
		}
		pipe.Del(ctx, keyByHash(h))
	}
	if _, err := pipe.Exec(ctx); err != nil {
		return fmt.Errorf("delete cfg: %w", err)
	}
	if err := c.rdb.Del(ctx, keyCfg(apikeyID)).Err(); err != nil {
		return fmt.Errorf("delete cfg: %w", err)
	}
	return c.publish(ctx, apikeyID, DeletionGeneration)
}

var releaseClusterWriteLockScript = redis.NewScript(`
if redis.call('GET', KEYS[1]) == ARGV[1] then
  return redis.call('DEL', KEYS[1])
end
return 0
`)

var renewProjectionLockScript = redis.NewScript(`
if redis.call('GET', KEYS[1]) == ARGV[1] then
  return redis.call('PEXPIRE', KEYS[1], ARGV[2])
end
return 0
`)

func clusterWriteLockKey(apikeyID int64) string {
	return fmt.Sprintf("rl:apikey:%d:write_lock", apikeyID)
}

func projectionLockKey(apikeyID int64) string {
	return fmt.Sprintf("rl:apikey:%d:projection_lock", apikeyID)
}

func platformProjectionLockKey() string {
	return "rl:platform:projection_lock"
}

// WithProjectionLock serializes the complete PostgreSQL read -> Redis publish
// sequence for one API key across Platform replicas. Redis WATCH by itself
// cannot detect that a caller built cfg from an older database snapshot.
func (c *Client) WithProjectionLock(ctx context.Context, apikeyID int64, fn func(context.Context) error) error {
	return c.withNamedProjectionLock(ctx, projectionLockKey(apikeyID), fn)
}

// WithPlatformProjectionLock applies the same stale-read fence to the single
// Platform runtime snapshot.
func (c *Client) WithPlatformProjectionLock(ctx context.Context, fn func(context.Context) error) error {
	return c.withNamedProjectionLock(ctx, platformProjectionLockKey(), fn)
}

func (c *Client) withNamedProjectionLock(ctx context.Context, lockKey string, fn func(context.Context) error) error {
	if c == nil || c.rdb == nil || fn == nil {
		return nil
	}
	token := uuid.NewString()
	for {
		acquired, err := c.rdb.SetNX(ctx, lockKey, token, projectionLockTTL).Result()
		if err != nil {
			return fmt.Errorf("acquire projection lock: %w", err)
		}
		if acquired {
			break
		}
		timer := time.NewTimer(10 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return fmt.Errorf("acquire projection lock: %w", ctx.Err())
		case <-timer.C:
		}
	}

	lockCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stopRenew := make(chan struct{})
	renewDone := make(chan error, 1)
	go func() {
		ticker := time.NewTicker(projectionLockTTL / 3)
		defer ticker.Stop()
		for {
			select {
			case <-stopRenew:
				renewDone <- nil
				return
			case <-ticker.C:
				renewed, err := renewProjectionLockScript.Run(lockCtx, c.rdb, []string{lockKey}, token, projectionLockTTL.Milliseconds()).Int64()
				if err != nil || renewed != 1 {
					cancel()
					if err == nil {
						err = errors.New("projection lock ownership lost")
					}
					renewDone <- err
					return
				}
			}
		}
	}()

	callbackErr := fn(lockCtx)
	close(stopRenew)
	renewErr := <-renewDone
	releaseCtx, releaseCancel := context.WithTimeout(context.Background(), time.Second)
	releaseErr := releaseClusterWriteLockScript.Run(releaseCtx, c.rdb, []string{lockKey}, token).Err()
	releaseCancel()
	return errors.Join(callbackErr, renewErr, releaseErr)
}

func (c *Client) acquireClusterWriteLock(ctx context.Context, apikeyID int64) (func(), error) {
	lockKey := clusterWriteLockKey(apikeyID)
	token := uuid.NewString()
	for {
		acquired, err := c.rdb.SetNX(ctx, lockKey, token, clusterWriteLockTTL).Result()
		if err != nil {
			return nil, fmt.Errorf("acquire cfg write lock: %w", err)
		}
		if acquired {
			return func() {
				releaseCtx, cancel := context.WithTimeout(context.Background(), time.Second)
				defer cancel()
				_ = releaseClusterWriteLockScript.Run(releaseCtx, c.rdb, []string{lockKey}, token).Err()
			}, nil
		}
		timer := time.NewTimer(10 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, fmt.Errorf("acquire cfg write lock: %w", ctx.Err())
		case <-timer.C:
		}
	}
}

// IncrSpend HINCRBYs today's spend counter. Gateway reads the rolling buckets
// and applies configured spend limits on every request; spend accounting must
// never overwrite the API Key lifecycle status.
func (c *Client) IncrSpend(ctx context.Context, apikeyID int64, deltaCents int64, ts time.Time) {
	if c == nil || c.rdb == nil || deltaCents <= 0 {
		return
	}
	dayKey := KeySpendDay(apikeyID, ts)
	pipe := c.rdb.Pipeline()
	pipe.HIncrBy(ctx, dayKey, SpendFieldCents, deltaCents)
	pipe.Expire(ctx, dayKey, spendTTL)
	if _, err := pipe.Exec(ctx); err != nil {
		c.log.Warnw("msg", "apikeycache: incr spend pipeline failed", "err", err, "apikey_id", apikeyID)
	}
}

// IncrSpendInTimezone dual-writes the legacy UTC bucket and the authoritative
// Platform-timezone bucket while old and new Gateways coexist.
func (c *Client) IncrSpendInTimezone(ctx context.Context, apikeyID int64, deltaCents int64, ts time.Time, timezone string) error {
	return c.IncrSpendForTimezones(ctx, apikeyID, deltaCents, ts, timezone)
}

// IncrSpendForTimezones updates legacy UTC once and every distinct local
// projection. During a timezone rebuild both the currently active projection
// and the DB target projection must keep receiving settlements.
func (c *Client) IncrSpendForTimezones(ctx context.Context, apikeyID int64, deltaCents int64, ts time.Time, timezones ...string) error {
	if c == nil || c.rdb == nil || deltaCents <= 0 {
		return nil
	}
	pipe := c.rdb.Pipeline()
	legacyKey := KeySpendDay(apikeyID, ts)
	pipe.HIncrBy(ctx, legacyKey, SpendFieldCents, deltaCents)
	pipe.Expire(ctx, legacyKey, spendTTL)
	seen := make(map[string]struct{}, len(timezones))
	for _, timezone := range timezones {
		localKey, err := KeySpendDayInTimezone(apikeyID, ts, timezone)
		if err != nil {
			return err
		}
		if _, ok := seen[localKey]; ok {
			continue
		}
		seen[localKey] = struct{}{}
		pipe.HIncrBy(ctx, localKey, SpendFieldCents, deltaCents)
		pipe.Expire(ctx, localKey, spendTTL)
	}
	if _, err := pipe.Exec(ctx); err != nil {
		c.log.Warnw("msg", "apikeycache: incr timezone spend pipeline failed", "err", err, "apikey_id", apikeyID)
		return err
	}
	return nil
}

const setSpendCentsAtLeastLua = `
local current = redis.call('HGET', KEYS[1], ARGV[1])
local version = redis.call('HGET', KEYS[1], ARGV[2])
local candidate = string.gsub(ARGV[3], '^0+', '')
if candidate == '' then candidate = '0' end
if current and version == ARGV[4] then
  current = string.gsub(current, '^0+', '')
  if current == '' then current = '0' end
  if string.len(current) > string.len(candidate) or
     (string.len(current) == string.len(candidate) and current >= candidate) then
    redis.call('EXPIRE', KEYS[1], ARGV[5])
    return current
  end
end
redis.call('HSET', KEYS[1], ARGV[1], candidate)
redis.call('HSET', KEYS[1], ARGV[2], ARGV[4])
redis.call('EXPIRE', KEYS[1], ARGV[5])
return candidate
`

var setSpendCentsAtLeastScript = redis.NewScript(setSpendCentsAtLeastLua)

// SetSpendCentsAtLeast publishes an authoritative cumulative day snapshot.
// The monotonic Lua update prevents an older concurrent post-commit query from
// overwriting a newer total. The caller supplies floor(exact USD * 100), which
// is mathematically equivalent to comparing a non-negative exact amount with
// an integer-cent limit and does not accumulate per-request rounding.
func (c *Client) SetSpendCentsAtLeast(ctx context.Context, apikeyID, cents int64, ts time.Time) error {
	return c.setSpendCentsAtLeastForKey(ctx, apikeyID, cents, KeySpendDay(apikeyID, ts))
}

// SetSpendCentsAtLeastInTimezone publishes an authoritative local-day snapshot.
func (c *Client) SetSpendCentsAtLeastInTimezone(ctx context.Context, apikeyID, cents int64, ts time.Time, timezone string) error {
	dayKey, err := KeySpendDayInTimezone(apikeyID, ts, timezone)
	if err != nil {
		return err
	}
	return c.setSpendCentsAtLeastForKey(ctx, apikeyID, cents, dayKey)
}

func (c *Client) setSpendCentsAtLeastForKey(ctx context.Context, apikeyID, cents int64, dayKey string) error {
	if c == nil || c.rdb == nil || cents < 0 {
		return nil
	}
	if err := setSpendCentsAtLeastScript.Run(ctx, c.rdb, []string{dayKey},
		SpendFieldCents, SpendFieldVersion, strconv.FormatInt(cents, 10), SpendVersionExact,
		strconv.FormatInt(int64(spendTTL/time.Second), 10)).Err(); err != nil {
		c.log.Warnw("msg", "apikeycache: set spend snapshot failed", "err", err, "apikey_id", apikeyID)
		return err
	}
	return nil
}

// SetSpendWindowAtLeast pipelines a startup reconciliation window. Each key is
// still updated atomically by the same version-aware Lua contract, while one
// Redis round trip replaces 31 sequential network calls per API key.
func (c *Client) SetSpendWindowAtLeast(ctx context.Context, apikeyID int64, daily map[time.Time]int64) error {
	if c == nil || c.rdb == nil || len(daily) == 0 {
		return nil
	}
	pipe := c.rdb.Pipeline()
	for day, cents := range daily {
		if cents < 0 {
			return fmt.Errorf("spend snapshot cannot be negative")
		}
		pipe.Eval(ctx, setSpendCentsAtLeastLua, []string{KeySpendDay(apikeyID, day)},
			SpendFieldCents, SpendFieldVersion, strconv.FormatInt(cents, 10), SpendVersionExact,
			strconv.FormatInt(int64(spendTTL/time.Second), 10))
	}
	if _, err := pipe.Exec(ctx); err != nil {
		c.log.Warnw("msg", "apikeycache: reconcile spend window failed", "err", err, "apikey_id", apikeyID)
		return err
	}
	return nil
}

// SetSpendWindowAtLeastInTimezone reconciles a Platform-local civil-day window.
func (c *Client) SetSpendWindowAtLeastInTimezone(ctx context.Context, apikeyID int64, timezone string, daily map[string]int64) error {
	if c == nil || c.rdb == nil || len(daily) == 0 {
		return nil
	}
	pipe := c.rdb.Pipeline()
	for day, cents := range daily {
		if cents < 0 {
			return fmt.Errorf("spend snapshot cannot be negative")
		}
		dayKey, err := KeySpendDateInTimezone(apikeyID, day, timezone)
		if err != nil {
			return err
		}
		pipe.Eval(ctx, setSpendCentsAtLeastLua, []string{dayKey},
			SpendFieldCents, SpendFieldVersion, strconv.FormatInt(cents, 10), SpendVersionExact,
			strconv.FormatInt(int64(spendTTL/time.Second), 10))
	}
	if _, err := pipe.Exec(ctx); err != nil {
		c.log.Warnw("msg", "apikeycache: reconcile timezone spend window failed", "err", err, "apikey_id", apikeyID)
		return err
	}
	return nil
}

func (c *Client) publish(ctx context.Context, apikeyID, generation int64) error {
	payload, _ := json.Marshal(invalidatePayload{
		APIKeyID: strconv.FormatInt(apikeyID, 10), Generation: strconv.FormatInt(generation, 10),
	})
	if err := c.rdb.Publish(ctx, InvalidateChannel, payload).Err(); err != nil {
		c.log.Warnw("msg", "apikeycache: publish invalidate failed", "err", err, "apikey_id", apikeyID)
		return fmt.Errorf("publish apikey invalidation: %w", err)
	}
	return nil
}

// cfgToHashFields flattens CfgHash into the map HSET expects. generation is
// excluded — WriteCfg bumps it separately.
func cfgToHashFields(c CfgHash) map[string]any {
	modelMetadata, _ := json.Marshal(c.ModelMetadata)
	if c.ModelMetadata == nil {
		modelMetadata = []byte("{}")
	}
	modelProtocols, _ := json.Marshal(c.ModelProtocols)
	modelWebSearchAdapters, _ := json.Marshal(c.ModelWebSearchAdapters)
	if c.ModelWebSearchAdapters == nil {
		modelWebSearchAdapters = []byte("{}")
	}
	fallbackChains, _ := json.Marshal(c.FallbackChains)
	if c.FallbackChains == nil {
		fallbackChains = []byte("[]")
	}
	return map[string]any{
		"status":                    c.Status,
		"workspace_id":              c.WorkspaceID,
		"lyra_enabled":              strconv.FormatBool(c.LyraEnabled),
		"lyra_models_raw":           c.LyraModelsRaw,
		"lyra_policy_raw":           c.LyraPolicyRaw,
		"scope_type":                c.ScopeType,
		"user_id":                   c.UserID,
		"api_key_id":                c.APIKeyID,
		"upstream_base_url":         c.UpstreamBaseURL,
		"upstream_api_key":          c.UpstreamAPIKey,
		"authorized_models":         strings.Join(c.AuthorizedModels, ","),
		"supply_enabled":            strconv.FormatBool(c.SupplyEnabled),
		"model_web_search_adapters": string(modelWebSearchAdapters),
		"allowed_models":            strings.Join(c.AllowedModels, ","),
		"fallback_mode":             c.FallbackMode,
		"fallback_chains":           string(fallbackChains),
		"fallback_models":           "",
		"routing_policy_id":         c.RoutingPolicyID,
		"routing_policy_name":       c.RoutingPolicyName,
		"routing_policy_version":    strconv.Itoa(c.RoutingPolicyVersion),
		"model_protocols":           string(modelProtocols),
		"model_metadata":            string(modelMetadata),
		"max_output_tokens":         strconv.Itoa(c.MaxOutputTokens),
		// The open-source product has no configurable runtime quota. Gateway's
		// snapshot contract still requires the complete v2 field set; zero means
		// unlimited for each dimension, while the positive version gives the
		// quota coordinator a stable generation.
		"rate_limit_contract_version": strconv.Itoa(GatewayRateLimitContractVersion),
		"rate_limit_version":          strconv.Itoa(GatewayRateLimitInitialVersion),
		"apikey_rpm_limit":            "0",
		"apikey_tpm_limit":            "0",
		"apikey_concurrency_limit":    "0",
		"day_limit_cents":             strconv.FormatInt(c.DayLimitCents, 10),
		"d7_limit_cents":              strconv.FormatInt(c.D7LimitCents, 10),
		"d30_limit_cents":             strconv.FormatInt(c.D30LimitCents, 10),
		SpendTimezoneField:            c.SpendTimezone,
		SpendProjectionVersionField:   strconv.FormatInt(c.SpendProjectionVersion, 10),
	}
}
