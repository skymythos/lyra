package biz

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

type monthlyBudgetNotifierRepoStub struct {
	processCalls int
}

func (r *monthlyBudgetNotifierRepoStub) EnsureMonthlyBudgetIssuances(context.Context, time.Time) (int, error) {
	return 0, errors.New("one guard failed")
}

func (r *monthlyBudgetNotifierRepoStub) ProcessNextMonthlyBudgetIssuance(context.Context) ([]int64, bool, error) {
	r.processCalls++
	switch r.processCalls {
	case 1:
		return nil, true, errors.New("poison issuance persisted for retry")
	case 2:
		return []int64{20}, true, nil
	default:
		return nil, false, nil
	}
}

func TestMonthlyBudgetNotifierContinuesAfterScanAndPoisonIssuanceErrors(t *testing.T) {
	repo := &monthlyBudgetNotifierRepoStub{}
	worker := NewMonthlyBudgetNotifier(repo, nil, log.NewStdLogger(io.Discard))
	worker.runOnce(context.Background())
	if repo.processCalls != 3 {
		t.Fatalf("process calls = %d, want poison, healthy, empty", repo.processCalls)
	}
}
