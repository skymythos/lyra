package service

import (
	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
	"github.com/gin-gonic/gin"
	"strconv"
)

type supplyOfferRequest struct {
	ID               string   `json:"id"`
	ModelID          string   `json:"model_id"`
	ProviderID       string   `json:"provider_id"`
	UpstreamModel    string   `json:"upstream_model"`
	Protocols        []string `json:"protocols"`
	InputPrice       string   `json:"input_price"`
	OutputPrice      string   `json:"output_price"`
	CachedInputPrice string   `json:"cached_input_price"`
	Weight           int      `json:"weight"`
	MaxInputTokens   int64    `json:"max_input_tokens"`
	MaxOutputTokens  int64    `json:"max_output_tokens"`
	Enabled          bool     `json:"enabled"`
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
func (s *SupplyService) importModels(c *gin.Context) {
	u, e := supplyUserID(c)
	var q struct {
		ProviderID string               `json:"provider_id"`
		Models     []supplyOfferRequest `json:"models"`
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
	offers := make([]biz.SupplyOffer, 0, len(q.Models))
	for _, m := range q.Models {
		ip, ie := money.ParseDecimal(m.InputPrice)
		op, oe := money.ParseDecimal(m.OutputPrice)
		cp, ce := money.ParseDecimal(m.CachedInputPrice)
		for _, err := range []error{ie, oe, ce} {
			if err != nil {
				supplyFail(c, apierr.New(apierr.ValidationFailed, "explicit valid procurement prices are required"))
				return
			}
		}
		modelID, err := supplyID(m.ModelID)
		if err != nil {
			supplyFail(c, apierr.New(apierr.ValidationFailed, "logical model_id is required"))
			return
		}
		offers = append(offers, biz.SupplyOffer{ModelID: modelID, UpstreamModel: m.UpstreamModel, Protocols: m.Protocols, InputPrice: ip, OutputPrice: op, CachedInputPrice: cp, Weight: m.Weight, MaxInputTokens: m.MaxInputTokens, MaxOutputTokens: m.MaxOutputTokens, Enabled: m.Enabled})
	}
	models, e := s.uc.ImportModels(c.Request.Context(), u, p, offers)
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
	supplySuccess(c, gin.H{"items": items})
}

func catalogModelView(model biz.SupplyModel, enabled map[int64]bool) gin.H {
	protocols := []string{}
	providers := []gin.H{}
	active := false
	var maxInputTokens, maxOutputTokens int64
	for _, offer := range model.Offers {
		providers = append(providers, gin.H{"id": strconv.FormatInt(offer.ProviderID, 10), "name": offer.ProviderName, "enabled": offer.Enabled && enabled[offer.ProviderID]})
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

func (s *SupplyService) employeePrices(c *gin.Context) {
	u, e := supplyUserID(c)
	var q struct {
		ModelID                  string `json:"model_id"`
		EmployeeInputPrice       string `json:"employee_input_price"`
		EmployeeOutputPrice      string `json:"employee_output_price"`
		EmployeeCachedInputPrice string `json:"employee_cached_input_price"`
	}
	if e == nil {
		e = c.ShouldBindJSON(&q)
	}
	id, ie := supplyID(q.ModelID)
	ip, op, cp, pe := parseEmployeePrices(q.EmployeeInputPrice, q.EmployeeOutputPrice, q.EmployeeCachedInputPrice)
	for _, err := range []error{ie, pe} {
		if e == nil {
			e = err
		}
	}
	if e != nil {
		supplyFail(c, e)
		return
	}
	if e = s.uc.UpdateEmployeePrices(c.Request.Context(), u, id, *ip, *op, *cp); e != nil {
		supplyFail(c, e)
		return
	}
	supplySuccess(c, gin.H{"updated": true})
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
