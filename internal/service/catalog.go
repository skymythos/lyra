package service

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
	"github.com/apigo-labs/gateway-control-plane/pkg/crypto"
)

// CatalogService exposes the public model-catalog handlers (§10).
type CatalogService struct {
	uc         *biz.CatalogUsecase
	access     workspaceCatalogAccess
	keys       biz.KeyLookupPort
	workspaces biz.WorkspaceCatalogLookupPort
	subs       biz.SubscriptionLookupPort
	discounts  biz.DiscountLookupPort
	rateLim    RateLimiter
	now        func() time.Time
}

type workspaceCatalogAccess interface {
	AuthorizedVirtualModels(context.Context, int64, biz.ModelFilter) ([]*biz.CatalogModel, error)
	AuthorizedVirtualModel(context.Context, int64, string) (*biz.CatalogModel, error)
}

// RateLimiter is a per-key/window token check (§0.7 basic model).
type RateLimiter interface {
	Allow(ctx context.Context, key string, limit int, window time.Duration) (bool, error)
}

// NewCatalogService constructs the catalog service.
func NewCatalogService(uc *biz.CatalogUsecase, access *biz.ModelAccessResolver, keys biz.KeyLookupPort, workspaces biz.WorkspaceCatalogLookupPort, subs biz.SubscriptionLookupPort, discounts biz.DiscountLookupPort, rl RateLimiter) *CatalogService {
	var catalogAccess workspaceCatalogAccess
	if access != nil {
		catalogAccess = access
	}
	return &CatalogService{uc: uc, access: catalogAccess, keys: keys, workspaces: workspaces, subs: subs, discounts: discounts, rateLim: rl, now: time.Now}
}

type catalogViewerScope struct {
	workspaceID int64
	timezone    string
	scoped      bool
}

func (s *CatalogService) viewerScope(ctx transporthttp.Context) catalogViewerScope {
	wsEnc := strings.TrimSpace(ctx.Query().Get("workspace_id"))
	if wsEnc == "" || s.workspaces == nil {
		return catalogViewerScope{}
	}
	userID, err := userIDFromCtx(ctx)
	if err != nil || userID <= 0 {
		return catalogViewerScope{}
	}
	wsID, err := idcodec.Decode(idcodec.PrefixWorkspace, wsEnc)
	if err != nil {
		return catalogViewerScope{}
	}
	if _, ok, err := s.workspaces.MemberRole(ctx, userID, wsID); err != nil || !ok {
		return catalogViewerScope{}
	}
	timezone, _ := s.workspaces.WorkspaceTimezone(ctx, wsID)
	return catalogViewerScope{workspaceID: wsID, timezone: timezone, scoped: true}
}

// applyViewerPricing rewrites model pricing for a previously resolved
// Workspace member scope. Anonymous and non-member callers keep official prices.
func (s *CatalogService) applyViewerPricing(ctx transporthttp.Context, models []*biz.CatalogModel, scope catalogViewerScope) []*biz.CatalogModel {
	if !scope.scoped || s.discounts == nil {
		return models
	}
	rules, lerr := s.discounts.RulesForWorkspace(ctx, scope.workspaceID)
	if lerr != nil || len(rules) == 0 {
		return models
	}
	out := make([]*biz.CatalogModel, len(models))
	for i, m := range models {
		out[i] = biz.ApplyDiscountToModel(m, biz.ResolveDiscount(rules, m))
	}
	return out
}

func mergeCatalogModels(public, virtual []*biz.CatalogModel) []*biz.CatalogModel {
	out := make([]*biz.CatalogModel, 0, len(public)+len(virtual))
	seen := make(map[string]struct{}, len(public)+len(virtual))
	for _, models := range [][]*biz.CatalogModel{public, virtual} {
		for _, model := range models {
			if model == nil || strings.TrimSpace(model.Slug) == "" {
				continue
			}
			if _, duplicate := seen[model.Slug]; duplicate {
				continue
			}
			seen[model.Slug] = struct{}{}
			out = append(out, model)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].PublishTimestamp > out[j].PublishTimestamp
	})
	return out
}

func setPricingCacheControl(ctx transporthttp.Context, scoped bool) {
	if scoped {
		ctx.Response().Header().Set("Cache-Control", "private, no-store")
	} else {
		ctx.Response().Header().Set("Cache-Control", "public, max-age=300")
	}
}

func workspaceCatalogRequested(ctx transporthttp.Context) bool {
	return strings.TrimSpace(ctx.Query().Get("workspace_id")) != ""
}

type modelView struct {
	Slug                   string                `json:"slug"`
	Family                 string                `json:"family"`
	APIProtocols           []string              `json:"api_protocols"`
	Name                   string                `json:"name,omitempty"`
	Description            string                `json:"description,omitempty"`
	Endpoints              []string              `json:"endpoints,omitempty"`
	Tags                   []string              `json:"tags,omitempty"`
	KnowledgeCutoff        string                `json:"knowledge_cutoff,omitempty"`
	MaxInputTokens         int                   `json:"max_input_tokens,omitempty"`
	MaxOutputTokens        int                   `json:"max_output_tokens,omitempty"`
	Capabilities           []string              `json:"capabilities"`
	ModalityInput          []string              `json:"modality_input"`
	ModalityOutput         []string              `json:"modality_output"`
	ContextWindow          int                   `json:"context_window"`
	Status                 string                `json:"status"`
	PublishTimestamp       int64                 `json:"publish_timestamp"`
	BillingUnit            string                `json:"billing_unit"`
	PricingHeadline        json.RawMessage       `json:"pricing_headline"`
	PriceItems             json.RawMessage       `json:"price_items"`
	TimeZone               string                `json:"time_zone"`
	UTCOffset              string                `json:"utc_offset"`
	TimeRangePrices        []timeRangePriceView  `json:"time_range_prices"`
	DisplayTimeZone        string                `json:"display_time_zone,omitempty"`
	DisplayUTCOffset       string                `json:"display_utc_offset,omitempty"`
	DisplayTimeRangePrices *[]timeRangePriceView `json:"display_time_range_prices,omitempty"`
	Deprecated             bool                  `json:"deprecated,omitempty"`
	SunsetAt               *int64                `json:"sunset_at,omitempty"`
}

type timeRangePriceView struct {
	RangeGroupID    string          `json:"range_group_id"`
	Name            string          `json:"name"`
	Weekdays        []int           `json:"weekdays"`
	StartMinute     int             `json:"start_minute"`
	EndMinute       int             `json:"end_minute"`
	PricingHeadline json.RawMessage `json:"pricing_headline"`
	PriceItems      json.RawMessage `json:"price_items"`
}

func toModelView(m *biz.CatalogModel) modelView {
	timeZone := strings.TrimSpace(m.PricingTimeZone)
	if timeZone == "" {
		timeZone = "UTC"
	}
	utcOffset := strings.TrimSpace(m.PricingUTCOffset)
	if utcOffset == "" && timeZone == "UTC" {
		utcOffset = "+00:00"
	}
	v := modelView{
		Slug:             m.Slug,
		Family:           m.Family,
		APIProtocols:     orEmpty(m.APIProtocols),
		Name:             m.Name,
		Description:      m.Description,
		Endpoints:        m.Endpoints,
		Tags:             m.Tags,
		KnowledgeCutoff:  m.KnowledgeCutoff,
		MaxInputTokens:   m.MaxInputTokens,
		MaxOutputTokens:  m.MaxOutputTokens,
		Capabilities:     orEmpty(m.Capabilities),
		ModalityInput:    orEmpty(m.ModalityInput),
		ModalityOutput:   orEmpty(m.ModalityOutput),
		ContextWindow:    m.ContextWindow,
		Status:           m.Status,
		PublishTimestamp: m.PublishTimestamp,
		BillingUnit:      m.BillingUnit,
		PricingHeadline:  m.PricingHeadline,
		PriceItems:       m.PriceItems,
		TimeZone:         timeZone,
		UTCOffset:        utcOffset,
		TimeRangePrices:  toTimeRangePriceViews(m.TimeRangePrices),
		SunsetAt:         m.SunsetAt,
	}
	if m.Status == "deprecated" {
		v.Deprecated = true
	}
	return v
}

func toTimeRangePriceViews(prices []biz.CatalogTimeRangePrice) []timeRangePriceView {
	views := make([]timeRangePriceView, 0, len(prices))
	for _, price := range prices {
		views = append(views, timeRangePriceView{
			RangeGroupID:    price.RangeGroupID,
			Name:            price.Name,
			Weekdays:        append([]int(nil), price.Weekdays...),
			StartMinute:     price.StartMinute,
			EndMinute:       price.EndMinute,
			PricingHeadline: price.PricingHeadline,
			PriceItems:      price.PriceItems,
		})
	}
	return views
}

// applyWorkspaceTimeDisplay keeps the model's pricing fields authoritative and
// adds a Workspace-local presentation projection. The model's IANA timezone is
// converted to UTC first, then from UTC to the Workspace IANA timezone. The
// upstream utc_offset is only a response snapshot and is never used for math.
func (s *CatalogService) applyWorkspaceTimeDisplay(view modelView, timezone string) modelView {
	timezone = strings.TrimSpace(timezone)
	if timezone == "" {
		return view
	}
	targetLocation, err := time.LoadLocation(timezone)
	if err != nil {
		return view
	}
	sourceLocation, err := time.LoadLocation(strings.TrimSpace(view.TimeZone))
	if err != nil {
		return view
	}
	now := time.Now()
	if s.now != nil {
		now = s.now()
	}
	_, sourceOffsetSeconds := now.In(sourceLocation).Zone()
	_, targetOffsetSeconds := now.In(targetLocation).Zone()
	projected := projectTimeRangePrices(view.TimeRangePrices, (targetOffsetSeconds-sourceOffsetSeconds)/60)
	view.DisplayTimeZone = timezone
	view.DisplayUTCOffset = formatUTCOffset(targetOffsetSeconds)
	view.DisplayTimeRangePrices = &projected
	return view
}

func projectTimeRangePrices(prices []timeRangePriceView, offsetMinutes int) []timeRangePriceView {
	projected := make([]timeRangePriceView, 0, len(prices))
	for _, price := range prices {
		startTotal := price.StartMinute + offsetMinutes
		dayShift := floorDiv(startTotal, 24*60)
		localStart := positiveMod(startTotal, 24*60)
		duration := price.EndMinute - price.StartMinute
		if duration <= 0 {
			duration += 24 * 60
		}

		// A 24-hour UTC interval whose local start is not midnight cannot be
		// represented by one non-equal start/end pair, so expose two adjacent
		// display rows while preserving the same price group and payload.
		if duration == 24*60 && localStart != 0 {
			first := price
			first.Weekdays = shiftISOWeekdays(price.Weekdays, dayShift)
			first.StartMinute = localStart
			first.EndMinute = 24 * 60
			projected = append(projected, first)

			second := price
			second.Weekdays = shiftISOWeekdays(price.Weekdays, dayShift+1)
			second.StartMinute = 0
			second.EndMinute = localStart
			projected = append(projected, second)
			continue
		}

		localEnd := localStart + duration
		if localEnd > 24*60 {
			localEnd -= 24 * 60
		}
		item := price
		item.Weekdays = shiftISOWeekdays(price.Weekdays, dayShift)
		item.StartMinute = localStart
		item.EndMinute = localEnd
		projected = append(projected, item)
	}
	return projected
}

func shiftISOWeekdays(weekdays []int, dayShift int) []int {
	shifted := make([]int, 0, len(weekdays))
	seen := make(map[int]struct{}, len(weekdays))
	for _, weekday := range weekdays {
		localWeekday := positiveMod(weekday-1+dayShift, 7) + 1
		if _, duplicate := seen[localWeekday]; duplicate {
			continue
		}
		seen[localWeekday] = struct{}{}
		shifted = append(shifted, localWeekday)
	}
	sort.Ints(shifted)
	return shifted
}

func floorDiv(value, divisor int) int {
	quotient := value / divisor
	if value%divisor < 0 {
		quotient--
	}
	return quotient
}

func positiveMod(value, divisor int) int {
	result := value % divisor
	if result < 0 {
		result += divisor
	}
	return result
}

func formatUTCOffset(offsetSeconds int) string {
	sign := "+"
	if offsetSeconds < 0 {
		sign = "-"
		offsetSeconds = -offsetSeconds
	}
	return fmt.Sprintf("%s%02d:%02d", sign, offsetSeconds/3600, offsetSeconds%3600/60)
}

func orEmpty(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func parseFilter(ctx transporthttp.Context) biz.ModelFilter {
	q := ctx.Query()
	f := biz.ModelFilter{
		Families:     csv(q.Get("family")),
		Capabilities: csv(q.Get("capability")),
		Query:        q.Get("q"),
		Statuses:     csv(q.Get("status")),
		BillingUnit:  q.Get("billing_unit"),
	}
	if c := q.Get("context"); c != "" {
		if n, err := strconv.Atoi(c); err == nil {
			f.MinContext = n
		}
	}
	return f
}

func csv(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// List handles GET /api/v1/models/list (§10.1).
func (s *CatalogService) List(ctx transporthttp.Context) error {
	filter := parseFilter(ctx)
	models, err := s.uc.List(ctx, filter)
	if err != nil {
		return fail(ctx, err)
	}
	scope := s.viewerScope(ctx)
	if scope.scoped && s.access != nil {
		virtual, err := s.access.AuthorizedVirtualModels(ctx, scope.workspaceID, filter)
		if err != nil {
			return fail(ctx, err)
		}
		models = mergeCatalogModels(models, virtual)
	}
	models = s.applyViewerPricing(ctx, models, scope)
	views := make([]modelView, 0, len(models))
	for _, m := range models {
		views = append(views, s.applyWorkspaceTimeDisplay(toModelView(m), scope.timezone))
	}
	setPricingCacheControl(ctx, scope.scoped || workspaceCatalogRequested(ctx))
	return success(ctx, map[string]any{"items": views, "total": len(views)})
}

// Summary handles GET /api/v1/models/summary. It exposes the size of the
// default public catalog without serialising every model and its pricing data.
func (s *CatalogService) Summary(ctx transporthttp.Context) error {
	models, err := s.uc.List(ctx, biz.ModelFilter{})
	if err != nil {
		return fail(ctx, err)
	}
	ctx.Response().Header().Set("Cache-Control", "public, max-age=300")
	return success(ctx, map[string]any{"total": len(models)})
}

// ListByFamily handles GET /api/v1/models/families (§10.2).
func (s *CatalogService) ListByFamily(ctx transporthttp.Context) error {
	groups, err := s.uc.ListByFamily(ctx, parseFilter(ctx))
	if err != nil {
		return fail(ctx, err)
	}
	type groupView struct {
		Family     string      `json:"family"`
		ModelCount int         `json:"model_count"`
		Models     []modelView `json:"models"`
	}
	out := make([]groupView, 0, len(groups))
	for _, g := range groups {
		ms := make([]modelView, 0, len(g.Models))
		for _, m := range g.Models {
			ms = append(ms, toModelView(m))
		}
		out = append(out, groupView{Family: g.Family, ModelCount: len(g.Models), Models: ms})
	}
	ctx.Response().Header().Set("Cache-Control", "public, max-age=300")
	return success(ctx, map[string]any{"groups": out})
}

// Detail handles GET /api/v1/models/detail (§10.3).
func (s *CatalogService) Detail(ctx transporthttp.Context) error {
	query := ctx.Query()
	slug := query.Get("slug")
	scope := s.viewerScope(ctx)
	var m *biz.CatalogModel
	var err error
	if scope.scoped && s.access != nil {
		m, err = s.access.AuthorizedVirtualModel(ctx, scope.workspaceID, slug)
		if err != nil {
			return fail(ctx, err)
		}
	}
	if m == nil {
		m, err = s.uc.Get(ctx, slug)
		if err != nil {
			return fail(ctx, err)
		}
	}
	m = s.applyViewerPricing(ctx, []*biz.CatalogModel{m}, scope)[0]
	view := s.applyWorkspaceTimeDisplay(toModelView(m), scope.timezone)
	resp := map[string]any{
		"slug":              view.Slug,
		"family":            view.Family,
		"api_protocols":     view.APIProtocols,
		"name":              view.Name,
		"description":       view.Description,
		"endpoints":         view.Endpoints,
		"tags":              view.Tags,
		"knowledge_cutoff":  view.KnowledgeCutoff,
		"max_input_tokens":  view.MaxInputTokens,
		"max_output_tokens": view.MaxOutputTokens,
		"capabilities":      view.Capabilities,
		"modality_input":    view.ModalityInput,
		"modality_output":   view.ModalityOutput,
		"context_window":    view.ContextWindow,
		"status":            view.Status,
		"publish_timestamp": view.PublishTimestamp,
		"billing_unit":      view.BillingUnit,
		"pricing_headline":  view.PricingHeadline,
		"price_items":       view.PriceItems,
		"time_zone":         view.TimeZone,
		"utc_offset":        view.UTCOffset,
		"time_range_prices": view.TimeRangePrices,
	}
	if view.DisplayTimeZone != "" {
		resp["display_time_zone"] = view.DisplayTimeZone
		resp["display_utc_offset"] = view.DisplayUTCOffset
		resp["display_time_range_prices"] = view.DisplayTimeRangePrices
	}
	if !strings.EqualFold(strings.TrimSpace(query.Get("include_performance")), "false") {
		performance, performanceErr := s.uc.Performance(ctx, m.Slug)
		if performanceErr != nil {
			return fail(ctx, performanceErr)
		}
		resp["performance"] = performanceOrUnavailable(performance)
	}
	if view.Deprecated {
		resp["deprecated"] = true
		resp["sunset_at"] = view.SunsetAt
	}
	setPricingCacheControl(ctx, scope.scoped || workspaceCatalogRequested(ctx))
	return success(ctx, resp)
}

// Performance handles GET /api/v1/models/performance. It keeps the expensive,
// anonymous aggregate metrics independent from workspace-scoped catalog pricing.
func (s *CatalogService) Performance(ctx transporthttp.Context) error {
	slug, err := s.performanceSlug(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	performance, err := s.uc.Performance(ctx, slug)
	if err != nil {
		return fail(ctx, err)
	}
	setPerformanceCacheControl(ctx)
	return success(ctx, performanceOrUnavailable(performance))
}

func (s *CatalogService) PerformanceSummary(ctx transporthttp.Context) error {
	slug, err := s.performanceSlug(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	result, err := s.uc.PerformanceSummary(ctx, slug)
	if err != nil {
		return fail(ctx, err)
	}
	setPerformanceCacheControl(ctx)
	return success(ctx, result)
}

func (s *CatalogService) PerformanceTokens(ctx transporthttp.Context) error {
	slug, err := s.performanceSlug(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	result, err := s.uc.PerformanceTokens(ctx, slug)
	if err != nil {
		return fail(ctx, err)
	}
	setPerformanceCacheControl(ctx)
	return success(ctx, result)
}

func (s *CatalogService) PerformanceTrends(ctx transporthttp.Context) error {
	slug, err := s.performanceSlug(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	result, err := s.uc.PerformanceTrends(ctx, slug)
	if err != nil {
		return fail(ctx, err)
	}
	setPerformanceCacheControl(ctx)
	return success(ctx, result)
}

func (s *CatalogService) performanceSlug(ctx transporthttp.Context) (string, error) {
	query := ctx.Query()
	rangeValue := strings.TrimSpace(query.Get("range"))
	if rangeValue != "" && rangeValue != "7d" {
		return "", apierr.New(apierr.ValidationFailed, "range must be 7d")
	}
	model, err := s.uc.Get(ctx, query.Get("slug"))
	if err != nil {
		return "", err
	}
	return model.Slug, nil
}

func setPerformanceCacheControl(ctx transporthttp.Context) {
	ctx.Response().Header().Set("Cache-Control", "public, max-age=60, stale-while-revalidate=300")
}

func performanceOrUnavailable(performance *biz.CatalogPerformance) *biz.CatalogPerformance {
	if performance != nil {
		return performance
	}
	return &biz.CatalogPerformance{
		Range:           "7d",
		DataStatus:      "unavailable",
		TokenDataStatus: "unavailable",
		Points:          []biz.CatalogPerformancePoint{},
		Cache: biz.CacheTokenMetrics{
			DataStatus: "unavailable",
			Points:     []biz.CacheTokenPoint{},
		},
	}
}

// Top handles GET /api/v1/models/top (§10.4).
func (s *CatalogService) Top(ctx transporthttp.Context) error {
	q := ctx.Query()
	limit := atoiDefault(q.Get("limit"), 10)
	models, err := s.uc.Top(ctx, q.Get("window"), limit)
	if err != nil {
		return fail(ctx, err)
	}
	views := make([]modelView, 0, len(models))
	for _, m := range models {
		views = append(views, toModelView(m))
	}
	ctx.Response().Header().Set("Cache-Control", "public, max-age=900")
	return success(ctx, map[string]any{"items": views})
}

// ByAPIKey handles POST /api/v1/models/by_api_key (§10.5). Callers submit a
// raw API key; the response lists workspace-scoped available models plus
// (for the workspace owner) subscription plan context. Rate-limited to 10
// calls per 5 minutes per key; excess responses are indistinguishable from
// an invalid-key error to avoid key-existence enumeration.
func (s *CatalogService) ByAPIKey(ctx transporthttp.Context) error {
	var req struct {
		APIKey string `json:"api_key"`
	}
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	key := strings.TrimSpace(req.APIKey)
	if key == "" {
		return fail(ctx, apierr.New(apierr.InvalidCredentials, "invalid api key"))
	}
	// Rate limit + invalid-key blend: on rate-limit hit, we still return
	// INVALID_CREDENTIALS so an attacker cannot distinguish real from fake keys.
	if s.rateLim != nil {
		rlKey := "rl:models_by_api_key:" + crypto.HashSHA256(key)[:16]
		ok, _ := s.rateLim.Allow(ctx, rlKey, 10, 5*time.Minute)
		if !ok {
			return fail(ctx, apierr.New(apierr.InvalidCredentials, "invalid api key"))
		}
	}
	res, err := s.uc.ByAPIKey(ctx, key, s.keys, s.workspaces, s.subs, s.discounts, crypto.HashAPIKey)
	if err != nil {
		return fail(ctx, err)
	}
	views := make([]modelView, 0, len(res.AvailableModels))
	displayTimezone := ""
	if s.workspaces != nil {
		displayTimezone, _ = s.workspaces.WorkspaceTimezone(ctx, res.WorkspaceID)
	}
	for _, m := range res.AvailableModels {
		views = append(views, s.applyWorkspaceTimeDisplay(toModelView(m), displayTimezone))
	}
	resp := map[string]any{
		"api_key_prefix":   res.APIKeyPrefix,
		"billing_type":     res.BillingType,
		"available_models": views,
	}
	if res.PlanContext != nil {
		resp["plan_context"] = map[string]any{
			"tier":                 res.PlanContext.Tier,
			"monthly_credit_limit": res.PlanContext.MonthlyCreditLimit,
			"credits_used":         res.PlanContext.CreditsUsed,
			"credits_used_exact":   res.PlanContext.CreditsUsedExact,
		}
	}
	return success(ctx, resp)
}
