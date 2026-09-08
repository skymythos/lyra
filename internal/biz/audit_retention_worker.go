package biz

import (
	"context"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

type AuditRetentionWorker struct {
	repo     AuditRepo
	log      *log.Helper
	interval time.Duration
	stop     chan struct{}
	done     chan struct{}
}

func NewAuditRetentionWorker(repo AuditRepo, logger log.Logger) *AuditRetentionWorker {
	return &AuditRetentionWorker{
		repo: repo, log: log.NewHelper(logger), interval: 15 * time.Minute,
		stop: make(chan struct{}), done: make(chan struct{}),
	}
}

func (w *AuditRetentionWorker) Start(context.Context) error {
	go w.loop()
	return nil
}

func (w *AuditRetentionWorker) Stop(ctx context.Context) error {
	close(w.stop)
	select {
	case <-w.done:
	case <-ctx.Done():
		return ctx.Err()
	}
	return nil
}

func (w *AuditRetentionWorker) loop() {
	defer close(w.done)
	w.runOnce()
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()
	for {
		select {
		case <-w.stop:
			return
		case <-ticker.C:
			w.runOnce()
		}
	}
}

func (w *AuditRetentionWorker) runOnce() {
	for {
		n, err := w.repo.PurgeBatch(context.Background(), time.Now().UTC(), 5000)
		if err != nil {
			w.log.Warnw("msg", "audit retention purge failed", "err", err)
			return
		}
		if n == 0 {
			return
		}
		w.log.Infow("msg", "audit retention purge", "removed", n)
		if n < 5000 {
			return
		}
	}
}
