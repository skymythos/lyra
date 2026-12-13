//go:build integration

package data

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/google/uuid"
)

func TestReservedSuccessWithoutTrustedUpstreamIDRetainsAndConfirmsPostgres(t *testing.T) {
	for _, tc := range []struct {
		name, upstreamID string
		schema           int
	}{
		{"missing", "", 3},
		{"echo", "", 3},
		{"cache hit", "", 3},
		{"oversized", strings.Repeat("untrusted-provider-secret", 24), 3},
		{"control character", "provider\x00secret", 3},
		{"legacy zero", "", 0},
		{"legacy one", "", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, supply := newGatewaySupplyCostIntegrationDB(t)
			migration, err := os.ReadFile("../../migrations/010_supply_upstream_request_review.sql")
			if err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if err := db.Exec(string(migration)).Error; err != nil {
					t.Fatalf("idempotent review migration: %v", err)
				}
			}
			requestID := uuid.NewString()
			if tc.name == "echo" {
				tc.upstreamID = requestID
			}
			reservation := reserveGatewaySupplyUsage(t, context.Background(), supply, 12, requestID)
			uc := reviewUsecase(db)
			start := reviewFinancialState(t, db, reservation.ReservationID)
			var initialBudget spendBudgetReservation
			if err := db.Where("id=?", reservation.ReservationID).Take(&initialBudget).Error; err != nil {
				t.Fatal(err)
			}
			raw := reviewRawReport(t, reservation.ReservationID, requestID, `{"input_tokens":100,"output_tokens":10,"secret":"not-for-audit"}`)
			raw.SchemaVersion = tc.schema
			if tc.name == "cache hit" {
				raw.Status = "cache_hit"
			}
			raw.UpstreamRequestID = tc.upstreamID
			for range 2 {
				result, err := uc.ProcessUsage(context.Background(), raw)
				if err != nil || result.Settled || !sameUsageAmount(result.CostUSD, "0") {
					t.Fatalf("untrusted report result=%+v err=%v", result, err)
				}
			}
			var pending UsageRecord
			if err := db.Where("request_id=?", requestID).Take(&pending).Error; err != nil {
				t.Fatal(err)
			}
			if pending.Settled || !pending.OK || pending.ResourceStatus == nil || *pending.ResourceStatus != raw.Status || pending.DeliveryStatus == nil || *pending.DeliveryStatus != "unknown" || pending.UpstreamRequestID != nil || pending.ErrorCode == nil || *pending.ErrorCode != biz.SupplyUpstreamRequestIDUntrusted || pending.BillingFailureReason == nil || *pending.BillingFailureReason != "supply_outcome_unconfirmed" {
				t.Fatalf("review lost success or fabricated provider ID: %+v", pending)
			}
			var facts []supplyUsageReviewFact
			if err := db.Where("reservation_id=?", reservation.ReservationID).Find(&facts).Error; err != nil || len(facts) != 1 {
				t.Fatalf("duplicate review facts=%d err=%v", len(facts), err)
			}
			var metadata reviewReportFacts
			if err := json.Unmarshal(facts[0].ReportFacts, &metadata); err != nil || metadata.ResourceStatus != raw.Status || facts[0].Reason != biz.SupplyUpstreamRequestIDUntrusted {
				t.Fatalf("review metadata=%+v err=%v", metadata, err)
			}
			wantHash := ""
			if tc.upstreamID != "" {
				wantHash = reviewHash([]byte(tc.upstreamID))
			}
			if metadata.UpstreamRequestIDSHA256 != wantHash || bytes.Contains(facts[0].ProviderUsage, []byte("not-for-audit")) || bytes.Contains(facts[0].ReportFacts, []byte("untrusted-provider-secret")) {
				t.Fatalf("untrusted identity or private usage persisted: facts=%s usage=%s", facts[0].ReportFacts, facts[0].ProviderUsage)
			}
			unknown := reviewFinancialState(t, db, reservation.ReservationID)
			var unknownBudget spendBudgetReservation
			if err := db.Where("id=?", reservation.ReservationID).Take(&unknownBudget).Error; err != nil {
				t.Fatal(err)
			}
			if unknown.status != "unknown" || unknown.budgetStatus != "unknown" || unknown.providerBalance != start.providerBalance || unknown.unknownLedgers != 1 || unknown.settleLedgers != 0 || unknownBudget.ActualAmount != nil || unknownBudget.ReservedAmount != initialBudget.ReservedAmount {
				t.Fatalf("review settled or released holds: start=%+v unknown=%+v budget=%+v", start, unknown, unknownBudget)
			}

			confirmed := reviewRawReport(t, reservation.ReservationID, requestID, `{"input_tokens":100,"output_tokens":10}`)
			confirmed.SchemaVersion = tc.schema
			if raw.Status == "cache_hit" {
				if _, err := uc.ProcessUsage(context.Background(), confirmed); err == nil {
					t.Fatal("ordinary success replaced a cache hit")
				}
				confirmed.Status = raw.Status
			}
			confirmed.Ts = raw.Ts.Add(time.Minute)
			failed := confirmed
			failed.Status, failed.Usage, failed.ProviderUsage = "upstream_error", nil, nil
			if _, err := uc.ProcessUsage(context.Background(), failed); err == nil {
				t.Fatal("failed confirmation replaced the recorded successful execution")
			}
			if after := reviewFinancialState(t, db, reservation.ReservationID); after != unknown {
				t.Fatalf("failed confirmation changed retained holds: before=%+v after=%+v", unknown, after)
			}
			var wg sync.WaitGroup
			errors := make(chan error, 4)
			for range 4 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					result, err := uc.ProcessUsage(context.Background(), confirmed)
					if err != nil {
						errors <- err
					} else if !result.Settled || !sameUsageAmount(result.CostUSD, "0.00012") {
						errors <- fmt.Errorf("confirmation result=%+v", result)
					}
				}()
			}
			wg.Wait()
			close(errors)
			for err := range errors {
				t.Fatal(err)
			}
			settled := reviewFinancialState(t, db, reservation.ReservationID)
			if settled.status != "settled" || settled.budgetStatus != "settled" || settled.settleLedgers != 1 || settled.unknownLedgers != 1 || settled.unresolvedFacts != 0 {
				t.Fatalf("confirmation did not settle once: %+v", settled)
			}
			var final UsageRecord
			if err := db.Where("request_id=?", requestID).Take(&final).Error; err != nil || !final.OK || !final.Settled || final.UpstreamRequestID == nil || *final.UpstreamRequestID != confirmed.UpstreamRequestID || final.InputTokens != 100 || final.OutputTokens != 10 {
				t.Fatalf("final usage=%+v err=%v", final, err)
			}
			if _, err := uc.ProcessUsage(context.Background(), raw); err == nil {
				t.Fatal("late untrusted report overwrote a confirmed execution")
			}
			if after := reviewFinancialState(t, db, reservation.ReservationID); after != settled {
				t.Fatalf("late report changed financial state: before=%+v after=%+v", settled, after)
			}
		})
	}
}

func TestUntrustedSupplyIDAuditRequiresValidatedSuccessAndClaimPostgres(t *testing.T) {
	db, supply := newGatewaySupplyCostIntegrationDB(t)
	requestID := uuid.NewString()
	reservation := reserveGatewaySupplyUsage(t, context.Background(), supply, 12, requestID)
	repo := NewGatewayRepo(&Data{primary: db, analytics: db}, nil, log.NewStdLogger(io.Discard))
	base := biz.GatewayReportInput{
		RequestID: requestID, SupplyReservationID: reservation.ReservationID, APIKeyID: 12, UserID: 1,
		Model: "supply-model", Family: "openai", Vendor: "openai", ReportSchemaVersion: 3,
		ResourceStatus: "success", DeliveryStatus: "unknown", OK: true, Ts: time.Now().UTC(),
		ProviderUsage: []byte(`{"input_tokens":100,"output_tokens":10}`),
	}
	for _, tc := range []struct {
		name string
		edit func(*biz.GatewayReportInput)
	}{
		{"foreign request", func(in *biz.GatewayReportInput) { in.RequestID = uuid.NewString() }},
		{"foreign key", func(in *biz.GatewayReportInput) { in.APIKeyID = 13 }},
		{"false success eligibility", func(in *biz.GatewayReportInput) { in.OK = false }},
		{"not a success", func(in *biz.GatewayReportInput) { in.ResourceStatus, in.OK = "upstream_error", false }},
		{"trusted ID", func(in *biz.GatewayReportInput) { in.UpstreamRequestID = "provider-actual" }},
		{"confirmed delivery", func(in *biz.GatewayReportInput) { in.DeliveryStatus = "completed" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := base
			tc.edit(&in)
			err := repo.RecordUnpriceableSupplyUsage(context.Background(), &biz.GatewayUnpriceableSupplyUsage{Report: in, Reason: biz.SupplyUpstreamRequestIDUntrusted})
			if err == nil {
				t.Fatal("invalid audit fact was accepted")
			}
		})
	}
	var count int64
	if err := db.Model(&supplyUsageReviewFact{}).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("invalid audit facts persisted=%d err=%v", count, err)
	}
	state := reviewFinancialState(t, db, reservation.ReservationID)
	if state.status != "reserved" || state.budgetStatus != "reserved" || state.unknownLedgers != 0 || state.settleLedgers != 0 {
		t.Fatalf("invalid audit facts changed holds: %+v", state)
	}
}
