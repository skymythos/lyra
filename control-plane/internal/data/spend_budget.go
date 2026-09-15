package data

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type spendBudgetRepo struct{ data *Data }

func NewSpendBudgetRepo(data *Data) biz.SpendBudgetRepo { return &spendBudgetRepo{data: data} }

type spendBudgetBucket struct {
	ScopeType      string
	ScopeID        int64
	PeriodDays     int
	PeriodStart    time.Time
	PeriodEnd      time.Time
	SpentAmount    string
	ReservedAmount string
	UpdatedAt      time.Time
}

func (spendBudgetBucket) TableName() string { return "spend_budget_buckets" }

type spendBudgetReservation struct {
	ID, RequestID, Status string
	APIKeyID              int64
	UserID                *int64
	ReservedAmount        string
	ActualAmount          *string
	CreatedAt, SettledAt  *time.Time
}

func (spendBudgetReservation) TableName() string { return "spend_budget_reservations" }

type spendBudgetAllocation struct {
	ReservationID                 string
	ScopeID                       int64
	ScopeType                     string
	PeriodDays                    int
	PeriodStart, PeriodEnd        time.Time
	ReservedAmount, SettledAmount string
}

func (spendBudgetAllocation) TableName() string { return "spend_budget_allocations" }

func fixedBudgetPeriod(anchor, now time.Time, days int) (time.Time, time.Time, error) {
	anchor, now = anchor.UTC(), now.UTC()
	if anchor.IsZero() || now.Before(anchor) || days <= 0 {
		return time.Time{}, time.Time{}, fmt.Errorf("invalid spend budget anchor")
	}
	duration := time.Duration(days) * 24 * time.Hour
	start := anchor.Add(time.Duration(now.Sub(anchor)/duration) * duration)
	return start, start.Add(duration), nil
}

func centsLimitUSD(cents *int64) *decimal.Decimal {
	if cents == nil {
		return nil
	}
	value := decimal.NewFromInt(*cents).Div(decimal.NewFromInt(100))
	return &value
}

func parseBudgetAmount(raw string) (decimal.Decimal, error) {
	if raw == "" {
		return decimal.Zero, nil
	}
	value, err := decimal.NewFromString(raw)
	if err != nil || value.IsNegative() {
		return decimal.Zero, fmt.Errorf("invalid spend budget amount %q", raw)
	}
	return value, nil
}

func budgetPeriodView(days int, limit *int64, anchor, now time.Time, bucket *spendBudgetBucket) (biz.SpendBudgetPeriod, error) {
	start, end, err := fixedBudgetPeriod(anchor, now, days)
	if err != nil {
		return biz.SpendBudgetPeriod{}, err
	}
	spent, reserved := decimal.Zero, decimal.Zero
	if bucket != nil {
		spent, err = parseBudgetAmount(bucket.SpentAmount)
		if err == nil {
			reserved, err = parseBudgetAmount(bucket.ReservedAmount)
		}
		if err != nil {
			return biz.SpendBudgetPeriod{}, err
		}
	}
	result := biz.SpendBudgetPeriod{PeriodDays: days, LimitUsdCents: limit, SpentUSD: spent.String(), ReservedUSD: reserved.String(), PeriodStartedAt: start, ResetAt: end}
	if cap := centsLimitUSD(limit); cap != nil {
		remaining := cap.Sub(spent).Sub(reserved)
		if remaining.IsNegative() {
			remaining = decimal.Zero
		}
		value := remaining.String()
		result.RemainingUSD = &value
	}
	return result, nil
}

func (r *spendBudgetRepo) GetUserSpendBudget(ctx context.Context, userID int64, now time.Time) (*biz.UserSpendBudget, error) {
	var row struct {
		DayLimitUsdCents, D7LimitUsdCents, D30LimitUsdCents *int64
		LimitsAnchor                                        *time.Time
	}
	err := r.data.primaryDB().WithContext(ctx).Table("users").Select("day_limit_usd_cents, d7_limit_usd_cents, d30_limit_usd_cents, limits_anchor").Where("id=? AND removed_at IS NULL", userID).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, apierr.New(apierr.ResourceNotFound, "user not found")
	}
	if err != nil {
		return nil, err
	}
	if row.LimitsAnchor == nil {
		return nil, fmt.Errorf("user spend budget anchor is missing")
	}
	limits := []struct {
		days  int
		value *int64
	}{{1, row.DayLimitUsdCents}, {7, row.D7LimitUsdCents}, {30, row.D30LimitUsdCents}}
	result := &biz.UserSpendBudget{UserID: userID, LimitsAnchor: row.LimitsAnchor.UTC()}
	for _, item := range limits {
		start, _, periodErr := fixedBudgetPeriod(*row.LimitsAnchor, now, item.days)
		if periodErr != nil {
			return nil, periodErr
		}
		var bucket spendBudgetBucket
		bucketErr := r.data.primaryDB().WithContext(ctx).Where("scope_type='user' AND scope_id=? AND period_days=? AND period_start=?", userID, item.days, start).Take(&bucket).Error
		if bucketErr != nil && !errors.Is(bucketErr, gorm.ErrRecordNotFound) {
			return nil, bucketErr
		}
		var bucketPtr *spendBudgetBucket
		if bucketErr == nil {
			bucketPtr = &bucket
		}
		view, viewErr := budgetPeriodView(item.days, item.value, *row.LimitsAnchor, now, bucketPtr)
		if viewErr != nil {
			return nil, viewErr
		}
		result.Periods = append(result.Periods, view)
	}
	return result, nil
}

func (r *spendBudgetRepo) GetAPIKeySpendBudget(ctx context.Context, apiKeyID int64, now time.Time) (*biz.APIKeySpendBudget, error) {
	var row struct {
		ScopeType                                           string
		ScopeID                                             int64
		DayLimitUsdCents, D7LimitUsdCents, D30LimitUsdCents *int64
		LimitsAnchor                                        *time.Time
	}
	err := r.data.primaryDB().WithContext(ctx).Table("api_keys").Select("scope_type, scope_id, day_limit_usd_cents, d7_limit_usd_cents, d30_limit_usd_cents, limits_anchor").Where("id=? AND status<>?", apiKeyID, biz.APIKeyDeleted).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, apierr.New(apierr.KeyNotFound, "API key not found")
	}
	if err != nil {
		return nil, err
	}
	if row.LimitsAnchor == nil {
		return nil, fmt.Errorf("api key spend budget anchor is missing")
	}
	result := &biz.APIKeySpendBudget{APIKeyID: apiKeyID, LimitsAnchor: row.LimitsAnchor.UTC()}
	if row.ScopeType == biz.APIKeyScopeUser {
		result.UserID = row.ScopeID
	}
	limits := []struct {
		days  int
		value *int64
	}{{1, row.DayLimitUsdCents}, {7, row.D7LimitUsdCents}, {30, row.D30LimitUsdCents}}
	for _, item := range limits {
		start, _, periodErr := fixedBudgetPeriod(*row.LimitsAnchor, now, item.days)
		if periodErr != nil {
			return nil, periodErr
		}
		var bucket spendBudgetBucket
		bucketErr := r.data.primaryDB().WithContext(ctx).Where("scope_type='apikey' AND scope_id=? AND period_days=? AND period_start=?", apiKeyID, item.days, start).Take(&bucket).Error
		if bucketErr != nil && !errors.Is(bucketErr, gorm.ErrRecordNotFound) {
			return nil, bucketErr
		}
		var bucketPtr *spendBudgetBucket
		if bucketErr == nil {
			bucketPtr = &bucket
		}
		view, viewErr := budgetPeriodView(item.days, item.value, *row.LimitsAnchor, now, bucketPtr)
		if viewErr != nil {
			return nil, viewErr
		}
		result.Periods = append(result.Periods, view)
	}
	return result, nil
}

func (r *spendBudgetRepo) UpdateUserSpendBudget(ctx context.Context, userID int64, limits biz.SpendBudgetLimits) error {
	res := r.data.primaryDB().WithContext(ctx).Table("users").Where("id=? AND removed_at IS NULL", userID).Updates(map[string]any{
		"day_limit_usd_cents": limits.DayLimitUsdCents, "d7_limit_usd_cents": limits.D7LimitUsdCents, "d30_limit_usd_cents": limits.D30LimitUsdCents, "updated_at": time.Now().UTC(),
	})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return apierr.New(apierr.ResourceNotFound, "user not found")
	}
	return nil
}

type SpendBudgetReserveInput struct {
	ReservationID, RequestID string
	APIKeyID                 int64
	Amount                   decimal.Decimal
	Now                      time.Time
}

type budgetScope struct {
	kind   string
	id     int64
	anchor time.Time
	limits [3]*int64
}

// ReserveSpendBudgetTx atomically reserves the same worst-case USD amount in
// every fixed-period key/user bucket. It must run inside the provider supply
// reservation transaction so neither side can commit alone.
func ReserveSpendBudgetTx(tx *gorm.DB, in SpendBudgetReserveInput) error {
	if tx == nil || in.Amount.IsNegative() || in.ReservationID == "" || in.RequestID == "" {
		return fmt.Errorf("invalid spend budget reservation")
	}
	if in.Now.IsZero() {
		in.Now = time.Now().UTC()
	}
	var key struct {
		ScopeType    string
		ScopeID      int64
		Day, D7, D30 *int64
		Anchor       *time.Time
	}
	if err := tx.Table("api_keys").Clauses(clause.Locking{Strength: "SHARE"}).Select("scope_type, scope_id, day_limit_usd_cents AS day, d7_limit_usd_cents AS d7, d30_limit_usd_cents AS d30, limits_anchor AS anchor").Where("id=? AND status=?", in.APIKeyID, biz.APIKeyActive).Take(&key).Error; err != nil {
		return err
	}
	if key.Anchor == nil {
		return fmt.Errorf("api key spend budget anchor is missing")
	}
	scopes := []budgetScope{{kind: "apikey", id: in.APIKeyID, anchor: key.Anchor.UTC(), limits: [3]*int64{key.Day, key.D7, key.D30}}}
	// Project-owned keys have no user subject: only the apikey buckets apply,
	// so project usage never draws on any member's personal budget.
	if key.ScopeType == biz.APIKeyScopeUser && key.ScopeID > 0 {
		var user struct {
			Day, D7, D30 *int64
			Anchor       *time.Time
		}
		if err := tx.Table("users").Clauses(clause.Locking{Strength: "SHARE"}).Select("day_limit_usd_cents AS day, d7_limit_usd_cents AS d7, d30_limit_usd_cents AS d30, limits_anchor AS anchor").Where("id=? AND access_status=? AND removed_at IS NULL", key.ScopeID, biz.AccessActive).Take(&user).Error; err != nil {
			return err
		}
		if user.Anchor == nil {
			return fmt.Errorf("user spend budget anchor is missing")
		}
		scopes = append(scopes, budgetScope{kind: "user", id: key.ScopeID, anchor: user.Anchor.UTC(), limits: [3]*int64{user.Day, user.D7, user.D30}})
	}
	sort.Slice(scopes, func(i, j int) bool {
		if scopes[i].kind == scopes[j].kind {
			return scopes[i].id < scopes[j].id
		}
		return scopes[i].kind < scopes[j].kind
	})
	now := in.Now.UTC()
	allocations := make([]spendBudgetAllocation, 0, len(scopes)*3)
	periodDays := [3]int{1, 7, 30}
	for _, scope := range scopes {
		for index, days := range periodDays {
			start, end, err := fixedBudgetPeriod(scope.anchor, now, days)
			if err != nil {
				return err
			}
			seed := spendBudgetBucket{ScopeType: scope.kind, ScopeID: scope.id, PeriodDays: days, PeriodStart: start, PeriodEnd: end, SpentAmount: "0", ReservedAmount: "0", UpdatedAt: now}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&seed).Error; err != nil {
				return err
			}
			var bucket spendBudgetBucket
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("scope_type=? AND scope_id=? AND period_days=? AND period_start=?", scope.kind, scope.id, days, start).Take(&bucket).Error; err != nil {
				return err
			}
			spent, err := parseBudgetAmount(bucket.SpentAmount)
			if err != nil {
				return err
			}
			reserved, err := parseBudgetAmount(bucket.ReservedAmount)
			if err != nil {
				return err
			}
			if limit := centsLimitUSD(scope.limits[index]); limit != nil && spent.Add(reserved).Add(in.Amount).GreaterThan(*limit) {
				reason := "apikey_spend_limit_reached"
				if scope.kind == "user" {
					reason = "member_spend_limit_reached"
				}
				return apierr.New(apierr.InsufficientBalance, "spend budget limit reached").WithDetails(map[string]any{"reason": reason, "period_days": days})
			}
			if err := tx.Model(&spendBudgetBucket{}).Where("scope_type=? AND scope_id=? AND period_days=? AND period_start=?", scope.kind, scope.id, days, start).Updates(map[string]any{"reserved_amount": reserved.Add(in.Amount).String(), "updated_at": now}).Error; err != nil {
				return err
			}
			allocations = append(allocations, spendBudgetAllocation{ReservationID: in.ReservationID, ScopeType: scope.kind, ScopeID: scope.id, PeriodDays: days, PeriodStart: start, PeriodEnd: end, ReservedAmount: in.Amount.String(), SettledAmount: "0"})
		}
	}
	// The reservation keeps a nullable user reference: project keys have no
	// user subject, so their reservation rows stay unattributed.
	var reservationUser *int64
	if key.ScopeType == biz.APIKeyScopeUser && key.ScopeID > 0 {
		reservationUser = &key.ScopeID
	}
	reservation := spendBudgetReservation{ID: in.ReservationID, RequestID: in.RequestID, APIKeyID: in.APIKeyID, UserID: reservationUser, ReservedAmount: in.Amount.String(), Status: "reserved"}
	created := now
	reservation.CreatedAt = &created
	if err := tx.Create(&reservation).Error; err != nil {
		return err
	}
	return tx.Create(&allocations).Error
}

// SettleSpendBudgetTx releases the original-period reservations and records
// actual spend there, even when settlement arrives after a period reset.
func SettleSpendBudgetTx(tx *gorm.DB, reservationID string, actual decimal.Decimal, outcome string, now time.Time) error {
	if tx == nil || reservationID == "" || actual.IsNegative() {
		return fmt.Errorf("invalid spend budget settlement")
	}
	var reservation spendBudgetReservation
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=?", reservationID).Take(&reservation).Error; err != nil {
		return err
	}
	if reservation.Status == "settled" || reservation.Status == "released" {
		return nil
	}
	if outcome == biz.SupplyOutcomeUnknown {
		return tx.Model(&reservation).Update("status", "unknown").Error
	}
	reserved, err := parseBudgetAmount(reservation.ReservedAmount)
	if err != nil {
		return err
	}
	if actual.GreaterThan(reserved) {
		return tx.Model(&reservation).Updates(map[string]any{"status": "unknown", "actual_amount": actual.String()}).Error
	}
	var allocations []spendBudgetAllocation
	if err := tx.Where("reservation_id=?", reservationID).Order("scope_type, scope_id, period_days").Find(&allocations).Error; err != nil {
		return err
	}
	for _, allocation := range allocations {
		var bucket spendBudgetBucket
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("scope_type=? AND scope_id=? AND period_days=? AND period_start=?", allocation.ScopeType, allocation.ScopeID, allocation.PeriodDays, allocation.PeriodStart).Take(&bucket).Error; err != nil {
			return err
		}
		bucketReserved, err := parseBudgetAmount(bucket.ReservedAmount)
		if err != nil {
			return err
		}
		spent, err := parseBudgetAmount(bucket.SpentAmount)
		if err != nil {
			return err
		}
		remainingReserved := bucketReserved.Sub(reserved)
		if remainingReserved.IsNegative() {
			return fmt.Errorf("spend budget reservation underflow")
		}
		if err := tx.Model(&spendBudgetBucket{}).Where("scope_type=? AND scope_id=? AND period_days=? AND period_start=?", allocation.ScopeType, allocation.ScopeID, allocation.PeriodDays, allocation.PeriodStart).Updates(map[string]any{"reserved_amount": remainingReserved.String(), "spent_amount": spent.Add(actual).String(), "updated_at": now.UTC()}).Error; err != nil {
			return err
		}
		if err := tx.Model(&spendBudgetAllocation{}).Where("reservation_id=? AND scope_type=? AND scope_id=? AND period_days=?", reservationID, allocation.ScopeType, allocation.ScopeID, allocation.PeriodDays).Update("settled_amount", actual.String()).Error; err != nil {
			return err
		}
	}
	status := "settled"
	if actual.IsZero() {
		status = "released"
	}
	settledAt, actualRaw := now.UTC(), actual.String()
	return tx.Model(&reservation).Updates(map[string]any{"status": status, "actual_amount": actualRaw, "settled_at": settledAt}).Error
}
