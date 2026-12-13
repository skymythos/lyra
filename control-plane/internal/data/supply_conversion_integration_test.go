//go:build integration

package data

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type conversionOfferSpec struct {
	protocols   []string
	weight      int
	maxOutput   int64
	inputPrice  string
	outputPrice string
}

func conversionFixture(t *testing.T, entry string, specs ...conversionOfferSpec) (*gorm.DB, *supplyRepo, biz.SupplyReserveInput, []biz.SupplyProvider, []biz.SupplyOffer) {
	t.Helper()
	db, port := newGatewaySupplyCostIntegrationDB(t)
	repo := port.(*supplyRepo)
	ctx := context.Background()
	retailInput, _ := money.ParseDecimal("5")
	retailOutput, _ := money.ParseDecimal("6")
	retailCached, _ := money.ParseDecimal("1")
	model, err := repo.UpsertModel(ctx, biz.SupplyModel{Slug: "conversion-model", DisplayName: "Conversion model",
		EmployeeInputPrice: &retailInput, EmployeeOutputPrice: &retailOutput, EmployeeCachedInputPrice: &retailCached,
		ExposedProtocols: []string{entry}, ExposedProtocolsSet: true})
	if err != nil {
		t.Fatal(err)
	}
	var providers []biz.SupplyProvider
	var offers []biz.SupplyOffer
	credit, _ := money.ParseDecimal("1")
	cached, _ := money.ParseDecimal("0.5")
	for index, spec := range specs {
		name := fmt.Sprintf("conversion-%d", index)
		provider, err := repo.UpsertProvider(ctx, biz.SupplyProvider{Name: name, Slug: name,
			BaseURLs: map[string]string{"openai": "https://openai.example.com", "anthropic": "https://anthropic.example.com"},
			APIKey:   "fixture-secret", Enabled: true})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := repo.CreditProvider(ctx, provider.ID, credit, "credit-"+name); err != nil {
			t.Fatal(err)
		}
		if spec.inputPrice == "" {
			spec.inputPrice = "1"
		}
		if spec.outputPrice == "" {
			spec.outputPrice = "2"
		}
		if spec.maxOutput == 0 {
			spec.maxOutput = 1000
		}
		inputPrice, _ := money.ParseDecimal(spec.inputPrice)
		outputPrice, _ := money.ParseDecimal(spec.outputPrice)
		offer, err := repo.UpsertOffer(ctx, biz.SupplyOffer{ModelID: model.ID, ProviderID: provider.ID,
			UpstreamModel: name, Protocols: spec.protocols, InputPrice: inputPrice, OutputPrice: outputPrice,
			CachedInputPrice: cached, Weight: spec.weight, MaxInputTokens: 1000, MaxOutputTokens: spec.maxOutput, Enabled: true})
		if err != nil {
			t.Fatal(err)
		}
		providers, offers = append(providers, *provider), append(offers, *offer)
	}
	bound := int64(80)
	in := biz.SupplyReserveInput{ContractVersion: 2, APIKeyID: 12, RequestID: uuid.NewString(), Model: model.Slug,
		Protocol: entry, CandidateProtocols: []string{entry}, ConversionContract: biz.SupplyConversionTextV1, InputBound: &bound}
	return db, repo, in, providers, offers
}

func TestSupplyReserveV2ConversionFollowsOfferWeightAndCandidateOrder(t *testing.T) {
	for _, tc := range []struct {
		name       string
		entry      string
		protocols  [][]string
		candidates []string
		contract   string
		stream     bool
		wantIndex  int
		wantProto  string
	}{
		{"higher weight conversion beats native", "openai_responses", [][]string{{"anthropic_messages"}, {"openai_responses"}},
			[]string{"openai_responses", "anthropic_messages"}, biz.SupplyConversionTextV1, false, 0, "anthropic_messages"},
		{"one offer prefers native", "openai_responses", [][]string{{"openai_responses", "anthropic_messages"}},
			[]string{"anthropic_messages", "openai_responses"}, biz.SupplyConversionTextV1, false, 0, "openai_responses"},
		{"ordered conversions messages first", "openai_responses", [][]string{{"openai_chat_completions", "anthropic_messages"}},
			[]string{"openai_responses", "anthropic_messages", "openai_chat_completions"}, biz.SupplyConversionTextV1, true, 0, "anthropic_messages"},
		{"ordered conversions chat first", "openai_responses", [][]string{{"openai_chat_completions", "anthropic_messages"}},
			[]string{"openai_responses", "openai_chat_completions", "anthropic_messages"}, biz.SupplyConversionTextV1, true, 0, "openai_chat_completions"},
		{"legacy v2 stays native", "openai_responses", [][]string{{"anthropic_messages"}, {"openai_responses"}},
			[]string{"openai_responses", "anthropic_messages"}, "", false, 1, "openai_responses"},
		{"prechecked messages prefer responses within an offer", "anthropic_messages", [][]string{{"openai_chat_completions", "openai_responses"}},
			[]string{"anthropic_messages", "openai_responses", "openai_chat_completions"}, biz.SupplyConversionTextV1, false, 0, "openai_responses"},
		{"prechecked messages keep native within an offer", "anthropic_messages", [][]string{{"openai_chat_completions", "openai_responses", "anthropic_messages"}},
			[]string{"anthropic_messages", "openai_responses", "openai_chat_completions"}, biz.SupplyConversionTextV1, true, 0, "anthropic_messages"},
		{"ordinary messages use chat without a responses candidate", "anthropic_messages", [][]string{{"openai_responses"}, {"openai_chat_completions"}},
			[]string{"anthropic_messages", "openai_chat_completions"}, biz.SupplyConversionTextV1, false, 1, "openai_chat_completions"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var specs []conversionOfferSpec
			for index, protocols := range tc.protocols {
				specs = append(specs, conversionOfferSpec{protocols: protocols, weight: 10 - index})
			}
			db, repo, in, providers, offers := conversionFixture(t, tc.entry, specs...)
			in.CandidateProtocols, in.ConversionContract, in.Stream = tc.candidates, tc.contract, tc.stream
			reservation, err := repo.Reserve(context.Background(), in)
			if err != nil {
				t.Fatal(err)
			}
			if reservation.OfferID != offers[tc.wantIndex].ID || reservation.EntryProtocol != in.Protocol ||
				reservation.UpstreamProtocol != tc.wantProto || reservation.Protocol != supplyProtocolFamily(tc.wantProto) ||
				reservation.BaseURL != providers[tc.wantIndex].BaseURLs[supplyProtocolFamily(tc.wantProto)] ||
				reservation.Stream != tc.stream || reservation.ConversionContract != tc.contract {
				t.Fatalf("unexpected frozen route: %+v", reservation)
			}
			replayed, err := repo.Reserve(context.Background(), in)
			if err != nil || !replayed.Replayed || replayed.ReservationID != reservation.ReservationID ||
				replayed.UpstreamProtocol != tc.wantProto || replayed.Stream != tc.stream || replayed.ConversionContract != tc.contract {
				t.Fatalf("converted replay: %+v, %v", replayed, err)
			}
			if err := repo.Claim(context.Background(), biz.SupplyClaimInput{APIKeyID: in.APIKeyID, RequestID: in.RequestID,
				ReservationID: reservation.ReservationID, AffinityVersion: reservation.AffinityVersion}); err != nil {
				t.Fatal(err)
			}
			var row SupplyReservation
			if err := db.Where("id=?", reservation.ReservationID).Take(&row).Error; err != nil {
				t.Fatal(err)
			}
			if row.DispatchStatus != "dispatched" || row.Protocol != supplyProtocolFamily(tc.wantProto) || row.TargetCredentialDigest == nil {
				t.Fatal("route contract was not frozen and claimed")
			}
		})
	}
}

func TestSupplyReserveV2ConversionRejectsInvalidOrUnavailableRoutesWithoutHold(t *testing.T) {
	cases := []struct {
		name   string
		modify func(*gorm.DB, *biz.SupplyReserveInput) error
		code   apierr.Code
	}{
		{"fake edge", func(_ *gorm.DB, in *biz.SupplyReserveInput) error {
			in.CandidateProtocols = []string{in.Protocol, "gemini_generate_content"}
			return nil
		}, apierr.ValidationFailed},
		{"unknown contract", func(_ *gorm.DB, in *biz.SupplyReserveInput) error {
			in.ConversionContract = "text-v99"
			return nil
		}, apierr.ValidationFailed},
		{"missing conversion capability", func(_ *gorm.DB, in *biz.SupplyReserveInput) error {
			in.ConversionContract = ""
			return nil
		}, apierr.ModelNotAvailable},
		{"candidate not prechecked", func(_ *gorm.DB, in *biz.SupplyReserveInput) error {
			in.CandidateProtocols = []string{in.Protocol}
			return nil
		}, apierr.ModelNotAvailable},
		{"no implicit conversion", func(db *gorm.DB, _ *biz.SupplyReserveInput) error {
			return db.Exec("UPDATE supply_models SET exposed_protocols=NULL").Error
		}, apierr.ModelNotAvailable},
		{"entry not exposed", func(db *gorm.DB, in *biz.SupplyReserveInput) error {
			return db.Exec("UPDATE supply_models SET exposed_protocols=?::jsonb", string(supplyJSON(in.CandidateProtocols[1:]))).Error
		}, apierr.ModelProtocolUnsupported},
	}
	for _, edge := range []struct{ entry, upstream string }{
		{"openai_responses", "anthropic_messages"},
		{"anthropic_messages", "openai_responses"},
	} {
		for _, tc := range cases {
			t.Run(edge.entry+"/"+tc.name, func(t *testing.T) {
				db, repo, in, providers, _ := conversionFixture(t, edge.entry, conversionOfferSpec{protocols: []string{edge.upstream}, weight: 1})
				in.CandidateProtocols = []string{edge.entry, edge.upstream}
				if err := tc.modify(db, &in); err != nil {
					t.Fatal(err)
				}
				if _, err := repo.Reserve(context.Background(), in); err == nil || apierr.From(err).Code != tc.code {
					t.Fatalf("expected %v, got %v", tc.code, err)
				}
				assertConversionNoHold(t, db, providers[0].ID)
			})
		}
	}
}

func TestInheritedProtocolsOnlySelectNativeOffers(t *testing.T) {
	ctx := context.Background()
	db, repo, in, _, offers := conversionFixture(t, "openai_responses",
		conversionOfferSpec{protocols: []string{"anthropic_messages"}, weight: 10},
		conversionOfferSpec{protocols: []string{"openai_responses"}, weight: 1})
	in.CandidateProtocols = []string{in.Protocol, "anthropic_messages"}
	first, err := repo.Reserve(ctx, in)
	if err != nil || first.OfferID != offers[0].ID {
		t.Fatalf("explicit conversion: %+v %v", first, err)
	}
	if err := db.Exec("UPDATE supply_models SET exposed_protocols=NULL").Error; err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Reserve(ctx, in); err == nil || apierr.From(err).Code != apierr.ModelProtocolUnsupported {
		t.Fatalf("converted replay after revoking exposure: %v", err)
	}
	err = repo.Claim(ctx, biz.SupplyClaimInput{APIKeyID: in.APIKeyID, RequestID: in.RequestID, ReservationID: first.ReservationID, AffinityVersion: first.AffinityVersion})
	if err == nil || apierr.From(err).Code != apierr.ModelProtocolUnsupported {
		t.Fatalf("converted claim after revoking exposure: %v", err)
	}
	in.RequestID = uuid.NewString()
	second, err := repo.Reserve(ctx, in)
	if err != nil || second.OfferID != offers[1].ID || second.UpstreamProtocol != in.Protocol {
		t.Fatalf("inherited native routing: %+v %v", second, err)
	}
}

func assertConversionNoHold(t *testing.T, db *gorm.DB, providerID int64) {
	t.Helper()
	for _, table := range []string{"supply_reservations", "spend_budget_reservations"} {
		var count int64
		if err := db.Table(table).Count(&count).Error; err != nil || count != 0 {
			t.Fatalf("%s count=%d error=%v", table, count, err)
		}
	}
	var provider SupplyProvider
	if err := db.Where("id=?", providerID).Take(&provider).Error; err != nil || provider.AvailableBalance.String() != "1" {
		t.Fatalf("invalid request changed balance: %s, %v", provider.AvailableBalance.String(), err)
	}
}

func TestSupplyReserveV2StreamingTextEdgesFreezeContract(t *testing.T) {
	for _, edge := range []struct{ entry, upstream string }{
		{"openai_responses", "anthropic_messages"},
		{"openai_responses", "openai_chat_completions"},
		{"anthropic_messages", "openai_chat_completions"},
		{"anthropic_messages", "openai_responses"},
	} {
		t.Run(edge.entry+"-"+edge.upstream, func(t *testing.T) {
			db, repo, in, _, offers := conversionFixture(t, edge.entry,
				conversionOfferSpec{protocols: []string{edge.upstream}, weight: 1})
			in.CandidateProtocols = []string{edge.entry, edge.upstream}
			in.Stream = true
			ctx := context.Background()
			reservation, err := repo.Reserve(ctx, in)
			if err != nil || reservation.EntryProtocol != edge.entry || reservation.UpstreamProtocol != edge.upstream ||
				!reservation.Stream || reservation.ConversionContract != biz.SupplyConversionTextV1 || reservation.OfferID != offers[0].ID {
				t.Fatalf("streaming text reservation: %+v %v", reservation, err)
			}
			replayed, err := repo.Reserve(ctx, in)
			if err != nil || !replayed.Replayed || replayed.ReservationID != reservation.ReservationID ||
				!replayed.Stream || replayed.UpstreamProtocol != edge.upstream {
				t.Fatalf("streaming replay changed route: %+v %v", replayed, err)
			}
			changed := in
			changed.Stream = false
			if _, err := repo.Reserve(ctx, changed); err == nil || apierr.From(err).Code != apierr.Conflict {
				t.Fatalf("replay accepted changed stream: %v", err)
			}
			changed = in
			changed.CandidateProtocols = []string{edge.upstream, edge.entry}
			if _, err := repo.Reserve(ctx, changed); err == nil || apierr.From(err).Code != apierr.Conflict {
				t.Fatalf("replay accepted changed candidate order: %v", err)
			}
			if err := repo.Claim(ctx, biz.SupplyClaimInput{APIKeyID: in.APIKeyID, RequestID: in.RequestID,
				ReservationID: reservation.ReservationID, AffinityVersion: reservation.AffinityVersion}); err != nil {
				t.Fatal(err)
			}
			var row SupplyReservation
			if err := db.Where("id=?", reservation.ReservationID).Take(&row).Error; err != nil {
				t.Fatal(err)
			}
			var contract supplyV2Contract
			if err := json.Unmarshal(row.RequestContract, &contract); err != nil || !contract.Stream ||
				contract.Conversion != biz.SupplyConversionTextV1 || row.DispatchStatus != "dispatched" ||
				row.EntryProtocol == nil || *row.EntryProtocol != edge.entry ||
				row.UpstreamProtocol == nil || *row.UpstreamProtocol != edge.upstream ||
				row.InputPrice.String() != "1" || row.EmployeeInputPrice.String() != "5" {
				t.Fatalf("claim changed frozen streaming contract or prices: row=%+v contract=%+v err=%v", row, contract, err)
			}
		})
	}
}

func TestSupplyReserveV2StreamingMessagesRetryFreezesContractAndPrices(t *testing.T) {
	db, repo, in, _, offers := conversionFixture(t, "anthropic_messages",
		conversionOfferSpec{protocols: []string{"openai_chat_completions"}, weight: 10},
		conversionOfferSpec{protocols: []string{"openai_chat_completions"}, weight: 5, inputPrice: "3", outputPrice: "4"})
	in.CandidateProtocols = []string{"anthropic_messages", "openai_chat_completions"}
	in.Stream = true
	ctx := context.Background()
	root, err := repo.Reserve(ctx, in)
	if err != nil || root.OfferID != offers[0].ID {
		t.Fatalf("root streaming conversion: %+v %v", root, err)
	}
	if err := repo.Claim(ctx, biz.SupplyClaimInput{APIKeyID: in.APIKeyID, RequestID: in.RequestID,
		ReservationID: root.ReservationID, AffinityVersion: root.AffinityVersion}); err != nil {
		t.Fatal(err)
	}
	in.PreviousReservationID, in.PreviousStatus = root.ReservationID, 503
	for _, mutation := range []func(*biz.SupplyReserveInput){
		func(v *biz.SupplyReserveInput) { v.Stream = false },
		func(v *biz.SupplyReserveInput) { v.ConversionContract = "" },
		func(v *biz.SupplyReserveInput) { v.CandidateProtocols = []string{"anthropic_messages"} },
		func(v *biz.SupplyReserveInput) { v.Protocol = "openai_responses" },
	} {
		changed := in
		mutation(&changed)
		if _, err := repo.Reserve(ctx, changed); err == nil {
			t.Fatal("retry accepted changed streaming contract")
		}
	}
	if err := db.Exec("UPDATE supply_models SET employee_input_price=99, employee_output_price=99").Error; err != nil {
		t.Fatal(err)
	}
	child, err := repo.Reserve(ctx, in)
	if err != nil || child.OfferID != offers[1].ID || child.UpstreamProtocol != "openai_chat_completions" ||
		!child.Stream || child.ConversionContract != biz.SupplyConversionTextV1 || child.Attempt != 2 {
		t.Fatalf("retry changed streaming route: %+v %v", child, err)
	}
	if err := db.Exec("UPDATE supply_model_offers SET input_price=99, output_price=99, version=version+1 WHERE id=?", offers[1].ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := repo.Claim(ctx, biz.SupplyClaimInput{APIKeyID: in.APIKeyID, RequestID: in.RequestID,
		ReservationID: child.ReservationID, AffinityVersion: child.AffinityVersion}); err != nil {
		t.Fatal(err)
	}
	var rootRow, childRow SupplyReservation
	if err := db.Where("id=?", root.ReservationID).Take(&rootRow).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Where("id=?", child.ReservationID).Take(&childRow).Error; err != nil {
		t.Fatal(err)
	}
	var frozen supplyV2Contract
	if err := json.Unmarshal(childRow.RequestContract, &frozen); err != nil || !frozen.Stream ||
		frozen.Conversion != biz.SupplyConversionTextV1 || rootRow.Status != "released" ||
		childRow.InputPrice.String() != "3" || childRow.OutputPrice.String() != "4" ||
		childRow.EmployeeInputPrice.String() != "5" || childRow.EmployeeOutputPrice.String() != "6" ||
		childRow.EmployeeReservedAmount.Cmp(rootRow.EmployeeReservedAmount) != 0 {
		t.Fatalf("streaming retry lost frozen contract or prices: root=%+v child=%+v contract=%+v err=%v", rootRow, childRow, frozen, err)
	}
}

func TestSupplyReserveV2ConversionFreezesRetryContractAndPrices(t *testing.T) {
	db, repo, in, providers, _ := conversionFixture(t, "openai_responses",
		conversionOfferSpec{protocols: []string{"anthropic_messages"}, weight: 10, maxOutput: 1000},
		conversionOfferSpec{protocols: []string{"openai_chat_completions"}, weight: 5, maxOutput: 2000, inputPrice: "3", outputPrice: "4"})
	in.CandidateProtocols = []string{"openai_responses", "anthropic_messages", "openai_chat_completions"}
	in.Stream = true
	ctx := context.Background()
	root, err := repo.Reserve(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Claim(ctx, biz.SupplyClaimInput{APIKeyID: in.APIKeyID, RequestID: in.RequestID,
		ReservationID: root.ReservationID, AffinityVersion: root.AffinityVersion}); err != nil {
		t.Fatal(err)
	}
	in.PreviousReservationID, in.PreviousStatus = root.ReservationID, 503
	for _, change := range []func(*biz.SupplyReserveInput){
		func(v *biz.SupplyReserveInput) { v.Stream = false },
		func(v *biz.SupplyReserveInput) { v.ConversionContract = "" },
		func(v *biz.SupplyReserveInput) {
			v.CandidateProtocols = []string{"openai_responses", "openai_chat_completions", "anthropic_messages"}
		},
		func(v *biz.SupplyReserveInput) { n := int64(81); v.InputBound = &n },
		func(v *biz.SupplyReserveInput) { n := int64(1000); v.MaxOutputTokens = &n },
	} {
		changed := in
		change(&changed)
		if _, err := repo.Reserve(ctx, changed); err == nil || apierr.From(err).Code != apierr.Conflict {
			t.Fatalf("retry accepted contract drift: %v", err)
		}
	}
	if err := db.Exec("UPDATE supply_models SET employee_input_price=99, employee_output_price=99").Error; err != nil {
		t.Fatal(err)
	}
	child, err := repo.Reserve(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if root.UpstreamProtocol != "anthropic_messages" || child.UpstreamProtocol != "openai_chat_completions" ||
		root.Protocol != "anthropic" || child.Protocol != "openai" || child.MaxInputTokens != root.MaxInputTokens ||
		child.MaxOutputTokens != 1000 || child.Attempt != 2 || child.ProviderID != providers[1].ID {
		t.Fatalf("retry changed native routing/bounds: root=%+v child=%+v", root, child)
	}
	var rootRow, childRow SupplyReservation
	if err := db.Where("id=?", root.ReservationID).Take(&rootRow).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Where("id=?", child.ReservationID).Take(&childRow).Error; err != nil {
		t.Fatal(err)
	}
	if rootRow.Status != "released" || childRow.EmployeeReservedAmount.Cmp(rootRow.EmployeeReservedAmount) != 0 ||
		childRow.EmployeeInputPrice.String() != "5" || childRow.EmployeeOutputPrice.String() != "6" {
		t.Fatal("retry changed the accepted employee quote or leaked the first procurement hold")
	}
	var frozen supplyV2Contract
	if err := json.Unmarshal(childRow.RequestContract, &frozen); err != nil || !frozen.Stream || frozen.Conversion != biz.SupplyConversionTextV1 || frozen.MaxOutputTokens != nil {
		t.Fatalf("original conversion contract changed: %+v, %v", frozen, err)
	}
	if err := db.Exec("UPDATE supply_model_offers SET input_price=99, output_price=99, version=version+1").Error; err != nil {
		t.Fatal(err)
	}
	if err := repo.Claim(ctx, biz.SupplyClaimInput{APIKeyID: in.APIKeyID, RequestID: in.RequestID,
		ReservationID: child.ReservationID, AffinityVersion: child.AffinityVersion}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := repo.Settle(ctx, biz.SupplySettleInput{ReservationID: child.ReservationID, RequestID: in.RequestID,
			InputTokens: 50, OutputTokens: 10, Outcome: biz.SupplyOutcomeSucceeded}); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Where("id=?", child.ReservationID).Take(&childRow).Error; err != nil ||
		childRow.SettledAmount.String() != "0.00019" || childRow.EmployeeSettledAmount.String() != "0.00031" {
		t.Fatalf("native supplier / frozen retail settlement: purchase=%s retail=%s error=%v", childRow.SettledAmount.String(), childRow.EmployeeSettledAmount.String(), err)
	}
	for index, provider := range providers {
		var row SupplyProvider
		if err := db.Where("id=?", provider.ID).Take(&row).Error; err != nil {
			t.Fatal(err)
		}
		want := "1"
		if index == 1 {
			want = "0.99981"
		}
		if row.AvailableBalance.String() != want {
			t.Fatalf("provider %d balance=%s want=%s", index, row.AvailableBalance.String(), want)
		}
	}
	var budgets int64
	if err := db.Table("spend_budget_reservations").Where("request_id=? AND status='settled'", in.RequestID).Count(&budgets).Error; err != nil || budgets != 1 {
		t.Fatalf("settled employee reservations=%d err=%v", budgets, err)
	}
}

func TestSupplyReserveV2ConversionClaimRechecksTargetAndLocks(t *testing.T) {
	for _, tc := range []struct {
		name      string
		statement string
	}{
		{"provider disabled", "UPDATE supply_providers SET enabled=false"},
		{"credential changed", "UPDATE supply_providers SET api_key_encrypted='changed'"},
		{"URL changed", `UPDATE supply_providers SET base_urls='{"anthropic":"https://changed.example.com"}'`},
		{"offer disabled", "UPDATE supply_model_offers SET enabled=false"},
		{"upstream model changed", "UPDATE supply_model_offers SET upstream_model='changed'"},
		{"protocol removed", `UPDATE supply_model_offers SET protocols='["openai_responses"]'`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, repo, in, _, _ := conversionFixture(t, "openai_responses", conversionOfferSpec{protocols: []string{"anthropic_messages"}, weight: 1})
			in.CandidateProtocols = []string{"openai_responses", "anthropic_messages"}
			reservation, err := repo.Reserve(context.Background(), in)
			if err != nil {
				t.Fatal(err)
			}
			claim := biz.SupplyClaimInput{APIKeyID: in.APIKeyID, RequestID: in.RequestID, ReservationID: reservation.ReservationID, AffinityVersion: reservation.AffinityVersion}
			tx := db.Begin()
			defer tx.Rollback()
			if err := tx.Exec(tc.statement).Error; err != nil {
				t.Fatal(err)
			}
			deadline, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
			defer cancel()
			if err := repo.Claim(deadline, claim); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("claim bypassed concurrent target change: %v", err)
			}
			if err := tx.Commit().Error; err != nil {
				t.Fatal(err)
			}
			if err := repo.Claim(context.Background(), claim); err == nil || apierr.From(err).Code != apierr.Conflict {
				t.Fatalf("claim ignored committed target change: %v", err)
			}
			var row SupplyReservation
			if err := db.Where("id=?", reservation.ReservationID).Take(&row).Error; err != nil || row.DispatchStatus != "prepared" {
				t.Fatalf("rejected claim dispatched: %s, %v", row.DispatchStatus, err)
			}
		})
	}
}

func TestSupplyReserveV2ConversionConcurrentReplayHoldsOnce(t *testing.T) {
	db, repo, in, _, _ := conversionFixture(t, "openai_responses", conversionOfferSpec{protocols: []string{"anthropic_messages"}, weight: 1})
	in.CandidateProtocols = []string{"openai_responses", "anthropic_messages"}
	var group sync.WaitGroup
	results := make(chan *biz.SupplyReservation, 8)
	errors := make(chan error, 8)
	for range 8 {
		group.Go(func() {
			res, err := repo.Reserve(context.Background(), in)
			if err != nil {
				errors <- err
			} else {
				results <- res
			}
		})
	}
	group.Wait()
	close(results)
	close(errors)
	for err := range errors {
		t.Error(err)
	}
	id, count, fresh := "", 0, 0
	for result := range results {
		count++
		if !result.Replayed {
			fresh++
		}
		if id == "" {
			id = result.ReservationID
		}
		if result.ReservationID != id || result.UpstreamProtocol != "anthropic_messages" {
			t.Fatal("concurrent replay changed the frozen reservation")
		}
	}
	if count != 8 || fresh != 1 {
		t.Fatalf("results=%d original=%d", count, fresh)
	}
	for _, table := range []string{"supply_reservations", "spend_budget_reservations"} {
		var count int64
		if err := db.Table(table).Count(&count).Error; err != nil || count != 1 {
			t.Fatalf("%s count=%d error=%v", table, count, err)
		}
	}
}
