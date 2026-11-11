//go:build integration

package data

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
	"github.com/google/uuid"
)

func TestSupplyClaimRechecksExposedProtocol(t *testing.T) {
	db, port := newGatewaySupplyCostIntegrationDB(t)
	migration, err := os.ReadFile("../../migrations/005_supply_reservation_entry_protocol.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(string(migration)).Error; err != nil {
		t.Fatal(err)
	}
	repo := port.(*supplyRepo)
	ctx := context.Background()
	provider, err := repo.UpsertProvider(ctx, biz.SupplyProvider{Name: "claim-test", Protocol: "openai", BaseURL: "https://example.com", APIKey: "secret", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	amount, _ := money.ParseDecimal("1")
	if _, err := repo.CreditProvider(ctx, provider.ID, amount, "credit-claim-test"); err != nil {
		t.Fatal(err)
	}
	model, err := repo.UpsertModel(ctx, biz.SupplyModel{Slug: "claim-test", DisplayName: "claim-test", EmployeeInputPrice: &amount, EmployeeOutputPrice: &amount, EmployeeCachedInputPrice: &amount})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.UpsertOffer(ctx, biz.SupplyOffer{ModelID: model.ID, ProviderID: provider.ID, UpstreamModel: "upstream", Protocols: []string{"openai_chat_completions", "openai_responses"}, InputPrice: amount, OutputPrice: amount, CachedInputPrice: amount, Weight: 1, MaxInputTokens: 100, MaxOutputTokens: 100, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	reserve := func() (*biz.SupplyReservation, string) {
		t.Helper()
		id := uuid.NewString()
		res, err := repo.Reserve(ctx, biz.SupplyReserveInput{APIKeyID: 12, RequestID: id, Model: model.Slug, Protocol: "openai_responses"})
		if err != nil {
			t.Fatal(err)
		}
		return res, id
	}
	claim := func(ctx context.Context, res *biz.SupplyReservation, id string) error {
		return repo.Claim(ctx, biz.SupplyClaimInput{APIKeyID: 12, RequestID: id, ReservationID: res.ReservationID, AffinityVersion: res.AffinityVersion})
	}
	setExposed := func(raw string) {
		t.Helper()
		if err := db.Exec("UPDATE supply_models SET exposed_protocols="+raw+" WHERE id=?", model.ID).Error; err != nil {
			t.Fatal(err)
		}
	}
	res, id := reserve()
	setExposed(`'["openai_chat_completions"]'`)
	if err := claim(ctx, res, id); err == nil || apierr.From(err).Code != apierr.ModelProtocolUnsupported {
		t.Fatalf("disabled claim: %v", err)
	}
	setExposed(`'["openai_responses"]'`)
	if err := claim(ctx, res, id); err != nil {
		t.Fatalf("allowed claim: %v", err)
	}
	setExposed(`NULL`)
	legacy, legacyID := reserve()
	if err := db.Model(&SupplyReservation{}).Where("id=?", legacy.ReservationID).Update("entry_protocol", nil).Error; err != nil {
		t.Fatal(err)
	}
	setExposed(`'[]'`)
	if err := claim(ctx, legacy, legacyID); err == nil || apierr.From(err).Code != apierr.ModelProtocolUnsupported {
		t.Fatalf("legacy claim with configured policy: %v", err)
	}
	setExposed(`NULL`)
	if err := claim(ctx, legacy, legacyID); err != nil {
		t.Fatalf("legacy inherited claim: %v", err)
	}

	racing, racingID := reserve()
	tx := db.Begin()
	if err := tx.Exec(`UPDATE supply_models SET exposed_protocols='[]' WHERE id=?`, model.ID).Error; err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	deadline, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
	defer cancel()
	err = claim(deadline, racing, racingID)
	if !errors.Is(err, context.DeadlineExceeded) {
		tx.Rollback()
		t.Fatalf("claim should wait for model update: %v", err)
	}
	if err := tx.Commit().Error; err != nil {
		t.Fatal(err)
	}
	if err := claim(ctx, racing, racingID); err == nil || apierr.From(err).Code != apierr.ModelProtocolUnsupported {
		t.Fatalf("committed disable: %v", err)
	}
}
