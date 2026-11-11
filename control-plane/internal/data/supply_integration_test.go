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
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/configcrypt"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

func TestSupplyPostgresTransactions(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("PLATFORM_TEST_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("PLATFORM_TEST_POSTGRES_DSN is required")
	}
	admin, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: gormlogger.Default.LogMode(gormlogger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	schema := fmt.Sprintf("supply_%d", time.Now().UnixNano())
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
		`INSERT INTO users(id,email,email_normalized,password_hash,name,status,role,day_limit_usd_cents,d7_limit_usd_cents,d30_limit_usd_cents) VALUES (1,'a@example.com','a@example.com','x','A','active','member',NULL,NULL,NULL)`,
		`INSERT INTO api_keys(id,scope_type,scope_id,name,secret_hash,secret_prefix,status,day_limit_usd_cents,d7_limit_usd_cents,d30_limit_usd_cents,limits_anchor) VALUES (12,'user',1,'k','h','sk','active',NULL,NULL,NULL,now())`,
	}
	for _, q := range seed {
		if err := db.Exec(q).Error; err != nil {
			t.Fatal(err)
		}
	}
	repo := NewSupplyRepo(&Data{primary: db, analytics: db}, configcrypt.New(strings.Repeat("11", 32)))
	ctx := context.Background()
	provider, err := repo.UpsertProvider(ctx, biz.SupplyProvider{Name: "P", Protocol: "openai", BaseURL: "https://example.com", APIKey: "secret", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	amount, _ := money.ParseDecimal("0.002")
	credit, err := repo.CreditProvider(ctx, provider.ID, amount, "credit-1")
	if err != nil {
		t.Fatal(err)
	}
	again, err := repo.CreditProvider(ctx, provider.ID, amount, "credit-1")
	if err != nil || again.ID != credit.ID {
		t.Fatalf("credit replay: %+v %v", again, err)
	}
	model, err := repo.UpsertModel(ctx, biz.SupplyModel{Slug: "local-model", DisplayName: "Local"})
	if err != nil {
		t.Fatal(err)
	}
	one, _ := money.ParseDecimal("1")
	offer, err := repo.UpsertOffer(ctx, biz.SupplyOffer{ModelID: model.ID, ProviderID: provider.ID, UpstreamModel: "upstream-v1", InputPrice: one, OutputPrice: one, CachedInputPrice: one, Weight: 1, MaxInputTokens: 1000, MaxOutputTokens: 1000, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	requests := []string{uuid.NewString(), uuid.NewString()}
	results := make(chan *biz.SupplyReservation, 2)
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	for _, requestID := range requests {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			v, e := repo.Reserve(ctx, biz.SupplyReserveInput{APIKeyID: 12, RequestID: id, Model: "local-model", Protocol: "openai_responses"})
			results <- v
			errs <- e
		}(requestID)
	}
	wg.Wait()
	close(results)
	close(errs)
	var reservation *biz.SupplyReservation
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
	if err := repo.(*supplyRepo).Claim(ctx, biz.SupplyClaimInput{APIKeyID: 12, RequestID: reservationRequestID(t, db, reservation.ReservationID), ReservationID: reservation.ReservationID, AffinityVersion: reservation.AffinityVersion}); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Reserve(ctx, biz.SupplyReserveInput{APIKeyID: 12, RequestID: uuid.NewString(), Model: "local-model", Protocol: "openai_responses"}); err == nil {
		t.Fatal("reserve succeeded after the provider balance was exhausted")
	}
	ten, _ := money.ParseDecimal("10")
	offer.InputPrice = ten
	if _, err := repo.UpsertOffer(ctx, *offer); err != nil {
		t.Fatal(err)
	}
	if err := repo.Settle(ctx, biz.SupplySettleInput{ReservationID: reservation.ReservationID, RequestID: requests[0], InputTokens: 100, OutputTokens: 50, Outcome: biz.SupplyOutcomeSucceeded}); err != nil {
		// The successful goroutine may own the other request id.
		if err := repo.Settle(ctx, biz.SupplySettleInput{ReservationID: reservation.ReservationID, RequestID: requests[1], InputTokens: 100, OutputTokens: 50, Outcome: biz.SupplyOutcomeSucceeded}); err != nil {
			t.Fatal(err)
		}
	}
	var stored SupplyReservation
	if err := db.Where("id=?", reservation.ReservationID).Take(&stored).Error; err != nil {
		t.Fatal(err)
	}
	if stored.SettledAmount == nil || stored.SettledAmount.String() != "0.00015" {
		t.Fatalf("price snapshot settlement=%v", stored.SettledAmount)
	}
	if err := repo.Settle(ctx, biz.SupplySettleInput{ReservationID: reservation.ReservationID, RequestID: stored.RequestID, InputTokens: 100, OutputTokens: 50, Outcome: biz.SupplyOutcomeSucceeded}); err != nil {
		t.Fatal(err)
	}
	var settleCount int64
	db.Model(&SupplyLedger{}).Where("reservation_id=? AND kind='settle'", reservation.ReservationID).Count(&settleCount)
	if settleCount != 1 {
		t.Fatalf("settle ledger count=%d", settleCount)
	}
	creditMore, _ := money.ParseDecimal("1")
	if _, err := repo.CreditProvider(ctx, provider.ID, creditMore, "credit-unknown"); err != nil {
		t.Fatal(err)
	}
	unknownRequest := uuid.NewString()
	unknown, err := repo.Reserve(ctx, biz.SupplyReserveInput{APIKeyID: 12, RequestID: unknownRequest, Model: "local-model", Protocol: "openai_responses"})
	if err != nil {
		t.Fatal(err)
	}
	var beforeUnknown SupplyProvider
	if err := db.Where("id=?", provider.ID).Take(&beforeUnknown).Error; err != nil {
		t.Fatal(err)
	}
	if err := repo.Settle(ctx, biz.SupplySettleInput{ReservationID: unknown.ReservationID, RequestID: unknownRequest, Outcome: biz.SupplyOutcomeUnknown}); err != nil {
		t.Fatal(err)
	}
	var afterUnknown SupplyProvider
	if err := db.Where("id=?", provider.ID).Take(&afterUnknown).Error; err != nil {
		t.Fatal(err)
	}
	if beforeUnknown.AvailableBalance.String() != afterUnknown.AvailableBalance.String() {
		t.Fatalf("unknown released reserved balance: before=%s after=%s", beforeUnknown.AvailableBalance.String(), afterUnknown.AvailableBalance.String())
	}
	var unknownCount int64
	db.Model(&SupplyLedger{}).Where("reservation_id=? AND kind='unknown'", unknown.ReservationID).Count(&unknownCount)
	if unknownCount != 1 {
		t.Fatalf("unknown ledger count=%d", unknownCount)
	}
}

func TestSupplyAffinityFailoverAndLostReply(t *testing.T) {
	db, port := newGatewaySupplyCostIntegrationDB(t)
	repo := port.(*supplyRepo)
	ctx := context.Background()
	price := func(raw string) money.Decimal {
		value, err := money.ParseDecimal(raw)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	providers := make([]*biz.SupplyProvider, 0, 3)
	for i, name := range []string{"Affinity A", "Affinity B", "Affinity C"} {
		provider, err := repo.UpsertProvider(ctx, biz.SupplyProvider{Slug: fmt.Sprintf("affinity-%d", i), Name: name, BaseURLs: map[string]string{"openai": "https://example.com"}, APIKey: "secret", Enabled: true})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = repo.CreditProvider(ctx, provider.ID, price("100"), fmt.Sprintf("credit-%d", i)); err != nil {
			t.Fatal(err)
		}
		providers = append(providers, provider)
	}
	retail := price("3")
	model, err := repo.UpsertModel(ctx, biz.SupplyModel{Slug: "logical-affinity", DisplayName: "Logical affinity", EmployeeInputPrice: &retail, EmployeeOutputPrice: &retail, EmployeeCachedInputPrice: &retail})
	if err != nil {
		t.Fatal(err)
	}
	for i, provider := range providers {
		weight := 0
		if i == 0 {
			weight = 100
		}
		if _, err = repo.UpsertOffer(ctx, biz.SupplyOffer{ModelID: model.ID, ProviderID: provider.ID, UpstreamModel: fmt.Sprintf("upstream-%d", i), Protocols: []string{"openai_responses"}, InputPrice: price("1"), OutputPrice: price("1"), CachedInputPrice: price("1"), Weight: weight, MaxInputTokens: 1000, MaxOutputTokens: 1000, Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}

	// Stateful requests require an existing affinity and none exists yet.
	if _, err = repo.Reserve(ctx, biz.SupplyReserveInput{APIKeyID: 12, RequestID: uuid.NewString(), Model: model.Slug, Protocol: "openai_responses", RequireAffinity: true}); apierr.From(err).Code != apierr.ModelNotAvailable {
		t.Fatalf("stateful reserve without affinity = %v, want ModelNotAvailable", err)
	}

	const count = 12
	results := make(chan *biz.SupplyReservation, count)
	failures := make(chan error, count)
	var wg sync.WaitGroup
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			value, e := repo.Reserve(ctx, biz.SupplyReserveInput{APIKeyID: 12, RequestID: uuid.NewString(), Model: model.Slug, Protocol: "openai_responses"})
			results <- value
			failures <- e
		}()
	}
	wg.Wait()
	close(results)
	close(failures)
	for e := range failures {
		if e != nil {
			t.Fatal(e)
		}
	}
	var first *biz.SupplyReservation
	selected := map[int64]bool{}
	for value := range results {
		selected[value.ProviderID] = true
		if first == nil {
			first = value
		}
	}
	if len(selected) != 1 {
		t.Fatalf("concurrent first affinity selected providers=%v", selected)
	}
	if !selected[providers[0].ID] {
		t.Fatalf("weight zero provider participated: %v", selected)
	}

	if err = db.Model(&SupplyModelOffer{}).Where("id > ?", 0).Updates(map[string]any{"weight": gorm.Expr("CASE WHEN id=? THEN 1 ELSE 1000 END", first.OfferID)}).Error; err != nil {
		t.Fatal(err)
	}
	// Default routing follows offer weight, not the key's previous selection:
	// the reserve must move to the highest-weight offer, whose tie breaks on
	// the lowest offer ID (providers[1]).
	moved, err := repo.Reserve(ctx, biz.SupplyReserveInput{APIKeyID: 12, RequestID: uuid.NewString(), Model: model.Slug, Protocol: "openai_responses"})
	if err != nil || moved.ProviderID != providers[1].ID {
		t.Fatalf("weight edit did not move selection to the highest-weight offer: %+v %v", moved, err)
	}
	reapRequest := uuid.NewString()
	prepared, err := repo.Reserve(ctx, biz.SupplyReserveInput{APIKeyID: 12, RequestID: reapRequest, Model: model.Slug, Protocol: "openai_responses"})
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Model(&SupplyReservation{}).Where("id=?", prepared.ReservationID).Update("prepared_expires_at", time.Now().Add(-time.Second)).Error; err != nil {
		t.Fatal(err)
	}
	if _, err = repo.Reserve(ctx, biz.SupplyReserveInput{APIKeyID: 12, RequestID: uuid.NewString(), Model: model.Slug, Protocol: "openai_responses"}); err != nil {
		t.Fatalf("reserve after expired prepared lease: %v", err)
	}
	var reapedRow SupplyReservation
	if err = db.Where("id=?", prepared.ReservationID).Take(&reapedRow).Error; err != nil {
		t.Fatal(err)
	}
	if reapedRow.Status != "released" {
		t.Fatalf("prepared lease status=%s", reapedRow.Status)
	}

	requestID := uuid.NewString()
	previous, err := repo.Reserve(ctx, biz.SupplyReserveInput{APIKeyID: 13, RequestID: requestID, Model: model.Slug, Protocol: "openai_responses"})
	if err != nil {
		t.Fatal(err)
	}
	if err = repo.Claim(ctx, biz.SupplyClaimInput{APIKeyID: 13, RequestID: requestID, ReservationID: previous.ReservationID, AffinityVersion: previous.AffinityVersion}); err != nil {
		t.Fatal(err)
	}
	if err = repo.Claim(ctx, biz.SupplyClaimInput{APIKeyID: 13, RequestID: requestID, ReservationID: previous.ReservationID, AffinityVersion: previous.AffinityVersion}); err == nil {
		t.Fatal("duplicate dispatch claim succeeded")
	}
	newRetail := price("99")
	if err = db.Model(&SupplyModel{}).Where("id=?", model.ID).Updates(map[string]any{"employee_input_price": newRetail, "employee_output_price": newRetail, "employee_cached_input_price": newRetail}).Error; err != nil {
		t.Fatal(err)
	}
	next, err := repo.Reserve(ctx, biz.SupplyReserveInput{APIKeyID: 13, RequestID: requestID, Model: model.Slug, Protocol: "openai_responses", PreviousReservationID: previous.ReservationID, PreviousStatus: 503})
	if err != nil {
		t.Fatal(err)
	}
	if next.ProviderID == previous.ProviderID || next.Attempt != 2 || next.AffinityVersion <= previous.AffinityVersion {
		t.Fatalf("failover=%+v previous=%+v", next, previous)
	}
	var child SupplyReservation
	if err = db.Where("id=?", next.ReservationID).Take(&child).Error; err != nil {
		t.Fatal(err)
	}
	if child.EmployeeInputPrice.String() != "3" {
		t.Fatalf("retry repriced logical request: %s", child.EmployeeInputPrice.String())
	}
	if err = repo.Settle(ctx, biz.SupplySettleInput{ReservationID: previous.ReservationID, RequestID: requestID, Outcome: biz.SupplyOutcomeFailed}); err != nil {
		t.Fatal(err)
	}
	if err = db.Where("offer_id > ?", 0).Delete(&SupplyOfferCooldown{}).Error; err != nil {
		t.Fatal(err)
	}
	staleRequest := uuid.NewString()
	stalePrevious, err := repo.Reserve(ctx, biz.SupplyReserveInput{APIKeyID: 12, RequestID: staleRequest, Model: model.Slug, Protocol: "openai_responses"})
	if err != nil {
		t.Fatal(err)
	}
	if err = repo.Claim(ctx, biz.SupplyClaimInput{APIKeyID: 12, RequestID: staleRequest, ReservationID: stalePrevious.ReservationID, AffinityVersion: stalePrevious.AffinityVersion}); err != nil {
		t.Fatal(err)
	}
	var alternatives []SupplyModelOffer
	if err = db.Where("model_id=? AND provider_id<>?", model.ID, stalePrevious.ProviderID).Order("id").Find(&alternatives).Error; err != nil || len(alternatives) < 2 {
		t.Fatalf("alternatives=%d %v", len(alternatives), err)
	}
	current, competitor := alternatives[0], alternatives[1]
	if err = db.Model(&SupplyModelOffer{}).Where("id=?", current.ID).Update("weight", 1).Error; err != nil {
		t.Fatal(err)
	}
	if err = db.Model(&SupplyModelOffer{}).Where("id=?", competitor.ID).Update("weight", 1000).Error; err != nil {
		t.Fatal(err)
	}
	if err = db.Model(&SupplyAffinity{}).Where("api_key_id=? AND model_id=?", 12, model.ID).Updates(map[string]any{"offer_id": current.ID, "version": stalePrevious.AffinityVersion + 1}).Error; err != nil {
		t.Fatal(err)
	}
	// The selection moved after the stale chain reserved, so its retry must
	// conflict instead of riding the higher-weight competitor or clobbering
	// the current selection.
	if _, err = repo.Reserve(ctx, biz.SupplyReserveInput{APIKeyID: 12, RequestID: staleRequest, Model: model.Slug, Protocol: "openai_responses", PreviousReservationID: stalePrevious.ReservationID, PreviousStatus: 429}); apierr.From(err).Code != apierr.Conflict {
		t.Fatalf("stale retry = %v, want conflict against the changed selection", err)
	}
	var pinned SupplyAffinity
	if err = db.Where("api_key_id=? AND model_id=?", 12, model.ID).Take(&pinned).Error; err != nil {
		t.Fatal(err)
	}
	if pinned.OfferID == nil || *pinned.OfferID != current.ID {
		t.Fatalf("stale retry overrode the current selection: offer=%v current=%d higher_weight=%d", pinned.OfferID, current.ID, competitor.ID)
	}
	if err = db.Where("id=?", next.ReservationID).Take(&child).Error; err != nil {
		t.Fatal(err)
	}
	if child.Status != "released" {
		t.Fatalf("lost retry reply left child status=%s", child.Status)
	}
	var budgets int64
	if err = db.Table("spend_budget_reservations").Where("request_id=?", requestID).Count(&budgets).Error; err != nil {
		t.Fatal(err)
	}
	if budgets != 1 {
		t.Fatalf("logical request budget reservations=%d", budgets)
	}
	if err = repo.Settle(ctx, biz.SupplySettleInput{ReservationID: previous.ReservationID, RequestID: requestID, Outcome: biz.SupplyOutcomeFailed}); err != nil {
		t.Fatal(err)
	}
}

func TestSupplyCrossProviderFailoverLockOrder(t *testing.T) {
	db, port := newGatewaySupplyCostIntegrationDB(t)
	repo := port.(*supplyRepo)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	one, _ := money.ParseDecimal("1")
	providers := make([]*biz.SupplyProvider, 0, 2)
	for i := 0; i < 2; i++ {
		provider, err := repo.UpsertProvider(ctx, biz.SupplyProvider{Slug: fmt.Sprintf("cross-%d", i), Name: fmt.Sprintf("Cross %d", i), BaseURLs: map[string]string{"openai": "https://example.com"}, APIKey: "secret", Enabled: true})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = repo.CreditProvider(ctx, provider.ID, one, fmt.Sprintf("cross-credit-%d", i)); err != nil {
			t.Fatal(err)
		}
		providers = append(providers, provider)
	}
	model, err := repo.UpsertModel(ctx, biz.SupplyModel{Slug: "cross-model", DisplayName: "Cross model", EmployeeInputPrice: &one, EmployeeOutputPrice: &one, EmployeeCachedInputPrice: &one})
	if err != nil {
		t.Fatal(err)
	}
	offers := make([]*biz.SupplyOffer, 0, 2)
	for i, provider := range providers {
		weight := 0
		if i == 0 {
			weight = 100
		}
		offer, offerErr := repo.UpsertOffer(ctx, biz.SupplyOffer{ModelID: model.ID, ProviderID: provider.ID, UpstreamModel: fmt.Sprintf("cross-upstream-%d", i), Protocols: []string{"openai_responses"}, InputPrice: one, OutputPrice: one, CachedInputPrice: one, Weight: weight, MaxInputTokens: 100, MaxOutputTokens: 100, Enabled: true})
		if offerErr != nil {
			t.Fatal(offerErr)
		}
		offers = append(offers, offer)
	}
	reserveAndClaim := func(keyID int64) (*biz.SupplyReservation, string) {
		requestID := uuid.NewString()
		reservation, reserveErr := repo.Reserve(ctx, biz.SupplyReserveInput{APIKeyID: keyID, RequestID: requestID, Model: model.Slug, Protocol: "openai_responses"})
		if reserveErr != nil {
			t.Fatal(reserveErr)
		}
		if claimErr := repo.Claim(ctx, biz.SupplyClaimInput{APIKeyID: keyID, RequestID: requestID, ReservationID: reservation.ReservationID, AffinityVersion: reservation.AffinityVersion}); claimErr != nil {
			t.Fatal(claimErr)
		}
		return reservation, requestID
	}
	fromA, requestA := reserveAndClaim(12)
	if err = db.Model(&SupplyModelOffer{}).Where("id=?", offers[0].ID).Update("weight", 0).Error; err != nil {
		t.Fatal(err)
	}
	if err = db.Model(&SupplyModelOffer{}).Where("id=?", offers[1].ID).Update("weight", 100).Error; err != nil {
		t.Fatal(err)
	}
	fromB, requestB := reserveAndClaim(13)
	if fromA.ProviderID == fromB.ProviderID {
		t.Fatalf("setup did not create opposite affinities: %d", fromA.ProviderID)
	}
	if err = db.Model(&SupplyModelOffer{}).Where("model_id=?", model.ID).Update("weight", 100).Error; err != nil {
		t.Fatal(err)
	}
	type retryInput struct {
		keyID     int64
		requestID string
		previous  *biz.SupplyReservation
	}
	inputs := []retryInput{{12, requestA, fromA}, {13, requestB, fromB}}
	errs := make(chan error, len(inputs))
	var wg sync.WaitGroup
	for _, input := range inputs {
		input := input
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, retryErr := repo.Reserve(ctx, biz.SupplyReserveInput{APIKeyID: input.keyID, RequestID: input.requestID, Model: model.Slug, Protocol: "openai_responses", PreviousReservationID: input.previous.ReservationID, PreviousStatus: 503})
			errs <- retryErr
		}()
	}
	wg.Wait()
	close(errs)
	for retryErr := range errs {
		if retryErr != nil && apierr.From(retryErr).Code != apierr.ModelNotAvailable {
			t.Fatalf("cross-provider failover returned unexpected error: %v", retryErr)
		}
	}
	if ctx.Err() != nil {
		t.Fatalf("cross-provider failover timed out: %v", ctx.Err())
	}
}

func TestSupplyInitialInsufficientBalanceLockOrder(t *testing.T) {
	_, port := newGatewaySupplyCostIntegrationDB(t)
	repo := port.(*supplyRepo)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	one, _ := money.ParseDecimal("1")
	model, err := repo.UpsertModel(ctx, biz.SupplyModel{Slug: "initial-lock-model", DisplayName: "Initial lock model", EmployeeInputPrice: &one, EmployeeOutputPrice: &one, EmployeeCachedInputPrice: &one})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		provider, providerErr := repo.UpsertProvider(ctx, biz.SupplyProvider{Slug: fmt.Sprintf("initial-lock-%d", i), Name: fmt.Sprintf("Initial lock %d", i), BaseURLs: map[string]string{"openai": "https://example.com"}, APIKey: "secret", Enabled: true})
		if providerErr != nil {
			t.Fatal(providerErr)
		}
		if _, offerErr := repo.UpsertOffer(ctx, biz.SupplyOffer{ModelID: model.ID, ProviderID: provider.ID, UpstreamModel: fmt.Sprintf("initial-upstream-%d", i), Protocols: []string{"openai_responses"}, InputPrice: one, OutputPrice: one, CachedInputPrice: one, Weight: 100, MaxInputTokens: 1000, MaxOutputTokens: 1000, Enabled: true}); offerErr != nil {
			t.Fatal(offerErr)
		}
	}
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	for _, keyID := range []int64{12, 13} {
		keyID := keyID
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, reserveErr := repo.Reserve(ctx, biz.SupplyReserveInput{APIKeyID: keyID, RequestID: uuid.NewString(), Model: model.Slug, Protocol: "openai_responses"})
			errs <- reserveErr
		}()
	}
	wg.Wait()
	close(errs)
	for reserveErr := range errs {
		if reserveErr == nil {
			t.Fatal("zero-balance reserve succeeded")
		}
		if apierr.From(reserveErr).Code != apierr.InsufficientBalance {
			t.Fatalf("initial reserve returned unexpected error: %v", reserveErr)
		}
	}
	if ctx.Err() != nil {
		t.Fatalf("initial reserves timed out: %v", ctx.Err())
	}
}

func reservationRequestID(t *testing.T, db *gorm.DB, reservationID string) string {
	t.Helper()
	var row SupplyReservation
	if err := db.Where("id=?", reservationID).Take(&row).Error; err != nil {
		t.Fatal(err)
	}
	return row.RequestID
}
