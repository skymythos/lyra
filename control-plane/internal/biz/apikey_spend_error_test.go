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
	uc, repo, _ := newTestAPIKeyUsecase()
	repo.keys[10] = &APIKey{ID: 10, ScopeType: APIKeyScopeUser, ScopeID: 1, UserID: 1}
	uc.spend = failingAPIKeySpendReader{}

	if _, _, err := uc.List(context.Background(), 1, false, "", "", "", 0, 0, 20); err == nil {
		t.Fatal("List hid API key spend reader failure")
	}
	if _, err := uc.Detail(context.Background(), 1, 10); err == nil {
		t.Fatal("Detail hid API key spend reader failure")
	}
}
