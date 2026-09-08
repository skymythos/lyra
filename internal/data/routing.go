package data

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type routingRepo struct {
	data *Data
	log  *log.Helper
}

// NewRoutingRepo builds the routing repository. A workspace owns many policies;
// each key has at most one selected-scope binding; priority resolves it against
// any matching all-scope policies.
func NewRoutingRepo(data *Data, logger log.Logger) biz.RoutingPolicyRepo {
	return &routingRepo{data: data, log: log.NewHelper(logger)}
}

func toRoutingPolicy(m *RoutingRule) *biz.RoutingPolicy {
	allowed := decodeStringList(m.AllowedModels)
	return &biz.RoutingPolicy{
		ID:             m.ID,
		WorkspaceID:    m.WorkspaceID,
		Name:           m.Name,
		Status:         m.Status,
		APIKeyScope:    m.APIKeyScope,
		Priority:       m.Priority,
		AllowedModels:  allowed,
		FallbackMode:   m.FallbackMode,
		FallbackChains: decodeFallbackChains(m.FallbackChains, allowed, m.FallbackModels),
		Version:        m.Version,
		CreatedAt:      m.CreatedAt,
		UpdatedAt:      m.UpdatedAt,
	}
}

func toRoutingRule(p *biz.RoutingPolicy) *RoutingRule {
	return &RoutingRule{
		ID:             p.ID,
		WorkspaceID:    p.WorkspaceID,
		Name:           p.Name,
		Status:         p.Status,
		APIKeyScope:    p.APIKeyScope,
		Priority:       p.Priority,
		AllowedModels:  encodeStringList(p.AllowedModels),
		FallbackMode:   p.FallbackMode,
		FallbackChains: encodeFallbackChains(p.FallbackChains),
		FallbackModels: []byte("[]"),
		Version:        p.Version,
		CreatedAt:      p.CreatedAt,
		UpdatedAt:      p.UpdatedAt,
	}
}

func (r *routingRepo) Get(ctx context.Context, workspaceID, policyID int64) (*biz.RoutingPolicy, error) {
	var m RoutingRule
	err := r.data.primaryDB().WithContext(ctx).
		Where("id = ? AND workspace_id = ?", policyID, workspaceID).First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return toRoutingPolicy(&m), nil
}

func (r *routingRepo) ListByWorkspace(ctx context.Context, workspaceID int64, filter biz.RoutingPolicyFilter, offset, limit int) ([]*biz.RoutingPolicy, int64, error) {
	db := r.data.primaryDB().WithContext(ctx).Model(&RoutingRule{}).
		Where("workspace_id = ?", workspaceID)
	if query := strings.TrimSpace(filter.Query); query != "" {
		db = db.Where("LOWER(name) LIKE ?", "%"+strings.ToLower(query)+"%")
	}
	if filter.Status != "" {
		db = db.Where("status = ?", filter.Status)
	}
	var total int64
	if err := db.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []RoutingRule
	db = db.Order("priority DESC").Order("id ASC")
	if limit > 0 {
		db = db.Offset(offset).Limit(limit)
	}
	if err := db.Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	out := make([]*biz.RoutingPolicy, 0, len(rows))
	for i := range rows {
		out = append(out, toRoutingPolicy(&rows[i]))
	}
	return out, total, nil
}

func (r *routingRepo) Create(ctx context.Context, p *biz.RoutingPolicy, apiKeyIDs []int64) (*biz.RoutingPolicy, error) {
	m := toRoutingRule(p)
	if err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(m).Error; err != nil {
			return err
		}
		return replaceRoutingPolicyBindings(tx, p.WorkspaceID, p.ID, apiKeyIDs)
	}); err != nil {
		return nil, err
	}
	return toRoutingPolicy(m), nil
}

func (r *routingRepo) Update(ctx context.Context, p *biz.RoutingPolicy, apiKeyIDs []int64) (*biz.RoutingPolicy, error) {
	db := r.data.primaryDB().WithContext(ctx)
	if err := db.Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&RoutingRule{}).Where("id = ? AND workspace_id = ?", p.ID, p.WorkspaceID).
			Updates(map[string]any{
				"name":            p.Name,
				"status":          p.Status,
				"api_key_scope":   p.APIKeyScope,
				"priority":        p.Priority,
				"allowed_models":  encodeStringList(p.AllowedModels),
				"fallback_mode":   p.FallbackMode,
				"fallback_chains": encodeFallbackChains(p.FallbackChains),
				"fallback_models": []byte("[]"),
				"version":         p.Version,
				"updated_at":      p.UpdatedAt,
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return gorm.ErrRecordNotFound
		}
		return replaceRoutingPolicyBindings(tx, p.WorkspaceID, p.ID, apiKeyIDs)
	}); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return r.Get(ctx, p.WorkspaceID, p.ID)
}

func replaceRoutingPolicyBindings(tx *gorm.DB, workspaceID, policyID int64, apiKeyIDs []int64) error {
	if err := tx.Where("policy_id = ? AND workspace_id = ?", policyID, workspaceID).
		Delete(&RoutingPolicyBinding{}).Error; err != nil {
		return err
	}
	seen := make(map[int64]struct{}, len(apiKeyIDs))
	bindings := make([]RoutingPolicyBinding, 0, len(apiKeyIDs))
	for _, apiKeyID := range apiKeyIDs {
		if apiKeyID == 0 {
			continue
		}
		if _, exists := seen[apiKeyID]; exists {
			continue
		}
		seen[apiKeyID] = struct{}{}
		bindings = append(bindings, RoutingPolicyBinding{
			ID: idcodec.New(), PolicyID: policyID, APIKeyID: apiKeyID,
			WorkspaceID: workspaceID, CreatedAt: time.Now(),
		})
	}
	if len(bindings) == 0 {
		return nil
	}
	return tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "api_key_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"policy_id", "workspace_id"}),
	}).Create(&bindings).Error
}

func (r *routingRepo) SetStatus(ctx context.Context, workspaceID, policyID int64, status string) (*biz.RoutingPolicy, error) {
	if err := r.data.primaryDB().WithContext(ctx).Model(&RoutingRule{}).
		Where("id = ? AND workspace_id = ?", policyID, workspaceID).
		Updates(map[string]any{"status": status, "updated_at": time.Now()}).Error; err != nil {
		return nil, err
	}
	return r.Get(ctx, workspaceID, policyID)
}

func (r *routingRepo) Delete(ctx context.Context, workspaceID, policyID int64) error {
	return r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("policy_id = ? AND workspace_id = ?", policyID, workspaceID).Delete(&RoutingPolicyBinding{}).Error; err != nil {
			return err
		}
		return tx.Where("id = ? AND workspace_id = ?", policyID, workspaceID).Delete(&RoutingRule{}).Error
	})
}

func (r *routingRepo) Bind(ctx context.Context, workspaceID, policyID, apiKeyID int64) error {
	b := &RoutingPolicyBinding{
		ID:          idcodec.New(),
		PolicyID:    policyID,
		APIKeyID:    apiKeyID,
		WorkspaceID: workspaceID,
		CreatedAt:   time.Now(),
	}
	return r.data.primaryDB().WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "api_key_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"policy_id", "workspace_id"}),
	}).Create(b).Error
}

func (r *routingRepo) Unbind(ctx context.Context, workspaceID, policyID, apiKeyID int64) error {
	db := r.data.primaryDB().WithContext(ctx).
		Where("api_key_id = ? AND workspace_id = ?", apiKeyID, workspaceID)
	if policyID != 0 {
		db = db.Where("policy_id = ?", policyID)
	}
	return db.Delete(&RoutingPolicyBinding{}).Error
}

func (r *routingRepo) GetPolicyForAPIKey(ctx context.Context, apiKeyID int64) (*biz.RoutingPolicy, error) {
	var key APIKey
	err := r.data.primaryDB().WithContext(ctx).Select("workspace_id").Where("id = ?", apiKeyID).First(&key).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var m RoutingRule
	err = r.data.primaryDB().WithContext(ctx).Model(&RoutingRule{}).
		Joins("LEFT JOIN routing_policy_bindings AS rpb ON rpb.policy_id = routing_rules.id AND rpb.api_key_id = ? AND rpb.workspace_id = routing_rules.workspace_id", apiKeyID).
		Where("routing_rules.workspace_id = ? AND routing_rules.status = ?", key.WorkspaceID, biz.RoutingStatusActive).
		Where("routing_rules.api_key_scope = ? OR (routing_rules.api_key_scope = ? AND rpb.api_key_id IS NOT NULL)", biz.RoutingAPIKeyScopeAll, biz.RoutingAPIKeyScopeSelected).
		Order("routing_rules.priority DESC").
		Order("CASE WHEN routing_rules.api_key_scope = 'selected' THEN 0 ELSE 1 END ASC").
		Order("routing_rules.id ASC").
		First(&m).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return toRoutingPolicy(&m), nil
}

func (r *routingRepo) ListAPIKeysForPolicy(ctx context.Context, workspaceID, policyID int64) ([]int64, error) {
	var ids []int64
	if err := r.data.primaryDB().WithContext(ctx).Model(&RoutingPolicyBinding{}).
		Where("workspace_id = ? AND policy_id = ?", workspaceID, policyID).Pluck("api_key_id", &ids).Error; err != nil {
		return nil, err
	}
	return ids, nil
}

func decodeStringList(raw []byte) []string {
	if len(raw) == 0 {
		return nil
	}
	var out []string
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil
	}
	return out
}

func encodeStringList(in []string) []byte {
	if len(in) == 0 {
		return []byte("[]")
	}
	b, err := json.Marshal(in)
	if err != nil {
		return []byte("[]")
	}
	return b
}

func decodeFallbackChains(raw []byte, allowed []string, legacyRaw []byte) []biz.FallbackChain {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > 0 && string(trimmed) != "[]" {
		var chains []biz.FallbackChain
		if err := json.Unmarshal(trimmed, &chains); err == nil && len(chains) > 0 {
			return chains
		}
		// A present but malformed canonical value must never revive a stale
		// policy-wide legacy chain.
		return nil
	}
	legacy := decodeStringList(legacyRaw)
	if len(allowed) == 0 || len(legacy) == 0 {
		return nil
	}
	primary := allowed[0]
	seen := make(map[string]struct{}, len(legacy))
	fallbacks := make([]string, 0, len(legacy))
	for _, model := range legacy {
		model = strings.TrimSpace(model)
		key := strings.ToLower(model)
		if model == "" || strings.EqualFold(model, primary) {
			continue
		}
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		fallbacks = append(fallbacks, model)
		if len(fallbacks) == 7 {
			break
		}
	}
	if len(fallbacks) == 0 {
		return nil
	}
	return []biz.FallbackChain{{PrimaryModel: primary, FallbackModels: fallbacks}}
}

func encodeFallbackChains(in []biz.FallbackChain) []byte {
	if len(in) == 0 {
		return []byte("[]")
	}
	b, err := json.Marshal(in)
	if err != nil {
		return []byte("[]")
	}
	return b
}
