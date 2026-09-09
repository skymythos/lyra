package biz

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

type notifierRepoStub struct {
	subscriptions []ExpiringSubscription
}

type notifyingNotificationRepo struct {
	notificationRepoStub
	created chan *Notification
}

func (r *notifyingNotificationRepo) CreateDebounced(_ context.Context, n *Notification, _ time.Time) (bool, error) {
	r.created <- n
	return true, nil
}

func (notifierRepoStub) LowBalanceCandidates(context.Context) ([]LowBalanceCandidate, error) {
	return nil, nil
}

func (r notifierRepoStub) ExpiringSubscriptions(context.Context, time.Duration) ([]ExpiringSubscription, error) {
	return r.subscriptions, nil
}

func TestSubscriptionExpiryUsesDatabaseSeverityEnum(t *testing.T) {
	notifications := &notificationRepoStub{}
	worker := NewSubscriptionExpiryNotifier(notifierRepoStub{subscriptions: []ExpiringSubscription{{
		WorkspaceID: 1, WorkspaceLabel: "Acme", OwnerUserIDs: []int64{10}, Tier: "pro", PeriodEnd: time.Now().Add(48 * time.Hour),
	}}}, NewNotificationUsecase(notifications, nil, nil, log.NewStdLogger(io.Discard)), nil, log.NewStdLogger(io.Discard))

	worker.runOnce(context.Background())
	if len(notifications.createdNotifications) != 1 || notifications.createdNotifications[0].Severity != "warn" {
		t.Fatalf("subscription notification = %+v", notifications.createdNotifications)
	}
	if notifications.createdNotifications[0].SourceRef == "" {
		t.Fatal("subscription notification must carry a stable source_ref")
	}
}

func TestSubscriptionExpiryProcessesOnlyOwnedWorkspaces(t *testing.T) {
	notifications := &notificationRepoStub{}
	owner := &observedWorkspaceOwner{owns: func(workspaceID int64) bool { return workspaceID == 2 }}
	worker := NewSubscriptionExpiryNotifier(notifierRepoStub{subscriptions: []ExpiringSubscription{
		{WorkspaceID: 1, OwnerUserIDs: []int64{10}, PeriodEnd: time.Now().Add(48 * time.Hour)},
		{WorkspaceID: 2, OwnerUserIDs: []int64{20}, PeriodEnd: time.Now().Add(48 * time.Hour)},
	}}, NewNotificationUsecase(notifications, nil, nil, log.NewStdLogger(io.Discard)), owner, log.NewStdLogger(io.Discard))

	worker.runOnce(context.Background())

	if len(notifications.createdNotifications) != 1 || notifications.createdNotifications[0].WorkspaceID != 2 {
		t.Fatalf("created notifications = %+v", notifications.createdNotifications)
	}
	if len(owner.runs) != 1 {
		t.Fatalf("observed runs = %+v", owner.runs)
	}
	run := owner.runs[0]
	if run.Worker != "subscription_expiry" || run.Trigger != "manual" || run.Outcome != "success" ||
		run.Scanned != 2 || run.Owned != 1 || run.Skipped != 1 || run.Processed != 1 || run.Produced != 1 || run.Failed != 0 {
		t.Fatalf("run = %+v", run)
	}
}

func TestSubscriptionExpiryRerunsImmediatelyAfterOwnershipTakeover(t *testing.T) {
	owner := newControllableWorkspaceOwner(false)
	owner.checked = make(chan bool, 1)
	notifications := &notifyingNotificationRepo{created: make(chan *Notification, 1)}
	worker := NewSubscriptionExpiryNotifier(notifierRepoStub{subscriptions: []ExpiringSubscription{{
		WorkspaceID: 9, OwnerUserIDs: []int64{10}, PeriodEnd: time.Now().Add(48 * time.Hour),
	}}}, NewNotificationUsecase(notifications, nil, nil, log.NewStdLogger(io.Discard)), owner, log.NewStdLogger(io.Discard))
	worker.interval = time.Hour
	if err := worker.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case owns := <-owner.checked:
		if owns {
			t.Fatal("initial pass unexpectedly owned the Workspace")
		}
	case <-time.After(time.Second):
		t.Fatal("initial pass did not check Workspace ownership")
	}
	owner.setOwns(true)
	select {
	case notification := <-notifications.created:
		if notification.WorkspaceID != 9 {
			t.Fatalf("notification = %+v", notification)
		}
	case <-time.After(time.Second):
		t.Fatal("ownership takeover did not trigger an immediate retry")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := worker.Stop(ctx); err != nil {
		t.Fatal(err)
	}
}

type balanceAlertIssuanceRepoStub struct {
	created      int
	ensureErr    error
	deliveries   [][]int64
	deliveryErrs []error
	ensureCalls  int
	processCalls int
}

func (r *balanceAlertIssuanceRepoStub) EnsureBalanceAlertIssuances(context.Context, time.Time) (int, error) {
	r.ensureCalls++
	return r.created, r.ensureErr
}

func (r *balanceAlertIssuanceRepoStub) ProcessNextBalanceAlertIssuance(context.Context) ([]int64, bool, error) {
	r.processCalls++
	index := r.processCalls - 1
	if index >= len(r.deliveries) {
		return nil, false, nil
	}
	var err error
	if index < len(r.deliveryErrs) {
		err = r.deliveryErrs[index]
	}
	return r.deliveries[index], true, err
}

func TestBalanceAlertWorkerUsesDurableIssuancePort(t *testing.T) {
	repo := &balanceAlertIssuanceRepoStub{
		created:      2,
		deliveries:   [][]int64{{10, 20}, nil},
		deliveryErrs: []error{nil, errors.New("retry scheduled")},
	}
	worker := NewBalanceAlertNotifier(repo, nil, log.NewStdLogger(io.Discard))

	worker.runOnce(context.Background())

	if repo.ensureCalls != 1 || repo.processCalls != 3 {
		t.Fatalf("issuance calls: ensure=%d process=%d", repo.ensureCalls, repo.processCalls)
	}
}
