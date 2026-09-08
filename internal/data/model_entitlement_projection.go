package data

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"gorm.io/gorm"
)

const modelEntitlementProjectionAggregate = "model_entitlement_projection"

type modelEntitlementProjectionPayload struct {
	WorkspaceID int64 `json:"workspace_id"`
}

func enqueueModelEntitlementProjection(tx *gorm.DB, workspaceID int64) error {
	payload, err := json.Marshal(modelEntitlementProjectionPayload{WorkspaceID: workspaceID})
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	return tx.Create(&EventOutbox{
		ID: idcodec.New(), Aggregate: modelEntitlementProjectionAggregate,
		AggregateID: strconv.FormatInt(workspaceID, 10), Event: "model.entitlement.changed",
		Payload: payload, NextAttemptAt: now, CreatedAt: now,
	}).Error
}

type modelEntitlementProjectionRepo struct{ data *Data }

func NewModelEntitlementProjectionRepo(data *Data) biz.ModelEntitlementProjectionRepo {
	return &modelEntitlementProjectionRepo{data: data}
}

func (r *modelEntitlementProjectionRepo) ClaimModelEntitlementProjections(ctx context.Context, limit int) ([]biz.ModelEntitlementProjectionEvent, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	var rows []EventOutbox
	err := r.data.primaryDB().WithContext(ctx).Raw(`
		WITH claimed AS (
			SELECT id FROM event_outbox
			WHERE aggregate = ? AND processed_at IS NULL AND next_attempt_at <= now()
			ORDER BY id LIMIT ? FOR UPDATE SKIP LOCKED
		)
		UPDATE event_outbox AS e
		SET next_attempt_at = now() + interval '30 seconds'
		FROM claimed WHERE e.id = claimed.id
		RETURNING e.*`, modelEntitlementProjectionAggregate, limit).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	events := make([]biz.ModelEntitlementProjectionEvent, 0, len(rows))
	for _, row := range rows {
		var payload modelEntitlementProjectionPayload
		if err := json.Unmarshal(row.Payload, &payload); err != nil || payload.WorkspaceID <= 0 {
			events = append(events, biz.ModelEntitlementProjectionEvent{ID: row.ID, InvalidPayload: true})
			continue
		}
		events = append(events, biz.ModelEntitlementProjectionEvent{ID: row.ID, WorkspaceID: payload.WorkspaceID})
	}
	return events, nil
}

func (r *modelEntitlementProjectionRepo) CompleteModelEntitlementProjection(ctx context.Context, eventID int64) error {
	result := r.data.primaryDB().WithContext(ctx).Model(&EventOutbox{}).
		Where("id = ? AND aggregate = ? AND processed_at IS NULL", eventID, modelEntitlementProjectionAggregate).
		Update("processed_at", time.Now().UTC())
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return fmt.Errorf("model entitlement projection event %d not pending", eventID)
	}
	return nil
}

func (r *modelEntitlementProjectionRepo) RetryModelEntitlementProjection(ctx context.Context, eventID int64) error {
	result := r.data.primaryDB().WithContext(ctx).Model(&EventOutbox{}).
		Where("id = ? AND aggregate = ? AND processed_at IS NULL", eventID, modelEntitlementProjectionAggregate).
		Updates(map[string]any{
			"attempt":         gorm.Expr("attempt + 1"),
			"next_attempt_at": gorm.Expr("now() + LEAST(interval '5 minutes', interval '1 second' * power(2, LEAST(attempt, 8)))"),
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return fmt.Errorf("model entitlement projection event %d not pending", eventID)
	}
	return nil
}
