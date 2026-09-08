package data

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const balanceAlertDeliveryFailed = "delivery_failed"

var errBalanceAlertNoRecipients = errors.New("balance alert has no eligible recipients")

func (m *balanceAlertOutboxMailer) EnsureBalanceAlertIssuances(ctx context.Context, now time.Time) (int, error) {
	var wallets []Wallet
	if err := m.data.primaryDB().WithContext(ctx).
		Table("wallets w").Select("w.*").
		Joins("LEFT JOIN balance_alert_notification_states s ON s.workspace_id = w.workspace_id").
		Where("w.balance_alert_usd_cents > 0 OR s.is_below = true").
		Find(&wallets).Error; err != nil {
		return 0, err
	}
	created := 0
	var scanErr error
	for i := range wallets {
		workspaceID := wallets[i].WorkspaceID
		createdForWallet := false
		err := m.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var wallet Wallet
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
				Where("workspace_id = ?", workspaceID).First(&wallet).Error; err != nil {
				return err
			}
			seed := BalanceAlertNotificationState{WorkspaceID: workspaceID, UpdatedAt: now}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&seed).Error; err != nil {
				return err
			}
			var state BalanceAlertNotificationState
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
				Where("workspace_id = ?", workspaceID).First(&state).Error; err != nil {
				return err
			}
			wasBelow := state.IsBelow
			if wallet.BalanceAlertUsdCents <= 0 || wallet.BalanceUsdCents >= wallet.BalanceAlertUsdCents {
				nextState, _ := advanceBalanceAlertState(wallet, state, now)
				if err := tx.Model(&BalanceAlertNotificationState{}).
					Where("workspace_id = ?", workspaceID).
					Updates(map[string]any{
						"cycle_no": nextState.CycleNo, "is_below": nextState.IsBelow,
						"notification_count": nextState.NotificationCount,
						"last_issued_at":     nextState.LastIssuedAt, "updated_at": now,
					}).Error; err != nil {
					return err
				}
				if wasBelow {
					return cancelPendingBalanceAlertIssuances(tx, workspaceID, now, "alert_recovered")
				}
				return nil
			}
			if state.IsBelow && state.NotificationCount > 0 {
				var latest BalanceAlertNotificationIssuance
				if err := tx.Where(
					"workspace_id = ? AND cycle_no = ? AND sequence = ?",
					workspaceID, state.CycleNo, state.NotificationCount,
				).First(&latest).Error; err != nil {
					legacySeed := errors.Is(err, gorm.ErrRecordNotFound) &&
						state.CycleNo == 1 &&
						state.NotificationCount == 1 &&
						state.LastIssuedAt != nil
					if !legacySeed {
						return err
					}
				} else {
					anchor, terminal := balanceAlertIssuanceAnchor(&latest)
					if !terminal {
						return nil
					}
					state.LastIssuedAt = anchor
				}
			}
			nextState, shouldIssue := advanceBalanceAlertState(wallet, state, now)
			if !shouldIssue {
				if err := tx.Model(&BalanceAlertNotificationState{}).
					Where("workspace_id = ?", workspaceID).
					Updates(map[string]any{
						"cycle_no": nextState.CycleNo, "is_below": nextState.IsBelow,
						"notification_count": nextState.NotificationCount,
						"last_issued_at":     nextState.LastIssuedAt, "updated_at": now,
					}).Error; err != nil {
					return err
				}
				if wasBelow && !nextState.IsBelow {
					return cancelPendingBalanceAlertIssuances(tx, workspaceID, now, "alert_recovered")
				}
				return nil
			}
			hasRecipients, err := hasBalanceAlertRecipients(tx, workspaceID)
			if err != nil {
				return err
			}
			if !hasRecipients {
				return nil
			}
			sequence := nextState.NotificationCount
			issuance := BalanceAlertNotificationIssuance{
				WorkspaceID: workspaceID, CycleNo: nextState.CycleNo, Sequence: sequence,
				BalanceUsdCents: wallet.BalanceUsdCents, BalanceAlertUsdCents: wallet.BalanceAlertUsdCents,
				NextAttemptAt: now, CreatedAt: now,
			}
			result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&issuance)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected == 0 {
				return nil
			}
			createdForWallet = true
			return tx.Model(&BalanceAlertNotificationState{}).
				Where("workspace_id = ?", workspaceID).
				Updates(map[string]any{
					"cycle_no": nextState.CycleNo, "is_below": true,
					"notification_count": sequence, "last_issued_at": nextState.LastIssuedAt, "updated_at": now,
				}).Error
		})
		if err != nil {
			scanErr = errors.Join(scanErr, fmt.Errorf("workspace %d: %w", workspaceID, err))
		} else if createdForWallet {
			created++
		}
	}
	return created, scanErr
}

func advanceBalanceAlertState(wallet Wallet, state BalanceAlertNotificationState, now time.Time) (BalanceAlertNotificationState, bool) {
	if wallet.BalanceAlertUsdCents <= 0 || wallet.BalanceUsdCents >= wallet.BalanceAlertUsdCents {
		state.IsBelow = false
		state.NotificationCount = 0
		state.LastIssuedAt = nil
		return state, false
	}
	if !state.IsBelow {
		state.CycleNo++
		state.IsBelow = true
		state.NotificationCount = 0
		state.LastIssuedAt = nil
	}
	bizWallet := &biz.Wallet{
		BalanceAlertNotificationIntervalHours: wallet.BalanceAlertNotificationIntervalHours,
		BalanceAlertNotificationMaxCount:      wallet.BalanceAlertNotificationMaxCount,
	}
	if state.NotificationCount >= bizWallet.EffectiveBalanceAlertNotificationMaxCount() {
		return state, false
	}
	if state.LastIssuedAt != nil &&
		state.LastIssuedAt.Add(time.Duration(bizWallet.EffectiveBalanceAlertNotificationIntervalHours())*time.Hour).After(now) {
		return state, false
	}
	state.NotificationCount++
	return state, true
}

func balanceAlertIssuanceAnchor(issuance *BalanceAlertNotificationIssuance) (*time.Time, bool) {
	if issuance == nil {
		return nil, true
	}
	if issuance.ProcessedAt != nil {
		return issuance.ProcessedAt, true
	}
	if issuance.FailedAt != nil {
		return issuance.FailedAt, true
	}
	return nil, false
}

func cancelPendingBalanceAlertIssuances(tx *gorm.DB, workspaceID int64, now time.Time, reason string) error {
	return tx.Model(&BalanceAlertNotificationIssuance{}).
		Where("workspace_id = ? AND processed_at IS NULL AND failed_at IS NULL", workspaceID).
		Updates(map[string]any{"failed_at": now, "last_error": reason}).Error
}

func hasBalanceAlertRecipients(tx *gorm.DB, workspaceID int64) (bool, error) {
	var exists bool
	err := tx.Raw(`
SELECT EXISTS (
	SELECT 1
	FROM workspaces ws
	JOIN workspace_members wm ON wm.workspace_id = ws.id
		AND wm.status = 'active' AND wm.removed_at IS NULL AND wm.user_id IS NOT NULL
	JOIN users u ON u.id = wm.user_id AND u.status = 'active'
	WHERE ws.id = ?
		AND (
			(ws.type = 'enterprise' AND wm.role = 'admin')
			OR (ws.type = 'personal' AND wm.user_id = ws.owner_user_id AND wm.role = 'owner')
		)
)`, workspaceID).Scan(&exists).Error
	return exists, err
}

func (m *balanceAlertOutboxMailer) ProcessNextBalanceAlertIssuance(ctx context.Context) ([]int64, bool, error) {
	var notified []int64
	processed := false
	var deliveryErr error
	txErr := m.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var candidate BalanceAlertNotificationIssuance
		err := tx.
			Where("processed_at IS NULL AND failed_at IS NULL AND next_attempt_at <= ?", time.Now()).
			Order("next_attempt_at, created_at, workspace_id, cycle_no, sequence").First(&candidate).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		var wallet Wallet
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("workspace_id = ?", candidate.WorkspaceID).First(&wallet).Error; err != nil {
			return err
		}
		var state BalanceAlertNotificationState
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("workspace_id = ?", candidate.WorkspaceID).First(&state).Error; err != nil {
			return err
		}
		var issuance BalanceAlertNotificationIssuance
		err = tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).
			Where(
				"workspace_id = ? AND cycle_no = ? AND sequence = ? AND processed_at IS NULL AND failed_at IS NULL AND next_attempt_at <= ?",
				candidate.WorkspaceID, candidate.CycleNo, candidate.Sequence, time.Now(),
			).First(&issuance).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		processed = true
		if wallet.BalanceAlertUsdCents <= 0 || wallet.BalanceUsdCents >= wallet.BalanceAlertUsdCents {
			now := time.Now()
			if err := tx.Model(&BalanceAlertNotificationState{}).
				Where("workspace_id = ?", issuance.WorkspaceID).
				Updates(map[string]any{
					"is_below": false, "notification_count": 0,
					"last_issued_at": nil, "updated_at": now,
				}).Error; err != nil {
				return err
			}
			return cancelPendingBalanceAlertIssuances(
				tx, issuance.WorkspaceID, now, "alert_recovered")
		}
		notified, deliveryErr = m.deliverBalanceAlertIssuance(tx, &issuance)
		if deliveryErr != nil {
			if errors.Is(deliveryErr, errBalanceAlertNoRecipients) {
				deliveryErr = nil
				return tx.Model(&BalanceAlertNotificationIssuance{}).
					Where("workspace_id = ? AND cycle_no = ? AND sequence = ?",
						issuance.WorkspaceID, issuance.CycleNo, issuance.Sequence).
					Updates(map[string]any{
						"next_attempt_at": time.Now().Add(30 * time.Minute),
						"last_error":      "no_recipients",
					}).Error
			}
			return recordBalanceAlertDeliveryFailure(tx, &issuance, time.Now())
		}
		return tx.Model(&BalanceAlertNotificationIssuance{}).
			Where("workspace_id = ? AND cycle_no = ? AND sequence = ?",
				issuance.WorkspaceID, issuance.CycleNo, issuance.Sequence).
			Updates(map[string]any{"processed_at": time.Now(), "last_error": nil}).Error
	})
	if txErr != nil {
		return nil, false, txErr
	}
	return notified, processed, deliveryErr
}

func (m *balanceAlertOutboxMailer) deliverBalanceAlertIssuance(tx *gorm.DB, issuance *BalanceAlertNotificationIssuance) ([]int64, error) {
	var workspace Workspace
	if err := tx.Where("id = ?", issuance.WorkspaceID).First(&workspace).Error; err != nil {
		return nil, err
	}
	type recipient struct {
		UserID int64
		Email  string
	}
	var recipients []recipient
	query := tx.Table("workspace_members wm").
		Select("wm.user_id, u.email").
		Joins("JOIN users u ON u.id = wm.user_id AND u.status = 'active'").
		Where("wm.workspace_id = ? AND wm.status = 'active' AND wm.removed_at IS NULL AND wm.user_id IS NOT NULL",
			issuance.WorkspaceID)
	if workspace.Type == biz.WorkspaceTypeEnterprise {
		query = query.Where("wm.role = ?", biz.RoleAdmin)
	} else {
		query = query.Where("wm.user_id = ? AND wm.role = ?", workspace.OwnerUserID, biz.RoleOwner)
	}
	if err := query.Order("wm.user_id").Scan(&recipients).Error; err != nil {
		return nil, err
	}
	if len(recipients) == 0 {
		return nil, errBalanceAlertNoRecipients
	}

	sourceRef := fmt.Sprintf("balance-alert:%d:%d:%d", issuance.WorkspaceID, issuance.CycleNo, issuance.Sequence)
	title, _ := json.Marshal(map[string]string{"en": "Balance below alert threshold", "zh": "余额低于告警阈值"})
	body, _ := json.Marshal(map[string]string{
		"en": fmt.Sprintf("%s balance is $%.2f, below the $%.2f alert threshold.", workspace.Label, float64(issuance.BalanceUsdCents)/100, float64(issuance.BalanceAlertUsdCents)/100),
		"zh": fmt.Sprintf("%s 余额为 $%.2f，已低于 $%.2f 告警阈值。", workspace.Label, float64(issuance.BalanceUsdCents)/100, float64(issuance.BalanceAlertUsdCents)/100),
	})
	cta, _ := json.Marshal(map[string]any{
		"href": "/console/billing", "label": map[string]string{"zh": "去充值", "en": "Top up"},
	})
	expiresAt := time.Now().Add(7 * 24 * time.Hour)
	var notified []int64
	var deliveryErr error
	for index, recipient := range recipients {
		workspaceID := issuance.WorkspaceID
		site := Notification{
			ID: idcodec.New(), UserID: recipient.UserID, WorkspaceID: &workspaceID, SourceRef: &sourceRef,
			Kind: "low_balance", Severity: "warn", Title: title, Body: body, CTA: cta, CreatedAt: time.Now(),
		}
		siteCreated, err := createBalanceAlertSiteNotification(
			tx, &site, fmt.Sprintf("balance_site_%d", index))
		if err != nil {
			deliveryErr = errors.Join(deliveryErr, fmt.Errorf("site user %d: %w", recipient.UserID, err))
		} else if siteCreated {
			notified = append(notified, recipient.UserID)
		}

		mailSourceRef := sourceRef + ":" + strconv.FormatInt(recipient.UserID, 10)
		event, err := buildMailOutboxEvent(m.crypt, biz.MailIntent{
			Kind: mailKindLowBalance, To: recipient.Email, SourceRef: mailSourceRef,
			ExpiresAt: expiresAt, Timezone: biz.WorkspaceTimezoneOrDefault(workspace.Timezone),
			Vars: map[string]string{
				"workspace_label":         workspace.Label,
				"balance_usd_cents":       strconv.FormatInt(issuance.BalanceUsdCents, 10),
				"balance_alert_usd_cents": strconv.FormatInt(issuance.BalanceAlertUsdCents, 10),
			},
		})
		if err != nil {
			deliveryErr = errors.Join(deliveryErr, fmt.Errorf("mail user %d: %w", recipient.UserID, err))
			continue
		}
		if err := enqueueBalanceAlertMail(
			tx,
			mailSourceRef,
			expiresAt,
			&EventOutbox{
				ID: event.ID, Aggregate: event.Aggregate, AggregateID: mailSourceRef,
				Event: event.Event, Payload: event.Payload, NextAttemptAt: event.NextAttemptAt,
				CreatedAt: time.Now(),
			},
			fmt.Sprintf("balance_mail_%d", index),
		); err != nil {
			deliveryErr = errors.Join(deliveryErr, fmt.Errorf("mail user %d: %w", recipient.UserID, err))
		}
	}
	return notified, deliveryErr
}

func createBalanceAlertSiteNotification(tx *gorm.DB, site *Notification, savepoint string) (bool, error) {
	if err := tx.SavePoint(savepoint).Error; err != nil {
		return false, err
	}
	result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(site)
	if result.Error != nil {
		if rollbackErr := tx.RollbackTo(savepoint).Error; rollbackErr != nil {
			return false, errors.Join(result.Error, rollbackErr)
		}
		return false, result.Error
	}
	return result.RowsAffected > 0, nil
}

func enqueueBalanceAlertMail(
	tx *gorm.DB,
	sourceRef string,
	expiresAt time.Time,
	event *EventOutbox,
	savepoint string,
) error {
	if err := tx.SavePoint(savepoint).Error; err != nil {
		return err
	}
	dedupe := tx.Exec(`INSERT INTO email_dedupe (dedupe_key, sent_at, expires_at)
VALUES (?, now(), ?) ON CONFLICT (dedupe_key) DO NOTHING`, sourceRef, expiresAt)
	if dedupe.Error != nil {
		if rollbackErr := tx.RollbackTo(savepoint).Error; rollbackErr != nil {
			return errors.Join(dedupe.Error, rollbackErr)
		}
		return dedupe.Error
	}
	if dedupe.RowsAffected == 0 {
		return nil
	}
	if err := tx.Create(event).Error; err != nil {
		if rollbackErr := tx.RollbackTo(savepoint).Error; rollbackErr != nil {
			return errors.Join(err, rollbackErr)
		}
		return err
	}
	return nil
}

func recordBalanceAlertDeliveryFailure(tx *gorm.DB, issuance *BalanceAlertNotificationIssuance, now time.Time) error {
	attempt := issuance.Attempt + 1
	updates := map[string]any{"attempt": attempt, "last_error": balanceAlertDeliveryFailed}
	if attempt >= monthlyBudgetMaxAttempts {
		updates["failed_at"] = now
	} else {
		updates["next_attempt_at"] = now.Add(monthlyBudgetRetryDelay(attempt))
	}
	return tx.Model(&BalanceAlertNotificationIssuance{}).
		Where("workspace_id = ? AND cycle_no = ? AND sequence = ?",
			issuance.WorkspaceID, issuance.CycleNo, issuance.Sequence).
		Updates(updates).Error
}
