package biz

import (
	"context"
	"testing"
)

type guardsRepoFake struct {
	value *UsageGuards
	spend int64
}

func (r *guardsRepoFake) Get(context.Context) (*UsageGuards, error) { return r.value, nil }
func (r *guardsRepoFake) Upsert(_ context.Context, value *UsageGuards) (*UsageGuards, error) {
	r.value = value
	return value, nil
}
func (r *guardsRepoFake) CurrentMonthSpendUsdCents(context.Context) (int64, error) {
	return r.spend, nil
}

func TestGuardsReturnsCurrentMonthSpendWithoutWalletProjection(t *testing.T) {
	repo := &guardsRepoFake{value: &UsageGuards{BillingWindow: PlatformCalendarMonth}, spend: 400}
	identity := NewIdentityUsecase(routingIdentityRepo{RoleAdmin})
	got, err := NewGuardsUsecase(repo, identity, nil).Get(context.Background(), 1)
	if err != nil || got.MonthSpendUsdCents != 400 {
		t.Fatalf("got=%+v err=%v", got, err)
	}
}

func TestGuardsUpdateRejectsMember(t *testing.T) {
	identity := NewIdentityUsecase(routingIdentityRepo{RoleMember})
	_, err := NewGuardsUsecase(&guardsRepoFake{}, identity, nil).Update(context.Background(), 1, UpdateGuardsInput{})
	if err == nil {
		t.Fatal("expected permission error")
	}
}
