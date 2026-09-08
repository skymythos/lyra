package biz

import (
	"context"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

// MemberDefaultAPIKeyBackfillWorker repairs historical active memberships
// before the API-key cache hydrate pass runs.
type MemberDefaultAPIKeyBackfillWorker struct {
	repo WorkspaceRepo
	log  *log.Helper
	done chan struct{}
}

func NewMemberDefaultAPIKeyBackfillWorker(repo WorkspaceRepo, logger log.Logger) *MemberDefaultAPIKeyBackfillWorker {
	return &MemberDefaultAPIKeyBackfillWorker{repo: repo, log: log.NewHelper(logger), done: make(chan struct{})}
}

func (w *MemberDefaultAPIKeyBackfillWorker) Start(parent context.Context) error {
	defer close(w.done)
	ctx, cancel := context.WithTimeout(parent, 5*time.Minute)
	defer cancel()
	n, err := w.repo.BackfillMemberDefaultAPIKeys(ctx)
	if err != nil {
		w.log.Errorw("msg", "member_default_apikey_backfill failed", "err", err, "created", n)
		return err
	}
	w.log.Infow("msg", "member_default_apikey_backfill complete", "created", n)
	return nil
}

func (w *MemberDefaultAPIKeyBackfillWorker) Stop(ctx context.Context) error {
	select {
	case <-w.done:
	case <-ctx.Done():
	}
	return nil
}
