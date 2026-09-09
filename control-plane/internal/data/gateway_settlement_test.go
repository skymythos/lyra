package data

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func settleUsageForTest(db *gorm.DB, in *biz.GatewayReportInput) error {
	_, _, err := settleUsageWithResult(db, in)
	return err
}

func TestWorkspaceDayBoundsFollowCivilMidnightAcrossDST(t *testing.T) {
	start, end, err := workspaceDayBounds(time.Date(2026, 3, 8, 16, 0, 0, 0, time.UTC), "America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	if got := end.Sub(start); got != 23*time.Hour {
		t.Fatalf("spring-forward day length = %s, want 23h", got)
	}

	start, end, err = workspaceDayBounds(time.Date(2026, 11, 1, 17, 0, 0, 0, time.UTC), "America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	if got := end.Sub(start); got != 25*time.Hour {
		t.Fatalf("fall-back day length = %s, want 25h", got)
	}
}

func TestSettleUsageKeepsSuccessfulCallPendingAndRegistersAPIGORequest(t *testing.T) {
	db, mock := newGatewaySettlementMock(t)
	in := &biz.GatewayReportInput{
		RequestID: "11111111-1111-1111-1111-111111111111", UpstreamRequestID: "resource:req_01H/abc-XYZ",
		WorkspaceID: 7, APIKeyID: 8, BillingType: "credit_balance", Family: "openai",
		Ts: time.Date(2026, 7, 22, 8, 30, 12, 0, time.UTC), OK: true,
	}
	expectUsageTable(mock, in.WorkspaceID, biz.WorkspaceTypePersonal)
	expectUsageClaim(mock, in)
	mock.ExpectExec(`INSERT INTO "personal_usage_records"`).WillReturnResult(sqlmock.NewResult(0, 1))

	if err := settleUsageForTest(db, in); err != nil {
		t.Fatalf("settleUsage: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestSettleUsageChargesWebSearchWhileLLMRemainsPending(t *testing.T) {
	db, mock := newGatewaySettlementMock(t)
	in := &biz.GatewayReportInput{
		RequestID: "21111111-1111-1111-1111-111111111111", UpstreamRequestID: "resource:req-tool",
		WorkspaceID: 7, APIKeyID: 8, BillingType: "credit_balance", Family: "openai",
		Ts: time.Date(2026, 8, 29, 8, 30, 12, 0, time.UTC), OK: true,
		CostUSD: "0.01", CostUsdCents: 1, ToolSuccessfulCalls: 1,
		ToolOriginalCostUSD: "0.01", ToolCostUSD: "0.01", ToolBillingStatus: "settled",
		ToolBilling: &biz.BillingBreakdown{Currency: "USD", ChargedCostUSDExact: "0.01"},
	}
	expectUsageTable(mock, in.WorkspaceID, biz.WorkspaceTypePersonal)
	expectUsageClaim(mock, in)
	mock.ExpectExec(`INSERT INTO "personal_usage_records"`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE "wallets" SET`).WillReturnResult(sqlmock.NewResult(0, 1))

	if err := settleUsageForTest(db, in); err != nil {
		t.Fatalf("settleUsage: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestSettleUsageV3PersistsWebSearchWithoutCharging(t *testing.T) {
	db, mock := newGatewaySettlementMock(t)
	in := &biz.GatewayReportInput{
		RequestID: "31111111-1111-1111-1111-111111111111", UpstreamRequestID: "resource:req-tool-v3",
		ReportSchemaVersion: 3, ResourceStatus: "success", DeliveryStatus: "completed",
		WorkspaceID: 7, APIKeyID: 8, BillingType: "credit_balance", Family: "openai",
		Ts: time.Date(2026, 8, 31, 8, 30, 12, 0, time.UTC), OK: true, CostUSD: "0",
		ToolSuccessfulCalls: 1, ToolBillingStatus: "waiting_bill",
		ToolPricingSnapshot: json.RawMessage(`{"version":1,"tool_type":"web_search","unit_price_usd_exact":"10","price_unit":"1K_calls","pricing_type":"platform_fixed"}`),
	}
	expectUsageTable(mock, in.WorkspaceID, biz.WorkspaceTypePersonal)
	expectUsageClaim(mock, in)
	mock.ExpectExec(`INSERT INTO "personal_usage_records"`).WillReturnResult(sqlmock.NewResult(0, 1))

	if err := settleUsageForTest(db, in); err != nil {
		t.Fatalf("settleUsage: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestUsageRecordBillingStatusFollowsCallOutcome(t *testing.T) {
	for _, tc := range []struct {
		ok   bool
		want string
	}{{ok: true, want: "waiting_bill"}, {ok: false, want: "not_applicable"}} {
		record, err := usageRecordFromReport(&biz.GatewayReportInput{RequestID: "11111111-1111-1111-1111-111111111111", OK: tc.ok, CostUSD: "0"})
		if err != nil {
			t.Fatal(err)
		}
		if record.BillingStatus != tc.want {
			t.Fatalf("ok=%v billing_status=%q, want %q", tc.ok, record.BillingStatus, tc.want)
		}
	}
}

func TestUsageRecordKeepsIndependentToolSettlementState(t *testing.T) {
	record, err := usageRecordFromReport(&biz.GatewayReportInput{
		RequestID: "21111111-1111-1111-1111-111111111111", OK: true,
		CostUSD: "0.01", CostUsdCents: 1, ToolSuccessfulCalls: 1,
		ToolOriginalCostUSD: "0.01", ToolCostUSD: "0.01", ToolBillingStatus: "settled",
		ToolBilling: &biz.BillingBreakdown{Currency: "USD", ChargedCostUSDExact: "0.01"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if record.Settled || record.BillingStatus != "waiting_bill" || record.ToolBillingStatus != "settled" || record.ToolCostUSD != "0.01" || record.ToolBillingSettledAt == nil {
		t.Fatalf("record=%+v", record)
	}
}

func TestSettleUsageMarksFailedCallTerminalWithoutBillingLedger(t *testing.T) {
	db, mock := newGatewaySettlementMock(t)
	in := &biz.GatewayReportInput{
		RequestID: "44444444-4444-4444-4444-444444444444", WorkspaceID: 10,
		Ts: time.Date(2026, 7, 22, 8, 31, 0, 0, time.UTC), OK: false,
	}
	expectUsageTable(mock, in.WorkspaceID, biz.WorkspaceTypePersonal)
	expectUsageClaim(mock, in)
	mock.ExpectExec(`INSERT INTO "personal_usage_records"`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE "personal_usage_records" SET "settled"=\$1 WHERE workspace_id = \$2 AND ts = \$3 AND request_id = \$4`).
		WithArgs(true, in.WorkspaceID, in.Ts, in.RequestID).WillReturnResult(sqlmock.NewResult(0, 1))

	if err := settleUsageForTest(db, in); err != nil {
		t.Fatalf("settleUsage: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestSettleUsageRoutesEnterpriseWorkspaceToEnterpriseTable(t *testing.T) {
	db, mock := newGatewaySettlementMock(t)
	in := &biz.GatewayReportInput{
		RequestID: "77777777-7777-7777-7777-777777777777", WorkspaceID: 17,
		Ts: time.Date(2026, 7, 20, 12, 6, 0, 0, time.UTC), OK: false,
	}
	expectUsageTable(mock, in.WorkspaceID, biz.WorkspaceTypeEnterprise)
	expectUsageClaim(mock, in)
	mock.ExpectExec(`INSERT INTO "enterprise_usage_records"`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE "enterprise_usage_records" SET "settled"=\$1 WHERE workspace_id = \$2 AND ts = \$3 AND request_id = \$4`).
		WithArgs(true, in.WorkspaceID, in.Ts, in.RequestID).WillReturnResult(sqlmock.NewResult(0, 1))

	if err := settleUsageForTest(db, in); err != nil {
		t.Fatalf("settleUsage: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestSettleUsageAcceptsDuplicatePendingWideRow(t *testing.T) {
	db, mock := newGatewaySettlementMock(t)
	in := &biz.GatewayReportInput{
		RequestID: "11111111-1111-1111-1111-111111111111", UpstreamRequestID: "resource:req_01H/abc-XYZ",
		WorkspaceID: 7, APIKeyID: 8, BillingType: "credit_balance", Family: "openai",
		Ts: time.Date(2026, 7, 22, 8, 35, 0, 0, time.UTC), OK: true,
		CostUSD: "0.01", CostUsdCents: 1, ToolSuccessfulCalls: 1,
		ToolOriginalCostUSD: "0.01", ToolCostUSD: "0.01", ToolBillingStatus: "settled",
		ToolBilling: &biz.BillingBreakdown{Currency: "USD", ChargedCostUSDExact: "0.01"},
	}
	expectUsageTable(mock, in.WorkspaceID, biz.WorkspaceTypePersonal)
	mock.ExpectExec(`SELECT set_config\('app.billing_settlement_version', '2', true\)`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO usage_settlement_keys`).WithArgs(in.WorkspaceID, in.RequestID, in.Ts).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`SELECT \* FROM "personal_usage_records"`).
		WithArgs(in.WorkspaceID, in.RequestID, in.UpstreamRequestID, 1).
		WillReturnRows(sqlmock.NewRows([]string{
			"request_id", "upstream_request_id", "workspace_id", "ts", "settled", "billing_status",
			"cost_usd", "tool_billing_status", "tool_successful_calls", "tool_cost_usd",
		}).AddRow(in.RequestID, in.UpstreamRequestID, in.WorkspaceID, in.Ts, false, "waiting_bill", "0.010000000000000000", "settled", int64(1), "0.010000000000000000"))

	if err := settleUsageForTest(db, in); err != nil {
		t.Fatalf("settleUsage: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestSettleUsageReplayRepairsLegacyPendingToolChargeOnce(t *testing.T) {
	db, mock := newGatewaySettlementMock(t)
	toolFacts := json.RawMessage(`{"version":1,"entries":[{"tool_type":"web_search","model_call_count":1,"provider_attempts":[{"provider":"firecrawl","attempted_count":1,"succeeded_count":1}]}]}`)
	in := &biz.GatewayReportInput{
		RequestID: "31111111-1111-1111-1111-111111111111", UpstreamRequestID: "resource:req-legacy-tool",
		WorkspaceID: 7, APIKeyID: 8, BillingType: "credit_balance", Family: "openai",
		Ts: time.Date(2026, 8, 29, 8, 35, 0, 0, time.UTC), OK: true, ToolFacts: toolFacts,
		CostUSD: "0.01", CostUsdCents: 1, ToolSuccessfulCalls: 1,
		ToolOriginalCostUSD: "0.01", ToolCostUSD: "0.01", ToolBillingStatus: "settled",
		ToolBilling: &biz.BillingBreakdown{Currency: "USD", OriginalCostUSDExact: "0.01", SubtotalUSDExact: "0.01", ChargedCostUSDExact: "0.01"},
	}
	expectUsageTable(mock, in.WorkspaceID, biz.WorkspaceTypePersonal)
	mock.ExpectExec(`SELECT set_config\('app.billing_settlement_version', '2', true\)`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO usage_settlement_keys`).WithArgs(in.WorkspaceID, in.RequestID, in.Ts).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`SELECT \* FROM "personal_usage_records"`).
		WithArgs(in.WorkspaceID, in.RequestID, in.UpstreamRequestID, 1).
		WillReturnRows(sqlmock.NewRows([]string{
			"request_id", "upstream_request_id", "workspace_id", "ts", "settled", "billing_status", "billing_breakdown",
			"cost_usd", "tool_facts", "tool_billing_status", "tool_successful_calls", "tool_cost_usd",
		}).AddRow(in.RequestID, in.UpstreamRequestID, in.WorkspaceID, in.Ts, false, "waiting_bill", nil, "0", toolFacts, "not_applicable", int64(0), "0"))
	mock.ExpectExec(`UPDATE "wallets" SET`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE "personal_usage_records" SET`).WillReturnResult(sqlmock.NewResult(0, 1))

	applied, table, err := settleUsageWithResult(db, in)
	if err != nil || !applied || table != "personal_usage_records" {
		t.Fatalf("applied=%v table=%q err=%v", applied, table, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func expectUsageClaim(mock sqlmock.Sqlmock, in *biz.GatewayReportInput) {
	mock.ExpectExec(`SELECT set_config\('app.billing_settlement_version', '2', true\)`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO usage_settlement_keys`).
		WithArgs(in.WorkspaceID, in.RequestID, in.Ts).
		WillReturnResult(sqlmock.NewResult(0, 1))
}

func expectUsageTable(mock sqlmock.Sqlmock, workspaceID int64, workspaceType string) {
	mock.ExpectQuery(`SELECT "type" FROM "workspaces" WHERE id = \$1 LIMIT \$2`).
		WithArgs(workspaceID, 1).
		WillReturnRows(sqlmock.NewRows([]string{"type"}).AddRow(workspaceType))
}

func newGatewaySettlementMock(t *testing.T) (*gorm.DB, sqlmock.Sqlmock) {
	t.Helper()
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB, PreferSimpleProtocol: true}), &gorm.Config{SkipDefaultTransaction: true, Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	return db, mock
}
