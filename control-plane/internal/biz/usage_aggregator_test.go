package biz

import (
	"context"
	"io"
	"reflect"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

type usageAggregatorRepoStub struct {
	workspaceIDs []int64
	aggregated   []int64
}

func (r *usageAggregatorRepoStub) WorkspaceIDsForDay(context.Context, time.Time) ([]int64, error) {
	return append([]int64(nil), r.workspaceIDs...), nil
}

func (r *usageAggregatorRepoStub) AggregateDay(_ context.Context, _ time.Time, workspaceIDs []int64) (int64, error) {
	r.aggregated = append([]int64(nil), workspaceIDs...)
	return int64(len(workspaceIDs)), nil
}

func TestUsageAggregatorPassesOnlyOwnedWorkspaces(t *testing.T) {
	repo := &usageAggregatorRepoStub{workspaceIDs: []int64{1, 2, 3, 4}}
	owner := &observedWorkspaceOwner{owns: func(workspaceID int64) bool { return workspaceID%2 == 0 }}
	worker := NewUsageAggregator(repo, owner, log.NewStdLogger(io.Discard))

	worker.aggregate(context.Background(), time.Date(2026, 8, 15, 12, 0, 0, 0, time.UTC))

	if !reflect.DeepEqual(repo.aggregated, []int64{2, 4}) {
		t.Fatalf("aggregated workspaces = %v", repo.aggregated)
	}
	if len(owner.runs) != 1 {
		t.Fatalf("observed runs = %+v", owner.runs)
	}
	run := owner.runs[0]
	if run.Worker != "usage_aggregator" || run.Trigger != "manual" || run.Outcome != "success" ||
		run.Scanned != 4 || run.Owned != 2 || run.Skipped != 2 || run.Processed != 2 || run.Produced != 2 || run.Failed != 0 {
		t.Fatalf("run = %+v", run)
	}
}
