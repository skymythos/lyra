//go:build integration

package data

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func ttlFixture(t *testing.T, upstream string) (*gorm.DB, *supplyRepo, biz.SupplyReserveInput, *biz.SupplyModel, *biz.SupplyOffer) {
	t.Helper()
	db, port := newGatewaySupplyCostIntegrationDB(t)
	repo := port.(*supplyRepo)
	family := "openai"
	if upstream == "anthropic_messages" {
		family = "anthropic"
	}
	input, output, cached := ttlPrice(t, "1"), ttlPrice(t, "2"), ttlPrice(t, "0.5")
	model := biz.SupplyModel{Slug: "ttl-model", DisplayName: "TTL model", EmployeeInputPrice: input, EmployeeOutputPrice: output, EmployeeCachedInputPrice: cached, ExposedProtocols: []string{upstream}, ExposedProtocolsSet: true}
	offer := biz.SupplyOffer{UpstreamModel: "ttl-upstream", Protocols: []string{upstream}, InputPrice: *input, OutputPrice: *output, CachedInputPrice: *cached, CacheWritePricingContract: "ttl_split_v1", CacheWritePricingContractSet: true, Weight: 1, MaxInputTokens: 1000, MaxOutputTokens: 100, Enabled: true}
	if family == "anthropic" {
		model.EmployeeCacheWrite5mPrice, model.EmployeeCacheWrite1hPrice = ttlPrice(t, "5"), ttlPrice(t, "6")
		offer.CacheWrite5mPrice, offer.CacheWrite1hPrice = ttlPrice(t, "3"), ttlPrice(t, "4")
	} else {
		model.EmployeeCacheWrite30mPrice, model.EmployeeCacheWrite12hPrice = ttlPrice(t, "5"), ttlPrice(t, "6")
		offer.CacheWrite30mPrice, offer.CacheWrite12hPrice = ttlPrice(t, "3"), ttlPrice(t, "4")
	}
	ctx := context.Background()
	storedModel, err := repo.UpsertModel(ctx, model)
	if err != nil {
		t.Fatal(err)
	}
	provider, err := repo.UpsertProvider(ctx, biz.SupplyProvider{Name: "TTL supplier", Slug: "ttl-supplier", BaseURLs: map[string]string{family: "https://example.com"}, APIKey: "fixture-only", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.CreditProvider(ctx, provider.ID, *ttlPrice(t, "1"), "ttl-credit"); err != nil {
		t.Fatal(err)
	}
	offer.ModelID, offer.ProviderID = storedModel.ID, provider.ID
	storedOffer, err := repo.UpsertOffer(ctx, offer)
	if err != nil {
		t.Fatal(err)
	}
	bound := int64(1000)
	in := biz.SupplyReserveInput{ContractVersion: 2, APIKeyID: 12, RequestID: uuid.NewString(), Model: storedModel.Slug, Protocol: upstream, CandidateProtocols: []string{upstream}, InputBound: &bound}
	return db, repo, in, storedModel, storedOffer
}

func TestTTLWriteIncompleteQuoteAndRetailClearPostgres(t *testing.T) {
	for _, upstream := range []string{"anthropic_messages", "openai_responses"} {
		t.Run(upstream, func(t *testing.T) {
			db, repo, in, model, offer := ttlFixture(t, upstream)
			changed := *model
			if upstream == "anthropic_messages" {
				changed.EmployeeCacheWrite1hPrice, changed.EmployeeCacheWrite1hPriceSet = nil, true
			} else {
				changed.EmployeeCacheWrite12hPrice, changed.EmployeeCacheWrite12hPriceSet = nil, true
			}
			if _, err := repo.UpsertModel(context.Background(), changed); apierr.From(err).Code != apierr.ValidationFailed {
				t.Fatalf("retail clear admitted: %v", err)
			}
			column := "cache_write_1h_price"
			if upstream == "openai_responses" {
				column = "cache_write_12h_price"
			}
			if err := db.Model(&SupplyModelOffer{}).Where("id=?", offer.ID).Update(column, nil).Error; err != nil {
				t.Fatal(err)
			}
			if _, err := repo.Reserve(context.Background(), in); err == nil {
				t.Fatalf("incomplete offer dispatched: %v", err)
			}
			var count int64
			if err := db.Model(&SupplyReservation{}).Count(&count).Error; err != nil || count != 0 {
				t.Fatalf("failed reserve wrote rows=%d %v", count, err)
			}
		})
	}
}

func TestTTLWriteOfferCannotEnterLegacyReservePostgres(t *testing.T) {
	for _, version := range []int{0, 1} {
		t.Run(fmt.Sprint(version), func(t *testing.T) {
			db, repo, in, _, _ := ttlFixture(t, "anthropic_messages")
			in.ContractVersion = version
			if _, err := repo.Reserve(context.Background(), in); err == nil {
				t.Fatalf("legacy reserve admitted TTL offer: %v", err)
			}
			var count int64
			if err := db.Model(&SupplyReservation{}).Count(&count).Error; err != nil || count != 0 {
				t.Fatalf("legacy reserve wrote rows=%d %v", count, err)
			}
		})
	}
}

func TestTTLWriteRetryUsesRootRetailSnapshotPostgres(t *testing.T) {
	db, repo, in, model, _ := ttlFixture(t, "openai_responses")
	ctx := context.Background()
	second, err := repo.UpsertProvider(ctx, biz.SupplyProvider{Name: "second TTL supplier", Slug: "second-ttl", BaseURLs: map[string]string{"openai": "https://second.example.com"}, APIKey: "fixture-second", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.CreditProvider(ctx, second.ID, *ttlPrice(t, "1"), "second-credit"); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.UpsertOffer(ctx, biz.SupplyOffer{ModelID: model.ID, ProviderID: second.ID, UpstreamModel: "second-upstream", Protocols: []string{"openai_responses"}, InputPrice: *ttlPrice(t, "1"), OutputPrice: *ttlPrice(t, "2"), CachedInputPrice: *ttlPrice(t, "0.5"), CacheWritePricingContract: "ttl_split_v1", CacheWritePricingContractSet: true, CacheWrite30mPrice: ttlPrice(t, "7"), CacheWrite12hPrice: ttlPrice(t, "8"), Weight: 1, MaxInputTokens: 1000, MaxOutputTokens: 100, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	root, err := repo.Reserve(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Claim(ctx, biz.SupplyClaimInput{APIKeyID: 12, RequestID: in.RequestID, ReservationID: root.ReservationID, AffinityVersion: root.AffinityVersion}); err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&SupplyModel{}).Where("id=?", model.ID).Update("employee_cache_write_12h_price", nil).Error; err != nil {
		t.Fatal(err)
	}
	in.PreviousReservationID, in.PreviousStatus = root.ReservationID, 503
	child, err := repo.Reserve(ctx, in)
	if err != nil || child.ProviderID != second.ID {
		t.Fatalf("retry=%+v %v", child, err)
	}
	replay, err := repo.Reserve(ctx, in)
	if err != nil || !replay.Replayed || replay.ReservationID != child.ReservationID {
		t.Fatalf("retry replay=%+v %v", replay, err)
	}
	var rootRow, childRow SupplyReservation
	if err := db.Where("id=?", root.ReservationID).Take(&rootRow).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Where("id=?", child.ReservationID).Take(&childRow).Error; err != nil {
		t.Fatal(err)
	}
	if childRow.EmployeeCacheWrite12hPrice == nil || childRow.EmployeeCacheWrite12hPrice.String() != "6" || childRow.CacheWrite12hPrice == nil || childRow.CacheWrite12hPrice.String() != "8" || childRow.EmployeeReservedAmount.Cmp(rootRow.EmployeeReservedAmount) > 0 {
		t.Fatalf("retry widened root quote: root=%+v child=%+v", rootRow, childRow)
	}
}

func TestTTLWriteReviewAndRecordedBucketsPostgres(t *testing.T) {
	for _, tc := range []struct {
		upstream, valid, invalid string
		first, second            int
	}{
		{"anthropic_messages", `{"input_tokens":700,"output_tokens":50,"cache_read_input_tokens":100,"cache_creation_input_tokens":200,"cache_creation":{"ephemeral_5m_input_tokens":100,"ephemeral_1h_input_tokens":100}}`, `{"input_tokens":700,"output_tokens":50,"cache_read_input_tokens":100,"cache_creation_input_tokens":200,"cache_creation":{"ephemeral_5m_input_tokens":200}}`, 100, 100},
		{"openai_responses", `{"input_tokens":1000,"output_tokens":50,"input_tokens_details":{"cached_tokens":100,"cache_write_tokens":200,"cache_write_tokens_details":{"ttl_30m_tokens":100,"ttl_12h_tokens":100}}}`, `{"input_tokens":1000,"output_tokens":50,"input_tokens_details":{"cached_tokens":100,"cache_write_tokens":200,"cache_write_tokens_details":{"ttl_30m_tokens":200}}}`, 100, 100},
	} {
		t.Run(tc.upstream, func(t *testing.T) {
			db, repo, in, _, _ := ttlFixture(t, tc.upstream)
			ctx := context.Background()
			reservation, err := repo.Reserve(ctx, in)
			if err != nil {
				t.Fatal(err)
			}
			if err := repo.Claim(ctx, biz.SupplyClaimInput{APIKeyID: 12, RequestID: in.RequestID, ReservationID: reservation.ReservationID, AffinityVersion: reservation.AffinityVersion}); err != nil {
				t.Fatal(err)
			}
			makeReport := func(raw string) biz.GatewayRawReport {
				var usage map[string]any
				if err := json.Unmarshal([]byte(raw), &usage); err != nil {
					t.Fatal(err)
				}
				family := "openai"
				if tc.upstream == "anthropic_messages" {
					family = "anthropic"
				}
				return biz.GatewayRawReport{SchemaVersion: 3, APIKeyID: 12, RequestID: in.RequestID, SupplyReservationID: reservation.ReservationID, UpstreamRequestID: "provider-id", Model: in.Model, Family: family, Status: "success", DeliveryStatus: "completed", Usage: usage, ProviderUsage: json.RawMessage(raw), Ts: time.Now().UTC()}
			}
			uc := reviewUsecase(db)
			bad := makeReport(tc.invalid)
			for range 2 {
				result, err := uc.ProcessUsage(ctx, bad)
				if err != nil || result.Settled {
					t.Fatalf("invalid TTL usage settled: %+v %v", result, err)
				}
			}
			state := reviewFinancialState(t, db, reservation.ReservationID)
			if state.status != "unknown" || state.budgetStatus != "unknown" || state.unknownLedgers != 1 || state.settleLedgers != 0 || state.unresolvedFacts != 1 {
				t.Fatalf("bad review state=%+v", state)
			}
			good := makeReport(tc.valid)
			good.Ts = bad.Ts
			for range 2 {
				result, err := uc.ProcessUsage(ctx, good)
				if err != nil || !result.Settled {
					t.Fatalf("corrected TTL usage not settled: %+v %v", result, err)
				}
			}
			var record UsageRecord
			if err := db.Where("request_id=?", in.RequestID).Take(&record).Error; err != nil {
				t.Fatal(err)
			}
			if !record.Settled || record.CacheWriteTokens != 0 && tc.upstream == "anthropic_messages" || record.CacheWrite30mTokens != 0 && tc.upstream == "anthropic_messages" || record.CacheWrite12hTokens != 0 && tc.upstream == "anthropic_messages" {
				t.Fatalf("invalid usage record %+v", record)
			}
			if tc.upstream == "openai_responses" && (record.CacheWriteTokens != 200 || record.CacheWrite30mTokens != tc.first || record.CacheWrite12hTokens != tc.second) {
				t.Fatalf("Responses usage record %+v", record)
			}
			if tc.upstream == "anthropic_messages" && (record.CacheWrite5mTokens != tc.first || record.CacheWrite1hTokens != tc.second) {
				t.Fatalf("Messages usage record %+v", record)
			}
		})
	}
}

func TestTTLWriteLowPriceInputOverrunRemainsUnknownPostgres(t *testing.T) {
	db, repo, in, _, _ := ttlFixture(t, "openai_responses")
	ctx := context.Background()
	reservation, err := repo.Reserve(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Claim(ctx, biz.SupplyClaimInput{APIKeyID: 12, RequestID: in.RequestID, ReservationID: reservation.ReservationID, AffinityVersion: reservation.AffinityVersion}); err != nil {
		t.Fatal(err)
	}
	raw := `{"input_tokens":1100,"output_tokens":0,"input_tokens_details":{"cached_tokens":0,"cache_write_tokens":100,"cache_write_tokens_details":{"ttl_30m_tokens":100,"ttl_12h_tokens":0}}}`
	var usage map[string]any
	if err := json.Unmarshal([]byte(raw), &usage); err != nil {
		t.Fatal(err)
	}
	report := biz.GatewayRawReport{SchemaVersion: 3, APIKeyID: 12, RequestID: in.RequestID, SupplyReservationID: reservation.ReservationID, UpstreamRequestID: "provider-overrun", Model: in.Model, Family: "openai", Status: "success", DeliveryStatus: "completed", Usage: usage, ProviderUsage: json.RawMessage(raw), Ts: time.Now().UTC()}
	result, err := reviewUsecase(db).ProcessUsage(ctx, report)
	if err != nil || result.Settled {
		t.Fatalf("input overrun settled: %+v %v", result, err)
	}
	state := reviewFinancialState(t, db, reservation.ReservationID)
	if state.status != "unknown" || state.budgetStatus != "unknown" || state.settleLedgers != 0 || state.unknownLedgers != 1 || state.unresolvedFacts != 1 {
		t.Fatalf("overrun state=%+v", state)
	}
}

func TestTTLWriteConcurrentDuplicateReportsSettleOncePostgres(t *testing.T) {
	db, repo, in, _, offer := ttlFixture(t, "openai_responses")
	ctx := context.Background()
	reservation, err := repo.Reserve(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Claim(ctx, biz.SupplyClaimInput{APIKeyID: 12, RequestID: in.RequestID, ReservationID: reservation.ReservationID, AffinityVersion: reservation.AffinityVersion}); err != nil {
		t.Fatal(err)
	}
	const native = `{"input_tokens":1000,"output_tokens":50,"input_tokens_details":{"cached_tokens":100,"cache_write_tokens":200,"cache_write_tokens_details":{"ttl_30m_tokens":100,"ttl_12h_tokens":100}}}`
	var usage map[string]any
	if err := json.Unmarshal([]byte(native), &usage); err != nil {
		t.Fatal(err)
	}
	report := biz.GatewayRawReport{SchemaVersion: 3, APIKeyID: 12, RequestID: in.RequestID, SupplyReservationID: reservation.ReservationID, UpstreamRequestID: "provider-concurrent", Model: in.Model, Family: "openai", Status: "success", DeliveryStatus: "completed", Usage: usage, ProviderUsage: json.RawMessage(native), Ts: time.Now().UTC()}
	uc := reviewUsecase(db)
	const workers = 8
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			result, err := uc.ProcessUsage(ctx, report)
			if err != nil {
				errs <- err
				return
			}
			if !result.Settled {
				errs <- fmt.Errorf("duplicate report remained unsettled: %+v", result)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	if t.Failed() {
		return
	}
	var reservationRow SupplyReservation
	if err := db.Where("id=?", reservation.ReservationID).Take(&reservationRow).Error; err != nil {
		t.Fatal(err)
	}
	if reservationRow.Status != "settled" || reservationRow.SettledAmount == nil || reservationRow.SettledAmount.String() != "0.00155" || reservationRow.EmployeeSettledAmount == nil || reservationRow.EmployeeSettledAmount.String() != "0.00195" {
		t.Fatalf("reservation was repriced or unsettled: %+v", reservationRow)
	}
	var usageCount, settleLedgers int64
	if err := db.Model(&UsageRecord{}).Where("request_id=?", in.RequestID).Count(&usageCount).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&SupplyLedger{}).Where("reservation_id=? AND kind='settle'", reservation.ReservationID).Count(&settleLedgers).Error; err != nil {
		t.Fatal(err)
	}
	if usageCount != 1 || settleLedgers != 1 {
		t.Fatalf("duplicate rows: usage=%d settle_ledgers=%d", usageCount, settleLedgers)
	}
	var provider SupplyProvider
	if err := db.Where("id=?", offer.ProviderID).Take(&provider).Error; err != nil {
		t.Fatal(err)
	}
	if provider.AvailableBalance.String() != "0.99845" {
		t.Fatalf("provider was charged more than once: balance=%s", provider.AvailableBalance.String())
	}
}

func TestTTLWriteFrozenPricingAndSettlementPostgres(t *testing.T) {
	for _, tc := range []struct{ name, family, upstream, usage string }{
		{"Messages", "anthropic", "anthropic_messages", `{"input_tokens":700,"output_tokens":50,"cache_read_input_tokens":100,"cache_creation_input_tokens":200,"cache_creation":{"ephemeral_5m_input_tokens":100,"ephemeral_1h_input_tokens":100}}`},
		{"Responses", "openai", "openai_responses", `{"input_tokens":1000,"output_tokens":50,"input_tokens_details":{"cached_tokens":100,"cache_write_tokens":200,"cache_write_tokens_details":{"ttl_30m_tokens":100,"ttl_12h_tokens":100}}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, port := newGatewaySupplyCostIntegrationDB(t)
			repo := port.(*supplyRepo)
			ctx := context.Background()
			input, output, cached := ttlPrice(t, "1"), ttlPrice(t, "2"), ttlPrice(t, "0.5")
			model := biz.SupplyModel{Slug: "ttl-model", DisplayName: "TTL model", EmployeeInputPrice: input, EmployeeOutputPrice: output, EmployeeCachedInputPrice: cached, ExposedProtocols: []string{tc.upstream}, ExposedProtocolsSet: true}
			offer := biz.SupplyOffer{UpstreamModel: "ttl-upstream", Protocols: []string{tc.upstream}, InputPrice: *input, OutputPrice: *output, CachedInputPrice: *cached, CacheWritePricingContract: "ttl_split_v1", CacheWritePricingContractSet: true, Weight: 1, MaxInputTokens: 1000, MaxOutputTokens: 100, Enabled: true}
			if tc.family == "anthropic" {
				model.EmployeeCacheWrite5mPrice, model.EmployeeCacheWrite1hPrice = ttlPrice(t, "5"), ttlPrice(t, "6")
				offer.CacheWrite5mPrice, offer.CacheWrite1hPrice = ttlPrice(t, "3"), ttlPrice(t, "4")
			} else {
				model.EmployeeCacheWrite30mPrice, model.EmployeeCacheWrite12hPrice = ttlPrice(t, "5"), ttlPrice(t, "6")
				offer.CacheWrite30mPrice, offer.CacheWrite12hPrice = ttlPrice(t, "3"), ttlPrice(t, "4")
			}
			storedModel, err := repo.UpsertModel(ctx, model)
			if err != nil {
				t.Fatal(err)
			}
			provider, err := repo.UpsertProvider(ctx, biz.SupplyProvider{Name: "TTL supplier", Slug: "ttl-supplier", BaseURLs: map[string]string{tc.family: "https://example.com"}, APIKey: "fixture-only", Enabled: true})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := repo.CreditProvider(ctx, provider.ID, *ttlPrice(t, "1"), "ttl-credit"); err != nil {
				t.Fatal(err)
			}
			offer.ModelID, offer.ProviderID = storedModel.ID, provider.ID
			storedOffer, err := repo.UpsertOffer(ctx, offer)
			if err != nil {
				t.Fatal(err)
			}
			requestID := uuid.NewString()
			bound := int64(1000)
			reservation, err := repo.Reserve(ctx, biz.SupplyReserveInput{ContractVersion: 2, APIKeyID: 12, RequestID: requestID, Model: storedModel.Slug, Protocol: tc.upstream, CandidateProtocols: []string{tc.upstream}, InputBound: &bound})
			if err != nil {
				t.Fatal(err)
			}
			if reservation.UpstreamProtocol != tc.upstream {
				t.Fatalf("route=%s", reservation.UpstreamProtocol)
			}
			var frozen SupplyReservation
			if err := db.Where("id=?", reservation.ReservationID).Take(&frozen).Error; err != nil {
				t.Fatal(err)
			}
			if frozen.CacheWritePricingContract != "ttl_split_v1" || frozen.ReservedAmount.String() != "0.0042" || frozen.EmployeeReservedAmount.String() != "0.0062" {
				t.Fatalf("frozen contract/holds=%+v", frozen)
			}
			if err := repo.Claim(ctx, biz.SupplyClaimInput{APIKeyID: 12, RequestID: requestID, ReservationID: reservation.ReservationID, AffinityVersion: reservation.AffinityVersion}); err != nil {
				t.Fatal(err)
			}
			if err := db.Model(&SupplyModelOffer{}).Where("id=?", storedOffer.ID).Update("input_price", ttlPrice(t, "99")).Error; err != nil {
				t.Fatal(err)
			}
			in := biz.SupplySettleInput{ReservationID: reservation.ReservationID, RequestID: requestID, InputTokens: 700, CachedInputTokens: 100, OutputTokens: 50, ProviderUsage: json.RawMessage(tc.usage), Outcome: biz.SupplyOutcomeSucceeded}
			if tc.family == "anthropic" {
				in.CacheWrite5mTokens, in.CacheWrite1hTokens = 100, 100
			} else {
				in.CacheWriteTokens, in.CacheWrite30mTokens, in.CacheWrite12hTokens = 200, 100, 100
			}
			if err := repo.Settle(ctx, in); err != nil {
				t.Fatal(err)
			}
			if err := repo.Settle(ctx, in); err != nil {
				t.Fatalf("idempotent settlement: %v", err)
			}
			if err := db.Where("id=?", reservation.ReservationID).Take(&frozen).Error; err != nil {
				t.Fatal(err)
			}
			if frozen.SettledAmount == nil || frozen.SettledAmount.String() != "0.00155" || frozen.EmployeeSettledAmount == nil || frozen.EmployeeSettledAmount.String() != "0.00195" {
				t.Fatalf("settled snapshot=%+v", frozen)
			}
			var ledgers int64
			if err := db.Model(&SupplyLedger{}).Where("reservation_id=? AND kind='settle'", reservation.ReservationID).Count(&ledgers).Error; err != nil || ledgers != 1 {
				t.Fatalf("settlement ledgers=%d %v", ledgers, err)
			}
		})
	}
}
