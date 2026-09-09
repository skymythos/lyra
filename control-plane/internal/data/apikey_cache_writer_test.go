package data

import (
	"context"
	"errors"
	"io"
	"reflect"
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

	mock.ExpectQuery(`SELECT \(ts AT TIME ZONE \$1\)::date::text AS day,.*FROM \(.*personal_usage_records.*enterprise_usage_records.*GROUP BY 1`).
		WithArgs(timezone, int64(7), int64(8), sqlmock.AnyArg(), int64(7), int64(8), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"day", "cents"}).AddRow("2026-07-26", int64(2)))
	mock.ExpectQuery(`SELECT date_trunc\('day', ts AT TIME ZONE 'UTC'\) AT TIME ZONE 'UTC' AS day,.*FROM \(.*personal_usage_records.*enterprise_usage_records.*GROUP BY 1`).
		WithArgs(int64(7), int64(8), sqlmock.AnyArg(), int64(7), int64(8), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"day", "cents"}).AddRow(utcDay(now), int64(3)))
	if err := writer.reconcileSpendWindow(context.Background(), 7, 8, timezone, now); err != nil {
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

func TestIncrSpendResolvesCurrentWorkspaceTimezoneAfterSettlement(t *testing.T) {
	db, mock := newGatewaySettlementMock(t)
	server := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	writer := &APIKeyCacheWriter{
		data:  &Data{primary: db},
		cache: apikeycache.NewClient(rdb, log.NewStdLogger(io.Discard)),
		log:   log.NewHelper(log.NewStdLogger(io.Discard)),
	}
	mock.ExpectQuery(`SELECT workspaces.id AS workspace_id, workspaces.timezone AS timezone FROM "workspaces" JOIN api_keys`).
		WithArgs(int64(8), 1).
		WillReturnRows(sqlmock.NewRows([]string{"workspace_id", "timezone"}).AddRow(int64(7), "Asia/Shanghai"))
	ts := time.Date(2026, 8, 3, 16, 30, 0, 0, time.UTC)
	if err := writer.cache.ActivateSpendProjection(context.Background(), 7, apikeycache.SpendProjection{Timezone: "America/New_York", Version: 1}); err != nil {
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

func TestWalletAdmissionAllowedUsesExactBalancePlusCreditLimitBoundary(t *testing.T) {
	tests := []struct {
		name        string
		balance     string
		creditLimit string
		want        bool
	}{
		{name: "positive balance without credit", balance: "1", creditLimit: "0", want: true},
		{name: "zero balance with positive credit", balance: "0", creditLimit: "10", want: true},
		{name: "negative balance within credit", balance: "-9.999999999999999999", creditLimit: "10", want: true},
		{name: "balance exactly exhausts credit", balance: "-10", creditLimit: "10", want: false},
		{name: "balance has crossed credit", balance: "-10.000000000000000001", creditLimit: "10", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := walletAdmissionAllowed(tt.balance, tt.creditLimit)
			if err != nil {
				t.Fatalf("walletAdmissionAllowed(%q, %q): %v", tt.balance, tt.creditLimit, err)
			}
			if got != tt.want {
				t.Fatalf("walletAdmissionAllowed(%q, %q) = %v, want %v", tt.balance, tt.creditLimit, got, tt.want)
			}
		})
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
