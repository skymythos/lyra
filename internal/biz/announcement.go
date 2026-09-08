package biz

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

var announcementSlugPattern = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)
var ErrAnnouncementSlugConflict = errors.New("announcement slug already exists with different content")

type AnnouncementContent struct {
	Title          map[string]string
	Summary        map[string]string
	Body           map[string]string
	HighlightTitle map[string]string
	HighlightBody  map[string]string
	CTALabel       map[string]string
	EmailSubject   map[string]string
	EmailPreheader map[string]string
}

type Announcement struct {
	ID          int64
	Slug        string
	Category    string
	Severity    string
	ModelSlug   string
	Content     AnnouncementContent
	PublishedAt time.Time
	CreatedAt   time.Time
	UpdatedAt   time.Time
	Delivery    AnnouncementDelivery
}

type AnnouncementDelivery struct {
	Status          string
	TotalRecipients int64
	SiteNotified    int64
	MailQueued      int64
	Skipped         int64
	LastError       string
}

type AnnouncementPublishResult struct {
	Announcement   *Announcement
	Recipients     int
	MailRecipients int
	Created        bool
}

type AnnouncementRepo interface {
	Publish(context.Context, *Announcement) (*AnnouncementPublishResult, error)
	List(context.Context, int, int) ([]*Announcement, int64, error)
	GetBySlug(context.Context, string) (*Announcement, error)
	ProcessNextBatch(context.Context, int) (*AnnouncementDeliveryBatchResult, error)
	RecordDeliveryFailure(context.Context, int64, string, int) error
}

type AnnouncementDeliveryBatchResult struct {
	JobID       int64
	SiteUserIDs []int64
}

type AnnouncementUsecase struct {
	repo    AnnouncementRepo
	catalog *CatalogUsecase
}

func NewAnnouncementUsecase(repo AnnouncementRepo, catalog *CatalogUsecase) *AnnouncementUsecase {
	return &AnnouncementUsecase{repo: repo, catalog: catalog}
}

func (uc *AnnouncementUsecase) Publish(ctx context.Context, announcement *Announcement) (*AnnouncementPublishResult, error) {
	announcement.Slug = strings.TrimSpace(strings.ToLower(announcement.Slug))
	announcement.Category = strings.TrimSpace(announcement.Category)
	announcement.Severity = strings.TrimSpace(announcement.Severity)
	announcement.ModelSlug = strings.TrimSpace(announcement.ModelSlug)
	if !announcementSlugPattern.MatchString(announcement.Slug) {
		return nil, apierr.New(apierr.ValidationFailed, "announcement slug is invalid")
	}
	switch announcement.Category {
	case "general", "model_launch", "maintenance", "billing":
	default:
		return nil, apierr.New(apierr.ValidationFailed, "announcement category is invalid")
	}
	switch announcement.Severity {
	case "info", "success", "warn", "danger":
	default:
		return nil, apierr.New(apierr.ValidationFailed, "announcement severity is invalid")
	}
	for _, field := range []map[string]string{
		announcement.Content.Title, announcement.Content.Summary, announcement.Content.Body,
		announcement.Content.CTALabel, announcement.Content.EmailSubject,
	} {
		if strings.TrimSpace(field["zh"]) == "" || strings.TrimSpace(field["en"]) == "" {
			return nil, apierr.New(apierr.ValidationFailed, "announcement requires zh and en content")
		}
	}
	if announcement.Category == "model_launch" {
		if announcement.ModelSlug == "" {
			return nil, apierr.New(apierr.ValidationFailed, "model_launch requires model_slug")
		}
		if uc.catalog == nil {
			return nil, apierr.New(apierr.InternalError, "model catalog is unavailable")
		}
		model, err := uc.catalog.Get(ctx, announcement.ModelSlug)
		if err != nil {
			return nil, err
		}
		if model == nil || model.Status != "live" {
			return nil, apierr.New(apierr.ValidationFailed, "announcement model is not live")
		}
		announcement.ModelSlug = model.Slug
	} else {
		announcement.ModelSlug = ""
	}
	if announcement.PublishedAt.IsZero() {
		announcement.PublishedAt = time.Now().UTC()
	}
	result, err := uc.repo.Publish(ctx, announcement)
	if err != nil {
		if errors.Is(err, ErrAnnouncementSlugConflict) {
			return nil, apierr.New(apierr.ValidationFailed, "announcement slug already exists with different content")
		}
		return nil, err
	}
	return result, nil
}

func (uc *AnnouncementUsecase) List(ctx context.Context, offset, limit int) ([]*Announcement, int64, error) {
	return uc.repo.List(ctx, offset, limit)
}

func (uc *AnnouncementUsecase) Get(ctx context.Context, slug string) (*Announcement, error) {
	slug = strings.TrimSpace(strings.ToLower(slug))
	if !announcementSlugPattern.MatchString(slug) {
		return nil, apierr.New(apierr.ValidationFailed, "announcement slug is invalid")
	}
	return uc.repo.GetBySlug(ctx, slug)
}

type AnnouncementDeliveryWorker struct {
	repo        AnnouncementRepo
	cache       NotificationCache
	log         *log.Helper
	batchSize   int
	maxAttempts int
	interval    time.Duration
	stop        chan struct{}
	done        chan struct{}
	stopOnce    sync.Once
}

func NewAnnouncementDeliveryWorker(repo AnnouncementRepo, cache NotificationCache, logger log.Logger) *AnnouncementDeliveryWorker {
	return &AnnouncementDeliveryWorker{
		repo: repo, cache: cache, log: log.NewHelper(logger),
		batchSize: 100, maxAttempts: 6, interval: 2 * time.Second,
		stop: make(chan struct{}), done: make(chan struct{}),
	}
}

func (w *AnnouncementDeliveryWorker) Start(context.Context) error {
	go w.loop()
	return nil
}

func (w *AnnouncementDeliveryWorker) Stop(ctx context.Context) error {
	w.stopOnce.Do(func() { close(w.stop) })
	select {
	case <-w.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (w *AnnouncementDeliveryWorker) loop() {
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

func (w *AnnouncementDeliveryWorker) runOnce(ctx context.Context) {
	for {
		result, err := w.repo.ProcessNextBatch(ctx, w.batchSize)
		if err != nil {
			if result != nil && result.JobID != 0 {
				if recordErr := w.repo.RecordDeliveryFailure(ctx, result.JobID, err.Error(), w.maxAttempts); recordErr != nil {
					w.log.Errorw("msg", "announcement_delivery_failure_record", "job_id", result.JobID, "err", recordErr)
				}
			}
			w.log.Errorw("msg", "announcement_delivery_batch", "err", err)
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
