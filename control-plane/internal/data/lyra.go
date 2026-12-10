package data

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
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
	Slug                       string
	DisplayName                string
	Modalities                 []byte
	ContextWindow              int64
	EmployeeInputPrice         string
	EmployeeOutputPrice        string
	Protocols                  []byte
	MaxInputTokens             int64
	MaxOutputTokens            int64
	ProviderProtocol           string
	BaseURL                    string
	BaseURLs                   []byte
	ExposedProtocols           []byte
	CacheWritePricingContract  string
	CacheWrite5mPrice          *money.Decimal `gorm:"column:cache_write_5m_price"`
	CacheWrite1hPrice          *money.Decimal `gorm:"column:cache_write_1h_price"`
	CacheWrite30mPrice         *money.Decimal `gorm:"column:cache_write_30m_price"`
	CacheWrite12hPrice         *money.Decimal `gorm:"column:cache_write_12h_price"`
	EmployeeCacheWrite5mPrice  *money.Decimal `gorm:"column:employee_cache_write_5m_price"`
	EmployeeCacheWrite1hPrice  *money.Decimal `gorm:"column:employee_cache_write_1h_price"`
	EmployeeCacheWrite30mPrice *money.Decimal `gorm:"column:employee_cache_write_30m_price"`
	EmployeeCacheWrite12hPrice *money.Decimal `gorm:"column:employee_cache_write_12h_price"`
}

var lyraSupplyProtocols = []string{biz.LyraProtocolChat, biz.LyraProtocolResponses, biz.LyraProtocolAnthropic}

func nativeLyraOffer(protocol string, provider SupplyProvider, declared []byte, exposed []string, quote decisionProjectionQuote) bool {
	return slices.Contains(lyraSupplyProtocols, protocol) && supplyPublicProtocolAllowed(exposed, protocol) &&
		supplyOfferProtocol(declared, provider.Protocol, protocol) && supplyBaseURLForProtocol(provider, protocol) != "" && quote.supportsText(protocol)
}

// AvailableLyraCandidates derives the same executable inventory as supply
// reservation: only funded, enabled, keyed, weighted offers with an endpoint.
func (r *lyraRepo) AvailableLyraCandidates(ctx context.Context) (map[string][]biz.LyraCandidate, error) {
	var rows []lyraSupplyRow
	err := r.data.primaryDB().WithContext(ctx).Table("supply_models AS m").Select(`m.slug,m.display_name,m.modalities,m.context_window,m.employee_input_price::text AS employee_input_price,m.employee_output_price::text AS employee_output_price,o.protocols,o.max_input_tokens,o.max_output_tokens,p.protocol AS provider_protocol,p.base_url,p.base_urls,m.exposed_protocols,o.cache_write_pricing_contract,o.cache_write_5m_price,o.cache_write_1h_price,o.cache_write_30m_price,o.cache_write_12h_price,m.employee_cache_write_5m_price,m.employee_cache_write_1h_price,m.employee_cache_write_30m_price,m.employee_cache_write_12h_price`).Joins("JOIN supply_model_offers AS o ON o.model_id=m.id").Joins("JOIN supply_providers AS p ON p.id=o.provider_id").Where("o.enabled=true AND o.weight>0 AND p.enabled=true AND p.api_key_encrypted<>'' AND p.available_balance>0").Order("o.weight DESC, o.id ASC").Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	result := map[string][]biz.LyraCandidate{}
	seen := map[string]map[string]bool{}
	for _, row := range rows {
		exposed, err := decodeExposedProtocols(row.ExposedProtocols)
		if err != nil {
			return nil, err
		}
		provider := SupplyProvider{Protocol: row.ProviderProtocol, BaseURL: row.BaseURL, BaseURLs: row.BaseURLs}
		quote := decisionProjectionQuote{CacheWritePricingContract: row.CacheWritePricingContract,
			CacheWrite5mPrice: row.CacheWrite5mPrice, CacheWrite1hPrice: row.CacheWrite1hPrice, CacheWrite30mPrice: row.CacheWrite30mPrice, CacheWrite12hPrice: row.CacheWrite12hPrice,
			EmployeeCacheWrite5mPrice: row.EmployeeCacheWrite5mPrice, EmployeeCacheWrite1hPrice: row.EmployeeCacheWrite1hPrice, EmployeeCacheWrite30mPrice: row.EmployeeCacheWrite30mPrice, EmployeeCacheWrite12hPrice: row.EmployeeCacheWrite12hPrice}
		for _, protocol := range lyraSupplyProtocols {
			if !nativeLyraOffer(protocol, provider, row.Protocols, exposed, quote) {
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
			} else if !valid[model.RouterModels[protocol]] {
				continue
			}
			live = append(live, protocol)
		}
		live, err = filterLyraAutoProtocols(model.Definition, live, func(candidate, protocol string) bool {
			return slices.ContainsFunc(available[protocol], func(c biz.LyraCandidate) bool { return c.Model == candidate })
		})
		if err != nil {
			return nil, nil, err
		}
		if len(live) == 0 {
			continue
		}
		definitions[model.Slug] = model.Definition
		protocols[model.Slug] = live
	}
	return definitions, protocols, nil
}

// filterLyraAutoProtocols only advertises protocols with a usable frozen router
// and a usable candidate. It projects discovery without rehashing the definition.
func filterLyraAutoProtocols(raw json.RawMessage, protocols []string, usable func(candidate, protocol string) bool) ([]string, error) {
	var definition struct {
		Mode string `json:"mode"`
		Auto struct {
			Routers    map[string]string `json:"router_models"`
			Candidates []struct {
				Model     string   `json:"model"`
				Protocols []string `json:"api_protocols"`
			} `json:"candidate_models"`
		} `json:"auto"`
	}
	if err := json.Unmarshal(raw, &definition); err != nil {
		return nil, fmt.Errorf("decode Lyra definition for discovery: %w", err)
	}
	if definition.Mode != "auto_v1" {
		return protocols, nil
	}
	var live []string
	for _, protocol := range protocols {
		router := definition.Auto.Routers[protocol]
		if router == "" || !usable(router, protocol) {
			continue
		}
		for _, candidate := range definition.Auto.Candidates {
			if candidate.Model == router && slices.Contains(candidate.Protocols, protocol) {
				live = append(live, protocol)
				break
			}
		}
	}
	return live, nil
}
func (r *lyraRepo) version(ctx context.Context, slug string, version int) (json.RawMessage, error) {
	var row lyraModelVersionRow
	err := r.data.primaryDB().WithContext(ctx).Where("slug=? AND version=?", slug, version).Take(&row).Error
	if err != nil {
		return nil, fmt.Errorf("lyra version: %w", err)
	}
	return row.Definition, nil
}
