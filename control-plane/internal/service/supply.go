package service

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/middleware"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
	"github.com/gin-gonic/gin"
)

type SupplyService struct {
	uc        *biz.SupplyUsecase
	templates *conf.SupplyProviderTemplates
}

func NewSupplyService(uc *biz.SupplyUsecase, templates *conf.SupplyProviderTemplates) *SupplyService {
	if templates == nil {
		templates = &conf.SupplyProviderTemplates{}
	}
	return &SupplyService{uc: uc, templates: templates}
}

func RegisterSupplyRoutes(public, inner *gin.RouterGroup, svc *SupplyService) {
	public.GET("/supply/providers", svc.listProviders)
	public.GET("/supply/provider-templates", svc.providerTemplates)
	public.GET("/supply/manufacturers", svc.manufacturers)
	public.GET("/supply/providers/key", svc.providerKey)
	public.POST("/supply/providers/upsert", svc.upsertProvider)
	public.POST("/supply/providers/delete", svc.deleteProvider)
	public.POST("/supply/providers/credit", svc.creditProvider)
	public.GET("/supply/providers/ledger", svc.listLedger)
	public.GET("/supply/models", svc.listModels)
	public.GET("/platform/models", svc.globalModels)
	public.GET("/apikey/models", svc.keyModels)
	public.POST("/supply/providers/catalog", svc.providerCatalog)
	public.POST("/supply/providers/catalog-preview", svc.catalogPreview)
	public.POST("/supply/providers/import", svc.importModels)
	public.POST("/supply/models/upsert", svc.upsertModel)
	public.POST("/supply/models/delete", svc.deleteModel)
	public.POST("/supply/model-offers/upsert", svc.upsertOffer)
	public.POST("/supply/model-offers/status", svc.setOfferStatus)
	public.POST("/supply/model-offers/delete", svc.deleteOffer)
	inner.POST("/supply/reserve", svc.reserve)
	inner.POST("/supply/claim", svc.claim)
	inner.POST("/supply/settle", svc.settle)
}

func supplySuccess(c *gin.Context, data any) {
	c.JSON(http.StatusOK, gin.H{"code": 0, "message": "success", "data": data})
}
func supplyFail(c *gin.Context, err error) {
	e := apierr.From(err)
	c.JSON(e.HTTPStatus, gin.H{"code": e.Code, "message": e.Message, "data": nil, "details": e.Details})
}
func supplyInnerFail(c *gin.Context, err error) {
	e := apierr.From(err)
	status := http.StatusInternalServerError
	switch e.Code {
	case apierr.InsufficientBalance:
		status = http.StatusPaymentRequired
	case apierr.PermissionDenied:
		status = http.StatusForbidden
	case apierr.ResourceNotFound, apierr.KeyNotFound, apierr.ModelNotAvailable:
		status = http.StatusNotFound
	case apierr.ValidationFailed:
		status = http.StatusUnprocessableEntity
	case apierr.Conflict:
		status = http.StatusConflict
	case apierr.Unauthenticated, apierr.InvalidToken:
		status = http.StatusUnauthorized
	}
	c.JSON(status, gin.H{"code": e.Code, "message": e.Message, "data": nil, "details": e.Details})
}
func supplyUserID(c *gin.Context) (int64, error) {
	encoded := middleware.UserIDFromContext(c.Request.Context())
	id, err := idcodec.Decode(idcodec.PrefixUser, encoded)
	if err != nil || id <= 0 {
		return 0, apierr.New(apierr.Unauthenticated, "not authenticated")
	}
	return id, nil
}
func supplyID(raw string) (int64, error) {
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return 0, apierr.New(apierr.ValidationFailed, "invalid id")
	}
	return id, nil
}
func supplyTime(v time.Time) string { return v.UTC().Format(time.RFC3339) }

func providerView(v *biz.SupplyProvider) gin.H {
	return gin.H{"id": strconv.FormatInt(v.ID, 10), "name": v.Name, "slug": v.Slug, "vendor": v.Vendor, "protocols": v.Protocols, "protocol": v.Protocol, "base_url": v.BaseURL, "base_urls": v.BaseURLs, "api_key_configured": v.APIKeyConfigured, "enabled": v.Enabled, "available_balance": v.AvailableBalance, "created_at": supplyTime(v.CreatedAt), "updated_at": supplyTime(v.UpdatedAt)}
}
func offerView(v biz.SupplyOffer) gin.H {
	return gin.H{"id": strconv.FormatInt(v.ID, 10), "model_id": strconv.FormatInt(v.ModelID, 10), "provider_id": strconv.FormatInt(v.ProviderID, 10), "provider_name": v.ProviderName, "protocol": v.Protocol, "protocols": v.Protocols, "upstream_model": v.UpstreamModel, "input_price": v.InputPrice.String(), "output_price": v.OutputPrice.String(), "cached_input_price": v.CachedInputPrice.String(), "weight": v.Weight, "max_input_tokens": v.MaxInputTokens, "max_output_tokens": v.MaxOutputTokens, "enabled": v.Enabled, "created_at": supplyTime(v.CreatedAt), "updated_at": supplyTime(v.UpdatedAt)}
}
func supplyModelView(v *biz.SupplyModel) gin.H {
	offers := make([]gin.H, 0, len(v.Offers))
	for _, o := range v.Offers {
		offers = append(offers, offerView(o))
	}
	return gin.H{"id": strconv.FormatInt(v.ID, 10), "slug": v.Slug, "display_name": v.DisplayName, "modalities": v.Modalities, "context_window": v.ContextWindow, "manufacturer": v.Manufacturer, "manufacturer_source": v.ManufacturerSource, "employee_input_price": supplyPriceString(v.EmployeeInputPrice), "employee_output_price": supplyPriceString(v.EmployeeOutputPrice), "employee_cached_input_price": supplyPriceString(v.EmployeeCachedInputPrice), "offers": offers, "created_at": supplyTime(v.CreatedAt), "updated_at": supplyTime(v.UpdatedAt)}
}

func (s *SupplyService) listProviders(c *gin.Context) {
	u, e := supplyUserID(c)
	if e != nil {
		supplyFail(c, e)
		return
	}
	items, e := s.uc.ListProviders(c.Request.Context(), u)
	if e != nil {
		supplyFail(c, e)
		return
	}
	views := make([]gin.H, 0, len(items))
	for i := range items {
		views = append(views, providerView(&items[i]))
	}
	supplySuccess(c, gin.H{"items": views})
}

func providerTemplateView(t conf.SupplyProviderTemplate) gin.H {
	return gin.H{"key": t.Key, "name": t.Name, "icon": t.Icon, "logo": t.Logo, "description": t.Description, "base_urls": t.BaseURLs, "key_hint": t.KeyHint, "docs_url": t.DocsURL, "catalog_auto_fetch": t.CatalogAutoFetch}
}

func (s *SupplyService) providerTemplates(c *gin.Context) {
	if _, e := supplyUserID(c); e != nil {
		supplyFail(c, e)
		return
	}
	views := make([]gin.H, 0, len(s.templates.Templates))
	for _, t := range s.templates.Templates {
		views = append(views, providerTemplateView(t))
	}
	supplySuccess(c, gin.H{"templates": views})
}

// manufacturers serves the built-in manufacturer dictionary for console
// pickers and grouped catalog views.
func (s *SupplyService) manufacturers(c *gin.Context) {
	if _, e := supplyUserID(c); e != nil {
		supplyFail(c, e)
		return
	}
	supplySuccess(c, gin.H{"manufacturers": biz.Manufacturers()})
}

type providerRequest struct {
	Slug      string            `json:"slug"`
	Vendor    string            `json:"vendor"`
	Protocols []string          `json:"protocols"`
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	Protocol  string            `json:"protocol"`
	BaseURL   string            `json:"base_url"`
	BaseURLs  map[string]string `json:"base_urls"`
	APIKey    string            `json:"api_key"`
	Enabled   bool              `json:"enabled"`
}

func (s *SupplyService) upsertProvider(c *gin.Context) {
	u, e := supplyUserID(c)
	var q providerRequest
	if e == nil {
		e = c.ShouldBindJSON(&q)
	}
	var id int64
	if e == nil && q.ID != "" {
		id, e = supplyID(q.ID)
	}
	if e != nil {
		supplyFail(c, e)
		return
	}
	v, e := s.uc.UpsertProvider(c.Request.Context(), u, biz.SupplyProvider{ID: id, Name: q.Name, Slug: q.Slug, Vendor: q.Vendor, Protocols: q.Protocols, Protocol: q.Protocol, BaseURL: q.BaseURL, BaseURLs: q.BaseURLs, APIKey: q.APIKey, Enabled: q.Enabled})
	if e != nil {
		supplyFail(c, e)
		return
	}
	supplySuccess(c, providerView(v))
}

func (s *SupplyService) deleteSupplyEntity(c *gin.Context, action func(context.Context, int64, int64) error) {
	u, e := supplyUserID(c)
	var q struct {
		ID string `json:"id"`
	}
	if e == nil {
		e = c.ShouldBindJSON(&q)
	}
	id, ie := supplyID(q.ID)
	if e == nil {
		e = ie
	}
	if e == nil {
		e = action(c.Request.Context(), u, id)
	}
	if e != nil {
		supplyFail(c, e)
		return
	}
	supplySuccess(c, gin.H{"deleted": true})
}

func (s *SupplyService) deleteProvider(c *gin.Context) {
	s.deleteSupplyEntity(c, s.uc.DeleteProvider)
}

func (s *SupplyService) deleteModel(c *gin.Context) {
	s.deleteSupplyEntity(c, s.uc.DeleteModel)
}

func (s *SupplyService) deleteOffer(c *gin.Context) {
	s.deleteSupplyEntity(c, s.uc.DeleteOffer)
}

func (s *SupplyService) creditProvider(c *gin.Context) {
	u, e := supplyUserID(c)
	var q struct {
		ProviderID     string `json:"provider_id"`
		Amount         string `json:"amount"`
		IdempotencyKey string `json:"idempotency_key"`
	}
	if e == nil {
		e = c.ShouldBindJSON(&q)
	}
	p, pe := supplyID(q.ProviderID)
	a, ae := money.ParseDecimal(q.Amount)
	if e == nil {
		e = pe
	}
	if e == nil {
		e = ae
	}
	if e != nil {
		supplyFail(c, e)
		return
	}
	v, e := s.uc.CreditProvider(c.Request.Context(), u, p, a, q.IdempotencyKey)
	if e != nil {
		supplyFail(c, e)
		return
	}
	supplySuccess(c, ledgerView(v))
}
func ledgerView(v *biz.SupplyLedgerEntry) gin.H {
	return gin.H{"id": strconv.FormatInt(v.ID, 10), "provider_id": strconv.FormatInt(v.ProviderID, 10), "kind": v.Kind, "amount": v.Amount, "balance_after": v.BalanceAfter, "settled_cost": v.SettledCost, "idempotency_key": v.IdempotencyKey, "reservation_id": v.ReservationID, "created_at": supplyTime(v.CreatedAt)}
}

// providerKey reveals a provider's stored upstream credential. The route is a
// GET with a query parameter so it stays unlogged by the mutation audit filter;
// the response body never enters audit attributes (allowlist only).
func (s *SupplyService) providerKey(c *gin.Context) {
	u, e := supplyUserID(c)
	p, pe := supplyID(c.Query("provider_id"))
	if e == nil {
		e = pe
	}
	var key string
	if e == nil {
		key, e = s.uc.ProviderAPIKey(c.Request.Context(), u, p)
	}
	if e != nil {
		supplyFail(c, e)
		return
	}
	supplySuccess(c, gin.H{"api_key": key})
}

func (s *SupplyService) listLedger(c *gin.Context) {
	u, e := supplyUserID(c)
	p, pe := supplyID(c.Query("provider_id"))
	if e == nil {
		e = pe
	}
	if e != nil {
		supplyFail(c, e)
		return
	}
	items, e := s.uc.ListLedger(c.Request.Context(), u, p)
	if e != nil {
		supplyFail(c, e)
		return
	}
	views := make([]gin.H, 0, len(items))
	for i := range items {
		views = append(views, ledgerView(&items[i]))
	}
	supplySuccess(c, gin.H{"items": views})
}
func (s *SupplyService) listModels(c *gin.Context) {
	u, e := supplyUserID(c)
	if e != nil {
		supplyFail(c, e)
		return
	}
	items, e := s.uc.ListModels(c.Request.Context(), u)
	if e != nil {
		supplyFail(c, e)
		return
	}
	views := make([]gin.H, 0, len(items))
	for i := range items {
		views = append(views, supplyModelView(&items[i]))
	}
	supplySuccess(c, gin.H{"items": views})
}
func (s *SupplyService) upsertModel(c *gin.Context) {
	u, e := supplyUserID(c)
	var q struct {
		ID                       string   `json:"id"`
		Slug                     string   `json:"slug"`
		DisplayName              string   `json:"display_name"`
		Modalities               []string `json:"modalities"`
		ContextWindow            int64    `json:"context_window"`
		EmployeeInputPrice       string   `json:"employee_input_price"`
		EmployeeOutputPrice      string   `json:"employee_output_price"`
		EmployeeCachedInputPrice string   `json:"employee_cached_input_price"`
		// Optional manual manufacturer override; empty keeps the stored value.
		Manufacturer string `json:"manufacturer"`
	}
	if e == nil {
		e = c.ShouldBindJSON(&q)
	}
	var id int64
	if q.ID != "" {
		id, e = supplyID(q.ID)
	}
	if e != nil {
		supplyFail(c, e)
		return
	}
	eip, eop, ecp, priceErr := parseEmployeePrices(q.EmployeeInputPrice, q.EmployeeOutputPrice, q.EmployeeCachedInputPrice)
	if e == nil {
		e = priceErr
	}
	if e != nil {
		supplyFail(c, e)
		return
	}
	v, e := s.uc.UpsertModel(c.Request.Context(), u, biz.SupplyModel{ID: id, Slug: q.Slug, DisplayName: q.DisplayName, Modalities: q.Modalities, ContextWindow: q.ContextWindow, EmployeeInputPrice: eip, EmployeeOutputPrice: eop, EmployeeCachedInputPrice: ecp, Manufacturer: q.Manufacturer})
	if e != nil {
		supplyFail(c, e)
		return
	}
	supplySuccess(c, supplyModelView(v))
}
func (s *SupplyService) upsertOffer(c *gin.Context) {
	u, e := supplyUserID(c)
	var q supplyOfferRequest
	if e == nil {
		e = c.ShouldBindJSON(&q)
	}
	var id int64
	if q.ID != "" {
		id, e = supplyID(q.ID)
	}
	m, me := supplyID(q.ModelID)
	p, pe := supplyID(q.ProviderID)
	ip, ie := money.ParseDecimal(q.InputPrice)
	op, oe := money.ParseDecimal(q.OutputPrice)
	cp, ce := money.ParseDecimal(q.CachedInputPrice)
	for _, x := range []error{me, pe, ie, oe, ce} {
		if e == nil {
			e = x
		}
	}
	if e != nil {
		supplyFail(c, e)
		return
	}
	v, e := s.uc.UpsertOffer(c.Request.Context(), u, biz.SupplyOffer{ID: id, ModelID: m, ProviderID: p, UpstreamModel: q.UpstreamModel, InputPrice: ip, OutputPrice: op, CachedInputPrice: cp, Weight: q.Weight, MaxInputTokens: q.MaxInputTokens, MaxOutputTokens: q.MaxOutputTokens, Enabled: q.Enabled, Protocols: q.Protocols})
	if e != nil {
		supplyFail(c, e)
		return
	}
	supplySuccess(c, offerView(*v))
}
func (s *SupplyService) setOfferStatus(c *gin.Context) {
	u, e := supplyUserID(c)
	var q struct {
		ID      string `json:"id"`
		Enabled bool   `json:"enabled"`
	}
	if e == nil {
		e = c.ShouldBindJSON(&q)
	}
	id, ie := supplyID(q.ID)
	if e == nil {
		e = ie
	}
	if e != nil {
		supplyFail(c, e)
		return
	}
	v, e := s.uc.SetOfferEnabled(c.Request.Context(), u, id, q.Enabled)
	if e != nil {
		supplyFail(c, e)
		return
	}
	supplySuccess(c, offerView(*v))
}
func (s *SupplyService) reserve(c *gin.Context) {
	var q struct {
		APIKeyID              int64  `json:"apikey_id"`
		RequestID             string `json:"request_id"`
		Model                 string `json:"model"`
		Protocol              string `json:"protocol"`
		MaxOutputTokens       *int64 `json:"max_output_tokens"`
		InputBound            *int64 `json:"input_bound"`
		PreviousReservationID string `json:"previous_reservation_id"`
		PreviousStatus        uint16 `json:"previous_status"`
		RequireAffinity       bool   `json:"require_affinity"`
	}
	if e := c.ShouldBindJSON(&q); e != nil {
		supplyInnerFail(c, apierr.New(apierr.ValidationFailed, "invalid request body"))
		return
	}
	v, e := s.uc.Reserve(c.Request.Context(), biz.SupplyReserveInput{APIKeyID: q.APIKeyID, RequestID: q.RequestID, Model: q.Model, Protocol: q.Protocol, MaxOutputTokens: q.MaxOutputTokens, InputBound: q.InputBound, PreviousReservationID: q.PreviousReservationID, PreviousStatus: q.PreviousStatus, RequireAffinity: q.RequireAffinity})
	if e != nil {
		supplyInnerFail(c, e)
		return
	}
	supplySuccess(c, gin.H{"reservation_id": v.ReservationID, "provider_id": strconv.FormatInt(v.ProviderID, 10), "offer_id": strconv.FormatInt(v.OfferID, 10), "attempt": v.Attempt, "affinity_version": v.AffinityVersion, "replayed": v.Replayed, "protocol": v.Protocol, "base_url": v.BaseURL, "api_key": v.APIKey, "upstream_model": v.UpstreamModel, "max_input_tokens": v.MaxInputTokens, "max_output_tokens": v.MaxOutputTokens})
}

func (s *SupplyService) settle(c *gin.Context) {
	var q struct {
		ReservationID      string `json:"reservation_id"`
		RequestID          string `json:"request_id"`
		Outcome            string `json:"outcome"`
		InputTokens        int    `json:"input_tokens"`
		OutputTokens       int    `json:"output_tokens"`
		CachedInputTokens  int    `json:"cached_input_tokens"`
		ReasoningTokens    int    `json:"reasoning_tokens"`
		CacheWrite5mTokens int    `json:"cache_write_5m_tokens"`
		CacheWrite1hTokens int    `json:"cache_write_1h_tokens"`
	}
	if e := c.ShouldBindJSON(&q); e != nil {
		supplyInnerFail(c, apierr.New(apierr.ValidationFailed, "invalid request body"))
		return
	}
	e := s.uc.Settle(c.Request.Context(), biz.SupplySettleInput{ReservationID: q.ReservationID, RequestID: q.RequestID, InputTokens: int64(q.InputTokens), OutputTokens: int64(q.OutputTokens), CachedInputTokens: int64(q.CachedInputTokens), ReasoningTokens: int64(q.ReasoningTokens), CacheWrite5mTokens: int64(q.CacheWrite5mTokens), CacheWrite1hTokens: int64(q.CacheWrite1hTokens), Outcome: q.Outcome})
	if e != nil {
		supplyInnerFail(c, e)
		return
	}
	supplySuccess(c, gin.H{"settled": true})
}

func (s *SupplyService) claim(c *gin.Context) {
	var q struct {
		APIKeyID        int64  `json:"apikey_id"`
		RequestID       string `json:"request_id"`
		ReservationID   string `json:"reservation_id"`
		AffinityVersion int64  `json:"affinity_version"`
	}
	if err := c.ShouldBindJSON(&q); err != nil {
		supplyInnerFail(c, apierr.New(apierr.ValidationFailed, "invalid request body"))
		return
	}
	err := s.uc.Claim(c.Request.Context(), biz.SupplyClaimInput{APIKeyID: q.APIKeyID, RequestID: q.RequestID, ReservationID: q.ReservationID, AffinityVersion: q.AffinityVersion})
	if err != nil {
		supplyInnerFail(c, err)
		return
	}
	supplySuccess(c, gin.H{"claimed": true})
}
