package data

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"gorm.io/gorm"
)

const modelCatalogSnapshotID int16 = 1

type postgresModelCatalogSnapshotStore struct {
	db *gorm.DB
}

type modelCatalogSnapshotRecord struct {
	ID        int16           `gorm:"primaryKey;autoIncrement:false"`
	Payload   json.RawMessage `gorm:"type:jsonb"`
	UpdatedAt time.Time
}

func (modelCatalogSnapshotRecord) TableName() string { return "model_catalog_snapshots" }

type persistedModelCatalog struct {
	Version int                 `json:"version"`
	Models  []*biz.CatalogModel `json:"models"`
}

func newPostgresModelCatalogSnapshotStore(d *Data) modelCatalogSnapshotStore {
	if d == nil || d.primary == nil {
		return nil
	}
	return &postgresModelCatalogSnapshotStore{db: d.primary}
}

func (s *postgresModelCatalogSnapshotStore) Load(ctx context.Context) ([]*biz.CatalogModel, error) {
	var row modelCatalogSnapshotRecord
	result := s.db.WithContext(ctx).First(&row, "id = ?", modelCatalogSnapshotID)
	if result.Error == nil {
		return decodePersistedModelCatalog(row.Payload)
	}
	if result.Error != gorm.ErrRecordNotFound {
		return nil, result.Error
	}
	return s.loadLegacyModels(ctx)
}

func decodePersistedModelCatalog(payload []byte) ([]*biz.CatalogModel, error) {
	var persisted persistedModelCatalog
	if err := json.Unmarshal(payload, &persisted); err != nil {
		return nil, fmt.Errorf("decode model catalog snapshot: %w", err)
	}
	if persisted.Version != 1 {
		return nil, fmt.Errorf("unsupported model catalog snapshot version %d", persisted.Version)
	}
	for _, model := range persisted.Models {
		if model == nil {
			continue
		}
		if model.Family == "" {
			return nil, fmt.Errorf("decode model catalog snapshot: model %q is missing family", model.Slug)
		}
		if len(model.APIProtocols) == 0 {
			model.APIProtocols = biz.APIProtocolsForModel(model.Slug, model.Family, model.Endpoints)
		}
		normalizeLegacyCatalogPricingMetadata(model)
	}
	return persisted.Models, nil
}

func (s *postgresModelCatalogSnapshotStore) Save(ctx context.Context, models []*biz.CatalogModel) error {
	payload, err := json.Marshal(persistedModelCatalog{Version: 1, Models: models})
	if err != nil {
		return fmt.Errorf("encode model catalog snapshot: %w", err)
	}
	return s.db.WithContext(ctx).Exec(`
INSERT INTO model_catalog_snapshots (id, payload, updated_at)
VALUES (?, ?::jsonb, now())
ON CONFLICT (id) DO UPDATE
SET payload = EXCLUDED.payload, updated_at = EXCLUDED.updated_at`,
		modelCatalogSnapshotID, string(payload)).Error
}

func (s *postgresModelCatalogSnapshotStore) loadLegacyModels(ctx context.Context) ([]*biz.CatalogModel, error) {
	var rows []Model
	if err := s.db.WithContext(ctx).Order("publish_timestamp DESC, slug ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	models := make([]*biz.CatalogModel, 0, len(rows))
	for _, row := range rows {
		model, err := legacyCatalogModel(row)
		if err != nil {
			return nil, err
		}
		models = append(models, model)
	}
	return models, nil
}

func legacyCatalogModel(row Model) (*biz.CatalogModel, error) {
	model := &biz.CatalogModel{
		Slug: row.Slug, Name: row.Slug, Family: row.Family,
		ContextWindow: row.ContextWindow, Status: row.Status,
		PublishTimestamp: row.PublishTimestamp, BillingUnit: row.BillingUnit,
		PricingHeadline: append(json.RawMessage(nil), row.PricingHeadline...),
		PriceItems:      append(json.RawMessage(nil), row.PriceItems...),
		PricingTimeZone: "UTC", PricingUTCOffset: "+00:00",
	}
	for raw, target := range map[string]*[]string{
		"capabilities":    &model.Capabilities,
		"modality_input":  &model.ModalityInput,
		"modality_output": &model.ModalityOutput,
	} {
		var payload []byte
		switch raw {
		case "capabilities":
			payload = row.Capabilities
		case "modality_input":
			payload = row.ModalityInput
		case "modality_output":
			payload = row.ModalityOutput
		}
		if err := json.Unmarshal(payload, target); err != nil {
			return nil, fmt.Errorf("decode legacy model %s %s: %w", row.Slug, raw, err)
		}
	}
	model.APIProtocols = biz.APIProtocolsForModel(model.Slug, model.Family, nil)
	if row.DeprecatedAt != nil {
		value := row.DeprecatedAt.UTC().Unix()
		model.DeprecatedAt = &value
	}
	if row.SunsetAt != nil {
		value := row.SunsetAt.UTC().Unix()
		model.SunsetAt = &value
	}
	return model, nil
}

func normalizeLegacyCatalogPricingMetadata(model *biz.CatalogModel) {
	if model == nil {
		return
	}
	if strings.TrimSpace(model.PricingTimeZone) == "" {
		model.PricingTimeZone = "UTC"
	}
	if strings.TrimSpace(model.PricingUTCOffset) == "" && model.PricingTimeZone == "UTC" {
		model.PricingUTCOffset = "+00:00"
	}
	for i := range model.TimeRangePrices {
		if len(model.TimeRangePrices[i].Weekdays) == 0 {
			model.TimeRangePrices[i].Weekdays = []int{1, 2, 3, 4, 5, 6, 7}
		}
	}
}
