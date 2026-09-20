package service

import (
	"encoding/json"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/pagination"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

// APIKeyService exposes the API-key lifecycle handlers (§4).
type APIKeyService struct {
	uc *biz.APIKeyUsecase
}

// NewAPIKeyService constructs the api-key service.
func NewAPIKeyService(uc *biz.APIKeyUsecase) *APIKeyService {
	return &APIKeyService{uc: uc}
}

type apiKeyView struct {
	ID              string   `json:"id"`
	ScopeType       string   `json:"scope_type"`
	Name            string   `json:"name"`
	OwnerName       string   `json:"owner_name,omitempty"`
	UserID          string   `json:"user_id,omitempty"`
	ProjectID       string   `json:"project_id,omitempty"`
	Use             string   `json:"use,omitempty"`
	DaySpendUsd     float64  `json:"day_spend_usd"`
	D7SpendUsd      float64  `json:"d7_spend_usd"`
	D30SpendUsd     float64  `json:"d30_spend_usd"`
	DayLimitUsd     *float64 `json:"day_limit_usd"`
	D7LimitUsd      *float64 `json:"d7_limit_usd"`
	D30LimitUsd     *float64 `json:"d30_limit_usd"`
	DayRemainingUsd *float64 `json:"day_remaining_usd"`
	D7RemainingUsd  *float64 `json:"d7_remaining_usd"`
	D30RemainingUsd *float64 `json:"d30_remaining_usd"`
	Status          string   `json:"status"`
	RequestPrefix   string   `json:"request_prefix"`
	CreatedAt       string   `json:"created_at"`
	LastUsedAt      *string  `json:"last_used_at,omitempty"`
	AutoCreated     bool     `json:"auto_created"`
	CanReveal       bool     `json:"can_reveal"`
}

func toAPIKeyView(k *biz.APIKey) apiKeyView {
	v := apiKeyView{
		ID:          idcodec.Encode(idcodec.PrefixAPIKey, k.ID),
		ScopeType:   k.ScopeType,
		Name:        k.Name,
		OwnerName:   k.OwnerName,
		Use:         k.Use,
		DaySpendUsd: apiKeySpendUSD(k.DaySpendUSD, k.DaySpendUsdCents),
		D7SpendUsd:  apiKeySpendUSD(k.D7SpendUSD, k.D7SpendUsdCents),
		D30SpendUsd: apiKeySpendUSD(k.D30SpendUSD, k.D30SpendUsdCents),
		DayLimitUsd: centsPtrToUsd(k.DayLimitUsdCents),
		D7LimitUsd:  centsPtrToUsd(k.D7LimitUsdCents),
		D30LimitUsd: centsPtrToUsd(k.D30LimitUsdCents),
		DayRemainingUsd: apiKeyRemainingUSD(k.DayLimitUsdCents,
			apiKeySpendUSD(k.DaySpendUSD, k.DaySpendUsdCents), apiKeySpendUSD(k.DayReservedUSD, 0)),
		D7RemainingUsd: apiKeyRemainingUSD(k.D7LimitUsdCents,
			apiKeySpendUSD(k.D7SpendUSD, k.D7SpendUsdCents), apiKeySpendUSD(k.D7ReservedUSD, 0)),
		D30RemainingUsd: apiKeyRemainingUSD(k.D30LimitUsdCents,
			apiKeySpendUSD(k.D30SpendUSD, k.D30SpendUsdCents), apiKeySpendUSD(k.D30ReservedUSD, 0)),
		Status:        k.Status,
		RequestPrefix: k.SecretPrefix,
		CreatedAt:     k.CreatedAt.UTC().Format("2006-01-02T15:04:05Z"),
		AutoCreated:   k.AutoCreated,
		CanReveal:     k.CanReveal,
	}
	if k.ScopeType == biz.APIKeyScopeProject {
		v.ProjectID = idcodec.Encode(idcodec.PrefixProject, k.ScopeID)
	}
	if k.UserID != 0 {
		v.UserID = idcodec.Encode(idcodec.PrefixUser, k.UserID)
	}
	if k.LastUsedAt != nil {
		s := k.LastUsedAt.UTC().Format("2006-01-02T15:04:05Z")
		v.LastUsedAt = &s
	}
	return v
}

func apiKeySpendUSD(exact string, cents int64) float64 {
	if exact != "" {
		if value, err := money.ParseDecimal(exact); err == nil {
			return value.Float64()
		}
	}
	return money.CentsToUSD(cents)
}

// apiKeyRemainingUSD is nil for uncapped keys; negative values clamp to zero
// because an exhausted budget has nothing left to display.
func apiKeyRemainingUSD(limitCents *int64, spentUSD, reservedUSD float64) *float64 {
	if limitCents == nil {
		return nil
	}
	remaining := money.CentsToUSD(*limitCents) - spentUSD - reservedUSD
	if remaining < 0 {
		remaining = 0
	}
	return &remaining
}

// List handles GET /api/v1/apikey/list (§4.1).
func (s *APIKeyService) List(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	q := ctx.Query()
	page := pagination.Normalize(atoiDefault(q.Get("page"), 1), atoiDefault(q.Get("page_size"), 20))
	var ownerUserID int64
	if encoded := q.Get("user_id"); encoded != "" {
		id, derr := idcodec.Decode(idcodec.PrefixUser, encoded)
		if derr != nil {
			return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid user_id"))
		}
		ownerUserID = id
	}
	keys, total, err := s.uc.List(ctx, userID, q.Get("owned_only") == "true", q.Get("q"), q.Get("status"), q.Get("scope_type"), ownerUserID, page.Offset(), page.Limit())
	if err != nil {
		return fail(ctx, err)
	}
	views := make([]apiKeyView, 0, len(keys))
	for _, k := range keys {
		views = append(views, toAPIKeyView(k))
	}
	ctx.Response().Header().Set("X-Data-Freshness", "30s")
	return success(ctx, pagination.NewPage(views, total, page))
}

// Personal returns the authenticated user's fixed API key.
func (s *APIKeyService) Personal(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	key, err := s.uc.Personal(ctx, userID)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]any{"key": toAPIKeyView(key)})
}

// Create handles POST /api/v1/apikey/create: administrators assign a personal
// API key to an active member. The plaintext secret is returned once.
func (s *APIKeyService) Create(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var probe struct {
		Name   string                     `json:"name"`
		Use    string                     `json:"use"`
		UserID string                     `json:"user_id"`
		Limits map[string]json.RawMessage `json:"limits"`
	}
	if err := bindJSON(ctx, &probe); err != nil {
		return fail(ctx, err)
	}
	targetUserID, derr := idcodec.Decode(idcodec.PrefixUser, probe.UserID)
	if derr != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid user_id"))
	}
	limits, limitErr := keyLimitsFromJSON(probe.Limits)
	if limitErr != nil {
		return fail(ctx, limitErr)
	}
	key, fullSecret, err := s.uc.Create(ctx, userID, targetUserID, probe.Name, probe.Use, limits)
	if err != nil {
		return fail(ctx, err)
	}
	ctx.Response().Header().Set("Cache-Control", "no-store")
	return success(ctx, map[string]any{"key": toAPIKeyView(key), "full_secret": fullSecret})
}

// Reassign handles POST /api/v1/apikey/reassign: administrators replace a
// member's personal API key and receive the plaintext secret once.
func (s *APIKeyService) Reassign(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req struct {
		UserID string `json:"user_id"`
	}
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	targetUserID, derr := idcodec.Decode(idcodec.PrefixUser, req.UserID)
	if derr != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid user_id"))
	}
	key, fullSecret, err := s.uc.Reassign(ctx, userID, targetUserID)
	if err != nil {
		return fail(ctx, err)
	}
	ctx.Response().Header().Set("Cache-Control", "no-store")
	return success(ctx, map[string]any{"key": toAPIKeyView(key), "full_secret": fullSecret})
}

func keyLimitsFromJSON(values map[string]json.RawMessage) (biz.APIKeyLimits, error) {
	limits := biz.APIKeyLimits{}
	for field, raw := range values {
		switch field {
		case "day_limit_usd", "d7_limit_usd", "d30_limit_usd":
			cents, err := spendLimitInput(raw, field)
			if err != nil {
				return biz.APIKeyLimits{}, apierr.New(apierr.ValidationFailed, err.Error())
			}
			switch field {
			case "day_limit_usd":
				limits.SetDay, limits.DayLimitUsdCents = true, cents
			case "d7_limit_usd":
				limits.SetD7, limits.D7LimitUsdCents = true, cents
			case "d30_limit_usd":
				limits.SetD30, limits.D30LimitUsdCents = true, cents
			}
		default:
			return biz.APIKeyLimits{}, apierr.New(apierr.ValidationFailed, "unknown API-key limit field: "+field)
		}
	}
	return limits, nil
}

// UpdateLimits handles POST /api/v1/apikey/update_limits (§4.3).
func (s *APIKeyService) UpdateLimits(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	// Decode with presence tracking so omitted vs null limits differ.
	var probe struct {
		KeyID  string                     `json:"key_id"`
		Limits map[string]json.RawMessage `json:"limits"`
	}
	if err := bindJSON(ctx, &probe); err != nil {
		return fail(ctx, err)
	}
	keyID, kerr := idcodec.Decode(idcodec.PrefixAPIKey, probe.KeyID)
	if kerr != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid key_id"))
	}
	limits, limitErr := keyLimitsFromJSON(probe.Limits)
	if limitErr != nil {
		return fail(ctx, limitErr)
	}
	key, err := s.uc.UpdateLimits(ctx, userID, keyID, limits)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, toAPIKeyView(key))
}

type setStatusRequest struct {
	KeyID  string `json:"key_id"`
	Status string `json:"status"`
}

// SetStatus handles POST /api/v1/apikey/set_status (§4.4).
func (s *APIKeyService) SetStatus(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req setStatusRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	keyID, derr := decodeKeyID(req.KeyID)
	if derr != nil {
		return fail(ctx, derr)
	}
	key, err := s.uc.SetStatus(ctx, userID, keyID, req.Status)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, toAPIKeyView(key))
}

type adminSetStatusRequest struct {
	APIKeyID string `json:"api_key_id"`
	Status   string `json:"status"`
}

// AdminSetStatus handles the trusted tclaw-admin status mutation.
func (s *APIKeyService) AdminSetStatus(ctx transporthttp.Context) error {
	var req adminSetStatusRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	keyID, err := idcodec.Decode(idcodec.PrefixAPIKey, req.APIKeyID)
	if err != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid api_key_id"))
	}
	key, err := s.uc.AdminSetStatus(ctx, keyID, req.Status)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, toAPIKeyView(key))
}

type keyRefRequest struct {
	KeyID string `json:"key_id"`
}

// Get handles GET /api/v1/apikey/get (§4.7): one masked key detail.
func (s *APIKeyService) Get(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	q := ctx.Query()
	keyID, derr := decodeKeyID(q.Get("key_id"))
	if derr != nil {
		return fail(ctx, derr)
	}
	key, err := s.uc.Detail(ctx, userID, keyID)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]any{"key": toAPIKeyView(key)})
}

// Reveal handles POST /api/v1/apikey/reveal. This is the only ordinary read
// path that decrypts a stored secret.
func (s *APIKeyService) Reveal(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req keyRefRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	keyID, derr := decodeKeyID(req.KeyID)
	if derr != nil {
		return fail(ctx, derr)
	}
	fullSecret, err := s.uc.Reveal(ctx, userID, keyID)
	if err != nil {
		return fail(ctx, err)
	}
	ctx.Response().Header().Set("Cache-Control", "no-store")
	return success(ctx, map[string]any{"full_secret": fullSecret})
}

func decodeKeyID(encoded string) (int64, error) {
	id, err := idcodec.Decode(idcodec.PrefixAPIKey, encoded)
	if err != nil {
		return 0, apierr.New(apierr.ValidationFailed, "invalid key_id")
	}
	return id, nil
}
