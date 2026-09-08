package biz

import (
	"context"
	"sync"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

const (
	LegalNotificationQueued    = "queued"
	LegalNotificationRunning   = "running"
	LegalNotificationCompleted = "completed"
	LegalNotificationFailed    = "failed"
)

// LegalNotificationJob is the durable parent plan for one published legal
// revision. Mail delivery terminal state remains owned by tclaw-admin and is
// aggregated there through recipient OutboxID values.
type LegalNotificationJob struct {
	ID                    int64
	LegalRevision         int64
	OutboxID              int64
	Status                string
	CursorUserID          int64
	AudienceSnapshottedAt *time.Time
	TotalRecipients       int64
	SiteNotified          int64
	MailQueued            int64
	Skipped               int64
	LastError             string
	StartedAt             *time.Time
	CompletedAt           *time.Time
	CreatedAt             time.Time
	UpdatedAt             time.Time
}

type LegalNotificationBatchResult struct {
	JobID       int64
	Completed   bool
	SiteUserIDs []int64
}

type LegalNotificationRepo interface {
	// ProcessNextBatch atomically locks one pending parent, advances its
	// frozen-audience user cursor, writes deduplicated site/mail recipients
	// and, on the final batch, marks the parent planning outbox processed.
	ProcessNextBatch(context.Context, int) (*LegalNotificationBatchResult, error)
	RecordFailure(context.Context, int64, string, int) error
	List(context.Context, int, int) ([]*LegalNotificationJob, int64, error)
	Get(context.Context, int64) (*LegalNotificationJob, error)
}

type LegalNotificationUsecase struct{ repo LegalNotificationRepo }

func NewLegalNotificationUsecase(repo LegalNotificationRepo) *LegalNotificationUsecase {
	return &LegalNotificationUsecase{repo: repo}
}

func (uc *LegalNotificationUsecase) List(ctx context.Context, offset, limit int) ([]*LegalNotificationJob, int64, error) {
	return uc.repo.List(ctx, offset, limit)
}

func (uc *LegalNotificationUsecase) Get(ctx context.Context, id int64) (*LegalNotificationJob, error) {
	return uc.repo.Get(ctx, id)
}

type LegalNotificationWorker struct {
	repo        LegalNotificationRepo
	cache       NotificationCache
	log         *log.Helper
	batchSize   int
	maxAttempts int
	interval    time.Duration
	stop        chan struct{}
	done        chan struct{}
	stopOnce    sync.Once
}

func NewLegalNotificationWorker(repo LegalNotificationRepo, cache NotificationCache, logger log.Logger) *LegalNotificationWorker {
	return &LegalNotificationWorker{
		repo: repo, cache: cache, log: log.NewHelper(logger),
		batchSize: 100, maxAttempts: 6, interval: 2 * time.Second,
		stop: make(chan struct{}), done: make(chan struct{}),
	}
}

func (w *LegalNotificationWorker) Start(context.Context) error {
	go w.loop()
	return nil
}

func (w *LegalNotificationWorker) Stop(ctx context.Context) error {
	w.stopOnce.Do(func() { close(w.stop) })
	select {
	case <-w.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (w *LegalNotificationWorker) loop() {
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

func (w *LegalNotificationWorker) runOnce(ctx context.Context) {
	for {
		result, err := w.repo.ProcessNextBatch(ctx, w.batchSize)
		if err != nil {
			if result != nil && result.JobID != 0 {
				if recordErr := w.repo.RecordFailure(ctx, result.JobID, err.Error(), w.maxAttempts); recordErr != nil {
					w.log.Errorw("msg", "legal_notification_plan_failure_record", "job_id", result.JobID, "err", recordErr)
				}
			}
			w.log.Errorw("msg", "legal_notification_plan_batch", "err", err)
			return
		}
		if result == nil {
			return
		}
		if w.cache != nil {
			for _, userID := range result.SiteUserIDs {
				w.cache.Invalidate(ctx, userID)
			}
		}
	}
}
