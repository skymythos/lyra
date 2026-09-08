//go:build integration

package data

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/configcrypt"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

func TestWorkspaceSupplyPostgresTransactions(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("PLATFORM_TEST_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("PLATFORM_TEST_POSTGRES_DSN is required")
	}
	admin, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: gormlogger.Default.LogMode(gormlogger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	schema := fmt.Sprintf("workspace_supply_%d", time.Now().UnixNano())
	if err := admin.Exec(`CREATE SCHEMA "` + schema + `"`).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Exec(`DROP SCHEMA IF EXISTS "` + schema + `" CASCADE`).Error })
	db, err := gorm.Open(postgres.Open(withSearchPath(t, dsn, schema)), &gorm.Config{Logger: gormlogger.Default.LogMode(gormlogger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	sql, err := os.ReadFile("../../migrations/001_schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(string(sql)).Error; err != nil {
		t.Fatal(err)
	}
	seed := []string{
		`INSERT INTO users(id,email,email_normalized,password_hash,name,default_workspace_id,status) VALUES (1,'a@example.com','a@example.com','x','A',10,'active')`,
		`INSERT INTO workspaces(id,type,label,owner_user_id,timezone) VALUES (10,'personal','A',1,'UTC'),(20,'personal','B',1,'UTC')`,
		`INSERT INTO workspace_members(id,workspace_id,user_id,email,role,status,joined_at,day_limit_usd_cents,d7_limit_usd_cents,d30_limit_usd_cents,limits_anchor) VALUES (11,10,1,'a@example.com','owner','active',now(),NULL,NULL,NULL,now()),(21,20,1,'a@example.com','owner','active',now(),NULL,NULL,NULL,now())`,
		`INSERT INTO api_keys(id,workspace_id,member_id,owner_user_id,name,billing_type,secret_hash,secret_prefix,status,day_limit_usd_cents,d7_limit_usd_cents,d30_limit_usd_cents,limits_anchor) VALUES (12,10,11,1,'k','credit_balance','h','sk','active',NULL,NULL,NULL,now())`,
	}
	for _, q := range seed {
		if err := db.Exec(q).Error; err != nil {
			t.Fatal(err)
		}
	}
	repo := NewWorkspaceSupplyRepo(&Data{primary: db, analytics: db}, configcrypt.New(strings.Repeat("11", 32)))
	ctx := context.Background()
	provider, err := repo.UpsertProvider(ctx, biz.WorkspaceSupplyProvider{WorkspaceID: 10, Name: "P", Protocol: "openai", BaseURL: "https://example.com", APIKey: "secret", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	amount, _ := money.ParseDecimal("0.002")
	credit, err := repo.CreditProvider(ctx, 10, provider.ID, amount, "credit-1")
	if err != nil {
		t.Fatal(err)
	}
	again, err := repo.CreditProvider(ctx, 10, provider.ID, amount, "credit-1")
	if err != nil || again.ID != credit.ID {
		t.Fatalf("credit replay: %+v %v", again, err)
	}
	model, err := repo.UpsertModel(ctx, biz.WorkspaceSupplyModel{WorkspaceID: 10, Slug: "local-model", DisplayName: "Local"})
	if err != nil {
		t.Fatal(err)
	}
	one, _ := money.ParseDecimal("1")
	offer, err := repo.UpsertOffer(ctx, biz.WorkspaceSupplyOffer{WorkspaceID: 10, ModelID: model.ID, ProviderID: provider.ID, UpstreamModel: "upstream-v1", InputPrice: one, OutputPrice: one, CachedInputPrice: one, Priority: 1, MaxInputTokens: 1000, MaxOutputTokens: 1000, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	requests := []string{uuid.NewString(), uuid.NewString()}
	results := make(chan *biz.WorkspaceSupplyReservation, 2)
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	for _, requestID := range requests {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			v, e := repo.Reserve(ctx, biz.WorkspaceSupplyReserveInput{WorkspaceID: 10, APIKeyID: 12, RequestID: id, Model: "local-model", Protocol: "openai_responses"})
			results <- v
			errs <- e
		}(requestID)
	}
	wg.Wait()
	close(results)
	close(errs)
	var reservation *biz.WorkspaceSupplyReservation
	successes := 0
	for v := range results {
		if v != nil && v.ReservationID != "" {
			reservation = v
			successes++
		}
	}
	failures := 0
	for e := range errs {
		if e != nil {
			failures++
		}
	}
	if successes != 1 || failures != 1 {
		t.Fatalf("concurrent reserve successes=%d failures=%d", successes, failures)
	}
	if _, err := repo.Reserve(ctx, biz.WorkspaceSupplyReserveInput{WorkspaceID: 20, APIKeyID: 12, RequestID: uuid.NewString(), Model: "local-model", Protocol: "openai_responses"}); err == nil {
		t.Fatal("cross-workspace reserve succeeded")
	}
	ten, _ := money.ParseDecimal("10")
	offer.InputPrice = ten
	if _, err := repo.UpsertOffer(ctx, *offer); err != nil {
		t.Fatal(err)
	}
	if err := repo.Settle(ctx, biz.WorkspaceSupplySettleInput{ReservationID: reservation.ReservationID, RequestID: requests[0], WorkspaceID: 10, InputTokens: 100, OutputTokens: 50, Outcome: biz.SupplyOutcomeSucceeded}); err != nil {
		// The successful goroutine may own the other request id.
		if err := repo.Settle(ctx, biz.WorkspaceSupplySettleInput{ReservationID: reservation.ReservationID, RequestID: requests[1], WorkspaceID: 10, InputTokens: 100, OutputTokens: 50, Outcome: biz.SupplyOutcomeSucceeded}); err != nil {
			t.Fatal(err)
		}
	}
	var stored WorkspaceSupplyReservation
	if err := db.Where("id=?", reservation.ReservationID).Take(&stored).Error; err != nil {
		t.Fatal(err)
	}
	if stored.SettledAmount == nil || stored.SettledAmount.String() != "0.00015" {
		t.Fatalf("price snapshot settlement=%v", stored.SettledAmount)
	}
	if err := repo.Settle(ctx, biz.WorkspaceSupplySettleInput{ReservationID: reservation.ReservationID, RequestID: stored.RequestID, WorkspaceID: 10, InputTokens: 100, OutputTokens: 50, Outcome: biz.SupplyOutcomeSucceeded}); err != nil {
		t.Fatal(err)
	}
	var settleCount int64
	db.Model(&WorkspaceSupplyLedger{}).Where("reservation_id=? AND kind='settle'", reservation.ReservationID).Count(&settleCount)
	if settleCount != 1 {
		t.Fatalf("settle ledger count=%d", settleCount)
	}
	creditMore, _ := money.ParseDecimal("1")
	if _, err := repo.CreditProvider(ctx, 10, provider.ID, creditMore, "credit-unknown"); err != nil {
		t.Fatal(err)
	}
	unknownRequest := uuid.NewString()
	unknown, err := repo.Reserve(ctx, biz.WorkspaceSupplyReserveInput{WorkspaceID: 10, APIKeyID: 12, RequestID: unknownRequest, Model: "local-model", Protocol: "openai_responses"})
	if err != nil {
		t.Fatal(err)
	}
	var beforeUnknown WorkspaceSupplyProvider
	if err := db.Where("id=?", provider.ID).Take(&beforeUnknown).Error; err != nil {
		t.Fatal(err)
	}
	if err := repo.Settle(ctx, biz.WorkspaceSupplySettleInput{ReservationID: unknown.ReservationID, RequestID: unknownRequest, WorkspaceID: 10, Outcome: biz.SupplyOutcomeUnknown}); err != nil {
		t.Fatal(err)
	}
	var afterUnknown WorkspaceSupplyProvider
	if err := db.Where("id=?", provider.ID).Take(&afterUnknown).Error; err != nil {
		t.Fatal(err)
	}
	if beforeUnknown.AvailableBalance.String() != afterUnknown.AvailableBalance.String() {
		t.Fatalf("unknown released reserved balance: before=%s after=%s", beforeUnknown.AvailableBalance.String(), afterUnknown.AvailableBalance.String())
	}
	var unknownCount int64
	db.Model(&WorkspaceSupplyLedger{}).Where("reservation_id=? AND kind='unknown'", unknown.ReservationID).Count(&unknownCount)
	if unknownCount != 1 {
		t.Fatalf("unknown ledger count=%d", unknownCount)
	}
}
