package service

import (
	"encoding/json"
	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
	"github.com/gin-gonic/gin"
	"strconv"
	"strings"
)

type supplyOfferRequest struct {
	ID                        string          `json:"id"`
	ModelID                   string          `json:"model_id"`
	ProviderID                string          `json:"provider_id"`
	UpstreamModel             string          `json:"upstream_model"`
	InputPrice                string          `json:"input_price"`
	OutputPrice               string          `json:"output_price"`
	CachedInputPrice          string          `json:"cached_input_price"`
	CacheWritePrice           json.RawMessage `json:"cache_write_price"`
	CacheWriteFlatPrice       json.RawMessage `json:"cache_write_flat_price"`
	CacheWritePricingContract json.RawMessage `json:"cache_write_pricing_contract"`
	CacheWrite5mPrice         json.RawMessage `json:"cache_write_5m_price"`
	CacheWrite1hPrice         json.RawMessage `json:"cache_write_1h_price"`
	CacheWrite30mPrice        json.RawMessage `json:"cache_write_30m_price"`
	CacheWrite12hPrice        json.RawMessage `json:"cache_write_12h_price"`
	Weight                    int             `json:"weight"`
	MaxInputTokens            int64           `json:"max_input_tokens"`
	MaxOutputTokens           int64           `json:"max_output_tokens"`
	MaxBillableInputTokens    *int64          `json:"max_billable_input_tokens"`
	Enabled                   bool            `json:"enabled"`
	// Optional operator-narrowed protocol subset. The usecase intersects it
	// with the full set derived from the provider's base URLs; empty means
	// "serve every protocol the configured endpoints support".
	Protocols []string `json:"protocols"`
}

type supplyImportModelRequest struct {
	supplyOfferRequest
	FromCatalog                 bool            `json:"from_catalog"`
	UnverifiedProtocols         []string        `json:"unverified_protocols"`
	ModelSlug                   string          `json:"model_slug"`
	ModelDisplayName            string          `json:"model_display_name"`
	ModelModalities             []string        `json:"model_modalities"`
	EmployeeInputPrice          json.RawMessage `json:"employee_input_price"`
	EmployeeOutputPrice         json.RawMessage `json:"employee_output_price"`
	EmployeeCachedInputPrice    json.RawMessage `json:"employee_cached_input_price"`
	EmployeeCacheWritePrice     json.RawMessage `json:"employee_cache_write_price"`
	EmployeeCacheWriteFlatPrice json.RawMessage `json:"employee_cache_write_flat_price"`
	EmployeeCacheWrite5mPrice   json.RawMessage `json:"employee_cache_write_5m_price"`
	EmployeeCacheWrite1hPrice   json.RawMessage `json:"employee_cache_write_1h_price"`
	EmployeeCacheWrite30mPrice  json.RawMessage `json:"employee_cache_write_30m_price"`
	EmployeeCacheWrite12hPrice  json.RawMessage `json:"employee_cache_write_12h_price"`
}

func parseImportEmployeePrice(raw json.RawMessage) (*money.Decimal, error) {
	if raw == nil {
		return nil, nil
	}
	if string(raw) == "null" {
		return nil, apierr.New(apierr.ValidationFailed, "employee price cannot be null")
	}
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return nil, apierr.New(apierr.ValidationFailed, "employee price must be a decimal string")
	}
	price, err := money.ParseDecimal(text)
	if err != nil || price.Sign() < 0 {
		return nil, apierr.New(apierr.ValidationFailed, "employee price must be non-negative")
	}
	return &price, nil
}

func parseEmployeePrices(input, output, cached string) (*money.Decimal, *money.Decimal, *money.Decimal, error) {
	a, e := money.ParseDecimal(input)
	if e != nil {
		return nil, nil, nil, apierr.New(apierr.ValidationFailed, "employee input price is required")
	}
	b, e := money.ParseDecimal(output)
	if e != nil {
		return nil, nil, nil, apierr.New(apierr.ValidationFailed, "employee output price is required")
	}
	c, e := money.ParseDecimal(cached)
	if e != nil {
		return nil, nil, nil, apierr.New(apierr.ValidationFailed, "employee cached input price is required")
	}
	return &a, &b, &c, nil
}
func (s *SupplyService) providerCatalog(c *gin.Context) {
	u, e := supplyUserID(c)
	var q struct {
		ProviderID string `json:"provider_id"`
	}
	if e == nil {
		e = c.ShouldBindJSON(&q)
	}
	p, pe := supplyID(q.ProviderID)
	for _, err := range []error{pe} {
		if e == nil {
			e = err
		}
	}
	if e != nil {
		supplyFail(c, e)
		return
	}
	models, e := s.uc.ProviderCatalog(c.Request.Context(), u, p)
	if e != nil {
		supplyFail(c, e)
		return
	}
	c.Header("Cache-Control", "private, no-store")
	supplySuccess(c, gin.H{"models": models})
}

// catalogPreview fetches the upstream model catalog from credentials that are
// not persisted yet, so the console can list models before creating a provider.
func (s *SupplyService) catalogPreview(c *gin.Context) {
	u, e := supplyUserID(c)
	var q struct {
		BaseURL  string            `json:"base_url"`
		BaseURLs map[string]string `json:"base_urls"`
		APIKey   string            `json:"api_key"`
	}
	if e == nil {
		e = c.ShouldBindJSON(&q)
	}
	if e != nil {
		supplyFail(c, e)
		return
	}
	baseURLs := q.BaseURLs
	if len(baseURLs) == 0 && strings.TrimSpace(q.BaseURL) != "" {
		// Legacy single-URL callers send the OpenAI family base only.
		baseURLs = map[string]string{"openai": q.BaseURL}
	}
	models, e := s.uc.ProviderCatalogPreview(c.Request.Context(), u, baseURLs, q.APIKey)
	if e != nil {
		supplyFail(c, e)
		return
	}
	c.Header("Cache-Control", "private, no-store")
	supplySuccess(c, gin.H{"models": models})
}
func (s *SupplyService) importModels(c *gin.Context) {
	u, e := supplyUserID(c)
	var q struct {
		ProviderID string                     `json:"provider_id"`
		Models     []supplyImportModelRequest `json:"models"`
	}
	if e == nil {
		e = c.ShouldBindJSON(&q)
	}
	p, pe := supplyID(q.ProviderID)
	for _, err := range []error{pe} {
		if e == nil {
			e = err
		}
	}
	if e != nil {
		supplyFail(c, e)
		return
	}
	entries, e := parseSupplyImportEntries(q.Models)
	if e != nil {
		supplyFail(c, e)
		return
	}
	models, e := s.uc.ImportModels(c.Request.Context(), u, p, entries)
	if e != nil {
		supplyFail(c, e)
		return
	}
	views := make([]gin.H, 0, len(models))
	for i := range models {
		views = append(views, supplyModelView(&models[i]))
	}
	supplySuccess(c, gin.H{"items": views})
}

func parseSupplyImportEntries(models []supplyImportModelRequest) ([]biz.SupplyImportEntry, error) {
	entries := make([]biz.SupplyImportEntry, 0, len(models))
	for _, m := range models {
		ip, ie := money.ParseDecimal(m.InputPrice)
		op, oe := money.ParseDecimal(m.OutputPrice)
		cp, ce := money.ParseDecimal(m.CachedInputPrice)
		for _, err := range []error{ie, oe, ce} {
			if err != nil {
				return nil, apierr.New(apierr.ValidationFailed, "explicit valid procurement prices are required")
			}
		}
		wp, wpSet, err := parseOptionalSupplyPrice(m.CacheWritePrice)
		if err != nil {
			return nil, err
		}
		eip, err := parseImportEmployeePrice(m.EmployeeInputPrice)
		if err != nil {
			return nil, err
		}
		eop, err := parseImportEmployeePrice(m.EmployeeOutputPrice)
		if err != nil {
			return nil, err
		}
		ecp, err := parseImportEmployeePrice(m.EmployeeCachedInputPrice)
		if err != nil {
			return nil, err
		}
		ewp, ewpSet, err := parseOptionalSupplyPrice(m.EmployeeCacheWritePrice)
		if err != nil {
			return nil, err
		}
		flat, flatSet, err := parseOptionalSupplyPrice(m.CacheWriteFlatPrice)
		if err != nil {
			return nil, err
		}
		flatContract, flatContractSet, err := parseSupplyCacheWriteContract(m.CacheWritePricingContract)
		if err != nil {
			return nil, err
		}
		ttl, ttlSet, err := parseSupplyTTLPrices(m.CacheWrite5mPrice, m.CacheWrite1hPrice, m.CacheWrite30mPrice, m.CacheWrite12hPrice)
		if err != nil {
			return nil, err
		}
		retailTTL, retailTTLSet, err := parseSupplyTTLPrices(m.EmployeeCacheWrite5mPrice, m.EmployeeCacheWrite1hPrice, m.EmployeeCacheWrite30mPrice, m.EmployeeCacheWrite12hPrice)
		if err != nil {
			return nil, err
		}
		eflat, eflatSet, err := parseOptionalSupplyPrice(m.EmployeeCacheWriteFlatPrice)
		if err != nil {
			return nil, err
		}
		var modelID int64
		if m.ModelID != "" {
			modelID, err = supplyID(m.ModelID)
			if err != nil {
				return nil, apierr.New(apierr.ValidationFailed, "logical model_id is required")
			}
		}
		entries = append(entries, biz.SupplyImportEntry{
			SupplyOffer:         biz.SupplyOffer{ModelID: modelID, UpstreamModel: m.UpstreamModel, InputPrice: ip, OutputPrice: op, CachedInputPrice: cp, CacheWritePrice: wp, CacheWritePriceSet: wpSet, CacheWriteFlatPrice: flat, CacheWriteFlatPriceSet: flatSet, CacheWritePricingContract: flatContract, CacheWritePricingContractSet: flatContractSet, CacheWrite5mPrice: ttl[0], CacheWrite1hPrice: ttl[1], CacheWrite30mPrice: ttl[2], CacheWrite12hPrice: ttl[3], CacheWrite5mPriceSet: ttlSet[0], CacheWrite1hPriceSet: ttlSet[1], CacheWrite30mPriceSet: ttlSet[2], CacheWrite12hPriceSet: ttlSet[3], Weight: m.Weight, MaxInputTokens: m.MaxInputTokens, MaxOutputTokens: m.MaxOutputTokens, MaxBillableInputTokens: m.MaxBillableInputTokens, Enabled: m.Enabled, Protocols: m.Protocols},
			FromCatalog:         m.FromCatalog,
			UnverifiedProtocols: m.UnverifiedProtocols,
			ModelSlug:           m.ModelSlug,
			ModelDisplayName:    m.ModelDisplayName,
			ModelModalities:     m.ModelModalities,
			EmployeeInputPrice:  eip, EmployeeOutputPrice: eop, EmployeeCachedInputPrice: ecp,
			EmployeeCacheWritePrice: ewp, EmployeeCacheWritePriceSet: ewpSet,
			EmployeeCacheWriteFlatPrice: eflat, EmployeeCacheWriteFlatPriceSet: eflatSet,
			EmployeeCacheWrite5mPrice: retailTTL[0], EmployeeCacheWrite1hPrice: retailTTL[1], EmployeeCacheWrite30mPrice: retailTTL[2], EmployeeCacheWrite12hPrice: retailTTL[3],
			EmployeeCacheWrite5mPriceSet: retailTTLSet[0], EmployeeCacheWrite1hPriceSet: retailTTLSet[1], EmployeeCacheWrite30mPriceSet: retailTTLSet[2], EmployeeCacheWrite12hPriceSet: retailTTLSet[3],
		})
	}
	return entries, nil
}
func (s *SupplyService) globalModels(c *gin.Context) {
	u, e := supplyUserID(c)
	if e != nil {
		supplyFail(c, e)
		return
	}
	catalog, e := s.uc.ListCatalogModels(c.Request.Context(), u)
	if e != nil {
		supplyFail(c, e)
		return
	}
	items := []gin.H{}
	for _, m := range catalog.Models {
		items = append(items, catalogModelView(m, catalog.ProviderEnabled))
	}
	c.Header("Cache-Control", "private, no-store")
	supplySuccess(c, pageSupplyViews(c, items))
}

func catalogModelView(model biz.SupplyModel, enabled map[int64]bool) gin.H {
	protocols := []string{}
	providers := []gin.H{}
	active := false
	var maxInputTokens, maxOutputTokens int64
	for _, offer := range model.Offers {
		provider := gin.H{"id": strconv.FormatInt(offer.ProviderID, 10), "name": offer.ProviderName, "enabled": offer.Enabled && enabled[offer.ProviderID]}
		if offer.Enabled && enabled[offer.ProviderID] {
			provider["protocols"] = append([]string{}, offer.Protocols...)
		}
		providers = append(providers, provider)
		if offer.Enabled && enabled[offer.ProviderID] && offer.Weight > 0 {
			active = true
			protocols = appendUniqueStrings(protocols, offer.Protocols...)
			if maxInputTokens == 0 || offer.MaxInputTokens < maxInputTokens {
				maxInputTokens = offer.MaxInputTokens
			}
			if maxOutputTokens == 0 || offer.MaxOutputTokens < maxOutputTokens {
				maxOutputTokens = offer.MaxOutputTokens
			}
		}
	}
	return gin.H{
		"id":                          model.Slug,
		"model_id":                    strconv.FormatInt(model.ID, 10),
		"display_name":                model.DisplayName,
		"modalities":                  model.Modalities,
		"context_window":              model.ContextWindow,
		"manufacturer":                model.Manufacturer,
		"manufacturer_source":         model.ManufacturerSource,
		"protocols":                   protocols,
		"providers":                   providers,
		"provider_count":              len(providers),
		"employee_input_price":        supplyPriceString(model.EmployeeInputPrice),
		"employee_output_price":       supplyPriceString(model.EmployeeOutputPrice),
		"employee_cached_input_price": supplyPriceString(model.EmployeeCachedInputPrice),
		"enabled":                     active,
		"max_input_tokens":            maxInputTokens,
		"max_output_tokens":           maxOutputTokens,
	}
}

func appendUniqueStrings(values []string, additions ...string) []string {
	for _, addition := range additions {
		found := false
		for _, value := range values {
			if value == addition {
				found = true
				break
			}
		}
		if !found {
			values = append(values, addition)
		}
	}
	return values
}

func supplyPriceString(value *money.Decimal) any {
	if value == nil {
		return nil
	}
	return value.String()
}

func (s *SupplyService) keyModels(c *gin.Context) {
	user, err := supplyUserID(c)
	key, ke := idcodec.Decode(idcodec.PrefixAPIKey, c.Query("key_id"))
	for _, e := range []error{ke} {
		if err == nil {
			err = e
		}
	}
	if err != nil {
		supplyFail(c, apierr.New(apierr.ValidationFailed, "invalid key reference"))
		return
	}
	items, err := s.uc.KeyModels(c.Request.Context(), user, key)
	if err != nil {
		supplyFail(c, err)
		return
	}
	c.Header("Cache-Control", "private, no-store")
	supplySuccess(c, gin.H{"items": items})
}
