package data

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/configcrypt"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/apigo-labs/gateway-control-plane/pkg/crypto"
	"gorm.io/gorm"
)

const announcementMailKind = "announcement.published"

type announcementRow struct {
	ID             int64 `gorm:"primaryKey"`
	Slug           string
	Category       string
	Severity       string
	ModelSlug      string
	Title          []byte
	Summary        []byte
	Body           []byte
	HighlightTitle []byte
	HighlightBody  []byte
	CTALabel       []byte
	EmailSubject   []byte
	EmailPreheader []byte
	PublishedAt    time.Time
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

func (announcementRow) TableName() string { return "announcements" }

type announcementRecipientRow struct {
	AnnouncementID  int64 `gorm:"primaryKey"`
	UserID          int64 `gorm:"primaryKey"`
	Email           string
	EmailNormalized string
	Locale          string
	NotificationID  *int64
	MailOutboxID    *int64
	MailSkipReason  string
	ProcessedAt     *time.Time
	CreatedAt       time.Time
}

func (announcementRecipientRow) TableName() string { return "announcement_recipients" }

type announcementDeliveryJobRow struct {
	ID                    int64 `gorm:"primaryKey"`
	AnnouncementID        int64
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

func (announcementDeliveryJobRow) TableName() string { return "announcement_delivery_jobs" }

type announcementRepo struct {
	data  *Data
	crypt *configcrypt.Manager
}

func NewAnnouncementRepo(data *Data, crypt *configcrypt.Manager) biz.AnnouncementRepo {
	return &announcementRepo{data: data, crypt: crypt}
}

func (r *announcementRepo) Publish(ctx context.Context, item *biz.Announcement) (*biz.AnnouncementPublishResult, error) {
	now := time.Now().UTC()
	item.ID = idcodec.New()
	item.CreatedAt, item.UpdatedAt = now, now
	row := fromBizAnnouncement(item)
	jobID, planOutboxID := idcodec.New(), idcodec.New()
	planPayload, _ := json.Marshal(map[string]any{"version": 1, "job_id": jobID, "announcement_id": item.ID})
	created := false
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		claim := tx.Exec("INSERT INTO announcements (id,slug,category,severity,model_slug,title,summary,body,highlight_title,highlight_body,cta_label,email_subject,email_preheader,published_at,created_at,updated_at) VALUES (?,?,?,?,?,?::jsonb,?::jsonb,?::jsonb,?::jsonb,?::jsonb,?::jsonb,?::jsonb,?::jsonb,?,?,?) ON CONFLICT (slug) DO NOTHING",
			row.ID, row.Slug, row.Category, row.Severity, row.ModelSlug, string(row.Title), string(row.Summary),
			string(row.Body), string(row.HighlightTitle), string(row.HighlightBody), string(row.CTALabel),
			string(row.EmailSubject), string(row.EmailPreheader), row.PublishedAt, row.CreatedAt, row.UpdatedAt)
		if claim.Error != nil {
			return claim.Error
		}
		if claim.RowsAffected == 0 {
			return nil
		}
		created = true
		if err := tx.Create(&announcementDeliveryJobRow{
			ID: jobID, AnnouncementID: item.ID, OutboxID: planOutboxID, Status: "queued",
			CreatedAt: now, UpdatedAt: now,
		}).Error; err != nil {
			return err
		}
		return tx.Create(&EventOutbox{
			ID: planOutboxID, Aggregate: "announcement.notification.plan",
			AggregateID: strconv.FormatInt(item.ID, 10), Event: announcementMailKind,
			Payload: planPayload, NextAttemptAt: now, CreatedAt: now,
		}).Error
	})
	if err != nil {
		return nil, err
	}
	if !created {
		var existingRow announcementRow
		if err := r.data.primaryDB().WithContext(ctx).Where("slug = ?", item.Slug).First(&existingRow).Error; err != nil {
			return nil, err
		}
		if !sameAnnouncementContent(&row, &existingRow) {
			return nil, biz.ErrAnnouncementSlugConflict
		}
		existing, err := r.GetBySlug(ctx, item.Slug)
		if err != nil {
			return nil, err
		}
		return &biz.AnnouncementPublishResult{
			Announcement: existing, Recipients: int(existing.Delivery.TotalRecipients),
			MailRecipients: int(existing.Delivery.TotalRecipients - existing.Delivery.Skipped),
		}, nil
	}
	item.Delivery.Status = "queued"
	return &biz.AnnouncementPublishResult{Announcement: item, Created: true}, nil
}

func (r *announcementRepo) ProcessNextBatch(ctx context.Context, batchSize int) (*biz.AnnouncementDeliveryBatchResult, error) {
	if batchSize <= 0 {
		batchSize = 100
	}
	var result *biz.AnnouncementDeliveryBatchResult
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var job announcementDeliveryJobRow
		if err := tx.Raw(`
SELECT job.*
FROM announcement_delivery_jobs AS job
JOIN event_outbox AS plan ON plan.id = job.outbox_id
WHERE job.status IN ('queued','running')
  AND plan.processed_at IS NULL AND plan.next_attempt_at <= now()
ORDER BY job.created_at, job.id
LIMIT 1
FOR UPDATE OF job SKIP LOCKED`).Scan(&job).Error; err != nil {
			return err
		}
		if job.ID == 0 {
			return nil
		}
		result = &biz.AnnouncementDeliveryBatchResult{JobID: job.ID}
		now := time.Now().UTC()
		if job.Status == "queued" {
			if err := tx.Model(&announcementDeliveryJobRow{}).Where("id = ?", job.ID).
				Updates(map[string]any{"status": "running", "started_at": now, "updated_at": now, "last_error": ""}).Error; err != nil {
				return err
			}
		}
		if job.AudienceSnapshottedAt == nil {
			if err := snapshotAnnouncementAudience(tx, job.AnnouncementID, now); err != nil {
				return err
			}
			var counts struct{ Total, Skipped int64 }
			if err := tx.Model(&announcementRecipientRow{}).
				Select("count(*) AS total, count(*) FILTER (WHERE mail_skip_reason <> '') AS skipped").
				Where("announcement_id = ?", job.AnnouncementID).Scan(&counts).Error; err != nil {
				return err
			}
			if err := tx.Model(&announcementDeliveryJobRow{}).Where("id = ?", job.ID).
				Updates(map[string]any{
					"audience_snapshotted_at": now, "total_recipients": counts.Total,
					"skipped": counts.Skipped, "updated_at": now, "last_error": "",
				}).Error; err != nil {
				return err
			}
			return tx.Model(&EventOutbox{}).Where("id = ? AND processed_at IS NULL", job.OutboxID).
				Updates(map[string]any{"attempt": 0, "next_attempt_at": now}).Error
		}
		var item announcementRow
		if err := tx.Where("id = ?", job.AnnouncementID).First(&item).Error; err != nil {
			return err
		}
		announcement := toBizAnnouncement(&item)
		var recipients []announcementRecipientRow
		if err := tx.Where("announcement_id = ? AND processed_at IS NULL AND user_id > ?", job.AnnouncementID, job.CursorUserID).
			Order("user_id").Limit(batchSize).Find(&recipients).Error; err != nil {
			return err
		}
		if len(recipients) == 0 {
			return completeAnnouncementDeliveryJob(tx, &job, now)
		}
		title, _ := json.Marshal(announcement.Content.Title)
		body, _ := json.Marshal(announcement.Content.Summary)
		cta, _ := json.Marshal(map[string]any{
			"href": "/announcements/" + announcement.Slug, "label": announcement.Content.CTALabel,
		})
		sourceRef := "announcement:" + announcement.Slug
		var siteDelta, mailDelta int64
		for i := range recipients {
			recipient := &recipients[i]
			notificationID := idcodec.New()
			inserted := tx.Exec(`
INSERT INTO notifications
  (id,user_id,source_ref,kind,severity,title,body,cta,created_at)
SELECT ?, ?, ?, 'system_announcement', ?, ?::jsonb, ?::jsonb, ?::jsonb, ?
WHERE EXISTS (SELECT 1 FROM users WHERE id = ?)
ON CONFLICT DO NOTHING`,
				notificationID, recipient.UserID, sourceRef, announcement.Severity,
				string(title), string(body), string(cta), now, recipient.UserID)
			if inserted.Error != nil {
				return inserted.Error
			}
			var persistedNotificationID *int64
			if inserted.RowsAffected > 0 {
				persistedNotificationID = &notificationID
				siteDelta++
				result.SiteUserIDs = append(result.SiteUserIDs, recipient.UserID)
			}
			var mailOutboxID *int64
			if recipient.MailSkipReason == "" {
				event, err := buildMailOutboxEvent(r.crypt, biz.MailIntent{
					Kind: announcementMailKind, To: recipient.Email,
					SourceRef: sourceRef + ":recipient:" + crypto.HashSHA256(recipient.EmailNormalized),
					ExpiresAt: now.Add(30 * 24 * time.Hour),
					Vars:      announcementMailVars(announcement, recipient.Locale),
				})
				if err != nil {
					return err
				}
				if err := tx.Create(&EventOutbox{
					ID: event.ID, Aggregate: event.Aggregate, AggregateID: event.AggregateID,
					Event: event.Event, Payload: []byte(event.Payload), NextAttemptAt: event.NextAttemptAt,
					CreatedAt: now,
				}).Error; err != nil {
					return err
				}
				mailOutboxID = &event.ID
				mailDelta++
			}
			if err := tx.Model(&announcementRecipientRow{}).
				Where("announcement_id = ? AND user_id = ?", job.AnnouncementID, recipient.UserID).
				Updates(map[string]any{
					"notification_id": persistedNotificationID, "mail_outbox_id": mailOutboxID,
					"processed_at": now,
				}).Error; err != nil {
				return err
			}
		}
		lastUserID := recipients[len(recipients)-1].UserID
		updates := map[string]any{
			"cursor_user_id": lastUserID, "site_notified": gorm.Expr("site_notified + ?", siteDelta),
			"mail_queued": gorm.Expr("mail_queued + ?", mailDelta), "updated_at": now, "last_error": "",
		}
		if len(recipients) < batchSize {
			updates["status"] = "completed"
			updates["completed_at"] = now
		}
		if err := tx.Model(&announcementDeliveryJobRow{}).Where("id = ?", job.ID).Updates(updates).Error; err != nil {
			return err
		}
		planUpdates := map[string]any{"attempt": 0, "next_attempt_at": now}
		if len(recipients) < batchSize {
			planUpdates["processed_at"] = now
		}
		return tx.Model(&EventOutbox{}).Where("id = ? AND processed_at IS NULL", job.OutboxID).Updates(planUpdates).Error
	})
	return result, err
}

func (r *announcementRepo) RecordDeliveryFailure(ctx context.Context, jobID int64, message string, maxAttempts int) error {
	if jobID <= 0 {
		return nil
	}
	if maxAttempts <= 0 {
		maxAttempts = 6
	}
	message = strings.TrimSpace(message)
	if len(message) > 1000 {
		message = message[:1000]
	}
	return r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var job announcementDeliveryJobRow
		if err := tx.Where("id = ? AND status IN ?", jobID, []string{"queued", "running"}).First(&job).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		var plan EventOutbox
		if err := tx.Where("id = ? AND processed_at IS NULL", job.OutboxID).First(&plan).Error; err != nil {
			return err
		}
		now := time.Now().UTC()
		attempt := plan.Attempt + 1
		delay := time.Duration(1<<min(attempt, 8)) * time.Second
		jobUpdates := map[string]any{"last_error": message, "updated_at": now}
		planUpdates := map[string]any{"attempt": attempt, "next_attempt_at": now.Add(delay)}
		if attempt >= maxAttempts {
			jobUpdates["status"] = "failed"
			jobUpdates["completed_at"] = now
			planUpdates["processed_at"] = now
		}
		if err := tx.Model(&announcementDeliveryJobRow{}).Where("id = ?", job.ID).Updates(jobUpdates).Error; err != nil {
			return err
		}
		return tx.Model(&EventOutbox{}).Where("id = ?", plan.ID).Updates(planUpdates).Error
	})
}

func completeAnnouncementDeliveryJob(tx *gorm.DB, job *announcementDeliveryJobRow, now time.Time) error {
	if err := tx.Model(&announcementDeliveryJobRow{}).Where("id = ?", job.ID).
		Updates(map[string]any{"status": "completed", "completed_at": now, "updated_at": now, "last_error": ""}).Error; err != nil {
		return err
	}
	return tx.Model(&EventOutbox{}).Where("id = ? AND processed_at IS NULL", job.OutboxID).
		Updates(map[string]any{"attempt": 0, "next_attempt_at": now, "processed_at": now}).Error
}

func snapshotAnnouncementAudience(tx *gorm.DB, announcementID int64, now time.Time) error {
	return tx.Exec(`
WITH audience AS (
  SELECT id AS user_id, btrim(email) AS email,
         lower(btrim(email)) AS email_normalized, locale::text AS locale,
         row_number() OVER (PARTITION BY lower(btrim(email)) ORDER BY id) AS email_rank
  FROM users
  WHERE status = 'active'
)
INSERT INTO announcement_recipients
  (announcement_id,user_id,email,email_normalized,locale,mail_skip_reason,created_at)
SELECT ?, user_id, email, email_normalized,
       CASE WHEN lower(locale) LIKE 'zh%' THEN 'zh' ELSE 'en' END,
       CASE
         WHEN email = '' THEN 'missing_email'
         WHEN email_rank > 1 THEN 'duplicate_email'
         ELSE ''
       END,
       ?
FROM audience
ON CONFLICT (announcement_id,user_id) DO NOTHING`, announcementID, now).Error
}

func (r *announcementRepo) List(ctx context.Context, offset, limit int) ([]*biz.Announcement, int64, error) {
	if offset < 0 {
		offset = 0
	}
	if limit <= 0 || limit > 100 {
		limit = 10
	}
	db := r.data.primaryDB().WithContext(ctx).Model(&announcementRow{})
	var total int64
	if err := db.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []announcementRow
	if err := db.Order("published_at DESC, id DESC").Offset(offset).Limit(limit).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	ids := make([]int64, 0, len(rows))
	for i := range rows {
		ids = append(ids, rows[i].ID)
	}
	jobsByAnnouncement := make(map[int64]announcementDeliveryJobRow, len(rows))
	if len(ids) > 0 {
		var jobs []announcementDeliveryJobRow
		if err := r.data.primaryDB().WithContext(ctx).Where("announcement_id IN ?", ids).Find(&jobs).Error; err != nil {
			return nil, 0, err
		}
		for i := range jobs {
			jobsByAnnouncement[jobs[i].AnnouncementID] = jobs[i]
		}
	}
	items := make([]*biz.Announcement, 0, len(rows))
	for i := range rows {
		item := toBizAnnouncement(&rows[i])
		job, ok := jobsByAnnouncement[item.ID]
		if !ok {
			return nil, 0, fmt.Errorf("announcement %d delivery job is missing", item.ID)
		}
		setAnnouncementDelivery(item, &job)
		items = append(items, item)
	}
	return items, total, nil
}

func (r *announcementRepo) GetBySlug(ctx context.Context, slug string) (*biz.Announcement, error) {
	var row announcementRow
	err := r.data.primaryDB().WithContext(ctx).Where("slug = ?", slug).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	item := toBizAnnouncement(&row)
	if err := r.loadDelivery(ctx, item); err != nil {
		return nil, err
	}
	return item, nil
}

func (r *announcementRepo) loadDelivery(ctx context.Context, item *biz.Announcement) error {
	var job announcementDeliveryJobRow
	if err := r.data.primaryDB().WithContext(ctx).Where("announcement_id = ?", item.ID).First(&job).Error; err != nil {
		return err
	}
	setAnnouncementDelivery(item, &job)
	return nil
}

func setAnnouncementDelivery(item *biz.Announcement, job *announcementDeliveryJobRow) {
	item.Delivery = biz.AnnouncementDelivery{
		Status: job.Status, TotalRecipients: job.TotalRecipients, SiteNotified: job.SiteNotified,
		MailQueued: job.MailQueued, Skipped: job.Skipped, LastError: job.LastError,
	}
}

func sameAnnouncementContent(a, b *announcementRow) bool {
	return a.Slug == b.Slug && a.Category == b.Category && a.Severity == b.Severity &&
		a.ModelSlug == b.ModelSlug && equalJSON(a.Title, b.Title) && equalJSON(a.Summary, b.Summary) &&
		equalJSON(a.Body, b.Body) && equalJSON(a.HighlightTitle, b.HighlightTitle) &&
		equalJSON(a.HighlightBody, b.HighlightBody) && equalJSON(a.CTALabel, b.CTALabel) &&
		equalJSON(a.EmailSubject, b.EmailSubject) && equalJSON(a.EmailPreheader, b.EmailPreheader)
}

func equalJSON(a, b []byte) bool {
	var left, right any
	return json.Unmarshal(a, &left) == nil && json.Unmarshal(b, &right) == nil && reflect.DeepEqual(left, right)
}

func fromBizAnnouncement(item *biz.Announcement) announcementRow {
	marshal := func(v map[string]string) []byte { raw, _ := json.Marshal(v); return raw }
	return announcementRow{
		ID: item.ID, Slug: item.Slug, Category: item.Category, Severity: item.Severity, ModelSlug: item.ModelSlug,
		Title: marshal(item.Content.Title), Summary: marshal(item.Content.Summary), Body: marshal(item.Content.Body),
		HighlightTitle: marshal(item.Content.HighlightTitle), HighlightBody: marshal(item.Content.HighlightBody),
		CTALabel: marshal(item.Content.CTALabel), EmailSubject: marshal(item.Content.EmailSubject),
		EmailPreheader: marshal(item.Content.EmailPreheader), PublishedAt: item.PublishedAt,
		CreatedAt: item.CreatedAt, UpdatedAt: item.UpdatedAt,
	}
}

func toBizAnnouncement(row *announcementRow) *biz.Announcement {
	decode := func(raw []byte) map[string]string { var v map[string]string; _ = json.Unmarshal(raw, &v); return v }
	return &biz.Announcement{
		ID: row.ID, Slug: row.Slug, Category: row.Category, Severity: row.Severity, ModelSlug: row.ModelSlug,
		Content: biz.AnnouncementContent{
			Title: decode(row.Title), Summary: decode(row.Summary), Body: decode(row.Body),
			HighlightTitle: decode(row.HighlightTitle), HighlightBody: decode(row.HighlightBody),
			CTALabel: decode(row.CTALabel), EmailSubject: decode(row.EmailSubject),
			EmailPreheader: decode(row.EmailPreheader),
		},
		PublishedAt: row.PublishedAt, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}
}

func announcementMailVars(item *biz.Announcement, locale string) map[string]string {
	pick := func(values map[string]string) string {
		if value := strings.TrimSpace(values[locale]); value != "" {
			return value
		}
		return strings.TrimSpace(values["en"])
	}
	return map[string]string{
		"locale": locale, "slug": item.Slug, "category": item.Category, "model_slug": item.ModelSlug,
		"title": pick(item.Content.Title), "summary": pick(item.Content.Summary), "body": pick(item.Content.Body),
		"highlight_title": pick(item.Content.HighlightTitle), "highlight_body": pick(item.Content.HighlightBody),
		"cta_label": pick(item.Content.CTALabel), "email_subject": pick(item.Content.EmailSubject),
		"email_preheader": pick(item.Content.EmailPreheader),
	}
}
