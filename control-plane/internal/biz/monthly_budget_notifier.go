package biz

import (
	"context"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

type MonthlyBudgetNotificationRepo interface {
	EnsureMonthlyBudgetIssuances(ctx context.Context, now time.Time) (int, error)
	ProcessNextMonthlyBudgetIssuance(ctx context.Context) (userIDs []int64, processed bool, err error)
}

type MonthlyBudgetNotifier struct {
	repo     MonthlyBudgetNotificationRepo
	cache    NotificationCache
	log      *log.Helper
	interval time.Duration
	stop     chan struct{}
	done     chan struct{}
}

func NewMonthlyBudgetNotifier(repo MonthlyBudgetNotificationRepo, cache NotificationCache, logger log.Logger) *MonthlyBudgetNotifier {
	return &MonthlyBudgetNotifier{
		repo: repo, cache: cache, log: log.NewHelper(logger), interval: 5 * time.Minute,
		stop: make(chan struct{}), done: make(chan struct{}),
	}
}

func (w *MonthlyBudgetNotifier) Start(context.Context) error {
	go w.loop()
	return nil
}

func (w *MonthlyBudgetNotifier) Stop(ctx context.Context) error {
	close(w.stop)
	select {
	case <-w.done:
	case <-ctx.Done():
	}
	return nil
}

func (w *MonthlyBudgetNotifier) loop() {
	defer close(w.done)
	w.runOnce(context.Background())
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()
	for {
		select {
		case <-w.stop:
			return
		case <-ticker.C:
			w.runOnce(context.Background())
		}
	}
}

func (w *MonthlyBudgetNotifier) runOnce(ctx context.Context) {
	created, err := w.repo.EnsureMonthlyBudgetIssuances(ctx, time.Now())
	if err != nil {
		w.log.Warnw("msg", "monthly budget issuance scan", "err", err)
	}
	processed := 0
	for {
		userIDs, ok, err := w.repo.ProcessNextMonthlyBudgetIssuance(ctx)
		if err != nil {
			w.log.Warnw("msg", "monthly budget notification", "err", err)
			if ok {
				processed++
				continue
			}
			break
		}
		if !ok {
			break
		}
		processed++
		if w.cache != nil {
			for _, userID := range userIDs {
				w.cache.Invalidate(ctx, userID)
			}
		}
	}
	if created > 0 || processed > 0 {
		w.log.Infow("msg", "monthly budget notifications", "created", created, "processed", processed)
	}
}
