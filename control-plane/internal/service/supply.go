package service

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/middleware"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/pagination"
	"github.com/gin-gonic/gin"
)

type SupplyService struct {
	uc                  *biz.SupplyUsecase
	templates           *conf.SupplyProviderTemplates
	manufacturerCatalog *conf.ManufacturersCatalog
}

func NewSupplyService(uc *biz.SupplyUsecase, templates *conf.SupplyProviderTemplates, manufacturers *conf.ManufacturersCatalog) *SupplyService {
	if templates == nil {
		templates = &conf.SupplyProviderTemplates{}
	}
	if manufacturers == nil {
		manufacturers = &conf.ManufacturersCatalog{}
	}
	return &SupplyService{uc: uc, templates: templates, manufacturerCatalog: manufacturers}
}

func RegisterSupplyRoutes(public, inner *gin.RouterGroup, svc *SupplyService) {
	public.GET("/supply/providers", svc.listProviders)
	public.GET("/supply/provider-templates", svc.providerTemplates)
	public.GET("/supply/manufacturers", svc.manufacturers)
	public.GET("/supply/providers/key", svc.providerKey)
	public.POST("/supply/providers/upsert", svc.upsertProvider)
	public.POST("/supply/providers/delete", svc.deleteProvider)
	public.POST("/supply/providers/credit", svc.creditProvider)
	public.POST("/supply/providers/adjust", svc.adjustProvider)
	public.GET("/supply/providers/ledger", svc.listLedger)
	public.GET("/supply/models", svc.listModels)
	public.GET("/platform/models", svc.globalModels)
	public.GET("/apikey/models", svc.keyModels)
	public.POST("/supply/providers/catalog", svc.providerCatalog)
	public.POST("/supply/providers/balance-probe", svc.balanceProbe)
	public.POST("/supply/providers/catalog-preview", svc.catalogPreview)
	public.POST("/supply/providers/import", svc.importModels)
	public.POST("/supply/models/upsert", svc.upsertModel)
	public.POST("/supply/models/delete", svc.deleteModel)
	public.POST("/supply/model-offers/upsert", svc.upsertOffer)
	public.POST("/supply/model-offers/status", svc.setOfferStatus)
	public.POST("/supply/model-offers/delete", svc.deleteOffer)
	inner.POST("/supply/reserve", svc.reserve)
	inner.POST("/supply/reserve-v2", svc.reserveV2)
	inner.POST("/supply/claim", svc.claim)
	inner.POST("/supply/settle", svc.settle)
}

func supplySuccess(c *gin.Context, data any) {
	c.JSON(http.StatusOK, gin.H{"code": 0, "message": "success", "data": data})
}

// pageSupplyViews applies the optional ?page/&page_size slicing from API
// Spec v2 §0.4 to an already-built view list. Without page_size the full
// list is returned (total still included) so embedded consumers such as the
// chat picker and filter dropdowns keep receiving everything.
func pageSupplyViews[T any](c *gin.Context, views []T) gin.H {
	total := len(views)
	result := gin.H{"items": views, "total": total}
	if strings.TrimSpace(c.Query("page_size")) == "" {
		return result
	}
	page := pagination.Normalize(atoiDefault(c.Query("page"), 1), atoiDefault(c.Query("page_size"), pagination.DefaultPageSize))
	start, end := page.Offset(), page.Offset()+page.Limit()
	if start > total {
		start = total
	}
	if end > total {
		end = total
	}
	result["items"] = views[start:end]
	result["page"] = page.Page
	result["page_size"] = page.PageSize
	result["has_next"] = end < total
	return result
}
func supplyFail(c *gin.Context, err error) {
	e := apierr.From(err)
	c.JSON(e.HTTPStatus, gin.H{"code": e.Code, "message": e.Message, "data": nil, "details": e.Details})
}
func supplyInnerFail(c *gin.Context, err error) {
	e := apierr.From(err)
	details := e.Details
	status := http.StatusInternalServerError
	switch e.Code {
	case apierr.ModelProtocolUnsupported:
		status = http.StatusForbidden
		details = gin.H{"reason": "model_protocol_unsupported"}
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
	c.JSON(status, gin.H{"code": e.Code, "message": e.Message, "data": nil, "details": details})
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
	return gin.H{"id": strconv.FormatInt(v.ID, 10), "model_id": strconv.FormatInt(v.ModelID, 10), "provider_id": strconv.FormatInt(v.ProviderID, 10), "provider_name": v.ProviderName, "protocol": v.Protocol, "protocols": v.Protocols, "upstream_model": v.UpstreamModel, "input_price": v.InputPrice.String(), "output_price": v.OutputPrice.String(), "cached_input_price": v.CachedInputPrice.String(), "cache_write_price": supplyPriceString(v.CacheWritePrice), "cache_write_flat_price": supplyPriceString(v.CacheWriteFlatPrice), "cache_write_pricing_contract": v.CacheWritePricingContract, "cache_write_5m_price": supplyPriceString(v.CacheWrite5mPrice), "cache_write_1h_price": supplyPriceString(v.CacheWrite1hPrice), "cache_write_30m_price": supplyPriceString(v.CacheWrite30mPrice), "cache_write_12h_price": supplyPriceString(v.CacheWrite12hPrice), "weight": v.Weight, "max_input_tokens": v.MaxInputTokens, "max_output_tokens": v.MaxOutputTokens, "max_billable_input_tokens": v.MaxBillableInputTokens, "enabled": v.Enabled, "created_at": supplyTime(v.CreatedAt), "updated_at": supplyTime(v.UpdatedAt)}
}
func supplyModelView(v *biz.SupplyModel) gin.H {
	offers := make([]gin.H, 0, len(v.Offers))
	for _, o := range v.Offers {
		offers = append(offers, offerView(o))
	}
	return gin.H{"id": strconv.FormatInt(v.ID, 10), "slug": v.Slug, "display_name": v.DisplayName, "modalities": v.Modalities, "exposed_protocols": v.ExposedProtocols, "context_window": v.ContextWindow, "manufacturer": v.Manufacturer, "manufacturer_source": v.ManufacturerSource, "employee_input_price": supplyPriceString(v.EmployeeInputPrice), "employee_output_price": supplyPriceString(v.EmployeeOutputPrice), "employee_cached_input_price": supplyPriceString(v.EmployeeCachedInputPrice), "employee_cache_write_price": supplyPriceString(v.EmployeeCacheWritePrice), "employee_cache_write_flat_price": supplyPriceString(v.EmployeeCacheWriteFlatPrice), "employee_cache_write_5m_price": supplyPriceString(v.EmployeeCacheWrite5mPrice), "employee_cache_write_1h_price": supplyPriceString(v.EmployeeCacheWrite1hPrice), "employee_cache_write_30m_price": supplyPriceString(v.EmployeeCacheWrite30mPrice), "employee_cache_write_12h_price": supplyPriceString(v.EmployeeCacheWrite12hPrice), "offers": offers, "created_at": supplyTime(v.CreatedAt), "updated_at": supplyTime(v.UpdatedAt)}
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
	supplySuccess(c, pageSupplyViews(c, views))
}

func providerTemplateView(t conf.SupplyProviderTemplate) gin.H {
	view := gin.H{"key": t.Key, "name": t.Name, "icon": t.Icon, "logo": t.Logo, "description": t.Description, "base_urls": t.BaseURLs, "key_hint": t.KeyHint, "docs_url": t.DocsURL, "catalog_auto_fetch": t.CatalogAutoFetch}
	if t.BalanceQuery != nil {
		view["balance_query"] = gin.H{"path": t.BalanceQuery.Path, "style": t.BalanceQuery.Style, "currency": t.BalanceQuery.Currency}
	}
	return view
}

// templateByKey finds the built-in preset written to supply_providers.vendor.
func (s *SupplyService) templateByKey(key string) *conf.SupplyProviderTemplate {
	for i := range s.templates.Templates {
		if s.templates.Templates[i].Key == key {
			return &s.templates.Templates[i]
		}
	}
	return nil
}

// balanceProbe queries the upstream balance endpoint declared by the
// provider's template, either for a saved provider (provider_id) or for
// draft credentials that are not persisted yet.
func (s *SupplyService) balanceProbe(c *gin.Context) {
	u, e := supplyUserID(c)
	var q struct {
		ProviderID string `json:"provider_id"`
		Vendor     string `json:"vendor"`
		BaseURL    string `json:"base_url"`
		APIKey     string `json:"api_key"`
	}
	if e == nil {
		e = c.ShouldBindJSON(&q)
	}
	if e != nil {
		supplyFail(c, e)
		return
	}
	vendor, baseURL, apiKey := strings.TrimSpace(q.Vendor), strings.TrimSpace(q.BaseURL), strings.TrimSpace(q.APIKey)
	if q.ProviderID != "" {
		p, pe := supplyID(q.ProviderID)
		if pe != nil {
			supplyFail(c, pe)
			return
		}
		provider, err := s.uc.ProviderForManagement(c.Request.Context(), u, p)
		if err != nil {
			supplyFail(c, err)
			return
		}
		vendor, baseURL, apiKey = provider.Vendor, provider.BaseURL, provider.APIKey
	}
	template := s.templateByKey(vendor)
	if template == nil || template.BalanceQuery == nil {
		supplyFail(c, apierr.New(apierr.ValidationFailed, "this provider template does not support balance queries"))
		return
	}
	probe, err := s.uc.ProviderBalanceProbeForCredentials(c.Request.Context(), u, template.BalanceQuery.Style, template.BalanceQuery.Path, template.BalanceQuery.Currency, baseURL, apiKey)
	if err != nil {
		supplyFail(c, err)
		return
	}
	c.Header("Cache-Control", "private, no-store")
	alternatives := make([]gin.H, 0, len(probe.Alternatives))
	for _, entry := range probe.Alternatives {
		alternatives = append(alternatives, gin.H{"currency": entry.Currency, "total": entry.Total})
	}
	supplySuccess(c, gin.H{"available": probe.Available, "currency": probe.Currency, "total": probe.Total, "alternatives": alternatives})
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

// manufacturers serves the manufacturer dictionary (key + logo) for
// console pickers and grouped catalog views.
func (s *SupplyService) manufacturers(c *gin.Context) {
	if _, e := supplyUserID(c); e != nil {
		supplyFail(c, e)
		return
	}
	views := make([]gin.H, 0, len(s.manufacturerCatalog.Manufacturers))
	for _, entry := range s.manufacturerCatalog.Manufacturers {
		views = append(views, gin.H{"key": entry.Key, "logo": entry.Logo})
	}
	supplySuccess(c, gin.H{"manufacturers": views})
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

// adjustProvider sets the recorded balance to the exact target reported by
// the upstream; the signed delta is computed atomically server-side.
func (s *SupplyService) adjustProvider(c *gin.Context) {
	u, e := supplyUserID(c)
	var q struct {
		ProviderID     string `json:"provider_id"`
		TargetBalance  string `json:"target_balance"`
		IdempotencyKey string `json:"idempotency_key"`
	}
	if e == nil {
		e = c.ShouldBindJSON(&q)
	}
	p, pe := supplyID(q.ProviderID)
	a, ae := money.ParseDecimal(q.TargetBalance)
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
	v, e := s.uc.AdjustProvider(c.Request.Context(), u, p, a, q.IdempotencyKey)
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
	supplySuccess(c, pageSupplyViews(c, views))
}
func (s *SupplyService) upsertModel(c *gin.Context) {
	u, e := supplyUserID(c)
	var q struct {
		ID                          string          `json:"id"`
		Slug                        string          `json:"slug"`
		DisplayName                 string          `json:"display_name"`
		Modalities                  []string        `json:"modalities"`
		ExposedProtocols            json.RawMessage `json:"exposed_protocols"`
		ContextWindow               int64           `json:"context_window"`
		EmployeeInputPrice          string          `json:"employee_input_price"`
		EmployeeOutputPrice         string          `json:"employee_output_price"`
		EmployeeCachedInputPrice    string          `json:"employee_cached_input_price"`
		EmployeeCacheWritePrice     json.RawMessage `json:"employee_cache_write_price"`
		EmployeeCacheWriteFlatPrice json.RawMessage `json:"employee_cache_write_flat_price"`
		EmployeeCacheWrite5mPrice   json.RawMessage `json:"employee_cache_write_5m_price"`
		EmployeeCacheWrite1hPrice   json.RawMessage `json:"employee_cache_write_1h_price"`
		EmployeeCacheWrite30mPrice  json.RawMessage `json:"employee_cache_write_30m_price"`
		EmployeeCacheWrite12hPrice  json.RawMessage `json:"employee_cache_write_12h_price"`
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
	ewp, ewpSet, ewpErr := parseOptionalSupplyPrice(q.EmployeeCacheWritePrice)
	if ewpErr != nil {
		supplyFail(c, ewpErr)
		return
	}
	eflat, eflatSet, eflatErr := parseOptionalSupplyPrice(q.EmployeeCacheWriteFlatPrice)
	if eflatErr != nil {
		supplyFail(c, eflatErr)
		return
	}
	ttl, ttlSet, ttlErr := parseSupplyTTLPrices(q.EmployeeCacheWrite5mPrice, q.EmployeeCacheWrite1hPrice, q.EmployeeCacheWrite30mPrice, q.EmployeeCacheWrite12hPrice)
	if ttlErr != nil {
		supplyFail(c, ttlErr)
		return
	}
	exposed, exposedSet, parseErr := parseExposedProtocols(q.ExposedProtocols)
	if parseErr != nil {
		supplyFail(c, parseErr)
		return
	}
	v, e := s.uc.UpsertModel(c.Request.Context(), u, biz.SupplyModel{ID: id, Slug: q.Slug, DisplayName: q.DisplayName, Modalities: q.Modalities, ExposedProtocols: exposed, ExposedProtocolsSet: exposedSet, ContextWindow: q.ContextWindow, EmployeeInputPrice: eip, EmployeeOutputPrice: eop, EmployeeCachedInputPrice: ecp, EmployeeCacheWritePrice: ewp, EmployeeCacheWritePriceSet: ewpSet, EmployeeCacheWriteFlatPrice: eflat, EmployeeCacheWriteFlatPriceSet: eflatSet, EmployeeCacheWrite5mPrice: ttl[0], EmployeeCacheWrite1hPrice: ttl[1], EmployeeCacheWrite30mPrice: ttl[2], EmployeeCacheWrite12hPrice: ttl[3], EmployeeCacheWrite5mPriceSet: ttlSet[0], EmployeeCacheWrite1hPriceSet: ttlSet[1], EmployeeCacheWrite30mPriceSet: ttlSet[2], EmployeeCacheWrite12hPriceSet: ttlSet[3], Manufacturer: q.Manufacturer})
	if e != nil {
		supplyFail(c, e)
		return
	}
	supplySuccess(c, supplyModelView(v))
}

func parseExposedProtocols(raw json.RawMessage) ([]string, bool, error) {
	if raw == nil {
		return nil, false, nil
	}
	var protocols []string
	if err := json.Unmarshal(raw, &protocols); err != nil {
		return nil, false, apierr.New(apierr.ValidationFailed, "exposed_protocols must be an array or null")
	}
	return protocols, true, nil
}

func parseOptionalSupplyPrice(raw json.RawMessage) (*money.Decimal, bool, error) {
	if raw == nil {
		return nil, false, nil
	}
	if string(raw) == "null" {
		return nil, true, nil
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, true, apierr.New(apierr.ValidationFailed, "cache write price must be a decimal string or null")
	}
	price, err := money.ParseDecimal(value)
	if err != nil || price.Sign() < 0 {
		return nil, true, apierr.New(apierr.ValidationFailed, "cache write price must be non-negative")
	}
	return &price, true, nil
}

func parseSupplyTTLPrices(raw ...json.RawMessage) ([4]*money.Decimal, [4]bool, error) {
	var prices [4]*money.Decimal
	var set [4]bool
	if len(raw) != 4 {
		return prices, set, apierr.New(apierr.ValidationFailed, "four TTL prices are required")
	}
	for i := range raw {
		var err error
		prices[i], set[i], err = parseOptionalSupplyPrice(raw[i])
		if err != nil {
			return prices, set, err
		}
	}
	return prices, set, nil
}

func parseSupplyCacheWriteContract(raw json.RawMessage) (string, bool, error) {
	if raw == nil {
		return "", false, nil
	}
	if string(raw) == "null" {
		return "", true, apierr.New(apierr.ValidationFailed, "unsupported cache write pricing contract")
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil || (value != "" && value != "flat_total_v1" && value != "ttl_split_v1") {
		return "", true, apierr.New(apierr.ValidationFailed, "unsupported cache write pricing contract")
	}
	return value, true, nil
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
	wp, wpSet, we := parseOptionalSupplyPrice(q.CacheWritePrice)
	flat, flatSet, fe := parseOptionalSupplyPrice(q.CacheWriteFlatPrice)
	ttl, ttlSet, ttlErr := parseSupplyTTLPrices(q.CacheWrite5mPrice, q.CacheWrite1hPrice, q.CacheWrite30mPrice, q.CacheWrite12hPrice)
	contract, contractSet, contractErr := parseSupplyCacheWriteContract(q.CacheWritePricingContract)
	for _, x := range []error{me, pe, ie, oe, ce, we, fe, ttlErr, contractErr} {
		if e == nil {
			e = x
		}
	}
	if e != nil {
		supplyFail(c, e)
		return
	}
	v, e := s.uc.UpsertOffer(c.Request.Context(), u, biz.SupplyOffer{ID: id, ModelID: m, ProviderID: p, UpstreamModel: q.UpstreamModel, InputPrice: ip, OutputPrice: op, CachedInputPrice: cp, CacheWritePrice: wp, CacheWritePriceSet: wpSet, CacheWriteFlatPrice: flat, CacheWriteFlatPriceSet: flatSet, CacheWritePricingContract: contract, CacheWritePricingContractSet: contractSet, CacheWrite5mPrice: ttl[0], CacheWrite1hPrice: ttl[1], CacheWrite30mPrice: ttl[2], CacheWrite12hPrice: ttl[3], CacheWrite5mPriceSet: ttlSet[0], CacheWrite1hPriceSet: ttlSet[1], CacheWrite30mPriceSet: ttlSet[2], CacheWrite12hPriceSet: ttlSet[3], Weight: q.Weight, MaxInputTokens: q.MaxInputTokens, MaxOutputTokens: q.MaxOutputTokens, MaxBillableInputTokens: q.MaxBillableInputTokens, Enabled: q.Enabled, Protocols: q.Protocols})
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

func (s *SupplyService) reserveV2(c *gin.Context) {
	var q struct {
		APIKeyID              int64    `json:"apikey_id"`
		RequestID             string   `json:"request_id"`
		Model                 string   `json:"model"`
		EntryProtocol         string   `json:"entry_protocol"`
		CandidateProtocols    []string `json:"candidate_protocols"`
		Stream                bool     `json:"stream"`
		ConversionContract    string   `json:"conversion_contract"`
		CacheWriteTTL         string   `json:"cache_write_ttl"`
		BudgetMode            string   `json:"budget_mode"`
		MaxOutputTokens       *int64   `json:"max_output_tokens"`
		InputBound            *int64   `json:"input_bound"`
		PreviousReservationID string   `json:"previous_reservation_id"`
		PreviousStatus        uint16   `json:"previous_status"`
		RequireAffinity       bool     `json:"require_affinity"`
	}
	if err := c.ShouldBindJSON(&q); err != nil {
		supplyInnerFail(c, apierr.New(apierr.ValidationFailed, "invalid request body"))
		return
	}
	v, err := s.uc.Reserve(c.Request.Context(), biz.SupplyReserveInput{ContractVersion: 2, APIKeyID: q.APIKeyID, RequestID: q.RequestID, Model: q.Model, Protocol: q.EntryProtocol, CandidateProtocols: q.CandidateProtocols, Stream: q.Stream, ConversionContract: q.ConversionContract, CacheWriteTTL: q.CacheWriteTTL, BudgetMode: q.BudgetMode, MaxOutputTokens: q.MaxOutputTokens, InputBound: q.InputBound, PreviousReservationID: q.PreviousReservationID, PreviousStatus: q.PreviousStatus, RequireAffinity: q.RequireAffinity})
	if err != nil {
		supplyInnerFail(c, err)
		return
	}
	supplySuccess(c, gin.H{"contract_version": v.ContractVersion, "entry_protocol": v.EntryProtocol, "upstream_protocol": v.UpstreamProtocol, "stream": v.Stream, "conversion_contract": v.ConversionContract, "budget_mode": v.BudgetMode, "reservation_id": v.ReservationID, "provider_id": strconv.FormatInt(v.ProviderID, 10), "offer_id": strconv.FormatInt(v.OfferID, 10), "attempt": v.Attempt, "affinity_version": v.AffinityVersion, "replayed": v.Replayed, "protocol": v.Protocol, "base_url": v.BaseURL, "api_key": v.APIKey, "upstream_model": v.UpstreamModel, "max_input_tokens": v.MaxInputTokens, "max_output_tokens": v.MaxOutputTokens})
}

func (s *SupplyService) settle(c *gin.Context) {
	var q struct {
		ReservationID       string          `json:"reservation_id"`
		RequestID           string          `json:"request_id"`
		Outcome             string          `json:"outcome"`
		InputTokens         int             `json:"input_tokens"`
		OutputTokens        int             `json:"output_tokens"`
		CachedInputTokens   int             `json:"cached_input_tokens"`
		ReasoningTokens     int             `json:"reasoning_tokens"`
		CacheWrite5mTokens  int             `json:"cache_write_5m_tokens"`
		CacheWrite1hTokens  int             `json:"cache_write_1h_tokens"`
		CacheWriteTokens    int             `json:"cache_write_tokens"`
		CacheWrite30mTokens int             `json:"cache_write_30m_tokens"`
		CacheWrite12hTokens int             `json:"cache_write_12h_tokens"`
		ProviderUsage       json.RawMessage `json:"provider_usage"`
	}
	if e := c.ShouldBindJSON(&q); e != nil {
		supplyInnerFail(c, apierr.New(apierr.ValidationFailed, "invalid request body"))
		return
	}
	e := s.uc.Settle(c.Request.Context(), biz.SupplySettleInput{ReservationID: q.ReservationID, RequestID: q.RequestID, InputTokens: int64(q.InputTokens), OutputTokens: int64(q.OutputTokens), CachedInputTokens: int64(q.CachedInputTokens), ReasoningTokens: int64(q.ReasoningTokens), CacheWrite5mTokens: int64(q.CacheWrite5mTokens), CacheWrite1hTokens: int64(q.CacheWrite1hTokens), CacheWriteTokens: int64(q.CacheWriteTokens), CacheWrite30mTokens: int64(q.CacheWrite30mTokens), CacheWrite12hTokens: int64(q.CacheWrite12hTokens), ProviderUsage: q.ProviderUsage, Outcome: q.Outcome})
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
