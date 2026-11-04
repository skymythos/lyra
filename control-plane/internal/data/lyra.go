package data

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type lyraModelRow struct {
	Slug                 string `gorm:"primaryKey"`
	Name                 string
	Description          string
	Mode                 string
	Enabled              bool
	Version              int
	APIProtocols         []byte `gorm:"type:jsonb"`
	CandidateModels      []byte `gorm:"type:jsonb"`
	SynthesizerModel     string
	ProtocolCompositions []byte `gorm:"type:jsonb"`
	RouterModels         []byte `gorm:"type:jsonb"`
	Definition           []byte `gorm:"type:jsonb"`
	CreatedAt            time.Time
	UpdatedAt            time.Time
}

func (lyraModelRow) TableName() string { return "lyra_models" }

type lyraModelVersionRow struct {
	Slug       string `gorm:"primaryKey"`
	Version    int    `gorm:"primaryKey"`
	Definition []byte `gorm:"type:jsonb"`
	CreatedAt  time.Time
}

func (lyraModelVersionRow) TableName() string { return "lyra_model_versions" }

type lyraRepo struct{ data *Data }

func NewLyraRepo(data *Data) biz.LyraRepo { return &lyraRepo{data: data} }
func lyraJSON(value any) []byte           { raw, _ := json.Marshal(value); return raw }
func lyraModelFromRow(row lyraModelRow) biz.LyraModel {
	result := biz.LyraModel{Slug: row.Slug, Name: row.Name, Description: row.Description, Mode: row.Mode, Enabled: row.Enabled, Version: row.Version, Definition: append([]byte(nil), row.Definition...)}
	_ = json.Unmarshal(row.APIProtocols, &result.APIProtocols)
	_ = json.Unmarshal(row.CandidateModels, &result.CandidateModels)
	_ = json.Unmarshal(row.ProtocolCompositions, &result.ProtocolCompositions)
	_ = json.Unmarshal(row.RouterModels, &result.RouterModels)
	result.SynthesizerModel = row.SynthesizerModel
	if result.APIProtocols == nil {
		result.APIProtocols = []string{}
	}
	return result
}
func (r *lyraRepo) ListLyraModels(ctx context.Context) ([]biz.LyraModel, error) {
	var rows []lyraModelRow
	if err := r.data.primaryDB().WithContext(ctx).Order("created_at DESC, slug").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]biz.LyraModel, 0, len(rows))
	for _, row := range rows {
		out = append(out, lyraModelFromRow(row))
	}
	return out, nil
}
func (r *lyraRepo) GetLyraModel(ctx context.Context, slug string) (*biz.LyraModel, error) {
	var row lyraModelRow
	err := r.data.primaryDB().WithContext(ctx).Where("slug=?", slug).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, apierr.New(apierr.ResourceNotFound, "Lyra model not found")
	}
	if err != nil {
		return nil, err
	}
	result := lyraModelFromRow(row)
	return &result, nil
}
func (r *lyraRepo) UpsertLyraModel(ctx context.Context, in biz.LyraModel) (*biz.LyraModel, error) {
	available, err := r.AvailableLyraCandidates(ctx)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	var saved lyraModelRow
	err = r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var current lyraModelRow
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("slug=?", in.Slug).Take(&current).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		version := 1
		if err == nil {
			version = current.Version + 1
		}
		definition, err := biz.BuildLyraDefinition(in, version, available)
		if err != nil {
			return err
		}
		saved = lyraModelRow{Slug: in.Slug, Name: strings.TrimSpace(in.Name), Description: strings.TrimSpace(in.Description), Mode: in.Mode, Enabled: in.Enabled, Version: version, APIProtocols: lyraJSON(in.APIProtocols), CandidateModels: lyraJSON(in.CandidateModels), SynthesizerModel: in.SynthesizerModel, ProtocolCompositions: lyraJSON(in.ProtocolCompositions), RouterModels: lyraJSON(in.RouterModels), Definition: definition, CreatedAt: now, UpdatedAt: now}
		if current.Version > 0 {
			saved.CreatedAt = current.CreatedAt
		}
		if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "slug"}}, DoUpdates: clause.AssignmentColumns([]string{"name", "description", "mode", "enabled", "version", "api_protocols", "candidate_models", "synthesizer_model", "protocol_compositions", "router_models", "definition", "updated_at"})}).Create(&saved).Error; err != nil {
			return err
		}
		if err := tx.Create(&lyraModelVersionRow{Slug: in.Slug, Version: version, Definition: definition, CreatedAt: now}).Error; err != nil {
			return err
		}
		return projectLyraVirtualModel(tx, saved, now)
	})
	if err != nil {
		return nil, err
	}
	result := lyraModelFromRow(saved)
	return &result, nil
}
func projectLyraVirtualModel(tx *gorm.DB, model lyraModelRow, now time.Time) error {
	status := "offline"
	if model.Enabled {
		status = "live"
	}
	virtual := VirtualModel{Slug: model.Slug, Family: "Lyra", Name: model.Name, Description: model.Description, Status: status, DefaultVisibility: "public", APIProtocols: model.APIProtocols, Capabilities: []byte(`[]`), ModalityInput: []byte(`["text"]`), ModalityOutput: []byte(`["text"]`), BillingUnit: "token", PublishTimestamp: now.Unix(), CreatedAt: now, UpdatedAt: now}
	return tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "slug"}}, DoUpdates: clause.AssignmentColumns([]string{"name", "description", "status", "api_protocols", "updated_at"})}).Create(&virtual).Error
}
func (r *lyraRepo) SetLyraModelStatus(ctx context.Context, slug string, enabled bool) (*biz.LyraModel, error) {
	var row lyraModelRow
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("slug=?", slug).Take(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return apierr.New(apierr.ResourceNotFound, "Lyra model not found")
			}
			return err
		}
		now := time.Now().UTC()
		row.Enabled = enabled
		row.UpdatedAt = now
		if err := tx.Model(&row).Updates(map[string]any{"enabled": enabled, "updated_at": now}).Error; err != nil {
			return err
		}
		return projectLyraVirtualModel(tx, row, now)
	})
	if err != nil {
		return nil, err
	}
	result := lyraModelFromRow(row)
	return &result, nil
}

type lyraSupplyRow struct {
	Slug                string
	DisplayName         string
	Modalities          []byte
	ContextWindow       int64
	EmployeeInputPrice  string
	EmployeeOutputPrice string
	Protocols           []byte
	MaxInputTokens      int64
	MaxOutputTokens     int64
	ProviderProtocol    string
	BaseURL             string
	BaseURLs            []byte
}

// AvailableLyraCandidates derives the same executable inventory as supply
// reservation: only funded, enabled, keyed, weighted offers with an endpoint.
func (r *lyraRepo) AvailableLyraCandidates(ctx context.Context) (map[string][]biz.LyraCandidate, error) {
	var rows []lyraSupplyRow
	err := r.data.primaryDB().WithContext(ctx).Table("supply_models AS m").Select(`m.slug,m.display_name,m.modalities,m.context_window,m.employee_input_price::text AS employee_input_price,m.employee_output_price::text AS employee_output_price,o.protocols,o.max_input_tokens,o.max_output_tokens,p.protocol AS provider_protocol,p.base_url,p.base_urls`).Joins("JOIN supply_model_offers AS o ON o.model_id=m.id").Joins("JOIN supply_providers AS p ON p.id=o.provider_id").Where("o.enabled=true AND o.weight>0 AND p.enabled=true AND p.api_key_encrypted<>'' AND p.available_balance>0").Order("o.weight DESC, m.slug").Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	result := map[string][]biz.LyraCandidate{}
	seen := map[string]map[string]bool{}
	for _, row := range rows {
		provider := SupplyProvider{Protocol: row.ProviderProtocol, BaseURL: row.BaseURL, BaseURLs: row.BaseURLs}
		for _, protocol := range decodeStringArray(row.Protocols) {
			if protocol != biz.LyraProtocolChat && protocol != biz.LyraProtocolResponses && protocol != biz.LyraProtocolAnthropic {
				continue
			}
			if supplyBaseURLForProtocol(provider, protocol) == "" {
				continue
			}
			if seen[protocol] == nil {
				seen[protocol] = map[string]bool{}
			}
			if seen[protocol][row.Slug] {
				continue
			}
			seen[protocol][row.Slug] = true
			candidate := biz.LyraCandidate{Model: row.Slug, Description: row.DisplayName, APIProtocols: []string{protocol}, ModalityInput: decodeStringArray(row.Modalities), ModalityOutput: decodeStringArray(row.Modalities), Capabilities: []string{}, ContextWindow: row.ContextWindow, MaxInputTokens: row.MaxInputTokens, MaxOutputTokens: row.MaxOutputTokens, InputUSDPer1M: row.EmployeeInputPrice, OutputUSDPer1M: row.EmployeeOutputPrice}
			if len(candidate.ModalityInput) == 0 {
				candidate.ModalityInput = []string{"text"}
				candidate.ModalityOutput = []string{"text"}
			}
			result[protocol] = append(result[protocol], candidate)
		}
	}
	for protocol := range result {
		sort.Slice(result[protocol], func(i, j int) bool { return result[protocol][i].Model < result[protocol][j].Model })
	}
	return result, nil
}
func (r *lyraRepo) EnabledLyraDefinitions(ctx context.Context) (map[string]json.RawMessage, map[string][]string, error) {
	models, err := r.ListLyraModels(ctx)
	if err != nil {
		return nil, nil, err
	}
	available, err := r.AvailableLyraCandidates(ctx)
	if err != nil {
		return nil, nil, err
	}
	definitions := map[string]json.RawMessage{}
	protocols := map[string][]string{}
	for _, model := range models {
		if !model.Enabled {
			continue
		}
		live := make([]string, 0, len(model.APIProtocols))
		for _, protocol := range model.APIProtocols {
			valid := map[string]bool{}
			for _, candidate := range available[protocol] {
				valid[candidate.Model] = true
			}
			if model.Mode == "composition" {
				composition, ok := model.ProtocolCompositions[protocol]
				if !ok || !valid[composition.SynthesizerModel] {
					continue
				}
				all := true
				for _, candidate := range composition.CandidateModels {
					if !valid[candidate] {
						all = false
						break
					}
				}
				if !all {
					continue
				}
			} else if !valid[model.RouterModels[protocol]] || len(available[protocol]) == 0 {
				continue
			}
			live = append(live, protocol)
		}
		if len(live) == 0 {
			continue
		}
		definitions[model.Slug] = model.Definition
		protocols[model.Slug] = live
	}
	return definitions, protocols, nil
}
func (r *lyraRepo) version(ctx context.Context, slug string, version int) (json.RawMessage, error) {
	var row lyraModelVersionRow
	err := r.data.primaryDB().WithContext(ctx).Where("slug=? AND version=?", slug, version).Take(&row).Error
	if err != nil {
		return nil, fmt.Errorf("lyra version: %w", err)
	}
	return row.Definition, nil
}
