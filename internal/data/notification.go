package data

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

type notificationRepo struct {
	data *Data
	log  *log.Helper
}

// NewNotificationRepo builds the notification repository.
func NewNotificationRepo(data *Data, logger log.Logger) biz.NotificationRepo {
	return &notificationRepo{data: data, log: log.NewHelper(logger)}
}

func toBizNotification(m *Notification) *biz.Notification {
	n := &biz.Notification{
		ID:        m.ID,
		UserID:    m.UserID,
		SourceRef: valueOrEmpty(m.SourceRef),
		Kind:      m.Kind,
		Severity:  m.Severity,
		Title:     json.RawMessage(m.Title),
		Body:      json.RawMessage(m.Body),
		CTA:       json.RawMessage(m.CTA),
		IsRead:    m.IsRead,
		ReadAt:    m.ReadAt,
		CreatedAt: m.CreatedAt,
	}
	if m.WorkspaceID != nil {
		n.WorkspaceID = *m.WorkspaceID
	}
	return n
}

func (r *notificationRepo) List(ctx context.Context, userID int64, unreadOnly bool, offset, limit int) ([]*biz.Notification, int64, error) {
	db := r.data.primaryDB().WithContext(ctx).Model(&Notification{}).Where("user_id = ?", userID)
	if unreadOnly {
		db = db.Where("is_read = false")
	} else {
		db = db.Where("(is_read = false OR (is_read = true AND read_at >= ?))", time.Now().Add(-time.Hour))
	}
	var total int64
	if err := db.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []Notification
	if err := db.Order("created_at DESC").Offset(offset).Limit(limit).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	out := make([]*biz.Notification, 0, len(rows))
	for i := range rows {
		out = append(out, toBizNotification(&rows[i]))
	}
	return out, total, nil
}

func (r *notificationRepo) Get(ctx context.Context, userID, notificationID int64) (*biz.Notification, error) {
	var m Notification
	err := r.data.primaryDB().WithContext(ctx).
		Where("id = ? AND user_id = ?", notificationID, userID).First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return toBizNotification(&m), nil
}

func (r *notificationRepo) CountUnread(ctx context.Context, userID int64) (int64, error) {
	var n int64
	err := r.data.primaryDB().WithContext(ctx).Model(&Notification{}).
		Where("user_id = ? AND is_read = false", userID).Count(&n).Error
	return n, err
}

func (r *notificationRepo) MarkRead(ctx context.Context, userID, notificationID int64) (int64, error) {
	now := time.Now()
	res := r.data.primaryDB().WithContext(ctx).Model(&Notification{}).
		Where("id = ? AND user_id = ? AND is_read = false", notificationID, userID).
		Updates(map[string]any{"is_read": true, "read_at": now})
	return res.RowsAffected, res.Error
}

func (r *notificationRepo) MarkAllRead(ctx context.Context, userID int64) (int64, error) {
	now := time.Now()
	res := r.data.primaryDB().WithContext(ctx).Model(&Notification{}).
		Where("user_id = ? AND is_read = false", userID).
		Updates(map[string]any{"is_read": true, "read_at": now})
	return res.RowsAffected, res.Error
}

func (r *notificationRepo) Create(ctx context.Context, n *biz.Notification) error {
	return r.data.primaryDB().WithContext(ctx).Create(notificationModel(n)).Error
}

func notificationModel(n *biz.Notification) *Notification {
	m := &Notification{
		ID:        n.ID,
		UserID:    n.UserID,
		Kind:      n.Kind,
		Severity:  n.Severity,
		Title:     []byte(n.Title),
		Body:      []byte(n.Body),
		CTA:       []byte(n.CTA),
		CreatedAt: n.CreatedAt,
	}
	if n.WorkspaceID != 0 {
		m.WorkspaceID = &n.WorkspaceID
	}
	if n.SourceRef != "" {
		m.SourceRef = &n.SourceRef
	}
	if len(m.Title) == 0 {
		m.Title = []byte("{}")
	}
	if len(m.Body) == 0 {
		m.Body = []byte("{}")
	}
	if len(m.CTA) == 0 {
		m.CTA = []byte("null")
	}
	return m
}

func (r *notificationRepo) CreateDebounced(ctx context.Context, n *biz.Notification, since time.Time) (bool, error) {
	created := false
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		lockKey := fmt.Sprintf("notification:%d:%d:%s", n.UserID, n.WorkspaceID, n.Kind)
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", lockKey).Error; err != nil {
			return err
		}
		q := tx.Model(&Notification{}).Where("user_id = ? AND kind = ? AND created_at >= ?", n.UserID, n.Kind, since)
		if n.WorkspaceID != 0 {
			q = q.Where("workspace_id = ?", n.WorkspaceID)
		} else {
			q = q.Where("workspace_id IS NULL")
		}
		var count int64
		if err := q.Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return nil
		}
		if err := tx.Create(notificationModel(n)).Error; err != nil {
			return err
		}
		created = true
		return nil
	})
	return created, err
}

func (r *notificationRepo) Broadcast(ctx context.Context, broadcastID string, template *biz.Notification, external *biz.OutboxEvent) ([]int64, bool, error) {
	var userIDs []int64
	created := false
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Serialize retries and concurrent submissions for the same announcement.
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", broadcastID).Error; err != nil {
			return err
		}
		claim := tx.Exec(`INSERT INTO notification_broadcasts (broadcast_id, created_at)
VALUES (?, now()) ON CONFLICT (broadcast_id) DO NOTHING`, broadcastID)
		if claim.Error != nil {
			return claim.Error
		}
		if claim.RowsAffected == 0 {
			return tx.Model(&Notification{}).Where("kind = ? AND source_ref = ?", "system_announcement", broadcastID).Pluck("user_id", &userIDs).Error
		}
		if err := tx.Table("users").Where("status = ?", "active").Order("id").Pluck("id", &userIDs).Error; err != nil {
			return err
		}
		now := time.Now()
		rows := make([]Notification, 0, len(userIDs))
		for _, userID := range userIDs {
			workspaceID := (*int64)(nil)
			if template.WorkspaceID != 0 {
				workspaceID = &template.WorkspaceID
			}
			sourceRef := broadcastID
			rows = append(rows, Notification{
				ID: idcodec.New(), UserID: userID, WorkspaceID: workspaceID, SourceRef: &sourceRef,
				Kind: template.Kind, Severity: template.Severity, Title: []byte(template.Title),
				Body: []byte(template.Body), CTA: []byte(template.CTA), CreatedAt: now,
			})
		}
		if len(rows) > 0 {
			if err := tx.CreateInBatches(&rows, 500).Error; err != nil {
				return err
			}
		}
		if external != nil {
			if err := tx.Create(&EventOutbox{
				ID: external.ID, Aggregate: external.Aggregate, AggregateID: external.AggregateID,
				Event: external.Event, Payload: []byte(external.Payload), NextAttemptAt: external.NextAttemptAt,
				CreatedAt: now,
			}).Error; err != nil {
				return err
			}
		}
		created = true
		return nil
	})
	return userIDs, created, err
}

func valueOrEmpty(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func (r *notificationRepo) RecentByKind(ctx context.Context, userID, workspaceID int64, kind string, since time.Time) (bool, error) {
	q := r.data.primaryDB().WithContext(ctx).Model(&Notification{}).
		Where("user_id = ? AND kind = ? AND created_at >= ?", userID, kind, since)
	if workspaceID != 0 {
		q = q.Where("workspace_id = ?", workspaceID)
	} else {
		q = q.Where("workspace_id IS NULL")
	}
	var n int64
	if err := q.Count(&n).Error; err != nil {
		return false, err
	}
	return n > 0, nil
}

// --- NotificationCache (Redis) ---------------------------------------------

type notificationCache struct {
	rdb redis.UniversalClient
}

// NewNotificationCache builds the Redis-backed unread-count cache (§12 bell).
func NewNotificationCache(data *Data) biz.NotificationCache {
	return &notificationCache{rdb: data.rdb}
}

const notifUnreadTTL = 5 * time.Minute

func notifKey(userID int64) string { return fmt.Sprintf("notif:unread:v2:%d", userID) }

func legacyNotifKey(userID int64) string { return fmt.Sprintf("notif:unread:%d", userID) }

func (c *notificationCache) GetUnread(ctx context.Context, userID int64) (int64, bool, int64) {
	if c == nil || c.rdb == nil {
		return 0, false, 0
	}
	raw, err := readVersionedCacheScript.Run(ctx, c.rdb, []string{notifKey(userID)},
		versionedCacheValueField, versionedCacheGenerationField, versionedCacheExpiresAtField).Slice()
	if err != nil || len(raw) != 2 {
		return 0, false, 0
	}
	generation, _ := strconv.ParseInt(fmt.Sprint(raw[1]), 10, 64)
	if raw[0] == nil || raw[0] == false {
		return 0, false, generation
	}
	n, err := strconv.ParseInt(fmt.Sprint(raw[0]), 10, 64)
	if err != nil {
		return 0, false, generation
	}
	return n, true, generation
}

func (c *notificationCache) SetUnread(ctx context.Context, userID int64, count, expectedGeneration int64) bool {
	if c == nil || c.rdb == nil {
		return false
	}
	ok, err := fillVersionedCacheScript.Run(ctx, c.rdb, []string{notifKey(userID)},
		versionedCacheValueField, versionedCacheGenerationField, versionedCacheExpiresAtField,
		strconv.FormatInt(expectedGeneration, 10), strconv.FormatInt(count, 10), notifUnreadTTL.Milliseconds(),
		strconv.FormatInt(int64(versionedCacheGenerationTTL/time.Second), 10)).Int64()
	return err == nil && ok == 1
}

func (c *notificationCache) Invalidate(ctx context.Context, userID int64) {
	if c == nil || c.rdb == nil {
		return
	}
	_ = invalidateVersionedCacheScript.Run(ctx, c.rdb, []string{notifKey(userID)},
		versionedCacheGenerationField, versionedCacheValueField, versionedCacheExpiresAtField,
		strconv.FormatInt(int64(versionedCacheGenerationTTL/time.Second), 10)).Err()
	// Keep mutations from new replicas visible to old replicas during rollout.
	_ = c.rdb.Del(ctx, legacyNotifKey(userID)).Err()
}
