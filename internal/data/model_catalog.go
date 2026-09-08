package data

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf/live"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/outboundurl"
)

// ModelCatalogSource keeps the serving model catalog in memory, synced from the
// apigo resource center (`GET /open/third/models`, tenant API-key auth). It is
// the backing store for catalogRepo. PostgreSQL only retains a last-known-good
// recovery snapshot; ordinary reads never query it.
//
// When BaseURL or APIKey is empty the source publishes the built-in local
// catalog. Refresh implements biz.CatalogSyncer and is driven by
// biz.CatalogSyncWorker; it reads the live snapshot on every call so admin
// reload takes effect.
type ModelCatalogSource struct {
	live                     *live.Live
	httpc                    *http.Client
	log                      *log.Helper
	store                    modelCatalogSnapshotStore
	snap                     atomic.Pointer[catalogSnapshot]
	diagnostics              atomic.Pointer[biz.CatalogSyncDiagnostics]
	skipURLValidationForTest bool
}

type modelCatalogSnapshotStore interface {
	Load(context.Context) ([]*biz.CatalogModel, error)
	Save(context.Context, []*biz.CatalogModel) error
}

// catalogSnapshot is an immutable, atomically-swapped view of the catalog.
type catalogSnapshot struct {
	models []*biz.CatalogModel // newest-first
	bySlug map[string]*biz.CatalogModel
}

// NewModelCatalogSource builds the in-memory catalog source. The initial
// snapshot is empty; the sync worker fills it on startup.
func NewModelCatalogSource(l *live.Live, logger log.Logger) *ModelCatalogSource {
	s := &ModelCatalogSource{
		live:  l,
		httpc: outboundurl.NewModelCatalogClient(&http.Client{Timeout: 10 * time.Second}),
		log:   log.NewHelper(logger),
	}
	s.snap.Store(&catalogSnapshot{bySlug: map[string]*biz.CatalogModel{}})
	s.diagnostics.Store(&biz.CatalogSyncDiagnostics{})
	return s
}

// NewPersistentModelCatalogSource adds the PostgreSQL last-known-good snapshot
// used only to warm an empty in-memory catalog when the primary source is down.
func NewPersistentModelCatalogSource(l *live.Live, d *Data, logger log.Logger) *ModelCatalogSource {
	s := NewModelCatalogSource(l, logger)
	s.store = newPostgresModelCatalogSnapshotStore(d)
	return s
}

func (s *ModelCatalogSource) settings() (baseURL, apiKey string, timeout time.Duration, assumeTextOutput bool) {
	timeout = 10 * time.Second
	if s.live == nil {
		return
	}
	snap := s.live.Snapshot()
	if snap == nil {
		return
	}
	baseURL = strings.TrimRight(strings.TrimSpace(snap.ModelCatalog.BaseURL), "/")
	apiKey = strings.TrimSpace(snap.ModelCatalog.APIKey)
	if snap.ModelCatalog.TimeoutMS > 0 {
		timeout = time.Duration(snap.ModelCatalog.TimeoutMS) * time.Millisecond
	}
	if snap.ModelCatalog.AssumeTextOutputWhenMissing != nil {
		assumeTextOutput = *snap.ModelCatalog.AssumeTextOutputWhenMissing
	}
	return
}

// RefreshInterval returns the current live cadence, defaulting to 15 minutes
// for blank or invalid operator input.
func (s *ModelCatalogSource) RefreshInterval() time.Duration {
	const fallback = 15 * time.Minute
	if s.live == nil {
		return fallback
	}
	snap := s.live.Snapshot()
	if snap == nil {
		return fallback
	}
	interval, err := time.ParseDuration(strings.TrimSpace(snap.ModelCatalog.RefreshInterval))
	if err != nil || interval <= 0 {
		return fallback
	}
	return interval
}

// Refresh fetches the Resource Center catalog, maps it, and atomically swaps
// the in-memory snapshot. Model discovery deliberately never calls the
// inference gateway: Platform is the only model-catalog authority. On primary
// catalog fetch/parse failure the previous snapshot is retained; on cold start
// a PostgreSQL last-known-good snapshot may be published for recovery.
func (s *ModelCatalogSource) Refresh(ctx context.Context) error {
	s.setCatalogSyncDiagnostics(nil)
	baseURL, apiKey, timeout, assumeTextOutput := s.settings()
	source := "resource_center"
	var models []*biz.CatalogModel
	var refreshErr error
	validated := false
	if baseURL == "" || apiKey == "" {
		mock := mockUpstreamModels()
		applyLegacyUpstreamPricingMetadata(mock, "UTC")
		models = mapUpstreamModels(mock)
		source = "built_in_mock"
	} else {
		if !s.skipURLValidationForTest {
			if _, err := outboundurl.ValidateModelCatalogBaseURL(baseURL); err != nil {
				return fmt.Errorf("model catalog URL rejected: %w", err)
			}
		}
		ups, primaryErr := s.fetch(ctx, baseURL, apiKey, timeout)
		if primaryErr == nil {
			var skipped []biz.CatalogInvalidRow
			models, skipped = mapUpstreamModelsWithDiagnostics(ups)
			s.setCatalogSyncDiagnostics(skipped)
			if len(skipped) > 0 {
				s.log.Warnw(
					"msg", "model_catalog_models_skipped",
					"count", len(skipped),
					"models", skipped,
				)
			}
			if len(models) == 0 {
				primaryErr = fmt.Errorf("resource center /open/third/models returned no valid models")
			} else if err := validateCatalogModels(models); err != nil {
				primaryErr = err
			} else {
				validated = true
			}
		}
		if primaryErr != nil {
			if len(s.snapshot().models) > 0 || s.store == nil {
				return primaryErr
			}
			var err error
			models, err = s.loadRecoverySnapshot(ctx, primaryErr)
			if err != nil {
				return err
			}
			source = "persisted_snapshot"
			refreshErr = primaryErr
		}
	}
	if !validated {
		if err := validateCatalogModels(models); err != nil {
			if refreshErr != nil {
				return errors.Join(refreshErr, fmt.Errorf("%s catalog validation failed: %w", source, err))
			}
			return fmt.Errorf("%s catalog validation failed: %w", source, err)
		}
	}
	if source == "resource_center" && s.store != nil {
		if saveErr := s.store.Save(ctx, models); saveErr != nil {
			s.log.Warnw("msg", "model_catalog_snapshot_save_failed", "err", saveErr)
		}
	}

	availableCatalog := make([]*biz.CatalogModel, 0, len(models))
	bySlug := make(map[string]*biz.CatalogModel, len(models))
	for _, model := range models {
		if model == nil || model.Slug == "" {
			continue
		}
		cm := *model
		normalizeLegacyCatalogPricingMetadata(&cm)
		previousFamily := cm.Family
		cm.Family = normalizeKnownFamily(cm.Slug, cm.Family)
		if cm.Family != previousFamily || len(cm.APIProtocols) == 0 {
			cm.APIProtocols = biz.APIProtocolsForModel(cm.Slug, cm.Family, cm.Endpoints)
		}
		applyTextOutputCompatibility(&cm, assumeTextOutput)
		availableCatalog = append(availableCatalog, &cm)
		bySlug[cm.Slug] = &cm
	}
	sort.SliceStable(availableCatalog, func(i, j int) bool {
		return availableCatalog[i].PublishTimestamp > availableCatalog[j].PublishTimestamp
	})

	s.snap.Store(&catalogSnapshot{models: availableCatalog, bySlug: bySlug})
	s.log.Infow("msg", "model_catalog_synced", "count", len(availableCatalog), "source", source)
	return refreshErr
}

func applyTextOutputCompatibility(model *biz.CatalogModel, assumeWhenMissing bool) {
	if model == nil {
		return
	}
	hasTextOutput := containsExact(model.ModalityOutput, "text")
	if len(model.ModalityOutput) == 0 &&
		assumeWhenMissing &&
		hasChatProtocol(model.APIProtocols) &&
		!hasExplicitNonTextIdentity(model.Slug) {
		model.ModalityOutput = []string{"text"}
		hasTextOutput = true
	}
	if hasTextOutput && !containsExact(model.Capabilities, "text") {
		model.Capabilities = append(append([]string(nil), model.Capabilities...), "text")
	}
}

func hasChatProtocol(protocols []string) bool {
	for _, protocol := range protocols {
		switch strings.TrimSpace(protocol) {
		case biz.APIProtocolOpenAIChatCompletions,
			biz.APIProtocolOpenAIResponses,
			biz.APIProtocolAnthropicMessages,
			biz.APIProtocolGeminiGenerateContent:
			return true
		}
	}
	return false
}

func hasExplicitNonTextIdentity(slug string) bool {
	parts := strings.FieldsFunc(strings.ToLower(strings.TrimSpace(slug)), func(r rune) bool {
		switch r {
		case '-', '_', '.', '/', ':':
			return true
		default:
			return false
		}
	})
	for _, part := range parts {
		switch part {
		case "image", "imagen", "audio", "video", "embedding", "embeddings", "speech", "tts":
			return true
		}
	}
	return false
}

func validateCatalogModels(models []*biz.CatalogModel) error {
	for _, model := range models {
		if err := validateCatalogModel(model); err != nil {
			return fmt.Errorf("resource center model %q rejected: %w", modelSlugForError(model), err)
		}
	}
	return nil
}

func validateCatalogModel(model *biz.CatalogModel) error {
	if model == nil || strings.TrimSpace(model.Slug) == "" {
		return errors.New("missing id")
	}
	if strings.TrimSpace(model.Family) == "" {
		return errors.New("missing family")
	}
	if err := biz.ValidatePricingTimeZone(model.PricingTimeZone); err != nil {
		return fmt.Errorf("invalid pricing time zone %q: %w", model.PricingTimeZone, err)
	}
	if _, err := biz.ParsePricingUTCOffset(model.PricingUTCOffset); err != nil {
		return fmt.Errorf("invalid pricing UTC offset %q: %w", model.PricingUTCOffset, err)
	}
	if err := biz.ValidateModelPricing(model); err != nil {
		return fmt.Errorf("pricing rejected: %w", err)
	}
	return nil
}

func modelSlugForError(model *biz.CatalogModel) string {
	if model == nil || strings.TrimSpace(model.Slug) == "" {
		return "<missing>"
	}
	return model.Slug
}

func (s *ModelCatalogSource) loadRecoverySnapshot(ctx context.Context, primaryErr error) ([]*biz.CatalogModel, error) {
	models, loadErr := s.store.Load(ctx)
	if loadErr != nil {
		return nil, errors.Join(primaryErr, fmt.Errorf("load persisted model catalog: %w", loadErr))
	}
	if len(models) == 0 {
		return nil, primaryErr
	}
	for _, model := range models {
		normalizeLegacyCatalogPricingMetadata(model)
	}
	return models, nil
}

// snapshot returns the current (never nil) snapshot.
func (s *ModelCatalogSource) snapshot() *catalogSnapshot {
	if snap := s.snap.Load(); snap != nil {
		return snap
	}
	return &catalogSnapshot{bySlug: map[string]*biz.CatalogModel{}}
}

func mapUpstreamModels(ups []upstreamModel) []*biz.CatalogModel {
	models, _ := mapUpstreamModelsWithDiagnostics(ups)
	return models
}

func mapUpstreamModelsWithDiagnostics(ups []upstreamModel) ([]*biz.CatalogModel, []biz.CatalogInvalidRow) {
	models := make([]*biz.CatalogModel, 0, len(ups))
	skipped := make([]biz.CatalogInvalidRow, 0)
	for i := range ups {
		if strings.TrimSpace(ups[i].ID) == "" {
			skipped = append(skipped, biz.CatalogInvalidRow{Model: fmt.Sprintf("row[%d]", i), Reason: "missing id"})
			continue
		}
		cm := mapUpstreamModel(&ups[i])
		if cm == nil || cm.Slug == "" {
			continue
		}
		if strings.TrimSpace(cm.Family) == "" {
			skipped = append(skipped, biz.CatalogInvalidRow{Model: cm.Slug, Reason: "missing family"})
			continue
		}
		if err := validateCatalogModel(cm); err != nil {
			skipped = append(skipped, biz.CatalogInvalidRow{Model: cm.Slug, Reason: err.Error()})
			continue
		}
		models = append(models, cm)
	}
	return models, skipped
}

func (s *ModelCatalogSource) setCatalogSyncDiagnostics(rows []biz.CatalogInvalidRow) {
	copyRows := append([]biz.CatalogInvalidRow(nil), rows...)
	s.diagnostics.Store(&biz.CatalogSyncDiagnostics{InvalidRows: copyRows})
}

// CatalogSyncDiagnostics returns a defensive copy of the latest primary
// mapping diagnostics so worker-side notification formatting cannot mutate it.
func (s *ModelCatalogSource) CatalogSyncDiagnostics() biz.CatalogSyncDiagnostics {
	current := s.diagnostics.Load()
	if current == nil {
		return biz.CatalogSyncDiagnostics{}
	}
	return biz.CatalogSyncDiagnostics{InvalidRows: append([]biz.CatalogInvalidRow(nil), current.InvalidRows...)}
}

func (s *ModelCatalogSource) fetch(ctx context.Context, baseURL, apiKey string, timeout time.Duration) ([]upstreamModel, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/open/third/models", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Accept", "application/json")

	client := s.httpc
	if timeout > 0 && timeout != client.Timeout {
		cloned := *client
		cloned.Timeout = timeout
		client = &cloned
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("resource center /open/third/models returned %d: %s", resp.StatusCode, truncate(string(body), 256))
	}
	return parseUpstreamModels(body)
}

// parseUpstreamModels tolerates both the enveloped resource-center response
// ({code,message,data,success}) and the raw documented form ({total,data:[]}
// or a bare [] array). data may itself be an object ({total,data:[]}) or array.
func parseUpstreamModels(body []byte) ([]upstreamModel, error) {
	var env struct {
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Success *bool           `json:"success"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &env); err == nil && (env.Success != nil || env.Code != 0) {
		if env.Code != 0 && env.Code != 200 {
			return nil, fmt.Errorf("resource center error %d: %s", env.Code, env.Message)
		}
		return parseModelsPayload(env.Data)
	}
	return parseModelsPayload(body)
}

func parseModelsPayload(raw []byte) ([]upstreamModel, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil, nil
	}
	if raw[0] == '[' {
		var arr []upstreamModel
		if err := json.Unmarshal(raw, &arr); err != nil {
			return nil, fmt.Errorf("decode /open/third/models list: %w", err)
		}
		applyLegacyUpstreamPricingMetadata(arr, "UTC")
		return arr, nil
	}
	var obj upstreamModelsResponse
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, fmt.Errorf("decode /open/third/models object: %w", err)
	}
	applyLegacyUpstreamPricingMetadata(obj.Data, obj.LegacyPricingTimeZone)
	return obj.Data, nil
}

func applyLegacyUpstreamPricingMetadata(models []upstreamModel, zone string) {
	zone = strings.TrimSpace(zone)
	for i := range models {
		if strings.TrimSpace(models[i].PricingTimeZone) != "" {
			continue
		}
		legacy := strings.TrimSpace(models[i].PricingUTCOffset) == ""
		for _, price := range models[i].TimeRangePrices {
			legacy = legacy && len(price.Weekdays) == 0
		}
		if !legacy {
			continue
		}
		legacyZone := zone
		if legacyZone == "" {
			legacyZone = "UTC"
		}
		models[i].PricingTimeZone = legacyZone
		if legacyZone == "UTC" {
			models[i].PricingUTCOffset = "+00:00"
		}
		for j := range models[i].TimeRangePrices {
			if len(models[i].TimeRangePrices[j].Weekdays) == 0 {
				models[i].TimeRangePrices[j].Weekdays = []int{1, 2, 3, 4, 5, 6, 7}
			}
		}
	}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// ─── upstream DTOs (apigo resource center /open/third/models) ────────────────

type upstreamModelsResponse struct {
	Total                 int             `json:"total"`
	LegacyPricingTimeZone string          `json:"pricingTimeZone"`
	Data                  []upstreamModel `json:"data"`
}

type upstreamModel struct {
	ID                 string                   `json:"id"`
	Name               string                   `json:"name"`
	Family             *string                  `json:"family"`
	LegacyFamily       *string                  `json:"vendor"`
	Description        *string                  `json:"description"`
	Endpoints          []string                 `json:"endpoints"`
	InputCapabilities  []string                 `json:"inputCapabilities"`
	OutputCapabilities []string                 `json:"outputCapabilities"`
	KnowledgeCutoff    *string                  `json:"knowledgeCutoff"`
	Tags               []string                 `json:"tags"`
	MeasurementUnit    string                   `json:"measurementUnit"`
	Pricing            upstreamPricing          `json:"pricing"`
	TimeRangePrices    []upstreamTimeRangePrice `json:"timeRangePrices"`
	PricingTimeZone    string                   `json:"timeZone"`
	PricingUTCOffset   string                   `json:"utcOffset"`
	PublishDatetime    int64                    `json:"publishDatetime"`
	ContextWindow      *int                     `json:"contextWindow"`
	MaxInputTokens     *int                     `json:"maxInputTokens"`
	MaxOutputTokens    *int                     `json:"maxOutputTokens"`
}

type upstreamTimeRangePrice struct {
	RangeGroupID string          `json:"rangeGroupId"`
	Name         string          `json:"name"`
	Weekdays     []int           `json:"weekdays"`
	StartMinute  int             `json:"startMinute"`
	EndMinute    int             `json:"endMinute"`
	Pricing      upstreamPricing `json:"pricing"`
}

// upstreamPricing carries every documented price field; only configured ones are
// present. All prices are USD per `measurementUnit` (currently fixed "1M").
type upstreamPricing struct {
	PromptTokensPrice             *money.Decimal            `json:"promptTokensPrice"`
	CompletionTokensPrice         *money.Decimal            `json:"completionTokensPrice"`
	PromptTokensCachedTokensPrice *money.Decimal            `json:"promptTokensCachedTokensPrice"`
	OutputCachedTokensPrice       *money.Decimal            `json:"outputCachedTokensPrice"`
	InputAudioTokensPrice         *money.Decimal            `json:"inputAudioTokensPrice"`
	OutputAudioTokensPrice        *money.Decimal            `json:"outputAudioTokensPrice"`
	Ephemeral5mTokensPrice        *money.Decimal            `json:"ephemeral5mTokensPrice"`
	Ephemeral1hTokensPrice        *money.Decimal            `json:"ephemeral1hTokensPrice"`
	CacheReadTokensPrice          *money.Decimal            `json:"cacheReadTokensPrice"`
	CacheWriteTokensPrice         *money.Decimal            `json:"cacheWriteTokensPrice"`
	ThoughtsTokensPrice           *money.Decimal            `json:"thoughtsTokensPrice"`
	TextTokensPrice               *money.Decimal            `json:"textTokensPrice"`
	ImageTokensPrice              *money.Decimal            `json:"imageTokensPrice"`
	OutputTextTokensPrice         *money.Decimal            `json:"outputTextTokensPrice"`
	OutputImageTokensPrice        *money.Decimal            `json:"outputImageTokensPrice"`
	AboveThreshold                *upstreamThresholdPricing `json:"aboveThreshold"`
	Unit                          string                    `json:"unit"`
}

type upstreamThresholdPricing struct {
	ThresholdTokens               *int64         `json:"thresholdTokens"`
	PromptTokensPrice             *money.Decimal `json:"promptTokensPrice"`
	PromptTokensCachedTokensPrice *money.Decimal `json:"promptTokensCachedTokensPrice"`
	ImageTokensPrice              *money.Decimal `json:"imageTokensPrice"`
	InputAudioTokensPrice         *money.Decimal `json:"inputAudioTokensPrice"`
	CompletionTokensPrice         *money.Decimal `json:"completionTokensPrice"`
	CacheWriteTokensPrice         *money.Decimal `json:"cacheWriteTokensPrice"`
}

// ─── mapping upstream → biz.CatalogModel ─────────────────────────────────────

func mapUpstreamModel(u *upstreamModel) *biz.CatalogModel {
	if u == nil {
		return nil
	}
	family := ""
	if u.Family != nil {
		family = strings.TrimSpace(*u.Family)
	}
	if family == "" && u.LegacyFamily != nil {
		family = strings.TrimSpace(*u.LegacyFamily)
	}
	family = normalizeKnownFamily(u.ID, family)
	ctxWindow := 0
	if u.ContextWindow != nil {
		ctxWindow = *u.ContextWindow
	}
	maxIn := 0
	if u.MaxInputTokens != nil {
		maxIn = *u.MaxInputTokens
	}
	maxOut := 0
	if u.MaxOutputTokens != nil {
		maxOut = *u.MaxOutputTokens
	}
	knowledgeCutoff := ""
	if u.KnowledgeCutoff != nil {
		knowledgeCutoff = strings.TrimSpace(*u.KnowledgeCutoff)
	}
	description := ""
	if u.Description != nil {
		description = strings.TrimSpace(*u.Description)
	}
	headline, items := mapPricing(&u.Pricing)
	timeRangePrices := make([]biz.CatalogTimeRangePrice, 0, len(u.TimeRangePrices))
	for _, timeRange := range u.TimeRangePrices {
		rangeHeadline, rangeItems := mapPricing(&timeRange.Pricing)
		timeRangePrices = append(timeRangePrices, biz.CatalogTimeRangePrice{
			RangeGroupID:    strings.TrimSpace(timeRange.RangeGroupID),
			Name:            strings.TrimSpace(timeRange.Name),
			Weekdays:        append([]int(nil), timeRange.Weekdays...),
			StartMinute:     timeRange.StartMinute,
			EndMinute:       timeRange.EndMinute,
			PricingHeadline: rangeHeadline,
			PriceItems:      rangeItems,
		})
	}
	sort.SliceStable(timeRangePrices, func(i, j int) bool {
		return timeRangePrices[i].StartMinute < timeRangePrices[j].StartMinute
	})
	return &biz.CatalogModel{
		Slug:             strings.TrimSpace(u.ID),
		Family:           family,
		APIProtocols:     biz.APIProtocolsForModel(u.ID, family, u.Endpoints),
		Name:             strings.TrimSpace(u.Name),
		Description:      description,
		Endpoints:        append([]string(nil), u.Endpoints...),
		Tags:             append([]string(nil), u.Tags...),
		KnowledgeCutoff:  knowledgeCutoff,
		MaxInputTokens:   maxIn,
		MaxOutputTokens:  maxOut,
		Capabilities:     lowerAll(u.Tags),
		ModalityInput:    lowerAll(u.InputCapabilities),
		ModalityOutput:   lowerAll(u.OutputCapabilities),
		ContextWindow:    ctxWindow,
		Status:           "live", // upstream declares no lifecycle; all fetched = live
		PublishTimestamp: u.PublishDatetime,
		BillingUnit:      "per_1m_tokens", // measurementUnit is fixed "1M"
		PricingHeadline:  headline,
		PriceItems:       items,
		PricingTimeZone:  u.PricingTimeZone,
		PricingUTCOffset: u.PricingUTCOffset,
		TimeRangePrices:  timeRangePrices,
	}
}

func normalizeKnownFamily(slug, family string) string {
	candidateFamily := strings.TrimSpace(family)
	if canonical, ok := knownFamilyAliases[strings.ToLower(candidateFamily)]; ok {
		return canonical
	}
	if candidateFamily != "" && !strings.EqualFold(candidateFamily, "Other") {
		return family
	}
	identity := strings.ToLower(strings.TrimSpace(slug))
	for _, rule := range knownFamilyIdentityRules {
		if hasStableModelPrefix(identity, rule.prefix) ||
			(rule.allowNumberedSuffix && hasNumberedModelPrefix(identity, rule.prefix)) {
			return rule.family
		}
	}
	return family
}

var knownFamilyAliases = map[string]string{
	"moonshot ai": "Moonshot",
}

var knownFamilyIdentityRules = []struct {
	prefix              string
	family              string
	allowNumberedSuffix bool
}{
	{prefix: "gpt", family: "OpenAI"},
	{prefix: "claude", family: "Anthropic"},
	{prefix: "gemini", family: "Google"},
	{prefix: "deepseek", family: "DeepSeek"},
	{prefix: "qwen", family: "Alibaba", allowNumberedSuffix: true},
	{prefix: "glm", family: "Zhipu AI"},
	{prefix: "grok", family: "xAI"},
	{prefix: "kimi", family: "Moonshot"},
	{prefix: "moonshot", family: "Moonshot"},
	{prefix: "minimax", family: "MiniMax"},
	{prefix: "abab", family: "MiniMax", allowNumberedSuffix: true},
	{prefix: "doubao", family: "ByteDance"},
}

func hasNumberedModelPrefix(identity, prefix string) bool {
	if !strings.HasPrefix(identity, prefix) || len(identity) == len(prefix) {
		return false
	}
	return identity[len(prefix)] >= '0' && identity[len(prefix)] <= '9'
}

func hasStableModelPrefix(identity, prefix string) bool {
	if identity == prefix {
		return true
	}
	if !strings.HasPrefix(identity, prefix) || len(identity) == len(prefix) {
		return false
	}
	switch identity[len(prefix)] {
	case '.', '/', ':', '_', ' ', '-':
		return true
	default:
		return false
	}
}

type mappedPriceItem struct {
	ID        string        `json:"id"`
	Price     money.Decimal `json:"price"`
	Unit      string        `json:"unit"`
	Tags      []string      `json:"tags"`
	Condition string        `json:"condition,omitempty"`
}

// mapPricing derives the platform's pricing_headline object + price_items list
// (both emitted verbatim to the frontend) from the upstream USD-per-1M prices.
func mapPricing(p *upstreamPricing) (json.RawMessage, json.RawMessage) {
	headline := map[string]any{}
	if p.PromptTokensPrice != nil {
		headline["input_usd_per_1m"] = *p.PromptTokensPrice
		headline["effective_input_usd_per_1m"] = *p.PromptTokensPrice
	}
	if p.CompletionTokensPrice != nil {
		headline["output_usd_per_1m"] = *p.CompletionTokensPrice
		headline["effective_output_usd_per_1m"] = *p.CompletionTokensPrice
	}
	if p.ThoughtsTokensPrice != nil {
		headline["reasoning_usd_per_1m"] = *p.ThoughtsTokensPrice
	}
	if p.Ephemeral5mTokensPrice != nil {
		headline["cache_write_5m_usd_per_1m"] = *p.Ephemeral5mTokensPrice
	}
	if p.Ephemeral1hTokensPrice != nil {
		headline["cache_write_1h_usd_per_1m"] = *p.Ephemeral1hTokensPrice
	}
	if p.CacheWriteTokensPrice != nil {
		headline["cache_write_usd_per_1m"] = *p.CacheWriteTokensPrice
	}
	switch {
	case p.CacheReadTokensPrice != nil:
		headline["cached_input_usd_per_1m"] = *p.CacheReadTokensPrice
	case p.PromptTokensCachedTokensPrice != nil:
		headline["cached_input_usd_per_1m"] = *p.PromptTokensCachedTokensPrice
	}
	if tier := p.AboveThreshold; tier != nil && tier.ThresholdTokens != nil {
		above := map[string]any{"threshold_tokens": *tier.ThresholdTokens}
		if tier.PromptTokensPrice != nil {
			above["input_usd_per_1m"] = *tier.PromptTokensPrice
		}
		if tier.PromptTokensCachedTokensPrice != nil {
			above["cached_input_usd_per_1m"] = *tier.PromptTokensCachedTokensPrice
		}
		if tier.CompletionTokensPrice != nil {
			above["output_usd_per_1m"] = *tier.CompletionTokensPrice
		}
		if tier.ImageTokensPrice != nil {
			above["input_image_usd_per_1m"] = *tier.ImageTokensPrice
		}
		if tier.InputAudioTokensPrice != nil {
			above["input_audio_usd_per_1m"] = *tier.InputAudioTokensPrice
		}
		if tier.CacheWriteTokensPrice != nil {
			above["cache_write_usd_per_1m"] = *tier.CacheWriteTokensPrice
		}
		headline["above_threshold"] = above
	}

	items := make([]mappedPriceItem, 0, 6)
	add := func(id string, v *money.Decimal, tags ...string) {
		if v != nil {
			items = append(items, mappedPriceItem{ID: id, Price: *v, Unit: "/1M", Tags: tags})
		}
	}
	add("input", p.PromptTokensPrice, "input", "required")
	add("output", p.CompletionTokensPrice, "output", "required")
	add("cache_read", p.CacheReadTokensPrice, "cache_read", "optional")
	add("cached_input", p.PromptTokensCachedTokensPrice, "cached_input", "optional")
	add("cached_output", p.OutputCachedTokensPrice, "cached_output", "optional")
	add("cache_write_5m", p.Ephemeral5mTokensPrice, "cache_write", "optional")
	add("cache_write_1h", p.Ephemeral1hTokensPrice, "cache_write", "optional")
	add("cache_write", p.CacheWriteTokensPrice, "cache_write", "optional")
	add("input_audio", p.InputAudioTokensPrice, "input", "audio", "optional")
	add("output_audio", p.OutputAudioTokensPrice, "output", "audio", "optional")
	add("thoughts", p.ThoughtsTokensPrice, "reasoning", "optional")
	add("input_text", p.TextTokensPrice, "input", "text", "optional")
	add("image", p.ImageTokensPrice, "image", "optional")
	add("output_text", p.OutputTextTokensPrice, "output", "text", "optional")
	add("output_image", p.OutputImageTokensPrice, "output", "image", "optional")
	if tier := p.AboveThreshold; tier != nil && tier.ThresholdTokens != nil {
		condition := fmt.Sprintf("input_tokens > %d", *tier.ThresholdTokens)
		addAbove := func(id string, v *money.Decimal, tags ...string) {
			if v != nil {
				items = append(items, mappedPriceItem{ID: id, Price: *v, Unit: "/1M", Tags: tags, Condition: condition})
			}
		}
		addAbove("input_above_threshold", tier.PromptTokensPrice, "input", "long_context", "optional")
		addAbove("cached_input_above_threshold", tier.PromptTokensCachedTokensPrice, "cached_input", "long_context", "optional")
		addAbove("output_above_threshold", tier.CompletionTokensPrice, "output", "long_context", "optional")
		addAbove("input_image_above_threshold", tier.ImageTokensPrice, "input", "image", "long_context", "optional")
		addAbove("input_audio_above_threshold", tier.InputAudioTokensPrice, "input", "audio", "long_context", "optional")
		addAbove("cache_write_above_threshold", tier.CacheWriteTokensPrice, "cache_write", "long_context", "optional")
	}

	hb, _ := json.Marshal(headline)
	ib, _ := json.Marshal(items)
	return hb, ib
}

// lowerAll lowercases + trims each entry (e.g. "Text" → "text"), dropping blanks.
func lowerAll(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.ToLower(strings.TrimSpace(s))
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

func mockDecimalPtr(coefficient int64, scale uint8) *money.Decimal {
	value := money.DecimalFromCoefficient(coefficient, scale)
	return &value
}
func mockIntPtr(v int) *int          { return &v }
func mockInt64Ptr(v int64) *int64    { return &v }
func mockStringPtr(v string) *string { return &v }

// mockUpstreamModels is the deterministic local catalog used when the
// Resource Center integration is intentionally left unconfigured.
func mockUpstreamModels() []upstreamModel {
	return []upstreamModel{
		{
			ID: "gpt-4.1", Name: "GPT-4.1", Family: mockStringPtr("OpenAI"),
			Description:        mockStringPtr("General purpose text model"),
			Endpoints:          []string{"/v1/chat/completions", "/v1/responses"},
			InputCapabilities:  []string{"Text", "Image"},
			OutputCapabilities: []string{"Text"},
			KnowledgeCutoff:    mockStringPtr("2025-06-01"),
			Tags:               []string{"fast", "vision", "tools"},
			MeasurementUnit:    "1M",
			Pricing: upstreamPricing{
				PromptTokensPrice: mockDecimalPtr(2, 0), CompletionTokensPrice: mockDecimalPtr(8, 0),
				CacheReadTokensPrice: mockDecimalPtr(5, 1), Unit: "1M",
			},
			PublishDatetime: 1782965533, ContextWindow: mockIntPtr(1000000),
			MaxInputTokens: mockIntPtr(1000000), MaxOutputTokens: mockIntPtr(32000),
		},
		{
			ID: "claude-opus-4-6", Name: "Claude Opus 4.6", Family: mockStringPtr("Anthropic"),
			Description:        mockStringPtr("Frontier reasoning model"),
			Endpoints:          []string{"/v1/messages"},
			InputCapabilities:  []string{"Text", "Image"},
			OutputCapabilities: []string{"Text"},
			KnowledgeCutoff:    mockStringPtr("2025-03-01"),
			Tags:               []string{"reasoning", "vision", "tools", "cached"},
			MeasurementUnit:    "1M",
			Pricing: upstreamPricing{
				PromptTokensPrice: mockDecimalPtr(5, 0), CompletionTokensPrice: mockDecimalPtr(25, 0),
				CacheReadTokensPrice: mockDecimalPtr(5, 1), Ephemeral5mTokensPrice: mockDecimalPtr(625, 2),
				Ephemeral1hTokensPrice: mockDecimalPtr(10, 0), Unit: "1M",
			},
			PublishDatetime: 1782965000, ContextWindow: mockIntPtr(200000),
			MaxInputTokens: mockIntPtr(200000), MaxOutputTokens: mockIntPtr(64000),
		},
		{
			ID: "gemini-3-pro", Name: "Gemini 3 Pro", Family: mockStringPtr("Google"),
			Description:        mockStringPtr("Long-context multimodal model"),
			Endpoints:          []string{"/v1/models/{model}:generateContent"},
			InputCapabilities:  []string{"Text", "Image", "Audio"},
			OutputCapabilities: []string{"Text"},
			KnowledgeCutoff:    mockStringPtr("2025-04-01"),
			Tags:               []string{"long-context", "vision", "tools"},
			MeasurementUnit:    "1M",
			Pricing: upstreamPricing{
				PromptTokensPrice: mockDecimalPtr(2, 0), CompletionTokensPrice: mockDecimalPtr(12, 0),
				CacheReadTokensPrice: mockDecimalPtr(5, 1), Unit: "1M",
				AboveThreshold: &upstreamThresholdPricing{
					ThresholdTokens:       mockInt64Ptr(200000),
					PromptTokensPrice:     mockDecimalPtr(4, 0),
					CompletionTokensPrice: mockDecimalPtr(18, 0),
				},
			},
			PublishDatetime: 1782964000, ContextWindow: mockIntPtr(1000000),
			MaxInputTokens: mockIntPtr(1000000), MaxOutputTokens: mockIntPtr(65000),
		},
		{
			ID: "deepseek-v3", Name: "DeepSeek V3", Family: mockStringPtr("DeepSeek"),
			Description:        mockStringPtr("Cost-efficient text model"),
			Endpoints:          []string{"/v1/chat/completions"},
			InputCapabilities:  []string{"Text"},
			OutputCapabilities: []string{"Text"},
			Tags:               []string{"fast", "cheap"},
			MeasurementUnit:    "1M",
			Pricing: upstreamPricing{
				PromptTokensPrice: mockDecimalPtr(27, 2), CompletionTokensPrice: mockDecimalPtr(11, 1),
				CacheReadTokensPrice: mockDecimalPtr(7, 2), Unit: "1M",
			},
			PublishDatetime: 1782963000, ContextWindow: mockIntPtr(128000),
			MaxInputTokens: mockIntPtr(128000), MaxOutputTokens: mockIntPtr(8000),
		},
		{
			ID: "text-embedding-4", Name: "Text Embedding 4", Family: mockStringPtr("OpenAI"),
			Description:        mockStringPtr("Text embedding model"),
			Endpoints:          []string{"/v1/embeddings"},
			InputCapabilities:  []string{"Text"},
			OutputCapabilities: []string{"Text"},
			Tags:               []string{"embedding"},
			MeasurementUnit:    "1M",
			Pricing: upstreamPricing{
				PromptTokensPrice: mockDecimalPtr(3, 2), Unit: "1M",
			},
			PublishDatetime: 1782962000, ContextWindow: mockIntPtr(8192),
			MaxInputTokens: mockIntPtr(8192),
		},
	}
}
