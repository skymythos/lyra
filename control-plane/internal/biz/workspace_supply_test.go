package biz

import (
	"context"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
)

type supplyRepoProbe struct{ reserveCalls int }

func (*supplyRepoProbe) ListProviders(context.Context, int64) ([]WorkspaceSupplyProvider, error) {
	return nil, nil
}
func (*supplyRepoProbe) UpsertProvider(context.Context, WorkspaceSupplyProvider) (*WorkspaceSupplyProvider, error) {
	return nil, nil
}
func (*supplyRepoProbe) CreditProvider(context.Context, int64, int64, money.Decimal, string) (*WorkspaceSupplyLedgerEntry, error) {
	return nil, nil
}
func (*supplyRepoProbe) ListLedger(context.Context, int64, int64) ([]WorkspaceSupplyLedgerEntry, error) {
	return nil, nil
}
func (*supplyRepoProbe) ListModels(context.Context, int64) ([]WorkspaceSupplyModel, error) {
	return nil, nil
}
func (*supplyRepoProbe) UpsertModel(context.Context, WorkspaceSupplyModel) (*WorkspaceSupplyModel, error) {
	return nil, nil
}
func (*supplyRepoProbe) UpsertOffer(context.Context, WorkspaceSupplyOffer) (*WorkspaceSupplyOffer, error) {
	return nil, nil
}
func (r *supplyRepoProbe) Reserve(context.Context, WorkspaceSupplyReserveInput) (*WorkspaceSupplyReservation, error) {
	r.reserveCalls++
	return nil, nil
}
func (*supplyRepoProbe) Settle(context.Context, WorkspaceSupplySettleInput) error { return nil }

func TestWorkspaceSupplyReserveRejectsNonUUIDBeforeRepository(t *testing.T) {
	repo := &supplyRepoProbe{}
	uc := &WorkspaceSupplyUsecase{repo: repo}
	if _, err := uc.Reserve(context.Background(), WorkspaceSupplyReserveInput{WorkspaceID: 1, APIKeyID: 2, RequestID: "not-a-uuid", Model: "m", Protocol: "openai_responses"}); err == nil {
		t.Fatal("expected validation error")
	}
	if repo.reserveCalls != 0 {
		t.Fatalf("reserve calls=%d", repo.reserveCalls)
	}
}
