package biz

import (
	"context"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

// ExportWorker reaps privacy_exports rows stuck in `generating` beyond the
// timeout window and flips them to `failed`. Actual generation stays inline
// in PrivacyUsecase.Create today; this worker is the safety net for crashes
// mid-generation (previously such rows would linger forever).
type ExportWorker struct {
	repo     PrivacyRepo
	log      *log.Helper
	interval time.Duration
	timeout  time.Duration
	stop     chan struct{}
	done     chan struct{}
}

// NewExportWorker constructs the worker.
func NewExportWorker(repo PrivacyRepo, logger log.Logger) *ExportWorker {
	return &ExportWorker{
		repo:     repo,
		log:      log.NewHelper(logger),
		interval: 5 * time.Minute,
		timeout:  30 * time.Minute,
		stop:     make(chan struct{}),
		done:     make(chan struct{}),
	}
}

// Start begins the loop. Implements server.BackgroundWorker.
func (w *ExportWorker) Start(ctx context.Context) error {
	go w.loop()
	return nil
}

// Stop halts the loop.
func (w *ExportWorker) Stop(ctx context.Context) error {
	close(w.stop)
	select {
	case <-w.done:
	case <-ctx.Done():
	}
	return nil
}

func (w *ExportWorker) loop() {
	defer close(w.done)
	w.runOnce(context.Background())
	t := time.NewTicker(w.interval)
	defer t.Stop()
	for {
		select {
		case <-w.stop:
			return
		case <-t.C:
			w.runOnce(context.Background())
		}
	}
}

func (w *ExportWorker) runOnce(ctx context.Context) {
	stale, err := w.repo.StaleGenerating(ctx, time.Now().Add(-w.timeout))
	if err != nil {
		w.log.Warnw("msg", "export worker scan", "err", err)
		return
	}
	if len(stale) == 0 {
		return
	}
	reaped := 0
	for _, e := range stale {
		if err := w.repo.MarkFailed(ctx, e.ID, "export generation timed out"); err != nil {
			w.log.Warnw("msg", "export worker reap", "export_id", e.ID, "err", err)
			continue
		}
		reaped++
	}
	if reaped > 0 {
		w.log.Infow("msg", "export worker", "reaped_stale", reaped)
	}
}
