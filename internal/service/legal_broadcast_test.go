package service

import (
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
)

func TestLegalNotificationJobViewExposesStaticPlanningCounts(t *testing.T) {
	now := time.Date(2026, 7, 24, 1, 2, 3, 0, time.UTC)
	view := toLegalNotificationJobView(&biz.LegalNotificationJob{
		ID: 42, LegalRevision: 7, Status: biz.LegalNotificationCompleted,
		TotalRecipients: 10, SiteNotified: 12, MailQueued: 10, Skipped: 2,
		CreatedAt: now, UpdatedAt: now,
	})
	if view.ID != "lnb_16" || view.LegalRevision != 7 || view.TotalRecipients != 10 ||
		view.SiteNotified != 12 || view.Queued != 10 || view.Skipped != 2 {
		t.Fatalf("view = %#v", view)
	}
}
