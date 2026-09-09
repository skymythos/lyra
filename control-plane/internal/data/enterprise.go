package data

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/configcrypt"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// EnterpriseApplication is the GORM model for enterprise_applications.
type EnterpriseApplication struct {
	ID                  int64 `gorm:"primaryKey"`
	Email               string
	CompanyName         string
	ContactName         *string
	ContactPhone        *string
	Note                *string
	Status              string
	InviteCodeHash      *string
	InviteCodeExpiresAt *time.Time
	ActivatedAt         *time.Time
	Reviewer            *string
	ReviewNote          *string
	ReviewedAt          *time.Time
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

func (EnterpriseApplication) TableName() string { return "enterprise_applications" }

type EnterpriseApprovalNotificationIssuance struct {
	OperationID     string    `gorm:"column:operation_id;primaryKey"`
	ApplicationID   int64     `gorm:"column:application_id"`
	OutboxID        int64     `gorm:"column:outbox_id"`
	InviteExpiresAt time.Time `gorm:"column:invite_expires_at"`
	RequestedBy     string    `gorm:"column:requested_by"`
	CreatedAt       time.Time `gorm:"column:created_at"`
}

func (EnterpriseApprovalNotificationIssuance) TableName() string {
	return "enterprise_approval_notification_issuances"
}

type enterpriseRepo struct {
	data  *Data
	cache *APIKeyCacheWriter
	crypt *configcrypt.Manager
	log   *log.Helper
}

// NewEnterpriseRepo builds the enterprise application repository.
func NewEnterpriseRepo(data *Data, cache *APIKeyCacheWriter, crypt *configcrypt.Manager, logger log.Logger) biz.EnterpriseRepo {
	return &enterpriseRepo{data: data, cache: cache, crypt: crypt, log: log.NewHelper(logger)}
}

func strp(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func nilIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func toBizEnterpriseApp(m *EnterpriseApplication) *biz.EnterpriseApplication {
	return &biz.EnterpriseApplication{
		ID:           m.ID,
		Email:        m.Email,
		CompanyName:  m.CompanyName,
		ContactName:  strp(m.ContactName),
		ContactPhone: strp(m.ContactPhone),
		Note:         strp(m.Note),
		Status:       m.Status,
		Reviewer:     strp(m.Reviewer),
		ReviewNote:   strp(m.ReviewNote),
		ReviewedAt:   m.ReviewedAt,
		ActivatedAt:  m.ActivatedAt,
		CreatedAt:    m.CreatedAt,
	}
}

func (r *enterpriseRepo) CreateApplication(ctx context.Context, app *biz.EnterpriseApplication) error {
	now := time.Now()
	m := &EnterpriseApplication{
		ID:           app.ID,
		Email:        app.Email,
		CompanyName:  app.CompanyName,
		ContactName:  nilIfEmpty(app.ContactName),
		ContactPhone: nilIfEmpty(app.ContactPhone),
		Note:         nilIfEmpty(app.Note),
		Status:       app.Status,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	res := r.data.primaryDB().WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(m)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return biz.ErrEnterpriseApplicationConflict
	}
	return nil
}

func (r *enterpriseRepo) GetOpenByEmailAndCompany(ctx context.Context, email, company string) (*biz.EnterpriseApplication, error) {
	var m EnterpriseApplication
	err := r.data.primaryDB().WithContext(ctx).
		Where("email = ? AND LOWER(company_name) = LOWER(?) AND status IN ?", email, company, []string{"pending", "approved"}).
		Order("created_at DESC").First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return toBizEnterpriseApp(&m), nil
}

func (r *enterpriseRepo) GetByID(ctx context.Context, id int64) (*biz.EnterpriseApplication, error) {
	var m EnterpriseApplication
	err := r.data.primaryDB().WithContext(ctx).Where("id = ?", id).First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return toBizEnterpriseApp(&m), nil
}

func (r *enterpriseRepo) ListByStatus(ctx context.Context, status string, limit int) ([]*biz.EnterpriseApplication, error) {
	db := r.data.primaryDB().WithContext(ctx).Model(&EnterpriseApplication{})
	if status != "" {
		db = db.Where("status = ?", status)
	}
	var rows []EnterpriseApplication
	if err := db.Order("created_at DESC").Limit(limit).Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]*biz.EnterpriseApplication, 0, len(rows))
	for i := range rows {
		out = append(out, toBizEnterpriseApp(&rows[i]))
	}
	return out, nil
}

func (r *enterpriseRepo) Approve(ctx context.Context, id int64, codeHash string, expiresAt time.Time, reviewer string) error {
	now := time.Now()
	res := r.data.primaryDB().WithContext(ctx).Model(&EnterpriseApplication{}).
		Where("id = ? AND status <> ?", id, "activated").
		Updates(map[string]any{
			"status":                 "approved",
			"invite_code_hash":       codeHash,
			"invite_code_expires_at": expiresAt,
			"reviewer":               nilIfEmpty(reviewer),
			"reviewed_at":            now,
			"updated_at":             now,
		})
	return res.Error
}

func approvalResendOutboxID(applicationID int64, operationID string) int64 {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d\x00%s", applicationID, operationID)))
	const low62 = uint64(1<<62) - 1
	return int64(uint64(1<<62) | (binary.BigEndian.Uint64(sum[:8]) & low62))
}

func (r *enterpriseRepo) RequeueApprovalNotification(
	ctx context.Context,
	id int64,
	operationID, requestedBy, codeHash string,
	expiresAt time.Time,
	mail biz.MailIntent,
) (int64, time.Time, error) {
	event, err := buildMailOutboxEvent(r.crypt, mail)
	if err != nil {
		return 0, time.Time{}, err
	}
	event.ID = approvalResendOutboxID(id, operationID)
	event.AggregateID = fmt.Sprintf("enterprise_application:%d:approval_resend:%s", id, operationID)
	now := time.Now()
	var persistedExpiry time.Time
	err = r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var app EnterpriseApplication
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", id).First(&app).Error; err != nil {
			return err
		}
		var existing EnterpriseApprovalNotificationIssuance
		err := tx.Where("operation_id = ?", operationID).First(&existing).Error
		if err == nil {
			if existing.ApplicationID == id {
				event.ID = existing.OutboxID
				persistedExpiry = existing.InviteExpiresAt
				return nil
			}
			return errors.New("approval resend operation_id already belongs to another application")
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if app.Status != "approved" || app.ActivatedAt != nil {
			return biz.ErrEnterpriseReviewConflict
		}
		res := tx.Model(&EnterpriseApplication{}).
			Where("id = ? AND status = ? AND activated_at IS NULL", id, "approved").
			Updates(map[string]any{
				"invite_code_hash":       codeHash,
				"invite_code_expires_at": expiresAt,
				"updated_at":             now,
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return biz.ErrEnterpriseReviewConflict
		}
		persistedExpiry = expiresAt
		if err := tx.Create(&EventOutbox{
			ID: event.ID, Aggregate: event.Aggregate, AggregateID: event.AggregateID,
			Event: event.Event, Payload: event.Payload, NextAttemptAt: event.NextAttemptAt, CreatedAt: now,
		}).Error; err != nil {
			return err
		}
		return tx.Create(&EnterpriseApprovalNotificationIssuance{
			OperationID: operationID, ApplicationID: id, OutboxID: event.ID,
			InviteExpiresAt: expiresAt, RequestedBy: requestedBy, CreatedAt: now,
		}).Error
	})
	if err != nil {
		return 0, time.Time{}, err
	}
	return event.ID, persistedExpiry, nil
}

func (r *enterpriseRepo) Reject(ctx context.Context, id int64, reviewer, reason string, mail biz.MailIntent) error {
	now := time.Now()
	event, err := buildMailOutboxEvent(r.crypt, mail)
	if err != nil {
		return err
	}
	return r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&EnterpriseApplication{}).
			Where("id = ? AND status IN ?", id, []string{"pending", "approved"}).
			Updates(map[string]any{
				"status":      "rejected",
				"reviewer":    nilIfEmpty(reviewer),
				"review_note": nilIfEmpty(reason),
				"reviewed_at": now,
				"updated_at":  now,
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return biz.ErrEnterpriseReviewConflict
		}
		return tx.Create(&EventOutbox{
			ID: event.ID, Aggregate: event.Aggregate, AggregateID: event.AggregateID,
			Event: event.Event, Payload: event.Payload, NextAttemptAt: event.NextAttemptAt, CreatedAt: now,
		}).Error
	})
}

func (r *enterpriseRepo) ActivateAndProvision(
	ctx context.Context,
	in biz.EnterpriseActivationInput,
) (*biz.EnterpriseActivationResult, bool, error) {
	now := time.Now()
	enterpriseWorkspaceID := idcodec.New()
	enterpriseMemberID := idcodec.New()
	var defaultKeyID int64
	var result biz.EnterpriseActivationResult
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var app EnterpriseApplication
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where(
				"email = ? AND invite_code_hash = ? AND status = ? AND invite_code_expires_at > ? AND activated_at IS NULL",
				in.Email, in.InviteCodeHash, "approved", now,
			).
			Take(&app).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}

		var userRow User
		err = tx.Where("email_normalized = ?", in.Email).Take(&userRow).Error
		personalWorkspaceCreated := false
		if errors.Is(err, gorm.ErrRecordNotFound) {
			if in.NewUser == nil {
				return errors.New("new enterprise user inputs are required")
			}
			userID := idcodec.New()
			personalWorkspaceID := idcodec.New()
			personalMemberID := idcodec.New()
			if err := createUserWorkspaceRows(tx, *in.NewUser, userID, personalWorkspaceID, personalMemberID, now); err != nil {
				return err
			}
			if err := tx.Where("id = ?", userID).Take(&userRow).Error; err != nil {
				return err
			}
			personalWorkspaceCreated = true
		} else if err != nil {
			return err
		}

		var pair *biz.TokenPair
		var challengeToken string
		var activeMFA int64
		if err := tx.Model(&UserMFAFactor{}).
			Where("user_id = ? AND factor_type = 'totp' AND status = 'active'", userRow.ID).
			Count(&activeMFA).Error; err != nil {
			return err
		}
		if activeMFA > 0 {
			if in.PrepareMFAChallenge == nil {
				return errors.New("enterprise mfa challenge factory is required")
			}
			var challenge biz.MFAChallenge
			challengeToken, challenge, err = in.PrepareMFAChallenge(toBizUser(&userRow))
			if err != nil {
				return err
			}
			if challengeToken == "" || challenge.UserID != userRow.ID {
				return errors.New("enterprise mfa challenge factory returned invalid result")
			}
			if err := createMFAChallengeTx(tx, challenge); err != nil {
				return err
			}
		} else {
			if in.PrepareSession == nil {
				return errors.New("enterprise session factory is required")
			}
			var session *biz.SessionRecord
			pair, session, err = in.PrepareSession(toBizUser(&userRow))
			if err != nil {
				return err
			}
			if pair == nil || session == nil || session.UserID != userRow.ID {
				return errors.New("enterprise session factory returned invalid result")
			}
			if err := createRootSession(tx, session); err != nil {
				return err
			}
		}

		workspaceRow := Workspace{
			ID: enterpriseWorkspaceID, Type: biz.WorkspaceTypeEnterprise, Label: in.CompanyName,
			OwnerUserID: userRow.ID, Timezone: workspaceTimezoneForCreator(userRow.Timezone),
			CreatedAt: now, UpdatedAt: now,
		}
		if err := tx.Create(&workspaceRow).Error; err != nil {
			return err
		}
		memberRow := WorkspaceMember{
			ID: enterpriseMemberID, WorkspaceID: enterpriseWorkspaceID, UserID: &userRow.ID,
			Email: userRow.Email, Name: &userRow.Name, Role: biz.RoleAdmin, Status: biz.MemberActive,
			JoinedAt: &now, CreatedAt: now, UpdatedAt: now,
		}
		if err := tx.Create(&memberRow).Error; err != nil {
			return err
		}
		if err := tx.Create(newWorkspaceWallet(enterpriseWorkspaceID, now)).Error; err != nil {
			return err
		}
		key, created, _, err := ensureMemberDefaultAPIKey(
			tx, enterpriseWorkspaceID, enterpriseMemberID, userRow.ID, now,
		)
		if err != nil {
			return err
		}
		if created {
			defaultKeyID = key.ID
		}

		res := tx.Model(&EnterpriseApplication{}).
			Where("id = ? AND status = ? AND activated_at IS NULL", app.ID, "approved").
			Updates(map[string]any{"status": "activated", "activated_at": now, "updated_at": now})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return biz.ErrEnterpriseReviewConflict
		}
		app.Status = "activated"
		app.ActivatedAt = &now
		app.UpdatedAt = now
		result = biz.EnterpriseActivationResult{
			Application:              toBizEnterpriseApp(&app),
			User:                     toBizUser(&userRow),
			EnterpriseWorkspace:      toBizWorkspace(&workspaceRow),
			PersonalWorkspaceCreated: personalWorkspaceCreated,
			TokenPair:                pair,
			MFAChallengeToken:        challengeToken,
		}
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	if result.Application == nil {
		return nil, false, nil
	}
	if defaultKeyID != 0 && r.cache != nil {
		r.cache.OnAPIKeyChange(ctx, defaultKeyID)
	}
	return &result, true, nil
}
