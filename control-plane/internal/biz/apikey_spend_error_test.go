package biz

import (
	"context"
	"errors"
	"testing"
)

type failingAPIKeySpendReader struct{}

func (failingAPIKeySpendReader) Spend(context.Context, []int64) (map[int64]APIKeySpend, error) {
	return nil, errors.New("spend reader unavailable")
}

func TestAPIKeyListAndDetailReturnSpendReaderFailures(t *testing.T) {
	uc, repo, wsRepo := newTestAPIKeyUsecase()
	wsRepo.roles[[2]int64{1, 2}] = RoleOwner
	repo.keys[10] = &APIKey{ID: 10, WorkspaceID: 2, MemberID: 777, OwnerUserID: 1}
	uc.spend = failingAPIKeySpendReader{}

	if _, _, err := uc.List(context.Background(), 1, 2, false, "", "", "", 0, 20); err == nil {
		t.Fatal("List hid API key spend reader failure")
	}
	if _, err := uc.Detail(context.Background(), 1, 2, 10); err == nil {
		t.Fatal("Detail hid API key spend reader failure")
	}
}
