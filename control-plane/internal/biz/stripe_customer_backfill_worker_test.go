package biz

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

type stripeTakeoverOwner struct {
	mu         sync.RWMutex
	owns       bool
	change     chan struct{}
	subscribed chan struct{}
	once       sync.Once
}

func newStripeTakeoverOwner() *stripeTakeoverOwner {
	return &stripeTakeoverOwner{change: make(chan struct{}), subscribed: make(chan struct{})}
}

func (o *stripeTakeoverOwner) OwnsWorkspace(int64) bool {
	o.mu.RLock()
	defer o.mu.RUnlock()
	return o.owns
}

func (o *stripeTakeoverOwner) OwnershipChanges() <-chan struct{} {
	o.once.Do(func() { close(o.subscribed) })
	o.mu.RLock()
	defer o.mu.RUnlock()
	return o.change
}

func (o *stripeTakeoverOwner) takeOver() {
	o.mu.Lock()
	o.owns = true
	old := o.change
	o.change = make(chan struct{})
	close(old)
	o.mu.Unlock()
}

// fakeScanner serves a single flat sequence, paginating by cursor + limit.
type fakeScanner struct {
	rows   []MissingCustomerWorkspace
	err    error
	calls  atomic.Int32
	called chan struct{}
	once   sync.Once
}

func (f *fakeScanner) ScanBatch(_ context.Context, cursor int64, limit int) ([]MissingCustomerWorkspace, error) {
	f.calls.Add(1)
	if f.called != nil {
		f.once.Do(func() { close(f.called) })
	}
	if f.err != nil {
		return nil, f.err
	}
	out := make([]MissingCustomerWorkspace, 0, limit)
	for _, r := range f.rows {
		if r.WorkspaceID > cursor {
			out = append(out, r)
			if len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

// track ensure calls made through a real provisioner wired to fake deps.
type ensureTracker struct {
	repo *fakeBillingRepo
	gw   *fakeCustomerGateway
}

func newProvisionerWithTracker(t *testing.T, gatewayErr error) (*StripeCustomerProvisioner, *ensureTracker) {
	t.Helper()
	gw := &fakeCustomerGateway{returnID: "cus_ok"}
	if gatewayErr != nil {
		gw.returnErr = gatewayErr
	}
	repo := &fakeBillingRepo{}
	return NewStripeCustomerProvisioner(gw, repo, log.NewStdLogger(io.Discard)), &ensureTracker{repo: repo, gw: gw}
}

func TestBackfillRunOnceProvisionsEveryMissingRow(t *testing.T) {
	scanner := &fakeScanner{
		rows: []MissingCustomerWorkspace{
			{WorkspaceID: 1, WorkspaceKind: "personal", WorkspaceName: "P1", OwnerEmail: "u1@x", OwnerName: "U1"},
			{WorkspaceID: 2, WorkspaceKind: "enterprise", WorkspaceName: "Acme", OwnerEmail: "u2@x", OwnerName: "U2"},
			{WorkspaceID: 3, WorkspaceKind: "personal", WorkspaceName: "P3", OwnerEmail: "u3@x", OwnerName: "U3"},
		},
	}
	p, tracker := newProvisionerWithTracker(t, nil)
	w := NewStripeCustomerBackfillWorker(p, scanner, nil, log.NewStdLogger(io.Discard))
	w.batch = 10
	w.perRunCap = 100

	w.runOnce(context.Background())

	if got := len(tracker.gw.calls); got != 3 {
		t.Fatalf("expected 3 gateway calls, got %d", got)
	}
	// Every workspace kind carries the source label; the gateway owns the English presentation.
	byWorkspace := map[int64]CreateCustomerInput{}
	for _, c := range tracker.gw.calls {
		byWorkspace[c.WorkspaceID] = c
	}
	if byWorkspace[2].WorkspaceName != "Acme" {
		t.Fatalf("enterprise workspace should use label as name, got %q", byWorkspace[2].WorkspaceName)
	}
	if byWorkspace[1].WorkspaceName != "P1" {
		t.Fatalf("personal workspace should use label as name, got %q", byWorkspace[1].WorkspaceName)
	}
}

func TestBackfillContinuesPastGatewayFailure(t *testing.T) {
	scanner := &fakeScanner{
		rows: []MissingCustomerWorkspace{
			{WorkspaceID: 10, WorkspaceKind: "personal", OwnerEmail: "u@x", OwnerName: "U"},
			{WorkspaceID: 11, WorkspaceKind: "personal", OwnerEmail: "v@x", OwnerName: "V"},
		},
	}
	// Gateway always errors. Backfill must still call every row and report the
	// failures in its run summary.
	p, tracker := newProvisionerWithTracker(t, errors.New("stripe boom"))
	owner := &observedWorkspaceOwner{owns: func(int64) bool { return true }}
	w := NewStripeCustomerBackfillWorker(p, scanner, owner, log.NewStdLogger(io.Discard))
	w.batch = 10
	w.perRunCap = 100

	w.runOnce(context.Background())

	if got := len(tracker.gw.calls); got != 2 {
		t.Fatalf("both rows should be attempted despite failure; got %d", got)
	}
	if len(owner.runs) != 1 {
		t.Fatalf("observed runs = %+v", owner.runs)
	}
	run := owner.runs[0]
	if run.Outcome != "failure" || run.Processed != 2 || run.Produced != 0 || run.Failed != 2 {
		t.Fatalf("run = %+v", run)
	}
}

func TestBackfillScanFailureKeepsItemAccountingBalanced(t *testing.T) {
	var logs bytes.Buffer
	p, _ := newProvisionerWithTracker(t, nil)
	owner := &observedWorkspaceOwner{owns: func(int64) bool { return true }}
	w := NewStripeCustomerBackfillWorker(p, &fakeScanner{err: errors.New("postgres unavailable")}, owner, log.NewStdLogger(&logs))

	w.runOnce(context.Background())

	if len(owner.runs) != 1 {
		t.Fatalf("runs = %+v", owner.runs)
	}
	run := owner.runs[0]
	if run.Outcome != "failure" || run.Processed != 0 || run.Produced != 0 || run.Noop != 0 || run.Failed != 0 {
		t.Fatalf("run = %+v", run)
	}
	got := logs.String()
	for _, want := range []string{"stripe_customer_backfill: scan failed", "outcome=failure", "processed=0", "produced=0", "noop=0", "failed=0"} {
		if !bytes.Contains([]byte(got), []byte(want)) {
			t.Fatalf("log missing %q: %s", want, got)
		}
	}
}

func TestBackfillSynchronizesExistingCustomerWithStaleName(t *testing.T) {
	scanner := &fakeScanner{rows: []MissingCustomerWorkspace{{
		WorkspaceID:               21,
		WorkspaceKind:             "enterprise",
		WorkspaceName:             "Acme",
		OwnerEmail:                "owner@acme.test",
		StripeCustomerID:          "cus_21",
		StripeCustomerNameLabel:   "",
		StripeCustomerNameVersion: 0,
	}}}
	p, tracker := newProvisionerWithTracker(t, nil)
	tracker.repo.byWorkspace = map[int64]*PaymentMethod{
		21: {WorkspaceID: 21, StripeCustomerID: "cus_21"},
	}
	owner := &observedWorkspaceOwner{owns: func(int64) bool { return true }}
	w := NewStripeCustomerBackfillWorker(p, scanner, owner, log.NewStdLogger(io.Discard))
	w.batch = 10
	w.perRunCap = 100

	w.runOnce(context.Background())

	if len(tracker.gw.updates) != 1 || tracker.gw.updates[0].CustomerID != "cus_21" || tracker.gw.updates[0].WorkspaceName != "Acme" || tracker.gw.updates[0].Kind != "enterprise" {
		t.Fatalf("updates = %+v", tracker.gw.updates)
	}
	if len(tracker.gw.calls) != 0 {
		t.Fatalf("existing customer must not be recreated, creates = %+v", tracker.gw.calls)
	}
	if len(owner.runs) != 1 || owner.runs[0].Produced != 1 || owner.runs[0].Failed != 0 {
		t.Fatalf("observed runs = %+v", owner.runs)
	}
}

func TestBackfillCountsConcurrentEnsureWinnerAsNoop(t *testing.T) {
	var logs bytes.Buffer
	scanner := &fakeScanner{rows: []MissingCustomerWorkspace{{WorkspaceID: 31, WorkspaceKind: "personal"}}}
	repo := &fakeBillingRepo{existing: &PaymentMethod{WorkspaceID: 31, StripeCustomerID: "cus_winner"}}
	p := NewStripeCustomerProvisioner(&fakeCustomerGateway{}, repo, log.NewStdLogger(&logs))
	owner := &observedWorkspaceOwner{owns: func(int64) bool { return true }}
	w := NewStripeCustomerBackfillWorker(p, scanner, owner, log.NewStdLogger(&logs))

	w.runOnce(context.Background())

	if len(owner.runs) != 1 {
		t.Fatalf("runs = %+v", owner.runs)
	}
	run := owner.runs[0]
	if run.Outcome != "success" || run.Processed != 1 || run.Produced != 0 || run.Noop != 1 || run.Failed != 0 {
		t.Fatalf("run = %+v", run)
	}
	got := logs.String()
	for _, want := range []string{"result=noop", "reason=binding_exists", "produced=0", "noop=1", "failed=0"} {
		if !bytes.Contains([]byte(got), []byte(want)) {
			t.Fatalf("log missing %q: %s", want, got)
		}
	}
	if bytes.Contains([]byte(got), []byte("stripe_customer_backfill: ensured")) {
		t.Fatalf("legacy misleading log remains: %s", got)
	}
}

func TestBackfillCountsDisappearedProfileBindingAsNoop(t *testing.T) {
	scanner := &fakeScanner{rows: []MissingCustomerWorkspace{{WorkspaceID: 32, WorkspaceKind: "enterprise", StripeCustomerID: "cus_stale"}}}
	p := NewStripeCustomerProvisioner(&fakeCustomerGateway{}, &fakeBillingRepo{}, log.NewStdLogger(io.Discard))
	owner := &observedWorkspaceOwner{owns: func(int64) bool { return true }}
	w := NewStripeCustomerBackfillWorker(p, scanner, owner, log.NewStdLogger(io.Discard))

	w.runOnce(context.Background())

	if len(owner.runs) != 1 || owner.runs[0].Produced != 0 || owner.runs[0].Noop != 1 || owner.runs[0].Failed != 0 {
		t.Fatalf("runs = %+v", owner.runs)
	}
}

func TestBackfillHonorsPerRunCap(t *testing.T) {
	// Build a big scanner: 12 rows in one page.
	var rows []MissingCustomerWorkspace
	for i := int64(1); i <= 12; i++ {
		rows = append(rows, MissingCustomerWorkspace{WorkspaceID: i, WorkspaceKind: "personal", OwnerEmail: "u@x", OwnerName: "U"})
	}
	scanner := &fakeScanner{rows: rows}
	p, tracker := newProvisionerWithTracker(t, nil)
	w := NewStripeCustomerBackfillWorker(p, scanner, nil, log.NewStdLogger(io.Discard))
	w.batch = 5
	w.perRunCap = 7 // stop after 7 rows even though 12 are available

	w.runOnce(context.Background())

	if got := len(tracker.gw.calls); got != 7 {
		t.Fatalf("perRunCap should limit calls to 7, got %d", got)
	}
}

func TestBackfillProcessesOnlyOwnedWorkspacesWithoutConsumingCapForSkippedRows(t *testing.T) {
	scanner := &fakeScanner{rows: []MissingCustomerWorkspace{
		{WorkspaceID: 1, WorkspaceKind: "personal", OwnerEmail: "a@x"},
		{WorkspaceID: 2, WorkspaceKind: "personal", OwnerEmail: "b@x"},
	}}
	p, tracker := newProvisionerWithTracker(t, nil)
	owner := &observedWorkspaceOwner{owns: func(workspaceID int64) bool { return workspaceID == 2 }}
	w := NewStripeCustomerBackfillWorker(p, scanner, owner, log.NewStdLogger(io.Discard))
	w.batch = 1
	w.perRunCap = 1

	w.runOnce(context.Background())

	if len(tracker.gw.calls) != 1 || tracker.gw.calls[0].WorkspaceID != 2 {
		t.Fatalf("gateway calls = %+v", tracker.gw.calls)
	}
	if len(owner.runs) != 1 {
		t.Fatalf("observed runs = %+v", owner.runs)
	}
	run := owner.runs[0]
	if run.Worker != "stripe_customer_backfill" || run.Trigger != "manual" || run.Outcome != "success" ||
		run.Scanned != 2 || run.Owned != 1 || run.Skipped != 1 || run.Processed != 1 || run.Produced != 1 || run.Failed != 0 {
		t.Fatalf("run = %+v", run)
	}
}

func TestBackfillEmptyScannerNoOp(t *testing.T) {
	scanner := &fakeScanner{rows: nil}
	p, tracker := newProvisionerWithTracker(t, nil)
	w := NewStripeCustomerBackfillWorker(p, scanner, nil, log.NewStdLogger(io.Discard))

	w.runOnce(context.Background())
	if got := len(tracker.gw.calls); got != 0 {
		t.Fatalf("empty scanner should not call gateway; got %d", got)
	}
}

func TestBackfillStartStopKillSwitch(t *testing.T) {
	// Nil provisioner → worker still cleanly Start/Stop.
	w := NewStripeCustomerBackfillWorker(nil, &fakeScanner{}, nil, log.NewStdLogger(io.Discard))
	if err := w.Start(context.Background()); err != nil {
		t.Fatalf("Start err = %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := w.Stop(ctx); err != nil {
		t.Fatalf("Stop err = %v", err)
	}
}

func TestBackfillOwnershipChangeInterruptsInitialDelay(t *testing.T) {
	scanner := &fakeScanner{called: make(chan struct{}), rows: []MissingCustomerWorkspace{{
		WorkspaceID: 42, WorkspaceKind: "personal", WorkspaceName: "Personal", OwnerEmail: "owner@example.test",
	}}}
	p, _ := newProvisionerWithTracker(t, nil)
	owner := newStripeTakeoverOwner()
	w := NewStripeCustomerBackfillWorker(p, scanner, owner, log.NewStdLogger(io.Discard))
	w.initialDelay = time.Hour

	if err := w.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := w.Stop(ctx); err != nil {
			t.Fatal(err)
		}
	}()

	select {
	case <-owner.subscribed:
	case <-time.After(200 * time.Millisecond):
		t.Fatal("worker did not subscribe to ownership changes during initial delay")
	}
	owner.takeOver()
	select {
	case <-scanner.called:
	case <-time.After(time.Second):
		t.Fatal("ownership takeover did not interrupt initial delay")
	}
}
