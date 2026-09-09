package data

import (
	"fmt"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"gorm.io/gorm"
)

type apiKeyChangeRecipient struct {
	Email          string
	WorkspaceLabel string
}

// appendAPIKeyChange materializes both delivery channels in the caller's API
// key mutation transaction. Returning an error aborts the key change as well.
func (r *apiKeyRepo) appendAPIKeyChange(tx *gorm.DB, key *APIKey, change *biz.APIKeyChange) (int64, error) {
	if change == nil || key == nil || key.OwnerUserID == nil || *key.OwnerUserID == 0 || *key.OwnerUserID == change.ActorUserID {
		return 0, nil
	}
	var recipient apiKeyChangeRecipient
	err := tx.Table("workspaces AS w").
		Select("u.email, w.label AS workspace_label").
		Joins("JOIN workspace_members AS wm ON wm.workspace_id = w.id AND wm.user_id = ?", *key.OwnerUserID).
		Joins("JOIN users AS u ON u.id = wm.user_id").
		Where("w.id = ? AND w.type = ? AND wm.status = ? AND wm.removed_at IS NULL AND u.status = ?", key.WorkspaceID, biz.WorkspaceTypeEnterprise, biz.MemberActive, "active").
		Take(&recipient).Error
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return 0, nil
		}
		return 0, err
	}
	if recipient.Email == "" {
		return 0, fmt.Errorf("enterprise api key change recipient email is empty")
	}

	now := time.Now()
	delivery, err := biz.BuildAPIKeyChangeDelivery(toBizAPIKey(key), *change, biz.APIKeyChangeRecipient{
		UserID: *key.OwnerUserID, Email: recipient.Email, WorkspaceLabel: recipient.WorkspaceLabel,
	}, now)
	if err != nil {
		return 0, err
	}
	mailEvent, err := buildMailOutboxEvent(r.crypt, delivery.Mail)
	if err != nil {
		return 0, err
	}
	if err := tx.Create(&Notification{
		ID: idcodec.New(), UserID: delivery.Notification.UserID, WorkspaceID: &key.WorkspaceID,
		Kind: delivery.Notification.Kind, Severity: delivery.Notification.Severity,
		Title: delivery.Notification.Title, Body: delivery.Notification.Body, CTA: delivery.Notification.CTA, CreatedAt: now,
	}).Error; err != nil {
		return 0, err
	}
	if err := tx.Create(&EventOutbox{
		ID: mailEvent.ID, Aggregate: mailEvent.Aggregate, AggregateID: mailEvent.AggregateID,
		Event: mailEvent.Event, Payload: []byte(mailEvent.Payload), NextAttemptAt: mailEvent.NextAttemptAt, CreatedAt: now,
	}).Error; err != nil {
		return 0, err
	}
	return *key.OwnerUserID, nil
}
