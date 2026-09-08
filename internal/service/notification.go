package service

import (
	"encoding/json"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/pagination"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

// NotificationService exposes the in-console notification handlers (§12).
type NotificationService struct {
	uc *biz.NotificationUsecase
}

// NewNotificationService constructs the service.
func NewNotificationService(uc *biz.NotificationUsecase) *NotificationService {
	return &NotificationService{uc: uc}
}

type notificationView struct {
	ID          string          `json:"id"`
	Kind        string          `json:"kind"`
	Severity    string          `json:"severity"`
	Title       json.RawMessage `json:"title"`
	Body        json.RawMessage `json:"body"`
	CTA         json.RawMessage `json:"cta,omitempty"`
	WorkspaceID string          `json:"workspace_id,omitempty"`
	IsRead      bool            `json:"is_read"`
	ReadAt      string          `json:"read_at,omitempty"`
	CreatedAt   string          `json:"created_at"`
}

func toNotificationView(n *biz.Notification) notificationView {
	v := notificationView{
		ID:        idcodec.Encode(idcodec.PrefixNotification, n.ID),
		Kind:      n.Kind,
		Severity:  n.Severity,
		Title:     jsonOrNull(n.Title, "{}"),
		Body:      jsonOrNull(n.Body, "{}"),
		CTA:       jsonOrNull(n.CTA, ""),
		IsRead:    n.IsRead,
		CreatedAt: n.CreatedAt.UTC().Format(time.RFC3339),
	}
	if n.WorkspaceID != 0 {
		v.WorkspaceID = idcodec.Encode(idcodec.PrefixWorkspace, n.WorkspaceID)
	}
	if n.ReadAt != nil {
		v.ReadAt = n.ReadAt.UTC().Format(time.RFC3339)
	}
	return v
}

func jsonOrNull(raw json.RawMessage, fallback string) json.RawMessage {
	if len(raw) == 0 {
		if fallback == "" {
			return nil
		}
		return json.RawMessage(fallback)
	}
	// Treat null as absent for the optional CTA slot.
	if string(raw) == "null" && fallback == "" {
		return nil
	}
	return raw
}

// UnreadCount handles GET /api/v1/notification/unread_count (§12.1).
func (s *NotificationService) UnreadCount(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	n, err := s.uc.UnreadCount(ctx, userID)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]any{"unread": n})
}

// List handles GET /api/v1/notification/list (§12.2).
func (s *NotificationService) List(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	q := ctx.Query()
	filter := q.Get("filter")
	if filter == "" {
		filter = "all"
	}
	page := pagination.Normalize(atoiDefault(q.Get("page"), 1), atoiDefault(q.Get("page_size"), 20))
	items, total, err := s.uc.List(ctx, userID, filter, page.Offset(), page.Limit())
	if err != nil {
		return fail(ctx, err)
	}
	views := make([]notificationView, 0, len(items))
	for _, n := range items {
		views = append(views, toNotificationView(n))
	}
	return success(ctx, pagination.NewPage(views, total, page))
}

type readRequest struct {
	NotificationID string `json:"notification_id"`
}

type adminBroadcastRequest struct {
	BroadcastID  string `json:"broadcast_id"`
	Title        string `json:"title"`
	BodyMarkdown string `json:"body_markdown"`
	ModelSlug    string `json:"model_slug"`
}

// AdminBroadcast handles POST /inner/api/v1/admin/notifications/broadcast.
func (s *NotificationService) AdminBroadcast(ctx transporthttp.Context) error {
	var req adminBroadcastRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	result, err := s.uc.Broadcast(ctx, biz.NotificationBroadcastInput{
		BroadcastID: req.BroadcastID, Title: req.Title, BodyMarkdown: req.BodyMarkdown, ModelSlug: req.ModelSlug,
	})
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]any{"ok": true, "recipients": result.Recipients, "created": result.Created})
}

// Read handles POST /api/v1/notification/read (§12.3).
func (s *NotificationService) Read(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req readRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	nid, derr := idcodec.Decode(idcodec.PrefixNotification, req.NotificationID)
	if derr != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid notification_id"))
	}
	unread, err := s.uc.MarkRead(ctx, userID, nid)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]any{"ok": true, "unread": unread})
}

// ReadAll handles POST /api/v1/notification/read_all (§12.4).
func (s *NotificationService) ReadAll(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	marked, err := s.uc.MarkAllRead(ctx, userID)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]any{"ok": true, "marked": marked})
}
