package biz

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
)

var supplySlugPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)

// Model slugs additionally allow dots and underscores because versioned
// upstream names (glm-5.1, gpt_4o) flow straight into slugs; input is
// lowercased first so the stored identifier stays canonical.
var supplyModelSlugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
var supplyVendorPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
var logicalModelPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,299}$`)
var SupplyProtocols = []string{"openai_chat_completions", "openai_responses", "openai_embeddings", "anthropic_messages", "gemini_generate_content"}

func validateSupplyProvider(in *SupplyProvider) error {
	in.Slug = strings.TrimSpace(in.Slug)
	if !supplySlugPattern.MatchString(in.Slug) {
		return apierr.New(apierr.ValidationFailed, "provider slug must be a stable lowercase identifier")
	}
	if !supplyVendorPattern.MatchString(in.Vendor) {
		return apierr.New(apierr.ValidationFailed, "provider vendor must be lowercase letters, digits and dashes, up to 64 chars")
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
	// Manufacturer is the inferred original creator so the import drawer can
	// badge every row before the operator confirms.
	Manufacturer       string `json:"manufacturer"`
	ManufacturerSource string `json:"manufacturer_source"`
}

type SupplyCatalogRepo interface {
	ProviderCredentials(context.Context, int64) (*SupplyProvider, error)
	ImportModels(context.Context, int64, []SupplyImportEntry) ([]SupplyModel, error)
}

// SupplyImportEntry is one batch import entry. It binds an upstream model to
// an existing logical model via ModelID, or to a new one referenced by
// ModelSlug: the import transaction reuses the same-slug logical model or
// creates it with employee prices defaulting to the procurement prices.
type SupplyImportEntry struct {
	SupplyOffer
	ModelSlug        string
	ModelDisplayName string
	// Manufacturer is inferred from the slug and upstream model name; the
	// repository applies it to newly created models and refreshes
	// non-manual values on re-import.
	Manufacturer       string
	ManufacturerSource string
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
	return uc.fetchOpenAIModelCatalog(ctx, openAIBaseURL, provider.APIKey)
}

// ProviderCatalogPreview fetches the upstream model catalog from credentials that
// are not persisted yet, so the console can list models before creating a provider.
func (uc *SupplyUsecase) ProviderCatalogPreview(ctx context.Context, userID int64, baseURL, apiKey string) ([]SupplyCatalogModel, error) {
	if err := uc.authorizeManagement(ctx, userID); err != nil {
		return nil, err
	}
	if strings.TrimSpace(baseURL) == "" {
		return nil, apierr.New(apierr.ValidationFailed, "an OpenAI base URL is required to fetch the model catalog")
	}
	return uc.fetchOpenAIModelCatalog(ctx, baseURL, apiKey)
}

func (uc *SupplyUsecase) fetchOpenAIModelCatalog(ctx context.Context, baseURL, apiKey string) ([]SupplyCatalogModel, error) {
	if err := ValidateProviderUpstreamBaseURL(baseURL); err != nil {
		return nil, err
	}
	base := supplyOpenAICatalogBase(baseURL)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/models", nil)
	if err != nil {
		return nil, err
	}
	if key := strings.TrimSpace(apiKey); key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(req)
	if err != nil {
		return nil, apierr.New(apierr.ValidationFailed, "provider catalog request failed")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		message := fmt.Sprintf("provider catalog returned HTTP %d", response.StatusCode)
		if snippet := upstreamErrorSnippet(response.Body); snippet != "" {
			message += ": " + snippet
		}
		return nil, apierr.New(apierr.ValidationFailed, message)
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, 4*1024*1024+1))
	if err != nil || len(raw) > 4*1024*1024 {
		return nil, apierr.New(apierr.ValidationFailed, "provider catalog response exceeds limit")
	}
	models, err := ParseSupplyCatalog(raw, []string{"openai_chat_completions", "openai_responses", "openai_embeddings"})
	if err != nil {
		return nil, err
	}
	for i := range models {
		models[i].Manufacturer, models[i].ManufacturerSource = uc.InferManufacturer(models[i].ID, models[i].ID)
	}
	return models, nil
}

var supplyVersionSegmentPattern = regexp.MustCompile(`^v\d`)

// supplyOpenAICatalogBase appends /v1 to the upstream base URL only when its
// path does not already end with a version segment. Base URLs like
// https://open.bigmodel.cn/api/paas/v4 or .../coding/v1 stay untouched;
// a bare host such as https://api.openai.com becomes .../v1.
func supplyOpenAICatalogBase(baseURL string) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	path := base
	if parsed, err := url.Parse(base); err == nil {
		path = parsed.Path
	}
	last := path
	if idx := strings.LastIndex(path, "/"); idx >= 0 {
		last = path[idx+1:]
	}
	if !supplyVersionSegmentPattern.MatchString(last) {
		base += "/v1"
	}
	return base
}

// upstreamErrorSnippet extracts a short human-readable reason from an upstream
// error body so operators can tell an invalid key apart from a missing model.
func upstreamErrorSnippet(body io.Reader) string {
	raw, err := io.ReadAll(io.LimitReader(body, 8*1024))
	if err != nil {
		return ""
	}
	var envelope struct {
		Message string `json:"message"`
		Error   struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	snippet := ""
	if json.Unmarshal(raw, &envelope) == nil {
		snippet = envelope.Error.Message
		if snippet == "" {
			snippet = envelope.Message
		}
	}
	if snippet == "" {
		snippet = strings.TrimSpace(string(raw))
	}
	if len(snippet) > 200 {
		snippet = snippet[:200]
	}
	return snippet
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
		item.Protocols = narrowEmbeddingProtocols(item.Protocols, item.Name)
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

func (uc *SupplyUsecase) ImportModels(ctx context.Context, userID, providerID int64, entries []SupplyImportEntry) ([]SupplyModel, error) {
	if err := uc.authorizeManagement(ctx, userID); err != nil {
		return nil, err
	}
	if len(entries) == 0 || len(entries) > 200 {
		return nil, apierr.New(apierr.ValidationFailed, "select between 1 and 200 models")
	}
	repo, ok := uc.repo.(SupplyCatalogRepo)
	if !ok {
		return nil, fmt.Errorf("supply import repository unavailable")
	}
	// The provider's base URLs define the full protocol set the upstream can
	// serve; an operator-supplied list narrows an entry to the subset that
	// model actually speaks. An empty list keeps the full derived set so the
	// import matches the manual offer path exactly.
	provider, err := repo.ProviderCredentials(ctx, providerID)
	if err != nil {
		return nil, err
	}
	if provider == nil {
		return nil, apierr.New(apierr.ResourceNotFound, "provider not found")
	}
	seen := map[string]bool{}
	for i := range entries {
		entry := &entries[i]
		o := &entry.SupplyOffer
		o.ProviderID = providerID
		o.UpstreamModel = strings.TrimSpace(o.UpstreamModel)
		entry.ModelSlug = strings.ToLower(strings.TrimSpace(entry.ModelSlug))
		key := fmt.Sprintf("id:%d", o.ModelID)
		if o.ModelID <= 0 {
			key = "slug:" + entry.ModelSlug
		}
		if o.ModelID <= 0 && entry.ModelSlug == "" {
			return nil, apierr.New(apierr.ValidationFailed, "each import entry needs model_id or model_slug")
		}
		if o.ModelID <= 0 && !supplyModelSlugPattern.MatchString(entry.ModelSlug) {
			return nil, apierr.New(apierr.ValidationFailed, fmt.Sprintf("model slug %q is invalid: use lowercase letters, digits, dots, underscores or dashes, up to 64 chars", entry.ModelSlug))
		}
		if entry.ModelDisplayName = strings.TrimSpace(entry.ModelDisplayName); entry.ModelDisplayName == "" {
			entry.ModelDisplayName = entry.ModelSlug
		}
		if o.UpstreamModel == "" || len(o.UpstreamModel) > 200 || seen[key] || o.InputPrice.Sign() < 0 || o.OutputPrice.Sign() < 0 || o.CachedInputPrice.Sign() < 0 || o.MaxInputTokens <= 0 || o.MaxOutputTokens <= 0 {
			return nil, apierr.New(apierr.ValidationFailed, "invalid or duplicate model binding")
		}
		seen[key] = true
		entry.Manufacturer, entry.ManufacturerSource = uc.InferManufacturer(entry.ModelSlug, o.UpstreamModel)
		selected := o.Protocols
		o.Protocols = DeriveOfferProtocols(provider.BaseURLs, o.UpstreamModel)
		if len(o.Protocols) == 0 {
			return nil, apierr.New(apierr.ValidationFailed, "provider does not configure any upstream base URL")
		}
		if len(selected) > 0 {
			o.Protocols = intersectSupplyProtocols(o.Protocols, selected)
			if len(o.Protocols) == 0 {
				return nil, apierr.New(apierr.ValidationFailed, "selected protocols are not served by the provider's configured base URLs")
			}
		}
		if err := validateSupplyOffer(o); err != nil {
			return nil, err
		}
	}
	models, err := repo.ImportModels(ctx, providerID, entries)
	if err == nil && uc.refresher != nil {
		err = uc.refresher.RefreshPlatform(ctx)
	}
	return models, err
}

type SupplyKeyModel struct {
	ID        string   `json:"id"`
	Protocols []string `json:"protocols"`
}

func (uc *SupplyUsecase) KeyModels(ctx context.Context, userID, keyID int64) ([]SupplyKeyModel, error) {
	// Admins may inspect any key's catalog (the console renders key details
	// workspace-wide); members are restricted to their own keys.
	scope, err := uc.identities.ResolveUserScope(ctx, userID)
	if err != nil {
		return nil, err
	}
	repo, ok := uc.repo.(interface {
		KeyModels(context.Context, int64, int64, bool) ([]SupplyKeyModel, error)
	})
	if !ok {
		return nil, fmt.Errorf("key model repository unavailable")
	}
	return repo.KeyModels(ctx, keyID, userID, scope.AllUsers)
}
