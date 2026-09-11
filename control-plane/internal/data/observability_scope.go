package data

import (
	"context"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
)

type observabilityScopeRepo struct{ data *Data }

func NewObservabilityScopeRepo(data *Data) biz.ObservabilityScopeRepo {
	return &observabilityScopeRepo{data: data}
}

func (r *observabilityScopeRepo) ListProviderModels(
	ctx context.Context,
) ([]biz.ObservabilityProviderModels, error) {
	var rows []struct {
		ProviderID int64
		ModelID    string
	}
	err := r.data.primaryDB().WithContext(ctx).
		Table("supply_models AS m").
		Select("DISTINCT p.id AS provider_id, m.slug AS model_id").
		Joins("JOIN supply_model_offers AS o ON o.model_id = m.id").
		Joins("JOIN supply_providers AS p ON p.id = o.provider_id").
		Order("p.id ASC, m.slug ASC").
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make([]biz.ObservabilityProviderModels, 0)
	for _, row := range rows {
		if len(out) == 0 || out[len(out)-1].ProviderID != row.ProviderID {
			out = append(out, biz.ObservabilityProviderModels{ProviderID: row.ProviderID})
		}
		out[len(out)-1].ModelIDs = append(out[len(out)-1].ModelIDs, row.ModelID)
	}
	return out, nil
}
