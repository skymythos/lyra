package biz

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

type workspaceDailySettlementRepoStub struct {
	calendars []WorkspaceBillingCalendar
	inputs    []WorkspaceDailySettlementInput
	changed   map[string]bool
}

func (r *workspaceDailySettlementRepoStub) ListBillingCalendars(context.Context) ([]WorkspaceBillingCalendar, error) {
	return append([]WorkspaceBillingCalendar(nil), r.calendars...), nil
}

func (r *workspaceDailySettlementRepoStub) SettleWorkspaceDay(_ context.Context, input WorkspaceDailySettlementInput) (bool, error) {
	r.inputs = append(r.inputs, input)
	return r.changed[input.BillingDay], nil
}

func TestWorkspaceDailySettlementUsesWorkspaceLocalCompletedDays(t *testing.T) {
	repo := &workspaceDailySettlementRepoStub{
		calendars: []WorkspaceBillingCalendar{{WorkspaceID: 11, Timezone: "Asia/Shanghai"}, {WorkspaceID: 12, Timezone: "UTC"}},
		changed:   map[string]bool{"2026-08-27": true},
	}
	owner := &observedWorkspaceOwner{owns: func(workspaceID int64) bool { return workspaceID == 11 }}
	worker := NewWorkspaceDailySettlementWorker(repo, owner, log.NewStdLogger(io.Discard))
	worker.now = func() time.Time { return time.Date(2026, 8, 27, 16, 30, 0, 0, time.UTC) }

	worker.runOnce(context.Background())

	if len(repo.inputs) != 2 {
		t.Fatalf("settlement inputs = %+v", repo.inputs)
	}
	first := repo.inputs[0]
	if first.WorkspaceID != 11 || first.BillingDay != "2026-08-27" || first.Timezone != "Asia/Shanghai" {
		t.Fatalf("first input = %+v", first)
	}
	if want := time.Date(2026, 8, 26, 16, 0, 0, 0, time.UTC); !first.PeriodStart.Equal(want) {
		t.Fatalf("period start = %s, want %s", first.PeriodStart, want)
	}
	if want := time.Date(2026, 8, 27, 16, 0, 0, 0, time.UTC); !first.PeriodEnd.Equal(want) {
		t.Fatalf("period end = %s, want %s", first.PeriodEnd, want)
	}
	if len(owner.runs) != 1 || owner.runs[0].Scanned != 2 || owner.runs[0].Owned != 1 || owner.runs[0].Skipped != 1 || owner.runs[0].Produced != 1 {
		t.Fatalf("worker run = %+v", owner.runs)
	}
}

func TestWorkspaceDailySettlementWaitsFifteenMinutesAfterLocalMidnight(t *testing.T) {
	repo := &workspaceDailySettlementRepoStub{
		calendars: []WorkspaceBillingCalendar{{WorkspaceID: 11, Timezone: "Asia/Shanghai"}},
		changed:   map[string]bool{},
	}
	worker := NewWorkspaceDailySettlementWorker(repo, nil, log.NewStdLogger(io.Discard))
	worker.now = func() time.Time { return time.Date(2026, 8, 27, 16, 5, 0, 0, time.UTC) }

	worker.runOnce(context.Background())

	if len(repo.inputs) != 1 || repo.inputs[0].BillingDay != "2026-08-26" {
		t.Fatalf("settlement inputs before delay = %+v", repo.inputs)
	}
}

func TestWorkspaceDailySettlementPreservesDSTLocalDayBounds(t *testing.T) {
	repo := &workspaceDailySettlementRepoStub{
		calendars: []WorkspaceBillingCalendar{{WorkspaceID: 11, Timezone: "America/New_York"}},
		changed:   map[string]bool{},
	}
	worker := NewWorkspaceDailySettlementWorker(repo, nil, log.NewStdLogger(io.Discard))
	worker.now = func() time.Time { return time.Date(2026, 3, 9, 16, 0, 0, 0, time.UTC) }

	worker.runOnce(context.Background())

	if len(repo.inputs) != 2 || repo.inputs[0].BillingDay != "2026-03-08" {
		t.Fatalf("settlement inputs = %+v", repo.inputs)
	}
	if got := repo.inputs[0].PeriodEnd.Sub(repo.inputs[0].PeriodStart); got != 23*time.Hour {
		t.Fatalf("spring-forward billing day = %s, want 23h", got)
	}
}
