package data

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

func TestLoadBillingContextRejectsMissingUsageRow(t *testing.T) {
	db, mock := newGatewaySettlementMock(t)
	repo := &billingFinalizationRepo{data: &Data{primary: db}, log: log.NewHelper(log.NewStdLogger(io.Discard))}
	event := billingFinalizedDataEvent(t)
	expectLocateBillingUsage(mock, event.Billing.RequestID, sqlmock.NewRows(billingUsageColumns()))

	_, err := repo.LoadBillingContext(context.Background(), event)
	if !errors.Is(err, biz.ErrBillingFinalizedRequestNotFound) {
		t.Fatalf("LoadBillingContext error=%v, want missing usage", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestLoadBillingContextReportsSameWideRowAsDuplicate(t *testing.T) {
	db, mock := newGatewaySettlementMock(t)
	repo := &billingFinalizationRepo{data: &Data{primary: db}, log: log.NewHelper(log.NewStdLogger(io.Discard))}
	event := billingFinalizedDataEvent(t)
	rows := sqlmock.NewRows(billingUsageColumns()).AddRow(
		"usage", "personal_usage_records", "11111111-1111-1111-1111-111111111111", int64(7), int64(8), "credit_balance", "openai", event.Billing.RequestTime,
		nil, true, "settled", "mq", event.EventID, event.RawPayload, nil,
	)
	expectLocateBillingUsage(mock, event.Billing.RequestID, rows)

	context, err := repo.LoadBillingContext(context.Background(), event)
	if err != nil || !context.AlreadySettled {
		t.Fatalf("context=%+v err=%v", context, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestLoadBillingContextReportsSameUnavailableRowAsDuplicate(t *testing.T) {
	db, mock := newGatewaySettlementMock(t)
	repo := &billingFinalizationRepo{data: &Data{primary: db}, log: log.NewHelper(log.NewStdLogger(io.Discard))}
	event := billingUnavailableDataEvent(t)
	rows := sqlmock.NewRows(billingUsageColumns()).AddRow(
		"usage", "personal_usage_records", "11111111-1111-1111-1111-111111111111", int64(7), int64(8), "credit_balance", "openai", event.Billing.RequestTime,
		nil, false, "unavailable", "mq", event.EventID, event.RawPayload, nil,
	)
	expectLocateBillingUsage(mock, event.Billing.RequestID, rows)

	got, err := repo.LoadBillingContext(context.Background(), event)
	if err != nil || !got.AlreadySettled {
		t.Fatalf("context=%+v err=%v", got, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestLoadBillingContextReturnsIndependentToolSettlement(t *testing.T) {
	db, mock := newGatewaySettlementMock(t)
	repo := &billingFinalizationRepo{data: &Data{primary: db}, log: log.NewHelper(log.NewStdLogger(io.Discard))}
	event := billingFinalizedDataEvent(t)
	columns := append(billingUsageColumns(), "tool_billing_status", "tool_successful_calls", "tool_original_cost_usd", "tool_cost_usd")
	rows := sqlmock.NewRows(columns).AddRow(
		"usage", "personal_usage_records", "11111111-1111-1111-1111-111111111111", int64(7), int64(8), "credit_balance", "openai", event.Billing.RequestTime,
		json.RawMessage(`[]`), false, "waiting_bill", nil, nil, nil, nil,
		"settled", int64(1), "0.01", "0.01",
	)
	expectLocateBillingUsage(mock, event.Billing.RequestID, rows)

	got, err := repo.LoadBillingContext(context.Background(), event)
	if err != nil {
		t.Fatal(err)
	}
	if got.ToolBillingStatus != "settled" || got.ToolSuccessfulCalls != 1 || got.ToolOriginalCostUSD != "0.01" || got.ToolCostUSD != "0.01" {
		t.Fatalf("tool settlement=%+v", got)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestMarkBillingFinalizationFailedOnlyTransitionsWaitingUsage(t *testing.T) {
	db, mock := newGatewaySettlementMock(t)
	repo := &billingFinalizationRepo{data: &Data{primary: db}, log: log.NewHelper(log.NewStdLogger(io.Discard))}
	event := billingFinalizedDataEvent(t)
	localID := "11111111-1111-1111-1111-111111111111"
	usageTS := time.Date(2026, 7, 22, 8, 30, 12, 0, time.UTC)
	row := sqlmock.NewRows(billingUsageColumns()).AddRow(
		"usage", "personal_usage_records", localID, int64(7), int64(8), "credit_balance", "openai", usageTS,
		json.RawMessage(`[]`), false, "waiting_bill", nil, nil, nil, nil,
	)
	expectLocateBillingUsage(mock, event.Billing.RequestID, row)
	mock.ExpectExec(`UPDATE "personal_usage_records" SET .* WHERE workspace_id = \$[0-9]+ AND ts = \$[0-9]+ AND request_id = \$[0-9]+ AND settled = false AND billing_status = \$[0-9]+`).
		WillReturnResult(sqlmock.NewResult(0, 1))

	if err := repo.MarkBillingFinalizationFailed(context.Background(), event, "permanent contract failure"); err != nil {
		t.Fatalf("MarkBillingFinalizationFailed: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestCommitBillingFinalizationChargesAndStoresMQEvidenceOnUsageRow(t *testing.T) {
	db, mock := newGatewaySettlementMock(t)
	repo := &billingFinalizationRepo{data: &Data{primary: db}, log: log.NewHelper(log.NewStdLogger(io.Discard))}
	event := billingFinalizedDataEvent(t)
	localID := "11111111-1111-1111-1111-111111111111"
	usageTS := time.Date(2026, 7, 22, 8, 30, 12, 0, time.UTC)
	row := sqlmock.NewRows(billingUsageColumns()).AddRow(
		"usage", "personal_usage_records", localID, int64(7), int64(8), "credit_balance", "openai", usageTS,
		json.RawMessage(`[]`), false, "waiting_bill", nil, nil, nil, json.RawMessage(`{"version":1,"entries":[{"tool_type":"web_search","model_call_count":1}]}`),
	)

	mock.ExpectBegin()
	mock.ExpectExec(`SELECT pg_advisory_xact_lock`).WithArgs("event:" + event.EventID).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`SELECT pg_advisory_xact_lock`).WithArgs("request:" + event.Billing.RequestID).WillReturnResult(sqlmock.NewResult(0, 1))
	expectLocateBillingUsage(mock, event.Billing.RequestID, row)
	mock.ExpectQuery(`SELECT \* FROM "personal_usage_records"`).
		WithArgs(int64(7), usageTS, localID, 1).
		WillReturnRows(sqlmock.NewRows([]string{"request_id", "workspace_id", "api_key_id", "billing_type", "ts", "settled", "billing_status"}).
			AddRow(localID, int64(7), int64(8), "credit_balance", usageTS, false, "waiting_bill"))
	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM`).
		WithArgs(event.EventID, event.Billing.RequestID, event.EventID, event.Billing.RequestID).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectExec(`UPDATE "wallets" SET`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`INSERT INTO "event_outbox"`).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(99)))
	mock.ExpectExec(`UPDATE "personal_usage_records" SET .*"cache_write_1h_tokens"=.*"cache_write_5m_tokens"=.*"cached_tokens"=.*"input_tokens"=.*"output_tokens"=.*"reasoning_tokens"=`).
		WithArgs(
			event.Billing.BilledAt, sqlmock.AnyArg(), "20", event.EventID, sqlmock.AnyArg(), nil,
			event.SchemaVersion, sqlmock.AnyArg(), "mq", "settled",
			int64(16), int64(15), int64(13), "1.0232", int64(103), int64(11),
			"1.274", int64(128), int64(12), int64(14), event.Billing.ModelCode, true,
			int64(7), usageTS, localID,
		).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	applied, err := repo.CommitBillingFinalization(context.Background(), &biz.BillingFinalizationInput{
		Event: event, AdmissionEventID: 99, DiscountOffPercent: "20", ModelDiscountedTotalUSD: "1.0032", OriginalTotalUSD: "1.274", DiscountedTotalUSD: "1.0232",
		BillingBreakdown: json.RawMessage(`{"source":"apigo"}`),
		TokenUsage: biz.OfficialTokenUsage{
			InputTokens: 11, OutputTokens: 12, CachedTokens: 13, ReasoningTokens: 14,
			CacheWrite5mTokens: 15, CacheWrite1hTokens: 16,
		},
	})
	if err != nil || !applied {
		t.Fatalf("applied=%v err=%v", applied, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestCommitBillingUnavailableStoresTerminalEvidenceWithoutCharging(t *testing.T) {
	db, mock := newGatewaySettlementMock(t)
	repo := &billingFinalizationRepo{data: &Data{primary: db}, log: log.NewHelper(log.NewStdLogger(io.Discard))}
	event := billingUnavailableDataEvent(t)
	localID := "11111111-1111-1111-1111-111111111111"
	usageTS := event.Billing.RequestTime
	row := sqlmock.NewRows(billingUsageColumns()).AddRow(
		"usage", "personal_usage_records", localID, int64(7), int64(8), "credit_balance", "openai", usageTS,
		json.RawMessage(`[]`), false, "waiting_bill", nil, nil, nil, nil,
	)

	mock.ExpectBegin()
	mock.ExpectExec(`SELECT pg_advisory_xact_lock`).WithArgs("event:" + event.EventID).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`SELECT pg_advisory_xact_lock`).WithArgs("request:" + event.Billing.RequestID).WillReturnResult(sqlmock.NewResult(0, 1))
	expectLocateBillingUsage(mock, event.Billing.RequestID, row)
	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM`).
		WithArgs(event.EventID, event.Billing.RequestID, event.EventID, event.Billing.RequestID).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectExec(`UPDATE "personal_usage_records" SET .*"billing_event_id"=.*"billing_event_payload"=.*"billing_failure_reason"=.*"billing_schema_version"=.*"billing_source"=.*"billing_status"=.* WHERE workspace_id = .*settled = false AND billing_status = 'waiting_bill'`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	applied, err := repo.CommitBillingUnavailable(context.Background(), &biz.BillingUnavailableInput{Event: event, TargetKind: biz.BillingFinalizedTargetUsage})
	if err != nil || !applied {
		t.Fatalf("applied=%v err=%v", applied, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestCommitBillingUnavailableV3ChargesAndSettlesPendingWebSearchAtomically(t *testing.T) {
	db, mock := newGatewaySettlementMock(t)
	repo := &billingFinalizationRepo{data: &Data{primary: db}, log: log.NewHelper(log.NewStdLogger(io.Discard))}
	event := billingUnavailableDataEvent(t)
	localID := "11111111-1111-1111-1111-111111111111"
	usageTS := event.Billing.RequestTime
	columns := append(billingUsageColumns(), "usage_report_schema_version", "tool_billing_status", "tool_successful_calls", "tool_pricing_snapshot", "tool_original_cost_usd", "tool_cost_usd")
	row := sqlmock.NewRows(columns).AddRow(
		"usage", "personal_usage_records", localID, int64(7), int64(8), "credit_balance", "openai", usageTS,
		json.RawMessage(`[]`), false, "waiting_bill", nil, nil, nil, json.RawMessage(`{"version":2,"entries":[]}`),
		3, "waiting_bill", int64(2), json.RawMessage(`{"version":1,"tool_type":"web_search","unit_price_usd_exact":"10","price_unit":"1K_calls","pricing_type":"platform_fixed"}`), nil, "0",
	)

	mock.ExpectBegin()
	mock.ExpectExec(`SELECT pg_advisory_xact_lock`).WithArgs("event:" + event.EventID).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`SELECT pg_advisory_xact_lock`).WithArgs("request:" + event.Billing.RequestID).WillReturnResult(sqlmock.NewResult(0, 1))
	expectLocateBillingUsage(mock, event.Billing.RequestID, row)
	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM`).
		WithArgs(event.EventID, event.Billing.RequestID, event.EventID, event.Billing.RequestID).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectExec(`UPDATE "wallets" SET`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`INSERT INTO "event_outbox"`).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(99)))
	mock.ExpectExec(`UPDATE "personal_usage_records" SET .*"settled"=.*"tool_billing_status"=`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	applied, err := repo.CommitBillingUnavailable(context.Background(), &biz.BillingUnavailableInput{
		Event: event, TargetKind: biz.BillingFinalizedTargetUsage, AdmissionEventID: 99,
		NewChargeUSD: "0.02", SettlePendingTool: true, ToolSuccessfulCalls: 2,
		ToolOriginalCostUSD: "0.02", ToolCostUSD: "0.02",
		ToolBillingBreakdown: json.RawMessage(`{"charged_cost_usd_exact":"0.02"}`),
		BillingBreakdown:     json.RawMessage(`{"charged_cost_usd_exact":"0.02"}`),
	})
	if err != nil || !applied {
		t.Fatalf("applied=%v err=%v", applied, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func billingUsageColumns() []string {
	return []string{"target_kind", "usage_table", "request_id", "workspace_id", "api_key_id", "billing_type", "family", "ts", "billing_discount_snapshot", "settled", "billing_status", "billing_source", "billing_event_id", "billing_event_payload", "tool_facts"}
}

func expectLocateBillingUsage(mock sqlmock.Sqlmock, requestID string, rows *sqlmock.Rows) {
	mock.ExpectQuery(`(?s)SELECT 'usage' AS target_kind.*ur\.request_id::text AS request_id.*ur\.billing_type::text AS billing_type.*ur\.family::text AS family.*ur\.request_id::text AS request_id.*ur\.billing_type::text AS billing_type.*ur\.family::text AS family.*LIMIT 2`).WithArgs(requestID, requestID).WillReturnRows(rows)
}

func TestDecimalCentsUsesConservativePositiveCeiling(t *testing.T) {
	tests := map[string]int64{"0": 0, "0.004": 1, "0.01": 1, "1.0032": 101}
	for amount, want := range tests {
		if got := decimalCents(amount); got != want {
			t.Fatalf("decimalCents(%s)=%d, want %d", amount, got, want)
		}
	}
}

func billingFinalizedDataEvent(t *testing.T) biz.BillingFinalizedEvent {
	t.Helper()
	published := time.Date(2026, 7, 22, 8, 30, 15, 123000000, time.UTC)
	event := biz.BillingFinalizedEvent{
		EventID: "2051123456789012345", EventType: "billing.finalized", SchemaVersion: 1, PublishedAt: published,
		Billing: biz.BillingFinalizedPayload{
			RequestID: "2049987654321098765", APIType: "chat", ModelCode: "gpt-5",
			RequestTime: published.Add(-3 * time.Second), BilledAt: published, TotalTokens: 1,
			Currency: "USD", TotalAmount: "1.254000000000",
			Items: []biz.BillingFinalizedLineItem{{Type: "input_tokens", TokenCount: 1, UnitPrice: "1", PriceUnit: "1M_tokens", Amount: "1.254000000000", PricingType: "standard"}},
		},
	}
	raw, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	event.RawPayload = raw
	return event
}

func billingUnavailableDataEvent(t *testing.T) biz.BillingFinalizedEvent {
	t.Helper()
	published := time.Date(2026, 7, 22, 8, 32, 15, 123000000, time.UTC)
	event := biz.BillingFinalizedEvent{
		EventID: "2051123456789012347", EventType: "billing.finalized", SchemaVersion: 2, PublishedAt: published,
		Billing: biz.BillingFinalizedPayload{
			SettlementOutcome: biz.BillingSettlementOutcomeUnavailable,
			RequestID:         "2049987654321098767", APIType: "chat", ModelCode: "gpt-5",
			RequestTime: published.Add(-3 * time.Second), BilledAt: published, Currency: "USD",
			Items: []biz.BillingFinalizedLineItem{},
		},
	}
	raw, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	event.RawPayload = raw
	return event
}
