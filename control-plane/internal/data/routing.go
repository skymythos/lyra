package data

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type routingRepo struct {
	data *Data
	log  *log.Helper
}

// NewRoutingRepo builds the routing repository. A platform owns many policies;
// each key has at most one selected-scope binding; priority resolves it against
// any matching all-scope policies.
func NewRoutingRepo(data *Data, logger log.Logger) biz.RoutingPolicyRepo {
	return &routingRepo{data: data, log: log.NewHelper(logger)}
}

func toRoutingPolicy(m *RoutingRule) *biz.RoutingPolicy {
	allowed := decodeStringList(m.AllowedModels)
	return &biz.RoutingPolicy{
		ID:             m.ID,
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

func (r *routingRepo) Get(ctx context.Context, policyID int64) (*biz.RoutingPolicy, error) {
	var m RoutingRule
	err := r.data.primaryDB().WithContext(ctx).
		Where("id = ?", policyID).First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return toRoutingPolicy(&m), nil
}

func (r *routingRepo) List(ctx context.Context, filter biz.RoutingPolicyFilter, offset, limit int) ([]*biz.RoutingPolicy, int64, error) {
	db := r.data.primaryDB().WithContext(ctx).Model(&RoutingRule{})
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
		if err := lockRoutingAssignments(tx, p.ID, apiKeyIDs); err != nil {
			return err
		}
		if err := tx.Create(m).Error; err != nil {
			return err
		}
		return replaceRoutingPolicyBindings(tx, p.ID, apiKeyIDs)
	}); err != nil {
		return nil, err
	}
	return toRoutingPolicy(m), nil
}

func (r *routingRepo) Update(ctx context.Context, p *biz.RoutingPolicy, apiKeyIDs []int64) (*biz.RoutingPolicy, error) {
	db := r.data.primaryDB().WithContext(ctx)
	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := lockRoutingAssignments(tx, p.ID, apiKeyIDs); err != nil {
			return err
		}
		result := tx.Model(&RoutingRule{}).Where("id = ? AND version = ?", p.ID, p.Version-1).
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
			var current RoutingRule
			if err := tx.Select("id").Where("id = ?", p.ID).Take(&current).Error; err != nil {
				return err
			}
			return policyConflict()
		}
		return replaceRoutingPolicyBindings(tx, p.ID, apiKeyIDs)
	}); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return p, nil
}

func policyConflict() error {
	return apierr.New(apierr.Conflict, "routing policy changed; reload before saving")
}

func lockRoutingAssignments(tx *gorm.DB, policyID int64, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	ordered := slices.Clone(ids)
	slices.Sort(ordered)
	ordered = slices.Compact(ordered)
	var locked []int64
	if err := tx.Model(&APIKey{}).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("id IN ? AND status <> ?", ordered, biz.APIKeyDeleted).Order("id").Pluck("id", &locked).Error; err != nil {
		return err
	}
	if len(locked) != len(ordered) {
		return apierr.New(apierr.ResourceNotFound, "API key not found")
	}
	var previous []int64
	if err := tx.Model(&RoutingPolicyBinding{}).Distinct("policy_id").
		Where("api_key_id IN ? AND policy_id <> ?", ordered, policyID).Pluck("policy_id", &previous).Error; err != nil {
		return err
	}
	if len(previous) == 0 {
		return nil
	}
	var rows []RoutingRule
	if err := tx.Select("id").Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("id IN ?", append(slices.Clone(previous), policyID)).Order("id").Find(&rows).Error; err != nil {
		return err
	}
	return tx.Model(&RoutingRule{}).Where("id IN ?", previous).Updates(map[string]any{
		"version": gorm.Expr("version + 1"), "updated_at": time.Now(),
	}).Error
}

func replaceRoutingPolicyBindings(tx *gorm.DB, policyID int64, apiKeyIDs []int64) error {
	if err := tx.Where("policy_id = ?", policyID).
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
			CreatedAt: time.Now(),
		})
	}
	if len(bindings) == 0 {
		return nil
	}
	return tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "api_key_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"policy_id"}),
	}).Create(&bindings).Error
}

func (r *routingRepo) SetStatus(ctx context.Context, policyID int64, status string, version int) (*biz.RoutingPolicy, error) {
	var rule RoutingRule
	result := r.data.primaryDB().WithContext(ctx).Model(&rule).Clauses(clause.Returning{}).
		Where("id = ? AND version = ?", policyID, version).
		Updates(map[string]any{"status": status, "updated_at": time.Now(), "version": gorm.Expr("version + 1")})
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected != 1 {
		return nil, policyConflict()
	}
	return toRoutingPolicy(&rule), nil
}

func (r *routingRepo) Delete(ctx context.Context, policyID int64, version int) error {
	return r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row RoutingRule
		err := tx.Select("id", "version").Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", policyID).Take(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if row.Version != version {
			return policyConflict()
		}
		if err := tx.Where("policy_id = ?", policyID).Delete(&RoutingPolicyBinding{}).Error; err != nil {
			return err
		}
		return tx.Where("id = ?", policyID).Delete(&RoutingRule{}).Error
	})
}

func (r *routingRepo) Bind(ctx context.Context, policyID, apiKeyID int64, version int) error {
	return r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockRoutingAssignments(tx, policyID, []int64{apiKeyID}); err != nil {
			return err
		}
		result := tx.Model(&RoutingRule{}).Where("id = ? AND version = ? AND api_key_scope = ?", policyID, version, biz.RoutingAPIKeyScopeSelected).
			Updates(map[string]any{"version": gorm.Expr("version + 1"), "updated_at": time.Now()})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return policyConflict()
		}
		return tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "api_key_id"}}, DoUpdates: clause.AssignmentColumns([]string{"policy_id"}),
		}).Create(&RoutingPolicyBinding{ID: idcodec.New(), PolicyID: policyID, APIKeyID: apiKeyID, CreatedAt: time.Now()}).Error
	})
}

func (r *routingRepo) Unbind(ctx context.Context, policyID, apiKeyID int64) error {
	return r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var key APIKey
		if err := tx.Select("id").Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", apiKeyID).Take(&key).Error; err != nil {
			return err
		}
		var current RoutingPolicyBinding
		err := tx.Where("api_key_id = ?", apiKeyID).Take(&current).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if policyID != 0 && current.PolicyID != policyID {
			return policyConflict()
		}
		update := tx.Model(&RoutingRule{}).Where("id = ?", current.PolicyID).Updates(map[string]any{
			"version": gorm.Expr("version + 1"), "updated_at": time.Now(),
		})
		if update.Error != nil {
			return update.Error
		}
		if update.RowsAffected != 1 {
			return policyConflict()
		}
		result := tx.Where("policy_id = ? AND api_key_id = ?", current.PolicyID, apiKeyID).Delete(&RoutingPolicyBinding{})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return policyConflict()
		}
		return nil
	})
}

func (r *routingRepo) GetPolicyForAPIKey(ctx context.Context, apiKeyID int64) (*biz.RoutingPolicy, error) {
	var m RoutingRule
	err := r.data.primaryDB().WithContext(ctx).Model(&RoutingRule{}).
		Joins("LEFT JOIN routing_policy_bindings AS rpb ON rpb.policy_id = routing_rules.id AND rpb.api_key_id = ?", apiKeyID).
		Where("routing_rules.status = ?", biz.RoutingStatusActive).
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

func (r *routingRepo) ListAPIKeysForPolicy(ctx context.Context, policyID int64) ([]int64, error) {
	var ids []int64
	if err := r.data.primaryDB().WithContext(ctx).Model(&RoutingPolicyBinding{}).
		Where("policy_id = ?", policyID).Pluck("api_key_id", &ids).Error; err != nil {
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
