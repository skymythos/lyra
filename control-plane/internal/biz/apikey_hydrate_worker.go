package biz

import (
	"context"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

// APIKeyHydrateWorker warms Redis at process startup by iterating every
// active apikey and writing its :cfg + by_hash (full startup hydration).
// After the initial pass the worker exits — subsequent invalidation is
// driven by mutation hooks + on-demand /apikey/hydrate.
type APIKeyHydrateWorker struct {
	writer APIKeyCacheWriter
	log    *log.Helper
	done   chan struct{}
}

// NewAPIKeyHydrateWorker constructs the worker.
func NewAPIKeyHydrateWorker(writer APIKeyCacheWriter, logger log.Logger) *APIKeyHydrateWorker {
	return &APIKeyHydrateWorker{writer: writer, log: log.NewHelper(logger), done: make(chan struct{})}
}

// Start runs the initial hydrate in a goroutine and returns immediately so
// the server can begin serving. Implements server.BackgroundWorker.
func (w *APIKeyHydrateWorker) Start(ctx context.Context) error {
	go func() {
		defer close(w.done)
		runCtx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		n, err := w.writer.HydrateAll(runCtx)
		if err != nil {
			w.log.Warnw("msg", "apikey_hydrate_all failed", "err", err, "hydrated", n)
			return
		}
		w.log.Infow("msg", "apikey_hydrate_all complete", "hydrated", n)
	}()
	return nil
}

// Stop waits for the hydrate pass to finish (bounded by context).
func (w *APIKeyHydrateWorker) Stop(ctx context.Context) error {
	select {
	case <-w.done:
	case <-ctx.Done():
	}
	return nil
}
