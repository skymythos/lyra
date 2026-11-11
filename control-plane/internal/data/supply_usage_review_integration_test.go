//go:build integration

package data

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func TestDecisionsUnpriceableUsageReviewAndConfirmation(t *testing.T) {
	db, supply := newGatewaySupplyCostIntegrationDB(t)
	requestID := uuid.NewString()
	reservation := reserveGatewaySupplyUsage(t, context.Background(), supply, 12, requestID)
	setDecisionsWriteFixture(t, db, reservation.ReservationID, "3", "3")
	usageRepo := NewGatewayRepo(&Data{primary: db, analytics: db}, nil, log.NewStdLogger(io.Discard))
	uc := biz.NewGatewayUsecase(usageRepo, supplyUsageKeyLookup{}, nil, log.NewStdLogger(io.Discard))
	start := reviewFinancialState(t, db, reservation.ReservationID)
	raw := reviewRawReport(t, reservation.ReservationID, requestID,
		`{"input_tokens":1000,"output_tokens":50,"input_tokens_details":{"cached_tokens":200,"cache_write_tokens":100,"cache_write_tokens_details":{"ttl_12h_tokens":100}},"secret":"must-not-persist","account_id":123456789}`)
	raw.LyraExecutionID, raw.LyraParentRequestID = "lyra-review-1", uuid.NewString()
	raw.RouteTrace = reviewFallbackTrace(t)
	for i := 0; i < 2; i++ {
		result, err := uc.ProcessUsage(context.Background(), raw)
		if err != nil || result.Settled || result.CostUSD != "0" {
			t.Fatalf("unpriceable report %d: result=%+v err=%v", i, result, err)
		}
	}
	var facts []supplyUsageReviewFact
	if err := db.Where("reservation_id=?", reservation.ReservationID).Find(&facts).Error; err != nil || len(facts) != 1 {
		t.Fatalf("review facts=%d err=%v", len(facts), err)
	}
	if bytes.Contains(facts[0].ProviderUsage, []byte("must-not-persist")) || bytes.Contains(facts[0].ProviderUsage, []byte("account_id")) || !bytes.Contains(facts[0].ProviderUsage, []byte("ttl_12h_tokens")) {
		t.Fatalf("review usage was not scrubbed or lost TTL: %s", facts[0].ProviderUsage)
	}
	var pending UsageRecord
	if err := db.Where("request_id=?", requestID).Take(&pending).Error; err != nil || pending.Settled || pending.BillingFailureReason == nil || *pending.BillingFailureReason != "supply_outcome_unconfirmed" {
		t.Fatalf("pending usage=%+v err=%v", pending, err)
	}
	if !pending.IsFallback || pending.LyraExecutionID == nil || *pending.LyraExecutionID != raw.LyraExecutionID ||
		pending.LyraParentRequestID == nil || *pending.LyraParentRequestID != raw.LyraParentRequestID {
		t.Fatalf("pending usage lost fallback or Lyra identity: %+v", pending)
	}
	unknown := reviewFinancialState(t, db, reservation.ReservationID)
	if unknown.status != "unknown" || unknown.providerBalance != start.providerBalance || unknown.budgetStatus != "unknown" || unknown.unknownLedgers != 1 || unknown.settleLedgers != 0 {
		t.Fatalf("unknown report changed holds or duplicated ledger: before=%+v after=%+v", start, unknown)
	}

	corrected := reviewRawReport(t, reservation.ReservationID, requestID,
		`{"input_tokens":1000,"output_tokens":50,"input_tokens_details":{"cached_tokens":200,"cache_write_tokens":100,"cache_write_tokens_details":{"ttl_30m_tokens":100}}}`)
	corrected.Ts = raw.Ts.Add(time.Minute)
	corrected.LyraExecutionID, corrected.LyraParentRequestID, corrected.RouteTrace = raw.LyraExecutionID, raw.LyraParentRequestID, raw.RouteTrace
	for _, changed := range []struct {
		name string
		edit func(*biz.GatewayRawReport)
	}{
		{"lyra execution", func(report *biz.GatewayRawReport) { report.LyraExecutionID = "different-execution" }},
		{"lyra parent", func(report *biz.GatewayRawReport) { report.LyraParentRequestID = uuid.NewString() }},
	} {
		wrong := corrected
		changed.edit(&wrong)
		if _, err := uc.ProcessUsage(context.Background(), wrong); err == nil {
			t.Fatalf("changed %s identity was accepted", changed.name)
		}
		stillUnknown := reviewFinancialState(t, db, reservation.ReservationID)
		if stillUnknown.status != "unknown" || stillUnknown.budgetStatus != "unknown" || stillUnknown.settleLedgers != 0 {
			t.Fatalf("changed %s identity altered hold: %+v", changed.name, stillUnknown)
		}
	}
	var wg sync.WaitGroup
	confirmErrors := make(chan error, 4)
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			result, err := uc.ProcessUsage(context.Background(), corrected)
			if err != nil {
				confirmErrors <- err
			} else if !result.Settled || !sameUsageAmount(result.CostUSD, "0.0012") || !sameUsageAmount(result.OriginalCostUSD, "0.0012") {
				confirmErrors <- fmt.Errorf("incorrect confirmation result: %+v", result)
			}
		}()
	}
	wg.Wait()
	close(confirmErrors)
	for err := range confirmErrors {
		t.Fatal(err)
	}
	result, err := uc.ProcessUsage(context.Background(), corrected)
	if err != nil || !result.Settled || !sameUsageAmount(result.CostUSD, "0.0012") {
		t.Fatalf("confirmed replay result=%+v err=%v", result, err)
	}
	confirmed := reviewFinancialState(t, db, reservation.ReservationID)
	if confirmed.status != "settled" || confirmed.budgetStatus != "settled" || confirmed.settleLedgers != 1 || confirmed.unknownLedgers != 1 || confirmed.unresolvedFacts != 0 || confirmed.providerBalance == start.providerBalance {
		t.Fatalf("confirmation did not settle exactly once: %+v", confirmed)
	}
	var final UsageRecord
	if err := db.Where("request_id=?", requestID).Take(&final).Error; err != nil || !final.Settled || final.InputTokens != 700 || final.CachedTokens != 200 || final.CacheWriteTokens != 100 {
		t.Fatalf("confirmed usage=%+v err=%v", final, err)
	}
	if !final.IsFallback || final.LyraExecutionID == nil || *final.LyraExecutionID != raw.LyraExecutionID || final.LyraParentRequestID == nil || *final.LyraParentRequestID != raw.LyraParentRequestID {
		t.Fatalf("confirmed usage lost fallback or Lyra identity: %+v", final)
	}
}

func TestOpenAIOverflowReviewAllowsOnlyMissingResponseModelConfirmationPostgres(t *testing.T) {
	for _, tc := range []struct {
		name, invalid string
	}{
		{"cached overflow", `{"prompt_tokens":10,"completion_tokens":4,"prompt_tokens_details":{"cached_tokens":11}}`},
		{"reasoning overflow", `{"prompt_tokens":10,"completion_tokens":4,"completion_tokens_details":{"reasoning_tokens":5}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, supply := newGatewaySupplyCostIntegrationDB(t)
			ctx := context.Background()
			requestID := uuid.NewString()
			reservation := reserveGatewaySupplyUsage(t, ctx, supply, 12, requestID)
			before := reviewFinancialState(t, db, reservation.ReservationID)
			uc := reviewUsecase(db)
			invalid := reviewRawReport(t, reservation.ReservationID, requestID, tc.invalid)
			result, err := uc.ProcessUsage(ctx, invalid)
			if err != nil || result.Settled {
				t.Fatalf("invalid usage settled: %+v %v", result, err)
			}
			unknown := reviewFinancialState(t, db, reservation.ReservationID)
			if unknown.status != "unknown" || unknown.budgetStatus != "unknown" || unknown.providerBalance != before.providerBalance || unknown.unknownLedgers != 1 || unknown.settleLedgers != 0 || unknown.unresolvedFacts != 1 {
				t.Fatalf("invalid usage changed holds: before=%+v after=%+v", before, unknown)
			}
			var pending UsageRecord
			if err := db.Where("request_id=?", requestID).Take(&pending).Error; err != nil || pending.ResponseModel != nil || pending.Settled {
				t.Fatalf("bad unknown placeholder: %+v %v", pending, err)
			}
			confirmed := reviewRawReport(t, reservation.ReservationID, requestID, `{"prompt_tokens":10,"completion_tokens":4,"prompt_tokens_details":{"cached_tokens":2},"completion_tokens_details":{"reasoning_tokens":1}}`)
			confirmed.ResponseModel = "trusted-response-model"
			confirmed.Ts = invalid.Ts.Add(time.Minute)
			var wg sync.WaitGroup
			confirmErrors := make(chan error, 2)
			for range 2 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					result, err := uc.ProcessUsage(ctx, confirmed)
					if err != nil {
						confirmErrors <- err
					} else if !result.Settled {
						confirmErrors <- fmt.Errorf("trusted confirmation remained unsettled: %+v", result)
					}
				}()
			}
			wg.Wait()
			close(confirmErrors)
			for err := range confirmErrors {
				t.Fatal(err)
			}
			var final UsageRecord
			if err := db.Where("request_id=?", requestID).Take(&final).Error; err != nil || final.ResponseModel == nil || *final.ResponseModel != confirmed.ResponseModel || !final.Settled {
				t.Fatalf("response model was not filled once: %+v %v", final, err)
			}
			changed := confirmed
			changed.ResponseModel = "changed-response-model"
			if _, err := uc.ProcessUsage(ctx, changed); err == nil {
				t.Fatal("terminal response model changed")
			}
		})
	}
	// A value already recorded in the review placeholder remains immutable.
	db, supply := newGatewaySupplyCostIntegrationDB(t)
	requestID := uuid.NewString()
	reservation := reserveGatewaySupplyUsage(t, context.Background(), supply, 12, requestID)
	uc := reviewUsecase(db)
	invalid := reviewRawReport(t, reservation.ReservationID, requestID, `{"prompt_tokens":10,"completion_tokens":4,"prompt_tokens_details":{"cached_tokens":11}}`)
	invalid.ResponseModel = "original-model"
	if _, err := uc.ProcessUsage(context.Background(), invalid); err != nil {
		t.Fatal(err)
	}
	changed := reviewRawReport(t, reservation.ReservationID, requestID, `{"prompt_tokens":10,"completion_tokens":4,"prompt_tokens_details":{"cached_tokens":2}}`)
	changed.ResponseModel = "changed-model"
	if _, err := uc.ProcessUsage(context.Background(), changed); err == nil {
		t.Fatal("unknown placeholder response model changed")
	}
	state := reviewFinancialState(t, db, reservation.ReservationID)
	if state.status != "unknown" || state.budgetStatus != "unknown" || state.settleLedgers != 0 {
		t.Fatalf("identity conflict changed holds: %+v", state)
	}
	// Ordinary unknown outcomes do not gain the review-only identity exception.
	plainDB, plainSupply := newGatewaySupplyCostIntegrationDB(t)
	plainID := uuid.NewString()
	plainReservation := reserveGatewaySupplyUsage(t, context.Background(), plainSupply, 12, plainID)
	plain := gatewaySupplyReport(plainReservation.ReservationID, plainID, 12)
	plain.DeliveryStatus, plain.ResourceStatus, plain.OK = "unknown", "upstream_error", false
	plain.UpstreamRequestID = ""
	plain.InputTokens, plain.OutputTokens, plain.CachedTokens, plain.ReasoningTokens = 0, 0, 0, 0
	plain.CacheWrite5mTokens, plain.CacheWrite1hTokens = 0, 0
	settleGatewaySupplyUsage(t, plainDB, plain)
	plainConfirmed := gatewaySupplyReport(plainReservation.ReservationID, plainID, 12)
	plainConfirmed.ResponseModel = "late-model"
	if err := settleGatewaySupplyUsageResult(plainDB, plainConfirmed); err == nil {
		t.Fatal("ordinary unknown accepted late response model")
	}
}

func TestDecisionsUnpriceableUsageRejectsUnassociatedFacts(t *testing.T) {
	db, supply := newGatewaySupplyCostIntegrationDB(t)
	requestID := uuid.NewString()
	reservation := reserveGatewaySupplyUsage(t, context.Background(), supply, 12, requestID)
	setDecisionsWriteFixture(t, db, reservation.ReservationID, "3", "3")
	usageRepo := NewGatewayRepo(&Data{primary: db, analytics: db}, nil, log.NewStdLogger(io.Discard))
	uc := biz.NewGatewayUsecase(usageRepo, supplyUsageKeyLookup{}, nil, log.NewStdLogger(io.Discard))
	for _, tc := range []struct{ name, reservationID, requestID string }{
		{"foreign reservation", uuid.NewString(), requestID},
		{"foreign request", reservation.ReservationID, uuid.NewString()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := reviewRawReport(t, tc.reservationID, tc.requestID,
				`{"input_tokens":1000,"input_tokens_details":{"cache_write_tokens":100,"cache_write_tokens_details":{"ttl_12h_tokens":100}}}`)
			if _, err := uc.ProcessUsage(context.Background(), raw); err == nil {
				t.Fatal("unassociated review fact was accepted")
			}
		})
	}
	var count int64
	if err := db.Model(&supplyUsageReviewFact{}).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("unassociated facts persisted=%d err=%v", count, err)
	}
	state := reviewFinancialState(t, db, reservation.ReservationID)
	if state.status != "reserved" || state.budgetStatus != "reserved" || state.unknownLedgers != 0 {
		t.Fatalf("invalid reports changed financial state: %+v", state)
	}
}

func TestDecisionsUnknownFrozenWritePriceRetainsNativeUsage(t *testing.T) {
	db, supply := newGatewaySupplyCostIntegrationDB(t)
	requestID := uuid.NewString()
	reservation := reserveGatewaySupplyUsage(t, context.Background(), supply, 12, requestID)
	setDecisionsWriteFixture(t, db, reservation.ReservationID, "", "3")
	usageRepo := NewGatewayRepo(&Data{primary: db, analytics: db}, nil, log.NewStdLogger(io.Discard))
	uc := biz.NewGatewayUsecase(usageRepo, supplyUsageKeyLookup{}, nil, log.NewStdLogger(io.Discard))
	raw := reviewRawReport(t, reservation.ReservationID, requestID,
		`{"input_tokens":1000,"output_tokens":50,"input_tokens_details":{"cached_tokens":200,"cache_write_tokens":100,"cache_write_tokens_details":{"ttl_30m_tokens":100}}}`)
	result, err := uc.ProcessUsage(context.Background(), raw)
	if err != nil || result.Settled {
		t.Fatalf("unknown frozen purchase price was not retained: %+v err=%v", result, err)
	}
	state := reviewFinancialState(t, db, reservation.ReservationID)
	if state.status != "unknown" || state.budgetStatus != "unknown" || state.unresolvedFacts != 1 || state.settleLedgers != 0 {
		t.Fatalf("unknown price financial state=%+v", state)
	}
	var fact supplyUsageReviewFact
	if err := db.Where("reservation_id=?", reservation.ReservationID).Take(&fact).Error; err != nil || !bytes.Contains(fact.ProviderUsage, []byte("ttl_30m_tokens")) || fact.Reason != "usage_pricing_unsupported" {
		t.Fatalf("unknown price fact=%+v err=%v", fact, err)
	}
}

func TestDecisionsAnomalousCountsRetainedWithoutIntegerOverflow(t *testing.T) {
	for _, tc := range []struct {
		name, usage, want string
		latency, first    int64
	}{
		{name: "large ordinary input", usage: `{"input_tokens":3000000000,"output_tokens":10}`, want: `"input_tokens":3000000000`},
		{name: "large cache write", usage: `{"input_tokens":1000,"input_tokens_details":{"cache_write_tokens":3000000000}}`, want: `"cache_write_tokens":3000000000`},
		{name: "negative input", usage: `{"input_tokens":-1,"output_tokens":10}`, want: `"input_tokens":-1`},
		{name: "large duration", usage: `{"input_tokens":100,"output_tokens":10}`, want: `"input_tokens":100`, latency: 3000000000},
		{name: "large first token", usage: `{"input_tokens":100,"output_tokens":10}`, want: `"input_tokens":100`, first: 3000000000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, supply := newGatewaySupplyCostIntegrationDB(t)
			requestID := uuid.NewString()
			reservation := reserveGatewaySupplyUsage(t, context.Background(), supply, 12, requestID)
			setDecisionsWriteFixture(t, db, reservation.ReservationID, "3", "3")
			uc := reviewUsecase(db)
			start := reviewFinancialState(t, db, reservation.ReservationID)
			raw := reviewRawReport(t, reservation.ReservationID, requestID, tc.usage)
			raw.LatencyMs = tc.latency
			if tc.first != 0 {
				raw.FirstTokenLatencyMs = &tc.first
			}
			result, err := uc.ProcessUsage(context.Background(), raw)
			if err != nil || result.Settled {
				t.Fatalf("anomalous count was not retained: %+v err=%v", result, err)
			}
			var record UsageRecord
			if err := db.Where("request_id=?", requestID).Take(&record).Error; err != nil || record.Settled ||
				record.InputTokens != 0 || record.OutputTokens != 0 || record.CacheWriteTokens != 0 {
				t.Fatalf("pending usage persisted anomalous integer: %+v err=%v", record, err)
			}
			var fact supplyUsageReviewFact
			if err := db.Where("reservation_id=?", reservation.ReservationID).Take(&fact).Error; err != nil || !bytes.Contains(bytes.ReplaceAll(fact.ProviderUsage, []byte(" "), nil), []byte(tc.want)) {
				t.Fatalf("native anomalous fact lost: %s err=%v", fact.ProviderUsage, err)
			}
			if tc.latency != 0 || tc.first != 0 {
				var metadata reviewReportFacts
				if err := json.Unmarshal(fact.ReportFacts, &metadata); err != nil || int64(metadata.DurationMs) != tc.latency || int64(metadata.FirstTokenMs) != tc.first {
					t.Fatalf("anomalous timing fact lost: %+v err=%v", metadata, err)
				}
			}
			state := reviewFinancialState(t, db, reservation.ReservationID)
			if state.status != "unknown" || state.budgetStatus != "unknown" || state.providerBalance != start.providerBalance || state.settleLedgers != 0 {
				t.Fatalf("anomalous count refunded or settled: %+v", state)
			}
		})
	}
}

func TestDecisionsBatchMixedNormalAndUnpriceable(t *testing.T) {
	db, supply := newGatewaySupplyCostIntegrationDB(t)
	badID := uuid.NewString()
	badReservation := reserveGatewaySupplyUsage(t, context.Background(), supply, 12, badID)
	setDecisionsWriteFixture(t, db, badReservation.ReservationID, "3", "3")
	goodID := uuid.NewString()
	goodReservation := reserveExistingGatewaySupplyUsage(t, context.Background(), supply, 12, goodID)
	setDecisionsWriteFixture(t, db, goodReservation.ReservationID, "3", "3")
	bad := reviewRawReport(t, badReservation.ReservationID, badID,
		`{"input_tokens":1000,"input_tokens_details":{"cache_write_tokens":3000000000}}`)
	good := reviewRawReport(t, goodReservation.ReservationID, goodID,
		`{"input_tokens":1000,"output_tokens":50,"input_tokens_details":{"cached_tokens":200,"cache_write_tokens":100,"cache_write_tokens_details":{"ttl_30m_tokens":100}}}`)
	uc := reviewUsecase(db)
	for i := 0; i < 2; i++ {
		results := uc.ProcessUsageBatch(context.Background(), []biz.GatewayRawReport{bad, good})
		if len(results) != 2 || results[0].Err != nil || results[1].Err != nil || results[0].Result.Settled ||
			!results[1].Result.Settled || !sameUsageAmount(results[1].Result.CostUSD, "0.0012") {
			t.Fatalf("mixed batch %d results=%+v", i, results)
		}
	}
	badState := reviewFinancialState(t, db, badReservation.ReservationID)
	goodState := reviewFinancialState(t, db, goodReservation.ReservationID)
	if badState.status != "unknown" || badState.unknownLedgers != 1 || badState.settleLedgers != 0 || badState.unresolvedFacts != 1 ||
		goodState.status != "settled" || goodState.settleLedgers != 1 || goodState.unknownLedgers != 0 {
		t.Fatalf("mixed batch financial states bad=%+v good=%+v", badState, goodState)
	}
	var count int64
	if err := db.Model(&UsageRecord{}).Where("request_id IN ?", []string{badID, goodID}).Count(&count).Error; err != nil || count != 2 {
		t.Fatalf("mixed batch usage count=%d err=%v", count, err)
	}
}

func reviewUsecase(db *gorm.DB) *biz.GatewayUsecase {
	logger := log.NewStdLogger(io.Discard)
	repo := NewGatewayRepo(&Data{primary: db, analytics: db}, nil, logger)
	return biz.NewGatewayUsecase(repo, supplyUsageKeyLookup{}, nil, logger)
}

func reviewFallbackTrace(t *testing.T) json.RawMessage {
	t.Helper()
	trace := biz.RoutingTrace{Version: 1, PolicyID: "1", PolicyName: "review", PolicyVersion: 1,
		FallbackMode: "auto", RequestedModel: "supply-model", FinalModel: "supply-model",
		Steps: []biz.RoutingTraceStep{
			{Sequence: 1, Kind: "policy_match", Outcome: "matched"},
			{Sequence: 2, Kind: "upstream_attempt", Outcome: "failed", Model: "previous-model"},
			{Sequence: 3, Kind: "model_selection", Outcome: "selected", Model: "supply-model"},
		}}
	out, err := json.Marshal(trace)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func reviewRawReport(t *testing.T, reservationID, requestID, usageJSON string) biz.GatewayRawReport {
	t.Helper()
	var usage map[string]any
	if err := json.Unmarshal([]byte(usageJSON), &usage); err != nil {
		t.Fatal(err)
	}
	return biz.GatewayRawReport{SchemaVersion: 3, APIKeyID: 12, RequestID: requestID,
		SupplyReservationID: reservationID, UpstreamRequestID: "upstream-" + requestID,
		Model: "supply-model", Family: "openai", Status: "success", DeliveryStatus: "completed",
		Usage: usage, ProviderUsage: []byte(usageJSON), Ts: time.Now().UTC()}
}

type reviewFinancialSnapshot struct {
	status, providerBalance, budgetStatus          string
	unknownLedgers, settleLedgers, unresolvedFacts int64
}

func reviewFinancialState(t *testing.T, db *gorm.DB, reservationID string) reviewFinancialSnapshot {
	t.Helper()
	var row SupplyReservation
	if err := db.Where("id=?", reservationID).Take(&row).Error; err != nil {
		t.Fatal(err)
	}
	var provider SupplyProvider
	if err := db.Where("id=?", row.ProviderID).Take(&provider).Error; err != nil {
		t.Fatal(err)
	}
	var budget struct{ Status string }
	if err := db.Table("spend_budget_reservations").Select("status").Where("id=?", reservationID).Take(&budget).Error; err != nil {
		t.Fatal(err)
	}
	state := reviewFinancialSnapshot{status: row.Status, providerBalance: provider.AvailableBalance.String(), budgetStatus: budget.Status}
	for kind, target := range map[string]*int64{"unknown": &state.unknownLedgers, "settle": &state.settleLedgers} {
		if err := db.Model(&SupplyLedger{}).Where("reservation_id=? AND kind=?", reservationID, kind).Count(target).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Model(&supplyUsageReviewFact{}).Where("reservation_id=? AND resolved_at IS NULL", reservationID).Count(&state.unresolvedFacts).Error; err != nil {
		t.Fatal(err)
	}
	return state
}
