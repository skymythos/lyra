//go:build integration

package data

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/data/apikeycache"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/redis/go-redis/v9"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

type admissionIntegrationCatalog struct{}

func (admissionIntegrationCatalog) List(context.Context, biz.ModelFilter) ([]*biz.CatalogModel, error) {
	return []*biz.CatalogModel{{
		Slug: "gpt-test", APIProtocols: []string{biz.APIProtocolOpenAIResponses},
	}}, nil
}
func (admissionIntegrationCatalog) Top(context.Context, string, int) ([]*biz.CatalogModel, error) {
	return nil, nil
}
func (admissionIntegrationCatalog) Get(context.Context, string) (*biz.CatalogModel, error) {
	return nil, nil
}

type integrationModelInventory struct {
	catalog admissionIntegrationCatalog
}

func (i integrationModelInventory) AuthorizedModels(ctx context.Context, _ int64) ([]*biz.CatalogModel, error) {
	return i.catalog.List(ctx, biz.ModelFilter{})
}

func TestAdminAdjustBalancePostgresRedisEndToEnd(t *testing.T) {
	pgDSN := strings.TrimSpace(os.Getenv("PLATFORM_TEST_POSTGRES_DSN"))
	redisAddr := strings.TrimSpace(os.Getenv("PLATFORM_TEST_REDIS_ADDR"))
	if pgDSN == "" || redisAddr == "" {
		t.Fatal("PLATFORM_TEST_POSTGRES_DSN and PLATFORM_TEST_REDIS_ADDR are required")
	}

	silentGORM := gormlogger.Default.LogMode(gormlogger.Silent)
	admin, err := gorm.Open(postgres.Open(pgDSN), &gorm.Config{Logger: silentGORM})
	if err != nil {
		t.Fatal(err)
	}
	schema := fmt.Sprintf("admin_balance_%d", time.Now().UnixNano())
	if err := admin.Exec(`CREATE SCHEMA "` + schema + `"`).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Exec(`DROP SCHEMA IF EXISTS "` + schema + `" CASCADE`).Error })

	db, err := gorm.Open(postgres.Open(withSearchPath(t, pgDSN, schema)), &gorm.Config{Logger: silentGORM})
	if err != nil {
		t.Fatal(err)
	}
	schemaSQL, err := os.ReadFile("../../migrations/001_schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(string(schemaSQL)).Error; err != nil {
		t.Fatalf("apply canonical schema: %v", err)
	}
	seedAdmissionIntegrationRows(t, db)

	rdb := redis.NewClient(&redis.Options{Addr: redisAddr, DB: 14})
	t.Cleanup(func() {
		_ = rdb.FlushDB(context.Background()).Err()
		_ = rdb.Close()
	})
	if err := rdb.FlushDB(context.Background()).Err(); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	logger := log.NewStdLogger(io.Discard)
	data := &Data{primary: db, analytics: db, rdb: rdb}
	cache := apikeycache.NewClient(rdb, logger)
	catalog := admissionIntegrationCatalog{}
	writer := NewAPIKeyCacheWriter(data, cache, nil, catalog, integrationModelInventory{catalog: catalog}, nil, logger)
	syncRepo := NewWalletAdmissionSyncRepo(data)
	billing := &billingRepo{data: data, log: log.NewHelper(logger)}

	change, err := billing.AdjustBalance(ctx, 2, "-1", "manual correction")
	if err != nil {
		t.Fatal(err)
	}
	if change.BeforeUSD != "1" || change.AfterUSD != "0" {
		t.Fatalf("zero adjustment = %+v", change)
	}
	assertSQLCount(t, db, `SELECT count(*) FROM wallets WHERE workspace_id = 2 AND balance_usd = 0 AND balance_usd_cents = 0 AND version = 1`, 1)
	runAdmissionWorkerUntil(t, biz.NewWalletAdmissionSyncWorker(syncRepo, writer, logger), func() bool {
		return rdb.HGet(ctx, "rl:apikey:4:cfg", "balance_positive").Val() == "false"
	})

	change, err = billing.AdjustBalance(ctx, 2, "0.01", "manual correction")
	if err != nil {
		t.Fatal(err)
	}
	if change.BeforeUSD != "0" || change.AfterUSD != "0.01" {
		t.Fatalf("positive adjustment = %+v", change)
	}
	assertSQLCount(t, db, `SELECT count(*) FROM wallets WHERE workspace_id = 2 AND balance_usd = 0.01 AND balance_usd_cents = 1 AND version = 2`, 1)
	runAdmissionWorkerUntil(t, biz.NewWalletAdmissionSyncWorker(syncRepo, writer, logger), func() bool {
		return rdb.HGet(ctx, "rl:apikey:4:cfg", "balance_positive").Val() == "true"
	})
	assertSQLCount(t, db, `SELECT count(*) FROM event_outbox WHERE aggregate = 'wallet_admission' AND processed_at IS NULL`, 0)
}

func TestWalletAdmissionPostgresRedisEndToEnd(t *testing.T) {
	pgDSN := strings.TrimSpace(os.Getenv("PLATFORM_TEST_POSTGRES_DSN"))
	redisAddr := strings.TrimSpace(os.Getenv("PLATFORM_TEST_REDIS_ADDR"))
	if pgDSN == "" || redisAddr == "" {
		t.Fatal("PLATFORM_TEST_POSTGRES_DSN and PLATFORM_TEST_REDIS_ADDR are required")
	}

	silentGORM := gormlogger.Default.LogMode(gormlogger.Silent)
	admin, err := gorm.Open(postgres.Open(pgDSN), &gorm.Config{Logger: silentGORM})
	if err != nil {
		t.Fatal(err)
	}
	schema := fmt.Sprintf("balance_admission_%d", time.Now().UnixNano())
	if err := admin.Exec(`CREATE SCHEMA "` + schema + `"`).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Exec(`DROP SCHEMA IF EXISTS "` + schema + `" CASCADE`).Error })

	db, err := gorm.Open(postgres.Open(withSearchPath(t, pgDSN, schema)), &gorm.Config{Logger: silentGORM})
	if err != nil {
		t.Fatal(err)
	}
	schemaSQL, err := os.ReadFile("../../migrations/001_schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(string(schemaSQL)).Error; err != nil {
		t.Fatalf("apply canonical schema: %v", err)
	}

	rdb := redis.NewClient(&redis.Options{Addr: redisAddr, DB: 15})
	t.Cleanup(func() {
		_ = rdb.FlushDB(context.Background()).Err()
		_ = rdb.Close()
	})
	if err := rdb.FlushDB(context.Background()).Err(); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	seedAdmissionIntegrationRows(t, db)
	data := &Data{primary: db, analytics: db, rdb: rdb}
	logger := log.NewStdLogger(io.Discard)
	cache := apikeycache.NewClient(rdb, logger)
	catalog := admissionIntegrationCatalog{}
	writer := NewAPIKeyCacheWriter(data, cache, nil, catalog, integrationModelInventory{catalog: catalog}, nil, logger)
	syncRepo := NewWalletAdmissionSyncRepo(data)

	billing := &billingRepo{data: data, log: log.NewHelper(logger)}
	posted, err := billing.PostTopup(ctx, 55, 66)
	if err != nil || !posted {
		t.Fatalf("PostTopup = (%v, %v), want (true, nil)", posted, err)
	}
	assertSQLCount(t, db, `SELECT count(*) FROM wallets WHERE workspace_id = 2 AND balance_usd = 11 AND refundable_balance_usd = 10`, 1)
	assertSQLCount(t, db, `SELECT count(*) FROM event_outbox WHERE id = 66 AND aggregate = 'wallet_admission'`, 1)

	if _, err := billing.PostTopup(ctx, 56, 66); err == nil {
		t.Fatal("second topup with duplicate outbox id succeeded, want rollback")
	}
	assertSQLCount(t, db, `SELECT count(*) FROM wallets WHERE workspace_id = 2 AND balance_usd = 11`, 1)
	assertSQLCount(t, db, `SELECT count(*) FROM topup_sessions WHERE id = 56 AND status = 'pending'`, 1)

	runAdmissionWorkerUntil(t, biz.NewWalletAdmissionSyncWorker(syncRepo, writer, logger), func() bool {
		return rdb.HGet(ctx, "rl:apikey:4:cfg", "balance_positive").Val() == "true"
	})

	report := biz.GatewayReportInput{
		RequestID: "77777777-7777-7777-7777-777777777777", UpstreamRequestID: "resource-request-2051123456789012345", WorkspaceID: 2,
		APIKeyID: 4, MemberID: 3, UserID: 1, Model: "gpt-test",
		Family: "openai", Vendor: "test", BillingType: "credit_balance",
		CostUsdCents: 1100, CostUSD: "11", OK: true, Ts: time.Now().UTC(),
	}
	payload, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	gateway := &gatewayRepo{data: data, log: log.NewHelper(logger)}
	if err := gateway.EnqueueUsage(ctx, &biz.OutboxEvent{
		ID: 70, Aggregate: "usage", AggregateID: report.RequestID,
		Event: "usage.reported", Payload: payload, NextAttemptAt: time.Now().UTC(),
		WorkspaceType: biz.WorkspaceTypePersonal, UsageTs: report.Ts,
	}); err != nil {
		t.Fatal(err)
	}
	ingester := &usageIngestRepo{data: data, log: log.NewHelper(logger)}
	if processed, err := ingester.IngestBatch(ctx, 100, biz.ValidateUsageOutboxPayload); err != nil || processed != 1 {
		t.Fatalf("IngestBatch = (%d, %v), want (1, nil)", processed, err)
	}
	finalizedEvent := biz.BillingFinalizedEvent{
		EventID: "bill-2051123456789012345", EventType: "billing.finalized", SchemaVersion: 1,
		PublishedAt: time.Now().UTC(),
		Billing: biz.BillingFinalizedPayload{
			RequestID: report.UpstreamRequestID, APIType: "chat", ModelCode: report.Model,
			RequestTime: report.Ts, BilledAt: time.Now().UTC(), Currency: "USD", TotalAmount: "11",
		},
	}
	finalizedEvent.RawPayload, err = json.Marshal(finalizedEvent)
	if err != nil {
		t.Fatal(err)
	}
	finalizationRepo := &billingFinalizationRepo{data: data, log: log.NewHelper(logger)}
	if _, err := finalizationRepo.LoadBillingContext(ctx, finalizedEvent); err != nil {
		t.Fatalf("LoadBillingContext: %v", err)
	}
	if _, err := finalizationRepo.CommitBillingFinalization(ctx, &biz.BillingFinalizationInput{
		Event: finalizedEvent, AdmissionEventID: 71, DiscountOffPercent: "0",
		DiscountedTotalUSD: "11", BillingBreakdown: json.RawMessage(`{"source":"apigo"}`),
	}); err != nil {
		t.Fatalf("CommitBillingFinalization: %v", err)
	}
	assertSQLCount(t, db, `SELECT count(*) FROM wallets WHERE workspace_id = 2 AND balance_usd = 0 AND refundable_balance_usd = 0`, 1)

	failedRDB := redis.NewClient(&redis.Options{
		Addr: "127.0.0.1:1", DialTimeout: time.Millisecond,
		ReadTimeout: time.Millisecond, WriteTimeout: time.Millisecond,
	})
	t.Cleanup(func() { _ = failedRDB.Close() })
	failedWriter := NewAPIKeyCacheWriter(
		data, apikeycache.NewClient(failedRDB, logger), nil, catalog, integrationModelInventory{catalog: catalog}, nil, logger,
	)
	var pendingAdmission int64
	if err := db.Raw(`SELECT count(*) FROM event_outbox WHERE aggregate = 'wallet_admission' AND processed_at IS NULL`).Scan(&pendingAdmission).Error; err != nil {
		t.Fatal(err)
	}
	if pendingAdmission < 1 {
		t.Fatal("settlement did not enqueue wallet admission invalidation")
	}
	runAdmissionWorkerUntil(t, biz.NewWalletAdmissionSyncWorker(syncRepo, failedWriter, logger), func() bool {
		var count int64
		db.Raw(`SELECT count(*) FROM event_outbox WHERE aggregate = 'wallet_admission' AND processed_at IS NULL AND attempt > 0`).Scan(&count)
		return count == pendingAdmission
	})
	if got := rdb.HGet(ctx, "rl:apikey:4:cfg", "balance_positive").Val(); got != "true" {
		t.Fatalf("balance_positive changed during Redis outage: %q", got)
	}

	if err := db.Exec(`UPDATE event_outbox SET next_attempt_at = now() WHERE aggregate = 'wallet_admission' AND processed_at IS NULL`).Error; err != nil {
		t.Fatal(err)
	}
	runAdmissionWorkerUntil(t, biz.NewWalletAdmissionSyncWorker(syncRepo, writer, logger), func() bool {
		return rdb.HGet(ctx, "rl:apikey:4:cfg", "balance_positive").Val() == "false"
	})
	assertSQLCount(t, db, `SELECT count(*) FROM event_outbox WHERE aggregate = 'wallet_admission' AND processed_at IS NULL`, 0)

	insertAdmissionEvent(t, db, 80, 2)
	insertAdmissionEvent(t, db, 81, 2)
	var wg sync.WaitGroup
	claimed := make(chan int64, 2)
	errs := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			events, err := syncRepo.ClaimWalletAdmissionSync(ctx, 1)
			if err != nil {
				errs <- err
				return
			}
			if len(events) != 1 {
				errs <- fmt.Errorf("claimed %d events, want 1", len(events))
				return
			}
			claimed <- events[0].ID
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	close(claimed)
	seen := map[int64]bool{}
	for id := range claimed {
		seen[id] = true
	}
	if len(seen) != 2 || !seen[80] || !seen[81] {
		t.Fatalf("concurrent claims = %#v, want distinct 80 and 81", seen)
	}
}

func withSearchPath(t *testing.T, dsn, schema string) string {
	t.Helper()
	if parsed, err := url.Parse(dsn); err == nil && parsed.Scheme != "" {
		query := parsed.Query()
		query.Set("search_path", schema)
		parsed.RawQuery = query.Encode()
		return parsed.String()
	}
	return dsn + " search_path=" + schema
}

func seedAdmissionIntegrationRows(t *testing.T, db *gorm.DB) {
	t.Helper()
	statements := []string{
		`INSERT INTO users (id,email,email_normalized,password_hash,name) VALUES (1,'balance@test.local','balance@test.local','x','Balance')`,
		`INSERT INTO workspaces (id,type,label,owner_user_id,settings) VALUES (2,'personal','Balance',1,'{}')`,
		`INSERT INTO workspace_members (id,workspace_id,user_id,email,name,role,status) VALUES (3,2,1,'balance@test.local','Balance','owner','active')`,
		`INSERT INTO wallets (workspace_id,balance_usd_cents,balance_usd,refundable_balance_usd) VALUES (2,100,1,0)`,
		`INSERT INTO api_keys (id,workspace_id,member_id,owner_user_id,name,billing_type,secret_hash,secret_prefix,status) VALUES (4,2,3,1,'default','credit_balance','integration-secret-hash','sk-test','active')`,
		`INSERT INTO topup_sessions (id,workspace_id,stripe_session_id,amount_usd_cents,billing_email,status) VALUES (55,2,'cs_success',1000,'balance@test.local','pending')`,
		`INSERT INTO topup_sessions (id,workspace_id,stripe_session_id,amount_usd_cents,billing_email,status) VALUES (56,2,'cs_rollback',1000,'balance@test.local','pending')`,
	}
	for _, statement := range statements {
		if err := db.Exec(statement).Error; err != nil {
			t.Fatal(err)
		}
	}
}

func runAdmissionWorkerUntil(t *testing.T, worker *biz.WalletAdmissionSyncWorker, done func() bool) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := worker.Start(ctx); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for !done() && time.Now().Before(deadline) {
		time.Sleep(25 * time.Millisecond)
	}
	stopCtx, stopCancel := context.WithTimeout(context.Background(), time.Second)
	defer stopCancel()
	if err := worker.Stop(stopCtx); err != nil {
		t.Fatal(err)
	}
	if !done() {
		t.Fatal("worker did not converge before timeout")
	}
}

func assertSQLCount(t *testing.T, db *gorm.DB, query string, want int64) {
	t.Helper()
	var got int64
	if err := db.Raw(query).Scan(&got).Error; err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("query count = %d, want %d: %s", got, want, query)
	}
}

func insertAdmissionEvent(t *testing.T, db *gorm.DB, eventID, workspaceID int64) {
	t.Helper()
	if err := db.Transaction(func(tx *gorm.DB) error {
		return enqueueWalletAdmissionSync(tx, eventID, workspaceID)
	}); err != nil {
		t.Fatal(err)
	}
}
