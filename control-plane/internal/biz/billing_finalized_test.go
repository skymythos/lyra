package biz

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
	"github.com/shopspring/decimal"
)

type billingFinalizedRepoStub struct {
	context            *BillingUsageContext
	loadedEvent        *BillingFinalizedEvent
	commit             *BillingFinalizationInput
	commitApplied      bool
	unavailable        *BillingFinalizedEvent
	unavailableInput   *BillingUnavailableInput
	unavailableTarget  string
	unavailableApplied bool
	loadErr            error
	failed             []string
}

var _ BillingFinalizationRepo = (*billingFinalizedRepoStub)(nil)

type billingSpendProjectorStub struct {
	spend []struct {
		apiKeyID int64
		cents    int64
		ts       time.Time
	}
}

func (c *billingSpendProjectorStub) IncrSpend(_ context.Context, apiKeyID, cents int64, ts time.Time) {
	c.spend = append(c.spend, struct {
		apiKeyID int64
		cents    int64
		ts       time.Time
	}{apiKeyID: apiKeyID, cents: cents, ts: ts})
}

func (r *billingFinalizedRepoStub) LoadBillingContext(_ context.Context, event BillingFinalizedEvent) (*BillingUsageContext, error) {
	r.loadedEvent = &event
	return r.context, r.loadErr
}
func (r *billingFinalizedRepoStub) CommitBillingFinalization(_ context.Context, in *BillingFinalizationInput) (bool, error) {
	r.commit = in
	return r.commitApplied, nil
}
func (r *billingFinalizedRepoStub) CommitBillingUnavailable(_ context.Context, in *BillingUnavailableInput) (bool, error) {
	r.unavailable = &in.Event
	r.unavailableInput = in
	r.unavailableTarget = in.TargetKind
	return r.unavailableApplied, nil
}
func (r *billingFinalizedRepoStub) MarkBillingFinalizationFailed(_ context.Context, event BillingFinalizedEvent, _ string) error {
	r.failed = append(r.failed, event.Billing.RequestID)
	return nil
}

func TestBillingFinalizedUsesOfficialAmountAndAllowsUnknownItem(t *testing.T) {
	usageTS := time.Date(2026, 7, 23, 1, 2, 3, 0, time.UTC)
	repo := &billingFinalizedRepoStub{commitApplied: true, context: &BillingUsageContext{
		Family:           "openai",
		DiscountSnapshot: []DiscountRule{{WorkspaceID: 7, TargetType: DiscountTargetModel, TargetKey: "gpt-5", DiscountOffPercent: money.DecimalFromInt64(20)}},
		APIKeyID:         8,
		UsageTS:          usageTS,
	}}
	cache := &billingSpendProjectorStub{}
	uc := NewBillingFinalizedUsecase(repo, cache, log.NewStdLogger(io.Discard))
	body := validBillingFinalizedJSON(`{"type":"future_token_bucket","tokenCount":250400,"unitPrice":"5.000000000000","priceUnit":"1M_tokens","amount":"1.254000000000","pricingType":"standard","futureField":true}`)
	result, err := uc.HandleBillingFinalized(context.Background(), body)
	if err != nil {
		t.Fatalf("HandleBillingFinalized: %v", err)
	}
	if result.Outcome != BillingFinalizedOutcomeSettled || result.EventID != "2051123456789012345" || result.RequestID != "2049987654321098765" {
		t.Fatalf("result=%+v, want newly settled identifiers", result)
	}
	if repo.loadedEvent == nil || repo.commit == nil {
		t.Fatalf("loadedEvent=%+v commit=%+v", repo.loadedEvent, repo.commit)
	}
	if repo.commit.Event.Billing.TotalAmount != "1.254000000000" || repo.commit.DiscountedTotalUSD != "1.0032" || repo.commit.DiscountOffPercent != "20" {
		t.Fatalf("commit=%+v", repo.commit)
	}
	var snapshot map[string]any
	if err := json.Unmarshal(repo.commit.BillingBreakdown, &snapshot); err != nil {
		t.Fatal(err)
	}
	if snapshot["official_total_amount"] != "1.254000000000" || snapshot["discounted_total_amount"] != "1.0032" {
		t.Fatalf("snapshot=%v", snapshot)
	}
	if len(cache.spend) != 1 || cache.spend[0].apiKeyID != 8 || cache.spend[0].cents != 101 || !cache.spend[0].ts.Equal(usageTS) {
		t.Fatalf("spend projection = %#v, want key=8 cents=101 ts=%s", cache.spend, usageTS)
	}
}

func TestBillingFinalizedAcceptsV2Settled(t *testing.T) {
	repo := &billingFinalizedRepoStub{commitApplied: true, context: &BillingUsageContext{Family: "openai"}}
	uc := NewBillingFinalizedUsecase(repo, nil, log.NewStdLogger(io.Discard))
	body := validBillingFinalizedJSON(`{"type":"input_tokens","tokenCount":250400,"unitPrice":"5.000000000000","priceUnit":"1M_tokens","amount":"1.254000000000","pricingType":"standard"}`)
	body = []byte(replaceOnce(string(body), `"schemaVersion":1`, `"schemaVersion":2`))
	body = []byte(replaceOnce(string(body), `"requestId":"2049987654321098765"`, `"settlementOutcome":"SETTLED","requestId":"2049987654321098765"`))

	result, err := uc.HandleBillingFinalized(context.Background(), body)
	if err != nil || result.Outcome != BillingFinalizedOutcomeSettled || repo.commit == nil {
		t.Fatalf("result=%+v err=%v commit=%+v", result, err, repo.commit)
	}
	if repo.commit.Event.Billing.SettlementOutcome != BillingSettlementOutcomeSettled {
		t.Fatalf("settlement outcome=%q", repo.commit.Event.Billing.SettlementOutcome)
	}
}

func TestBillingFinalizedAcceptsV2SettledWithEmptyItems(t *testing.T) {
	repo := &billingFinalizedRepoStub{commitApplied: true, context: &BillingUsageContext{Family: "openai"}}
	uc := NewBillingFinalizedUsecase(repo, nil, log.NewStdLogger(io.Discard))
	body := validBillingFinalizedJSON("")
	body = []byte(replaceOnce(string(body), `"schemaVersion":1`, `"schemaVersion":2`))
	body = []byte(replaceOnce(string(body), `"requestId":"2049987654321098765"`, `"settlementOutcome":"SETTLED","requestId":"2049987654321098765"`))
	body = []byte(replaceOnce(string(body), `"totalTokens":250400`, `"totalTokens":0`))
	body = []byte(replaceOnce(string(body), `"totalAmount":"1.254000000000"`, `"totalAmount":"0"`))

	result, err := uc.HandleBillingFinalized(context.Background(), body)
	if err != nil || result.Outcome != BillingFinalizedOutcomeSettled || repo.commit == nil {
		t.Fatalf("result=%+v err=%v commit=%+v", result, err, repo.commit)
	}
	if len(repo.commit.Event.Billing.Items) != 0 || repo.commit.Event.Billing.TotalTokens != 0 || repo.commit.Event.Billing.TotalAmount != "0" {
		t.Fatalf("settled zero bill=%+v", repo.commit.Event.Billing)
	}
}

func TestBillingFinalizedV2UnavailableIsTerminalWithoutSettlement(t *testing.T) {
	repo := &billingFinalizedRepoStub{unavailableApplied: true, context: &BillingUsageContext{
		TargetKind: BillingFinalizedTargetUsage, APIKeyID: 8, UsageTS: time.Now(),
	}}
	cache := &billingSpendProjectorStub{}
	uc := NewBillingFinalizedUsecase(repo, cache, log.NewStdLogger(io.Discard))

	result, err := uc.HandleBillingFinalized(context.Background(), unavailableBillingFinalizedV2JSON())
	if err != nil || result.Outcome != BillingFinalizedOutcomeUnavailable {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	if repo.unavailable == nil || repo.unavailableTarget != BillingFinalizedTargetUsage {
		t.Fatalf("unavailable=%+v target=%q", repo.unavailable, repo.unavailableTarget)
	}
	if repo.commit != nil || len(cache.spend) != 0 || len(repo.failed) != 0 {
		t.Fatalf("UNAVAILABLE entered settlement: commit=%+v spend=%v failed=%v", repo.commit, cache.spend, repo.failed)
	}
}

func TestBillingFinalizedRejectsInvalidV2SettlementOutcomeShapes(t *testing.T) {
	validUnavailable := string(unavailableBillingFinalizedV2JSON())
	validSettled := string(validBillingFinalizedJSON(`{"type":"input_tokens","tokenCount":250400,"unitPrice":"5.000000000000","priceUnit":"1M_tokens","amount":"1.254000000000","pricingType":"standard"}`))
	validSettled = replaceOnce(validSettled, `"schemaVersion":1`, `"schemaVersion":2`)
	validSettled = replaceOnce(validSettled, `"requestId":"2049987654321098765"`, `"settlementOutcome":"SETTLED","requestId":"2049987654321098765"`)
	tests := map[string][]byte{
		"missing outcome":     []byte(replaceOnce(validUnavailable, `"settlementOutcome":"UNAVAILABLE",`, "")),
		"unknown outcome":     []byte(replaceOnce(validUnavailable, `"settlementOutcome":"UNAVAILABLE"`, `"settlementOutcome":"RETRY"`)),
		"unavailable tokens":  []byte(replaceOnce(validUnavailable, `"totalTokens":null`, `"totalTokens":0`)),
		"unavailable amount":  []byte(replaceOnce(validUnavailable, `"totalAmount":null`, `"totalAmount":"0"`)),
		"unavailable item":    []byte(replaceOnce(validUnavailable, `"items":[]`, `"items":[{"type":"input_tokens","tokenCount":1,"unitPrice":"0","priceUnit":"1M_tokens","amount":"0","pricingType":"standard"}]`)),
		"settled null tokens": []byte(replaceOnce(validSettled, `"totalTokens":250400`, `"totalTokens":null`)),
		"settled null amount": []byte(replaceOnce(validSettled, `"totalAmount":"1.254000000000"`, `"totalAmount":null`)),
		"v1 declares outcome": []byte(replaceOnce(validSettled, `"schemaVersion":2`, `"schemaVersion":1`)),
	}
	for name, body := range tests {
		t.Run(name, func(t *testing.T) {
			repo := &billingFinalizedRepoStub{}
			_, err := NewBillingFinalizedUsecase(repo, nil, log.NewStdLogger(io.Discard)).HandleBillingFinalized(context.Background(), body)
			if !errors.Is(err, ErrBillingFinalizedInvalidMessage) {
				t.Fatalf("err=%v, want invalid message", err)
			}
			if repo.loadedEvent != nil || repo.commit != nil || repo.unavailable != nil {
				t.Fatalf("invalid event reached repo: loaded=%+v commit=%+v unavailable=%+v", repo.loadedEvent, repo.commit, repo.unavailable)
			}
		})
	}
}

func TestBillingFinalizedAddsSuccessfulWebSearchCallsAtFixedUndiscountedPrice(t *testing.T) {
	usageTS := time.Date(2026, 8, 28, 1, 2, 3, 0, time.UTC)
	repo := &billingFinalizedRepoStub{commitApplied: true, context: &BillingUsageContext{
		TargetKind: BillingFinalizedTargetUsage,
		Family:     "openai",
		DiscountSnapshot: []DiscountRule{{
			WorkspaceID: 7, TargetType: DiscountTargetModel, TargetKey: "gpt-5",
			DiscountOffPercent: money.DecimalFromInt64(20),
		}},
		APIKeyID:            8,
		UsageTS:             usageTS,
		ToolBillingStatus:   "settled",
		ToolSuccessfulCalls: 2,
		ToolOriginalCostUSD: "0.02",
		ToolCostUSD:         "0.02",
	}}
	cache := &billingSpendProjectorStub{}
	uc := NewBillingFinalizedUsecase(repo, cache, log.NewStdLogger(io.Discard))

	if _, err := uc.HandleBillingFinalized(context.Background(), validBillingFinalizedJSON(`{"type":"input_tokens","tokenCount":250400,"unitPrice":"5.000000000000","priceUnit":"1M_tokens","amount":"1.254000000000","pricingType":"standard"}`)); err != nil {
		t.Fatalf("HandleBillingFinalized: %v", err)
	}
	if repo.commit == nil || repo.commit.ModelDiscountedTotalUSD != "1.0032" || repo.commit.OriginalTotalUSD != "1.274" || repo.commit.DiscountedTotalUSD != "1.0232" {
		t.Fatalf("commit=%+v, want model amount plus two successful $0.01 searches", repo.commit)
	}
	var snapshot struct {
		OfficialTotal string `json:"official_total_amount"`
		OriginalTotal string `json:"original_cost_usd_exact"`
		ChargedTotal  string `json:"charged_cost_usd_exact"`
		Items         []struct {
			ItemID            string `json:"item_id"`
			Quantity          int64  `json:"quantity"`
			Unit              string `json:"unit"`
			PriceUnit         string `json:"price_unit"`
			UnitPriceUSDExact string `json:"unit_price_usd_exact"`
			OriginalCostExact string `json:"original_cost_usd_exact"`
			CustomerCostExact string `json:"cost_usd_exact"`
			PricingType       string `json:"pricing_type"`
		} `json:"items"`
	}
	if err := json.Unmarshal(repo.commit.BillingBreakdown, &snapshot); err != nil {
		t.Fatal(err)
	}
	if snapshot.OfficialTotal != "1.254000000000" || snapshot.OriginalTotal != "1.274" || snapshot.ChargedTotal != "1.0232" {
		t.Fatalf("snapshot totals=%+v", snapshot)
	}
	tool := snapshot.Items[len(snapshot.Items)-1]
	if tool.ItemID != "web_search" || tool.Quantity != 2 || tool.Unit != "calls" || tool.PriceUnit != "1K_calls" || tool.UnitPriceUSDExact != "10" || tool.OriginalCostExact != "0.02" || tool.CustomerCostExact != "0.02" || tool.PricingType != "platform_fixed" {
		t.Fatalf("tool line=%+v", tool)
	}
	if len(cache.spend) != 1 || cache.spend[0].cents != 101 {
		t.Fatalf("spend projection=%#v, want model-only conservative cents", cache.spend)
	}
}

func TestBillingFinalizedV3SettlesLLMAndPendingWebSearchInOneCharge(t *testing.T) {
	usageTS := time.Date(2026, 8, 31, 1, 2, 3, 0, time.UTC)
	repo := &billingFinalizedRepoStub{commitApplied: true, context: &BillingUsageContext{
		TargetKind: BillingFinalizedTargetUsage, Family: "openai", APIKeyID: 8, UsageTS: usageTS,
		ReportSchemaVersion: 3, ToolBillingStatus: "waiting_bill", ToolSuccessfulCalls: 2,
		ToolPricingSnapshot: json.RawMessage(`{"version":1,"tool_type":"web_search","unit_price_usd_exact":"10","price_unit":"1K_calls","pricing_type":"platform_fixed"}`),
		DiscountSnapshot:    []DiscountRule{{WorkspaceID: 7, TargetType: DiscountTargetModel, TargetKey: "gpt-5", DiscountOffPercent: money.DecimalFromInt64(20)}},
	}}
	cache := &billingSpendProjectorStub{}
	uc := NewBillingFinalizedUsecase(repo, cache, log.NewStdLogger(io.Discard))

	if _, err := uc.HandleBillingFinalized(context.Background(), validBillingFinalizedJSON(`{"type":"input_tokens","tokenCount":250400,"unitPrice":"5.000000000000","priceUnit":"1M_tokens","amount":"1.254000000000","pricingType":"standard"}`)); err != nil {
		t.Fatal(err)
	}
	if repo.commit == nil || !repo.commit.SettlePendingTool || repo.commit.NewChargeUSD != "1.0232" || repo.commit.ToolCostUSD != "0.02" {
		t.Fatalf("commit=%+v", repo.commit)
	}
	if len(cache.spend) != 1 || cache.spend[0].cents != 103 {
		t.Fatalf("spend=%+v, want unified conservative 103 cents", cache.spend)
	}
}

func TestBillingUnavailableV3StillSettlesPendingWebSearch(t *testing.T) {
	usageTS := time.Date(2026, 8, 31, 1, 2, 3, 0, time.UTC)
	repo := &billingFinalizedRepoStub{unavailableApplied: true, context: &BillingUsageContext{
		TargetKind: BillingFinalizedTargetUsage, APIKeyID: 8, UsageTS: usageTS,
		ReportSchemaVersion: 3, ToolBillingStatus: "waiting_bill", ToolSuccessfulCalls: 2,
		ToolPricingSnapshot: json.RawMessage(`{"version":1,"tool_type":"web_search","unit_price_usd_exact":"10","price_unit":"1K_calls","pricing_type":"platform_fixed"}`),
	}}
	cache := &billingSpendProjectorStub{}
	result, err := NewBillingFinalizedUsecase(repo, cache, log.NewStdLogger(io.Discard)).HandleBillingFinalized(context.Background(), unavailableBillingFinalizedV2JSON())
	if err != nil || result.Outcome != BillingFinalizedOutcomeUnavailable {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	if repo.unavailableInput == nil || !repo.unavailableInput.SettlePendingTool || repo.unavailableInput.NewChargeUSD != "0.02" || repo.unavailableInput.ToolCostUSD != "0.02" {
		t.Fatalf("unavailable=%+v", repo.unavailableInput)
	}
	if len(cache.spend) != 1 || cache.spend[0].cents != 2 {
		t.Fatalf("spend=%+v, want WebSearch-only 2 cents", cache.spend)
	}
}

func TestBillingFinalizedDoesNotChargeFailedWebSearchAttempts(t *testing.T) {
	repo := &billingFinalizedRepoStub{commitApplied: true, context: &BillingUsageContext{
		TargetKind:        BillingFinalizedTargetUsage,
		ToolBillingStatus: "not_applicable",
	}}
	uc := NewBillingFinalizedUsecase(repo, nil, log.NewStdLogger(io.Discard))
	if _, err := uc.HandleBillingFinalized(context.Background(), validBillingFinalizedJSON(`{"type":"input_tokens","tokenCount":250400,"unitPrice":"5.000000000000","priceUnit":"1M_tokens","amount":"1.254000000000","pricingType":"standard"}`)); err != nil {
		t.Fatal(err)
	}
	if repo.commit == nil || repo.commit.OriginalTotalUSD != "1.254" || repo.commit.DiscountedTotalUSD != "1.254" {
		t.Fatalf("commit=%+v", repo.commit)
	}
	var snapshot struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(repo.commit.BillingBreakdown, &snapshot); err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Items) != 1 {
		t.Fatalf("failed search attempts must not add a billing line: %v", snapshot.Items)
	}
}

func TestBillingFinalizedFailsClosedOnInconsistentStoredToolSettlement(t *testing.T) {
	repo := &billingFinalizedRepoStub{context: &BillingUsageContext{
		TargetKind: BillingFinalizedTargetUsage, ToolBillingStatus: "settled",
		ToolSuccessfulCalls: 1, ToolOriginalCostUSD: "0.01", ToolCostUSD: "0.02",
	}}
	uc := NewBillingFinalizedUsecase(repo, nil, log.NewStdLogger(io.Discard))
	_, err := uc.HandleBillingFinalized(context.Background(), validBillingFinalizedJSON(`{"type":"input_tokens","tokenCount":250400,"unitPrice":"5.000000000000","priceUnit":"1M_tokens","amount":"1.254000000000","pricingType":"standard"}`))
	if !errors.Is(err, ErrBillingFinalizedPermanent) || repo.commit != nil || len(repo.failed) != 1 {
		t.Fatalf("err=%v commit=%+v failed=%v", err, repo.commit, repo.failed)
	}
}

func TestBillingFinalizedProjectsMatchedPriceTimeRangeSnapshot(t *testing.T) {
	repo := &billingFinalizedRepoStub{commitApplied: true, context: &BillingUsageContext{Family: "openai"}}
	uc := NewBillingFinalizedUsecase(repo, nil, log.NewStdLogger(io.Discard))
	body := validBillingFinalizedJSON(`{"type":"input_tokens","tokenCount":250400,"unitPrice":"5.000000000000","priceUnit":"1M_tokens","amount":"1.254000000000","pricingType":"standard"}`)
	body = []byte(replaceOnce(string(body), `"modelCode":"gpt-5"`, `"modelCode":"gpt-5","priceTimeRange":{"name":"Workday","weekdays":[1,2,3,4,5],"startMinute":300,"endMinute":960,"timeZone":"Asia/Shanghai","utcOffset":"+08:00"}`))

	if _, err := uc.HandleBillingFinalized(context.Background(), body); err != nil {
		t.Fatalf("HandleBillingFinalized: %v", err)
	}
	if repo.commit == nil || repo.commit.Event.Billing.PriceTimeRange == nil {
		t.Fatalf("commit = %+v, want price time-range evidence", repo.commit)
	}
	var snapshot map[string]json.RawMessage
	if err := json.Unmarshal(repo.commit.BillingBreakdown, &snapshot); err != nil {
		t.Fatal(err)
	}
	var priceRange struct {
		Name        string `json:"name"`
		Weekdays    []int  `json:"weekdays"`
		StartMinute int    `json:"start_minute"`
		EndMinute   int    `json:"end_minute"`
		TimeZone    string `json:"time_zone"`
		UTCOffset   string `json:"utc_offset"`
	}
	if err := json.Unmarshal(snapshot["price_time_range"], &priceRange); err != nil {
		t.Fatalf("price_time_range snapshot missing: %v; breakdown=%s", err, repo.commit.BillingBreakdown)
	}
	if priceRange.Name != "Workday" || !reflect.DeepEqual(priceRange.Weekdays, []int{1, 2, 3, 4, 5}) ||
		priceRange.StartMinute != 300 || priceRange.EndMinute != 960 ||
		priceRange.TimeZone != "Asia/Shanghai" || priceRange.UTCOffset != "+08:00" {
		t.Fatalf("price time-range = %+v", priceRange)
	}
}

func TestBillingFinalizedAcceptsLegacyDailyUTCSnapshot(t *testing.T) {
	repo := &billingFinalizedRepoStub{commitApplied: true, context: &BillingUsageContext{Family: "openai"}}
	uc := NewBillingFinalizedUsecase(repo, nil, log.NewStdLogger(io.Discard))
	body := validBillingFinalizedJSON(`{"type":"input_tokens","tokenCount":250400,"unitPrice":"5.000000000000","priceUnit":"1M_tokens","amount":"1.254000000000","pricingType":"standard"}`)
	body = []byte(replaceOnce(string(body), `"modelCode":"gpt-5"`, `"modelCode":"gpt-5","priceTimeRange":{"name":"Night","startMinute":1380,"endMinute":900,"timeZone":"UTC"}`))
	if _, err := uc.HandleBillingFinalized(context.Background(), body); err != nil {
		t.Fatalf("legacy HandleBillingFinalized: %v", err)
	}
	priceRange := repo.commit.Event.Billing.PriceTimeRange
	if priceRange.UTCOffset != "+00:00" || !reflect.DeepEqual(priceRange.Weekdays, []int{1, 2, 3, 4, 5, 6, 7}) {
		t.Fatalf("legacy price range = %+v", priceRange)
	}
}

func TestBillingFinalizedOmitsUnmatchedPriceTimeRangeSnapshot(t *testing.T) {
	repo := &billingFinalizedRepoStub{commitApplied: true, context: &BillingUsageContext{Family: "openai"}}
	uc := NewBillingFinalizedUsecase(repo, nil, log.NewStdLogger(io.Discard))
	body := validBillingFinalizedJSON(`{"type":"input_tokens","tokenCount":250400,"unitPrice":"5.000000000000","priceUnit":"1M_tokens","amount":"1.254000000000","pricingType":"standard"}`)
	if _, err := uc.HandleBillingFinalized(context.Background(), body); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(repo.commit.BillingBreakdown, []byte("price_time_range")) {
		t.Fatalf("unmatched bill invented time range: %s", repo.commit.BillingBreakdown)
	}
}

func TestBillingFinalizedRejectsInvalidPriceTimeRangeSnapshot(t *testing.T) {
	base := validBillingFinalizedJSON(`{"type":"input_tokens","tokenCount":250400,"unitPrice":"5.000000000000","priceUnit":"1M_tokens","amount":"1.254000000000","pricingType":"standard"}`)
	tests := map[string]string{
		"blank name":         `{"name":" ","weekdays":[1],"startMinute":1380,"endMinute":900,"timeZone":"UTC","utcOffset":"+00:00"}`,
		"invalid timezone":   `{"name":"Night","weekdays":[1],"startMinute":1380,"endMinute":900,"timeZone":"Mars/Olympus","utcOffset":"+00:00"}`,
		"empty weekdays":     `{"name":"Night","weekdays":[],"startMinute":1380,"endMinute":900,"timeZone":"Asia/Shanghai","utcOffset":"+08:00"}`,
		"unsorted weekdays":  `{"name":"Night","weekdays":[2,1],"startMinute":1380,"endMinute":900,"timeZone":"Asia/Shanghai","utcOffset":"+08:00"}`,
		"duplicate weekdays": `{"name":"Night","weekdays":[1,1],"startMinute":1380,"endMinute":900,"timeZone":"Asia/Shanghai","utcOffset":"+08:00"}`,
		"negative start":     `{"name":"Night","weekdays":[1],"startMinute":-1,"endMinute":900,"timeZone":"UTC","utcOffset":"+00:00"}`,
		"end above day":      `{"name":"Night","weekdays":[1],"startMinute":1380,"endMinute":1441,"timeZone":"UTC","utcOffset":"+00:00"}`,
		"empty interval":     `{"name":"Night","weekdays":[1],"startMinute":900,"endMinute":900,"timeZone":"UTC","utcOffset":"+00:00"}`,
		"invalid offset":     `{"name":"Night","weekdays":[1],"startMinute":1380,"endMinute":900,"timeZone":"UTC","utcOffset":"00:00"}`,
		"offset mismatch":    `{"name":"Night","weekdays":[1],"startMinute":1380,"endMinute":900,"timeZone":"Asia/Shanghai","utcOffset":"+09:00"}`,
	}
	for name, priceRange := range tests {
		t.Run(name, func(t *testing.T) {
			repo := &billingFinalizedRepoStub{}
			uc := NewBillingFinalizedUsecase(repo, nil, log.NewStdLogger(io.Discard))
			body := []byte(replaceOnce(string(base), `"modelCode":"gpt-5"`, `"modelCode":"gpt-5","priceTimeRange":`+priceRange))
			if _, err := uc.HandleBillingFinalized(context.Background(), body); !errors.Is(err, ErrBillingFinalizedPermanent) {
				t.Fatalf("err = %v, want permanent invalid-message rejection", err)
			}
			if repo.loadedEvent != nil || repo.commit != nil {
				t.Fatalf("invalid snapshot reached repository: loaded=%+v commit=%+v", repo.loadedEvent, repo.commit)
			}
		})
	}
}

func TestBillingFinalizedProjectsOfficialItemsIntoNormalizedTokenColumns(t *testing.T) {
	repo := &billingFinalizedRepoStub{commitApplied: true, context: &BillingUsageContext{Family: "anthropic"}}
	uc := NewBillingFinalizedUsecase(repo, nil, log.NewStdLogger(io.Discard))
	body := []byte(`{
		"eventId":"2051123456789012345","eventType":"billing.finalized","schemaVersion":1,
		"publishedAt":"2026-07-22T08:30:15.123Z",
		"billing":{"requestId":"2049987654321098765","apiType":"messages","modelCode":"claude-sonnet-4",
		"requestTime":"2026-07-22T08:30:12.000Z","billedAt":"2026-07-22T08:30:15.000Z",
		"totalTokens":245,"currency":"USD","items":[
			{"type":"input_tokens","tokenCount":10,"unitPrice":"0","priceUnit":"1M_tokens","amount":"0","pricingType":"standard"},
			{"type":"input_audio_tokens","tokenCount":2,"unitPrice":"0","priceUnit":"1M_tokens","amount":"0","pricingType":"standard"},
			{"type":"output_tokens","tokenCount":20,"unitPrice":"0","priceUnit":"1M_tokens","amount":"0","pricingType":"standard"},
			{"type":"output_text_tokens","tokenCount":3,"unitPrice":"0","priceUnit":"1M_tokens","amount":"0","pricingType":"standard"},
			{"type":"output_audio_tokens","tokenCount":4,"unitPrice":"0","priceUnit":"1M_tokens","amount":"0","pricingType":"standard"},
			{"type":"output_image_tokens","tokenCount":5,"unitPrice":"0","priceUnit":"1M_tokens","amount":"0","pricingType":"standard"},
			{"type":"cached_input_tokens","tokenCount":30,"unitPrice":"0","priceUnit":"1M_tokens","amount":"0","pricingType":"standard"},
			{"type":"cache_read_tokens","tokenCount":6,"unitPrice":"0","priceUnit":"1M_tokens","amount":"0","pricingType":"standard"},
			{"type":"output_cached_tokens","tokenCount":7,"unitPrice":"0","priceUnit":"1M_tokens","amount":"0","pricingType":"standard"},
			{"type":"reasoning_tokens","tokenCount":40,"unitPrice":"0","priceUnit":"1M_tokens","amount":"0","pricingType":"standard"},
			{"type":"cache_creation_5m_tokens","tokenCount":50,"unitPrice":"0","priceUnit":"1M_tokens","amount":"0","pricingType":"standard"},
			{"type":"cache_write_tokens","tokenCount":8,"unitPrice":"0","priceUnit":"1M_tokens","amount":"0","pricingType":"standard"},
			{"type":"cache_creation_1h_tokens","tokenCount":60,"unitPrice":"0","priceUnit":"1M_tokens","amount":"0","pricingType":"standard"}
		],"totalAmount":"0"}}
	`)

	if _, err := uc.HandleBillingFinalized(context.Background(), body); err != nil {
		t.Fatalf("HandleBillingFinalized: %v", err)
	}
	want := OfficialTokenUsage{
		InputTokens: 12, OutputTokens: 32, CachedTokens: 43, ReasoningTokens: 40,
		CacheWrite5mTokens: 58, CacheWrite1hTokens: 60,
	}
	if repo.commit == nil || repo.commit.TokenUsage != want {
		t.Fatalf("token usage=%+v, want %+v", repo.commit.TokenUsage, want)
	}
}

func TestBillingFinalizedRejectsTokenProjectionThatExceedsPostgresInteger(t *testing.T) {
	repo := &billingFinalizedRepoStub{context: &BillingUsageContext{Family: "openai"}}
	uc := NewBillingFinalizedUsecase(repo, nil, log.NewStdLogger(io.Discard))
	body := validBillingFinalizedJSON(`{"type":"input_tokens","tokenCount":2147483648,"unitPrice":"0","priceUnit":"1M_tokens","amount":"1.254000000000","pricingType":"standard"}`)

	_, err := uc.HandleBillingFinalized(context.Background(), body)
	if !errors.Is(err, ErrBillingFinalizedPermanent) {
		t.Fatalf("err=%v, want permanent token projection error", err)
	}
	if repo.commit != nil || len(repo.failed) != 1 {
		t.Fatalf("commit=%+v failed=%v, want failed row without commit", repo.commit, repo.failed)
	}
}

func TestBillingFinalizedUsesFrozenCanonicalFamilyDiscount(t *testing.T) {
	repo := &billingFinalizedRepoStub{commitApplied: true, context: &BillingUsageContext{
		Family: "Zhipu AI",
		DiscountSnapshot: []DiscountRule{{
			WorkspaceID: 7, TargetType: DiscountTargetFamily, TargetKey: "Zhipu AI",
			DiscountOffPercent: money.DecimalFromInt64(25),
		}},
	}}
	uc := NewBillingFinalizedUsecase(repo, nil, log.NewStdLogger(io.Discard))
	body := validBillingFinalizedJSON(`{"type":"input_tokens","tokenCount":250400,"unitPrice":"5.000000000000","priceUnit":"1M_tokens","amount":"1.254000000000","pricingType":"standard"}`)
	body = []byte(replaceOnce(string(body), `"modelCode":"gpt-5"`, `"modelCode":"glm-5.2"`))

	if _, err := uc.HandleBillingFinalized(context.Background(), body); err != nil {
		t.Fatalf("HandleBillingFinalized: %v", err)
	}
	if repo.commit == nil || repo.commit.DiscountOffPercent != "25" || repo.commit.DiscountedTotalUSD != "0.9405" {
		t.Fatalf("commit=%+v, want Zhipu AI family discount", repo.commit)
	}
}

func TestBillingFinalizedRejectsMissingLocalRequest(t *testing.T) {
	repo := &billingFinalizedRepoStub{loadErr: ErrBillingFinalizedRequestNotFound}
	uc := NewBillingFinalizedUsecase(repo, nil, log.NewStdLogger(io.Discard))
	_, err := uc.HandleBillingFinalized(context.Background(), validBillingFinalizedJSON(`{"type":"input_tokens","tokenCount":1,"unitPrice":"1","priceUnit":"1M_tokens","amount":"1.254000000000","pricingType":"standard"}`))
	if !errors.Is(err, ErrBillingFinalizedRequestNotFound) || !errors.Is(err, ErrBillingFinalizedTemporary) || errors.Is(err, ErrBillingFinalizedPermanent) {
		t.Fatalf("err=%v, want temporary missing-request error", err)
	}
	if repo.loadedEvent == nil || repo.commit != nil {
		t.Fatalf("loadedEvent=%+v commit=%+v", repo.loadedEvent, repo.commit)
	}
	if len(repo.failed) != 0 {
		t.Fatalf("missing usage was marked failed: %v", repo.failed)
	}
}

func TestBillingFinalizedReportsIdempotentDuplicate(t *testing.T) {
	repo := &billingFinalizedRepoStub{context: &BillingUsageContext{AlreadySettled: true}}
	uc := NewBillingFinalizedUsecase(repo, nil, log.NewStdLogger(io.Discard))
	result, err := uc.HandleBillingFinalized(context.Background(), validBillingFinalizedJSON(`{"type":"input_tokens","tokenCount":1,"unitPrice":"1","priceUnit":"1M_tokens","amount":"1.254000000000","pricingType":"standard"}`))
	if err != nil || result.Outcome != BillingFinalizedOutcomeDuplicate || repo.commit != nil {
		t.Fatalf("result=%+v err=%v commit=%+v", result, err, repo.commit)
	}
}

func TestBillingFinalizedReportsConcurrentCommitAsDuplicateWithoutSpendProjection(t *testing.T) {
	repo := &billingFinalizedRepoStub{context: &BillingUsageContext{APIKeyID: 8, UsageTS: time.Now()}}
	cache := &billingSpendProjectorStub{}
	uc := NewBillingFinalizedUsecase(repo, cache, log.NewStdLogger(io.Discard))
	result, err := uc.HandleBillingFinalized(context.Background(), validBillingFinalizedJSON(`{"type":"input_tokens","tokenCount":1,"unitPrice":"1","priceUnit":"1M_tokens","amount":"1.254000000000","pricingType":"standard"}`))
	if err != nil || result.Outcome != BillingFinalizedOutcomeDuplicate || repo.commit == nil {
		t.Fatalf("result=%+v err=%v commit=%+v", result, err, repo.commit)
	}
	if len(cache.spend) != 0 {
		t.Fatalf("duplicate projected spend: %#v", cache.spend)
	}
}

func TestBillingFinalizedDistinguishesConcurrentDuplicateFromMissingUsage(t *testing.T) {
	body := validBillingFinalizedJSON(`{"type":"input_tokens","tokenCount":1,"unitPrice":"1","priceUnit":"1M_tokens","amount":"1.254000000000","pricingType":"standard"}`)
	duplicate := NewBillingFinalizedUsecase(&billingFinalizedRepoStub{context: &BillingUsageContext{AlreadySettled: true}}, nil, log.NewStdLogger(io.Discard))
	result, err := duplicate.HandleBillingFinalized(context.Background(), body)
	if err != nil || result.Outcome != BillingFinalizedOutcomeDuplicate {
		t.Fatalf("concurrent result=%+v err=%v", result, err)
	}

	missing := NewBillingFinalizedUsecase(&billingFinalizedRepoStub{loadErr: ErrBillingFinalizedRequestNotFound}, nil, log.NewStdLogger(io.Discard))
	result, err = missing.HandleBillingFinalized(context.Background(), body)
	if !errors.Is(err, ErrBillingFinalizedRequestNotFound) || result.Outcome != "" {
		t.Fatalf("missing result=%+v err=%v, want request-not-found retry", result, err)
	}
}

func TestBillingFinalizedClassifiesInvalidAndMissingRequestReasons(t *testing.T) {
	uc := NewBillingFinalizedUsecase(&billingFinalizedRepoStub{}, nil, log.NewStdLogger(io.Discard))
	result, err := uc.HandleBillingFinalized(context.Background(), []byte(`{"eventId":"2051123456789012345"}`))
	if !errors.Is(err, ErrBillingFinalizedPermanent) || BillingFinalizedFailureReason(err) != BillingFinalizedReasonInvalidMessage || result.EventID != "2051123456789012345" {
		t.Fatalf("invalid result=%+v err=%v reason=%q", result, err, BillingFinalizedFailureReason(err))
	}
	missing := fmt.Errorf("%w: no local usage", ErrBillingFinalizedRequestNotFound)
	if BillingFinalizedFailureReason(missing) != BillingFinalizedReasonRequestNotFound || !errors.Is(missing, ErrBillingFinalizedTemporary) || errors.Is(missing, ErrBillingFinalizedPermanent) {
		t.Fatalf("missing err=%v reason=%q", missing, BillingFinalizedFailureReason(missing))
	}
}

func TestBillingFinalizedAcceptsOpaqueBillingRequestID(t *testing.T) {
	repo := &billingFinalizedRepoStub{context: &BillingUsageContext{AlreadySettled: true}}
	uc := NewBillingFinalizedUsecase(repo, nil, log.NewStdLogger(io.Discard))
	body := validBillingFinalizedJSON(`{"type":"input_tokens","tokenCount":1,"unitPrice":"1","priceUnit":"1M_tokens","amount":"1.254000000000","pricingType":"standard"}`)
	body = []byte(replaceOnce(string(body), `"requestId":"2049987654321098765"`, `"requestId":"resource:req_01H/abc-XYZ"`))
	if _, err := uc.HandleBillingFinalized(context.Background(), body); err != nil {
		t.Fatalf("HandleBillingFinalized: %v", err)
	}
}

func TestBillingFinalizedRejectsNULInOpaqueBillingRequestID(t *testing.T) {
	repo := &billingFinalizedRepoStub{}
	uc := NewBillingFinalizedUsecase(repo, nil, log.NewStdLogger(io.Discard))
	body := validBillingFinalizedJSON(`{"type":"input_tokens","tokenCount":1,"unitPrice":"1","priceUnit":"1M_tokens","amount":"1.254000000000","pricingType":"standard"}`)
	body = []byte(replaceOnce(string(body), `"requestId":"2049987654321098765"`, `"requestId":"resource\u0000request"`))
	if _, err := uc.HandleBillingFinalized(context.Background(), body); !errors.Is(err, ErrBillingFinalizedPermanent) {
		t.Fatalf("err=%v, want permanent contract error", err)
	}
}

func TestBillingFinalizedRejectsPermanentContractErrors(t *testing.T) {
	tests := map[string][]byte{
		"sum mismatch":    validBillingFinalizedJSON(`{"type":"input_tokens","tokenCount":1,"unitPrice":"1","priceUnit":"1M_tokens","amount":"1.25","pricingType":"standard"}`),
		"non Z time":      []byte(string(validBillingFinalizedJSON(`{"type":"input_tokens","tokenCount":1,"unitPrice":"1","priceUnit":"1M_tokens","amount":"1.254000000000","pricingType":"standard"}`))[:0]),
		"exponent amount": validBillingFinalizedJSON(`{"type":"input_tokens","tokenCount":1,"unitPrice":"1","priceUnit":"1M_tokens","amount":"1.254e0","pricingType":"standard"}`),
	}
	valid := validBillingFinalizedJSON(`{"type":"input_tokens","tokenCount":1,"unitPrice":"1","priceUnit":"1M_tokens","amount":"1.254000000000","pricingType":"standard"}`)
	tests["non Z time"] = []byte(replaceOnce(string(valid), "2026-07-22T08:30:15.123Z", "2026-07-22T08:30:15.123+00:00"))
	for name, body := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := NewBillingFinalizedUsecase(&billingFinalizedRepoStub{}, nil, log.NewStdLogger(io.Discard)).HandleBillingFinalized(context.Background(), body)
			if !errors.Is(err, ErrBillingFinalizedPermanent) {
				t.Fatalf("err=%v, want permanent", err)
			}
		})
	}
}

func TestBillingFinalizedRejectsNumericIntegerOverflow(t *testing.T) {
	repo := &billingFinalizedRepoStub{}
	uc := NewBillingFinalizedUsecase(repo, nil, log.NewStdLogger(io.Discard))
	body := validBillingFinalizedJSON(`{"type":"input_tokens","tokenCount":1,"unitPrice":"1","priceUnit":"1M_tokens","amount":"100000000000000000000","pricingType":"standard"}`)
	body = []byte(replaceOnce(string(body), `"totalAmount":"1.254000000000"`, `"totalAmount":"100000000000000000000"`))
	if _, err := uc.HandleBillingFinalized(context.Background(), body); !errors.Is(err, ErrBillingFinalizedPermanent) {
		t.Fatalf("expected permanent numeric overflow error, got %v", err)
	}
}

func TestBillingFinalizedRejectsInt64CentsOverflow(t *testing.T) {
	repo := &billingFinalizedRepoStub{}
	uc := NewBillingFinalizedUsecase(repo, nil, log.NewStdLogger(io.Discard))
	body := validBillingFinalizedJSON(`{"type":"input_tokens","tokenCount":1,"unitPrice":"1","priceUnit":"1M_tokens","amount":"100000000000000000","pricingType":"standard"}`)
	body = []byte(replaceOnce(string(body), `"totalAmount":"1.254000000000"`, `"totalAmount":"100000000000000000"`))
	if _, err := uc.HandleBillingFinalized(context.Background(), body); !errors.Is(err, ErrBillingFinalizedPermanent) {
		t.Fatalf("expected permanent cents overflow error, got %v", err)
	}
}

func TestBillingFinalizedAllocatesDiscountRoundingResidual(t *testing.T) {
	repo := &billingFinalizedRepoStub{commitApplied: true, context: &BillingUsageContext{
		DiscountSnapshot: []DiscountRule{{WorkspaceID: 7, TargetType: DiscountTargetAll, TargetKey: "*", DiscountOffPercent: money.DecimalFromInt64(50)}},
	}}
	uc := NewBillingFinalizedUsecase(repo, nil, log.NewStdLogger(io.Discard))
	body := validBillingFinalizedJSON(`{"type":"a","tokenCount":1,"unitPrice":"0.000000000000000001","priceUnit":"1M_tokens","amount":"0.000000000000000001","pricingType":"standard"},{"type":"b","tokenCount":1,"unitPrice":"0.000000000000000001","priceUnit":"1M_tokens","amount":"0.000000000000000001","pricingType":"standard"}`)
	body = []byte(replaceOnce(string(body), `"totalAmount":"1.254000000000"`, `"totalAmount":"0.000000000000000002"`))
	if _, err := uc.HandleBillingFinalized(context.Background(), body); err != nil {
		t.Fatal(err)
	}
	var snapshot struct {
		Items []struct {
			Cost string `json:"cost_usd_exact"`
		} `json:"items"`
		Subtotal string `json:"subtotal_usd_exact"`
	}
	if err := json.Unmarshal(repo.commit.BillingBreakdown, &snapshot); err != nil {
		t.Fatal(err)
	}
	sum := decimal.Zero
	for _, item := range snapshot.Items {
		value, err := decimal.NewFromString(item.Cost)
		if err != nil {
			t.Fatal(err)
		}
		sum = sum.Add(value)
	}
	if sum.String() != snapshot.Subtotal {
		t.Fatalf("item sum %s != subtotal %s", sum, snapshot.Subtotal)
	}
}

func validBillingFinalizedJSON(item string) []byte {
	return []byte(`{
		"eventId":"2051123456789012345","eventType":"billing.finalized","schemaVersion":1,
		"publishedAt":"2026-07-22T08:30:15.123Z","futureTopLevel":true,
		"billing":{"requestId":"2049987654321098765","apiType":"chat","modelCode":"gpt-5",
		"requestTime":"2026-07-22T08:30:12.000Z","billedAt":"2026-07-22T08:30:15.000Z",
		"totalTokens":250400,"currency":"USD","items":[` + item + `],"totalAmount":"1.254000000000"}}
	`)
}

func unavailableBillingFinalizedV2JSON() []byte {
	return []byte(`{
		"eventId":"2051123456789012347","eventType":"billing.finalized","schemaVersion":2,
		"publishedAt":"2026-07-22T08:32:15.123Z",
		"billing":{"settlementOutcome":"UNAVAILABLE","requestId":"2049987654321098767","apiType":"chat","modelCode":"gpt-5",
		"requestTime":"2026-07-22T08:32:12.000Z","billedAt":"2026-07-22T08:32:15.000Z",
		"totalTokens":null,"currency":"USD","items":[],"totalAmount":null}}
	`)
}

func replaceOnce(input, old, replacement string) string {
	for i := 0; i+len(old) <= len(input); i++ {
		if input[i:i+len(old)] == old {
			return input[:i] + replacement + input[i+len(old):]
		}
	}
	return input
}
