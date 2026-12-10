package data

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf/live"
	"github.com/apigo-labs/gateway-control-plane/internal/data/apikeycache"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"gorm.io/gorm"
)

// APIKeyCacheWriter is the biz-facing side of the v1 gateway contract's Redis
// writer. Any apikey/platform/subscription/guards mutation that could affect a
// gateway decision should call the relevant On* method after its PG commit;
// the writer joins the row set into a CfgHash and hands it to
// apikeycache.Client for HSET + HINCRBY generation + PUBLISH.
//
// Mutation hooks are best-effort unless the caller explicitly uses
// RefreshPlatform. Timezone changes use that strict path because returning
// success before the spend projection switches would change spend accounting semantics.
type APIKeyCacheWriter struct {
	data    *Data
	cache   *apikeycache.Client
	routing biz.RoutingPolicyRepo
	catalog biz.CatalogRepo
	models  biz.GatewayModelInventory
	supply  biz.SupplyProjectionSource
	lyra    biz.LyraRepo
	live    *live.Live
	log     *log.Helper
}

func (w *APIKeyCacheWriter) SetSupplyProjectionSource(source biz.SupplyProjectionSource) {
	w.supply = source
}

func (w *APIKeyCacheWriter) SetLyraRepository(repo biz.LyraRepo) {
	w.lyra = repo
}

// NewAPIKeyCacheClient constructs the low-level Redis writer.
func NewAPIKeyCacheClient(data *Data, logger log.Logger) *apikeycache.Client {
	return apikeycache.NewClient(data.rdb, logger)
}

// NewAPIKeyCacheWriter constructs the biz-facing writer + hydrator. The routing
// repo is consulted per hydrate so a key's bound policy drives its
// allowed_models / fallback in the :cfg HASH.
func NewAPIKeyCacheWriter(data *Data, cache *apikeycache.Client, routing biz.RoutingPolicyRepo, catalog biz.CatalogRepo, models biz.GatewayModelInventory, l *live.Live, logger log.Logger) *APIKeyCacheWriter {
	return &APIKeyCacheWriter{data: data, cache: cache, routing: routing, catalog: catalog, models: models, live: l, log: log.NewHelper(logger)}
}

// OnAPIKeyChange rebuilds one apikey's :cfg after a mutation. If the row is
// missing or soft-deleted, calls Delete instead so gateway drops the key.
func (w *APIKeyCacheWriter) OnAPIKeyChange(ctx context.Context, apikeyID int64) {
	if w == nil || w.cache == nil {
		return
	}
	if _, err := w.hydrate(ctx, apikeyID); err != nil {
		w.log.Warnw("msg", "apikeycache: hydrate on change failed", "err", err, "apikey_id", apikeyID)
	}
}

// OnAPIKeySecretReactivated rebuilds a key after a removed member accepts a
// fresh invitation. retiredHash is deleted in the same Redis transaction that
// installs the newly rotated secret, with no grace period.
func (w *APIKeyCacheWriter) OnAPIKeySecretReactivated(ctx context.Context, apikeyID int64, retiredHashes []string) {
	if w == nil || w.cache == nil {
		return
	}
	if _, err := w.hydrateReplacingHashes(ctx, apikeyID, retiredHashes); err != nil {
		w.log.Warnw("msg", "apikeycache: reactivation hydrate failed", "err", err, "apikey_id", apikeyID)
	}
}

// OnPlatformChange rebuilds every non-deleted key in the platform. Used when
// runtime platform settings or guards broadly affect key behavior. The API-key
// default limit template is creation-only and must not call this path.
func (w *APIKeyCacheWriter) OnPlatformChange(ctx context.Context) {
	if err := w.RefreshPlatform(ctx); err != nil {
		w.log.Warnw("msg", "apikeycache: platform refresh failed", "err", err)
	}
}

// RefreshPlatform rebuilds every non-deleted key and reports any failure to
// callers that require propagation acknowledgement (routing policy writes).
func (w *APIKeyCacheWriter) RefreshPlatform(ctx context.Context) error {
	if w == nil || w.cache == nil {
		return nil
	}
	var ids []int64
	if err := w.data.primaryDB().WithContext(ctx).Model(&APIKey{}).
		Where("status <> ?", "deleted").
		Pluck("id", &ids).Error; err != nil {
		return fmt.Errorf("list keys: %w", err)
	}
	var timezone string
	if err := w.data.primaryDB().WithContext(ctx).Model(&PlatformSettings{}).
		Select("timezone").Where("id = ?", 1).Scan(&timezone).Error; err != nil {
		return fmt.Errorf("load platform timezone: %w", err)
	}
	timezone = biz.PlatformTimezoneOrDefault(timezone)
	projectionVersion, err := w.cache.NextSpendProjectionVersion(ctx)
	if err != nil {
		return err
	}
	var refreshErrors []error
	for _, id := range ids {
		if err := w.reconcileSpendWindow(ctx, id, timezone, time.Now()); err != nil {
			refreshErrors = append(refreshErrors, fmt.Errorf("reconcile api key %d spend: %w", id, err))
		}
	}
	// Do not switch any cfg when one target namespace is incomplete. This
	// keeps a platform on one effective timezone across all of its API keys.
	if err := errors.Join(refreshErrors...); err != nil {
		return err
	}
	projection := apikeycache.SpendProjection{Timezone: timezone, Version: projectionVersion}
	if err := w.cache.ActivateSpendProjection(ctx, projection); err != nil {
		return err
	}
	for _, id := range ids {
		// Publish cfg/invalidation only after the target timezone namespace is
		// complete, so Gateway never switches to an empty projection.
		if _, err := w.hydrateForSpendProjection(ctx, id, projection); err != nil {
			refreshErrors = append(refreshErrors, fmt.Errorf("hydrate api key %d: %w", id, err))
		}
	}
	return errors.Join(refreshErrors...)
}

// HydrateBySecretHash resolves an apikey_id by its sha256 hash and rebuilds
// its :cfg. Used by POST /inner/api/v1/apikey/hydrate as gateway's cold-start
// fallback. Returns (id, true) on success, (0, false, nil) if the hash is
// unknown, or (0, false, err) on a transient error.
func (w *APIKeyCacheWriter) HydrateBySecretHash(ctx context.Context, secretHash string) (int64, bool, error) {
	if w == nil || w.cache == nil {
		return 0, false, nil
	}
	secretHash = strings.TrimSpace(secretHash)
	if secretHash == "" {
		return 0, false, nil
	}
	// Live secret first.
	var m APIKey
	err := w.data.primaryDB().WithContext(ctx).
		Where("secret_hash = ? AND status <> ?", secretHash, "deleted").
		First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		// Fall back to grace history.
		var hist APIKeySecretHistory
		herr := w.data.primaryDB().WithContext(ctx).
			Where("secret_hash = ? AND valid_until > ?", secretHash, time.Now()).
			First(&hist).Error
		if errors.Is(herr, gorm.ErrRecordNotFound) {
			return 0, false, nil
		}
		if herr != nil {
			return 0, false, herr
		}
		if _, hyErr := w.hydrate(ctx, hist.APIKeyID); hyErr != nil {
			return 0, false, hyErr
		}
		return hist.APIKeyID, true, nil
	}
	if err != nil {
		return 0, false, err
	}
	if _, hyErr := w.hydrate(ctx, m.ID); hyErr != nil {
		return 0, false, hyErr
	}
	return m.ID, true, nil
}

// IncrSpend flows through to the low-level Redis writer. Called by the usage
// ingester after each successful settlement.
func (w *APIKeyCacheWriter) IncrSpend(ctx context.Context, apikeyID int64, deltaCents int64, ts time.Time) {
	if w == nil || w.cache == nil {
		return
	}
	timezones, err := w.currentSpendTimezones(ctx, apikeyID)
	if err != nil {
		w.log.Warnw("msg", "apikeycache: load current spend timezone failed", "err", err, "apikey_id", apikeyID)
		return
	}
	if err := w.cache.IncrSpendForTimezones(ctx, apikeyID, deltaCents, ts, timezones...); err != nil {
		w.log.Warnw("msg", "apikeycache: increment timezone spend failed", "err", err, "apikey_id", apikeyID)
	}
}

// currentSpendTimezone is deliberately resolved after the PostgreSQL usage
// settlement commits. If a Platform timezone switch races this read, either
// the writer observes the new timezone or the switch's later full rebuild
// includes the already-committed usage row. In both orders the active
// namespace contains the charge.
func (w *APIKeyCacheWriter) currentSpendTimezones(ctx context.Context, apikeyID int64) ([]string, error) {
	var row PlatformSettings
	if err := w.data.primaryDB().WithContext(ctx).Select("timezone").Where("id = ?", 1).Take(&row).Error; err != nil {
		return nil, err
	}
	desired := biz.PlatformTimezoneOrDefault(row.Timezone)
	timezones := []string{desired}
	if active, ok, err := w.cache.LoadSpendProjection(ctx); err != nil {
		return nil, err
	} else if ok && active.Timezone != desired {
		timezones = append(timezones, active.Timezone)
	}
	return timezones, nil
}

func (w *APIKeyCacheWriter) SetSpendCentsAtLeast(ctx context.Context, apikeyID, cents int64, ts time.Time, timezone string) {
	if w == nil || w.cache == nil {
		return
	}
	if err := w.cache.SetSpendCentsAtLeastInTimezone(ctx, apikeyID, cents, ts, timezone); err != nil {
		w.log.Warnw("msg", "apikeycache: set timezone spend failed", "err", err, "apikey_id", apikeyID)
	}
}

// DeleteByHashes removes an apikey's :cfg + all :by_hash pointers. Called by
// SoftDelete after PG commit.
func (w *APIKeyCacheWriter) DeleteByHashes(ctx context.Context, apikeyID int64, hashes []string) {
	if w == nil || w.cache == nil {
		return
	}
	if err := w.cache.WithProjectionLock(ctx, apikeyID, func(lockCtx context.Context) error {
		return w.cache.Delete(lockCtx, apikeyID, hashes)
	}); err != nil {
		w.log.Warnw("msg", "apikeycache: delete failed", "err", err, "apikey_id", apikeyID)
	}
}

// HydrateAll walks every non-deleted apikey and rewrites its :cfg. Used at
// process startup to warm a cold Redis so gateway doesn't have to hydrate on
// every miss (Discussion #36 Q5). Returns the count of hydrated keys.
func (w *APIKeyCacheWriter) HydrateAll(ctx context.Context) (int, error) {
	if w == nil || w.cache == nil {
		return 0, nil
	}
	var count int64
	if err := w.data.primaryDB().WithContext(ctx).Model(&APIKey{}).Where("status <> ?", "deleted").Count(&count).Error; err != nil {
		return 0, err
	}
	if count == 0 {
		return 0, nil
	}
	if err := w.RefreshPlatform(ctx); err != nil {
		return 0, err
	}
	return int(count), nil
}

func (w *APIKeyCacheWriter) reconcileSpendWindow(ctx context.Context, apikeyID int64, timezone string, now time.Time) error {
	loc, err := time.LoadLocation(timezone)
	if err != nil {
		return fmt.Errorf("load spend timezone %q: %w", timezone, err)
	}
	localNow := now.In(loc)
	year, month, day := localNow.Date()
	localStart := time.Date(year, month, day, 0, 0, 0, 0, loc).AddDate(0, 0, -30)
	type dailySpend struct {
		Day   string
		Cents int64
	}
	var rows []dailySpend
	if err := w.data.primaryDB().WithContext(ctx).Raw(`
			SELECT (ts AT TIME ZONE ?)::date::text AS day,
			       LEAST(TRUNC(COALESCE(SUM(cost_usd), 0) * 100), 9223372036854775807)::bigint AS cents
			FROM usage_records AS exact_usage
			WHERE api_key_id = ? AND ts >= ? AND (ok OR (usage_report_schema_version = 3 AND tool_billing_status = 'settled' AND tool_cost_usd > 0)) AND (settled OR tool_billing_status = 'settled')
			GROUP BY 1`,
		timezone, apikeyID, localStart.UTC()).
		Scan(&rows).Error; err != nil {
		return err
	}
	byDay := make(map[string]int64, len(rows))
	for _, row := range rows {
		byDay[row.Day] = row.Cents
	}
	window := make(map[string]int64, 31)
	for offset := 0; offset <= 30; offset++ {
		date := localStart.AddDate(0, 0, 30-offset).Format("2006-01-02")
		window[date] = byDay[date]
	}
	if err := w.cache.SetSpendWindowAtLeastInTimezone(ctx, apikeyID, timezone, window); err != nil {
		return err
	}

	// Keep the legacy UTC projection complete until every Gateway version reads
	// spend_timezone. It is not used by new Gateways once that field is present.
	utcStart := utcDay(now).AddDate(0, 0, -30)
	type utcDailySpend struct {
		Day   time.Time
		Cents int64
	}
	var utcRows []utcDailySpend
	if err := w.data.primaryDB().WithContext(ctx).Raw(`
			SELECT date_trunc('day', ts AT TIME ZONE 'UTC') AT TIME ZONE 'UTC' AS day,
			       LEAST(TRUNC(COALESCE(SUM(cost_usd), 0) * 100), 9223372036854775807)::bigint AS cents
			FROM usage_records AS exact_usage
			WHERE api_key_id = ? AND ts >= ? AND (ok OR (usage_report_schema_version = 3 AND tool_billing_status = 'settled' AND tool_cost_usd > 0)) AND (settled OR tool_billing_status = 'settled')
			GROUP BY 1`,
		apikeyID, utcStart).
		Scan(&utcRows).Error; err != nil {
		return err
	}
	utcByDay := make(map[string]int64, len(utcRows))
	for _, row := range utcRows {
		utcByDay[row.Day.UTC().Format("2006-01-02")] = row.Cents
	}
	utcWindow := make(map[time.Time]int64, 31)
	for offset := 0; offset <= 30; offset++ {
		day := utcDay(now).AddDate(0, 0, -offset)
		utcWindow[day] = utcByDay[day.Format("2006-01-02")]
	}
	return w.cache.SetSpendWindowAtLeast(ctx, apikeyID, utcWindow)
}

// hydrate is the joint read: apikey → platform → guards →
// provider_upstreams, then builds CfgHash + calls cache.WriteCfg. Deleted
// apikeys are removed instead.
func (w *APIKeyCacheWriter) hydrate(ctx context.Context, apikeyID int64) (int64, error) {
	return w.hydrateReplacingHashesForTimezone(ctx, apikeyID, nil, nil)
}

func (w *APIKeyCacheWriter) hydrateReplacingHashes(ctx context.Context, apikeyID int64, retiredHashes []string) (int64, error) {
	return w.hydrateReplacingHashesForTimezone(ctx, apikeyID, retiredHashes, nil)
}

func (w *APIKeyCacheWriter) hydrateForSpendProjection(ctx context.Context, apikeyID int64, projection apikeycache.SpendProjection) (int64, error) {
	return w.hydrateReplacingHashesForTimezone(ctx, apikeyID, nil, &projection)
}

func (w *APIKeyCacheWriter) hydrateReplacingHashesForTimezone(ctx context.Context, apikeyID int64, retiredHashes []string, expectedSpendProjection *apikeycache.SpendProjection) (int64, error) {
	var generation int64
	err := w.cache.WithProjectionLock(ctx, apikeyID, func(lockCtx context.Context) error {
		var err error
		generation, err = w.hydrateReplacingHashesForTimezoneUnlocked(lockCtx, apikeyID, retiredHashes, expectedSpendProjection)
		return err
	})
	return generation, err
}

// gatewayAPIKeyStatus is the status written into the gateway snapshot.
// Project keys use the stored api_keys.status as-is once the project row exists;
// disabling a project writes the key row in the same transaction. User keys still
// overlay member suspension so a personal key cannot outlive a suspended account.
func gatewayAPIKeyStatus(ak APIKey, projectFound bool, _ string, userFound bool, userActive bool) string {
	switch ak.ScopeType {
	case biz.APIKeyScopeProject:
		if !projectFound {
			return biz.APIKeyDisabled
		}
		return ak.Status
	default:
		if !userFound || !userActive {
			return biz.APIKeyDisabled
		}
		return ak.Status
	}
}

func (w *APIKeyCacheWriter) snapshotAPIKeyStatus(ctx context.Context, ak APIKey) (string, error) {
	switch ak.ScopeType {
	case biz.APIKeyScopeProject:
		var n int64
		if err := w.data.primaryDB().WithContext(ctx).Model(&Project{}).Where("id = ?", ak.ScopeID).Count(&n).Error; err != nil {
			return "", fmt.Errorf("api key project: %w", err)
		}
		return gatewayAPIKeyStatus(ak, n > 0, "", false, false), nil
	default:
		var user User
		err := w.data.primaryDB().WithContext(ctx).Select("status", "access_status", "removed_at").Where("id = ?", ak.ScopeID).Take(&user).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return gatewayAPIKeyStatus(ak, false, "", false, false), nil
		}
		if err != nil {
			return "", fmt.Errorf("api key user: %w", err)
		}
		active := user.Status == "active" && user.AccessStatus == biz.AccessActive && user.RemovedAt == nil
		return gatewayAPIKeyStatus(ak, false, "", true, active), nil
	}
}

func (w *APIKeyCacheWriter) hydrateReplacingHashesForTimezoneUnlocked(ctx context.Context, apikeyID int64, retiredHashes []string, expectedSpendProjection *apikeycache.SpendProjection) (int64, error) {
	// 1. apikey row (any status; we'll delete if deleted).
	var ak APIKey
	if err := w.data.primaryDB().WithContext(ctx).Where("id = ?", apikeyID).First(&ak).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			// Nothing to write; caller doesn't know hashes, so no by_hash cleanup here.
			// SoftDelete path calls DeleteByHashes explicitly with the hashes it knows.
			return 0, nil
		}
		return 0, err
	}
	if ak.Status == "deleted" {
		return 0, w.cache.Delete(ctx, apikeyID, []string{ak.SecretHash})
	}
	effectiveStatus, err := w.snapshotAPIKeyStatus(ctx, ak)
	if err != nil {
		return 0, err
	}
	var ws PlatformSettings
	if err := w.data.primaryDB().WithContext(ctx).Where("id = ?", 1).First(&ws).Error; err != nil {
		return 0, fmt.Errorf("platform settings: %w", err)
	}
	settings := decodePlatformSettings(ws.Settings)
	if w.models == nil {
		return 0, fmt.Errorf("model authorization inventory is not configured")
	}
	authorizedModels, err := w.models.AuthorizedModels(ctx)
	if err != nil {
		return 0, fmt.Errorf("resolve authorized models: %w", err)
	}

	authorizedSlugs := make([]string, 0, len(authorizedModels))
	authorizedProtocols := make(map[string][]string, len(authorizedModels))
	resolverAuthorized := make(map[string]bool, len(authorizedModels))
	for _, model := range authorizedModels {
		if model == nil || strings.TrimSpace(model.Slug) == "" {
			continue
		}
		authorizedSlugs = append(authorizedSlugs, model.Slug)
		resolverAuthorized[model.Slug] = true
		if len(model.APIProtocols) > 0 {
			authorizedProtocols[model.Slug] = append([]string(nil), model.APIProtocols...)
		}
	}
	supplyEnabled, supplySlugs, supplyProtocols, err := w.supplyProjection(ctx)
	if err != nil {
		return 0, fmt.Errorf("resolve supply projection: %w", err)
	}
	if supplyEnabled {
		authorizedSlugs = append([]string(nil), supplySlugs...)
		authorizedProtocols = make(map[string][]string, len(supplyProtocols))
		for slug, protocols := range supplyProtocols {
			authorizedProtocols[slug] = append([]string(nil), protocols...)
		}
	}
	lyraDefinitions := map[string]json.RawMessage{}
	if w.lyra != nil {
		definitions, protocols, err := w.lyra.EnabledLyraDefinitions(ctx)
		if err != nil {
			return 0, fmt.Errorf("resolve Lyra projection: %w", err)
		}
		for slug, definition := range definitions {
			if !resolverAuthorized[slug] {
				continue
			}
			lyraDefinitions[slug] = definition
			authorizedSlugs = append(authorizedSlugs, slug)
			authorizedProtocols[slug] = protocols[slug]
		}
	}
	// 4. Every Platform API key enters the same unified external LLM Gateway.
	//    Protocol-specific provider routing belongs to that upstream, not to
	//    per-family Platform rows.
	upBase, upKey := w.resolveUnifiedUpstream()

	// 5. allowed_models + fallback: a bound, active routing policy takes
	//    precedence and supplies allowed_models + fallback strategy. Otherwise
	//    fall back to the platform premium_model_guard allow-list (no fallback).
	var allowed []string
	var fallbackMode string
	var fallbackChains []apikeycache.FallbackChain
	var routingPolicyID, routingPolicyName string
	var routingPolicyVersion int
	policy, err := w.lookupPolicy(ctx, apikeyID)
	if err != nil {
		// Preserve the previous Redis snapshot on transient repository failure.
		// Treating an unknown policy as unbound could turn an empty allow-list
		// into Gateway's unrestricted-model semantics.
		return 0, fmt.Errorf("lookup routing policy for api key %d: %w", apikeyID, err)
	}
	if policy != nil && policy.Status == biz.RoutingStatusActive {
		allowed = policy.AllowedModels
		fallbackMode = policy.FallbackMode
		fallbackChains = toCacheFallbackChains(policy.FallbackChains)
		routingPolicyID = strconv.FormatInt(policy.ID, 10)
		routingPolicyName = policy.Name
		routingPolicyVersion = policy.Version
	} else if settings.PremiumModelGuardEnabled {
		allowed = append(allowed, settings.PremiumModels...)
	}
	modelProtocols := authorizedProtocols
	if len(allowed) == 0 {
		// Empty retains the routing layer's historical unrestricted meaning, but
		// the protocol inventory remains bounded by Platform authorization.
	} else if policy != nil && policy.Status == biz.RoutingStatusActive {
		modelProtocols = filterModelProtocols(authorizedProtocols, routingPolicyModels(policy))
	} else {
		modelProtocols = filterModelProtocols(authorizedProtocols, allowed)
	}
	metadata := modelMetadata(authorizedModels, modelProtocols)
	if supplyEnabled {
		if err := w.supplyModelMetadata(ctx, modelProtocols, metadata); err != nil {
			return 0, err
		}
	}
	removedLyra := map[string]bool{}
	for slug, definition := range lyraDefinitions {
		protocols := authorizedProtocols[slug]
		live, err := filterLyraAutoProtocols(definition, protocols, func(candidate, protocol string) bool {
			if !slices.Contains(modelProtocols[slug], protocol) || !slices.Contains(modelProtocols[candidate], protocol) ||
				len(allowed) > 0 && !slices.ContainsFunc(allowed, func(model string) bool { return strings.EqualFold(strings.TrimSpace(model), candidate) }) {
				return false
			}
			if limits := metadata[candidate].ProtocolLimits; limits != nil {
				_, native := (*limits)[protocol]
				return native
			}
			return true
		})
		if err != nil {
			return 0, err
		}
		if len(live) == 0 {
			delete(lyraDefinitions, slug)
			delete(modelProtocols, slug)
			delete(metadata, slug)
			removedLyra[slug] = true
		} else if len(live) < len(protocols) {
			modelProtocols[slug] = live
		}
	}
	authorizedSlugs = slices.DeleteFunc(authorizedSlugs, func(slug string) bool { return removedLyra[slug] })
	lyraRaw, err := json.Marshal(lyraDefinitions)
	if err != nil {
		return 0, fmt.Errorf("encode Lyra projection: %w", err)
	}
	modelWebSearchAdapters := webSearchAdapters(authorizedModels, modelProtocols)

	spendProjection := apikeycache.SpendProjection{Timezone: biz.PlatformTimezoneOrDefault(ws.Timezone)}
	if active, ok, err := w.cache.LoadSpendProjection(ctx); err != nil {
		return 0, fmt.Errorf("load active spend projection: %w", err)
	} else if ok {
		spendProjection = active
	}
	if expectedSpendProjection != nil {
		spendProjection = *expectedSpendProjection
	}
	// The snapshot user_id field carries the encoded owning subject: u_* for
	// user keys and p_* for project keys. The gateway requires the field to be
	// non-empty and forwards it as the x-apigo-userid upstream header, so the
	// acting subject travels with the request either way.
	ownerPrefix := idcodec.PrefixUser
	if ak.ScopeType == biz.APIKeyScopeProject {
		ownerPrefix = idcodec.PrefixProject
	}
	cfg := apikeycache.CfgHash{
		Status:                 effectiveStatus,
		WorkspaceID:            "platform",
		LyraEnabled:            len(lyraDefinitions) > 0,
		LyraModelsRaw:          string(lyraRaw),
		LyraPolicyRaw:          "{}",
		ScopeType:              ak.ScopeType,
		UserID:                 encodeObservabilityID(ownerPrefix, ak.ScopeID),
		APIKeyID:               encodeObservabilityID(idcodec.PrefixAPIKey, ak.ID),
		UpstreamBaseURL:        upBase,
		UpstreamAPIKey:         upKey,
		AuthorizedModels:       authorizedSlugs,
		SupplyEnabled:          supplyEnabled,
		ModelWebSearchAdapters: modelWebSearchAdapters,
		AllowedModels:          allowed,
		FallbackMode:           fallbackMode,
		FallbackChains:         fallbackChains,
		RoutingPolicyID:        routingPolicyID,
		RoutingPolicyName:      routingPolicyName,
		RoutingPolicyVersion:   routingPolicyVersion,
		ModelProtocols:         modelProtocols,
		ModelMetadata:          metadata,
		MaxOutputTokens:        0, // intentionally unlimited — capping output tokens is left to each model's own limits, not enforced here
		DayLimitCents:          ptrInt64Or(ak.DayLimitUsdCents, 0),
		D7LimitCents:           ptrInt64Or(ak.D7LimitUsdCents, 0),
		D30LimitCents:          ptrInt64Or(ak.D30LimitUsdCents, 0),
		SpendTimezone:          spendProjection.Timezone,
		SpendProjectionVersion: spendProjection.Version,
	}
	// 7. Secret history: unexpired hashes retain normal rotation grace; expired
	// rows are durable retirement tombstones and are deleted from Redis on every
	// hydrate. Keeping tombstones makes recovery fail-closed after Redis errors.
	var hist []APIKeySecretHistory
	if err := w.data.primaryDB().WithContext(ctx).Where("api_key_id = ?", apikeyID).Find(&hist).Error; err != nil {
		return 0, fmt.Errorf("load api key secret retirement history: %w", err)
	}
	graceHashes, durableRetiredHashes := partitionSecretHistory(hist, time.Now())
	retiredHashes = append(append([]string(nil), retiredHashes...), durableRetiredHashes...)

	gen, err := w.cache.WriteCfgReplacingHashes(ctx, apikeyID, cfg, ak.SecretHash, graceHashes, retiredHashes)
	if err != nil {
		return 0, err
	}
	return gen, nil
}

func (w *APIKeyCacheWriter) supplyProjection(ctx context.Context) (bool, []string, map[string][]string, error) {
	if w.supply == nil {
		return false, []string{}, map[string][]string{}, nil
	}
	_, models, protocols, err := w.supply.SupplyProjection(ctx)
	// Empty supply inventory must fail closed rather than bypass the budget
	// reservation through a legacy upstream.
	return true, models, protocols, err
}

func webSearchAdapters(models []*biz.CatalogModel, protocols map[string][]string) map[string]string {
	result := make(map[string]string)
	for _, model := range models {
		if model == nil || !containsString(model.SupportedTools, biz.ChatToolWebSearch) ||
			!containsAnyString(protocols[model.Slug], biz.APIProtocolOpenAIChatCompletions, biz.APIProtocolOpenAIResponses, biz.APIProtocolAnthropicMessages) {
			continue
		}
		if !containsString(protocols[model.Slug], biz.APIProtocolOpenAIChatCompletions) {
			result[model.Slug] = "managed"
			continue
		}
		switch biz.ChatWebSearchAdapterForModel(model) {
		case biz.ChatWebSearchAdapterOpenAI:
			result[model.Slug] = "openai_chat"
		case biz.ChatWebSearchAdapterZhipu:
			result[model.Slug] = "zhipu_chat"
		case biz.ChatWebSearchAdapterAlibaba:
			result[model.Slug] = "alibaba_chat"
		default:
			result[model.Slug] = "managed"
		}
	}
	return result
}

func containsAnyString(values []string, wanted ...string) bool {
	for _, want := range wanted {
		if containsString(values, want) {
			return true
		}
	}
	return false
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func encodeObservabilityID(prefix string, id int64) string {
	if id <= 0 {
		return ""
	}
	return idcodec.Encode(prefix, id)
}

func toCacheFallbackChains(chains []biz.FallbackChain) []apikeycache.FallbackChain {
	if len(chains) == 0 {
		return nil
	}
	out := make([]apikeycache.FallbackChain, 0, len(chains))
	for _, chain := range chains {
		out = append(out, apikeycache.FallbackChain{
			PrimaryModel:   chain.PrimaryModel,
			FallbackModels: append([]string(nil), chain.FallbackModels...),
		})
	}
	return out
}

func routingPolicyModels(policy *biz.RoutingPolicy) []string {
	seen := make(map[string]struct{})
	out := make([]string, 0)
	add := func(model string) {
		model = strings.TrimSpace(model)
		key := strings.ToLower(model)
		if model == "" {
			return
		}
		if _, exists := seen[key]; exists {
			return
		}
		seen[key] = struct{}{}
		out = append(out, model)
	}
	if policy == nil {
		return out
	}
	for _, model := range policy.AllowedModels {
		add(model)
	}
	for _, chain := range policy.FallbackChains {
		add(chain.PrimaryModel)
		for _, model := range chain.FallbackModels {
			add(model)
		}
	}
	return out
}

func (w *APIKeyCacheWriter) resolveModelProtocols(ctx context.Context, models []string) map[string][]string {
	result := make(map[string][]string, len(models))
	if w.catalog == nil {
		return result
	}
	for _, slug := range models {
		model, err := w.catalog.Get(ctx, slug)
		if err != nil {
			w.log.Warnw("msg", "apikeycache: catalog protocol lookup failed", "model", slug, "err", err)
			continue
		}
		if model == nil || len(model.APIProtocols) == 0 {
			continue
		}
		result[slug] = append([]string(nil), model.APIProtocols...)
	}
	return result
}

func (w *APIKeyCacheWriter) resolveRoutingPolicyProtocols(ctx context.Context, policy *biz.RoutingPolicy) (map[string][]string, error) {
	if policy == nil || len(policy.AllowedModels) > 0 || policy.FallbackMode != biz.FallbackModeAuto {
		return w.resolveModelProtocols(ctx, routingPolicyModels(policy)), nil
	}
	return w.resolveAllModelProtocols(ctx)
}

func (w *APIKeyCacheWriter) resolveAllModelProtocols(ctx context.Context) (map[string][]string, error) {
	result := map[string][]string{}
	if w.catalog == nil {
		return result, nil
	}
	models, err := w.catalog.List(ctx, biz.ModelFilter{Statuses: []string{"live", "preview", "beta"}})
	if err != nil {
		return nil, fmt.Errorf("list catalog models for unrestricted routing: %w", err)
	}
	for _, model := range models {
		if model == nil || strings.TrimSpace(model.Slug) == "" || len(model.APIProtocols) == 0 {
			continue
		}
		result[model.Slug] = append([]string(nil), model.APIProtocols...)
	}
	return result, nil
}

func filterModelProtocols(inventory map[string][]string, models []string) map[string][]string {
	filtered := make(map[string][]string, len(models))
	for _, slug := range models {
		if protocols, ok := inventory[strings.TrimSpace(slug)]; ok {
			filtered[strings.TrimSpace(slug)] = append([]string(nil), protocols...)
		}
	}
	return filtered
}

func partitionSecretHistory(hist []APIKeySecretHistory, now time.Time) (grace, retired []string) {
	for _, h := range hist {
		if h.ValidUntil.After(now) {
			grace = append(grace, h.SecretHash)
		} else {
			retired = append(retired, h.SecretHash)
		}
	}
	return grace, retired
}

// lookupPolicy returns the routing policy an api key is bound to, or nil.
// Repository errors are returned so the caller keeps the last known-good cfg.
func (w *APIKeyCacheWriter) lookupPolicy(ctx context.Context, apikeyID int64) (*biz.RoutingPolicy, error) {
	if w.routing == nil {
		return nil, nil
	}
	p, err := w.routing.GetPolicyForAPIKey(ctx, apikeyID)
	if err != nil {
		return nil, err
	}
	return p, nil
}

func (w *APIKeyCacheWriter) resolveUnifiedUpstream() (baseURL, apiKey string) {
	if w.live == nil || w.live.Snapshot() == nil {
		return "", ""
	}
	config := w.live.Snapshot().LLMGateway
	return strings.TrimRight(strings.TrimSpace(config.BaseURL), "/"), strings.TrimSpace(config.APIKey)
}

// wsSettings is the local view of Platform.settings jsonb needed here.
type wsSettings struct {
	PremiumModelGuardEnabled bool     `json:"premium_model_guard_enabled"`
	PremiumModels            []string `json:"premium_models,omitempty"`
}

func decodePlatformSettings(raw []byte) wsSettings {
	var out wsSettings
	if len(raw) == 0 {
		return out
	}
	_ = json.Unmarshal(raw, &out)
	return out
}

func ptrInt64Or(p *int64, fallback int64) int64 {
	if p == nil {
		return fallback
	}
	return *p
}

// biz-side type assertion — imported for interface compatibility readability
var _ biz.APIKeyCacheWriter = (*APIKeyCacheWriter)(nil)
