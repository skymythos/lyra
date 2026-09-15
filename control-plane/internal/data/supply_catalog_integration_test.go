//go:build integration

package data

import (
	"context"
	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
	"github.com/google/uuid"
	"testing"
)

func TestSupplyImportNamespaceProtocolsAndDualSettlement(t *testing.T) {
	db, port := newGatewaySupplyCostIntegrationDB(t)
	repo := port.(*supplyRepo)
	ctx := context.Background()
	price := func(s string) money.Decimal {
		v, e := money.ParseDecimal(s)
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	employeeInput, employeeOutput, employeeCache := price("3"), price("5"), price("1")
	logical, e := repo.UpsertModel(ctx, biz.SupplyModel{Slug: "same-model", DisplayName: "Same model", EmployeeInputPrice: &employeeInput, EmployeeOutputPrice: &employeeOutput, EmployeeCachedInputPrice: &employeeCache})
	if e != nil {
		t.Fatal(e)
	}
	offer := biz.SupplyOffer{ModelID: logical.ID, UpstreamModel: "same-model", Protocols: []string{"openai_chat_completions"}, InputPrice: price("1"), OutputPrice: price("2"), CachedInputPrice: price("0.5"), Weight: 100, MaxInputTokens: 1000, MaxOutputTokens: 1000, Enabled: true}
	var primary biz.SupplyProvider
	for _, slug := range []string{"supplier-a", "supplier-b"} {
		p, e := repo.UpsertProvider(ctx, biz.SupplyProvider{Name: slug, Slug: slug, Protocol: "openai", Protocols: []string{"openai_chat_completions", "anthropic_messages"}, BaseURL: "https://example.com", APIKey: "test-only", Enabled: true})
		if e != nil {
			t.Fatal(e)
		}
		if _, e = repo.CreditProvider(ctx, p.ID, price("1"), "initial"); e != nil {
			t.Fatal(e)
		}
		if _, e = repo.ImportModels(ctx, p.ID, []biz.SupplyImportEntry{{SupplyOffer: offer}}); e != nil {
			t.Fatal(e)
		}
		if slug == "supplier-a" {
			primary = *p
		}
	}
	models, e := repo.ListModels(ctx)
	if e != nil || len(models) != 1 || models[0].Slug != "same-model" || len(models[0].Offers) != 2 {
		t.Fatalf("namespaces: %+v %v", models, e)
	}
	if _, e = repo.ImportModels(ctx, primary.ID, []biz.SupplyImportEntry{{SupplyOffer: offer}}); e != nil {
		t.Fatal(e)
	}
	var count int64
	db.Model(&SupplyModelOffer{}).Count(&count)
	if count != 2 {
		t.Fatalf("re-import duplicated %d", count)
	}
	enabled, slugs, protocols, e := repo.SupplyProjection(ctx)
	if e != nil || !enabled || len(slugs) != 1 || len(protocols[slugs[0]]) != 1 {
		t.Fatalf("projection: %v %v %v", slugs, protocols, e)
	}
	if _, e = repo.Reserve(ctx, biz.SupplyReserveInput{APIKeyID: 12, RequestID: uuid.NewString(), Model: models[0].Slug, Protocol: "openai_responses"}); e == nil {
		t.Fatal("unbound protocol was admitted")
	}
	for _, scope := range []struct {
		key, user int64
		allUsers  bool
		allowed   bool
	}{{12, 1, false, true}, {12, 2, false, false}, {12, 2, true, true}} {
		items, err := repo.KeyModels(ctx, scope.key, scope.user, scope.allUsers)
		if scope.allowed {
			if err != nil || len(items) != 1 || items[0].ID != "same-model" || len(items[0].Protocols) != 1 {
				t.Fatalf("key catalog scope %+v: %+v %v", scope, items, err)
			}
		} else if err == nil {
			t.Fatalf("foreign key catalog disclosed for %+v", scope)
		}
	}

	requestID := uuid.NewString()
	reservation, e := repo.Reserve(ctx, biz.SupplyReserveInput{APIKeyID: 12, RequestID: requestID, Model: models[0].Slug, Protocol: "openai_chat_completions"})
	if e != nil {
		t.Fatal(e)
	}
	if e = repo.Claim(ctx, biz.SupplyClaimInput{APIKeyID: 12, RequestID: requestID, ReservationID: reservation.ReservationID, AffinityVersion: reservation.AffinityVersion}); e != nil {
		t.Fatal(e)
	}
	// Prices are frozen at admission even if the administrator edits the offer.
	if e = db.Model(&SupplyModel{}).Where("id=?", logical.ID).Update("employee_input_price", "99").Error; e != nil {
		t.Fatal(e)
	}
	report := gatewaySupplyReport(reservation.ReservationID, requestID, 12)
	report.Model = models[0].Slug
	settleGatewaySupplyUsage(t, db, report)
	if report.CostUSD != "0.000656" || report.OriginalCostUSD != "0.000242" {
		t.Fatalf("employee/procurement: %s / %s", report.CostUSD, report.OriginalCostUSD)
	}
	var p SupplyProvider
	db.Where("id=?", reservation.ProviderID).Take(&p)
	if p.AvailableBalance.String() != "0.999758" {
		t.Fatalf("balance %s", p.AvailableBalance.String())
	}
	var stored SupplyReservation
	db.Where("id=?", reservation.ReservationID).Take(&stored)
	if stored.EmployeeReservedAmount.String() != "0.008" || stored.EmployeeSettledAmount == nil || stored.EmployeeSettledAmount.String() != "0.000656" {
		t.Fatalf("employee freeze/settle: %+v", stored)
	}
	settleGatewaySupplyUsage(t, db, report)
	db.Where("id=?", reservation.ProviderID).Take(&p)
	if p.AvailableBalance.String() != "0.999758" {
		t.Fatal("duplicate settlement changed balance")
	}
}

func TestSupplyProviderBaseURLsSelectByRequestProtocol(t *testing.T) {
	db, port := newGatewaySupplyCostIntegrationDB(t)
	repo := port.(*supplyRepo)
	ctx := context.Background()
	price, _ := money.ParseDecimal("1")
	employee := price
	provider, err := repo.UpsertProvider(ctx, biz.SupplyProvider{
		Slug: "multi-protocol",
		Name: "Multi protocol",
		BaseURLs: map[string]string{
			"openai":    "https://openai.example.com",
			"anthropic": "https://anthropic.example.com",
		},
		APIKey:  "original-secret",
		Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	credit, _ := money.ParseDecimal("10")
	if _, err = repo.CreditProvider(ctx, provider.ID, credit, "multi-credit"); err != nil {
		t.Fatal(err)
	}
	model, err := repo.UpsertModel(ctx, biz.SupplyModel{Slug: "multi-protocol-model", DisplayName: "Model", EmployeeInputPrice: &employee, EmployeeOutputPrice: &employee, EmployeeCachedInputPrice: &employee})
	if err != nil {
		t.Fatal(err)
	}
	_, err = repo.UpsertOffer(ctx, biz.SupplyOffer{ModelID: model.ID, ProviderID: provider.ID, UpstreamModel: "model", Protocols: []string{"openai_responses", "anthropic_messages"}, InputPrice: price, OutputPrice: price, CachedInputPrice: price, Weight: 1, MaxInputTokens: 100, MaxOutputTokens: 100, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	for protocol, wantURL := range map[string]string{"openai_responses": "https://openai.example.com", "anthropic_messages": "https://anthropic.example.com"} {
		requestID := uuid.NewString()
		reservation, reserveErr := repo.Reserve(ctx, biz.SupplyReserveInput{APIKeyID: 12, RequestID: requestID, Model: model.Slug, Protocol: protocol})
		if reserveErr != nil {
			t.Fatal(reserveErr)
		}
		if reservation.BaseURL != wantURL {
			t.Fatalf("%s selected %q, want %q", protocol, reservation.BaseURL, wantURL)
		}
		replayed, replayErr := repo.Reserve(ctx, biz.SupplyReserveInput{APIKeyID: 12, RequestID: requestID, Model: model.Slug, Protocol: protocol})
		if replayErr != nil || !replayed.Replayed || replayed.BaseURL != wantURL {
			t.Fatalf("%s replay = %+v, %v", protocol, replayed, replayErr)
		}
	}

	var before SupplyProvider
	if err = db.Where("id=?", provider.ID).Take(&before).Error; err != nil {
		t.Fatal(err)
	}
	beforeBalance := before.AvailableBalance.String()
	updated, err := repo.UpsertProvider(ctx, biz.SupplyProvider{ID: provider.ID, Slug: provider.Slug, Name: "Renamed", BaseURLs: provider.BaseURLs, APIKey: "", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	credentials, err := repo.ProviderCredentials(ctx, provider.ID)
	if err != nil || credentials.APIKey != "original-secret" {
		t.Fatalf("blank key did not preserve secret: %+v %v", credentials, err)
	}
	if updated.AvailableBalance != beforeBalance {
		t.Fatalf("provider edit changed balance: before=%s after=%s", beforeBalance, updated.AvailableBalance)
	}

	if _, err = repo.UpsertProvider(ctx, biz.SupplyProvider{ID: provider.ID, Slug: provider.Slug, Name: updated.Name, BaseURLs: map[string]string{"openai": provider.BaseURLs["openai"]}, Enabled: true}); err == nil {
		t.Fatal("removed a protocol family still used by a model offer")
	}
	if _, err = repo.UpsertProvider(ctx, biz.SupplyProvider{ID: provider.ID, Slug: provider.Slug, Name: updated.Name, BaseURLs: map[string]string{"openai": provider.BaseURLs["openai"], "anthropic": provider.BaseURLs["anthropic"], "gemini": "https://gemini.example.com"}, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if _, err = repo.UpsertProvider(ctx, biz.SupplyProvider{ID: provider.ID, Slug: provider.Slug, Name: updated.Name, BaseURLs: map[string]string{"openai": provider.BaseURLs["openai"], "anthropic": provider.BaseURLs["anthropic"]}, Enabled: true}); err != nil {
		t.Fatal("removing an unused protocol family failed:", err)
	}

	var stored SupplyProvider
	if err = db.Where("id=?", provider.ID).Take(&stored).Error; err != nil {
		t.Fatal(err)
	}
	if got := decodeSupplyBaseURLs(stored.BaseURLs); len(got) != 2 || got["openai"] == got["anthropic"] {
		t.Fatalf("stored base URLs = %#v", got)
	}
}
