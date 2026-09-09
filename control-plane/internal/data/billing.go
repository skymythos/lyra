package data

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type billingRepo struct {
	data *Data
	log  *log.Helper
}

// NewBillingRepo builds the billing repository.
func NewBillingRepo(data *Data, logger log.Logger) biz.BillingRepo {
	return &billingRepo{data: data, log: log.NewHelper(logger)}
}

func (r *billingRepo) GetWallet(ctx context.Context, workspaceID int64) (*biz.Wallet, error) {
	var m Wallet
	err := r.data.primaryDB().WithContext(ctx).Where("workspace_id = ?", workspaceID).First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return walletModelToBiz(&m), nil
}

func walletModelToBiz(m *Wallet) *biz.Wallet {
	w := &biz.Wallet{
		WorkspaceID:                           m.WorkspaceID,
		BalanceUsdCents:                       m.BalanceUsdCents,
		MonthSpendUsdCents:                    m.MonthSpendUsdCents,
		BalanceUSD:                            m.BalanceUSD,
		RefundableBalanceUSD:                  m.RefundableBalanceUSD,
		MonthSpendUSD:                         m.MonthSpendUSD,
		CreditLimitUSD:                        m.CreditLimitUSD,
		BalanceAlertUsdCents:                  m.BalanceAlertUsdCents,
		BalanceAlertNotificationIntervalHours: m.BalanceAlertNotificationIntervalHours,
		BalanceAlertNotificationMaxCount:      m.BalanceAlertNotificationMaxCount,
		Currency:                              m.Currency,
	}
	if m.BillingEmail != nil {
		w.BillingEmail = *m.BillingEmail
	}
	if m.TaxID != nil {
		w.TaxID = *m.TaxID
	}
	return w
}

func (r *billingRepo) SetCreditLimit(ctx context.Context, workspaceID int64, exact, reason string) (*biz.CreditLimitChange, error) {
	_ = reason // The operator-facing audit log is owned by tclaw-admin.
	var change *biz.CreditLimitChange
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var wallet Wallet
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("workspace_id = ?", workspaceID).
			First(&wallet).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		before := wallet.CreditLimitUSD
		if before == "" {
			before = "0"
		}
		if err := tx.Model(&Wallet{}).
			Where("workspace_id = ?", workspaceID).
			Updates(map[string]any{
				"credit_limit_usd": exact,
				"version":          gorm.Expr("version + 1"),
				"updated_at":       time.Now().UTC(),
			}).Error; err != nil {
			return err
		}
		wallet.CreditLimitUSD = exact
		if err := enqueueWalletAdmissionSync(tx, idcodec.New(), workspaceID); err != nil {
			return err
		}
		change = &biz.CreditLimitChange{
			WorkspaceID: workspaceID,
			BeforeUSD:   before,
			AfterUSD:    exact,
			Wallet:      walletModelToBiz(&wallet),
		}
		return nil
	})
	return change, err
}

func (r *billingRepo) AdjustBalance(ctx context.Context, workspaceID int64, deltaRaw, reason string) (*biz.BalanceChange, error) {
	_ = reason // The operator-facing audit log is owned by tclaw-admin.
	delta, err := money.ParseDecimal(deltaRaw)
	if err != nil {
		return nil, err
	}
	var change *biz.BalanceChange
	err = r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var wallet Wallet
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("workspace_id = ?", workspaceID).
			First(&wallet).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		beforeRaw := strings.TrimSpace(wallet.BalanceUSD)
		if beforeRaw == "" {
			beforeRaw = money.DecimalFromCoefficient(wallet.BalanceUsdCents, 2).String()
		}
		before, err := money.ParseDecimal(beforeRaw)
		if err != nil {
			return fmt.Errorf("invalid wallet balance for workspace %d: %w", workspaceID, err)
		}
		after, err := money.DecimalFromRat(new(big.Rat).Add(before.Rat(), delta.Rat()))
		if err != nil || !after.FitsNumeric(38, 18) {
			return fmt.Errorf("wallet balance adjustment exceeds numeric(38,18)")
		}
		refundableAfter := strings.TrimSpace(wallet.RefundableBalanceUSD)
		if refundableAfter == "" {
			refundableAfter = "0"
		}
		refundable, parseErr := money.ParseDecimal(refundableAfter)
		if parseErr != nil {
			return fmt.Errorf("invalid refundable wallet balance for workspace %d: %w", workspaceID, parseErr)
		}
		refundableAfter = refundable.String()
		if delta.Sign() < 0 {
			refundable, parseErr = money.DecimalFromRat(new(big.Rat).Add(refundable.Rat(), delta.Rat()))
			if parseErr != nil {
				return parseErr
			}
			if refundable.Sign() < 0 {
				refundable = money.DecimalFromInt64(0)
			}
			refundableAfter = refundable.String()
		}
		now := time.Now().UTC()
		result := tx.Model(&Wallet{}).
			Where("workspace_id = ?", workspaceID).
			Updates(map[string]any{
				"balance_usd":            after.String(),
				"refundable_balance_usd": refundableAfter,
				"balance_usd_cents": gorm.Expr(
					"LEAST(GREATEST(ROUND(CAST(? AS numeric) * 100), -9223372036854775808), 9223372036854775807)::bigint",
					after.String(),
				),
				"version":    gorm.Expr("version + 1"),
				"updated_at": now,
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return fmt.Errorf("adjust wallet balance: workspace %d wallet not found", workspaceID)
		}
		wallet.BalanceUSD = after.String()
		wallet.RefundableBalanceUSD = refundableAfter
		if err := appendWalletBalanceEvent(tx, workspaceID, "balance_adjustment", delta.String(), "", now); err != nil {
			return err
		}
		if err := enqueueWalletAdmissionSync(tx, idcodec.New(), workspaceID); err != nil {
			return err
		}
		change = &biz.BalanceChange{
			WorkspaceID: workspaceID,
			BeforeUSD:   before.String(),
			AfterUSD:    after.String(),
			Wallet:      walletModelToBiz(&wallet),
		}
		return nil
	})
	return change, err
}

func (r *billingRepo) GetSubscription(ctx context.Context, workspaceID int64) (*biz.Subscription, error) {
	var m Subscription
	err := r.data.primaryDB().WithContext(ctx).Where("workspace_id = ?", workspaceID).First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &biz.Subscription{
		WorkspaceID:        m.WorkspaceID,
		Tier:               m.Tier,
		Status:             m.Status,
		PaymentMode:        m.PaymentMode,
		UpgradeMode:        m.UpgradeMode,
		MonthlyCreditLimit: m.MonthlyCreditLimit,
		CreditsUsed:        m.CreditsUsed,
		CreditsUsedExact:   m.CreditsUsedExact,
		CurrentPeriodStart: m.CurrentPeriodStart,
		CurrentPeriodEnd:   m.CurrentPeriodEnd,
		CancelAtPeriodEnd:  m.CancelAtPeriodEnd,
	}, nil
}

func (r *billingRepo) GetPaymentMethod(ctx context.Context, workspaceID int64) (*biz.PaymentMethod, error) {
	var m PaymentMethod
	err := r.data.primaryDB().WithContext(ctx).Where("workspace_id = ?", workspaceID).First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	pm := &biz.PaymentMethod{WorkspaceID: m.WorkspaceID, StripeCustomerID: m.StripeCustomerID}
	if m.StripeCustomerNameLabel != nil {
		pm.StripeCustomerNameLabel = *m.StripeCustomerNameLabel
	}
	if m.StripeCustomerNameVersion != nil {
		pm.StripeCustomerNameVersion = *m.StripeCustomerNameVersion
	}
	if m.DefaultCardBrand != nil {
		pm.CardBrand = *m.DefaultCardBrand
	}
	if m.DefaultCardLast4 != nil {
		pm.CardLast4 = *m.DefaultCardLast4
	}
	if m.ExpMonth != nil {
		pm.ExpMonth = int(*m.ExpMonth)
	}
	if m.ExpYear != nil {
		pm.ExpYear = int(*m.ExpYear)
	}
	// Billing email / tax id live on the wallet.
	if w, _ := r.GetWallet(ctx, workspaceID); w != nil {
		pm.BillingEmail = w.BillingEmail
		pm.TaxID = w.TaxID
		pm.Currency = w.Currency
	}
	return pm, nil
}

// UpsertPaymentMethod inserts a payment_methods row for the workspace with the
// given Stripe customer. If the row already exists it is left untouched — the
// invariant is "first customer wins", enforced by ON CONFLICT DO NOTHING so
// concurrent Ensure calls don't spawn dueling customer IDs.
func (r *billingRepo) UpsertPaymentMethod(ctx context.Context, workspaceID int64, stripeCustomerID string) error {
	now := time.Now()
	row := &PaymentMethod{
		WorkspaceID:      workspaceID,
		StripeCustomerID: stripeCustomerID,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	return r.data.primaryDB().WithContext(ctx).
		Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "workspace_id"}}, DoNothing: true}).
		Create(row).Error
}

func (r *billingRepo) ReplacePaymentMethodCustomer(ctx context.Context, workspaceID int64, expectedCustomerID, replacementCustomerID string) (bool, error) {
	result := r.data.primaryDB().WithContext(ctx).Model(&PaymentMethod{}).
		Where("workspace_id = ? AND stripe_customer_id = ?", workspaceID, expectedCustomerID).
		Updates(map[string]any{
			"stripe_customer_id":           replacementCustomerID,
			"stripe_customer_name_label":   nil,
			"stripe_customer_name_version": nil,
			"updated_at":                   time.Now(),
		})
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected == 1, nil
}

func (r *billingRepo) MarkStripeCustomerProfileSynced(
	ctx context.Context,
	workspaceID int64,
	customerID, workspaceName string,
	version int16,
) (bool, error) {
	result := r.data.primaryDB().WithContext(ctx).Model(&PaymentMethod{}).
		Where("workspace_id = ? AND stripe_customer_id = ?", workspaceID, customerID).
		Updates(map[string]any{
			"stripe_customer_name_label":   strings.TrimSpace(workspaceName),
			"stripe_customer_name_version": version,
			"updated_at":                   time.Now(),
		})
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected == 1, nil
}

func (r *billingRepo) ListRecords(ctx context.Context, workspaceID int64, typ string, from, to *time.Time, offset, limit int) ([]*biz.BillingRecord, int64, error) {
	analytics := r.data.analyticsDB().WithContext(ctx)
	union := analytics.Raw(`
SELECT
	br.id, br.workspace_id, br.time, br.type::text AS type,
	br.amount_usd_cents, (br.amount_usd_cents::numeric / 100)::text AS amount_usd,
	br.invoice_id, br.status::text AS status, br.note, br.source, br.source_ref,
	NULL::text AS balance_after_usd, NULL::text AS billing_day, NULL::text AS timezone,
	br.created_at
FROM billing_records AS br
UNION ALL
SELECT
	ds.id, ds.workspace_id, ds.period_end AS time, 'usage'::text AS type,
	-ds.usage_spend_usd_cents AS amount_usd_cents, (-ds.usage_spend_usd)::text AS amount_usd,
	NULL::varchar AS invoice_id, 'settled'::text AS status,
	('Daily usage · ' || ds.billing_day::text || ' · ' || ds.timezone)::varchar AS note,
	'workspace_daily_settlement'::text AS source, ds.billing_day::text AS source_ref,
	ds.balance_after_usd::text, ds.billing_day::text, ds.timezone, ds.created_at
FROM workspace_daily_settlements AS ds
JOIN workspace_daily_settlement_projection_state AS projection
  ON projection.id = 1 AND ds.period_start >= projection.history_started_at`)
	db := analytics.Table("(?) AS billing_record_view", union).Where("workspace_id = ?", workspaceID)
	if typ != "" && typ != "all" {
		db = db.Where("type = ?", typ)
	}
	if from != nil {
		db = db.Where("time >= ?", from.UTC())
	}
	if to != nil {
		db = db.Where("time < ?", to.UTC())
	}
	var total int64
	if err := db.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	type billingRecordViewRow struct {
		ID              int64
		WorkspaceID     int64
		Time            time.Time
		Type            string
		AmountUsdCents  int64
		AmountUSD       string
		BalanceAfterUSD *string
		BillingDay      *string
		Timezone        *string
		InvoiceID       *string
		Status          string
		Note            *string
		Source          string
		SourceRef       *string
		CreatedAt       time.Time
	}
	var rows []billingRecordViewRow
	if err := db.Order("time DESC, id DESC").Offset(offset).Limit(limit).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	out := make([]*biz.BillingRecord, 0, len(rows))
	for i := range rows {
		m := &rows[i]
		br := &biz.BillingRecord{
			ID:             m.ID,
			WorkspaceID:    m.WorkspaceID,
			Time:           m.Time,
			Type:           m.Type,
			AmountUsdCents: m.AmountUsdCents,
			AmountUSD:      m.AmountUSD,
			Status:         m.Status,
			Source:         m.Source,
		}
		if amount, err := money.ParseDecimal(br.AmountUSD); err == nil {
			br.AmountUSD = amount.String()
		}
		if m.BalanceAfterUSD != nil {
			br.BalanceAfterUSD = *m.BalanceAfterUSD
			if balance, err := money.ParseDecimal(br.BalanceAfterUSD); err == nil {
				br.BalanceAfterUSD = balance.String()
			}
		}
		if m.BillingDay != nil {
			br.BillingDay = *m.BillingDay
		}
		if m.Timezone != nil {
			br.Timezone = *m.Timezone
		}
		if m.InvoiceID != nil {
			br.InvoiceID = *m.InvoiceID
		}
		if m.Note != nil {
			br.Note = *m.Note
		}
		if m.SourceRef != nil {
			br.SourceRef = *m.SourceRef
		}
		out = append(out, br)
	}
	return out, total, nil
}

func (r *billingRepo) AvgDailySpendUsdCents(ctx context.Context, workspaceID int64, days int) (int64, error) {
	since := time.Now().AddDate(0, 0, -days)
	db := r.data.analyticsDB().WithContext(ctx)
	table, err := r.data.analyticsUsageTable(ctx, workspaceID)
	if err != nil {
		return 0, err
	}
	var total int64
	err = db.Table(table).
		Where("workspace_id = ? AND ts >= ?", workspaceID, since).
		Select("LEAST(ROUND(COALESCE(SUM(cost_usd),0) * 100), 9223372036854775807)::bigint").
		Scan(&total).Error
	if err != nil {
		return 0, err
	}
	if days <= 0 {
		return 0, nil
	}
	return total / int64(days), nil
}

func (r *billingRepo) CurrentMonthSpendUsdCents(ctx context.Context, workspaceID int64, now time.Time) (int64, error) {
	_, _, spend, err := currentWorkspaceMonth(
		r.data.primaryDB().WithContext(ctx), workspaceID, now)
	return spend, err
}

func (r *billingRepo) CreateTopupSession(ctx context.Context, s *biz.TopupSession) error {
	m := &TopupSession{
		ID:             s.ID,
		WorkspaceID:    s.WorkspaceID,
		AmountUsdCents: s.AmountUsdCents,
		BillingEmail:   s.BillingEmail,
		Status:         s.Status,
		CreatedAt:      s.CreatedAt,
	}
	if s.TaxID != "" {
		m.TaxID = &s.TaxID
	}
	if s.PONumber != "" {
		m.PONumber = &s.PONumber
	}
	if s.StripeSessionID != "" {
		m.StripeSessionID = &s.StripeSessionID
	}
	return r.data.primaryDB().WithContext(ctx).Create(m).Error
}

func (r *billingRepo) AttachTopupSession(ctx context.Context, paymentID int64, stripeSessionID string, expiresAt time.Time) error {
	res := r.data.primaryDB().WithContext(ctx).Model(&TopupSession{}).
		Where("id = ? AND status = ?", paymentID, "creating").
		Updates(map[string]any{
			"stripe_session_id": stripeSessionID,
			"expires_at":        expiresAt,
			"status":            "pending",
		})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return fmt.Errorf("attach topup payment %d: expected one creating row, updated %d", paymentID, res.RowsAffected)
	}
	return nil
}

func (r *billingRepo) GetTopupSession(ctx context.Context, paymentID int64) (*biz.TopupSession, error) {
	var m TopupSession
	err := r.data.primaryDB().WithContext(ctx).Where("id = ?", paymentID).First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return topupSessionFromModel(&m), nil
}

func (r *billingRepo) GetTopupSessionByStripeID(ctx context.Context, stripeSessionID string) (*biz.TopupSession, error) {
	var m TopupSession
	err := r.data.primaryDB().WithContext(ctx).Where("stripe_session_id = ?", stripeSessionID).First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return topupSessionFromModel(&m), nil
}

func topupSessionFromModel(m *TopupSession) *biz.TopupSession {
	ts := &biz.TopupSession{
		ID:               m.ID,
		WorkspaceID:      m.WorkspaceID,
		AmountUsdCents:   m.AmountUsdCents,
		RefundedUsdCents: m.RefundedUsdCents,
		BillingEmail:     m.BillingEmail,
		Status:           m.Status,
		PostedAt:         m.PostedAt,
		ExpiresAt:        m.ExpiresAt,
		CanceledAt:       m.CanceledAt,
		CreatedAt:        m.CreatedAt,
	}
	if m.StripeSessionID != nil {
		ts.StripeSessionID = *m.StripeSessionID
	}
	if m.InvoiceID != nil {
		ts.InvoiceID = *m.InvoiceID
	}
	return ts
}

// ApplyTopupRefund reconciles Stripe state exactly once. Admin-created refunds
// consume a wallet reservation; external Stripe refunds keep the legacy debit.
func (r *billingRepo) ApplyTopupRefund(ctx context.Context, paymentID, billingRecordID int64, refund *biz.TopupRefund) (bool, error) {
	status := ""
	if refund != nil {
		status = strings.ToLower(strings.TrimSpace(refund.Status))
	}
	if refund == nil || strings.TrimSpace(refund.RefundID) == "" || refund.AmountUsdCents <= 0 || !strings.EqualFold(refund.Currency, "usd") || (status != "succeeded" && status != "pending" && status != "requires_action" && status != "failed" && status != "canceled") {
		return false, errors.New("invalid Stripe refund")
	}
	applied := false
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var sess TopupSession
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", paymentID).First(&sess).Error; err != nil {
			return err
		}
		if sess.Status != "posted" {
			return fmt.Errorf("refund topup payment %d: status is %s", paymentID, sess.Status)
		}
		var adminRequest TopupRefundRequest
		adminRefund := false
		if strings.TrimSpace(refund.RequestID) != "" {
			adminErr := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("request_id = ?", strings.TrimSpace(refund.RequestID)).First(&adminRequest).Error
			adminRefund = adminErr == nil
			if adminErr != nil && !errors.Is(adminErr, gorm.ErrRecordNotFound) {
				return adminErr
			}
		}
		if adminRefund && (adminRequest.WorkspaceID != sess.WorkspaceID || adminRequest.TopupSessionID != sess.ID || adminRequest.AmountUsdCents != refund.AmountUsdCents) {
			return fmt.Errorf("refund %s does not match reserved request", refund.RefundID)
		}
		now := time.Now().UTC()
		if status == "failed" || status == "canceled" {
			if !adminRefund || (adminRequest.Status != "reserved" && adminRequest.Status != "pending") {
				return nil
			}
			if err := tx.Model(&Wallet{}).Where("workspace_id = ?", adminRequest.WorkspaceID).Updates(map[string]any{"balance_usd": gorm.Expr("balance_usd + CAST(? AS numeric) / 100", adminRequest.AmountUsdCents), "refundable_balance_usd": gorm.Expr("LEAST(refundable_balance_usd + CAST(? AS numeric) / 100, GREATEST(balance_usd + CAST(? AS numeric) / 100, 0))", adminRequest.AmountUsdCents, adminRequest.AmountUsdCents), "balance_usd_cents": gorm.Expr("balance_usd_cents + ?", adminRequest.AmountUsdCents), "version": gorm.Expr("version + 1"), "updated_at": now}).Error; err != nil {
				return err
			}
			if err := appendWalletBalanceEvent(tx, adminRequest.WorkspaceID, "refund_release", money.DecimalFromCoefficient(adminRequest.AmountUsdCents, 2).String(), adminRequest.RequestID, now); err != nil {
				return err
			}
			if err := tx.Model(&TopupRefundRequest{}).Where("request_id = ?", adminRequest.RequestID).Updates(map[string]any{"stripe_refund_id": strings.TrimSpace(refund.RefundID), "status": status, "failure_code": status, "updated_at": now}).Error; err != nil {
				return err
			}
			if err := enqueueWalletAdmissionSync(tx, billingRecordID, adminRequest.WorkspaceID); err != nil {
				return err
			}
			applied = true
			return nil
		}
		if status == "pending" || status == "requires_action" {
			if !adminRefund {
				return nil
			}
			if err := tx.Model(&TopupRefundRequest{}).Where("request_id = ? AND status IN ?", adminRequest.RequestID, []string{"reserved", "pending"}).Updates(map[string]any{"stripe_refund_id": strings.TrimSpace(refund.RefundID), "status": "pending", "updated_at": now}).Error; err != nil {
				return err
			}
			applied = true
			return nil
		}
		var duplicate int64
		if err := tx.Model(&BillingRecord{}).
			Where("type = ? AND source = ? AND source_ref = ?", "refund", "stripe", refund.RefundID).
			Count(&duplicate).Error; err != nil {
			return err
		}
		if duplicate > 0 {
			if adminRefund && adminRequest.Status != "succeeded" {
				_ = tx.Model(&TopupRefundRequest{}).Where("request_id = ?", adminRequest.RequestID).Updates(map[string]any{"stripe_refund_id": strings.TrimSpace(refund.RefundID), "status": "succeeded", "updated_at": now}).Error
			}
			return nil
		}
		if sess.RefundedUsdCents > sess.AmountUsdCents-refund.AmountUsdCents {
			return fmt.Errorf("refund %s exceeds remaining topup amount", refund.RefundID)
		}
		if err := tx.Model(&TopupSession{}).Where("id = ?", sess.ID).
			Updates(map[string]any{
				"refunded_usd_cents": gorm.Expr("refunded_usd_cents + ?", refund.AmountUsdCents),
			}).Error; err != nil {
			return err
		}
		if adminRefund {
			if adminRequest.Status != "reserved" && adminRequest.Status != "pending" {
				return nil
			}
			if err := tx.Model(&TopupRefundRequest{}).Where("request_id = ?", adminRequest.RequestID).Updates(map[string]any{"stripe_refund_id": strings.TrimSpace(refund.RefundID), "status": "succeeded", "updated_at": now}).Error; err != nil {
				return err
			}
		} else {
			walletUpdate := tx.Model(&Wallet{}).Where("workspace_id = ?", sess.WorkspaceID).Updates(map[string]any{"balance_usd_cents": gorm.Expr("balance_usd_cents - ?", refund.AmountUsdCents), "balance_usd": gorm.Expr("balance_usd - CAST(? AS numeric) / 100", refund.AmountUsdCents), "refundable_balance_usd": gorm.Expr("GREATEST(refundable_balance_usd - CAST(? AS numeric) / 100, 0)", refund.AmountUsdCents), "version": gorm.Expr("version + 1"), "updated_at": now})
			if walletUpdate.Error != nil {
				return walletUpdate.Error
			}
			if walletUpdate.RowsAffected != 1 {
				return fmt.Errorf("refund topup payment %d: wallet %d not found", paymentID, sess.WorkspaceID)
			}
			if err := appendWalletBalanceEvent(tx, sess.WorkspaceID, "refund", money.DecimalFromCoefficient(-refund.AmountUsdCents, 2).String(), refund.RefundID, now); err != nil {
				return err
			}
			if err := enqueueWalletAdmissionSync(tx, billingRecordID, sess.WorkspaceID); err != nil {
				return err
			}
		}
		note := "Stripe refund · balance adjustment"
		if adminRefund {
			note = "Stripe refund · " + adminRequest.Reason
		}
		sourceRef := strings.TrimSpace(refund.RefundID)
		record := &BillingRecord{
			ID: billingRecordID, WorkspaceID: sess.WorkspaceID, Time: now,
			Type: "refund", AmountUsdCents: -refund.AmountUsdCents, Status: "posted",
			Note: &note, Source: "stripe", SourceRef: &sourceRef, CreatedAt: now,
		}
		if sess.InvoiceID != nil && strings.TrimSpace(*sess.InvoiceID) != "" {
			record.InvoiceID = sess.InvoiceID
		}
		if err := tx.Create(record).Error; err != nil {
			return err
		}
		applied = true
		return nil
	})
	return applied, err
}

func (r *billingRepo) MarkTopupStatus(ctx context.Context, paymentID int64, fromStatuses []string, status string) (bool, error) {
	updates := map[string]any{"status": status}
	if status == "canceled" {
		updates["canceled_at"] = time.Now()
	}
	res := r.data.primaryDB().WithContext(ctx).Model(&TopupSession{}).
		Where("id = ? AND status IN ?", paymentID, fromStatuses).Updates(updates)
	return res.RowsAffected == 1, res.Error
}

func (r *billingRepo) AttachTopupInvoice(ctx context.Context, paymentID int64, invoiceID string) error {
	invoiceID = strings.TrimSpace(invoiceID)
	if invoiceID == "" {
		return nil
	}
	return r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var sess TopupSession
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", paymentID).First(&sess).Error; err != nil {
			return err
		}
		if sess.InvoiceID != nil && *sess.InvoiceID != "" && *sess.InvoiceID != invoiceID {
			return fmt.Errorf("topup payment %d already references another invoice", paymentID)
		}
		if err := tx.Model(&TopupSession{}).Where("id = ? AND workspace_id = ?", paymentID, sess.WorkspaceID).
			Update("invoice_id", invoiceID).Error; err != nil {
			return err
		}
		return tx.Model(&BillingRecord{}).
			Where("workspace_id = ? AND source = ? AND source_ref = ?", sess.WorkspaceID, "stripe", sess.StripeSessionID).
			Update("invoice_id", invoiceID).Error
	})
}

func (r *billingRepo) UpsertTopupInvoice(ctx context.Context, paymentID int64, invoice *biz.Invoice) error {
	if invoice == nil || invoice.WorkspaceID <= 0 || strings.TrimSpace(invoice.StripeInvoiceID) == "" {
		return errors.New("invalid topup invoice")
	}
	return r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var sess TopupSession
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND workspace_id = ?", paymentID, invoice.WorkspaceID).First(&sess).Error; err != nil {
			return err
		}
		row := &Invoice{ID: invoice.ID, WorkspaceID: invoice.WorkspaceID, StripeInvoiceID: invoice.StripeInvoiceID,
			AmountUsdCents: invoice.AmountUsdCents, Status: invoice.Status, IssuedAt: invoice.IssuedAt}
		if invoice.PDFURL != "" {
			row.PDFURL = &invoice.PDFURL
		}
		if invoice.HostedURL != "" {
			row.HostedURL = &invoice.HostedURL
		}
		result := tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "stripe_invoice_id"}},
			DoUpdates: clause.Assignments(map[string]any{"amount_usd_cents": invoice.AmountUsdCents, "status": invoice.Status,
				"pdf_url": row.PDFURL, "hosted_url": row.HostedURL, "issued_at": invoice.IssuedAt}),
			Where: clause.Where{Exprs: []clause.Expression{clause.Eq{Column: clause.Column{Table: "invoices", Name: "workspace_id"}, Value: invoice.WorkspaceID}}},
		}).Create(row)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errors.New("Stripe invoice belongs to another workspace")
		}
		if err := tx.Model(&TopupSession{}).Where("id = ? AND workspace_id = ?", paymentID, invoice.WorkspaceID).
			Update("invoice_id", invoice.StripeInvoiceID).Error; err != nil {
			return err
		}
		return tx.Model(&BillingRecord{}).
			Where("workspace_id = ? AND source = ? AND source_ref = ?", invoice.WorkspaceID, "stripe", sess.StripeSessionID).
			Update("invoice_id", invoice.StripeInvoiceID).Error
	})
}

func (r *billingRepo) CountPendingTopups(ctx context.Context, workspaceID int64, since time.Time) (int64, error) {
	var n int64
	err := r.data.primaryDB().WithContext(ctx).Model(&TopupSession{}).
		Where("workspace_id = ? AND status IN ? AND created_at >= ?", workspaceID, []string{"creating", "pending"}, since).Count(&n).Error
	return n, err
}

// PostTopup marks a pending session posted, credits the wallet, and writes a
// billing_record — all in one transaction. Idempotent: returns (false, nil)
// when the session is missing or already posted.
func (r *billingRepo) PostTopup(ctx context.Context, paymentID, billingRecordID int64) (bool, error) {
	posted := false
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var sess TopupSession
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", paymentID).First(&sess).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil // unknown session: nothing to post
			}
			return err
		}
		if sess.Status == "posted" {
			return nil // already settled
		}
		now := time.Now().UTC()
		if err := tx.Model(&TopupSession{}).Where("id = ?", sess.ID).
			Updates(map[string]any{"status": "posted", "posted_at": now}).Error; err != nil {
			return err
		}
		walletUpdate := tx.Model(&Wallet{}).Where("workspace_id = ?", sess.WorkspaceID).
			Updates(map[string]any{
				"balance_usd_cents":      gorm.Expr("balance_usd_cents + ?", sess.AmountUsdCents),
				"balance_usd":            gorm.Expr("balance_usd + CAST(? AS numeric) / 100", sess.AmountUsdCents),
				"refundable_balance_usd": gorm.Expr("LEAST(refundable_balance_usd + CAST(? AS numeric) / 100, GREATEST(balance_usd + CAST(? AS numeric) / 100, 0))", sess.AmountUsdCents, sess.AmountUsdCents),
				"updated_at":             time.Now(),
			})
		if walletUpdate.Error != nil {
			return walletUpdate.Error
		}
		if walletUpdate.RowsAffected != 1 {
			return fmt.Errorf("credit topup payment %d: wallet %d not found", paymentID, sess.WorkspaceID)
		}
		sourceRef := fmt.Sprintf("payment:%d", sess.ID)
		if sess.StripeSessionID != nil && strings.TrimSpace(*sess.StripeSessionID) != "" {
			sourceRef = strings.TrimSpace(*sess.StripeSessionID)
		}
		if err := appendWalletBalanceEvent(tx, sess.WorkspaceID, "topup", money.DecimalFromCoefficient(sess.AmountUsdCents, 2).String(), sourceRef, now); err != nil {
			return err
		}
		if err := enqueueWalletAdmissionSync(tx, billingRecordID, sess.WorkspaceID); err != nil {
			return err
		}
		note := "Stripe Checkout · balance top-up"
		rec := &BillingRecord{
			ID:             billingRecordID,
			WorkspaceID:    sess.WorkspaceID,
			Time:           now,
			Type:           "topup",
			AmountUsdCents: sess.AmountUsdCents,
			Status:         "posted",
			Note:           &note,
			Source:         "stripe",
			SourceRef:      sess.StripeSessionID,
			CreatedAt:      now,
		}
		if sess.InvoiceID != nil && strings.TrimSpace(*sess.InvoiceID) != "" {
			rec.InvoiceID = sess.InvoiceID
		}
		if err := tx.Create(rec).Error; err != nil {
			return err
		}
		posted = true
		return nil
	})
	return posted, err
}

// UpdateWalletContact writes billing_email / tax_id / balance_alert_usd_cents
// on the wallet row (§5.7 / §5.8).
func (r *billingRepo) UpdateWalletContact(ctx context.Context, workspaceID int64, fields map[string]any) (*biz.Wallet, error) {
	fields["updated_at"] = time.Now()
	if err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&Wallet{}).Where("workspace_id = ?", workspaceID).Updates(fields).Error; err != nil {
			return err
		}
		if threshold, ok := fields["balance_alert_usd_cents"].(int64); ok && threshold == 0 {
			if err := tx.Model(&BalanceAlertNotificationState{}).
				Where("workspace_id = ?", workspaceID).
				Updates(map[string]any{
					"is_below": false, "notification_count": 0,
					"last_issued_at": nil, "updated_at": time.Now(),
				}).Error; err != nil {
				return err
			}
			return tx.Model(&BalanceAlertNotificationIssuance{}).
				Where("workspace_id = ? AND processed_at IS NULL AND failed_at IS NULL", workspaceID).
				Updates(map[string]any{
					"failed_at": time.Now(), "last_error": "alert_disabled",
				}).Error
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return r.GetWallet(ctx, workspaceID)
}

// GetInvoice returns an invoice mirror row by (workspace_id, stripe_invoice_id).
func (r *billingRepo) GetInvoice(ctx context.Context, workspaceID int64, stripeInvoiceID string) (*biz.Invoice, error) {
	var m Invoice
	err := r.data.primaryDB().WithContext(ctx).
		Where("workspace_id = ? AND stripe_invoice_id = ?", workspaceID, stripeInvoiceID).First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	inv := &biz.Invoice{
		ID:              m.ID,
		WorkspaceID:     m.WorkspaceID,
		StripeInvoiceID: m.StripeInvoiceID,
		AmountUsdCents:  m.AmountUsdCents,
		Status:          m.Status,
		IssuedAt:        m.IssuedAt,
	}
	if m.PDFURL != nil {
		inv.PDFURL = *m.PDFURL
	}
	if m.HostedURL != nil {
		inv.HostedURL = *m.HostedURL
	}
	return inv, nil
}
