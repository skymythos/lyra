//go:build integration

package data

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/configcrypt"
)

func TestAnnouncementFanoutSnapshotsAudienceAndTracksProgress(t *testing.T) {
	db := newLegalBroadcastIntegrationDB(t)
	mustExecLegalBroadcast(t, db, `
INSERT INTO users (id, email, status, locale) VALUES
  (1, 'Same@Example.com', 'active', 'zh-CN'),
  (2, 'same@example.com', 'active', 'en-US'),
  (3, '', 'active', 'en-US'),
  (4, 'disabled@example.com', 'disabled', 'en-US')`)
	repo := &announcementRepo{
		data:  &Data{primary: db},
		crypt: configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"),
	}
	content := map[string]string{"zh": "中文", "en": "English"}
	published, err := repo.Publish(context.Background(), &biz.Announcement{
		Slug: "integration-announcement", Category: "general", Severity: "info",
		Content: biz.AnnouncementContent{
			Title: content, Summary: content, Body: content, CTALabel: content, EmailSubject: content,
		},
		PublishedAt: time.Now().UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !published.Created || published.Recipients != 0 || published.Announcement.Delivery.Status != "queued" {
		t.Fatalf("publish result = %#v", published)
	}
	retry, err := repo.Publish(context.Background(), &biz.Announcement{
		Slug: "integration-announcement", Category: "general", Severity: "info",
		Content: biz.AnnouncementContent{
			Title: content, Summary: content, Body: content, CTALabel: content, EmailSubject: content,
		},
		PublishedAt: time.Now().UTC(),
	})
	if err != nil || retry.Created {
		t.Fatalf("idempotent retry = %#v, err = %v", retry, err)
	}
	_, err = repo.Publish(context.Background(), &biz.Announcement{
		Slug: "integration-announcement", Category: "general", Severity: "danger",
		Content: biz.AnnouncementContent{
			Title: content, Summary: content, Body: content, CTALabel: content, EmailSubject: content,
		},
		PublishedAt: time.Now().UTC(),
	})
	if !errors.Is(err, biz.ErrAnnouncementSlugConflict) {
		t.Fatalf("changed duplicate error = %v", err)
	}
	snapshot, err := repo.ProcessNextBatch(context.Background(), 2)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot == nil || len(snapshot.SiteUserIDs) != 0 {
		t.Fatalf("snapshot result = %#v", snapshot)
	}
	mustExecLegalBroadcast(t, db, `UPDATE users SET email = 'changed@example.com' WHERE id = 1`)
	mustExecLegalBroadcast(t, db, `INSERT INTO users (id, email, status, locale) VALUES (5, 'late@example.com', 'active', 'en-US')`)

	first, err := repo.ProcessNextBatch(context.Background(), 2)
	if err != nil {
		t.Fatal(err)
	}
	second, err := repo.ProcessNextBatch(context.Background(), 2)
	if err != nil {
		t.Fatal(err)
	}
	if first == nil || second == nil || len(first.SiteUserIDs)+len(second.SiteUserIDs) != 3 {
		t.Fatalf("delivery results = %#v / %#v", first, second)
	}

	item, err := repo.GetBySlug(context.Background(), "integration-announcement")
	if err != nil {
		t.Fatal(err)
	}
	if item.Delivery.Status != "completed" || item.Delivery.TotalRecipients != 3 ||
		item.Delivery.SiteNotified != 3 || item.Delivery.MailQueued != 1 || item.Delivery.Skipped != 2 {
		t.Fatalf("delivery progress = %#v", item.Delivery)
	}
	var late, changed int64
	if err := db.Model(&announcementRecipientRow{}).Where("user_id = 5").Count(&late).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&announcementRecipientRow{}).Where("email = 'changed@example.com'").Count(&changed).Error; err != nil {
		t.Fatal(err)
	}
	if late != 0 || changed != 0 {
		t.Fatalf("audience was not frozen: late=%d changed=%d", late, changed)
	}
}
