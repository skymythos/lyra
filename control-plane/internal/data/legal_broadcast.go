package data

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/configcrypt"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/apigo-labs/gateway-control-plane/pkg/crypto"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	legalNotificationPlanAggregate = "legal.notification.plan"
	legalDocumentsUpdatedMailKind  = "legal.documents_updated"
)

type legalNotificationJobRow struct {
	ID                    int64 `gorm:"primaryKey"`
	LegalRevision         int64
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
	PublishedAt           time.Time `gorm:"->"`
}

func (legalNotificationJobRow) TableName() string { return "legal_notification_jobs" }

type legalNotificationRecipientRow struct {
	JobID           int64 `gorm:"primaryKey"`
	UserID          int64
	Email           string
	EmailNormalized string `gorm:"primaryKey"`
	Locale          string
	OutboxID        int64
	CreatedAt       time.Time
}

func (legalNotificationRecipientRow) TableName() string {
	return "legal_notification_recipients"
}

type legalNotificationAudienceRow struct {
	JobID           int64 `gorm:"primaryKey"`
	UserID          int64 `gorm:"primaryKey"`
	Email           string
	EmailNormalized string
	Locale          string
	SkipReason      string
	NotificationID  *int64
	ProcessedAt     *time.Time
	CreatedAt       time.Time
}

func (legalNotificationAudienceRow) TableName() string { return "legal_notification_audience" }

type legalNotificationPlanPayload struct {
	Version       int       `json:"version"`
	JobID         int64     `json:"job_id"`
	LegalRevision int64     `json:"legal_revision"`
	PublishedAt   time.Time `json:"published_at"`
}

// EnsureNotificationIntent is invoked on the transaction-scoped legal repo.
// The CTE makes repeated calls for the same revision a no-op without leaving an
// orphan planning outbox row.
func (r *legalDocumentRepo) EnsureNotificationIntent(ctx context.Context, snapshot *biz.LegalDocumentSnapshot) error {
	jobID := idcodec.New()
	outboxID := idcodec.New()
	payload, err := json.Marshal(legalNotificationPlanPayload{
		Version: 1, JobID: jobID, LegalRevision: snapshot.Revision,
		PublishedAt: snapshot.PublishedAt.UTC(),
	})
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	return r.database().WithContext(ctx).Exec(`
WITH claimed AS (
  INSERT INTO legal_notification_jobs
    (id, legal_revision, outbox_id, status, created_at, updated_at)
  VALUES (?, ?, ?, 'queued', ?, ?)
  ON CONFLICT (legal_revision) DO NOTHING
  RETURNING id
)
INSERT INTO event_outbox
  (id, aggregate, aggregate_id, event, payload, attempt, next_attempt_at, created_at)
SELECT ?, ?, ?, ?, ?::jsonb, 0, ?, ?
FROM claimed`,
		jobID, snapshot.Revision, outboxID, now, now,
		outboxID, legalNotificationPlanAggregate, strconv.FormatInt(snapshot.Revision, 10),
		legalDocumentsUpdatedMailKind, string(payload), now, now,
	).Error
}

type legalNotificationRepo struct {
	data  *Data
	crypt *configcrypt.Manager
	log   *log.Helper
}

func NewLegalNotificationRepo(data *Data, crypt *configcrypt.Manager, logger log.Logger) biz.LegalNotificationRepo {
	return &legalNotificationRepo{data: data, crypt: crypt, log: log.NewHelper(logger)}
}

func (r *legalNotificationRepo) ProcessNextBatch(ctx context.Context, audienceBatch int) (*biz.LegalNotificationBatchResult, error) {
	if audienceBatch <= 0 {
		audienceBatch = 100
	}
	var result *biz.LegalNotificationBatchResult
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var job legalNotificationJobRow
		if err := tx.Raw(`
SELECT j.*, revision.published_at
FROM legal_notification_jobs AS j
JOIN legal_document_revisions AS revision ON revision.revision = j.legal_revision
JOIN event_outbox AS plan ON plan.id = j.outbox_id
WHERE j.status IN ('queued','running')
  AND plan.processed_at IS NULL
  AND plan.next_attempt_at <= now()
ORDER BY j.created_at, j.id
LIMIT 1
FOR UPDATE OF j SKIP LOCKED`).Scan(&job).Error; err != nil {
			return err
		}
		if job.ID == 0 {
			return nil
		}
		result = &biz.LegalNotificationBatchResult{JobID: job.ID}
		now := time.Now().UTC()
		if job.Status == biz.LegalNotificationQueued {
			if err := tx.Model(&legalNotificationJobRow{}).Where("id = ?", job.ID).
				Updates(map[string]any{
					"status": biz.LegalNotificationRunning, "started_at": now,
					"updated_at": now, "last_error": "",
				}).Error; err != nil {
				return err
			}
		}

		if job.AudienceSnapshottedAt == nil {
			if err := snapshotLegalNotificationAudience(tx, job.ID, now); err != nil {
				return err
			}
			var counts struct {
				Total   int64
				Skipped int64
			}
			if err := tx.Model(&legalNotificationAudienceRow{}).
				Select("count(*) FILTER (WHERE skip_reason = '') AS total, count(*) FILTER (WHERE skip_reason <> '') AS skipped").
				Where("job_id = ?", job.ID).Scan(&counts).Error; err != nil {
				return err
			}
			if err := tx.Model(&legalNotificationJobRow{}).Where("id = ?", job.ID).
				Updates(map[string]any{
					"audience_snapshotted_at": now,
					"total_recipients":        counts.Total,
					"skipped":                 counts.Skipped,
					"last_error":              "",
					"updated_at":              now,
				}).Error; err != nil {
				return err
			}
			return tx.Model(&EventOutbox{}).Where("id = ? AND processed_at IS NULL", job.OutboxID).
				Updates(map[string]any{"attempt": 0, "next_attempt_at": now}).Error
		}

		var audience []legalNotificationAudienceRow
		if err := tx.Where("job_id = ? AND user_id > ?", job.ID, job.CursorUserID).
			Order("user_id").Limit(audienceBatch).Find(&audience).Error; err != nil {
			return err
		}
		if len(audience) == 0 {
			result.Completed = true
			return completeLegalNotificationJob(tx, job.ID, job.OutboxID, now)
		}

		sourceRef := "legal_revision:" + strconv.FormatInt(job.LegalRevision, 10)
		title := []byte(`{"zh":"法律条款已更新","en":"Legal documents updated"}`)
		body := []byte(`{"zh":"我们的服务条款和隐私政策已更新，请查看最新内容。","en":"Our Terms of Service and Privacy Policy have been updated. Please review the latest version."}`)
		cta := []byte(`{"href":"/legal/terms-of-service","label":{"zh":"查看最新条款","en":"Review updated terms"}}`)
		var siteDelta, queuedDelta int64
		for _, recipient := range audience {
			notificationID := idcodec.New()
			inserted := tx.Exec(`
INSERT INTO notifications
  (id, user_id, source_ref, kind, severity, title, body, cta, created_at)
SELECT ?, ?, ?, 'system_announcement', 'info', ?::jsonb, ?::jsonb, ?::jsonb, ?
WHERE EXISTS (SELECT 1 FROM users WHERE id = ?)
ON CONFLICT DO NOTHING`,
				notificationID, recipient.UserID, sourceRef, string(title), string(body), string(cta), now,
				recipient.UserID,
			)
			if inserted.Error != nil {
				return inserted.Error
			}
			var persistedNotificationID *int64
			if inserted.RowsAffected > 0 {
				persistedNotificationID = &notificationID
				siteDelta++
				result.SiteUserIDs = append(result.SiteUserIDs, recipient.UserID)
			}

			if recipient.SkipReason == "" {
				mailSourceRef := sourceRef + ":recipient:" + crypto.HashSHA256(recipient.EmailNormalized)
				event, err := buildMailOutboxEvent(r.crypt, biz.MailIntent{
					Kind: legalDocumentsUpdatedMailKind, To: recipient.Email, SourceRef: mailSourceRef,
					ExpiresAt: now.Add(90 * 24 * time.Hour),
					Vars: map[string]string{
						"legal_revision": strconv.FormatInt(job.LegalRevision, 10),
						"published_at":   job.PublishedAt.UTC().Format(time.RFC3339),
						"locale":         recipient.Locale,
					},
				})
				if err != nil {
					return err
				}
				event.AggregateID = mailSourceRef
				claim := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&legalNotificationRecipientRow{
					JobID: job.ID, UserID: recipient.UserID, Email: recipient.Email,
					EmailNormalized: recipient.EmailNormalized, Locale: recipient.Locale,
					OutboxID: event.ID, CreatedAt: now,
				})
				if claim.Error != nil {
					return claim.Error
				}
				if claim.RowsAffected > 0 {
					if err := tx.Create(&EventOutbox{
						ID: event.ID, Aggregate: event.Aggregate, AggregateID: event.AggregateID,
						Event: event.Event, Payload: []byte(event.Payload),
						NextAttemptAt: event.NextAttemptAt, CreatedAt: now,
					}).Error; err != nil {
						return err
					}
					queuedDelta++
				}
			}
			if err := tx.Model(&legalNotificationAudienceRow{}).
				Where("job_id = ? AND user_id = ?", job.ID, recipient.UserID).
				Updates(map[string]any{"notification_id": persistedNotificationID, "processed_at": now}).Error; err != nil {
				return err
			}
		}

		lastUserID := audience[len(audience)-1].UserID
		updates := map[string]any{
			"cursor_user_id": lastUserID,
			"site_notified":  gorm.Expr("site_notified + ?", siteDelta),
			"mail_queued":    gorm.Expr("mail_queued + ?", queuedDelta),
			"last_error":     "",
			"updated_at":     now,
		}
		if len(audience) < audienceBatch {
			result.Completed = true
			updates["status"] = biz.LegalNotificationCompleted
			updates["completed_at"] = now
		}
		if err := tx.Model(&legalNotificationJobRow{}).Where("id = ?", job.ID).Updates(updates).Error; err != nil {
			return err
		}
		planUpdates := map[string]any{"attempt": 0, "next_attempt_at": now}
		if result.Completed {
			planUpdates["processed_at"] = now
		}
		return tx.Model(&EventOutbox{}).Where("id = ? AND processed_at IS NULL", job.OutboxID).
			Updates(planUpdates).Error
	})
	return result, err
}

func snapshotLegalNotificationAudience(tx *gorm.DB, jobID int64, now time.Time) error {
	if err := tx.Exec(`
WITH selected AS (
  SELECT u.id AS user_id, btrim(u.email) AS email, u.locale::text AS locale
  FROM workspaces AS workspace
  JOIN users AS u ON u.id = workspace.owner_user_id AND u.status = 'active'
  WHERE workspace.type = 'personal'
  UNION
  SELECT u.id AS user_id, btrim(u.email) AS email, u.locale::text AS locale
  FROM workspaces AS workspace
  JOIN workspace_members AS member
    ON member.workspace_id = workspace.id
   AND member.role = 'admin'
   AND member.status = 'active'
   AND member.user_id IS NOT NULL
  JOIN users AS u ON u.id = member.user_id AND u.status = 'active'
  WHERE workspace.type = 'enterprise'
),
audience AS (
  SELECT DISTINCT ON (user_id) user_id, email, locale
  FROM selected
  ORDER BY user_id
)
INSERT INTO legal_notification_audience
  (job_id, user_id, email, email_normalized, locale, skip_reason, created_at)
SELECT ?, user_id, email, lower(email),
       CASE WHEN lower(locale) LIKE 'zh%' THEN 'zh' ELSE 'en' END,
       CASE WHEN email = '' THEN 'missing_email' ELSE '' END,
       ?
FROM audience
ON CONFLICT (job_id, user_id) DO NOTHING`, jobID, now).Error; err != nil {
		return err
	}
	return tx.Exec(`
UPDATE legal_notification_audience AS duplicate
SET skip_reason = 'duplicate_email'
WHERE duplicate.job_id = ?
  AND duplicate.skip_reason = ''
  AND EXISTS (
    SELECT 1
    FROM legal_notification_audience AS first
    WHERE first.job_id = duplicate.job_id
      AND first.email_normalized = duplicate.email_normalized
      AND first.user_id < duplicate.user_id
  )`, jobID).Error
}

func (r *legalNotificationRepo) RecordFailure(ctx context.Context, jobID int64, message string, maxAttempts int) error {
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
		var job legalNotificationJobRow
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND status IN ?", jobID, []string{biz.LegalNotificationQueued, biz.LegalNotificationRunning}).
			First(&job).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		var plan EventOutbox
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND processed_at IS NULL", job.OutboxID).First(&plan).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		now := time.Now().UTC()
		attempt := plan.Attempt + 1
		terminal := attempt >= maxAttempts
		delay := time.Duration(1<<min(attempt, 8)) * time.Second
		jobUpdates := map[string]any{"last_error": message, "updated_at": now}
		outboxUpdates := map[string]any{"attempt": attempt, "next_attempt_at": now.Add(delay)}
		if terminal {
			jobUpdates["status"] = biz.LegalNotificationFailed
			jobUpdates["completed_at"] = now
			outboxUpdates["processed_at"] = now
		}
		if err := tx.Model(&legalNotificationJobRow{}).Where("id = ?", job.ID).Updates(jobUpdates).Error; err != nil {
			return err
		}
		return tx.Model(&EventOutbox{}).Where("id = ?", plan.ID).Updates(outboxUpdates).Error
	})
}

func completeLegalNotificationJob(tx *gorm.DB, jobID, outboxID int64, now time.Time) error {
	if err := tx.Model(&legalNotificationJobRow{}).Where("id = ?", jobID).
		Updates(map[string]any{
			"status": biz.LegalNotificationCompleted, "completed_at": now, "updated_at": now,
			"last_error": "",
		}).Error; err != nil {
		return err
	}
	return tx.Model(&EventOutbox{}).Where("id = ? AND processed_at IS NULL", outboxID).
		Updates(map[string]any{"attempt": 0, "next_attempt_at": now, "processed_at": now}).Error
}

func (r *legalNotificationRepo) List(ctx context.Context, offset, limit int) ([]*biz.LegalNotificationJob, int64, error) {
	if offset < 0 {
		offset = 0
	}
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	db := r.data.primaryDB().WithContext(ctx).Model(&legalNotificationJobRow{})
	var total int64
	if err := db.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []legalNotificationJobRow
	if err := db.Order("created_at DESC, id DESC").Offset(offset).Limit(limit).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	items := make([]*biz.LegalNotificationJob, 0, len(rows))
	for i := range rows {
		items = append(items, toBizLegalNotificationJob(&rows[i]))
	}
	return items, total, nil
}

func (r *legalNotificationRepo) Get(ctx context.Context, id int64) (*biz.LegalNotificationJob, error) {
	var row legalNotificationJobRow
	err := r.data.primaryDB().WithContext(ctx).Where("id = ?", id).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return toBizLegalNotificationJob(&row), nil
}

func toBizLegalNotificationJob(row *legalNotificationJobRow) *biz.LegalNotificationJob {
	return &biz.LegalNotificationJob{
		ID: row.ID, LegalRevision: row.LegalRevision, OutboxID: row.OutboxID,
		Status: row.Status, CursorUserID: row.CursorUserID,
		AudienceSnapshottedAt: row.AudienceSnapshottedAt,
		TotalRecipients:       row.TotalRecipients, SiteNotified: row.SiteNotified,
		MailQueued: row.MailQueued, Skipped: row.Skipped, LastError: row.LastError,
		StartedAt: row.StartedAt, CompletedAt: row.CompletedAt,
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}
}
