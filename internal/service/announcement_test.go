package service

import (
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
)

func TestAnnouncementViewSeparatesPublicContentFromAdminDelivery(t *testing.T) {
	localized := map[string]string{"zh": "中文", "en": "English"}
	item := &biz.Announcement{
		ID: 1, Slug: "product-update", Category: "general", Severity: "info",
		Content: biz.AnnouncementContent{
			Title: localized, Summary: localized, Body: localized, CTALabel: localized,
			EmailSubject: localized, EmailPreheader: localized,
		},
		PublishedAt: time.Now().UTC(),
		Delivery: biz.AnnouncementDelivery{
			Status: "running", TotalRecipients: 10, SiteNotified: 5, MailQueued: 4,
		},
	}
	public := toAnnouncementView(item, false)
	if public.Delivery != nil || public.Content.EmailSubject != nil || public.Content.EmailPreheader != nil {
		t.Fatalf("public view leaked admin delivery fields: %#v", public)
	}
	admin := toAnnouncementView(item, true)
	if admin.Delivery == nil || admin.Delivery.SiteNotified != 5 || admin.Content.EmailSubject["en"] != "English" {
		t.Fatalf("admin view missing delivery fields: %#v", admin)
	}
}
