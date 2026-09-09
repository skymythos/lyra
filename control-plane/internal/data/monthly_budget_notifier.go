package data

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/configcrypt"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const mailKindMonthlyBudgetThreshold = "billing.monthly_budget_threshold"

const (
	monthlyBudgetMaxAttempts    = 5
	monthlyBudgetDeliveryFailed = "delivery_failed"
	monthlyBudgetSuperseded     = "superseded"
)

var monthlyBudgetStages = [...]int{80, 100}

type monthlyBudgetNotificationRepo struct {
	data  *Data
	crypt *configcrypt.Manager
}

func NewMonthlyBudgetNotificationRepo(data *Data, crypt *configcrypt.Manager) biz.MonthlyBudgetNotificationRepo {
	return &monthlyBudgetNotificationRepo{data: data, crypt: crypt}
}

func (r *monthlyBudgetNotificationRepo) EnsureMonthlyBudgetIssuances(ctx context.Context, now time.Time) (int, error) {
	type candidate struct {
		WorkspaceID           int64
		WorkspaceType         string
		Timezone              string
		MonthlyBudgetUsdCents *int64
	}
	var candidates []candidate
	if err := r.data.primaryDB().WithContext(ctx).
		Table("usage_guards AS ug").
		Select(`ug.workspace_id, ug.monthly_budget_usd_cents,
			ws.type AS workspace_type, ws.timezone`).
		Joins("JOIN workspaces AS ws ON ws.id = ug.workspace_id").
		Where("ug.monthly_budget_usd_cents > 0").
		Order("ug.workspace_id").
		Scan(&candidates).Error; err != nil {
		return 0, err
	}
	created := 0
	var scanErr error
	for i := range candidates {
		item := &candidates[i]
		if item.MonthlyBudgetUsdCents == nil {
			continue
		}
		window, err := biz.ResolveWorkspaceMonth(now, item.Timezone)
		if err != nil {
			scanErr = errors.Join(scanErr, fmt.Errorf("workspace %d month: %w", item.WorkspaceID, err))
			continue
		}
		spend, err := currentWorkspaceMonthSpendUsdCents(
			r.data.primaryDB().WithContext(ctx), item.WorkspaceID, item.WorkspaceType, window)
		if err != nil {
			scanErr = errors.Join(scanErr, fmt.Errorf("workspace %d spend: %w", item.WorkspaceID, err))
			continue
		}
		for _, stage := range reachedMonthlyBudgetStages(spend, *item.MonthlyBudgetUsdCents) {
			stageSnapshot := stage
			timezoneSnapshot := window.Timezone
			rangeStart, rangeEnd := window.RangeStart, window.RangeEnd
			row := MonthlyBudgetNotificationIssuance{
				WorkspaceID: item.WorkspaceID, PeriodStart: window.PeriodStart, Sequence: stage,
				StagePercent: &stageSnapshot, Timezone: &timezoneSnapshot,
				RangeStart: &rangeStart, RangeEnd: &rangeEnd,
				BudgetUsdCents: *item.MonthlyBudgetUsdCents, NotificationPercent: stage,
				SpendUsdCents: spend, NextAttemptAt: now.UTC(), CreatedAt: now.UTC(),
			}
			res := r.data.primaryDB().WithContext(ctx).
				Clauses(clause.OnConflict{DoNothing: true}).Create(&row)
			if res.Error != nil {
				scanErr = errors.Join(scanErr, fmt.Errorf("workspace %d stage %d: %w", item.WorkspaceID, stage, res.Error))
				continue
			}
			created += int(res.RowsAffected)
		}
	}
	return created, scanErr
}

func budgetNotificationThreshold(budget int64, percent int) int64 {
	whole := budget / 100
	remainder := budget % 100
	return whole*int64(percent) + (remainder*int64(percent)+99)/100
}

func reachedMonthlyBudgetStages(spend, budget int64) []int {
	if budget <= 0 {
		return nil
	}
	stages := make([]int, 0, len(monthlyBudgetStages))
	for _, stage := range monthlyBudgetStages {
		if spend >= budgetNotificationThreshold(budget, stage) {
			stages = append(stages, stage)
		}
	}
	return stages
}

func currentWorkspaceMonthSpendUsdCents(
	db *gorm.DB,
	workspaceID int64,
	workspaceType string,
	window biz.WorkspaceMonthWindow,
) (int64, error) {
	table, err := usageTableForType(workspaceType)
	if err != nil {
		return 0, err
	}
	var total int64
	err = db.Table(table).
		Where("workspace_id = ? AND (ok = true OR (usage_report_schema_version = 3 AND tool_billing_status = 'settled' AND tool_cost_usd > 0)) AND (settled = true OR tool_billing_status = 'settled') AND ts >= ? AND ts < ?",
			workspaceID, window.RangeStart, window.RangeEnd).
		Select("LEAST(ROUND(COALESCE(SUM(cost_usd), 0) * 100), 9223372036854775807)::bigint").
		Scan(&total).Error
	return total, err
}

func currentWorkspaceMonth(
	db *gorm.DB,
	workspaceID int64,
	now time.Time,
) (Workspace, biz.WorkspaceMonthWindow, int64, error) {
	var workspace Workspace
	if err := db.Where("id = ?", workspaceID).First(&workspace).Error; err != nil {
		return Workspace{}, biz.WorkspaceMonthWindow{}, 0, err
	}
	window, err := biz.ResolveWorkspaceMonth(now, workspace.Timezone)
	if err != nil {
		return Workspace{}, biz.WorkspaceMonthWindow{}, 0, err
	}
	spend, err := currentWorkspaceMonthSpendUsdCents(db, workspaceID, workspace.Type, window)
	return workspace, window, spend, err
}

func (r *monthlyBudgetNotificationRepo) ProcessNextMonthlyBudgetIssuance(ctx context.Context) ([]int64, bool, error) {
	var notified []int64
	processed := false
	var deliveryErr error
	txErr := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var issuance MonthlyBudgetNotificationIssuance
		err := tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).
			Where("processed_at IS NULL AND failed_at IS NULL AND next_attempt_at <= ?", time.Now()).
			Order("next_attempt_at, created_at, workspace_id, sequence ASC").First(&issuance).Error
		if err == gorm.ErrRecordNotFound {
			return nil
		}
		if err != nil {
			return err
		}
		processed = true
		stage, fixedStage := fixedMonthlyBudgetStage(&issuance)
		if !fixedStage {
			return markMonthlyBudgetIssuanceSuperseded(tx, &issuance, time.Now())
		}
		var guard UsageGuards
		guardErr := tx.Clauses(clause.Locking{Strength: "SHARE"}).
			Where("workspace_id = ?", issuance.WorkspaceID).First(&guard).Error
		if guardErr != nil && !errors.Is(guardErr, gorm.ErrRecordNotFound) {
			return guardErr
		}
		if errors.Is(guardErr, gorm.ErrRecordNotFound) ||
			guard.MonthlyBudgetUsdCents == nil || *guard.MonthlyBudgetUsdCents <= 0 {
			return deleteMonthlyBudgetIssuance(tx, &issuance)
		}
		var workspace Workspace
		if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).
			Where("id = ?", issuance.WorkspaceID).First(&workspace).Error; err != nil {
			return err
		}
		window, err := biz.ResolveWorkspaceMonth(time.Now(), workspace.Timezone)
		if err != nil {
			return err
		}
		if !issuance.PeriodStart.Equal(window.PeriodStart) {
			return markMonthlyBudgetIssuanceSuperseded(tx, &issuance, time.Now())
		}
		spend, err := currentWorkspaceMonthSpendUsdCents(
			tx, issuance.WorkspaceID, workspace.Type, window)
		if err != nil {
			return err
		}
		if spend < budgetNotificationThreshold(*guard.MonthlyBudgetUsdCents, stage) {
			// No delivery has been committed yet. Remove the stale claim so
			// a later crossing in the same month can claim the stage again.
			return deleteMonthlyBudgetIssuance(tx, &issuance)
		}
		timezoneSnapshot := window.Timezone
		rangeStart, rangeEnd := window.RangeStart, window.RangeEnd
		issuance.Timezone = &timezoneSnapshot
		issuance.RangeStart = &rangeStart
		issuance.RangeEnd = &rangeEnd
		issuance.BudgetUsdCents = *guard.MonthlyBudgetUsdCents
		issuance.NotificationPercent = stage
		issuance.SpendUsdCents = spend
		if err := tx.Model(&MonthlyBudgetNotificationIssuance{}).
			Where("workspace_id = ? AND period_start = ? AND sequence = ?",
				issuance.WorkspaceID, issuance.PeriodStart, issuance.Sequence).
			Updates(map[string]any{
				"timezone": timezoneSnapshot, "range_start": rangeStart, "range_end": rangeEnd,
				"budget_usd_cents":     issuance.BudgetUsdCents,
				"notification_percent": stage, "spend_usd_cents": spend,
			}).Error; err != nil {
			return err
		}
		if err := tx.SavePoint("monthly_budget_delivery").Error; err != nil {
			return err
		}
		notified, deliveryErr = r.deliverMonthlyBudgetIssuance(tx, &issuance, &workspace)
		if deliveryErr != nil {
			notified = nil
			if err := tx.RollbackTo("monthly_budget_delivery").Error; err != nil {
				return err
			}
			return recordMonthlyBudgetDeliveryFailure(tx, &issuance, time.Now())
		}
		now := time.Now()
		return tx.Model(&MonthlyBudgetNotificationIssuance{}).
			Where("workspace_id = ? AND period_start = ? AND sequence = ?", issuance.WorkspaceID, issuance.PeriodStart, issuance.Sequence).
			Updates(map[string]any{
				"processed_at": now,
				"last_error":   nil,
			}).Error
	})
	if txErr != nil {
		return nil, false, txErr
	}
	return notified, processed, deliveryErr
}

func fixedMonthlyBudgetStage(issuance *MonthlyBudgetNotificationIssuance) (int, bool) {
	if issuance == nil || issuance.StagePercent == nil {
		return 0, false
	}
	stage := *issuance.StagePercent
	return stage, stage == monthlyBudgetStages[0] || stage == monthlyBudgetStages[1]
}

func deleteMonthlyBudgetIssuance(tx *gorm.DB, issuance *MonthlyBudgetNotificationIssuance) error {
	return tx.Where("workspace_id = ? AND period_start = ? AND sequence = ?",
		issuance.WorkspaceID, issuance.PeriodStart, issuance.Sequence).
		Delete(&MonthlyBudgetNotificationIssuance{}).Error
}

func markMonthlyBudgetIssuanceSuperseded(tx *gorm.DB, issuance *MonthlyBudgetNotificationIssuance, now time.Time) error {
	return tx.Model(&MonthlyBudgetNotificationIssuance{}).
		Where("workspace_id = ? AND period_start = ? AND sequence = ?",
			issuance.WorkspaceID, issuance.PeriodStart, issuance.Sequence).
		Updates(map[string]any{"failed_at": now, "last_error": monthlyBudgetSuperseded}).Error
}

func (r *monthlyBudgetNotificationRepo) deliverMonthlyBudgetIssuance(
	tx *gorm.DB,
	issuance *MonthlyBudgetNotificationIssuance,
	workspace *Workspace,
) ([]int64, error) {
	var notified []int64
	if workspace == nil {
		return nil, fmt.Errorf("monthly budget workspace is required")
	}
	type recipient struct {
		UserID int64
		Email  string
	}
	var recipients []recipient
	recipientsQuery := tx.Table("workspace_members wm").
		Select("wm.user_id, u.email").
		Joins("JOIN users u ON u.id = wm.user_id AND u.status = 'active'").
		Where("wm.workspace_id = ? AND wm.status = 'active' AND wm.removed_at IS NULL AND wm.user_id IS NOT NULL",
			issuance.WorkspaceID)
	if workspace.Type == biz.WorkspaceTypeEnterprise {
		recipientsQuery = recipientsQuery.Where("wm.role IN ?", monthlyBudgetRecipientRoles(workspace.Type))
	} else {
		recipientsQuery = recipientsQuery.Where("wm.user_id = ? AND wm.role = ?", workspace.OwnerUserID, monthlyBudgetRecipientRoles(workspace.Type)[0])
	}
	if err := recipientsQuery.Order("wm.user_id").Scan(&recipients).Error; err != nil {
		return nil, err
	}

	stage, _ := fixedMonthlyBudgetStage(issuance)
	sourceRef := fmt.Sprintf("monthly-budget:%d:%s:%d", issuance.WorkspaceID, issuance.PeriodStart.UTC().Format("2006-01"), stage)
	title, _ := json.Marshal(map[string]string{
		"zh": "月度消费达到预算通知阈值",
		"en": "Monthly spend reached the budget notification threshold",
	})
	body, _ := json.Marshal(map[string]string{
		"zh": fmt.Sprintf("%s 本月消费已达到预算的 %d%%（$%.2f / $%.2f）。",
			workspace.Label, stage, float64(issuance.SpendUsdCents)/100, float64(issuance.BudgetUsdCents)/100),
		"en": fmt.Sprintf("%s monthly spend reached %d%% of its budget ($%.2f / $%.2f).",
			workspace.Label, stage, float64(issuance.SpendUsdCents)/100, float64(issuance.BudgetUsdCents)/100),
	})
	cta, _ := json.Marshal(map[string]any{
		"href":  "/console/billing#budget-monitoring",
		"label": map[string]string{"zh": "查看月度预算", "en": "View monthly budget"},
	})
	if issuance.RangeEnd == nil {
		return nil, fmt.Errorf("monthly budget issuance range end is required")
	}
	expiresAt := issuance.RangeEnd.Add(24 * time.Hour)
	for _, recipient := range recipients {
		workspaceID := issuance.WorkspaceID
		site := Notification{
			ID: idcodec.New(), UserID: recipient.UserID, WorkspaceID: &workspaceID, SourceRef: &sourceRef,
			Kind: "monthly_budget_threshold", Severity: "warn", Title: title, Body: body, CTA: cta,
			CreatedAt: time.Now(),
		}
		result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&site)
		if result.Error != nil {
			return nil, result.Error
		}
		if result.RowsAffected > 0 {
			notified = append(notified, recipient.UserID)
		}

		mailSourceRef := sourceRef + ":" + strconv.FormatInt(recipient.UserID, 10)
		event, err := buildMailOutboxEvent(r.crypt, biz.MailIntent{
			Kind: mailKindMonthlyBudgetThreshold, To: recipient.Email, SourceRef: mailSourceRef,
			ExpiresAt: expiresAt, Timezone: biz.WorkspaceTimezoneOrDefault(monthlyBudgetTimezone(issuance)),
			Vars: monthlyBudgetMailVars(workspace.Label, issuance),
		})
		if err != nil {
			return nil, err
		}
		dedupe := tx.Exec(`INSERT INTO email_dedupe (dedupe_key, sent_at, expires_at)
VALUES (?, now(), ?) ON CONFLICT (dedupe_key) DO NOTHING`, mailSourceRef, expiresAt)
		if dedupe.Error != nil {
			return nil, dedupe.Error
		}
		if dedupe.RowsAffected > 0 {
			if err := tx.Create(&EventOutbox{
				ID: event.ID, Aggregate: event.Aggregate, AggregateID: mailSourceRef,
				Event: event.Event, Payload: event.Payload, NextAttemptAt: event.NextAttemptAt,
				CreatedAt: time.Now(),
			}).Error; err != nil {
				return nil, err
			}
		}
	}
	return notified, nil
}

func recordMonthlyBudgetDeliveryFailure(tx *gorm.DB, issuance *MonthlyBudgetNotificationIssuance, now time.Time) error {
	attempt := issuance.Attempt + 1
	updates := map[string]any{
		"attempt":    attempt,
		"last_error": monthlyBudgetDeliveryFailed,
	}
	if attempt >= monthlyBudgetMaxAttempts {
		updates["failed_at"] = now
	} else {
		updates["next_attempt_at"] = now.Add(monthlyBudgetRetryDelay(attempt))
	}
	return tx.Model(&MonthlyBudgetNotificationIssuance{}).
		Where("workspace_id = ? AND period_start = ? AND sequence = ?", issuance.WorkspaceID, issuance.PeriodStart, issuance.Sequence).
		Updates(updates).Error
}

func monthlyBudgetRetryDelay(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	return 5 * time.Minute * time.Duration(1<<min(attempt-1, 3))
}

func monthlyBudgetRecipientRoles(workspaceType string) []string {
	if workspaceType == biz.WorkspaceTypeEnterprise {
		return []string{biz.RoleAdmin, biz.RoleManager}
	}
	return []string{biz.RoleOwner}
}

func monthlyBudgetMailVars(workspaceLabel string, issuance *MonthlyBudgetNotificationIssuance) map[string]string {
	stage, _ := fixedMonthlyBudgetStage(issuance)
	return map[string]string{
		"workspace_label":          workspaceLabel,
		"period_start":             issuance.PeriodStart.UTC().Format("2006-01-02"),
		"monthly_budget_usd_cents": strconv.FormatInt(issuance.BudgetUsdCents, 10),
		"month_spend_usd_cents":    strconv.FormatInt(issuance.SpendUsdCents, 10),
		"notification_percent":     strconv.Itoa(stage),
	}
}

func monthlyBudgetTimezone(issuance *MonthlyBudgetNotificationIssuance) string {
	if issuance == nil || issuance.Timezone == nil {
		return ""
	}
	return *issuance.Timezone
}
