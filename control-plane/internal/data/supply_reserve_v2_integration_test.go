//go:build integration

package data

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
	"github.com/google/uuid"
)

func TestSupplyReserveV2OmittedOutputLimitFreezesAcrossFailover(t *testing.T) {
	db, port := newGatewaySupplyCostIntegrationDB(t)
	repo := port.(*supplyRepo)
	ctx := context.Background()
	price, _ := money.ParseDecimal("1")
	model, err := repo.UpsertModel(ctx, biz.SupplyModel{Slug: "v2-omitted", DisplayName: "v2 omitted", EmployeeInputPrice: &price, EmployeeOutputPrice: &price, EmployeeCachedInputPrice: &price})
	if err != nil {
		t.Fatal(err)
	}
	providers := make([]int64, 0, 3)
	for i, limit := range []int64{1000, 500, 2000} {
		name := "v2-omitted-" + string(rune('a'+i))
		provider, err := repo.UpsertProvider(ctx, biz.SupplyProvider{Name: name, Slug: name, Protocol: "openai", BaseURL: "https://example.com", APIKey: "secret", Enabled: true})
		if err != nil {
			t.Fatal(err)
		}
		providers = append(providers, provider.ID)
		if _, err := repo.CreditProvider(ctx, provider.ID, price, "credit-"+provider.Slug); err != nil {
			t.Fatal(err)
		}
		if _, err := repo.UpsertOffer(ctx, biz.SupplyOffer{ModelID: model.ID, ProviderID: provider.ID, UpstreamModel: "up", Protocols: []string{"openai_chat_completions"}, InputPrice: price, OutputPrice: price, CachedInputPrice: price, Weight: 3 - i, MaxInputTokens: 100, MaxOutputTokens: limit, Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	inputBound := int64(50)
	input := biz.SupplyReserveInput{ContractVersion: 2, APIKeyID: 12, RequestID: uuid.NewString(), Model: model.Slug, Protocol: "openai_chat_completions", CandidateProtocols: []string{"openai_chat_completions"}, InputBound: &inputBound}
	first, err := repo.Reserve(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	if first.ProviderID != providers[0] || first.MaxOutputTokens != 1000 {
		t.Fatalf("first offer default was not preserved: %+v", first)
	}
	replayed, err := repo.Reserve(ctx, input)
	if err != nil || !replayed.Replayed || replayed.ReservationID != first.ReservationID {
		t.Fatalf("omitted limit replay: %+v %v", replayed, err)
	}
	if err := repo.Claim(ctx, biz.SupplyClaimInput{APIKeyID: 12, RequestID: input.RequestID, ReservationID: first.ReservationID, AffinityVersion: first.AffinityVersion}); err != nil {
		t.Fatal(err)
	}
	input.PreviousReservationID, input.PreviousStatus = first.ReservationID, 503
	// Subsequent catalog edits cannot enlarge the employee price or output hold.
	if err := db.Exec("UPDATE supply_models SET employee_output_price=10 WHERE id=?", model.ID).Error; err != nil {
		t.Fatal(err)
	}
	child, err := repo.Reserve(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	if child.ProviderID != providers[2] || child.MaxOutputTokens != 1000 || child.Attempt != 2 {
		t.Fatalf("retry must skip the smaller offer and freeze the first ceiling: %+v", child)
	}
	duplicate, err := repo.Reserve(ctx, input)
	if err != nil || !duplicate.Replayed || duplicate.ReservationID != child.ReservationID {
		t.Fatalf("omitted limit retry replay: %+v %v", duplicate, err)
	}
	var rootRow, childRow SupplyReservation
	if err := db.Where("id=?", first.ReservationID).Take(&rootRow).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Where("id=?", child.ReservationID).Take(&childRow).Error; err != nil {
		t.Fatal(err)
	}
	if rootRow.EmployeeReservedAmount.Cmp(childRow.EmployeeReservedAmount) != 0 || rootRow.EmployeeOutputPrice.Cmp(childRow.EmployeeOutputPrice) != 0 {
		t.Fatal("retry enlarged the employee hold or adopted a changed catalog price")
	}
	for _, row := range []SupplyReservation{rootRow, childRow} {
		var contract supplyV2Contract
		if err := json.Unmarshal(row.RequestContract, &contract); err != nil {
			t.Fatal(err)
		}
		if contract.MaxOutputTokens != nil || contract.InputBound == nil || *contract.InputBound != inputBound {
			t.Fatal("resolved offer limits replaced the original request contract")
		}
	}
	var budgets int64
	if err := db.Table("spend_budget_reservations").Where("request_id=?", input.RequestID).Count(&budgets).Error; err != nil || budgets != 1 {
		t.Fatalf("budget count=%d err=%v", budgets, err)
	}
	changed := input
	explicit := int64(1000)
	changed.MaxOutputTokens = &explicit
	if _, err := repo.Reserve(ctx, changed); err == nil || apierr.From(err).Code != apierr.Conflict {
		t.Fatalf("an omitted limit cannot become an explicit retry contract: %v", err)
	}
	if err := repo.Claim(ctx, biz.SupplyClaimInput{APIKeyID: 12, RequestID: input.RequestID, ReservationID: child.ReservationID, AffinityVersion: child.AffinityVersion}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := repo.Settle(ctx, biz.SupplySettleInput{ReservationID: child.ReservationID, RequestID: input.RequestID, InputTokens: 50, OutputTokens: 1000, Outcome: biz.SupplyOutcomeSucceeded}); err != nil {
			t.Fatal(err)
		}
	}
	for i, id := range providers {
		var provider SupplyProvider
		if err := db.Where("id=?", id).Take(&provider).Error; err != nil {
			t.Fatal(err)
		}
		want := "1"
		if i == 2 {
			want = "0.99895"
		}
		if provider.AvailableBalance.String() != want {
			t.Fatalf("provider %d balance=%s want=%s", i, provider.AvailableBalance.String(), want)
		}
	}
	if err := db.Where("id=?", child.ReservationID).Take(&childRow).Error; err != nil {
		t.Fatal(err)
	}
	if childRow.Status != "settled" || childRow.EmployeeSettledAmount.String() != "0.00105" {
		t.Fatalf("frozen employee settlement: status=%s amount=%s", childRow.Status, childRow.EmployeeSettledAmount.String())
	}
}

func TestSupplyReserveV2Contract(t *testing.T) {
	db, port := newGatewaySupplyCostIntegrationDB(t)
	for _, path := range []string{"../../migrations/005_supply_reservation_entry_protocol.sql", "../../migrations/006_supply_reservation_v2.sql"} {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Exec(string(raw)).Error; err != nil {
			t.Fatal(err)
		}
	}
	repo := port.(*supplyRepo)
	ctx := context.Background()
	amount, _ := money.ParseDecimal("1")
	provider, err := repo.UpsertProvider(ctx, biz.SupplyProvider{Name: "v2", Protocol: "openai", BaseURL: "https://example.com", APIKey: "secret", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = repo.CreditProvider(ctx, provider.ID, amount, "credit-v2"); err != nil {
		t.Fatal(err)
	}
	model, err := repo.UpsertModel(ctx, biz.SupplyModel{Slug: "v2-model", DisplayName: "v2", EmployeeInputPrice: &amount, EmployeeOutputPrice: &amount, EmployeeCachedInputPrice: &amount})
	if err != nil {
		t.Fatal(err)
	}
	offer, err := repo.UpsertOffer(ctx, biz.SupplyOffer{ModelID: model.ID, ProviderID: provider.ID, UpstreamModel: "up", Protocols: []string{"openai_chat_completions", "openai_responses"}, InputPrice: amount, OutputPrice: amount, CachedInputPrice: amount, Weight: 1, MaxInputTokens: 100, MaxOutputTokens: 100, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	bound, output := int64(10), int64(20)
	input := biz.SupplyReserveInput{ContractVersion: 2, APIKeyID: 12, RequestID: uuid.NewString(), Model: model.Slug, Protocol: "openai_responses", CandidateProtocols: []string{"anthropic_messages", "openai_responses"}, InputBound: &bound, MaxOutputTokens: &output}
	first, err := repo.Reserve(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	if first.ContractVersion != 2 || first.UpstreamProtocol != input.Protocol || first.EntryProtocol != input.Protocol || first.OfferID != offer.ID {
		t.Fatalf("bad reservation: %+v", first)
	}
	replay, err := repo.Reserve(ctx, input)
	if err != nil || !replay.Replayed || replay.ReservationID != first.ReservationID {
		t.Fatalf("replay: %+v %v", replay, err)
	}
	changed := input
	changed.CandidateProtocols = []string{"openai_responses", "anthropic_messages"}
	if _, err := repo.Reserve(ctx, changed); err == nil || apierr.From(err).Code != apierr.Conflict {
		t.Fatalf("candidate drift: %v", err)
	}
	changed = input
	changed.Protocol = "anthropic_messages"
	changed.CandidateProtocols = []string{"anthropic_messages"}
	if _, err := repo.Reserve(ctx, changed); err == nil || apierr.From(err).Code != apierr.Conflict {
		t.Fatalf("entry drift: %v", err)
	}
	changed = input
	changedBound := int64(11)
	changed.InputBound = &changedBound
	if _, err := repo.Reserve(ctx, changed); err == nil || apierr.From(err).Code != apierr.Conflict {
		t.Fatalf("bound drift: %v", err)
	}
	changed = input
	changed.ContractVersion = 0
	if _, err := repo.Reserve(ctx, changed); err == nil || apierr.From(err).Code != apierr.Conflict {
		t.Fatalf("v1 cross-version: %v", err)
	}
	var budgets int64
	if err := db.Table("spend_budget_reservations").Where("request_id=?", input.RequestID).Count(&budgets).Error; err != nil || budgets != 1 {
		t.Fatalf("budget count=%d err=%v", budgets, err)
	}
	if err := db.Exec(`UPDATE supply_providers SET base_url='https://changed.example.com', base_urls='{"openai":"https://changed.example.com"}' WHERE id=?`, provider.ID).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Reserve(ctx, input); err == nil || apierr.From(err).Code != apierr.Conflict {
		t.Fatalf("target drift replay: %v", err)
	}
	if err := repo.Claim(ctx, biz.SupplyClaimInput{APIKeyID: 12, RequestID: input.RequestID, ReservationID: first.ReservationID, AffinityVersion: first.AffinityVersion}); err == nil || apierr.From(err).Code != apierr.Conflict {
		t.Fatalf("target drift claim: %v", err)
	}
	second, err := repo.UpsertProvider(ctx, biz.SupplyProvider{Name: "v2-second", Protocol: "openai", BaseURL: "https://second.example.com", APIKey: "secret2", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.CreditProvider(ctx, second.ID, amount, "credit-v2-second"); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.UpsertOffer(ctx, biz.SupplyOffer{ModelID: model.ID, ProviderID: second.ID, UpstreamModel: "up2", Protocols: []string{"openai_responses"}, InputPrice: amount, OutputPrice: amount, CachedInputPrice: amount, Weight: 2, MaxInputTokens: 100, MaxOutputTokens: 100, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`UPDATE supply_providers SET base_url='https://example.com', base_urls='{"openai":"https://example.com"}' WHERE id=?`, provider.ID).Error; err != nil {
		t.Fatal(err)
	}
	retryInput := input
	retryInput.RequestID = uuid.NewString()
	root, err := repo.Reserve(ctx, retryInput)
	if err != nil {
		t.Fatal(err)
	}
	if root.ProviderID != second.ID {
		t.Fatal("highest offer weight was not selected")
	}
	if err := repo.Claim(ctx, biz.SupplyClaimInput{APIKeyID: 12, RequestID: retryInput.RequestID, ReservationID: root.ReservationID, AffinityVersion: root.AffinityVersion}); err != nil {
		t.Fatal(err)
	}
	retryInput.PreviousReservationID = root.ReservationID
	retryInput.PreviousStatus = 429
	child, err := repo.Reserve(ctx, retryInput)
	if err != nil {
		t.Fatal(err)
	}
	if child.ProviderID != provider.ID || child.Attempt != 2 || child.UpstreamProtocol != input.Protocol {
		t.Fatalf("retry: %+v", child)
	}
	duplicate, err := repo.Reserve(ctx, retryInput)
	if err != nil || !duplicate.Replayed || duplicate.ReservationID != child.ReservationID {
		t.Fatalf("retry replay: %+v %v", duplicate, err)
	}
	retryInput.PreviousStatus = 503
	if _, err := repo.Reserve(ctx, retryInput); err == nil || apierr.From(err).Code != apierr.Conflict {
		t.Fatalf("retry status drift: %v", err)
	}

	if err := db.Exec(`UPDATE supply_models SET exposed_protocols='[]' WHERE id=?`, model.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := repo.Claim(ctx, biz.SupplyClaimInput{APIKeyID: 12, RequestID: retryInput.RequestID, ReservationID: child.ReservationID, AffinityVersion: child.AffinityVersion}); err == nil || apierr.From(err).Code != apierr.ModelProtocolUnsupported {
		t.Fatalf("disabled v2 claim: %v", err)
	}

}
