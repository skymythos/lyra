package server

import (
	"context"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
)

func TestBackgroundTasksSkipDisabledOptionalWorkers(t *testing.T) {
	tasks := &BackgroundTasks{}
	var subscription *biz.SubscriptionExpiryNotifier
	var customer *biz.StripeCustomerBackfillWorker
	var balance *biz.BalanceAlertNotifier
	tasks.Register(subscription)
	tasks.Register(customer)
	tasks.Register(balance)
	if len(tasks.workers) != 0 {
		t.Fatalf("registered %d disabled workers", len(tasks.workers))
	}
	if err := tasks.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := tasks.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
}
