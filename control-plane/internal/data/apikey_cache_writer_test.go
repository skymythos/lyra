package data

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/alicebob/miniredis/v2"
	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/conf/live"
	"github.com/apigo-labs/gateway-control-plane/internal/data/apikeycache"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/redis/go-redis/v9"
)

func TestReconcileSpendWindowPublishesTimezoneAndLegacyUTCProjections(t *testing.T) {
	db, mock := newGatewaySettlementMock(t)
	server := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	writer := &APIKeyCacheWriter{
		data:  &Data{primary: db},
		cache: apikeycache.NewClient(rdb, log.NewStdLogger(io.Discard)),
		log:   log.NewHelper(log.NewStdLogger(io.Discard)),
	}
	now := time.Date(2026, 7, 26, 12, 0, 0, 0, time.UTC)
	timezone := "Asia/Shanghai"
	todayKey := apikeycache.KeySpendDay(8, now)
	yesterdayKey := apikeycache.KeySpendDay(8, now.AddDate(0, 0, -1))
	localTodayKey, _ := apikeycache.KeySpendDayInTimezone(8, now, timezone)
	rdb.HSet(context.Background(), todayKey, apikeycache.SpendFieldCents, "999")
	rdb.HSet(context.Background(), yesterdayKey, apikeycache.SpendFieldCents, "777")

	mock.ExpectQuery(`SELECT \(ts AT TIME ZONE \$1\)::date::text AS day,.*FROM usage_records.*GROUP BY 1`).
		WithArgs(timezone, int64(8), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"day", "cents"}).AddRow("2026-07-26", int64(2)))
	mock.ExpectQuery(`SELECT date_trunc\('day', ts AT TIME ZONE 'UTC'\) AT TIME ZONE 'UTC' AS day,.*FROM usage_records.*GROUP BY 1`).
		WithArgs(int64(8), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"day", "cents"}).AddRow(utcDay(now), int64(3)))
	if err := writer.reconcileSpendWindow(context.Background(), 8, timezone, now); err != nil {
		t.Fatal(err)
	}
	if got := rdb.HGet(context.Background(), localTodayKey, apikeycache.SpendFieldCents).Val(); got != "2" {
		t.Fatalf("today local spend=%q, want exact floor 2", got)
	}
	if got := rdb.HGet(context.Background(), todayKey, apikeycache.SpendFieldCents).Val(); got != "3" {
		t.Fatalf("today legacy spend=%q, want exact floor 3", got)
	}
	if got := rdb.HGet(context.Background(), yesterdayKey, apikeycache.SpendFieldCents).Val(); got != "0" {
		t.Fatalf("empty legacy day spend=%q, want 0", got)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestIncrSpendResolvesCurrentPlatformTimezoneAfterSettlement(t *testing.T) {
	db, mock := newGatewaySettlementMock(t)
	server := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	writer := &APIKeyCacheWriter{
		data:  &Data{primary: db},
		cache: apikeycache.NewClient(rdb, log.NewStdLogger(io.Discard)),
		log:   log.NewHelper(log.NewStdLogger(io.Discard)),
	}
	mock.ExpectQuery(`SELECT "timezone" FROM "platform_settings"`).
		WithArgs(1, 1).
		WillReturnRows(sqlmock.NewRows([]string{"timezone"}).AddRow("Asia/Shanghai"))
	ts := time.Date(2026, 8, 3, 16, 30, 0, 0, time.UTC)
	if err := writer.cache.ActivateSpendProjection(context.Background(), apikeycache.SpendProjection{Timezone: "America/New_York", Version: 1}); err != nil {
		t.Fatal(err)
	}

	writer.IncrSpend(context.Background(), 8, 7, ts)

	key, _ := apikeycache.KeySpendDayInTimezone(8, ts, "Asia/Shanghai")
	if got := rdb.HGet(context.Background(), key, apikeycache.SpendFieldCents).Val(); got != "7" {
		t.Fatalf("current timezone spend=%q, want 7", got)
	}
	activeKey, _ := apikeycache.KeySpendDayInTimezone(8, ts, "America/New_York")
	if got := rdb.HGet(context.Background(), activeKey, apikeycache.SpendFieldCents).Val(); got != "7" {
		t.Fatalf("active transition timezone spend=%q, want 7", got)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

type protocolCatalogStub struct {
	models  map[string]*biz.CatalogModel
	listErr error
}

func (s protocolCatalogStub) List(context.Context, biz.ModelFilter) ([]*biz.CatalogModel, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	items := make([]*biz.CatalogModel, 0, len(s.models))
	for _, model := range s.models {
		items = append(items, model)
	}
	return items, nil
}
func (s protocolCatalogStub) Top(context.Context, string, int) ([]*biz.CatalogModel, error) {
	return nil, nil
}
func (s protocolCatalogStub) Get(_ context.Context, slug string) (*biz.CatalogModel, error) {
	return s.models[slug], nil
}

func TestPartitionSecretHistoryKeepsExpiredRowsAsRetirementTombstones(t *testing.T) {
	now := time.Date(2026, 7, 19, 12, 0, 0, 0, time.UTC)
	hist := []APIKeySecretHistory{
		{SecretHash: "expired", ValidUntil: now.Add(-time.Second)},
		{SecretHash: "boundary", ValidUntil: now},
		{SecretHash: "grace", ValidUntil: now.Add(time.Minute)},
	}

	grace, retired := partitionSecretHistory(hist, now)
	if !reflect.DeepEqual(grace, []string{"grace"}) {
		t.Fatalf("grace = %#v", grace)
	}
	if !reflect.DeepEqual(retired, []string{"expired", "boundary"}) {
		t.Fatalf("retired = %#v", retired)
	}
}

func TestResolveModelProtocolsOmitsUnknownModels(t *testing.T) {
	w := &APIKeyCacheWriter{
		catalog: protocolCatalogStub{models: map[string]*biz.CatalogModel{
			"gpt-5": {Slug: "gpt-5", APIProtocols: []string{biz.APIProtocolOpenAIResponses}},
		}},
		log: log.NewHelper(log.NewStdLogger(io.Discard)),
	}
	got := w.resolveModelProtocols(context.Background(), []string{"gpt-5", "missing"})
	if !reflect.DeepEqual(got, map[string][]string{"gpt-5": {biz.APIProtocolOpenAIResponses}}) {
		t.Fatalf("resolveModelProtocols() = %#v", got)
	}
}

func TestResolveAllModelProtocolsBuildsCanonicalClosedSet(t *testing.T) {
	w := &APIKeyCacheWriter{
		catalog: protocolCatalogStub{models: map[string]*biz.CatalogModel{
			"Claude-Sonnet-4-5": {Slug: "Claude-Sonnet-4-5", APIProtocols: []string{biz.APIProtocolAnthropicMessages}},
			"missing-protocol":  {Slug: "missing-protocol"},
		}},
		log: log.NewHelper(log.NewStdLogger(io.Discard)),
	}
	got, err := w.resolveAllModelProtocols(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, map[string][]string{"Claude-Sonnet-4-5": {biz.APIProtocolAnthropicMessages}}) {
		t.Fatalf("resolveAllModelProtocols() = %#v", got)
	}
}

func TestResolveUnifiedUpstreamUsesLiveLLMGatewayConfig(t *testing.T) {
	w := &APIKeyCacheWriter{
		live: live.New(&live.Snapshot{LLMGateway: conf.LLMGateway{
			BaseURL: "https://llm-gateway.example.com",
			APIKey:  "unified-upstream-secret",
		}}),
	}

	baseURL, apiKey := w.resolveUnifiedUpstream()
	if baseURL != "https://llm-gateway.example.com" || apiKey != "unified-upstream-secret" {
		t.Fatalf("resolveUnifiedUpstream() = (%q, %q), want live llm_gateway config", baseURL, apiKey)
	}
}

func TestEncodeObservabilityIDUsesPublicCodecAndOmitsInvalidIDs(t *testing.T) {
	if got, want := encodeObservabilityID(idcodec.PrefixUser, 42), idcodec.Encode(idcodec.PrefixUser, 42); got != want {
		t.Fatalf("user ID = %q, want %q", got, want)
	}
	if got, want := encodeObservabilityID(idcodec.PrefixAPIKey, 91), idcodec.Encode(idcodec.PrefixAPIKey, 91); got != want {
		t.Fatalf("API key ID = %q, want %q", got, want)
	}
	if got := encodeObservabilityID(idcodec.PrefixUser, 0); got != "" {
		t.Fatalf("invalid ID = %q, want omitted", got)
	}
}

func TestRoutingPolicyModelsIncludesFallbacksOutsideAllowList(t *testing.T) {
	policy := &biz.RoutingPolicy{
		AllowedModels:  []string{"gpt-a"},
		FallbackChains: []biz.FallbackChain{{PrimaryModel: "gpt-a", FallbackModels: []string{"gpt-b", "gpt-c"}}},
	}
	if got := routingPolicyModels(policy); !reflect.DeepEqual(got, []string{"gpt-a", "gpt-b", "gpt-c"}) {
		t.Fatalf("routingPolicyModels() = %#v", got)
	}
}

func TestResolveRoutingPolicyProtocolsUsesCatalogWhenScopeMeansAllModels(t *testing.T) {
	w := &APIKeyCacheWriter{
		catalog: protocolCatalogStub{models: map[string]*biz.CatalogModel{
			"gpt-a":    {Slug: "gpt-a", APIProtocols: []string{biz.APIProtocolOpenAIResponses}},
			"claude-a": {Slug: "claude-a", APIProtocols: []string{biz.APIProtocolAnthropicMessages}},
		}},
		log: log.NewHelper(log.NewStdLogger(io.Discard)),
	}
	got, err := w.resolveRoutingPolicyProtocols(context.Background(), &biz.RoutingPolicy{
		Status: biz.RoutingStatusActive, FallbackMode: biz.FallbackModeAuto,
	})
	if err != nil {
		t.Fatalf("resolveRoutingPolicyProtocols() error = %v", err)
	}
	if len(got) != 2 || len(got["gpt-a"]) != 1 || len(got["claude-a"]) != 1 {
		t.Fatalf("model protocols = %#v, want all catalog models", got)
	}
}

func TestResolveRoutingPolicyProtocolsReturnsCatalogErrorForUnrestrictedAutoMode(t *testing.T) {
	wantErr := errors.New("catalog unavailable")
	w := &APIKeyCacheWriter{
		catalog: protocolCatalogStub{listErr: wantErr},
		log:     log.NewHelper(log.NewStdLogger(io.Discard)),
	}

	got, err := w.resolveRoutingPolicyProtocols(context.Background(), &biz.RoutingPolicy{
		Status: biz.RoutingStatusActive, FallbackMode: biz.FallbackModeAuto,
	})
	if !errors.Is(err, wantErr) {
		t.Fatalf("resolveRoutingPolicyProtocols() error = %v, want %v", err, wantErr)
	}
	if got != nil {
		t.Fatalf("model protocols = %#v, want nil on catalog failure", got)
	}
}

type metadataInventoryStub struct{ models []*biz.CatalogModel }

func (s *metadataInventoryStub) AuthorizedModels(context.Context) ([]*biz.CatalogModel, error) {
	return s.models, nil
}

func TestHydrateProjectsAndRefreshesModelMetadata(t *testing.T) {
	db, mock := newGatewaySettlementMock(t)
	server := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	inventory := &metadataInventoryStub{models: []*biz.CatalogModel{
		{Slug: "model-a", Family: "OpenAI", APIProtocols: []string{"openai_responses"}},
		{Slug: "model-b", Family: "Other", APIProtocols: []string{"openai_responses"}},
	}}
	writer := &APIKeyCacheWriter{
		data:   &Data{primary: db},
		cache:  apikeycache.NewClient(rdb, log.NewStdLogger(io.Discard)),
		models: inventory,
		log:    log.NewHelper(log.NewStdLogger(io.Discard)),
	}
	expect := func() {
		mock.ExpectQuery(`SELECT \* FROM "api_keys"`).WillReturnRows(sqlmock.NewRows([]string{"id", "scope_type", "scope_id", "status", "secret_hash"}).AddRow(42, "project", 9, "active", "hash"))
		mock.ExpectQuery(`SELECT count\(\*\) FROM "projects"`).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
		mock.ExpectQuery(`SELECT \* FROM "platform_settings"`).WillReturnRows(sqlmock.NewRows([]string{"id", "settings", "timezone"}).AddRow(1, `{"premium_model_guard_enabled":true,"premium_models":["model-a"]}`, "UTC"))
		mock.ExpectQuery(`SELECT \* FROM "api_key_secret_history"`).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	}
	ctx := context.Background()
	expect()
	if _, err := writer.hydrateReplacingHashesForTimezoneUnlocked(ctx, 42, nil, nil); err != nil {
		t.Fatal(err)
	}
	raw := rdb.HGet(ctx, "rl:apikey:42:cfg", "model_metadata").Val()
	var got map[string]apikeycache.ModelMetadata
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("metadata %q: %v", raw, err)
	}
	if len(got) != 1 || got["model-a"].OwnedBy != "OpenAI" {
		t.Fatalf("metadata = %s", raw)
	}
	inventory.models[0].Family = "Updated"
	expect()
	if _, err := writer.hydrateReplacingHashesForTimezoneUnlocked(ctx, 42, nil, nil); err != nil {
		t.Fatal(err)
	}
	raw = rdb.HGet(ctx, "rl:apikey:42:cfg", "model_metadata").Val()
	if err := json.Unmarshal([]byte(raw), &got); err != nil || got["model-a"].OwnedBy != "Updated" {
		t.Fatalf("refreshed metadata = %s, %v", raw, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

type metadataSupplyStub struct{}

func (metadataSupplyStub) SupplyProjection(context.Context) (bool, []string, map[string][]string, error) {
	return true, []string{"catalog", "supply", "filtered", "Lyra/example"}, map[string][]string{"catalog": {"openai_responses"}, "supply": {"openai_responses"}, "filtered": {"openai_responses"}, "Lyra/example": {"openai_responses"}}, nil
}

func TestHydrateSupplyMetadataAndReadFailure(t *testing.T) {
	db, mock := newGatewaySettlementMock(t)
	server := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	inventory := &metadataInventoryStub{models: []*biz.CatalogModel{{Slug: "catalog", Family: "Catalog owner", ContextWindow: 100, PublishTimestamp: 123, APIProtocols: []string{"openai_responses"}}, {Slug: "Lyra/example", Family: "Lyra", ContextWindow: 42, APIProtocols: []string{"openai_responses"}}}}
	writer := &APIKeyCacheWriter{
		data:   &Data{primary: db},
		cache:  apikeycache.NewClient(rdb, log.NewStdLogger(io.Discard)),
		models: inventory,
		supply: metadataSupplyStub{},
		log:    log.NewHelper(log.NewStdLogger(io.Discard)),
	}
	expectBase := func() {
		mock.ExpectQuery(`SELECT \* FROM "api_keys"`).WillReturnRows(sqlmock.NewRows([]string{"id", "scope_type", "scope_id", "status", "secret_hash"}).AddRow(42, "project", 9, "active", "hash"))
		mock.ExpectQuery(`SELECT count\(\*\) FROM "projects"`).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
		mock.ExpectQuery(`SELECT \* FROM "platform_settings"`).WillReturnRows(sqlmock.NewRows([]string{"id", "settings", "timezone"}).AddRow(1, `{"premium_model_guard_enabled":true,"premium_models":["catalog","supply","Lyra/example"]}`, "UTC"))
	}
	ctx := context.Background()
	expectBase()
	created := time.Unix(1700000000, 0).UTC()
	mock.ExpectQuery(`SELECT "id","slug","manufacturer","context_window","employee_input_price","employee_output_price","employee_cached_input_price","employee_cache_write_price","created_at" FROM "supply_models"`).WithArgs("catalog", "supply").WillReturnRows(sqlmock.NewRows([]string{"id", "slug", "manufacturer", "context_window", "employee_input_price", "employee_output_price", "employee_cached_input_price", "employee_cache_write_price", "created_at"}).AddRow(1, "catalog", " Supply owner ", 200, "1.125", "2", "0.1", nil, created).AddRow(2, "supply", "Maker", 0, "0.000000000000000001", "3", "0", nil, created))
	mock.ExpectQuery(`SELECT m.slug, p.protocol, p.base_url, p.base_urls, o.protocols, o.max_input_tokens, o.max_output_tokens, o.max_billable_input_tokens, o.weight, o.output_price, o.cache_write_price, m.employee_output_price, m.employee_cache_write_price, m.exposed_protocols, o.cache_write_pricing_contract.* FROM supply_model_offers AS o`).WithArgs("catalog", "supply").WillReturnRows(sqlmock.NewRows([]string{"slug", "protocol", "base_url", "base_urls", "protocols", "max_input_tokens", "max_output_tokens"}).AddRow("supply", "openai", "https://example.com/v1", nil, `[]`, 16000, 4000).AddRow("supply", "openai", "https://example.com/v1", nil, `[]`, 8000, 2000).AddRow("supply", "openai", "https://example.com/v1", nil, `["openai_responses"]`, 12000, 5000).AddRow("supply", "anthropic", "https://example.com", nil, `["anthropic_messages"]`, 10, 10))
	mock.ExpectQuery(`SELECT \* FROM "api_key_secret_history"`).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	if _, err := writer.hydrateReplacingHashesForTimezoneUnlocked(ctx, 42, nil, nil); err != nil {
		t.Fatal(err)
	}
	before, err := rdb.HGetAll(ctx, "rl:apikey:42:cfg").Result()
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]apikeycache.ModelMetadata
	if err := json.Unmarshal([]byte(before["model_metadata"]), &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got["Lyra/example"].OwnedBy != "Lyra" || got["Lyra/example"].ContextWindow != 42 || got["catalog"].OwnedBy != "Supply owner" || got["catalog"].ContextWindow != 200 || got["catalog"].Created != 123 || got["supply"].OwnedBy != "Maker" || got["supply"].ContextWindow != 8000 || got["supply"].MaxInputTokens != 8000 || got["supply"].MaxOutputTokens != 2000 || got["supply"].Created != 1700000000 || got["supply"].Capabilities == nil || got["supply"].TimeRangePrices == nil || !strings.Contains(string(got["supply"].PricingHeadline), `"input_usd_per_1m":0.000000000000000001`) {
		t.Fatalf("metadata = %s", before["model_metadata"])
	}
	want := map[string][]apikeycache.ModelProtocolLimits{"openai_responses": {{MaxInputTokens: 12000, MaxOutputTokens: 5000}, {MaxInputTokens: 16000, MaxOutputTokens: 4000}}}
	if limits := got["supply"].ProtocolLimits; limits == nil || !reflect.DeepEqual(*limits, want) {
		t.Fatalf("supply protocol limits = %v", limits)
	}
	if limits := got["catalog"].ProtocolLimits; limits == nil || len(*limits) != 0 || got["Lyra/example"].ProtocolLimits != nil {
		t.Fatalf("empty and absent protocol limits were conflated: %s", before["model_metadata"])
	}
	expectBase()
	mock.ExpectQuery(`SELECT "id","slug","manufacturer","context_window","employee_input_price","employee_output_price","employee_cached_input_price","employee_cache_write_price","created_at" FROM "supply_models"`).WithArgs("catalog", "supply").WillReturnError(errors.New("database unavailable"))
	if _, err := writer.hydrateReplacingHashesForTimezoneUnlocked(ctx, 42, nil, nil); err == nil {
		t.Fatal("expected metadata read failure")
	}
	after, err := rdb.HGetAll(ctx, "rl:apikey:42:cfg").Result()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("snapshot changed after failed read")
	}
	expectBase()
	mock.ExpectQuery(`SELECT "id","slug","manufacturer","context_window","employee_input_price","employee_output_price","employee_cached_input_price","employee_cache_write_price","created_at" FROM "supply_models"`).WithArgs("catalog", "supply").WillReturnRows(sqlmock.NewRows([]string{"id", "slug", "manufacturer", "context_window", "employee_input_price", "employee_output_price", "employee_cached_input_price", "employee_cache_write_price", "created_at"}).AddRow(2, "supply", "Maker", 0, "1", "2", "0", nil, created))
	mock.ExpectQuery(`SELECT m.slug, p.protocol, p.base_url, p.base_urls, o.protocols, o.max_input_tokens, o.max_output_tokens, o.max_billable_input_tokens, o.weight, o.output_price, o.cache_write_price, m.employee_output_price, m.employee_cache_write_price, m.exposed_protocols, o.cache_write_pricing_contract.* FROM supply_model_offers AS o`).WithArgs("catalog", "supply").WillReturnError(errors.New("offers unavailable"))
	if _, err := writer.hydrateReplacingHashesForTimezoneUnlocked(ctx, 42, nil, nil); err == nil {
		t.Fatal("expected offer read failure")
	}
	after, err = rdb.HGetAll(ctx, "rl:apikey:42:cfg").Result()
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("snapshot changed after failed offer read: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
