package data

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/configcrypt"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type workspaceSupplyRepo struct {
	data  *Data
	crypt *configcrypt.Manager
}

func NewWorkspaceSupplyRepo(data *Data, crypt *configcrypt.Manager) biz.WorkspaceSupplyRepo {
	return &workspaceSupplyRepo{data: data, crypt: crypt}
}

func (r *workspaceSupplyRepo) WorkspaceSupplyProjection(ctx context.Context, workspaceID int64) (bool, []string, map[string][]string, error) {
	var providerCount, modelCount int64
	if err := r.data.primaryDB().WithContext(ctx).Model(&WorkspaceSupplyProvider{}).Where("workspace_id=?", workspaceID).Count(&providerCount).Error; err != nil {
		return false, nil, nil, err
	}
	if err := r.data.primaryDB().WithContext(ctx).Model(&WorkspaceSupplyModel{}).Where("workspace_id=?", workspaceID).Count(&modelCount).Error; err != nil {
		return false, nil, nil, err
	}
	type row struct{ Slug, Protocol string }
	var rows []row
	if err := r.data.primaryDB().WithContext(ctx).Table("workspace_supply_models AS m").Select("DISTINCT m.slug, p.protocol").Joins("LEFT JOIN workspace_supply_model_offers AS o ON o.model_id=m.id AND o.workspace_id=m.workspace_id").Joins("LEFT JOIN workspace_supply_providers AS p ON p.id=o.provider_id AND p.workspace_id=o.workspace_id").Where("m.workspace_id=?", workspaceID).Order("m.slug").Scan(&rows).Error; err != nil {
		return false, nil, nil, err
	}
	slugs := make([]string, 0)
	protocols := map[string][]string{}
	seen := map[string]bool{}
	for _, row := range rows {
		if !seen[row.Slug] {
			seen[row.Slug] = true
			slugs = append(slugs, row.Slug)
		}
		switch row.Protocol {
		case "openai":
			protocols[row.Slug] = appendUniqueSupply(protocols[row.Slug], "openai_chat_completions", "openai_responses", "openai_embeddings")
		case "anthropic":
			protocols[row.Slug] = appendUniqueSupply(protocols[row.Slug], "anthropic_messages")
		case "gemini":
			protocols[row.Slug] = appendUniqueSupply(protocols[row.Slug], "gemini_generate_content")
		}
	}
	return providerCount > 0 || modelCount > 0, slugs, protocols, nil
}

func appendUniqueSupply(values []string, additions ...string) []string {
	for _, a := range additions {
		found := false
		for _, v := range values {
			if v == a {
				found = true
				break
			}
		}
		if !found {
			values = append(values, a)
		}
	}
	return values
}

func supplyDecimal(value decimal.Decimal) (money.Decimal, error) {
	return money.ParseDecimal(value.String())
}

func supplyProvider(row *WorkspaceSupplyProvider, decrypted bool, key string) biz.WorkspaceSupplyProvider {
	return biz.WorkspaceSupplyProvider{ID: row.ID, WorkspaceID: row.WorkspaceID, Name: row.Name, Protocol: row.Protocol,
		BaseURL: row.BaseURL, APIKey: key, APIKeyConfigured: row.APIKeyEncrypted != "", Enabled: row.Enabled,
		AvailableBalance: row.AvailableBalance.String(), CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt}
}

func (r *workspaceSupplyRepo) ListProviders(ctx context.Context, workspaceID int64) ([]biz.WorkspaceSupplyProvider, error) {
	var rows []WorkspaceSupplyProvider
	if err := r.data.primaryDB().WithContext(ctx).Where("workspace_id = ?", workspaceID).Order("id").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]biz.WorkspaceSupplyProvider, 0, len(rows))
	for i := range rows {
		out = append(out, supplyProvider(&rows[i], false, ""))
	}
	return out, nil
}

func (r *workspaceSupplyRepo) UpsertProvider(ctx context.Context, in biz.WorkspaceSupplyProvider) (*biz.WorkspaceSupplyProvider, error) {
	now := time.Now().UTC()
	var stored WorkspaceSupplyProvider
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if in.ID == 0 {
			if strings.TrimSpace(in.APIKey) == "" {
				return fmt.Errorf("api_key is required for a new provider")
			}
			encrypted, err := r.crypt.Encrypt(in.APIKey)
			if err != nil {
				return err
			}
			stored = WorkspaceSupplyProvider{ID: idcodec.New(), WorkspaceID: in.WorkspaceID, Name: in.Name, Protocol: in.Protocol, BaseURL: in.BaseURL, APIKeyEncrypted: encrypted, Enabled: in.Enabled, AvailableBalance: money.ZeroDecimal(), CreatedAt: now, UpdatedAt: now}
			return tx.Create(&stored).Error
		}
		if err := tx.Where("id = ? AND workspace_id = ?", in.ID, in.WorkspaceID).Take(&stored).Error; err != nil {
			return err
		}
		updates := map[string]any{"name": in.Name, "protocol": in.Protocol, "base_url": in.BaseURL, "enabled": in.Enabled, "updated_at": now}
		if strings.TrimSpace(in.APIKey) != "" {
			encrypted, err := r.crypt.Encrypt(in.APIKey)
			if err != nil {
				return err
			}
			updates["api_key_encrypted"] = encrypted
		}
		if err := tx.Model(&stored).Updates(updates).Error; err != nil {
			return err
		}
		return tx.Where("id = ? AND workspace_id = ?", in.ID, in.WorkspaceID).Take(&stored).Error
	})
	if err != nil {
		return nil, err
	}
	out := supplyProvider(&stored, false, "")
	return &out, nil
}

func toSupplyLedger(row *WorkspaceSupplyLedger) biz.WorkspaceSupplyLedgerEntry {
	out := biz.WorkspaceSupplyLedgerEntry{ID: row.ID, WorkspaceID: row.WorkspaceID, ProviderID: row.ProviderID, Kind: row.Kind, Amount: row.Amount.String(), BalanceAfter: row.BalanceAfter.String(), CreatedAt: row.CreatedAt}
	if row.IdempotencyKey != nil {
		out.IdempotencyKey = *row.IdempotencyKey
	}
	if row.ReservationID != nil {
		out.ReservationID = *row.ReservationID
	}
	if row.SettledCost != nil {
		out.SettledCost = row.SettledCost.String()
	}
	return out
}

func (r *workspaceSupplyRepo) CreditProvider(ctx context.Context, workspaceID, providerID int64, amount money.Decimal, key string) (*biz.WorkspaceSupplyLedgerEntry, error) {
	var stored WorkspaceSupplyLedger
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("workspace_id = ? AND provider_id = ? AND idempotency_key = ?", workspaceID, providerID, key).Take(&stored).Error; err == nil {
			return nil
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		var provider WorkspaceSupplyProvider
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND workspace_id = ?", providerID, workspaceID).Take(&provider).Error; err != nil {
			return err
		}
		current, err := decimal.NewFromString(provider.AvailableBalance.String())
		if err != nil {
			return err
		}
		delta, err := decimal.NewFromString(amount.String())
		if err != nil {
			return err
		}
		balance := current.Add(delta)
		balanceValue, err := supplyDecimal(balance)
		if err != nil {
			return err
		}
		if err := tx.Model(&provider).Updates(map[string]any{"available_balance": balanceValue, "updated_at": time.Now().UTC()}).Error; err != nil {
			return err
		}
		idem := key
		stored = WorkspaceSupplyLedger{ID: idcodec.New(), WorkspaceID: workspaceID, ProviderID: providerID, Kind: "credit", Amount: amount, BalanceAfter: balanceValue, IdempotencyKey: &idem, CreatedAt: time.Now().UTC()}
		return tx.Create(&stored).Error
	})
	if err != nil {
		return nil, err
	}
	out := toSupplyLedger(&stored)
	return &out, nil
}

func (r *workspaceSupplyRepo) ListLedger(ctx context.Context, workspaceID, providerID int64) ([]biz.WorkspaceSupplyLedgerEntry, error) {
	var rows []WorkspaceSupplyLedger
	if err := r.data.primaryDB().WithContext(ctx).Where("workspace_id = ? AND provider_id = ?", workspaceID, providerID).Order("created_at DESC, id DESC").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]biz.WorkspaceSupplyLedgerEntry, 0, len(rows))
	for i := range rows {
		out = append(out, toSupplyLedger(&rows[i]))
	}
	return out, nil
}

func toSupplyOffer(row *WorkspaceSupplyModelOffer, providerName, protocol string) biz.WorkspaceSupplyOffer {
	return biz.WorkspaceSupplyOffer{ID: row.ID, WorkspaceID: row.WorkspaceID, ModelID: row.ModelID, ProviderID: row.ProviderID, ProviderName: providerName, Protocol: protocol, UpstreamModel: row.UpstreamModel, InputPrice: row.InputPrice, OutputPrice: row.OutputPrice, CachedInputPrice: row.CachedInputPrice, Priority: row.Priority, MaxInputTokens: row.MaxInputTokens, MaxOutputTokens: row.MaxOutputTokens, Enabled: row.Enabled, Version: row.Version, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt}
}

func (r *workspaceSupplyRepo) ListModels(ctx context.Context, workspaceID int64) ([]biz.WorkspaceSupplyModel, error) {
	var models []WorkspaceSupplyModel
	if err := r.data.primaryDB().WithContext(ctx).Where("workspace_id = ?", workspaceID).Order("slug").Find(&models).Error; err != nil {
		return nil, err
	}
	type joined struct {
		WorkspaceSupplyModelOffer
		ProviderName string
		Protocol     string
	}
	var offers []joined
	if err := r.data.primaryDB().WithContext(ctx).Table("workspace_supply_model_offers AS o").Select("o.*, p.name AS provider_name, p.protocol").Joins("JOIN workspace_supply_providers AS p ON p.id=o.provider_id AND p.workspace_id=o.workspace_id").Where("o.workspace_id = ?", workspaceID).Order("o.priority, o.id").Scan(&offers).Error; err != nil {
		return nil, err
	}
	byModel := map[int64][]biz.WorkspaceSupplyOffer{}
	for i := range offers {
		byModel[offers[i].ModelID] = append(byModel[offers[i].ModelID], toSupplyOffer(&offers[i].WorkspaceSupplyModelOffer, offers[i].ProviderName, offers[i].Protocol))
	}
	out := make([]biz.WorkspaceSupplyModel, 0, len(models))
	for i := range models {
		out = append(out, biz.WorkspaceSupplyModel{ID: models[i].ID, WorkspaceID: workspaceID, Slug: models[i].Slug, DisplayName: models[i].DisplayName, Offers: byModel[models[i].ID], CreatedAt: models[i].CreatedAt, UpdatedAt: models[i].UpdatedAt})
	}
	return out, nil
}

func (r *workspaceSupplyRepo) UpsertModel(ctx context.Context, in biz.WorkspaceSupplyModel) (*biz.WorkspaceSupplyModel, error) {
	now := time.Now().UTC()
	row := WorkspaceSupplyModel{ID: in.ID, WorkspaceID: in.WorkspaceID, Slug: in.Slug, DisplayName: in.DisplayName, CreatedAt: now, UpdatedAt: now}
	if row.ID == 0 {
		row.ID = idcodec.New()
		if err := r.data.primaryDB().WithContext(ctx).Create(&row).Error; err != nil {
			return nil, err
		}
	} else {
		res := r.data.primaryDB().WithContext(ctx).Model(&WorkspaceSupplyModel{}).Where("id = ? AND workspace_id = ?", row.ID, row.WorkspaceID).Updates(map[string]any{"slug": row.Slug, "display_name": row.DisplayName, "updated_at": now})
		if res.Error != nil {
			return nil, res.Error
		}
		if res.RowsAffected == 0 {
			return nil, gorm.ErrRecordNotFound
		}
	}
	items, err := r.ListModels(ctx, in.WorkspaceID)
	if err != nil {
		return nil, err
	}
	for i := range items {
		if items[i].ID == row.ID {
			return &items[i], nil
		}
	}
	return nil, gorm.ErrRecordNotFound
}

func (r *workspaceSupplyRepo) UpsertOffer(ctx context.Context, in biz.WorkspaceSupplyOffer) (*biz.WorkspaceSupplyOffer, error) {
	now := time.Now().UTC()
	row := WorkspaceSupplyModelOffer{ID: in.ID, WorkspaceID: in.WorkspaceID, ModelID: in.ModelID, ProviderID: in.ProviderID, UpstreamModel: strings.TrimSpace(in.UpstreamModel), InputPrice: in.InputPrice, OutputPrice: in.OutputPrice, CachedInputPrice: in.CachedInputPrice, Priority: in.Priority, MaxInputTokens: in.MaxInputTokens, MaxOutputTokens: in.MaxOutputTokens, Enabled: in.Enabled, Version: 1, CreatedAt: now, UpdatedAt: now}
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var n int64
		if err := tx.Model(&WorkspaceSupplyModel{}).Where("id=? AND workspace_id=?", in.ModelID, in.WorkspaceID).Count(&n).Error; err != nil || n != 1 {
			if err != nil {
				return err
			}
			return gorm.ErrRecordNotFound
		}
		if err := tx.Model(&WorkspaceSupplyProvider{}).Where("id=? AND workspace_id=?", in.ProviderID, in.WorkspaceID).Count(&n).Error; err != nil || n != 1 {
			if err != nil {
				return err
			}
			return gorm.ErrRecordNotFound
		}
		if row.ID == 0 {
			row.ID = idcodec.New()
			return tx.Create(&row).Error
		}
		res := tx.Model(&WorkspaceSupplyModelOffer{}).Where("id=? AND workspace_id=?", row.ID, row.WorkspaceID).Updates(map[string]any{"model_id": row.ModelID, "provider_id": row.ProviderID, "upstream_model": row.UpstreamModel, "input_price": row.InputPrice, "output_price": row.OutputPrice, "cached_input_price": row.CachedInputPrice, "priority": row.Priority, "max_input_tokens": row.MaxInputTokens, "max_output_tokens": row.MaxOutputTokens, "enabled": row.Enabled, "version": gorm.Expr("version + 1"), "updated_at": now})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		return tx.Where("id=?", row.ID).Take(&row).Error
	})
	if err != nil {
		return nil, err
	}
	out := toSupplyOffer(&row, "", "")
	return &out, nil
}

func protocolCompatible(provider, request string) bool {
	switch provider {
	case "openai":
		return strings.HasPrefix(request, "openai_")
	case "anthropic":
		return request == "anthropic_messages"
	case "gemini":
		return request == "gemini_generate_content"
	}
	return false
}

func (r *workspaceSupplyRepo) Reserve(ctx context.Context, in biz.WorkspaceSupplyReserveInput) (*biz.WorkspaceSupplyReservation, error) {
	var result biz.WorkspaceSupplyReservation
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var key APIKey
		if err := tx.Where("id=? AND workspace_id=? AND status=?", in.APIKeyID, in.WorkspaceID, biz.APIKeyActive).Take(&key).Error; err != nil {
			return apierrForSupply(apierrKey, "api key does not belong to workspace")
		}
		allowed, err := supplyAPIKeyAllowsModel(tx, in.WorkspaceID, in.APIKeyID, in.Model)
		if err != nil {
			return err
		}
		if !allowed {
			return apierrForSupply(apierrKey, "model is not allowed for api key")
		}
		var existing WorkspaceSupplyReservation
		if err := tx.Where("workspace_id=? AND request_id=?", in.WorkspaceID, in.RequestID).Take(&existing).Error; err == nil {
			if existing.APIKeyID != in.APIKeyID || existing.ModelSlug != in.Model || !protocolCompatible(existing.Protocol, in.Protocol) {
				return apierr.New(apierr.Conflict, "request_id belongs to a different supply reservation")
			}
			var provider WorkspaceSupplyProvider
			if err := tx.Where("id=? AND workspace_id=?", existing.ProviderID, existing.WorkspaceID).Take(&provider).Error; err != nil {
				return err
			}
			plain, err := r.crypt.Decrypt(provider.APIKeyEncrypted)
			if err != nil {
				return err
			}
			result = biz.WorkspaceSupplyReservation{ReservationID: existing.ID, ProviderID: existing.ProviderID, OfferID: existing.OfferID, Protocol: existing.Protocol, UpstreamModel: existing.UpstreamModel, MaxInputTokens: existing.MaxInputTokens, MaxOutputTokens: existing.MaxOutputTokens, Replayed: true}
			result.BaseURL, result.APIKey = provider.BaseURL, plain
			return nil
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		type candidate struct {
			WorkspaceSupplyModelOffer
			ModelSlug, ProviderName, ProviderProtocol, BaseURL, APIKeyEncrypted string
			ProviderEnabled                                                     bool
			AvailableBalance                                                    money.Decimal
		}
		var rows []candidate
		if err := tx.Table("workspace_supply_model_offers AS o").Select("o.*, m.slug AS model_slug, p.name AS provider_name, p.protocol AS provider_protocol, p.base_url, p.api_key_encrypted, p.enabled AS provider_enabled, p.available_balance").Joins("JOIN workspace_supply_models AS m ON m.id=o.model_id AND m.workspace_id=o.workspace_id").Joins("JOIN workspace_supply_providers AS p ON p.id=o.provider_id AND p.workspace_id=o.workspace_id").Where("o.workspace_id=? AND m.slug=? AND o.enabled=true AND p.enabled=true", in.WorkspaceID, in.Model).Order("o.priority ASC, o.id ASC").Scan(&rows).Error; err != nil {
			return err
		}
		limitRejected := false
		for i := range rows {
			c := &rows[i]
			if !protocolCompatible(c.ProviderProtocol, in.Protocol) {
				continue
			}
			if in.InputBound != nil && *in.InputBound > c.MaxInputTokens {
				limitRejected = true
				continue
			}
			if in.MaxOutputTokens != nil && *in.MaxOutputTokens > c.MaxOutputTokens {
				limitRejected = true
				continue
			}
			var locked WorkspaceSupplyProvider
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=? AND workspace_id=? AND enabled=true", c.ProviderID, in.WorkspaceID).Take(&locked).Error; err != nil {
				continue
			}
			inputPrice, _ := decimal.NewFromString(c.InputPrice.String())
			cachedPrice, _ := decimal.NewFromString(c.CachedInputPrice.String())
			if cachedPrice.GreaterThan(inputPrice) {
				inputPrice = cachedPrice
			}
			outputPrice, _ := decimal.NewFromString(c.OutputPrice.String())
			reserve := inputPrice.Mul(decimal.NewFromInt(c.MaxInputTokens)).Add(outputPrice.Mul(decimal.NewFromInt(c.MaxOutputTokens))).Div(decimal.NewFromInt(1_000_000))
			balance, _ := decimal.NewFromString(locked.AvailableBalance.String())
			if balance.LessThan(reserve) {
				continue
			}
			after := balance.Sub(reserve)
			reserveValue, _ := supplyDecimal(reserve)
			afterValue, _ := supplyDecimal(after)
			if err := tx.Model(&locked).Updates(map[string]any{"available_balance": afterValue, "updated_at": time.Now().UTC()}).Error; err != nil {
				return err
			}
			rid := uuid.NewString()
			reservation := WorkspaceSupplyReservation{ID: rid, WorkspaceID: in.WorkspaceID, APIKeyID: in.APIKeyID, RequestID: in.RequestID, ModelSlug: in.Model, ProviderID: c.ProviderID, OfferID: c.ID, OfferVersion: c.Version, Protocol: c.ProviderProtocol, UpstreamModel: c.UpstreamModel, InputPrice: c.InputPrice, OutputPrice: c.OutputPrice, CachedInputPrice: c.CachedInputPrice, MaxInputTokens: c.MaxInputTokens, MaxOutputTokens: c.MaxOutputTokens, ReservedAmount: reserveValue, Status: "reserved", CreatedAt: time.Now().UTC()}
			if err := tx.Create(&reservation).Error; err != nil {
				return err
			}
			if err := ReserveSpendBudgetTx(tx, SpendBudgetReserveInput{ReservationID: rid, RequestID: in.RequestID, WorkspaceID: in.WorkspaceID, APIKeyID: in.APIKeyID, Amount: reserve, Now: reservation.CreatedAt}); err != nil {
				return err
			}
			ledger := WorkspaceSupplyLedger{ID: idcodec.New(), WorkspaceID: in.WorkspaceID, ProviderID: c.ProviderID, Kind: "reserve", Amount: mustNegative(reserveValue), BalanceAfter: afterValue, ReservationID: &rid, CreatedAt: time.Now().UTC()}
			if err := tx.Create(&ledger).Error; err != nil {
				return err
			}
			plain, err := r.crypt.Decrypt(c.APIKeyEncrypted)
			if err != nil {
				return err
			}
			result = biz.WorkspaceSupplyReservation{ReservationID: rid, ProviderID: c.ProviderID, OfferID: c.ID, Protocol: c.ProviderProtocol, BaseURL: c.BaseURL, APIKey: plain, UpstreamModel: c.UpstreamModel, MaxInputTokens: c.MaxInputTokens, MaxOutputTokens: c.MaxOutputTokens}
			return nil
		}
		if limitRejected {
			return apierrForSupply(apierrValidation, "request bounds exceed every compatible model offer")
		}
		return apierrForSupply(apierrBalance, "no compatible provider has sufficient balance")
	})
	return &result, err
}

type supplyErrorKind int

const (
	apierrKey supplyErrorKind = iota
	apierrValidation
	apierrBalance
)

func apierrForSupply(kind supplyErrorKind, msg string) error {
	switch kind {
	case apierrKey:
		return apierr.New(apierr.PermissionDenied, msg)
	case apierrValidation:
		return apierr.New(apierr.ValidationFailed, msg)
	default:
		return apierr.New(apierr.InsufficientBalance, msg)
	}
}
func mustNegative(v money.Decimal) money.Decimal {
	d, _ := money.ParseDecimal("-" + v.String())
	return d
}

func (r *workspaceSupplyRepo) Settle(ctx context.Context, in biz.WorkspaceSupplySettleInput) error {
	return r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error { return settleWorkspaceSupplyTx(tx, in) })
}

func settleWorkspaceSupplyTx(tx *gorm.DB, in biz.WorkspaceSupplySettleInput) error {
	var res WorkspaceSupplyReservation
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=? AND workspace_id=? AND request_id=?", in.ReservationID, in.WorkspaceID, in.RequestID).Take(&res).Error; err != nil {
		return err
	}
	if res.Status == "settled" || res.Status == "released" {
		return nil
	}
	if res.Status == "unknown" && in.Outcome == biz.SupplyOutcomeUnknown {
		return nil
	}
	if in.Outcome == biz.SupplyOutcomeUnknown {
		if err := SettleSpendBudgetTx(tx, res.ID, decimal.Zero, biz.SupplyOutcomeUnknown, time.Now().UTC()); err != nil {
			return err
		}
		if err := tx.Model(&res).Updates(map[string]any{"status": "unknown", "outcome": in.Outcome}).Error; err != nil {
			return err
		}
		zero := money.ZeroDecimal()
		entry := WorkspaceSupplyLedger{ID: idcodec.New(), WorkspaceID: res.WorkspaceID, ProviderID: res.ProviderID, Kind: "unknown", Amount: zero, BalanceAfter: money.ZeroDecimal(), ReservationID: &res.ID, CreatedAt: time.Now().UTC()}
		var provider WorkspaceSupplyProvider
		if err := tx.Where("id=?", res.ProviderID).Take(&provider).Error; err != nil {
			return err
		}
		entry.BalanceAfter = provider.AvailableBalance
		return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&entry).Error
	}
	var provider WorkspaceSupplyProvider
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=? AND workspace_id=?", res.ProviderID, res.WorkspaceID).Take(&provider).Error; err != nil {
		return err
	}
	reserved, _ := decimal.NewFromString(res.ReservedAmount.String())
	actual := decimal.Zero
	status, kind := "released", "release"
	if workspaceSupplyHasBillableUsage(in) {
		actual = workspaceSupplyCost(res.InputPrice, res.OutputPrice, res.CachedInputPrice, in)
		status, kind = "settled", "settle"
	}
	if actual.GreaterThan(reserved) {
		if err := SettleSpendBudgetTx(tx, res.ID, actual, "overrun", time.Now().UTC()); err != nil {
			return err
		}
		if err := tx.Model(&res).Updates(map[string]any{"status": "unknown", "outcome": "overrun", "settled_amount": actualValueOrZero(actual)}).Error; err != nil {
			return err
		}
		zero := money.ZeroDecimal()
		entry := WorkspaceSupplyLedger{ID: idcodec.New(), WorkspaceID: res.WorkspaceID, ProviderID: res.ProviderID, Kind: "unknown", Amount: zero, BalanceAfter: provider.AvailableBalance, SettledCost: ptrSupplyDecimal(actual), ReservationID: &res.ID, CreatedAt: time.Now().UTC()}
		return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&entry).Error
	}
	refund := reserved.Sub(actual)
	balance, _ := decimal.NewFromString(provider.AvailableBalance.String())
	after := balance.Add(refund)
	afterValue, _ := supplyDecimal(after)
	actualValue, _ := supplyDecimal(actual)
	refundValue, _ := supplyDecimal(refund)
	now := time.Now().UTC()
	if err := SettleSpendBudgetTx(tx, res.ID, actual, in.Outcome, now); err != nil {
		return err
	}
	if err := tx.Model(&provider).Updates(map[string]any{"available_balance": afterValue, "updated_at": now}).Error; err != nil {
		return err
	}
	outcome := in.Outcome
	if err := tx.Model(&res).Updates(map[string]any{"status": status, "outcome": outcome, "settled_amount": actualValue, "settled_at": now}).Error; err != nil {
		return err
	}
	amount := refundValue
	entry := WorkspaceSupplyLedger{ID: idcodec.New(), WorkspaceID: res.WorkspaceID, ProviderID: res.ProviderID, Kind: kind, Amount: amount, BalanceAfter: afterValue, ReservationID: &res.ID, CreatedAt: now}
	entry.SettledCost = &actualValue
	return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&entry).Error
}

func workspaceSupplyHasBillableUsage(in biz.WorkspaceSupplySettleInput) bool {
	return in.Outcome == biz.SupplyOutcomeSucceeded || in.InputTokens > 0 || in.OutputTokens > 0 || in.CachedInputTokens > 0 || in.ReasoningTokens > 0 || in.CacheWrite5mTokens > 0 || in.CacheWrite1hTokens > 0
}

func workspaceSupplyCost(inputPrice, outputPrice, cachedPrice money.Decimal, in biz.WorkspaceSupplySettleInput) decimal.Decimal {
	ip, _ := decimal.NewFromString(inputPrice.String())
	op, _ := decimal.NewFromString(outputPrice.String())
	cp, _ := decimal.NewFromString(cachedPrice.String())
	input := decimal.NewFromInt(in.InputTokens).
		Add(decimal.NewFromInt(in.CacheWrite5mTokens)).
		Add(decimal.NewFromInt(in.CacheWrite1hTokens))
	output := decimal.NewFromInt(in.OutputTokens).Add(decimal.NewFromInt(in.ReasoningTokens))
	return ip.Mul(input).Add(cp.Mul(decimal.NewFromInt(in.CachedInputTokens))).Add(op.Mul(output)).Div(decimal.NewFromInt(1_000_000))
}

func actualValueOrZero(v decimal.Decimal) money.Decimal { out, _ := supplyDecimal(v); return out }
func ptrSupplyDecimal(v decimal.Decimal) *money.Decimal { out := actualValueOrZero(v); return &out }

func decodeAllowedModels(raw []byte) []string {
	var out []string
	_ = json.Unmarshal(raw, &out)
	return out
}

func supplyAPIKeyAllowsModel(tx *gorm.DB, workspaceID, apiKeyID int64, model string) (bool, error) {
	type row struct{ AllowedModels []byte }
	var policy row
	err := tx.Table("routing_rules AS rr").Select("rr.allowed_models").
		Joins("LEFT JOIN routing_policy_bindings AS b ON b.policy_id=rr.id AND b.workspace_id=rr.workspace_id AND b.api_key_id=?", apiKeyID).
		Where("rr.workspace_id=? AND rr.status='active' AND (rr.api_key_scope='all' OR b.api_key_id IS NOT NULL)", workspaceID).
		Order("rr.priority DESC, rr.id ASC").Limit(1).Take(&policy).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	allowed := decodeAllowedModels(policy.AllowedModels)
	if len(allowed) == 0 {
		return true, nil
	}
	for _, value := range allowed {
		if strings.EqualFold(strings.TrimSpace(value), strings.TrimSpace(model)) {
			return true, nil
		}
	}
	return false, nil
}
