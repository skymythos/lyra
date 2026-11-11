//go:build integration

package data

import (
	"context"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
)

func TestDecisionInputTypeSafeEmptyFailedUsageUsesFrozenFamily(t *testing.T) {
	db, port := newGatewaySupplyCostIntegrationDB(t)
	applyDecisionMigration(t, db)
	repo := port.(*supplyRepo)
	model, _ := decisionSupplyFixture(t, repo, "typesafe", "typesafe_systemone", "decision-empty", 500)
	in := decisionReserveInput(model.Slug, "typesafe_systemone")
	reservation, err := repo.Reserve(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Claim(context.Background(), biz.SupplyClaimInput{APIKeyID: 12, RequestID: in.RequestID, ReservationID: reservation.ReservationID, AffinityVersion: reservation.AffinityVersion}); err != nil {
		t.Fatal(err)
	}
	before := reviewFinancialState(t, db, reservation.ReservationID)
	raw := biz.GatewayRawReport{SchemaVersion: 3, APIKeyID: 12, RequestID: in.RequestID, SupplyReservationID: reservation.ReservationID,
		Model: model.Slug, Family: "openai", Status: "upstream_error", DeliveryStatus: "completed", Ts: time.Now().UTC()}
	result, err := reviewUsecase(db).ProcessUsage(context.Background(), raw)
	if err != nil || result.Settled {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	after := reviewFinancialState(t, db, reservation.ReservationID)
	if after.status != "unknown" || after.budgetStatus != "unknown" || after.providerBalance != before.providerBalance || after.settleLedgers != 0 || after.unresolvedFacts != 1 {
		t.Fatalf("empty failed usage released holds: before=%+v after=%+v", before, after)
	}
}
