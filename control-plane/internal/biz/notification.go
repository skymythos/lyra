package biz

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

// Notification is the biz view of a notifications row (§12).
type Notification struct {
	ID          int64
	UserID      int64
	WorkspaceID int64  // 0 for system-level notifications
	SourceRef   string // stable producer id for idempotent broadcasts
	Kind        string
	Severity    string
	Title       json.RawMessage
	Body        json.RawMessage
	CTA         json.RawMessage
	IsRead      bool
	ReadAt      *time.Time
	CreatedAt   time.Time
}

// NotificationRepo persists user notifications (§12).
type NotificationRepo interface {
	List(ctx context.Context, userID int64, unreadOnly bool, offset, limit int) ([]*Notification, int64, error)
	Get(ctx context.Context, userID, notificationID int64) (*Notification, error)
	CountUnread(ctx context.Context, userID int64) (int64, error)
	MarkRead(ctx context.Context, userID, notificationID int64) (int64, error)
	MarkAllRead(ctx context.Context, userID int64) (int64, error)
	Create(ctx context.Context, n *Notification) error
	// CreateDebounced serializes the recent check and insert for one
	// (user, Workspace, kind), making worker debounce safe across replicas.
	CreateDebounced(ctx context.Context, n *Notification, since time.Time) (bool, error)
	// Broadcast atomically fans a system notification out to active users and
	// appends the matching external-channel event. broadcastID is idempotent.
	Broadcast(ctx context.Context, broadcastID string, template *Notification, external *OutboxEvent) (userIDs []int64, created bool, err error)
	// RecentByKind reports whether a notification of `kind` was already
	// created for (userID, workspaceID) since `since`. Used by worker-side
	// debounce to avoid re-notifying every tick.
	RecentByKind(ctx context.Context, userID, workspaceID int64, kind string, since time.Time) (bool, error)
}

type NotificationBroadcastInput struct {
	BroadcastID  string
	Title        string
	BodyMarkdown string
	ModelSlug    string
}

type NotificationBroadcastResult struct {
	Recipients int
	Created    bool
}

// NotificationCache is an optional Redis-backed unread counter (§12 bell).
type NotificationCache interface {
	GetUnread(ctx context.Context, userID int64) (count int64, ok bool, generation int64)
	SetUnread(ctx context.Context, userID int64, count, expectedGeneration int64) bool
	Invalidate(ctx context.Context, userID int64)
}

// NotificationUsecase serves the in-console notification surface (§12).
type NotificationUsecase struct {
	repo    NotificationRepo
	cache   NotificationCache
	catalog *CatalogUsecase
	log     *log.Helper
}

// NewNotificationUsecase constructs the usecase.
func NewNotificationUsecase(repo NotificationRepo, cache NotificationCache, catalog *CatalogUsecase, logger log.Logger) *NotificationUsecase {
	return &NotificationUsecase{repo: repo, cache: cache, catalog: catalog, log: log.NewHelper(logger)}
}

// UnreadCount handles §12.1 (bell counter). Prefers the Redis cache; on miss
// counts in the DB and repopulates.
func (uc *NotificationUsecase) UnreadCount(ctx context.Context, userID int64) (int64, error) {
	var cacheGeneration int64
	if uc.cache != nil {
		if n, ok, generation := uc.cache.GetUnread(ctx, userID); ok {
			return n, nil
		} else {
			cacheGeneration = generation
		}
	}
	n, err := uc.repo.CountUnread(ctx, userID)
	if err != nil {
		return 0, err
	}
	if uc.cache != nil {
		uc.cache.SetUnread(ctx, userID, n, cacheGeneration)
	}
	return n, nil
}

// List returns paginated notifications (§12.2).
func (uc *NotificationUsecase) List(ctx context.Context, userID int64, filter string, offset, limit int) ([]*Notification, int64, error) {
	return uc.repo.List(ctx, userID, filter == "unread", offset, limit)
}

// MarkRead flips a single notification to read and returns the new unread count (§12.3).
func (uc *NotificationUsecase) MarkRead(ctx context.Context, userID, notificationID int64) (int64, error) {
	n, err := uc.repo.Get(ctx, userID, notificationID)
	if err != nil {
		return 0, err
	}
	if n == nil {
		return 0, apierr.New(apierr.NotificationNotFound, "notification not found")
	}
	if _, err := uc.repo.MarkRead(ctx, userID, notificationID); err != nil {
		return 0, err
	}
	if uc.cache != nil {
		uc.cache.Invalidate(ctx, userID)
	}
	return uc.repo.CountUnread(ctx, userID)
}

// MarkAllRead flips every notification to read and returns the count of
// rows affected (§12.4).
func (uc *NotificationUsecase) MarkAllRead(ctx context.Context, userID int64) (int64, error) {
	marked, err := uc.repo.MarkAllRead(ctx, userID)
	if err != nil {
		return 0, err
	}
	if uc.cache != nil {
		uc.cache.Invalidate(ctx, userID)
	}
	return marked, nil
}

// Publish inserts a new notification and invalidates the bell counter (used
// by future workers: low_balance / subscription_expiring / etc.).
func (uc *NotificationUsecase) Publish(ctx context.Context, n *Notification) error {
	if n.ID == 0 {
		n.ID = newID()
	}
	if n.CreatedAt.IsZero() {
		n.CreatedAt = time.Now()
	}
	if err := uc.repo.Create(ctx, n); err != nil {
		return err
	}
	if uc.cache != nil {
		uc.cache.Invalidate(ctx, n.UserID)
	}
	return nil
}

// PublishDebounced atomically creates a worker notification only when no
// matching row exists since the supplied boundary.
func (uc *NotificationUsecase) PublishDebounced(ctx context.Context, n *Notification, since time.Time) (bool, error) {
	if n.ID == 0 {
		n.ID = newID()
	}
	if n.CreatedAt.IsZero() {
		n.CreatedAt = time.Now()
	}
	created, err := uc.repo.CreateDebounced(ctx, n, since)
	if err != nil {
		return false, err
	}
	if created && uc.cache != nil {
		uc.cache.Invalidate(ctx, n.UserID)
	}
	return created, nil
}

// Broadcast creates one system_announcement per active user and exactly one
// external notification event. The repository owns atomicity and idempotency.
func (uc *NotificationUsecase) Broadcast(ctx context.Context, in NotificationBroadcastInput) (NotificationBroadcastResult, error) {
	in.BroadcastID = strings.TrimSpace(in.BroadcastID)
	in.Title = strings.TrimSpace(in.Title)
	in.BodyMarkdown = strings.TrimSpace(in.BodyMarkdown)
	in.ModelSlug = strings.TrimSpace(in.ModelSlug)
	if in.BroadcastID == "" {
		return NotificationBroadcastResult{}, apierr.New(apierr.ValidationFailed, "broadcast_id is required")
	}
	if in.Title == "" {
		return NotificationBroadcastResult{}, apierr.New(apierr.ValidationFailed, "title is required")
	}
	title, _ := json.Marshal(map[string]string{"zh": in.Title, "en": in.Title})
	body, _ := json.Marshal(map[string]string{"zh": in.BodyMarkdown, "en": in.BodyMarkdown})
	template := &Notification{Kind: "system_announcement", Severity: "info", Title: title, Body: body}
	if in.ModelSlug != "" {
		if uc.catalog == nil {
			return NotificationBroadcastResult{}, apierr.New(apierr.InternalError, "model catalog is unavailable")
		}
		model, err := uc.catalog.Get(ctx, in.ModelSlug)
		if err != nil {
			return NotificationBroadcastResult{}, err
		}
		if model.Status != "live" {
			return NotificationBroadcastResult{}, apierr.New(apierr.ValidationFailed, "model is not live")
		}
		in.ModelSlug = model.Slug
		template.CTA, _ = json.Marshal(map[string]any{
			"href":  "/models/" + url.PathEscape(in.ModelSlug),
			"label": map[string]string{"zh": "查看模型", "en": "View model"},
		})
	}
	external, err := buildExternalNotificationEvent(NotifyKindSystemAnnouncement, in.BroadcastID, in.Title, in.BodyMarkdown)
	if err != nil {
		return NotificationBroadcastResult{}, err
	}
	userIDs, created, err := uc.repo.Broadcast(ctx, in.BroadcastID, template, external)
	if err != nil {
		return NotificationBroadcastResult{}, err
	}
	if created && uc.cache != nil {
		for _, userID := range userIDs {
			uc.cache.Invalidate(ctx, userID)
		}
	}
	return NotificationBroadcastResult{Recipients: len(userIDs), Created: created}, nil
}
