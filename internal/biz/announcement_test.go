package biz

import (
	"context"
	"testing"
)

type announcementRepoStub struct {
	published *Announcement
}

func (r *announcementRepoStub) Publish(_ context.Context, item *Announcement) (*AnnouncementPublishResult, error) {
	r.published = item
	return &AnnouncementPublishResult{Announcement: item, Recipients: 2, MailRecipients: 1, Created: true}, nil
}
func (*announcementRepoStub) List(context.Context, int, int) ([]*Announcement, int64, error) {
	return nil, 0, nil
}
func (*announcementRepoStub) GetBySlug(context.Context, string) (*Announcement, error) {
	return nil, nil
}
func (*announcementRepoStub) ProcessNextBatch(context.Context, int) (*AnnouncementDeliveryBatchResult, error) {
	return nil, nil
}
func (*announcementRepoStub) RecordDeliveryFailure(context.Context, int64, string, int) error {
	return nil
}

func TestAnnouncementPublishRequiresBothLocales(t *testing.T) {
	repo := &announcementRepoStub{}
	uc := NewAnnouncementUsecase(repo, nil)
	_, err := uc.Publish(context.Background(), &Announcement{
		Slug: "model-launch", Category: "general", Severity: "info",
		Content: AnnouncementContent{
			Title: map[string]string{"zh": "模型上线"}, Summary: map[string]string{"zh": "摘要", "en": "Summary"},
			Body: map[string]string{"zh": "正文", "en": "Body"}, CTALabel: map[string]string{"zh": "查看", "en": "View"},
			EmailSubject: map[string]string{"zh": "上线", "en": "Launch"},
		},
	})
	if err == nil {
		t.Fatal("expected missing English title validation error")
	}
	if repo.published != nil {
		t.Fatal("invalid announcement must not reach repository")
	}
}

func TestAnnouncementPublishNormalizesSlugAndPublishesGeneralContent(t *testing.T) {
	repo := &announcementRepoStub{}
	uc := NewAnnouncementUsecase(repo, nil)
	content := map[string]string{"zh": "中文", "en": "English"}
	result, err := uc.Publish(context.Background(), &Announcement{
		Slug: " Model-Launch ", Category: "general", Severity: "success",
		Content: AnnouncementContent{
			Title: content, Summary: content, Body: content, CTALabel: content, EmailSubject: content,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Recipients != 2 || repo.published.Slug != "model-launch" || repo.published.PublishedAt.IsZero() {
		t.Fatalf("unexpected publish result: %#v", result)
	}
}
