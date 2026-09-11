package biz

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/outboundurl"
)

var supplySlugPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)
var logicalModelPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,299}$`)
var SupplyProtocols = []string{"openai_chat_completions", "openai_responses", "openai_embeddings", "anthropic_messages", "gemini_generate_content"}

func validateSupplyProvider(in *SupplyProvider) error {
	in.Slug = strings.TrimSpace(in.Slug)
	if !supplySlugPattern.MatchString(in.Slug) {
		return apierr.New(apierr.ValidationFailed, "provider slug must be a stable lowercase identifier")
	}
	if len(in.Protocols) == 0 {
		return apierr.New(apierr.ValidationFailed, "at least one provider protocol is required")
	}
	return validateSupplyProtocols(in.Protocols)
}
func validateSupplyProtocols(protocols []string) error {
	seen := map[string]bool{}
	for _, p := range protocols {
		valid := false
		for _, supported := range SupplyProtocols {
			if p == supported {
				valid = true
			}
		}
		if !valid || seen[p] {
			return apierr.New(apierr.ValidationFailed, "unsupported or duplicate protocol")
		}
		seen[p] = true
	}
	return nil
}
func validateSupplyOffer(in *SupplyOffer) error {
	if len(in.Protocols) == 0 {
		return apierr.New(apierr.ValidationFailed, "model protocols are required")
	}
	if err := validateSupplyProtocols(in.Protocols); err != nil {
		return err
	}
	if in.Weight < 0 {
		return apierr.New(apierr.ValidationFailed, "weight must be non-negative")
	}
	return nil
}

type SupplyCatalogModel struct {
	ID               string          `json:"id"`
	Name             string          `json:"name"`
	Protocols        []string        `json:"protocols"`
	ContextWindow    *int64          `json:"context_window"`
	InputPrice       *string         `json:"input_price"`
	OutputPrice      *string         `json:"output_price"`
	CachedInputPrice *string         `json:"cached_input_price"`
	RawPricing       json.RawMessage `json:"raw_pricing"`
}

type SupplyCatalogRepo interface {
	ProviderCredentials(context.Context, int64) (*SupplyProvider, error)
	ImportModels(context.Context, int64, []SupplyOffer) ([]SupplyModel, error)
}

func (uc *SupplyUsecase) ProviderCatalog(ctx context.Context, userID, providerID int64) ([]SupplyCatalogModel, error) {
	if err := uc.authorizeManagement(ctx, userID); err != nil {
		return nil, err
	}
	repo, ok := uc.repo.(SupplyCatalogRepo)
	if !ok {
		return nil, fmt.Errorf("supply catalog repository unavailable")
	}
	provider, err := repo.ProviderCredentials(ctx, providerID)
	if err != nil {
		return nil, err
	}
	openAIBaseURL := strings.TrimSpace(provider.BaseURLs["openai"])
	if openAIBaseURL == "" {
		return nil, apierr.New(apierr.ValidationFailed, "provider does not configure an OpenAI base URL for the model catalog")
	}
	if err = ValidateProviderUpstreamBaseURL(openAIBaseURL, uc.allowedHosts); err != nil {
		return nil, err
	}
	base := strings.TrimRight(openAIBaseURL, "/")
	if !strings.HasSuffix(base, "/v1") {
		base += "/v1"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/models", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+provider.APIKey)
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.DialContext = outboundurl.PublicDialContext
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(req)
	if err != nil {
		return nil, apierr.New(apierr.ValidationFailed, "provider catalog request failed")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, apierr.New(apierr.ValidationFailed, fmt.Sprintf("provider catalog returned HTTP %d", response.StatusCode))
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, 4*1024*1024+1))
	if err != nil || len(raw) > 4*1024*1024 {
		return nil, apierr.New(apierr.ValidationFailed, "provider catalog response exceeds limit")
	}
	return ParseSupplyCatalog(raw, []string{"openai_chat_completions", "openai_responses", "openai_embeddings"})
}

// ParseSupplyCatalog reads the public /v1/models contract. Unknown prices remain
// null, including tiered and time-dependent prices that require manual review.
func ParseSupplyCatalog(raw []byte, providerProtocols []string) ([]SupplyCatalogModel, error) {
	var envelope struct {
		Object string `json:"object"`
		Data   []struct {
			ID              string                     `json:"id"`
			Name            string                     `json:"name"`
			Capabilities    map[string]bool            `json:"capabilities"`
			ContextWindow   *int64                     `json:"context_window"`
			PricingHeadline map[string]json.RawMessage `json:"pricing_headline"`
			PriceItems      json.RawMessage            `json:"price_items"`
			TimeRangePrices json.RawMessage            `json:"time_range_prices"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil || envelope.Object != "list" || envelope.Data == nil {
		return nil, apierr.New(apierr.ValidationFailed, "invalid provider model catalog")
	}
	if len(envelope.Data) > 2000 {
		return nil, apierr.New(apierr.ValidationFailed, "too many catalog models")
	}
	mapping := map[string]string{"chat_completions": "openai_chat_completions", "responses": "openai_responses", "embeddings": "openai_embeddings", "anthropic_messages": "anthropic_messages", "gemini_generate_content": "gemini_generate_content"}
	out := make([]SupplyCatalogModel, 0, len(envelope.Data))
	seen := map[string]bool{}
	for _, m := range envelope.Data {
		if strings.TrimSpace(m.ID) == "" || len(m.ID) > 200 || seen[m.ID] {
			return nil, apierr.New(apierr.ValidationFailed, "invalid or duplicate catalog model id")
		}
		seen[m.ID] = true
		item := SupplyCatalogModel{ID: m.ID, Name: m.Name, ContextWindow: m.ContextWindow, Protocols: []string{}}
		if item.Name == "" {
			item.Name = item.ID
		}
		for _, protocol := range providerProtocols {
			for capability, p := range mapping {
				if p == protocol && m.Capabilities[capability] {
					item.Protocols = append(item.Protocols, protocol)
				}
			}
		}
		item.RawPricing, _ = json.Marshal(map[string]any{"pricing_headline": m.PricingHeadline, "price_items": m.PriceItems, "time_range_prices": m.TimeRangePrices})
		if len(m.TimeRangePrices) == 0 || string(m.TimeRangePrices) == "null" || string(m.TimeRangePrices) == "[]" {
			price := func(key string) *string {
				value := m.PricingHeadline[key]
				if len(value) == 0 || string(value) == "null" {
					return nil
				}
				var text string
				if json.Unmarshal(value, &text) != nil {
					text = string(value)
				}
				d, e := money.ParseDecimal(text)
				if e != nil || d.Sign() < 0 {
					return nil
				}
				text = d.String()
				return &text
			}
			item.InputPrice = price("input_usd_per_1m")
			item.OutputPrice = price("output_usd_per_1m")
			item.CachedInputPrice = price("cached_input_usd_per_1m")
		}
		out = append(out, item)
	}
	return out, nil
}

func (uc *SupplyUsecase) ImportModels(ctx context.Context, userID, providerID int64, offers []SupplyOffer) ([]SupplyModel, error) {
	if err := uc.authorizeManagement(ctx, userID); err != nil {
		return nil, err
	}
	if len(offers) == 0 || len(offers) > 200 {
		return nil, apierr.New(apierr.ValidationFailed, "select between 1 and 200 models")
	}
	seen := map[int64]bool{}
	for i := range offers {
		o := &offers[i]
		o.ProviderID = providerID
		o.UpstreamModel = strings.TrimSpace(o.UpstreamModel)
		if o.ModelID <= 0 || o.UpstreamModel == "" || len(o.UpstreamModel) > 200 || seen[o.ModelID] || o.InputPrice.Sign() < 0 || o.OutputPrice.Sign() < 0 || o.CachedInputPrice.Sign() < 0 || o.MaxInputTokens <= 0 || o.MaxOutputTokens <= 0 {
			return nil, apierr.New(apierr.ValidationFailed, "invalid or duplicate model binding")
		}
		seen[o.ModelID] = true
		if err := validateSupplyOffer(o); err != nil {
			return nil, err
		}
	}
	repo, ok := uc.repo.(SupplyCatalogRepo)
	if !ok {
		return nil, fmt.Errorf("supply import repository unavailable")
	}
	models, err := repo.ImportModels(ctx, providerID, offers)
	if err == nil && uc.refresher != nil {
		err = uc.refresher.RefreshPlatform(ctx)
	}
	return models, err
}

// UpdateEmployeePrices changes only the logical model tariff. Procurement quotes and
// already admitted reservations are immutable through this operation.
func (uc *SupplyUsecase) UpdateEmployeePrices(ctx context.Context, userID, modelID int64, input, output, cached money.Decimal) error {
	if err := uc.authorizeManagement(ctx, userID); err != nil {
		return err
	}
	if input.Sign() < 0 || output.Sign() < 0 || cached.Sign() < 0 {
		return apierr.New(apierr.ValidationFailed, "employee prices must be non-negative")
	}
	repo, ok := uc.repo.(interface {
		UpdateEmployeePrices(context.Context, int64, money.Decimal, money.Decimal, money.Decimal) error
	})
	if !ok {
		return fmt.Errorf("employee price repository unavailable")
	}
	return repo.UpdateEmployeePrices(ctx, modelID, input, output, cached)
}

type SupplyKeyModel struct {
	ID        string   `json:"id"`
	Protocols []string `json:"protocols"`
}

func (uc *SupplyUsecase) KeyModels(ctx context.Context, userID, keyID int64) ([]SupplyKeyModel, error) {
	identity, err := uc.identities.Resolve(ctx, userID)
	if err != nil {
		return nil, err
	}
	if identity == nil {
		return nil, apierr.New(apierr.PermissionDenied, "not a platform member")
	}
	repo, ok := uc.repo.(interface {
		KeyModels(context.Context, int64, int64) ([]SupplyKeyModel, error)
	})
	if !ok {
		return nil, fmt.Errorf("key model repository unavailable")
	}
	return repo.KeyModels(ctx, keyID, userID)
}
