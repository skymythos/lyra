package biz

import (
	"context"
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

type workerMembershipStoreStub struct {
	members []string
	err     error
	removed string
}

type backgroundWorkerObserverSpy struct {
	refreshResults []string
	memberCounts   []int
	failOpen       []bool
	changes        int
	runs           []WorkspaceWorkerRun
}

func (o *backgroundWorkerObserverSpy) ObserveWorkerMembershipRefresh(result string) {
	o.refreshResults = append(o.refreshResults, result)
}
func (o *backgroundWorkerObserverSpy) SetWorkerMembership(activeMembers int, failOpen bool) {
	o.memberCounts = append(o.memberCounts, activeMembers)
	o.failOpen = append(o.failOpen, failOpen)
}
func (o *backgroundWorkerObserverSpy) ObserveWorkerMembershipChange() { o.changes++ }
func (o *backgroundWorkerObserverSpy) ObserveWorkspaceWorkerRun(run WorkspaceWorkerRun) {
	o.runs = append(o.runs, run)
}

type workspaceOwnerFunc func(int64) bool

func (f workspaceOwnerFunc) OwnsWorkspace(workspaceID int64) bool { return f(workspaceID) }
func (workspaceOwnerFunc) OwnershipChanges() <-chan struct{}      { return nil }

type observedWorkspaceOwner struct {
	owns func(int64) bool
	runs []WorkspaceWorkerRun
}

func (o *observedWorkspaceOwner) OwnsWorkspace(workspaceID int64) bool { return o.owns(workspaceID) }
func (*observedWorkspaceOwner) OwnershipChanges() <-chan struct{}      { return nil }
func (o *observedWorkspaceOwner) ObserveWorkspaceWorkerRun(run WorkspaceWorkerRun) {
	o.runs = append(o.runs, run)
}

type controllableWorkspaceOwner struct {
	mu      sync.RWMutex
	owns    bool
	change  chan struct{}
	checked chan bool
}

func newControllableWorkspaceOwner(owns bool) *controllableWorkspaceOwner {
	return &controllableWorkspaceOwner{owns: owns, change: make(chan struct{})}
}

func (o *controllableWorkspaceOwner) OwnsWorkspace(int64) bool {
	o.mu.RLock()
	owns := o.owns
	o.mu.RUnlock()
	if o.checked != nil {
		select {
		case o.checked <- owns:
		default:
		}
	}
	return owns
}

func (o *controllableWorkspaceOwner) OwnershipChanges() <-chan struct{} {
	o.mu.RLock()
	defer o.mu.RUnlock()
	return o.change
}

func (o *controllableWorkspaceOwner) setOwns(owns bool) {
	o.mu.Lock()
	old := o.change
	o.owns = owns
	o.change = make(chan struct{})
	close(old)
	o.mu.Unlock()
}

func (s *workerMembershipStoreStub) Refresh(context.Context, string, time.Duration) ([]string, error) {
	return append([]string(nil), s.members...), s.err
}

func (s *workerMembershipStoreStub) Remove(_ context.Context, memberID string) error {
	s.removed = memberID
	return nil
}

func TestRendezvousWorkspaceOwnerIsStableAndUnique(t *testing.T) {
	members := []string{"pod-c", "pod-a", "pod-b", "pod-a", ""}
	for workspaceID := int64(1); workspaceID <= 1000; workspaceID++ {
		owner := rendezvousWorkspaceOwner(workspaceID, members)
		if owner == "" {
			t.Fatalf("workspace %d has no owner", workspaceID)
		}
		owned := 0
		for _, memberID := range []string{"pod-a", "pod-b", "pod-c"} {
			membership := &WorkerMembership{
				memberID: memberID, members: canonicalWorkerMembers(members), refreshed: time.Now(),
				ttl: time.Minute, now: time.Now,
			}
			if membership.OwnsWorkspace(workspaceID) {
				owned++
			}
		}
		if owned != 1 {
			t.Fatalf("workspace %d owned by %d members", workspaceID, owned)
		}
	}
}

func TestWorkerMembershipReassignsAfterMemberLeaves(t *testing.T) {
	workspaceID := int64(42)
	initial := []string{"pod-a", "pod-b"}
	previous := rendezvousWorkspaceOwner(workspaceID, initial)
	remaining := "pod-a"
	if previous == remaining {
		remaining = "pod-b"
	}
	if got := rendezvousWorkspaceOwner(workspaceID, []string{remaining}); got != remaining {
		t.Fatalf("owner after leave = %q, want %q", got, remaining)
	}
}

func TestWorkerMembershipFailsOpenWithoutFreshView(t *testing.T) {
	now := time.Now()
	for _, membership := range []*WorkerMembership{
		{memberID: "pod-a", ttl: time.Second, now: func() time.Time { return now }},
		{memberID: "pod-a", members: []string{"pod-b"}, refreshed: now.Add(-2 * time.Second), ttl: time.Second, now: func() time.Time { return now }},
	} {
		if !membership.OwnsWorkspace(7) {
			t.Fatal("missing or stale membership view must fail open")
		}
	}
}

func TestWorkerMembershipRefreshFailureKeepsFailOpen(t *testing.T) {
	store := &workerMembershipStoreStub{err: errors.New("redis unavailable")}
	observer := &backgroundWorkerObserverSpy{}
	membership := NewWorkerMembership(store, observer, log.NewStdLogger(io.Discard))
	membership.memberID = "pod-a"
	membership.refresh(context.Background())
	if !membership.OwnsWorkspace(9) {
		t.Fatal("initial refresh failure must fail open")
	}
	if len(observer.refreshResults) != 1 || observer.refreshResults[0] != "failure" || len(observer.failOpen) != 1 || !observer.failOpen[0] {
		t.Fatalf("observer refresh=%v fail_open=%v", observer.refreshResults, observer.failOpen)
	}
}

func TestWorkerMembershipReportsHealthyViewAndMembershipChange(t *testing.T) {
	store := &workerMembershipStoreStub{members: []string{"pod-a", "pod-b"}}
	observer := &backgroundWorkerObserverSpy{}
	membership := NewWorkerMembership(store, observer, log.NewStdLogger(io.Discard))
	membership.memberID = "pod-a"

	membership.refresh(context.Background())

	if len(observer.refreshResults) != 1 || observer.refreshResults[0] != "success" {
		t.Fatalf("refresh results = %v", observer.refreshResults)
	}
	if len(observer.memberCounts) != 1 || observer.memberCounts[0] != 2 || observer.failOpen[0] {
		t.Fatalf("membership counts=%v fail_open=%v", observer.memberCounts, observer.failOpen)
	}
	if observer.changes != 1 {
		t.Fatalf("membership changes = %d", observer.changes)
	}
}

func TestWorkerMembershipStaleFailureSignalsFailOpenTakeover(t *testing.T) {
	now := time.Now()
	store := &workerMembershipStoreStub{err: errors.New("redis unavailable")}
	membership := NewWorkerMembership(store, nil, log.NewStdLogger(io.Discard))
	membership.memberID = "pod-a"
	membership.members = []string{"dead-pod"}
	membership.refreshed = now.Add(-2 * time.Second)
	membership.ttl = time.Second
	membership.now = func() time.Time { return now }
	changes := membership.OwnershipChanges()

	membership.refresh(context.Background())

	select {
	case <-changes:
	default:
		t.Fatal("stale view did not signal ownership takeover")
	}
	if !membership.OwnsWorkspace(9) {
		t.Fatal("stale view must fail open")
	}
}

func TestWorkerMembershipGracefulStopRemovesMember(t *testing.T) {
	store := &workerMembershipStoreStub{members: []string{"pod-a"}}
	membership := NewWorkerMembership(store, nil, log.NewStdLogger(io.Discard))
	membership.memberID = "pod-a"
	membership.heartbeat = time.Hour
	if err := membership.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := membership.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if store.removed != "pod-a" {
		t.Fatalf("removed member = %q", store.removed)
	}
}
