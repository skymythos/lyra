//go:build integration

package data

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/configcrypt"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestLegalNotificationFanoutUsesFrozenAudienceAndDeduplicatesNormalizedEmail(t *testing.T) {
	db := newLegalBroadcastIntegrationDB(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	dueAt := now.Add(-time.Second)
	mustExecLegalBroadcast(t, db,
		`INSERT INTO legal_document_revisions (revision, documents, published_at) VALUES (1, '[]', ?)`, now)
	mustExecLegalBroadcast(t, db, `
INSERT INTO event_outbox (id, aggregate, aggregate_id, event, payload, next_attempt_at, created_at)
VALUES (500, 'legal.notification.plan', '1', 'legal.documents_updated', '{}', ?, ?)`, dueAt, now)
	mustExecLegalBroadcast(t, db, `
INSERT INTO legal_notification_jobs
  (id, legal_revision, outbox_id, status, created_at, updated_at)
VALUES (100, 1, 500, 'queued', ?, ?)`, now, now)
	mustExecLegalBroadcast(t, db, `
INSERT INTO users (id, email, status, locale) VALUES
  (1, 'Same@Example.com', 'active', 'zh-CN'),
  (2, 'same@example.com', 'active', 'en-US'),
  (3, 'old-admin@example.com', 'active', 'en-US')`)
	mustExecLegalBroadcast(t, db, `
INSERT INTO workspaces (id, type, owner_user_id) VALUES
  (10, 'personal', 1),
  (11, 'personal', 2),
  (12, 'enterprise', 1)`)
	mustExecLegalBroadcast(t, db, `
INSERT INTO workspace_members (id, workspace_id, user_id, role, status)
VALUES (20, 12, 3, 'admin', 'active')`)

	repo := &legalNotificationRepo{
		data:  &Data{primary: db},
		crypt: configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"),
	}
	var pending int64
	if err := db.Raw(`
SELECT count(*)
FROM legal_notification_jobs AS job
JOIN event_outbox AS plan ON plan.id = job.outbox_id
WHERE job.status IN ('queued','running')
  AND plan.processed_at IS NULL
  AND plan.next_attempt_at <= now()`).Scan(&pending).Error; err != nil {
		t.Fatal(err)
	}
	if pending != 1 {
		t.Fatalf("pending planning jobs = %d, want 1", pending)
	}
	result, err := repo.ProcessNextBatch(context.Background(), 100)
	if err != nil {
		t.Fatal(err)
	}
	if result == nil || result.Completed || len(result.SiteUserIDs) != 0 {
		t.Fatalf("snapshot batch result = %#v", result)
	}

	// Mutations after the durable snapshot must not alter this campaign.
	mustExecLegalBroadcast(t, db, `UPDATE users SET email = 'new-admin@example.com' WHERE id = 3`)
	mustExecLegalBroadcast(t, db, `UPDATE workspace_members SET role = 'member' WHERE id = 20`)
	mustExecLegalBroadcast(t, db, `DELETE FROM users WHERE id = 3`)
	mustExecLegalBroadcast(t, db, `
INSERT INTO users (id, email, status, locale) VALUES (4, 'late-admin@example.com', 'active', 'zh-CN')`)
	mustExecLegalBroadcast(t, db, `
INSERT INTO workspace_members (id, workspace_id, user_id, role, status)
VALUES (21, 12, 4, 'admin', 'active')`)

	result, err = repo.ProcessNextBatch(context.Background(), 100)
	if err != nil {
		t.Fatal(err)
	}
	if result == nil || !result.Completed || len(result.SiteUserIDs) != 2 {
		t.Fatalf("batch result = %#v", result)
	}

	var job legalNotificationJobRow
	if err := db.First(&job, "id = 100").Error; err != nil {
		t.Fatal(err)
	}
	if job.SiteNotified != 2 || job.TotalRecipients != 2 || job.MailQueued != 2 || job.Skipped != 1 {
		t.Fatalf("job counts = site:%d total:%d queued:%d skipped:%d", job.SiteNotified, job.TotalRecipients, job.MailQueued, job.Skipped)
	}
	var siteCount, recipientCount, audienceCount int64
	if err := db.Model(&Notification{}).Count(&siteCount).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&legalNotificationRecipientRow{}).Count(&recipientCount).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&legalNotificationAudienceRow{}).Count(&audienceCount).Error; err != nil {
		t.Fatal(err)
	}
	if siteCount != 2 || recipientCount != 2 || audienceCount != 3 {
		t.Fatalf("rows = notifications:%d recipients:%d audience:%d", siteCount, recipientCount, audienceCount)
	}
	var frozenRecipient legalNotificationRecipientRow
	if err := db.Where("job_id = ? AND user_id = ?", 100, 3).First(&frozenRecipient).Error; err != nil {
		t.Fatal(err)
	}
	if frozenRecipient.Email != "old-admin@example.com" {
		t.Fatalf("frozen recipient email = %q, want old-admin@example.com", frozenRecipient.Email)
	}
	var lateRecipientCount int64
	if err := db.Model(&legalNotificationRecipientRow{}).
		Where("email_normalized = ?", "late-admin@example.com").Count(&lateRecipientCount).Error; err != nil {
		t.Fatal(err)
	}
	if lateRecipientCount != 0 {
		t.Fatalf("late recipient rows = %d, want 0", lateRecipientCount)
	}
	var mail EventOutbox
	if err := db.Where("aggregate = ?", mailDeliveryAggregate).First(&mail).Error; err != nil {
		t.Fatal(err)
	}
	var payload mailDeliveryPayload
	if err := json.Unmarshal(mail.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.ExpiresAt == nil || payload.ExpiresAt.Before(time.Now().UTC().Add(89*24*time.Hour)) {
		t.Fatalf("mail expires_at = %v, want future planning window", payload.ExpiresAt)
	}
}

func TestEnsureLegalNotificationIntentIsIdempotentByRevision(t *testing.T) {
	db := newLegalBroadcastIntegrationDB(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	mustExecLegalBroadcast(t, db,
		`INSERT INTO legal_document_revisions (revision, documents, published_at) VALUES (7, '[]', ?)`, now)
	data := &Data{primary: db}
	repo := &legalDocumentRepo{data: data, db: db}
	snapshot := &biz.LegalDocumentSnapshot{Revision: 7, PublishedAt: now}
	if err := repo.EnsureNotificationIntent(context.Background(), snapshot); err != nil {
		t.Fatal(err)
	}
	if err := repo.EnsureNotificationIntent(context.Background(), snapshot); err != nil {
		t.Fatal(err)
	}
	var jobs, plans int64
	if err := db.Model(&legalNotificationJobRow{}).Where("legal_revision = 7").Count(&jobs).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&EventOutbox{}).Where("aggregate = ? AND aggregate_id = ?", legalNotificationPlanAggregate, "7").Count(&plans).Error; err != nil {
		t.Fatal(err)
	}
	if jobs != 1 || plans != 1 {
		t.Fatalf("idempotent rows = jobs:%d plans:%d", jobs, plans)
	}
}

func TestLegalNotificationPlannerFailureBacksOffAndEventuallyFails(t *testing.T) {
	db := newLegalBroadcastIntegrationDB(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	mustExecLegalBroadcast(t, db,
		`INSERT INTO legal_document_revisions (revision, documents, published_at) VALUES (9, '[]', ?)`, now)
	mustExecLegalBroadcast(t, db, `
INSERT INTO event_outbox (id, aggregate, aggregate_id, event, payload, next_attempt_at, created_at)
VALUES (900, 'legal.notification.plan', '9', 'legal.documents_updated', '{}', ?, ?)`, now, now)
	mustExecLegalBroadcast(t, db, `
INSERT INTO legal_notification_jobs
  (id, legal_revision, outbox_id, status, created_at, updated_at)
VALUES (901, 9, 900, 'running', ?, ?)`, now, now)
	repo := &legalNotificationRepo{data: &Data{primary: db}}

	for attempt := 1; attempt <= 6; attempt++ {
		if err := repo.RecordFailure(context.Background(), 901, "temporary planner failure", 6); err != nil {
			t.Fatal(err)
		}
		var plan EventOutbox
		if err := db.First(&plan, "id = 900").Error; err != nil {
			t.Fatal(err)
		}
		if plan.Attempt != attempt {
			t.Fatalf("attempt = %d, want %d", plan.Attempt, attempt)
		}
		if attempt < 6 && (plan.ProcessedAt != nil || !plan.NextAttemptAt.After(time.Now().UTC())) {
			t.Fatalf("attempt %d was not recoverably backed off: %#v", attempt, plan)
		}
	}
	var job legalNotificationJobRow
	if err := db.First(&job, "id = 901").Error; err != nil {
		t.Fatal(err)
	}
	if job.Status != biz.LegalNotificationFailed || job.LastError == "" || job.CompletedAt == nil {
		t.Fatalf("terminal planner job = %#v", job)
	}
}

func newLegalBroadcastIntegrationDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("PLATFORM_INTEGRATION_TEST_DSN")
	if dsn == "" {
		t.Skip("PLATFORM_INTEGRATION_TEST_DSN is not set")
	}
	root, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	suffix := make([]byte, 6)
	if _, err := rand.Read(suffix); err != nil {
		t.Fatal(err)
	}
	schema := "legal_broadcast_test_" + hex.EncodeToString(suffix)
	if err := root.Exec(`CREATE SCHEMA "` + schema + `"`).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := root.Exec(`DROP SCHEMA IF EXISTS "` + schema + `" CASCADE`).Error; err != nil {
			t.Errorf("drop test schema: %v", err)
		}
	})
	parsed, err := url.Parse(dsn)
	if err != nil || parsed.Scheme == "" {
		t.Fatalf("PLATFORM_INTEGRATION_TEST_DSN must be a PostgreSQL URL: %v", err)
	}
	query := parsed.Query()
	query.Set("search_path", schema)
	parsed.RawQuery = query.Encode()
	db, err := gorm.Open(postgres.Open(parsed.String()), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	mustExecLegalBroadcast(t, db, legalBroadcastIntegrationSchema)
	return db
}

func mustExecLegalBroadcast(t *testing.T, db *gorm.DB, query string, args ...any) {
	t.Helper()
	if err := db.Exec(query, args...).Error; err != nil {
		t.Fatal(err)
	}
}

const legalBroadcastIntegrationSchema = `
CREATE TABLE legal_document_revisions (
  revision bigint PRIMARY KEY, documents jsonb NOT NULL, published_at timestamptz NOT NULL
);
CREATE TABLE users (
  id bigint PRIMARY KEY, email varchar(320) NOT NULL, status varchar(16) NOT NULL, locale varchar(16) NOT NULL
);
CREATE TABLE workspaces (
  id bigint PRIMARY KEY, type varchar(16) NOT NULL, owner_user_id bigint NOT NULL
);
CREATE TABLE workspace_members (
  id bigint PRIMARY KEY, workspace_id bigint NOT NULL, user_id bigint,
  role varchar(16) NOT NULL, status varchar(16) NOT NULL
);
CREATE TABLE notifications (
  id bigint PRIMARY KEY, user_id bigint NOT NULL, workspace_id bigint, source_ref varchar(128),
  kind varchar(64) NOT NULL, severity varchar(16) NOT NULL, title jsonb NOT NULL,
  body jsonb NOT NULL, cta jsonb, is_read boolean NOT NULL DEFAULT false,
  read_at timestamptz, created_at timestamptz NOT NULL
);
CREATE UNIQUE INDEX uk_notif_broadcast_user ON notifications (source_ref, user_id)
  WHERE source_ref IS NOT NULL AND kind = 'system_announcement';
CREATE TABLE event_outbox (
  id bigint PRIMARY KEY, aggregate varchar(64) NOT NULL, aggregate_id varchar(128) NOT NULL,
  event varchar(64) NOT NULL, payload jsonb NOT NULL, attempt int NOT NULL DEFAULT 0,
  next_attempt_at timestamptz NOT NULL, processed_at timestamptz, created_at timestamptz NOT NULL
);
CREATE TABLE legal_notification_jobs (
  id bigint PRIMARY KEY, legal_revision bigint NOT NULL UNIQUE, outbox_id bigint NOT NULL UNIQUE,
  status varchar(16) NOT NULL, cursor_user_id bigint NOT NULL DEFAULT 0,
  audience_snapshotted_at timestamptz,
  total_recipients bigint NOT NULL DEFAULT 0, site_notified bigint NOT NULL DEFAULT 0,
  mail_queued bigint NOT NULL DEFAULT 0, skipped bigint NOT NULL DEFAULT 0,
  last_error varchar(1000) NOT NULL DEFAULT '', started_at timestamptz,
  completed_at timestamptz, created_at timestamptz NOT NULL, updated_at timestamptz NOT NULL
);
CREATE TABLE legal_notification_audience (
  job_id bigint NOT NULL, user_id bigint NOT NULL, email varchar(320) NOT NULL DEFAULT '',
  email_normalized varchar(320) NOT NULL DEFAULT '', locale varchar(16) NOT NULL DEFAULT 'en',
  skip_reason varchar(32) NOT NULL DEFAULT '', notification_id bigint,
  processed_at timestamptz, created_at timestamptz NOT NULL,
  PRIMARY KEY (job_id, user_id)
);
CREATE TABLE legal_notification_recipients (
  job_id bigint NOT NULL, user_id bigint NOT NULL, email varchar(320) NOT NULL,
  email_normalized varchar(320) NOT NULL, locale varchar(16) NOT NULL,
  outbox_id bigint NOT NULL UNIQUE, created_at timestamptz NOT NULL,
  PRIMARY KEY (job_id, email_normalized), UNIQUE (job_id, user_id)
);
CREATE TABLE announcements (
  id bigint PRIMARY KEY, slug varchar(128) NOT NULL UNIQUE, category varchar(32) NOT NULL,
  severity varchar(16) NOT NULL, model_slug varchar(128) NOT NULL DEFAULT '',
  title jsonb NOT NULL, summary jsonb NOT NULL, body jsonb NOT NULL,
  highlight_title jsonb NOT NULL, highlight_body jsonb NOT NULL, cta_label jsonb NOT NULL,
  email_subject jsonb NOT NULL, email_preheader jsonb NOT NULL,
  published_at timestamptz NOT NULL, created_at timestamptz NOT NULL, updated_at timestamptz NOT NULL
);
CREATE TABLE announcement_delivery_jobs (
  id bigint PRIMARY KEY, announcement_id bigint NOT NULL UNIQUE, outbox_id bigint NOT NULL UNIQUE,
  status varchar(16) NOT NULL, cursor_user_id bigint NOT NULL DEFAULT 0,
  audience_snapshotted_at timestamptz,
  total_recipients bigint NOT NULL DEFAULT 0, site_notified bigint NOT NULL DEFAULT 0,
  mail_queued bigint NOT NULL DEFAULT 0, skipped bigint NOT NULL DEFAULT 0,
  last_error varchar(1000) NOT NULL DEFAULT '', started_at timestamptz,
  completed_at timestamptz, created_at timestamptz NOT NULL, updated_at timestamptz NOT NULL
);
CREATE TABLE announcement_recipients (
  announcement_id bigint NOT NULL, user_id bigint NOT NULL, email varchar(320) NOT NULL DEFAULT '',
  email_normalized varchar(320) NOT NULL DEFAULT '', locale varchar(16) NOT NULL DEFAULT 'en',
  notification_id bigint, mail_outbox_id bigint, mail_skip_reason varchar(32) NOT NULL DEFAULT '',
  processed_at timestamptz, created_at timestamptz NOT NULL,
  PRIMARY KEY (announcement_id, user_id)
);
CREATE UNIQUE INDEX uk_announcement_recipient_mail
  ON announcement_recipients (announcement_id, email_normalized)
  WHERE mail_skip_reason = '';
`
