package data

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func refundRequestFromModel(m *TopupRefundRequest) *biz.TopupRefundRequest {
	r := &biz.TopupRefundRequest{RequestID: m.RequestID, WorkspaceID: m.WorkspaceID, PaymentID: m.TopupSessionID, AmountUsdCents: m.AmountUsdCents, Status: m.Status, WalletBalanceBeforeUSD: m.WalletBalanceBeforeUSD, WalletBalanceAfterUSD: m.WalletBalanceAfterUSD, Reason: m.Reason}
	if m.StripeRefundID != nil {
		r.StripeRefundID = *m.StripeRefundID
	}
	return r
}

func positiveWholeCents(raw string) (int64, error) {
	value, err := money.ParseDecimal(raw)
	if err != nil {
		return 0, err
	}
	if value.Sign() <= 0 {
		return 0, nil
	}
	n := new(big.Int).Quo(new(big.Int).Mul(value.Rat().Num(), big.NewInt(100)), value.Rat().Denom())
	if !n.IsInt64() {
		return 0, fmt.Errorf("wallet balance exceeds cents range")
	}
	return n.Int64(), nil
}

func (r *billingRepo) ReserveTopupRefund(ctx context.Context, request *biz.TopupRefundRequest) (*biz.TopupRefundRequest, error) {
	var result *biz.TopupRefundRequest
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", request.RequestID).Error; err != nil {
			return err
		}
		var existing TopupRefundRequest
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("request_id = ?", request.RequestID).First(&existing).Error
		if err == nil {
			if existing.WorkspaceID != request.WorkspaceID || existing.TopupSessionID != request.PaymentID || existing.AmountUsdCents != request.AmountUsdCents || existing.Reason != request.Reason {
				return apierr.New(apierr.Conflict, "request_id was already used with different refund parameters")
			}
			result = refundRequestFromModel(&existing)
			result.Existing = true
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		var sess TopupSession
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND workspace_id = ?", request.PaymentID, request.WorkspaceID).First(&sess).Error; err != nil {
			return err
		}
		if sess.Status != "posted" {
			return apierr.New(apierr.ValidationFailed, "topup session is not posted")
		}
		var active TopupRefundRequest
		activeErr := tx.Where("topup_session_id = ? AND status IN ?", sess.ID, []string{"reserved", "pending"}).First(&active).Error
		if activeErr == nil {
			return apierr.New(apierr.Conflict, "topup already has an active refund request").WithDetails(map[string]any{"active_request_id": active.RequestID})
		}
		if !errors.Is(activeErr, gorm.ErrRecordNotFound) {
			return activeErr
		}
		remaining := sess.AmountUsdCents - sess.RefundedUsdCents
		var wallet Wallet
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("workspace_id = ?", request.WorkspaceID).First(&wallet).Error; err != nil {
			return err
		}
		balanceCents, err := positiveWholeCents(wallet.BalanceUSD)
		if err != nil {
			return err
		}
		refundableCents, err := positiveWholeCents(wallet.RefundableBalanceUSD)
		if err != nil {
			return err
		}
		maxRefund := remaining
		if balanceCents < maxRefund {
			maxRefund = balanceCents
		}
		if refundableCents < maxRefund {
			maxRefund = refundableCents
		}
		if request.AmountUsdCents > maxRefund {
			return apierr.New(apierr.ValidationFailed, "refund exceeds Platform refundable balance").WithDetails(map[string]any{"max_refundable_usd_cents": maxRefund})
		}
		before, err := money.ParseDecimal(wallet.BalanceUSD)
		if err != nil {
			return err
		}
		delta := money.DecimalFromCoefficient(request.AmountUsdCents, 2)
		after, err := money.DecimalFromRat(new(big.Rat).Sub(before.Rat(), delta.Rat()))
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		if err := tx.Model(&Wallet{}).Where("workspace_id = ?", request.WorkspaceID).Updates(map[string]any{"balance_usd": after.String(), "refundable_balance_usd": gorm.Expr("refundable_balance_usd - CAST(? AS numeric) / 100", request.AmountUsdCents), "balance_usd_cents": gorm.Expr("ROUND(CAST(? AS numeric) * 100)::bigint", after.String()), "version": gorm.Expr("version + 1"), "updated_at": now}).Error; err != nil {
			return err
		}
		if err := appendWalletBalanceEvent(tx, request.WorkspaceID, "refund_reserve", money.DecimalFromCoefficient(-request.AmountUsdCents, 2).String(), request.RequestID, now); err != nil {
			return err
		}
		model := &TopupRefundRequest{RequestID: request.RequestID, WorkspaceID: request.WorkspaceID, TopupSessionID: request.PaymentID, AmountUsdCents: request.AmountUsdCents, Status: "reserved", WalletBalanceBeforeUSD: before.String(), WalletBalanceAfterUSD: after.String(), Reason: request.Reason, CreatedAt: now, UpdatedAt: now}
		if err := tx.Create(model).Error; err != nil {
			return err
		}
		if err := enqueueWalletAdmissionSync(tx, idcodec.New(), request.WorkspaceID); err != nil {
			return err
		}
		result = refundRequestFromModel(model)
		return nil
	})
	return result, err
}

func (r *billingRepo) FailTopupRefund(ctx context.Context, requestID, failureCode string) (*biz.TopupRefundRequest, error) {
	var result *biz.TopupRefundRequest
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var req TopupRefundRequest
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("request_id = ?", requestID).First(&req).Error; err != nil {
			return err
		}
		if req.Status != "reserved" && req.Status != "pending" {
			result = refundRequestFromModel(&req)
			return nil
		}
		now := time.Now().UTC()
		if err := tx.Model(&Wallet{}).Where("workspace_id = ?", req.WorkspaceID).Updates(map[string]any{"balance_usd": gorm.Expr("balance_usd + CAST(? AS numeric) / 100", req.AmountUsdCents), "refundable_balance_usd": gorm.Expr("LEAST(refundable_balance_usd + CAST(? AS numeric) / 100, GREATEST(balance_usd + CAST(? AS numeric) / 100, 0))", req.AmountUsdCents, req.AmountUsdCents), "balance_usd_cents": gorm.Expr("balance_usd_cents + ?", req.AmountUsdCents), "version": gorm.Expr("version + 1"), "updated_at": now}).Error; err != nil {
			return err
		}
		if err := appendWalletBalanceEvent(tx, req.WorkspaceID, "refund_release", money.DecimalFromCoefficient(req.AmountUsdCents, 2).String(), req.RequestID, now); err != nil {
			return err
		}
		code := strings.TrimSpace(failureCode)
		if err := tx.Model(&TopupRefundRequest{}).Where("request_id = ?", requestID).Updates(map[string]any{"status": "failed", "failure_code": code, "updated_at": now}).Error; err != nil {
			return err
		}
		if err := enqueueWalletAdmissionSync(tx, idcodec.New(), req.WorkspaceID); err != nil {
			return err
		}
		req.Status, req.FailureCode = "failed", &code
		result = refundRequestFromModel(&req)
		return nil
	})
	return result, err
}
