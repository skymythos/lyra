//go:build integration

package data

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/configcrypt"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestGatewaySupplyUsageCostPostgresSettlement(t *testing.T) {
	db, repo := newGatewaySupplyCostIntegrationDB(t)
	ctx := context.Background()

	requestID := uuid.NewString()
	reservation := reserveGatewaySupplyUsage(t, ctx, repo, 12, requestID)
	in := gatewaySupplyReport(reservation.ReservationID, requestID, 12)
	settleGatewaySupplyUsage(t, db, in)
	if in.CostUSD != "0.000242" || in.OriginalCostUSD != "0.000242" || in.CostUsdCents != 1 || in.OriginalCostUsdCents == nil || *in.OriginalCostUsdCents != 1 {
		t.Fatalf("frozen supply cost = cost=%q original=%q cents=%d original_cents=%v", in.CostUSD, in.OriginalCostUSD, in.CostUsdCents, in.OriginalCostUsdCents)
	}
	assertGatewaySupplyUsage(t, db, in.RequestID, true, "settled", "0.000242", 12, 11, false)

	settleGatewaySupplyUsage(t, db, in)
	var usageCount, settleCount int64
	if err := db.Table("personal_usage_records").Where("workspace_id = ? AND request_id = ?", 10, in.RequestID).Count(&usageCount).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&WorkspaceSupplyLedger{}).Where("reservation_id = ? AND kind = 'settle'", reservation.ReservationID).Count(&settleCount).Error; err != nil {
		t.Fatal(err)
	}
	if usageCount != 1 || settleCount != 1 {
		t.Fatalf("replay duplicated usage=%d supply_settles=%d", usageCount, settleCount)
	}
}

func TestGatewaySupplyUsageCostPostgresUnknownConfirmationAndIndependentKey(t *testing.T) {
	db, repo := newGatewaySupplyCostIntegrationDB(t)
	ctx := context.Background()

	requestID := uuid.NewString()
	reservation := reserveGatewaySupplyUsage(t, ctx, repo, 13, requestID)
	in := gatewaySupplyReport(reservation.ReservationID, requestID, 13)
	in.DeliveryStatus = "unknown"
	in.OK = false
	settleGatewaySupplyUsage(t, db, in)
	assertGatewaySupplyUsage(t, db, in.RequestID, false, "unavailable", "0.000000000000000000", 13, 0, true)

	in.DeliveryStatus = "completed"
	in.OK = true
	settleGatewaySupplyUsage(t, db, in)
	assertGatewaySupplyUsage(t, db, in.RequestID, true, "settled", "0.000242", 13, 0, true)

	var key APIKey
	if err := db.Where("id = ?", 13).Take(&key).Error; err != nil {
		t.Fatal(err)
	}
	if key.MemberID != nil || key.OwnerUserID != nil {
		t.Fatalf("independent key ownership unexpectedly populated: member=%v user=%v", key.MemberID, key.OwnerUserID)
	}
}

func newGatewaySupplyCostIntegrationDB(t *testing.T) (*gorm.DB, biz.WorkspaceSupplyRepo) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("PLATFORM_TEST_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("PLATFORM_TEST_POSTGRES_DSN is required")
	}
	admin, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	schema := fmt.Sprintf("gateway_supply_cost_%d", time.Now().UnixNano())
	if err := admin.Exec(`CREATE SCHEMA "` + schema + `"`).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Exec(`DROP SCHEMA IF EXISTS "` + schema + `" CASCADE`).Error })
	db, err := gorm.Open(postgres.Open(withSearchPath(t, dsn, schema)), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	schemaSQL, err := os.ReadFile("../../migrations/001_schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(string(schemaSQL)).Error; err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`INSERT INTO users(id,email,email_normalized,password_hash,name,default_workspace_id,status) VALUES (1,'supply@test.local','supply@test.local','x','Supply',10,'active')`,
		`INSERT INTO workspaces(id,type,label,owner_user_id,timezone) VALUES (10,'personal','Supply',1,'UTC')`,
		`INSERT INTO workspace_members(id,workspace_id,user_id,email,role,status,joined_at,day_limit_usd_cents,d7_limit_usd_cents,d30_limit_usd_cents,limits_anchor) VALUES (11,10,1,'supply@test.local','owner','active',now(),NULL,NULL,NULL,now())`,
		`INSERT INTO api_keys(id,workspace_id,member_id,owner_user_id,name,billing_type,secret_hash,secret_prefix,status,day_limit_usd_cents,d7_limit_usd_cents,d30_limit_usd_cents,limits_anchor) VALUES (12,10,11,1,'member','credit_balance','member-hash','sk-member','active',NULL,NULL,NULL,now())`,
		`INSERT INTO api_keys(id,workspace_id,member_id,owner_user_id,owner_kind,name,billing_type,secret_hash,secret_prefix,status,day_limit_usd_cents,d7_limit_usd_cents,d30_limit_usd_cents,limits_anchor) VALUES (13,10,NULL,NULL,'independent','independent','credit_balance','independent-hash','sk-independent','active',NULL,NULL,NULL,now())`,
	} {
		if err := db.Exec(statement).Error; err != nil {
			t.Fatal(err)
		}
	}
	return db, NewWorkspaceSupplyRepo(&Data{primary: db, analytics: db}, configcrypt.New(strings.Repeat("11", 32)))
}

func reserveGatewaySupplyUsage(t *testing.T, ctx context.Context, repo biz.WorkspaceSupplyRepo, apiKeyID int64, requestID string) *biz.WorkspaceSupplyReservation {
	t.Helper()
	provider, err := repo.UpsertProvider(ctx, biz.WorkspaceSupplyProvider{WorkspaceID: 10, Name: "Supply", Protocol: "openai", BaseURL: "https://example.com", APIKey: "secret", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	credit, err := money.ParseDecimal("0.01")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.CreditProvider(ctx, 10, provider.ID, credit, "credit-"+requestID); err != nil {
		t.Fatal(err)
	}
	model, err := repo.UpsertModel(ctx, biz.WorkspaceSupplyModel{WorkspaceID: 10, Slug: "supply-model", DisplayName: "Supply model"})
	if err != nil {
		t.Fatal(err)
	}
	input, _ := money.ParseDecimal("1")
	output, _ := money.ParseDecimal("2")
	cached, _ := money.ParseDecimal("0.5")
	if _, err := repo.UpsertOffer(ctx, biz.WorkspaceSupplyOffer{WorkspaceID: 10, ModelID: model.ID, ProviderID: provider.ID, UpstreamModel: "supply-model-v1", InputPrice: input, OutputPrice: output, CachedInputPrice: cached, Priority: 1, MaxInputTokens: 1000, MaxOutputTokens: 1000, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	reservation, err := repo.Reserve(ctx, biz.WorkspaceSupplyReserveInput{WorkspaceID: 10, APIKeyID: apiKeyID, RequestID: requestID, Model: "supply-model", Protocol: "openai_responses"})
	if err != nil {
		t.Fatal(err)
	}
	return reservation
}

func gatewaySupplyReport(reservationID, requestID string, apiKeyID int64) *biz.GatewayReportInput {
	in := &biz.GatewayReportInput{RequestID: requestID, SupplyReservationID: reservationID, ReportSchemaVersion: 2, ResourceStatus: "success", DeliveryStatus: "completed", UpstreamRequestID: "upstream-" + requestID, WorkspaceID: 10, APIKeyID: apiKeyID, BillingType: "credit_balance", Model: "supply-model", Family: "openai", Vendor: "supply", InputTokens: 100, OutputTokens: 50, CachedTokens: 20, ReasoningTokens: 10, CacheWrite5mTokens: 5, CacheWrite1hTokens: 7, OK: true, Ts: time.Now().UTC()}
	if apiKeyID == 12 {
		in.MemberID = 11
		in.UserID = 1
	}
	return in
}

func settleGatewaySupplyUsage(t *testing.T, db *gorm.DB, in *biz.GatewayReportInput) {
	t.Helper()
	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := settleSupplyUsageCost(tx, in); err != nil {
			return err
		}
		_, _, err := settleUsageWithResult(tx, in)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func assertGatewaySupplyUsage(t *testing.T, db *gorm.DB, requestID string, settled bool, billingStatus, cost string, apiKeyID, memberID int64, wantIndependentIdentity bool) {
	t.Helper()
	var record struct {
		Settled       bool
		BillingStatus string
		CostUSD       string `gorm:"column:cost_usd"`
		APIKeyID      int64
		MemberID      *int64
		UserID        *int64
	}
	if err := db.Table("personal_usage_records").Where("workspace_id = ? AND request_id = ?", 10, requestID).Take(&record).Error; err != nil {
		t.Fatal(err)
	}
	expectedCost, err := money.ParseDecimal(cost)
	if err != nil {
		t.Fatal(err)
	}
	actualCost, err := money.ParseDecimal(record.CostUSD)
	if err != nil {
		t.Fatal(err)
	}
	if record.Settled != settled || record.BillingStatus != billingStatus || actualCost.Cmp(expectedCost) != 0 || record.APIKeyID != apiKeyID {
		t.Fatalf("usage record = settled=%v status=%q cost=%q key=%d member=%v user=%v", record.Settled, record.BillingStatus, record.CostUSD, record.APIKeyID, record.MemberID, record.UserID)
	}
	if wantIndependentIdentity {
		if record.MemberID != nil || record.UserID != nil {
			t.Fatalf("independent key usage identity = member=%v user=%v", record.MemberID, record.UserID)
		}
	} else if record.MemberID == nil || *record.MemberID != memberID || record.UserID == nil || *record.UserID != 1 {
		t.Fatalf("member usage identity = member=%v user=%v", record.MemberID, record.UserID)
	}
}
