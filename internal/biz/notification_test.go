package biz

import (
	"context"
	"encoding/json"
	"io"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

type notificationRepoStub struct {
	broadcastID          string
	template             *Notification
	external             *OutboxEvent
	userIDs              []int64
	created              bool
	createdNotifications []*Notification
}

type notificationCatalogRepoStub struct {
	models map[string]*CatalogModel
}

func (r *notificationCatalogRepoStub) List(context.Context, ModelFilter) ([]*CatalogModel, error) {
	return nil, nil
}
func (r *notificationCatalogRepoStub) Get(_ context.Context, slug string) (*CatalogModel, error) {
	return r.models[slug], nil
}
func (r *notificationCatalogRepoStub) Top(context.Context, string, int) ([]*CatalogModel, error) {
	return nil, nil
}

func notificationCatalog(models ...*CatalogModel) *CatalogUsecase {
	bySlug := make(map[string]*CatalogModel, len(models))
	for _, model := range models {
		bySlug[model.Slug] = model
	}
	return NewCatalogUsecase(&notificationCatalogRepoStub{models: bySlug}, nil, log.NewStdLogger(io.Discard))
}

func TestBroadcastModelAnnouncementTargetsModelDetail(t *testing.T) {
	repo := &notificationRepoStub{userIDs: []int64{10}, created: true}
	uc := NewNotificationUsecase(repo, nil, notificationCatalog(&CatalogModel{Slug: "gpt-5.1-mini", Status: "live"}), log.NewStdLogger(io.Discard))
	_, err := uc.Broadcast(context.Background(), NotificationBroadcastInput{
		BroadcastID: "model-live-gpt", Title: "GPT 上线", ModelSlug: "gpt-5.1-mini",
	})
	if err != nil {
		t.Fatal(err)
	}
	var cta struct {
		Href  string            `json:"href"`
		Label map[string]string `json:"label"`
	}
	if err := json.Unmarshal(repo.template.CTA, &cta); err != nil {
		t.Fatal(err)
	}
	if cta.Href != "/models/gpt-5.1-mini" || cta.Label["zh"] != "查看模型" || cta.Label["en"] != "View model" {
		t.Fatalf("cta = %+v", cta)
	}
}

func TestBroadcastModelAnnouncementRejectsUnknownOrNonLiveModel(t *testing.T) {
	uc := NewNotificationUsecase(&notificationRepoStub{}, nil, notificationCatalog(&CatalogModel{Slug: "retired-model", Status: "deprecated"}), log.NewStdLogger(io.Discard))
	for _, slug := range []string{"..", "missing-model", "retired-model"} {
		if _, err := uc.Broadcast(context.Background(), NotificationBroadcastInput{
			BroadcastID: "model-live-" + slug, Title: "Model online", ModelSlug: slug,
		}); err == nil {
			t.Fatalf("Broadcast model_slug=%q must fail", slug)
		}
	}
}

func (*notificationRepoStub) List(context.Context, int64, bool, int, int) ([]*Notification, int64, error) {
	return nil, 0, nil
}
func (*notificationRepoStub) Get(context.Context, int64, int64) (*Notification, error) {
	return nil, nil
}
func (*notificationRepoStub) CountUnread(context.Context, int64) (int64, error)     { return 0, nil }
func (*notificationRepoStub) MarkRead(context.Context, int64, int64) (int64, error) { return 0, nil }
func (*notificationRepoStub) MarkAllRead(context.Context, int64) (int64, error)     { return 0, nil }
func (r *notificationRepoStub) Create(_ context.Context, n *Notification) error {
	r.createdNotifications = append(r.createdNotifications, n)
	return nil
}
func (r *notificationRepoStub) CreateDebounced(_ context.Context, n *Notification, _ time.Time) (bool, error) {
	r.createdNotifications = append(r.createdNotifications, n)
	return true, nil
}
func (*notificationRepoStub) RecentByKind(context.Context, int64, int64, string, time.Time) (bool, error) {
	return false, nil
}

func (r *notificationRepoStub) Broadcast(_ context.Context, broadcastID string, template *Notification, external *OutboxEvent) ([]int64, bool, error) {
	r.broadcastID, r.template, r.external = broadcastID, template, external
	return r.userIDs, r.created, nil
}

func TestBroadcastPublishesOneSiteNotificationPerActiveUserAndOneExternalEvent(t *testing.T) {
	repo := &notificationRepoStub{userIDs: []int64{10, 20}, created: true}
	uc := NewNotificationUsecase(repo, nil, nil, log.NewStdLogger(io.Discard))
	result, err := uc.Broadcast(context.Background(), NotificationBroadcastInput{
		BroadcastID: "broadcast_abc", Title: "系统维护", BodyMarkdown: "今晚 23:00 开始。",
	})
	if err != nil {
		t.Fatalf("Broadcast error = %v", err)
	}
	if result.Recipients != 2 || !result.Created {
		t.Fatalf("result = %+v", result)
	}
	if repo.template.Kind != "system_announcement" || repo.template.Severity != "info" || repo.template.WorkspaceID != 0 {
		t.Fatalf("template = %+v", repo.template)
	}
	if repo.external == nil || repo.external.Aggregate != "notification.external" || repo.external.Event != NotifyKindSystemAnnouncement || repo.external.AggregateID != "broadcast_abc" {
		t.Fatalf("external event = %+v", repo.external)
	}
}

func TestBroadcastRejectsMissingStableIDOrTitle(t *testing.T) {
	uc := NewNotificationUsecase(&notificationRepoStub{}, nil, nil, log.NewStdLogger(io.Discard))
	for _, input := range []NotificationBroadcastInput{{Title: "x"}, {BroadcastID: "broadcast_abc"}} {
		if _, err := uc.Broadcast(context.Background(), input); err == nil {
			t.Fatalf("Broadcast(%+v) must fail", input)
		}
	}
}
