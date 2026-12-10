package biz

import (
	"bytes"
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

const (
	// Upstream catalogs with full pricing metadata can exceed 4 MiB.
	maxSupplyCatalogResponseBytes = 32 * 1024 * 1024
	maxSupplyCatalogModels        = 10000
	maxSupplyImportModels         = 2000
)

var supplySlugPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)

// Model slugs additionally allow dots and underscores because versioned
// upstream names (glm-5.1, gpt_4o) flow straight into slugs; input is
// lowercased first so the stored identifier stays canonical.
var supplyModelSlugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
var supplyVendorPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
var logicalModelPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,299}$`)
var SupplyProtocols = []string{"openai_chat_completions", "openai_responses", "openai_embeddings", "anthropic_messages", "gemini_generate_content", "openai_decisions", "typesafe_systemone"}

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
	ModelSlug                                                    string
	ModelDisplayName                                             string
	ModelModalities                                              []string
	EmployeeInputPrice                                           *money.Decimal
	EmployeeOutputPrice                                          *money.Decimal
	EmployeeCachedInputPrice                                     *money.Decimal
	EmployeeCacheWritePrice                                      *money.Decimal
	EmployeeCacheWritePriceSet                                   bool
	EmployeeCacheWriteFlatPrice                                  *money.Decimal
	EmployeeCacheWriteFlatPriceSet                               bool
	EmployeeCacheWrite5mPrice, EmployeeCacheWrite1hPrice         *money.Decimal
	EmployeeCacheWrite30mPrice, EmployeeCacheWrite12hPrice       *money.Decimal
	EmployeeCacheWrite5mPriceSet, EmployeeCacheWrite1hPriceSet   bool
	EmployeeCacheWrite30mPriceSet, EmployeeCacheWrite12hPriceSet bool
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
	return uc.fetchFamilyModelCatalog(ctx, provider.BaseURLs, provider.APIKey)
}

// ProviderCatalogPreview fetches the upstream model catalog from credentials that
// are not persisted yet, so the console can list models before creating a provider.
func (uc *SupplyUsecase) ProviderCatalogPreview(ctx context.Context, userID int64, baseURLs map[string]string, apiKey string) ([]SupplyCatalogModel, error) {
	if err := uc.authorizeManagement(ctx, userID); err != nil {
		return nil, err
	}
	return uc.fetchFamilyModelCatalog(ctx, baseURLs, apiKey)
}

// fetchFamilyModelCatalog fetches the upstream model list through every
// configured protocol family, using each family's native auth and response
// contract, and merges the result by model id (first family's metadata wins
// on conflicts: OpenAI has the richest pricing payload, then Anthropic, then
// Gemini). Families that fail — unreachable, rejected key, unknown envelope —
// are skipped; the first error surfaces only when every configured family
// fails. Mounts on one provider can expose different sets (Zhipu's /api/v1
// lists three coding models while its /api/anthropic mount lists eleven), so
// the union is the honest catalog.
func (uc *SupplyUsecase) fetchFamilyModelCatalog(ctx context.Context, baseURLs map[string]string, apiKey string) ([]SupplyCatalogModel, error) {
	candidates := []struct {
		family string
		fetch  func(context.Context, string, string) ([]SupplyCatalogModel, error)
	}{
		{"openai", uc.fetchOpenAIModelCatalog},
		{"anthropic", uc.fetchAnthropicModelCatalog},
		{"gemini", uc.fetchGeminiModelCatalog},
	}
	var merged []SupplyCatalogModel
	seen := map[string]bool{}
	var firstErr error
	for _, candidate := range candidates {
		base := strings.TrimSpace(baseURLs[candidate.family])
		if base == "" {
			continue
		}
		models, err := candidate.fetch(ctx, base, apiKey)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		for _, model := range models {
			if seen[model.ID] {
				continue
			}
			seen[model.ID] = true
			merged = append(merged, model)
		}
	}
	if merged != nil {
		return merged, nil
	}
	if firstErr != nil {
		return nil, firstErr
	}
	return nil, apierr.New(apierr.ValidationFailed, "configure at least one base URL to fetch the model catalog")
}

// parseCatalogOrExplain parses a 200 catalog body and, when parsing fails,
// prefers the upstream's own reason: some vendors (e.g. Zhipu) wrap auth and
// other errors in HTTP 200 envelopes, so a bare "invalid catalog" would hide
// an invalid-key report from the operator.
func parseCatalogOrExplain(raw []byte, parse func([]byte) ([]SupplyCatalogModel, error)) ([]SupplyCatalogModel, error) {
	models, err := parse(raw)
	if err == nil {
		return models, nil
	}
	if snippet := upstreamErrorSnippet(bytes.NewReader(raw)); snippet != "" {
		return nil, apierr.New(apierr.ValidationFailed, "provider catalog: "+snippet)
	}
	return nil, err
}
func supplyCatalogGet(ctx context.Context, req *http.Request) ([]byte, error) {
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
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxSupplyCatalogResponseBytes+1))
	if err != nil || len(raw) > maxSupplyCatalogResponseBytes {
		return nil, apierr.New(apierr.ValidationFailed, "provider catalog response exceeds limit")
	}
	return raw, nil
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
	raw, err := supplyCatalogGet(ctx, req)
	if err != nil {
		return nil, err
	}
	models, err := parseCatalogOrExplain(raw, func(body []byte) ([]SupplyCatalogModel, error) {
		strict, strictErr := ParseSupplyCatalog(body, []string{"openai_chat_completions", "openai_responses", "openai_embeddings"})
		if strictErr == nil {
			return strict, nil
		}
		return parseOpenAIModelsLenient(body)
	})
	if err != nil {
		return nil, err
	}
	for i := range models {
		models[i].Manufacturer, models[i].ManufacturerSource = uc.InferManufacturer(models[i].ID, models[i].ID)
	}
	return models, nil
}

// fetchAnthropicModelCatalog reads the Anthropic GET /v1/models contract with
// the x-api-key credential header the gateway injects for this family. Only
// the first page is followed: providers that paginate still return their
// flagship models first, and a generous limit keeps one page sufficient in
// practice.
func (uc *SupplyUsecase) fetchAnthropicModelCatalog(ctx context.Context, baseURL, apiKey string) ([]SupplyCatalogModel, error) {
	if err := ValidateProviderUpstreamBaseURL(baseURL); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(strings.TrimSpace(baseURL), "/")+"/v1/models?limit=1000", nil)
	if err != nil {
		return nil, err
	}
	if key := strings.TrimSpace(apiKey); key != "" {
		req.Header.Set("x-api-key", key)
	}
	req.Header.Set("anthropic-version", "2023-06-01")
	raw, err := supplyCatalogGet(ctx, req)
	if err != nil {
		return nil, err
	}
	models, err := parseCatalogOrExplain(raw, parseAnthropicModelCatalog)
	if err != nil {
		return nil, err
	}
	for i := range models {
		models[i].Manufacturer, models[i].ManufacturerSource = uc.InferManufacturer(models[i].ID, models[i].ID)
	}
	return models, nil
}

// parseAnthropicModelCatalog reads the Anthropic model-list envelope
// ({data: [{id, display_name, ...}], has_more, ...}).
func parseAnthropicModelCatalog(raw []byte) ([]SupplyCatalogModel, error) {
	var envelope struct {
		Data []struct {
			ID          string `json:"id"`
			DisplayName string `json:"display_name"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil || envelope.Data == nil {
		return nil, apierr.New(apierr.ValidationFailed, "invalid provider model catalog")
	}
	if len(envelope.Data) > maxSupplyCatalogModels {
		return nil, apierr.New(apierr.ValidationFailed, "too many catalog models")
	}
	out := make([]SupplyCatalogModel, 0, len(envelope.Data))
	seen := map[string]bool{}
	for _, m := range envelope.Data {
		if strings.TrimSpace(m.ID) == "" || len(m.ID) > 200 || seen[m.ID] {
			return nil, apierr.New(apierr.ValidationFailed, "invalid or duplicate catalog model id")
		}
		seen[m.ID] = true
		name := strings.TrimSpace(m.DisplayName)
		if name == "" {
			name = m.ID
		}
		out = append(out, SupplyCatalogModel{ID: m.ID, Name: name, Protocols: []string{"anthropic_messages"}})
	}
	return out, nil
}

// fetchGeminiModelCatalog reads the Gemini GET /v1beta/models contract with
// the x-goog-api-key header form of the API key.
func (uc *SupplyUsecase) fetchGeminiModelCatalog(ctx context.Context, baseURL, apiKey string) ([]SupplyCatalogModel, error) {
	if err := ValidateProviderUpstreamBaseURL(baseURL); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(strings.TrimSpace(baseURL), "/")+"/v1beta/models?pageSize=1000", nil)
	if err != nil {
		return nil, err
	}
	if key := strings.TrimSpace(apiKey); key != "" {
		req.Header.Set("x-goog-api-key", key)
	}
	raw, err := supplyCatalogGet(ctx, req)
	if err != nil {
		return nil, err
	}
	models, err := parseCatalogOrExplain(raw, parseGeminiModelCatalog)
	if err != nil {
		return nil, err
	}
	for i := range models {
		models[i].Manufacturer, models[i].ManufacturerSource = uc.InferManufacturer(models[i].ID, models[i].ID)
	}
	return models, nil
}

// parseGeminiModelCatalog reads the Gemini model-list envelope
// ({models: [{name: "models/gemini-...", displayName, ...}]}).
func parseGeminiModelCatalog(raw []byte) ([]SupplyCatalogModel, error) {
	var envelope struct {
		Models []struct {
			Name        string `json:"name"`
			DisplayName string `json:"displayName"`
		} `json:"models"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil || envelope.Models == nil {
		return nil, apierr.New(apierr.ValidationFailed, "invalid provider model catalog")
	}
	if len(envelope.Models) > maxSupplyCatalogModels {
		return nil, apierr.New(apierr.ValidationFailed, "too many catalog models")
	}
	out := make([]SupplyCatalogModel, 0, len(envelope.Models))
	seen := map[string]bool{}
	for _, m := range envelope.Models {
		id := strings.TrimPrefix(strings.TrimSpace(m.Name), "models/")
		if id == "" || len(id) > 200 || seen[id] {
			return nil, apierr.New(apierr.ValidationFailed, "invalid or duplicate catalog model id")
		}
		seen[id] = true
		name := strings.TrimSpace(m.DisplayName)
		if name == "" {
			name = id
		}
		out = append(out, SupplyCatalogModel{ID: id, Name: name, Protocols: []string{"gemini_generate_content"}})
	}
	return out, nil
}

// parseOpenAIModelsLenient reads vendor model lists that deviate from the
// strict OpenAI contract: a {data: [...]} envelope without the object marker
// (OpenRouter, whose entries carry per-token USD pricing that is scaled to
// per-1M here) and a {models: [...]} envelope keyed by slug (Zhipu's coding
// endpoint). Protocols stay empty so callers derive them from the provider's
// configured families.
func parseOpenAIModelsLenient(raw []byte) ([]SupplyCatalogModel, error) {
	type entry struct {
		ID               string `json:"id"`
		Slug             string `json:"slug"`
		Name             string `json:"name"`
		DisplayName      string `json:"display_name"`
		DisplayNameCamel string `json:"displayName"`
		ContextWindow    *int64 `json:"context_window"`
		MaxContextWindow *int64 `json:"max_context_window"`
		Pricing          *struct {
			Prompt         string `json:"prompt"`
			Completion     string `json:"completion"`
			InputCacheRead string `json:"input_cache_read"`
		} `json:"pricing"`
	}
	var envelope struct {
		Data   []entry `json:"data"`
		Models []entry `json:"models"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, apierr.New(apierr.ValidationFailed, "invalid provider model catalog")
	}
	entries := envelope.Data
	if len(entries) == 0 {
		entries = envelope.Models
	}
	if len(entries) == 0 {
		return nil, apierr.New(apierr.ValidationFailed, "invalid provider model catalog")
	}
	if len(entries) > maxSupplyCatalogModels {
		return nil, apierr.New(apierr.ValidationFailed, "too many catalog models")
	}
	perTokenToPer1M := func(value string) *string {
		if strings.TrimSpace(value) == "" {
			return nil
		}
		d, err := money.ParseDecimal(value)
		if err != nil || d.Sign() < 0 {
			return nil
		}
		scaled := d.MulInt64(1_000_000).String()
		return &scaled
	}
	out := make([]SupplyCatalogModel, 0, len(entries))
	seen := map[string]bool{}
	for _, m := range entries {
		id := strings.TrimSpace(m.ID)
		if id == "" {
			id = strings.TrimSpace(m.Slug)
		}
		if id == "" || len(id) > 200 || seen[id] {
			return nil, apierr.New(apierr.ValidationFailed, "invalid or duplicate catalog model id")
		}
		seen[id] = true
		name := strings.TrimSpace(m.Name)
		if name == "" {
			name = strings.TrimSpace(m.DisplayName)
		}
		if name == "" {
			name = strings.TrimSpace(m.DisplayNameCamel)
		}
		if name == "" {
			name = id
		}
		item := SupplyCatalogModel{ID: id, Name: name, Protocols: []string{}}
		if m.ContextWindow != nil {
			item.ContextWindow = m.ContextWindow
		} else if m.MaxContextWindow != nil {
			item.ContextWindow = m.MaxContextWindow
		}
		if m.Pricing != nil {
			item.InputPrice = perTokenToPer1M(m.Pricing.Prompt)
			item.OutputPrice = perTokenToPer1M(m.Pricing.Completion)
			item.CachedInputPrice = perTokenToPer1M(m.Pricing.InputCacheRead)
		}
		out = append(out, item)
	}
	return out, nil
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

// ParseSupplyCatalog reads the public /v1/models contract, selecting the
// highest valid non-negative price across pricing_headline, price_items, and
// time_range_prices (including above_threshold tiers). Prices remain null when
// no known unit price is present.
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
	if len(envelope.Data) > maxSupplyCatalogModels {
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
		item.InputPrice, item.OutputPrice, item.CachedInputPrice = resolveMaxCatalogPrices(m.PricingHeadline, m.PriceItems, m.TimeRangePrices)
		out = append(out, item)
	}
	return out, nil
}

func parseCatalogNonNegativeDecimal(raw json.RawMessage) (*money.Decimal, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, false
	}
	var text string
	if json.Unmarshal(raw, &text) != nil {
		text = string(raw)
	}
	d, err := money.ParseDecimal(text)
	if err != nil || d.Sign() < 0 {
		return nil, false
	}
	return &d, true
}

func updateMaxCatalogDecimal(dst **money.Decimal, raw json.RawMessage) {
	candidate, ok := parseCatalogNonNegativeDecimal(raw)
	if !ok {
		return
	}
	if *dst == nil || candidate.Cmp(**dst) > 0 {
		*dst = candidate
	}
}

func collectCatalogHeadlineMax(headline map[string]json.RawMessage, maxInput, maxOutput, maxCached **money.Decimal) {
	if len(headline) == 0 {
		return
	}
	for _, key := range []string{"input_usd_per_1m", "effective_input_usd_per_1m"} {
		updateMaxCatalogDecimal(maxInput, headline[key])
	}
	for _, key := range []string{"output_usd_per_1m", "effective_output_usd_per_1m"} {
		updateMaxCatalogDecimal(maxOutput, headline[key])
	}
	updateMaxCatalogDecimal(maxCached, headline["cached_input_usd_per_1m"])
	if rawTier := headline["above_threshold"]; len(rawTier) > 0 && string(rawTier) != "null" {
		var tier map[string]json.RawMessage
		if json.Unmarshal(rawTier, &tier) == nil {
			for _, key := range []string{"input_usd_per_1m", "effective_input_usd_per_1m"} {
				updateMaxCatalogDecimal(maxInput, tier[key])
			}
			for _, key := range []string{"output_usd_per_1m", "effective_output_usd_per_1m"} {
				updateMaxCatalogDecimal(maxOutput, tier[key])
			}
			updateMaxCatalogDecimal(maxCached, tier["cached_input_usd_per_1m"])
		}
	}
}

func collectCatalogItemsMax(raw json.RawMessage, maxInput, maxOutput, maxCached **money.Decimal) {
	if len(raw) == 0 || string(raw) == "null" || string(raw) == "[]" {
		return
	}
	var items []struct {
		ID    string          `json:"id"`
		Price json.RawMessage `json:"price"`
		Unit  string          `json:"unit"`
	}
	if json.Unmarshal(raw, &items) != nil {
		return
	}
	for _, it := range items {
		unit := strings.TrimSpace(it.Unit)
		if unit != "" && !strings.EqualFold(unit, priceUnitPerMillionTokens) {
			continue
		}
		switch it.ID {
		case "input", "input_text", "input_above_threshold", "input_text_long":
			updateMaxCatalogDecimal(maxInput, it.Price)
		case "output", "output_text", "output_above_threshold":
			updateMaxCatalogDecimal(maxOutput, it.Price)
		case "cache_read", "cached_input", "cached_input_above_threshold":
			updateMaxCatalogDecimal(maxCached, it.Price)
		}
	}
}

func resolveMaxCatalogPrices(pricingHeadline map[string]json.RawMessage, priceItems, timeRangePrices json.RawMessage) (inputPrice, outputPrice, cachedInputPrice *string) {
	var maxInput, maxOutput, maxCached *money.Decimal
	collectCatalogHeadlineMax(pricingHeadline, &maxInput, &maxOutput, &maxCached)
	collectCatalogItemsMax(priceItems, &maxInput, &maxOutput, &maxCached)
	if len(timeRangePrices) > 0 && string(timeRangePrices) != "null" && string(timeRangePrices) != "[]" {
		var ranges []struct {
			PricingHeadline map[string]json.RawMessage `json:"pricing_headline"`
			PriceItems      json.RawMessage            `json:"price_items"`
		}
		if json.Unmarshal(timeRangePrices, &ranges) == nil {
			for _, tr := range ranges {
				collectCatalogHeadlineMax(tr.PricingHeadline, &maxInput, &maxOutput, &maxCached)
				collectCatalogItemsMax(tr.PriceItems, &maxInput, &maxOutput, &maxCached)
			}
		}
	}
	format := func(d *money.Decimal) *string {
		if d == nil {
			return nil
		}
		s := d.String()
		return &s
	}
	return format(maxInput), format(maxOutput), format(maxCached)
}

func (uc *SupplyUsecase) ImportModels(ctx context.Context, userID, providerID int64, entries []SupplyImportEntry) ([]SupplyModel, error) {
	if err := uc.authorizeManagement(ctx, userID); err != nil {
		return nil, err
	}
	if len(entries) == 0 || len(entries) > maxSupplyImportModels {
		return nil, apierr.New(apierr.ValidationFailed, "select between 1 and 2000 models")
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
		if entry.ModelModalities != nil {
			modalities, err := normalizeSupplyModalities(entry.ModelModalities)
			if err != nil {
				return nil, err
			}
			entry.ModelModalities = modalities
		}
		for _, price := range []*money.Decimal{entry.EmployeeInputPrice, entry.EmployeeOutputPrice, entry.EmployeeCachedInputPrice, entry.EmployeeCacheWritePrice, entry.EmployeeCacheWriteFlatPrice, entry.EmployeeCacheWrite5mPrice, entry.EmployeeCacheWrite1hPrice, entry.EmployeeCacheWrite30mPrice, entry.EmployeeCacheWrite12hPrice} {
			if price != nil && price.Sign() < 0 {
				return nil, apierr.New(apierr.ValidationFailed, "employee prices must be non-negative")
			}
		}
		if o.UpstreamModel == "" || len(o.UpstreamModel) > 200 || seen[key] {
			return nil, apierr.New(apierr.ValidationFailed, "invalid or duplicate model binding")
		}
		seen[key] = true
		entry.Manufacturer, entry.ManufacturerSource = uc.InferManufacturer(entry.ModelSlug, o.UpstreamModel)
		selected := o.Protocols
		o.Protocols = deriveSelectableOfferProtocols(provider.BaseURLs, o.UpstreamModel, selected)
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
		if err := validateSupplyOfferPurchase(*o); err != nil {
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
