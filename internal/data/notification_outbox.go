package data

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"gorm.io/gorm"
)

// External-notification outbox writer. Platform is publisher-only: it appends
// aggregate="notification.external" rows here; tclaw-admin drains and delivers
// them to wecom/feishu channels (it also owns the notification_channels table).
// Shares the event_outbox table with the gateway usage aggregate.

type notificationOutboxRepo struct {
	data *Data
	log  *log.Helper
}

// NewNotificationOutboxRepo builds the outbox writer.
func NewNotificationOutboxRepo(data *Data, logger log.Logger) *notificationOutboxRepo {
	return &notificationOutboxRepo{data: data, log: log.NewHelper(logger)}
}

func (r *notificationOutboxRepo) Enqueue(ctx context.Context, ev *biz.OutboxEvent) error {
	return createOutboxEventTx(r.data.primaryDB().WithContext(ctx), ev, time.Now())
}

func createOutboxEventTx(tx *gorm.DB, ev *biz.OutboxEvent, createdAt time.Time) error {
	if ev == nil {
		return errors.New("outbox event is required")
	}
	m := &EventOutbox{
		ID:            ev.ID,
		Aggregate:     ev.Aggregate,
		AggregateID:   ev.AggregateID,
		Event:         ev.Event,
		Payload:       []byte(ev.Payload),
		NextAttemptAt: ev.NextAttemptAt,
		CreatedAt:     createdAt,
	}
	return tx.Create(m).Error
}

// EnqueueBatchIfChanged serializes each operational event kind, compares its
// shared sourceRef with the most recent row, and atomically inserts every
// bounded message part. This suppresses unchanged refreshes while preserving
// transitions such as A -> B -> A.
func (r *notificationOutboxRepo) EnqueueBatchIfChanged(ctx context.Context, events []*biz.OutboxEvent) error {
	if len(events) == 0 {
		return nil
	}
	first := events[0]
	if first == nil || first.Aggregate == "" || first.Event == "" || first.AggregateID == "" {
		return errors.New("operational notification batch identity is required")
	}
	for _, event := range events[1:] {
		if event == nil || event.Aggregate != first.Aggregate || event.Event != first.Event || event.AggregateID != first.AggregateID {
			return errors.New("operational notification batch identity must be uniform")
		}
	}
	return r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(`SELECT pg_advisory_xact_lock(hashtextextended(?, 0))`,
			notificationEventLockKey(first.Aggregate, first.Event)).Error; err != nil {
			return err
		}
		var latest struct{ AggregateID string }
		result := tx.Raw(`
			SELECT aggregate_id FROM event_outbox
			WHERE aggregate = ? AND event = ?
			ORDER BY created_at DESC, id DESC LIMIT 1`, first.Aggregate, first.Event).Scan(&latest)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected > 0 && latest.AggregateID == first.AggregateID {
			return nil
		}
		for _, event := range events {
			// clock_timestamp() reflects lock acquisition order; now() is pinned to
			// transaction start and can make a lock waiter look older than its predecessor.
			if result := tx.Exec(`
				INSERT INTO event_outbox (
					id, aggregate, aggregate_id, event, payload, attempt,
					next_attempt_at, created_at
				) VALUES (?, ?, ?, ?, ?::jsonb, 0, ?, clock_timestamp())`,
				event.ID, event.Aggregate, event.AggregateID, event.Event, []byte(event.Payload),
				event.NextAttemptAt,
			); result.Error != nil {
				return fmt.Errorf("insert operational notification part: %w", result.Error)
			}
		}
		return nil
	})
}

func notificationEventLockKey(aggregate, event string) string {
	return fmt.Sprintf("%d:%s%s", len(aggregate), aggregate, event)
}
