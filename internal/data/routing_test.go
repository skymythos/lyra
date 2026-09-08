package data

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestRoutingRuleReadsCanonicalChainsBeforeLegacy(t *testing.T) {
	row := &RoutingRule{
		AllowedModels:  []byte(`["gpt-a"]`),
		FallbackMode:   biz.FallbackModeExplicit,
		FallbackChains: []byte(`[{"primary_model":"gpt-a","fallback_models":["gpt-b"]}]`),
		FallbackModels: []byte(`["gpt-legacy"]`),
	}
	got := toRoutingPolicy(row)
	want := []biz.FallbackChain{{PrimaryModel: "gpt-a", FallbackModels: []string{"gpt-b"}}}
	if !reflect.DeepEqual(got.FallbackChains, want) {
		t.Fatalf("fallback chains = %#v, want %#v", got.FallbackChains, want)
	}
}

func TestRoutingRuleFallsBackToLegacyChain(t *testing.T) {
	row := &RoutingRule{
		AllowedModels:  []byte(`["gpt-a","gpt-b"]`),
		FallbackMode:   biz.FallbackModeExplicit,
		FallbackChains: []byte(`[]`),
		FallbackModels: []byte(`["gpt-a","gpt-b","gpt-c"]`),
	}
	got := toRoutingPolicy(row)
	want := []biz.FallbackChain{{PrimaryModel: "gpt-a", FallbackModels: []string{"gpt-b", "gpt-c"}}}
	if !reflect.DeepEqual(got.FallbackChains, want) {
		t.Fatalf("fallback chains = %#v, want %#v", got.FallbackChains, want)
	}
}

func TestRoutingRuleMalformedCanonicalChainsFailClosed(t *testing.T) {
	row := &RoutingRule{
		AllowedModels:  []byte(`["gpt-a"]`),
		FallbackMode:   biz.FallbackModeExplicit,
		FallbackChains: []byte(`{"not":"an-array"}`),
		FallbackModels: []byte(`["gpt-legacy"]`),
	}
	if got := toRoutingPolicy(row).FallbackChains; len(got) != 0 {
		t.Fatalf("malformed canonical chains revived legacy chain: %#v", got)
	}
}

func TestRoutingRuleNewWritesClearLegacyFallbackModels(t *testing.T) {
	row := toRoutingRule(&biz.RoutingPolicy{
		APIKeyScope: biz.RoutingAPIKeyScopeAll, Priority: 250,
		AllowedModels: []string{"gpt-a"}, FallbackMode: biz.FallbackModeExplicit,
		FallbackChains: []biz.FallbackChain{{PrimaryModel: "gpt-a", FallbackModels: []string{"gpt-b"}}},
	})
	if row.APIKeyScope != biz.RoutingAPIKeyScopeAll || row.Priority != 250 {
		t.Fatalf("scope/priority = %q/%d", row.APIKeyScope, row.Priority)
	}
	if string(row.FallbackModels) != "[]" {
		t.Fatalf("legacy fallback models = %s, want []", row.FallbackModels)
	}
	if string(row.FallbackChains) != `[{"primary_model":"gpt-a","fallback_models":["gpt-b"]}]` {
		t.Fatalf("fallback chains = %s", row.FallbackChains)
	}
}

func TestRoutingPolicyListFiltersCountsAndPages(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB, PreferSimpleProtocol: true}), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatal(err)
	}
	repo := &routingRepo{data: &Data{primary: db}}
	now := time.Now()
	like := "%prod%"
	mock.ExpectQuery(`SELECT count\(\*\) FROM "routing_rules" WHERE workspace_id = \$1 AND LOWER\(name\) LIKE \$2 AND status = \$3`).
		WithArgs(int64(10), like, biz.RoutingStatusActive).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(3))
	mock.ExpectQuery(`SELECT \* FROM "routing_rules" WHERE workspace_id = \$1 AND LOWER\(name\) LIKE \$2 AND status = \$3 ORDER BY priority DESC,id ASC LIMIT \$4 OFFSET \$5`).
		WithArgs(int64(10), like, biz.RoutingStatusActive, 1, 1).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "workspace_id", "name", "status", "api_key_scope", "priority",
			"allowed_models", "fallback_mode", "fallback_chains", "fallback_models",
			"version", "created_at", "updated_at",
		}).AddRow(
			int64(7), int64(10), "Production", biz.RoutingStatusActive,
			biz.RoutingAPIKeyScopeAll, 100, []byte(`[]`), biz.FallbackModeAuto,
			[]byte(`[]`), []byte(`[]`), 1, now, now,
		))

	items, total, err := repo.ListByWorkspace(context.Background(), 10, biz.RoutingPolicyFilter{
		Query: " Prod ", Status: biz.RoutingStatusActive,
	}, 1, 1)
	if err != nil {
		t.Fatalf("ListByWorkspace: %v", err)
	}
	if total != 3 || len(items) != 1 || items[0].ID != 7 {
		t.Fatalf("result = (%d, %+v)", total, items)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestRoutingPolicyResolverUsesPrioritySpecificityAndStableID(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB, PreferSimpleProtocol: true}), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatal(err)
	}
	repo := &routingRepo{data: &Data{primary: db}}

	mock.ExpectQuery(`SELECT "workspace_id" FROM "api_keys"`).
		WithArgs(int64(55), 1).
		WillReturnRows(sqlmock.NewRows([]string{"workspace_id"}).AddRow(int64(10)))
	now := time.Now()
	mock.ExpectQuery(`SELECT .* FROM "routing_rules" LEFT JOIN routing_policy_bindings AS rpb .* ORDER BY routing_rules\.priority DESC,CASE WHEN routing_rules\.api_key_scope = 'selected' THEN 0 ELSE 1 END ASC,routing_rules\.id ASC`).
		WithArgs(int64(55), int64(10), biz.RoutingStatusActive, biz.RoutingAPIKeyScopeAll, biz.RoutingAPIKeyScopeSelected, 1).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "workspace_id", "name", "status", "api_key_scope", "priority",
			"allowed_models", "fallback_mode", "fallback_chains", "fallback_models",
			"version", "created_at", "updated_at",
		}).AddRow(
			int64(7), int64(10), "selected override", biz.RoutingStatusActive,
			biz.RoutingAPIKeyScopeSelected, 300, []byte(`[]`), biz.FallbackModeAuto,
			[]byte(`[]`), []byte(`[]`), 1, now, now,
		))

	policy, err := repo.GetPolicyForAPIKey(context.Background(), 55)
	if err != nil {
		t.Fatalf("GetPolicyForAPIKey: %v", err)
	}
	if policy == nil || policy.ID != 7 || policy.Priority != 300 {
		t.Fatalf("resolved policy = %#v", policy)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestRoutingPolicyUpdateMapsConcurrentDeleteToNotFound(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB, PreferSimpleProtocol: true}), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatal(err)
	}
	repo := &routingRepo{data: &Data{primary: db}}

	mock.ExpectBegin()
	mock.ExpectExec(`UPDATE "routing_rules"`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectRollback()

	policy, err := repo.Update(context.Background(), &biz.RoutingPolicy{
		ID: 7, WorkspaceID: 10, Name: "deleted concurrently", Status: biz.RoutingStatusActive,
		APIKeyScope: biz.RoutingAPIKeyScopeSelected, Priority: 100,
		FallbackMode: biz.FallbackModeAuto, Version: 2, UpdatedAt: time.Now(),
	}, nil)
	if err != nil || policy != nil {
		t.Fatalf("Update after concurrent delete = (%#v, %v), want (nil, nil)", policy, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
