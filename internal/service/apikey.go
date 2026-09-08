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
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	OwnerName     string   `json:"owner_name,omitempty"`
	MemberID      string   `json:"member_id,omitempty"`
	OwnerKind     string   `json:"owner_kind"`
	BillingType   string   `json:"billing_type"`
	Use           string   `json:"use,omitempty"`
	DaySpendUsd   float64  `json:"day_spend_usd"`
	D7SpendUsd    float64  `json:"d7_spend_usd"`
	D30SpendUsd   float64  `json:"d30_spend_usd"`
	DayLimitUsd   *float64 `json:"day_limit_usd"`
	D7LimitUsd    *float64 `json:"d7_limit_usd"`
	D30LimitUsd   *float64 `json:"d30_limit_usd"`
	Status        string   `json:"status"`
	RequestPrefix string   `json:"request_prefix"`
	CreatedAt     string   `json:"created_at"`
	LastUsedAt    *string  `json:"last_used_at,omitempty"`
	AutoCreated   bool     `json:"auto_created"`
	CanReveal     bool     `json:"can_reveal"`
}

func toAPIKeyView(k *biz.APIKey) apiKeyView {
	v := apiKeyView{
		ID:            idcodec.Encode(idcodec.PrefixAPIKey, k.ID),
		Name:          k.Name,
		OwnerName:     k.OwnerName,
		OwnerKind:     k.OwnerKind,
		BillingType:   k.BillingType,
		Use:           k.Use,
		DaySpendUsd:   apiKeySpendUSD(k.DaySpendUSD, k.DaySpendUsdCents),
		D7SpendUsd:    apiKeySpendUSD(k.D7SpendUSD, k.D7SpendUsdCents),
		D30SpendUsd:   apiKeySpendUSD(k.D30SpendUSD, k.D30SpendUsdCents),
		DayLimitUsd:   centsPtrToUsd(k.DayLimitUsdCents),
		D7LimitUsd:    centsPtrToUsd(k.D7LimitUsdCents),
		D30LimitUsd:   centsPtrToUsd(k.D30LimitUsdCents),
		Status:        k.Status,
		RequestPrefix: k.SecretPrefix,
		CreatedAt:     k.CreatedAt.UTC().Format("2006-01-02T15:04:05Z"),
		AutoCreated:   k.AutoCreated,
		CanReveal:     k.CanReveal,
	}
	if k.MemberID != 0 {
		v.MemberID = idcodec.Encode(idcodec.PrefixMember, k.MemberID)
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

// List handles GET /api/v1/apikey/list (§4.1).
func (s *APIKeyService) List(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	wsID, err := workspaceIDFromQuery(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	q := ctx.Query()
	page := pagination.Normalize(atoiDefault(q.Get("page"), 1), atoiDefault(q.Get("page_size"), 20))
	keys, total, err := s.uc.List(ctx, userID, wsID, q.Get("owned_only") == "true", q.Get("q"), q.Get("status"), q.Get("billing_type"), page.Offset(), page.Limit())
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

type createKeyRequest struct {
	WorkspaceID string                     `json:"workspace_id"`
	Name        string                     `json:"name"`
	Use         string                     `json:"use"`
	BillingType string                     `json:"billing_type"`
	MemberID    *string                    `json:"member_id"`
	OwnerKind   string                     `json:"owner_kind"`
	Limits      map[string]json.RawMessage `json:"limits"`
}

// Create handles POST /api/v1/apikey/create (§4.2).
func (s *APIKeyService) Create(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req createKeyRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	wsID, derr := idcodec.Decode(idcodec.PrefixWorkspace, req.WorkspaceID)
	if derr != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid workspace_id"))
	}
	in := biz.CreateAPIKeyInput{
		WorkspaceID: wsID,
		UserID:      userID,
		Name:        req.Name,
		Use:         req.Use,
		BillingType: req.BillingType,
		OwnerKind:   req.OwnerKind,
	}
	if req.MemberID != nil {
		mid, merr := idcodec.Decode(idcodec.PrefixMember, *req.MemberID)
		if merr != nil {
			return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid member_id"))
		}
		in.MemberID = &mid
	}
	limits, limitErr := keyLimitsFromJSON(req.Limits)
	if limitErr != nil {
		return fail(ctx, limitErr)
	}
	in.Limits = limits
	res, err := s.uc.Create(ctx, in)
	if err != nil {
		return fail(ctx, err)
	}
	resp := createAPIKeyResponse(res)
	if len(res.Warnings) > 0 {
		resp["warnings"] = res.Warnings
	}
	ctx.Response().Header().Set("Cache-Control", "no-store")
	return success(ctx, resp)
}

func createAPIKeyResponse(res *biz.CreateResult) map[string]any {
	resp := map[string]any{"key": toAPIKeyView(res.Key)}
	if res.FullSecret != "" {
		resp["full_secret"] = res.FullSecret
	}
	return resp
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
		WorkspaceID string                     `json:"workspace_id"`
		KeyID       string                     `json:"key_id"`
		Limits      map[string]json.RawMessage `json:"limits"`
	}
	if err := bindJSON(ctx, &probe); err != nil {
		return fail(ctx, err)
	}
	wsID, derr := idcodec.Decode(idcodec.PrefixWorkspace, probe.WorkspaceID)
	if derr != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid workspace_id"))
	}
	keyID, kerr := idcodec.Decode(idcodec.PrefixAPIKey, probe.KeyID)
	if kerr != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid key_id"))
	}
	limits, limitErr := keyLimitsFromJSON(probe.Limits)
	if limitErr != nil {
		return fail(ctx, limitErr)
	}
	key, err := s.uc.UpdateLimits(ctx, userID, wsID, keyID, limits)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, toAPIKeyView(key))
}

type setStatusRequest struct {
	WorkspaceID string `json:"workspace_id"`
	KeyID       string `json:"key_id"`
	Status      string `json:"status"`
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
	wsID, keyID, derr := decodeWSKey(req.WorkspaceID, req.KeyID)
	if derr != nil {
		return fail(ctx, derr)
	}
	key, err := s.uc.SetStatus(ctx, userID, wsID, keyID, req.Status)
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
	WorkspaceID string `json:"workspace_id"`
	KeyID       string `json:"key_id"`
}

// Get handles GET /api/v1/apikey/get (§4.7): one masked key detail.
func (s *APIKeyService) Get(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	q := ctx.Query()
	wsID, keyID, derr := decodeWSKey(q.Get("workspace_id"), q.Get("key_id"))
	if derr != nil {
		return fail(ctx, derr)
	}
	key, err := s.uc.Detail(ctx, userID, wsID, keyID)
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
	wsID, keyID, derr := decodeWSKey(req.WorkspaceID, req.KeyID)
	if derr != nil {
		return fail(ctx, derr)
	}
	fullSecret, err := s.uc.Reveal(ctx, userID, wsID, keyID)
	if err != nil {
		return fail(ctx, err)
	}
	ctx.Response().Header().Set("Cache-Control", "no-store")
	return success(ctx, map[string]any{"full_secret": fullSecret})
}

// Rotate handles POST /api/v1/apikey/rotate (§4.5).
func (s *APIKeyService) Rotate(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req keyRefRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	wsID, keyID, derr := decodeWSKey(req.WorkspaceID, req.KeyID)
	if derr != nil {
		return fail(ctx, derr)
	}
	res, err := s.uc.Rotate(ctx, userID, wsID, keyID)
	if err != nil {
		return fail(ctx, err)
	}
	ctx.Response().Header().Set("Cache-Control", "no-store")
	return success(ctx, rotateAPIKeyResponse(res))
}

func rotateAPIKeyResponse(res *biz.RotateResult) map[string]any {
	resp := map[string]any{
		"key":                   toAPIKeyView(res.Key),
		"old_secret_expires_at": res.OldSecretExpiresAt.UTC().Format("2006-01-02T15:04:05Z"),
	}
	if res.FullSecret != "" {
		resp["full_secret"] = res.FullSecret
	}
	return resp
}

// Delete handles POST /api/v1/apikey/delete (§4.6).
func (s *APIKeyService) Delete(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req keyRefRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	wsID, keyID, derr := decodeWSKey(req.WorkspaceID, req.KeyID)
	if derr != nil {
		return fail(ctx, derr)
	}
	reusableAt, err := s.uc.Delete(ctx, userID, wsID, keyID)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]any{
		"ok":               true,
		"name_reusable_at": reusableAt.UTC().Format("2006-01-02T15:04:05Z"),
	})
}

func decodeWSKey(wsEnc, keyEnc string) (int64, int64, error) {
	wsID, err := idcodec.Decode(idcodec.PrefixWorkspace, wsEnc)
	if err != nil {
		return 0, 0, apierr.New(apierr.ValidationFailed, "invalid workspace_id")
	}
	keyID, err := idcodec.Decode(idcodec.PrefixAPIKey, keyEnc)
	if err != nil {
		return 0, 0, apierr.New(apierr.ValidationFailed, "invalid key_id")
	}
	return wsID, keyID, nil
}
