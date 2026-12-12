package data

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const platformSingletonID int64 = 1

type platformRepo struct {
	data  *Data
	cache *APIKeyCacheWriter
}

func isUniqueViolation(err error) bool {
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return true
	}
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

func NewPlatformRepo(data *Data, cache *APIKeyCacheWriter) biz.PlatformRepo {
	return &platformRepo{data: data, cache: cache}
}

func decodeAPIKeyDefaultLimits(raw []byte) *biz.APIKeyDefaultLimits {
	if len(raw) == 0 {
		return nil
	}
	var value biz.APIKeyDefaultLimits
	if json.Unmarshal(raw, &value) != nil {
		return nil
	}
	return &value
}

func decodeSettings(raw []byte) *biz.PlatformFeatureSettings {
	if len(raw) == 0 {
		return nil
	}
	var value biz.PlatformFeatureSettings
	if json.Unmarshal(raw, &value) != nil {
		return nil
	}
	return &value
}

func toBizPlatformSettings(row *PlatformSettings) *biz.PlatformSettings {
	if row == nil {
		return nil
	}
	return &biz.PlatformSettings{
		CreatorUserID: row.CreatorUserID, Label: row.Label,
		Timezone:            biz.PlatformTimezoneOrDefault(row.Timezone),
		APIKeyDefaultLimits: decodeAPIKeyDefaultLimits(row.APIKeyDefaultLimits),
		Settings:            decodeSettings(row.Settings), CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}
}

func toBizMember(row *User) *biz.Member {
	if row == nil {
		return nil
	}
	return &biz.Member{
		UserID: row.ID, Name: row.Name, Email: row.Email, AvatarURL: avatarURLString(row.AvatarURL), Role: row.Role,
		AccountStatus: row.Status, AccessStatus: row.AccessStatus,
		DayLimitUsdCents: row.DayLimitUsdCents, D7LimitUsdCents: row.D7LimitUsdCents,
		D30LimitUsdCents: row.D30LimitUsdCents, LimitsAnchor: row.LimitsAnchor,
		JoinedAt: row.JoinedAt, LastActiveAt: row.LastActiveAt, RemovedAt: row.RemovedAt,
	}
}

func (r *platformRepo) GetSettings(ctx context.Context) (*biz.PlatformSettings, error) {
	var row PlatformSettings
	err := r.data.primaryDB().WithContext(ctx).Where("id = ?", platformSingletonID).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return toBizPlatformSettings(&row), nil
}

func (r *platformRepo) UpdateSettings(ctx context.Context, fields map[string]any) (*biz.PlatformSettings, error) {
	updates := map[string]any{"updated_at": time.Now()}
	for key, value := range fields {
		switch key {
		case "api_key_default_limits", "settings":
			raw, err := json.Marshal(value)
			if err != nil {
				return nil, err
			}
			updates[key] = raw
		default:
			updates[key] = value
		}
	}
	db := r.data.primaryDB().WithContext(ctx)
	result := db.Model(&PlatformSettings{}).Where("id = ?", platformSingletonID).Updates(updates)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 0 {
		return nil, nil
	}
	return r.GetSettings(ctx)
}

func (r *platformRepo) ListMembers(ctx context.Context, filter biz.MemberListFilter, offset, limit int) ([]*biz.Member, int64, error) {
	db := r.data.primaryDB().WithContext(ctx).Model(&User{}).Where("removed_at IS NULL")
	if filter.AccessStatus != "" && filter.AccessStatus != "all" {
		db = db.Where("access_status = ?", filter.AccessStatus)
	}
	if filter.Role != "" && filter.Role != "all" {
		db = db.Where("role = ?", filter.Role)
	}
	if filter.Query != "" {
		like := "%" + strings.ToLower(filter.Query) + "%"
		db = db.Where("LOWER(name) LIKE ? OR email_normalized LIKE ?", like, like)
	}
	// The month-spend window follows the platform timezone; resolve it before
	// paging so the optional sort join and the per-row spend reuse one period.
	settings, err := r.GetSettings(ctx)
	if err != nil {
		return nil, 0, err
	}
	location, _ := time.LoadLocation(biz.DefaultPlatformTimezone)
	if settings != nil {
		if configured, loadErr := time.LoadLocation(settings.Timezone); loadErr == nil {
			location = configured
		}
	}
	now := time.Now().In(location)
	periodStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, location)
	periodEnd := periodStart.AddDate(0, 1, 0)
	if filter.Sort == biz.MemberSortMonthSpendUsd {
		db = db.Joins(
			"LEFT JOIN (SELECT user_id, COALESCE(SUM(cost_usd), 0) AS month_spend FROM usage_records WHERE ts >= ? AND ts < ? GROUP BY user_id) month_spend_agg ON month_spend_agg.user_id = users.id",
			periodStart.UTC(), periodEnd.UTC(),
		)
	}
	var total int64
	if err := db.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	if filter.Sort == biz.MemberSortMonthSpendUsd {
		if filter.Order == biz.MemberSortAsc {
			db = db.Order("month_spend_agg.month_spend ASC NULLS LAST, id ASC")
		} else {
			db = db.Order("month_spend_agg.month_spend DESC NULLS LAST, id DESC")
		}
	} else {
		db = db.Order("joined_at ASC, id ASC")
	}
	var rows []User
	if err := db.Offset(offset).Limit(limit).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	userIDs := make([]int64, 0, len(rows))
	for i := range rows {
		userIDs = append(userIDs, rows[i].ID)
	}
	spendByUser := map[int64]string{}
	if len(userIDs) > 0 {
		var spendRows []struct {
			UserID int64
			USD    string
		}
		if err := r.data.primaryDB().WithContext(ctx).Table("usage_records").
			Select("user_id, COALESCE(SUM(cost_usd), 0)::text AS usd").
			Where("user_id IN ? AND ts >= ? AND ts < ?", userIDs, periodStart.UTC(), periodEnd.UTC()).
			Group("user_id").Scan(&spendRows).Error; err != nil {
			return nil, 0, err
		}
		for _, spend := range spendRows {
			spendByUser[spend.UserID] = spend.USD
		}
	}
	out := make([]*biz.Member, 0, len(rows))
	for i := range rows {
		member := toBizMember(&rows[i])
		member.IsPlatformCreator = settings != nil && settings.CreatorUserID == member.UserID
		member.MonthSpendUSD = spendByUser[member.UserID]
		out = append(out, member)
	}
	return out, total, nil
}

func (r *platformRepo) GetMember(ctx context.Context, userID int64) (*biz.Member, error) {
	var row User
	err := r.data.primaryDB().WithContext(ctx).Where("id = ?", userID).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	member := toBizMember(&row)
	var settings PlatformSettings
	if err := r.data.primaryDB().WithContext(ctx).Select("creator_user_id").Where("id = ?", platformSingletonID).Take(&settings).Error; err == nil {
		member.IsPlatformCreator = settings.CreatorUserID == userID
	}
	return member, nil
}

func (r *platformRepo) CreateMemberAccount(ctx context.Context, in biz.NewUserInput) (*biz.Member, error) {
	now := time.Now()
	role := in.Role
	if role == "" {
		role = biz.RoleMember
	}
	accessStatus := in.AccessStatus
	if accessStatus == "" {
		accessStatus = biz.AccessActive
	}
	row := &User{
		ID: idcodec.New(), Email: in.Email, EmailNormalized: in.Email,
		PasswordHash: in.PasswordHash, Name: in.Name, Status: "active",
		Role: role, AccessStatus: accessStatus, JoinedAt: now,
		LimitsAnchor: now, Locale: in.Locale, LocaleConfirmedAt: in.LocaleConfirmedAt,
		Timezone: biz.PlatformTimezoneOrDefault(in.Timezone), IsProfileComplete: true,
		CreatedAt: now, UpdatedAt: now,
	}
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if in.SpendLimitsProvided {
			row.DayLimitUsdCents, row.D7LimitUsdCents, row.D30LimitUsdCents =
				in.DayLimitUsdCents, in.D7LimitUsdCents, in.D30LimitUsdCents
		} else {
			defaults, err := loadDefaultSpendingLimits(tx)
			if err != nil {
				return err
			}
			row.DayLimitUsdCents, row.D7LimitUsdCents, row.D30LimitUsdCents =
				defaults.DayLimitUsdCents, defaults.D7LimitUsdCents, defaults.D30LimitUsdCents
		}
		if err := tx.Create(row).Error; err != nil {
			if isUniqueViolation(err) {
				return biz.ErrAccountEmailExists
			}
			return err
		}
		_, _, _, keyErr := ensureUserDefaultAPIKey(tx, row.ID, now)
		return keyErr
	})
	if err != nil {
		return nil, err
	}
	return toBizMember(row), nil
}

func (r *platformRepo) UpdateMember(ctx context.Context, actorID, userID int64, fields map[string]any) (*biz.Member, error) {
	member, _, err := r.changeMember(ctx, actorID, userID, fields, false)
	return member, err
}

func (r *platformRepo) RemoveMemberAccess(ctx context.Context, actorID, userID int64) (int64, error) {
	_, count, err := r.changeMember(ctx, actorID, userID, map[string]any{"access_status": biz.AccessSuspended}, true)
	return count, err
}

func (r *platformRepo) changeMember(ctx context.Context, actorID, userID int64, fields map[string]any, remove bool) (*biz.Member, int64, error) {
	var keyIDs []int64
	var member *biz.Member
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var settings PlatformSettings
		if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Select("creator_user_id").Where("id = ?", platformSingletonID).Take(&settings).Error; err != nil {
			return err
		}
		var users []User
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id IN ?", []int64{actorID, userID}).Order("id").Find(&users).Error; err != nil {
			return err
		}
		var target *User
		authorized := false
		for i := range users {
			u := &users[i]
			if u.ID == actorID {
				authorized = u.Status == "active" && u.Role == biz.RoleAdmin && u.AccessStatus == biz.AccessActive && u.RemovedAt == nil
			}
			if u.ID == userID {
				target = u
			}
		}
		if !authorized {
			return apierr.New(apierr.PermissionDenied, "requires active platform administrator")
		}
		if target == nil || target.RemovedAt != nil {
			return apierr.New(apierr.ResourceNotFound, "member not found")
		}
		creator := settings.CreatorUserID == userID
		suspend := fields["access_status"] == biz.AccessSuspended
		if creator && (suspend || fields["role"] == biz.RoleMember) {
			return apierr.New(apierr.PlatformCreatorProtected, "platform creator is protected")
		}
		if suspend && actorID == userID {
			return apierr.New(apierr.SelfSuspensionForbidden, "current administrator cannot suspend itself")
		}
		now := time.Now()
		if remove {
			fields["removed_at"] = now
		}
		if len(fields) > 0 {
			fields["updated_at"] = now
			result := tx.Model(target).Clauses(clause.Returning{}).Where("id = ?", userID).Updates(fields)
			if isUniqueViolation(result.Error) {
				return biz.ErrAccountEmailExists
			}
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return apierr.New(apierr.ResourceNotFound, "member not found")
			}
		}
		if suspend {
			if err := tx.Model(&APIKey{}).Clauses(clause.Locking{Strength: "UPDATE"}).
				Where("scope_type = ? AND scope_id = ? AND status = ?", biz.APIKeyScopeUser, userID, biz.APIKeyActive).
				Order("id").Pluck("id", &keyIDs).Error; err != nil {
				return err
			}
			if len(keyIDs) > 0 {
				if err := tx.Model(&APIKey{}).Where("id IN ?", keyIDs).Updates(map[string]any{"status": biz.APIKeyDisabled, "updated_at": now}).Error; err != nil {
					return err
				}
			}
		}
		if remove {
			if err := tx.Where("user_id = ?", userID).Delete(&ProjectMember{}).Error; err != nil {
				return err
			}
		}
		member = toBizMember(target)
		member.IsPlatformCreator = creator
		return nil
	})
	if err != nil {
		return nil, 0, err
	}
	if r.cache != nil {
		for _, keyID := range keyIDs {
			r.cache.OnAPIKeyChange(ctx, keyID)
		}
	}
	return member, int64(len(keyIDs)), nil
}

// avatarURLString coalesces the optional avatar column for API projection.
func avatarURLString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
