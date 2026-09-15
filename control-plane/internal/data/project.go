package data

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/apigo-labs/gateway-control-plane/pkg/crypto"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type projectRepo struct {
	data  *Data
	cache biz.APIKeyCacheWriter
	log   *log.Helper
}

// NewProjectRepo constructs the project repository. The cache writer is used
// to refresh the gateway snapshot of a project key after project changes.
func NewProjectRepo(data *Data, cache biz.APIKeyCacheWriter, logger log.Logger) biz.ProjectRepo {
	return &projectRepo{data: data, cache: cache, log: log.NewHelper(logger)}
}

func toBizProject(m *Project) *biz.Project {
	description := ""
	if m.Description != nil {
		description = *m.Description
	}
	return &biz.Project{
		ID:          m.ID,
		Name:        m.Name,
		Description: description,
		Status:      m.Status,
		CreatedAt:   m.CreatedAt,
		UpdatedAt:   m.UpdatedAt,
	}
}

// loadProjectMembers fills the member lists and key-existence flags for the
// given projects in two batched queries.
func (r *projectRepo) loadProjectMembers(ctx context.Context, projects []*biz.Project) error {
	if len(projects) == 0 {
		return nil
	}
	ids := make([]int64, 0, len(projects))
	for _, p := range projects {
		ids = append(ids, p.ID)
	}
	var memberRows []struct {
		ProjectID int64
		UserID    int64
		Name      string
		Email     string
		AvatarURL *string
		JoinedAt  time.Time
	}
	if err := r.data.primaryDB().WithContext(ctx).
		Table("project_members pm").
		Select("pm.project_id, pm.user_id, u.name, u.email, u.avatar_url, pm.created_at AS joined_at").
		Joins("JOIN users u ON u.id = pm.user_id").
		Where("pm.project_id IN ?", ids).
		Order("pm.created_at ASC, pm.user_id ASC").
		Find(&memberRows).Error; err != nil {
		return err
	}
	membersByProject := make(map[int64][]biz.ProjectMemberView, len(projects))
	for _, row := range memberRows {
		membersByProject[row.ProjectID] = append(membersByProject[row.ProjectID], biz.ProjectMemberView{
			UserID: row.UserID, Name: row.Name, Email: row.Email, AvatarURL: avatarURLString(row.AvatarURL), JoinedAt: row.JoinedAt,
		})
	}
	var keyRows []struct {
		ID           int64
		ScopeID      int64
		SecretPrefix string
		Status       string
	}
	if err := r.data.primaryDB().WithContext(ctx).Model(&APIKey{}).
		Select("id, scope_id, secret_prefix, status").
		Where("scope_type = ? AND scope_id IN ? AND status <> ?", biz.APIKeyScopeProject, ids, biz.APIKeyDeleted).
		Find(&keyRows).Error; err != nil {
		return err
	}
	keysByProject := make(map[int64]*biz.ProjectKeyView, len(keyRows))
	for i := range keyRows {
		row := keyRows[i]
		keysByProject[row.ScopeID] = &biz.ProjectKeyView{
			ID: row.ID, RequestPrefix: row.SecretPrefix, Status: row.Status,
		}
	}
	for _, p := range projects {
		p.Members = membersByProject[p.ID]
		p.Key = keysByProject[p.ID]
		p.HasKey = p.Key != nil
	}
	return nil
}

func (r *projectRepo) Create(ctx context.Context, name, description string, now time.Time) (*biz.Project, error) {
	var descriptionPtr *string
	if description != "" {
		descriptionPtr = &description
	}
	project := &Project{
		ID: idcodec.New(), Name: name, Description: descriptionPtr,
		Status: biz.ProjectActive, CreatedAt: now, UpdatedAt: now,
	}
	if err := r.data.primaryDB().WithContext(ctx).Create(project).Error; err != nil {
		return nil, err
	}
	return toBizProject(project), nil
}

func (r *projectRepo) List(ctx context.Context, userID *int64, filter biz.ProjectListFilter) ([]*biz.Project, error) {
	db := r.data.primaryDB().WithContext(ctx).Model(&Project{})
	if userID != nil {
		db = db.Joins("JOIN project_members pm ON pm.project_id = projects.id AND pm.user_id = ?", *userID)
	}
	if filter.Name != "" {
		like := "%" + strings.ToLower(filter.Name) + "%"
		db = db.Where("LOWER(projects.name) LIKE ?", like)
	}
	if filter.Description != "" {
		like := "%" + strings.ToLower(filter.Description) + "%"
		db = db.Where("LOWER(COALESCE(projects.description, '')) LIKE ?", like)
	}
	if filter.Status != "" && filter.Status != "all" {
		db = db.Where("projects.status = ?", filter.Status)
	}
	var rows []Project
	if err := db.Order("projects.created_at DESC").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]*biz.Project, 0, len(rows))
	for i := range rows {
		out = append(out, toBizProject(&rows[i]))
	}
	if err := r.loadProjectMembers(ctx, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *projectRepo) Get(ctx context.Context, projectID int64) (*biz.Project, error) {
	var m Project
	err := r.data.primaryDB().WithContext(ctx).Where("id = ?", projectID).First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	project := toBizProject(&m)
	if err := r.loadProjectMembers(ctx, []*biz.Project{project}); err != nil {
		return nil, err
	}
	return project, nil
}

func (r *projectRepo) Update(ctx context.Context, projectID int64, name, description *string, now time.Time) (*biz.Project, error) {
	upd := map[string]any{"updated_at": now}
	if name != nil {
		upd["name"] = *name
	}
	if description != nil {
		if *description == "" {
			upd["description"] = nil
		} else {
			upd["description"] = *description
		}
	}
	result := r.data.primaryDB().WithContext(ctx).Model(&Project{}).Where("id = ?", projectID).Updates(upd)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 0 {
		return nil, nil
	}
	return r.Get(ctx, projectID)
}

// SetStatus flips the project status and writes the owned project API key to
// the matching status in the same transaction. Gateway usage then reads only
// api_keys.status.
func (r *projectRepo) SetStatus(ctx context.Context, projectID int64, status string, now time.Time) (*biz.Project, error) {
	keyStatus := biz.APIKeyDisabled
	if status == biz.ProjectActive {
		keyStatus = biz.APIKeyActive
	}
	var keyIDs []int64
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&Project{}).Where("id = ?", projectID).
			Updates(map[string]any{"status": status, "updated_at": now})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		if err := tx.Model(&APIKey{}).Where("scope_type = ? AND scope_id = ? AND status <> ?",
			biz.APIKeyScopeProject, projectID, biz.APIKeyDeleted).
			Updates(map[string]any{"status": keyStatus, "updated_at": now}).Error; err != nil {
			return err
		}
		return tx.Model(&APIKey{}).Where("scope_type = ? AND scope_id = ? AND status <> ?",
			biz.APIKeyScopeProject, projectID, biz.APIKeyDeleted).Pluck("id", &keyIDs).Error
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	for _, keyID := range keyIDs {
		if r.cache != nil {
			r.cache.OnAPIKeyChange(ctx, keyID)
		}
	}
	return r.Get(ctx, projectID)
}

// ReconcileKeyStatuses aligns every non-deleted project key with its project's
// status, repairing rows last written before the transactional sync existed.
// Each repaired key's gateway snapshot is refreshed afterwards. The ::text
// casts bridge the distinct apikey_status/project_status enum types.
func (r *projectRepo) ReconcileKeyStatuses(ctx context.Context, now time.Time) ([]int64, error) {
	var ids []int64
	err := r.data.primaryDB().WithContext(ctx).Raw(`
			UPDATE api_keys AS k
			SET status = p.status::text::apikey_status, updated_at = ?
			FROM projects AS p
			WHERE k.scope_type = ? AND k.scope_id = p.id
				AND k.status <> ? AND k.status::text <> p.status::text
			RETURNING k.id`,
		now, biz.APIKeyScopeProject, biz.APIKeyDeleted).Scan(&ids).Error
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		if r.cache != nil {
			r.cache.OnAPIKeyChange(ctx, id)
		}
	}
	return ids, nil
}

func (r *projectRepo) BindMember(ctx context.Context, projectID, userID int64, now time.Time) error {
	return r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var project Project
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", projectID).Take(&project).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return apierr.New(apierr.ResourceNotFound, "project not found")
			}
			return err
		}
		var member User
		if err := tx.Where("id = ?", userID).Take(&member).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return apierr.New(apierr.MemberNotFound, "member not found")
			}
			return err
		}
		if member.RemovedAt != nil {
			return apierr.New(apierr.MemberNotFound, "member not found")
		}
		membership := &ProjectMember{ID: idcodec.New(), ProjectID: projectID, UserID: userID, CreatedAt: now}
		if err := tx.Create(membership).Error; err != nil {
			if isDuplicateKeyError(err) {
				return apierr.New(apierr.MemberAlreadyJoined, "member is already bound to this project")
			}
			return err
		}
		return nil
	})
}

func (r *projectRepo) UnbindMember(ctx context.Context, projectID, userID int64) error {
	result := r.data.primaryDB().WithContext(ctx).
		Where("project_id = ? AND user_id = ?", projectID, userID).
		Delete(&ProjectMember{})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return apierr.New(apierr.ResourceNotFound, "membership not found")
	}
	return nil
}

func (r *projectRepo) IsProjectMember(ctx context.Context, projectID, userID int64) (bool, error) {
	var count int64
	err := r.data.primaryDB().WithContext(ctx).Model(&ProjectMember{}).
		Where("project_id = ? AND user_id = ?", projectID, userID).Count(&count).Error
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

func (r *projectRepo) ProjectIDsByUser(ctx context.Context, userID int64) ([]int64, error) {
	var ids []int64
	err := r.data.primaryDB().WithContext(ctx).Model(&ProjectMember{}).
		Where("user_id = ?", userID).Order("project_id").Pluck("project_id", &ids).Error
	if err != nil {
		return nil, err
	}
	return ids, nil
}

// ProvisionKey creates the single project-owned API key. An existing
// non-deleted key is returned without a secret.
func (r *projectRepo) ProvisionKey(ctx context.Context, projectID int64, now time.Time) (*biz.APIKey, string, bool, error) {
	var created bool
	var secret string
	var keyID int64
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var project Project
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", projectID).Take(&project).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return apierr.New(apierr.ResourceNotFound, "project not found")
			}
			return err
		}
		var existing APIKey
		err := tx.Where("scope_type = ? AND scope_id = ? AND status <> ?",
			biz.APIKeyScopeProject, projectID, biz.APIKeyDeleted).Take(&existing).Error
		if err == nil {
			keyID = existing.ID
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		raw, err := crypto.GenerateRandomToken(24)
		if err != nil {
			return err
		}
		secret = "sk-apg-" + raw
		encrypted, err := biz.EncryptAPIKeySecret(secret, biz.APIKeyScopeProject, projectID)
		if err != nil {
			return err
		}
		defaults, err := loadDefaultSpendingLimits(tx)
		if err != nil {
			return err
		}
		use := "project default"
		keyStatus := biz.APIKeyDisabled
		if project.Status == biz.ProjectActive {
			keyStatus = biz.APIKeyActive
		}
		key := &APIKey{
			ID: idcodec.New(), ScopeType: biz.APIKeyScopeProject, ScopeID: projectID,
			Name: "default", Use: &use,
			SecretHash:   crypto.HashAPIKey(secret),
			SecretPrefix: maskSecret(secret), SecretEncrypted: encrypted,
			Status: keyStatus, AutoCreated: true,
			DayLimitUsdCents: defaults.DayLimitUsdCents,
			D7LimitUsdCents:  defaults.D7LimitUsdCents,
			D30LimitUsdCents: defaults.D30LimitUsdCents,
			LimitsAnchor:     &now, CreatedAt: now, UpdatedAt: now,
		}
		if err := tx.Create(key).Error; err != nil {
			if isDuplicateKeyError(err) {
				return apierr.New(apierr.ProjectKeyExists, "project already has an API key")
			}
			return err
		}
		keyID = key.ID
		created = true
		return nil
	})
	if err != nil {
		return nil, "", false, err
	}
	if created && r.cache != nil {
		r.cache.OnAPIKeyChange(ctx, keyID)
	}
	key, err := r.getAPIKeyByIDForProject(ctx, keyID)
	if err != nil {
		return nil, "", false, err
	}
	return key, secret, created, nil
}

func (r *projectRepo) getAPIKeyByIDForProject(ctx context.Context, keyID int64) (*biz.APIKey, error) {
	var m APIKey
	if err := r.data.primaryDB().WithContext(ctx).
		Select(apiKeySafeColumns).
		Where("id = ? AND status <> ?", keyID, biz.APIKeyDeleted).
		Take(&m).Error; err != nil {
		return nil, err
	}
	return toBizAPIKey(&m), nil
}

// isDuplicateKeyError reports a unique-constraint violation across drivers.
func isDuplicateKeyError(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "duplicate key") || strings.Contains(message, "unique constraint")
}
