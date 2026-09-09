package biz

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

// CatalogModel is the biz view of a catalog entry (§10.7). Pricing blocks are
// carried as raw JSON so the service layer can emit them verbatim.
type CatalogModel struct {
	Slug             string
	Family           string
	APIProtocols     []string
	Name             string
	Description      string
	Endpoints        []string
	Tags             []string
	KnowledgeCutoff  string
	MaxInputTokens   int
	MaxOutputTokens  int
	Capabilities     []string
	SupportedTools   []string
	ModalityInput    []string
	ModalityOutput   []string
	ContextWindow    int
	Status           string
	PublishTimestamp int64
	BillingUnit      string
	PricingHeadline  json.RawMessage
	PriceItems       json.RawMessage
	PricingTimeZone  string
	PricingUTCOffset string
	TimeRangePrices  []CatalogTimeRangePrice
	DeprecatedAt     *int64
	SunsetAt         *int64
}

// CatalogTimeRangePrice is one weekday-aware recurring Resource Center price
// block. Its pricing blobs use the same normalized display contract as CatalogModel.
type CatalogTimeRangePrice struct {
	RangeGroupID    string
	Name            string
	Weekdays        []int
	StartMinute     int
	EndMinute       int
	PricingHeadline json.RawMessage
	PriceItems      json.RawMessage
}

const (
	APIProtocolOpenAIChatCompletions = "openai_chat_completions"
	APIProtocolOpenAIResponses       = "openai_responses"
	APIProtocolOpenAIEmbeddings      = "openai_embeddings"
	APIProtocolAnthropicMessages     = "anthropic_messages"
	APIProtocolGeminiGenerateContent = "gemini_generate_content"
)

// APIProtocolsForModel derives the canonical wire protocols a model supports
// from its stable slug, family and catalog endpoints. Fallback uses these
// protocol identifiers and must never cross model-family protocol boundaries.
func APIProtocolsForModel(slug, family string, endpoints []string) []string {
	seen := map[string]struct{}{}
	protocols := make([]string, 0, len(endpoints))
	add := func(protocol string) {
		if _, ok := seen[protocol]; ok {
			return
		}
		seen[protocol] = struct{}{}
		protocols = append(protocols, protocol)
	}
	// Native Anthropic and Gemini models stay on their native wire protocol in
	// this phase even if an aggregator mislabels the family or advertises an
	// OpenAI-compatible alias. Stable model identity wins over aggregator
	// metadata so a GPT request can never fall back to a claude-* model.
	canonicalSlug := strings.ToLower(strings.TrimSpace(slug))
	switch {
	case strings.Contains(canonicalSlug, "embedding"):
		add(APIProtocolOpenAIEmbeddings)
		return protocols
	case strings.Contains(canonicalSlug, "claude"):
		add(APIProtocolAnthropicMessages)
		return protocols
	case strings.Contains(canonicalSlug, "gemini"):
		add(APIProtocolGeminiGenerateContent)
		return protocols
	}
	switch strings.ToLower(strings.TrimSpace(family)) {
	case "anthropic", "claude":
		add(APIProtocolAnthropicMessages)
		return protocols
	case "google", "gemini":
		add(APIProtocolGeminiGenerateContent)
		return protocols
	}
	for _, endpoint := range endpoints {
		endpoint = strings.ToLower(strings.TrimSpace(endpoint))
		switch {
		case strings.Contains(endpoint, "/messages"):
			add(APIProtocolAnthropicMessages)
		case strings.Contains(endpoint, "generatecontent"):
			add(APIProtocolGeminiGenerateContent)
		case strings.Contains(endpoint, "/chat/completions"):
			add(APIProtocolOpenAIChatCompletions)
		case strings.Contains(endpoint, "/responses"):
			add(APIProtocolOpenAIResponses)
		case strings.Contains(endpoint, "/embeddings"):
			add(APIProtocolOpenAIEmbeddings)
		}
	}
	if len(protocols) == 0 {
		switch strings.ToLower(strings.TrimSpace(family)) {
		case "openai", "gpt":
			add(APIProtocolOpenAIChatCompletions)
		}
	}
	return protocols
}

// ChatWebSearchAdapter identifies the provider-specific search contract selected
// from the catalog canonical family.
type ChatWebSearchAdapter string

const (
	ChatWebSearchAdapterUnknown   ChatWebSearchAdapter = ""
	ChatWebSearchAdapterOpenAI    ChatWebSearchAdapter = "openai"
	ChatWebSearchAdapterAnthropic ChatWebSearchAdapter = "anthropic"
	ChatWebSearchAdapterGoogle    ChatWebSearchAdapter = "google"
	ChatWebSearchAdapterZhipu     ChatWebSearchAdapter = "zhipu"
	ChatWebSearchAdapterAlibaba   ChatWebSearchAdapter = "alibaba"
	ChatWebSearchAdapterExternal  ChatWebSearchAdapter = "external"
)

func ChatWebSearchAdapterForModel(model *CatalogModel) ChatWebSearchAdapter {
	if model == nil {
		return ChatWebSearchAdapterUnknown
	}
	switch strings.ToLower(strings.TrimSpace(model.Family)) {
	case "openai", "gpt":
		return ChatWebSearchAdapterOpenAI
	case "anthropic", "claude":
		return ChatWebSearchAdapterAnthropic
	case "google", "gemini":
		return ChatWebSearchAdapterGoogle
	case "zhipu ai", "zhipu", "glm":
		return ChatWebSearchAdapterZhipu
	case "alibaba", "qwen", "tongyi":
		return ChatWebSearchAdapterAlibaba
	case "deepseek", "moonshot", "kimi", "minimax":
		return ChatWebSearchAdapterExternal
	default:
		return ChatWebSearchAdapterUnknown
	}
}

// SupportedChatToolAPIProtocols returns the canonical protocols that have a
// complete adapter for the requested Chat tool. It intentionally fails closed.
func SupportedChatToolAPIProtocols(model *CatalogModel, tool string) []string {
	if model == nil || !IsChatCapableModel(model) {
		return []string{}
	}
	if strings.ToLower(strings.TrimSpace(tool)) != ChatToolWebSearch {
		return []string{}
	}
	protocols := model.APIProtocols
	if len(protocols) == 0 {
		protocols = APIProtocolsForModel(model.Slug, model.Family, model.Endpoints)
	}
	supported := make([]string, 0, len(protocols))
	for _, protocol := range protocols {
		switch protocol {
		case APIProtocolOpenAIChatCompletions, APIProtocolOpenAIResponses, APIProtocolAnthropicMessages:
			supported = append(supported, protocol)
		}
	}
	return supported
}

// SupportedChatTools reports tools with at least one complete protocol adapter.
func SupportedChatTools(model *CatalogModel) []string {
	if len(SupportedChatToolAPIProtocols(model, ChatToolWebSearch)) > 0 {
		return []string{ChatToolWebSearch}
	}
	return []string{}
}

// ModelFilter carries the models/list query filters (§10.1).
type ModelFilter struct {
	Families     []string
	Capabilities []string
	MinContext   int
	Query        string
	Statuses     []string
	BillingUnit  string
}

// MatchesModelFilter applies the shared catalog filtering contract. Both the
// provider catalog and Workspace-authorized virtual projection use this so a
// combined list cannot interpret the same query differently by model source.
func MatchesModelFilter(m *CatalogModel, f ModelFilter) bool {
	if m == nil {
		return false
	}
	if len(f.Statuses) > 0 && !containsFold(f.Statuses, m.Status) {
		return false
	}
	if len(f.Families) > 0 && !containsFold(f.Families, m.Family) {
		return false
	}
	if f.MinContext > 0 && m.ContextWindow < f.MinContext {
		return false
	}
	if f.BillingUnit != "" && m.BillingUnit != f.BillingUnit {
		return false
	}
	if q := strings.ToLower(strings.TrimSpace(f.Query)); q != "" {
		if !strings.Contains(strings.ToLower(m.Slug), q) &&
			!strings.Contains(strings.ToLower(m.Family), q) {
			return false
		}
	}
	for _, capability := range f.Capabilities {
		capability = strings.TrimSpace(capability)
		if capability != "" && !containsExact(m.Capabilities, capability) {
			return false
		}
	}
	return true
}

func containsExact(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

func containsFold(list []string, value string) bool {
	for _, item := range list {
		if strings.EqualFold(item, value) {
			return true
		}
	}
	return false
}

// CatalogRepo is the persistence port for the model catalog.
type CatalogRepo interface {
	List(ctx context.Context, f ModelFilter) ([]*CatalogModel, error)
	Get(ctx context.Context, slug string) (*CatalogModel, error)
	Top(ctx context.Context, window string, limit int) ([]*CatalogModel, error)
}

// CatalogPerformance is the public, anonymized seven-day performance summary
// for one catalog model. It contains aggregate measurements only.
type CatalogPerformance struct {
	Range                 string                    `json:"range"`
	DataStatus            string                    `json:"data_status"`
	SampleSize            int64                     `json:"sample_size"`
	ObservedRequests      int64                     `json:"observed_requests"`
	EligibleRequests      int64                     `json:"eligible_requests"`
	SuccessfulRequests    int64                     `json:"successful_requests"`
	FallbackRequests      int64                     `json:"fallback_requests"`
	SuccessRatePercent    *float64                  `json:"success_rate_percent"`
	FirstOutputMsP50      *float64                  `json:"first_output_ms_p50"`
	FirstOutputMsP95      *float64                  `json:"first_output_ms_p95"`
	FirstOutputMsP99      *float64                  `json:"first_output_ms_p99"`
	FullP50Ms             *float64                  `json:"full_p50_ms"`
	FullP95Ms             *float64                  `json:"full_p95_ms"`
	FullP99Ms             *float64                  `json:"full_p99_ms"`
	TokenDataStatus       string                    `json:"token_data_status"`
	EstimatedInputTokens  *int64                    `json:"estimated_input_tokens"`
	EstimatedOutputTokens *int64                    `json:"estimated_output_tokens"`
	EstimatedTotalTokens  *int64                    `json:"estimated_total_tokens"`
	Points                []CatalogPerformancePoint `json:"points"`
	Cache                 CacheTokenMetrics         `json:"cache"`
}

// CatalogPerformanceSummary is the independently refreshable request and
// latency aggregate for the public model detail page.
type CatalogPerformanceSummary struct {
	Range              string   `json:"range"`
	DataStatus         string   `json:"data_status"`
	SampleSize         int64    `json:"sample_size"`
	ObservedRequests   int64    `json:"observed_requests"`
	EligibleRequests   int64    `json:"eligible_requests"`
	SuccessfulRequests int64    `json:"successful_requests"`
	FallbackRequests   int64    `json:"fallback_requests"`
	SuccessRatePercent *float64 `json:"success_rate_percent"`
	FirstOutputMsP50   *float64 `json:"first_output_ms_p50"`
	FirstOutputMsP95   *float64 `json:"first_output_ms_p95"`
	FirstOutputMsP99   *float64 `json:"first_output_ms_p99"`
	FullP50Ms          *float64 `json:"full_p50_ms"`
	FullP95Ms          *float64 `json:"full_p95_ms"`
	FullP99Ms          *float64 `json:"full_p99_ms"`
}

type CatalogTokenPoint struct {
	Ts                    time.Time `json:"ts"`
	EstimatedInputTokens  *int64    `json:"estimated_input_tokens"`
	EstimatedOutputTokens *int64    `json:"estimated_output_tokens"`
	EstimatedTotalTokens  *int64    `json:"estimated_total_tokens"`
}

// CatalogPerformanceTokens owns Token and cache projections so failures do not
// suppress request/latency observations.
type CatalogPerformanceTokens struct {
	Range                 string              `json:"range"`
	DataStatus            string              `json:"data_status"`
	EstimatedInputTokens  *int64              `json:"estimated_input_tokens"`
	EstimatedOutputTokens *int64              `json:"estimated_output_tokens"`
	EstimatedTotalTokens  *int64              `json:"estimated_total_tokens"`
	Points                []CatalogTokenPoint `json:"points"`
	Cache                 CacheTokenMetrics   `json:"cache"`
}

type CatalogPerformanceTrends struct {
	Range         string                         `json:"range"`
	DataStatus    string                         `json:"data_status"`
	BucketSeconds int64                          `json:"bucket_seconds"`
	Points        []CatalogPerformanceTrendPoint `json:"points"`
}

type CatalogPerformanceTrendPoint struct {
	Ts                 time.Time `json:"ts"`
	ObservedRequests   int64     `json:"observed_requests"`
	SuccessfulRequests int64     `json:"successful_requests"`
	SuccessRatePercent *float64  `json:"success_rate_percent"`
	FirstOutputMsP50   *float64  `json:"first_output_ms_p50"`
	FirstOutputMsP95   *float64  `json:"first_output_ms_p95"`
	FirstOutputMsP99   *float64  `json:"first_output_ms_p99"`
	FullP50Ms          *float64  `json:"full_p50_ms"`
	FullP95Ms          *float64  `json:"full_p95_ms"`
	FullP99Ms          *float64  `json:"full_p99_ms"`
}

type CatalogPerformancePoint struct {
	Ts                    time.Time `json:"ts"`
	ObservedRequests      int64     `json:"observed_requests"`
	SuccessfulRequests    int64     `json:"successful_requests"`
	SuccessRatePercent    *float64  `json:"success_rate_percent"`
	FirstOutputMsP50      *float64  `json:"first_output_ms_p50"`
	FirstOutputMsP95      *float64  `json:"first_output_ms_p95"`
	FirstOutputMsP99      *float64  `json:"first_output_ms_p99"`
	FullP50Ms             *float64  `json:"full_p50_ms"`
	FullP95Ms             *float64  `json:"full_p95_ms"`
	FullP99Ms             *float64  `json:"full_p99_ms"`
	EstimatedInputTokens  *int64    `json:"estimated_input_tokens"`
	EstimatedOutputTokens *int64    `json:"estimated_output_tokens"`
	EstimatedTotalTokens  *int64    `json:"estimated_total_tokens"`
}

// CatalogPerformanceRepo reads aggregate performance from canonical usage
// observations without exposing workspace, member, key, or request identifiers.
type CatalogPerformanceRepo interface {
	ForModel(ctx context.Context, slug string, from, to time.Time) (*CatalogPerformance, error)
	Summary(ctx context.Context, slug string, from, to time.Time) (*CatalogPerformanceSummary, error)
	Tokens(ctx context.Context, slug string, from, to time.Time) (*CatalogPerformanceTokens, error)
	Trends(ctx context.Context, slug string, from, to time.Time) (*CatalogPerformanceTrends, error)
}

// CatalogSyncer refreshes the in-memory catalog from its upstream source
// (apigo resource center). Implemented by the data layer; driven by
// CatalogSyncWorker.
type CatalogSyncer interface {
	Refresh(ctx context.Context) error
}

// CatalogInvalidRow describes one upstream row that could not be safely
// published. Model is either the upstream model ID or a stable row[index]
// locator when the ID itself is missing.
type CatalogInvalidRow struct {
	Model  string
	Reason string
}

// CatalogSyncDiagnostics is the latest primary-source mapping result.
type CatalogSyncDiagnostics struct {
	InvalidRows []CatalogInvalidRow
}

// CatalogSyncDiagnosticsSource optionally exposes row-level primary-source
// failures to the sync worker for durable operator notifications.
type CatalogSyncDiagnosticsSource interface {
	CatalogSyncDiagnostics() CatalogSyncDiagnostics
}

// CatalogRefreshIntervalSource exposes the current live refresh cadence. It is
// optional so simple syncer implementations remain usable in tests.
type CatalogRefreshIntervalSource interface {
	RefreshInterval() time.Duration
}

// CatalogUsecase serves the public model catalog (§10).
type CatalogUsecase struct {
	repo        CatalogRepo
	performance CatalogPerformanceRepo
	log         *log.Helper
}

// NewCatalogUsecase constructs the catalog usecase.
func NewCatalogUsecase(repo CatalogRepo, performance CatalogPerformanceRepo, logger log.Logger) *CatalogUsecase {
	return &CatalogUsecase{repo: repo, performance: performance, log: log.NewHelper(logger)}
}

// List returns catalog models matching the filter (§10.1).
func (uc *CatalogUsecase) List(ctx context.Context, f ModelFilter) ([]*CatalogModel, error) {
	if len(f.Statuses) == 0 {
		f.Statuses = []string{"live"}
	}
	return uc.repo.List(ctx, f)
}

// FamilyGroup is a family-grouped view (§10.2).
type FamilyGroup struct {
	Family     string
	ModelCount int
	Models     []*CatalogModel
}

// ListByFamily groups models by family, newest-first within each group (§10.2).
func (uc *CatalogUsecase) ListByFamily(ctx context.Context, f ModelFilter) ([]*FamilyGroup, error) {
	models, err := uc.List(ctx, f)
	if err != nil {
		return nil, err
	}
	byFamily := map[string][]*CatalogModel{}
	order := []string{}
	for _, m := range models {
		if _, ok := byFamily[m.Family]; !ok {
			order = append(order, m.Family)
		}
		byFamily[m.Family] = append(byFamily[m.Family], m)
	}
	sort.Strings(order)
	groups := make([]*FamilyGroup, 0, len(order))
	for _, family := range order {
		ms := byFamily[family]
		sort.SliceStable(ms, func(i, j int) bool { return ms[i].PublishTimestamp > ms[j].PublishTimestamp })
		groups = append(groups, &FamilyGroup{Family: family, ModelCount: len(ms), Models: ms})
	}
	return groups, nil
}

// Get returns a single model detail (§10.3).
func (uc *CatalogUsecase) Get(ctx context.Context, slug string) (*CatalogModel, error) {
	slug = strings.TrimSpace(slug)
	if slug == "" {
		return nil, apierr.New(apierr.ValidationFailed, "slug is required")
	}
	m, err := uc.repo.Get(ctx, slug)
	if err != nil {
		return nil, err
	}
	if m == nil {
		return nil, apierr.New(apierr.ResourceNotFound, "model not found").
			WithDetails(map[string]any{"slug": slug})
	}
	return m, nil
}

// Performance returns the latest seven-day aggregate for a model. A nil value
// means there are no real samples in the period; callers must not reconstruct
// or synthesize a replacement.
func (uc *CatalogUsecase) Performance(ctx context.Context, slug string) (*CatalogPerformance, error) {
	if uc.performance == nil {
		return nil, nil
	}
	to := time.Now().UTC()
	performance, err := uc.performance.ForModel(ctx, strings.TrimSpace(slug), to.AddDate(0, 0, -7), to)
	if performance == nil {
		performance = &CatalogPerformance{
			Range: "7d", DataStatus: "empty",
			Points: []CatalogPerformancePoint{},
			Cache:  CacheTokenMetrics{DataStatus: "empty", Points: []CacheTokenPoint{}},
		}
	} else {
		performance.Range = "7d"
	}
	return performance, err
}

func (uc *CatalogUsecase) PerformanceSummary(ctx context.Context, slug string) (*CatalogPerformanceSummary, error) {
	if uc.performance == nil {
		return &CatalogPerformanceSummary{Range: "7d", DataStatus: "unavailable"}, nil
	}
	from, to := catalogPerformanceWindow()
	result, err := uc.performance.Summary(ctx, strings.TrimSpace(slug), from, to)
	if result == nil {
		result = &CatalogPerformanceSummary{DataStatus: "empty"}
	}
	result.Range = "7d"
	return result, err
}

func (uc *CatalogUsecase) PerformanceTokens(ctx context.Context, slug string) (*CatalogPerformanceTokens, error) {
	if uc.performance == nil {
		return &CatalogPerformanceTokens{Range: "7d", DataStatus: "unavailable", Points: []CatalogTokenPoint{}, Cache: CacheTokenMetrics{DataStatus: "unavailable", Points: []CacheTokenPoint{}}}, nil
	}
	from, to := catalogPerformanceWindow()
	result, err := uc.performance.Tokens(ctx, strings.TrimSpace(slug), from, to)
	if result == nil {
		result = &CatalogPerformanceTokens{DataStatus: "empty", Points: []CatalogTokenPoint{}, Cache: CacheTokenMetrics{DataStatus: "empty", Points: []CacheTokenPoint{}}}
	}
	result.Range = "7d"
	return result, err
}

func (uc *CatalogUsecase) PerformanceTrends(ctx context.Context, slug string) (*CatalogPerformanceTrends, error) {
	if uc.performance == nil {
		return &CatalogPerformanceTrends{Range: "7d", DataStatus: "unavailable", BucketSeconds: 86400, Points: []CatalogPerformanceTrendPoint{}}, nil
	}
	from, to := catalogPerformanceWindow()
	result, err := uc.performance.Trends(ctx, strings.TrimSpace(slug), from, to)
	if result == nil {
		result = &CatalogPerformanceTrends{DataStatus: "empty", BucketSeconds: 86400, Points: []CatalogPerformanceTrendPoint{}}
	}
	result.Range = "7d"
	return result, err
}

func catalogPerformanceWindow() (time.Time, time.Time) {
	to := time.Now().UTC()
	return to.AddDate(0, 0, -7), to
}

// Top returns the most-used models for a window (§10.4).
func (uc *CatalogUsecase) Top(ctx context.Context, window string, limit int) ([]*CatalogModel, error) {
	switch window {
	case "7d", "30d", "90d":
	default:
		window = "30d"
	}
	if limit <= 0 || limit > 50 {
		limit = 10
	}
	return uc.repo.Top(ctx, window, limit)
}

// ChatCapable returns catalog models suitable for the in-console chat page (§9.1).
// Filters catalog to models with text output (excludes embedding-only / image /
// video generation models). The result is stable and cache-friendly; workspace
// filtering (subscription tier / routing rules) is applied at the service layer
// once product policy is defined.
func (uc *CatalogUsecase) ChatCapable(ctx context.Context) ([]*CatalogModel, string, error) {
	models, err := uc.repo.List(ctx, ModelFilter{Statuses: []string{"live"}})
	if err != nil {
		return nil, "", err
	}
	out := make([]*CatalogModel, 0, len(models))
	var defaultSlug string
	for _, m := range models {
		if !IsChatCapableModel(m) {
			continue
		}
		out = append(out, m)
		// Prefer the newest Anthropic-family model as default; fallback to first.
		if defaultSlug == "" || (strings.EqualFold(m.Family, "Anthropic") && m.PublishTimestamp > 0) {
			if defaultSlug == "" {
				defaultSlug = m.Slug
			} else if strings.EqualFold(m.Family, "Anthropic") {
				defaultSlug = m.Slug
			}
		}
	}
	return out, defaultSlug, nil
}

// isChatCapable filters out embedding-only / image / video / audio generation
// models. Chat requires text output modality and per-1M-tokens billing.
// IsChatCapableModel reports whether a catalog model can be used by the
// browser chat relay. List and send paths must share this predicate.
func IsChatCapableModel(m *CatalogModel) bool {
	if m == nil {
		return false
	}
	if m.BillingUnit != "per_1m_tokens" {
		return false
	}
	hasTextOut := false
	for _, mod := range m.ModalityOutput {
		mod = strings.ToLower(strings.TrimSpace(mod))
		if mod == "text" {
			hasTextOut = true
			continue
		}
		if mod != "" {
			// Website Chat currently renders a text SSE stream only. A model
			// advertising image/audio/video output may reject streaming or return
			// parts the client cannot represent, even when it also lists text.
			return false
		}
	}
	if !hasTextOut {
		return false
	}
	protocols := m.APIProtocols
	if len(protocols) == 0 {
		protocols = APIProtocolsForModel(m.Slug, m.Family, m.Endpoints)
	}
	for _, protocol := range protocols {
		switch strings.TrimSpace(protocol) {
		case APIProtocolOpenAIChatCompletions,
			APIProtocolOpenAIResponses,
			APIProtocolAnthropicMessages,
			APIProtocolGeminiGenerateContent:
			return true
		}
	}
	return false
}

// KeyLookupPort is the read-only slice of APIKeyRepo we need for §10.5.
type KeyLookupPort interface {
	GetBySecretHash(ctx context.Context, secretHash string) (*APIKey, error)
}

// KeyRoleLookupPort resolves the requesting member's role in the workspace.
type KeyRoleLookupPort interface {
	MemberRole(ctx context.Context, userID, workspaceID int64) (string, bool, error)
	MemberRoleByID(ctx context.Context, workspaceID, memberID int64) (string, bool, error)
}

// WorkspaceCatalogLookupPort combines only the Workspace identity facts needed
// by catalog authorization and Workspace-local price presentation.
type WorkspaceCatalogLookupPort interface {
	KeyRoleLookupPort
	WorkspaceTimezone(ctx context.Context, workspaceID int64) (string, error)
}

// SubscriptionLookupPort exposes just the subscription read used by §10.5.
type SubscriptionLookupPort interface {
	GetSubscription(ctx context.Context, workspaceID int64) (*Subscription, error)
}

// ByAPIKeyResult carries the §10.5 response.
type ByAPIKeyResult struct {
	APIKeyPrefix    string
	BillingType     string
	WorkspaceID     int64
	AvailableModels []*CatalogModel
	PlanContext     *Subscription // nil unless the key belongs to a workspace manager
}

// ByAPIKey looks up an API key by its raw secret and returns the workspace-
// scoped available model set (§10.5). plan_context is populated only when
// the key belongs to an active owner/admin/manager membership.
func (uc *CatalogUsecase) ByAPIKey(
	ctx context.Context,
	rawSecret string,
	keys KeyLookupPort,
	roles KeyRoleLookupPort,
	subs SubscriptionLookupPort,
	discounts DiscountLookupPort,
	hasher func(string) string,
) (*ByAPIKeyResult, error) {
	key, err := keys.GetBySecretHash(ctx, hasher(rawSecret))
	if err != nil {
		return nil, err
	}
	if key == nil || key.Status != APIKeyActive {
		return nil, apierr.New(apierr.InvalidCredentials, "invalid api key")
	}
	models, err := uc.repo.List(ctx, ModelFilter{Statuses: []string{"live", "preview", "beta"}})
	if err != nil {
		return nil, err
	}
	// Apply the owning workspace's discounts (possession of the key authorizes
	// the caller to see that workspace's effective pricing).
	if discounts != nil {
		if rules, derr := discounts.RulesForWorkspace(ctx, key.WorkspaceID); derr == nil && len(rules) > 0 {
			models = applyDiscounts(models, rules)
		}
	}
	// Filter by billing_type: coding_plan keys can use tokens/per_call models;
	// credit_balance keys can use any live model. We keep the full live set
	// here and let the gateway apply subscription tier restrictions at runtime.
	res := &ByAPIKeyResult{
		APIKeyPrefix:    key.SecretPrefix,
		BillingType:     key.BillingType,
		WorkspaceID:     key.WorkspaceID,
		AvailableModels: models,
	}
	// plan_context is workspace-management data; enterprise members do not receive it.
	if role, ok, _ := roles.MemberRoleByID(ctx, key.WorkspaceID, key.MemberID); ok && (role == RoleOwner || role == RoleAdmin || role == RoleManager) {
		if sub, serr := subs.GetSubscription(ctx, key.WorkspaceID); serr == nil {
			res.PlanContext = sub
		}
	}
	return res, nil
}

// applyDiscounts returns a slice where each model with a matching rule is
// replaced by a discounted COPY (shared snapshot pointers are never mutated).
func applyDiscounts(models []*CatalogModel, rules []DiscountRule) []*CatalogModel {
	out := make([]*CatalogModel, len(models))
	for i, m := range models {
		out[i] = ApplyDiscountToModel(m, ResolveDiscount(rules, m))
	}
	return out
}
