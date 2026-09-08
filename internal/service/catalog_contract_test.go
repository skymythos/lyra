package service

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/middleware"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

type catalogContractRepo struct {
	models []*biz.CatalogModel
	onList func(biz.ModelFilter)
}

type catalogContractWorkspaceRepo struct {
	biz.WorkspaceRepo
	allowed       bool
	timezone      string
	timezoneCalls int
}

type catalogContractKeyRepo struct {
	key *biz.APIKey
}

func (r catalogContractKeyRepo) GetBySecretHash(context.Context, string) (*biz.APIKey, error) {
	return r.key, nil
}

func (r *catalogContractWorkspaceRepo) MemberRole(context.Context, int64, int64) (string, bool, error) {
	if !r.allowed {
		return "", false, nil
	}
	return biz.RoleMember, true, nil
}

func (r *catalogContractWorkspaceRepo) WorkspaceTimezone(context.Context, int64) (string, error) {
	r.timezoneCalls++
	return r.timezone, nil
}

func (r *catalogContractWorkspaceRepo) MemberRoleByID(context.Context, int64, int64) (string, bool, error) {
	return biz.RoleMember, true, nil
}

type catalogContractPerformanceRepo struct {
	performance  *biz.CatalogPerformance
	calls        int
	summaryCalls int
	tokenCalls   int
	trendCalls   int
}

func (r *catalogContractPerformanceRepo) ForModel(_ context.Context, _ string, _, _ time.Time) (*biz.CatalogPerformance, error) {
	r.calls++
	return r.performance, nil
}

func (r *catalogContractPerformanceRepo) Summary(_ context.Context, _ string, _, _ time.Time) (*biz.CatalogPerformanceSummary, error) {
	r.summaryCalls++
	return &biz.CatalogPerformanceSummary{DataStatus: "complete", ObservedRequests: r.performance.ObservedRequests}, nil
}

func (r *catalogContractPerformanceRepo) Tokens(_ context.Context, _ string, _, _ time.Time) (*biz.CatalogPerformanceTokens, error) {
	r.tokenCalls++
	return &biz.CatalogPerformanceTokens{DataStatus: "complete", Points: []biz.CatalogTokenPoint{}, Cache: biz.CacheTokenMetrics{DataStatus: "complete", Points: []biz.CacheTokenPoint{}}}, nil
}

func (r *catalogContractPerformanceRepo) Trends(_ context.Context, _ string, _, _ time.Time) (*biz.CatalogPerformanceTrends, error) {
	r.trendCalls++
	return &biz.CatalogPerformanceTrends{DataStatus: "complete", BucketSeconds: 86400, Points: []biz.CatalogPerformanceTrendPoint{}}, nil
}

func (r catalogContractRepo) List(_ context.Context, filter biz.ModelFilter) ([]*biz.CatalogModel, error) {
	if r.onList != nil {
		r.onList(filter)
	}
	return r.models, nil
}

func (r catalogContractRepo) Get(_ context.Context, slug string) (*biz.CatalogModel, error) {
	for _, model := range r.models {
		if model.Slug == slug {
			return model, nil
		}
	}
	return nil, nil
}

func (r catalogContractRepo) Top(context.Context, string, int) ([]*biz.CatalogModel, error) {
	return r.models, nil
}

func TestCatalogListExposesFamilyWithoutVendor(t *testing.T) {
	uc := biz.NewCatalogUsecase(catalogContractRepo{models: []*biz.CatalogModel{{
		Slug: "claude-test", Family: "Anthropic", Status: "live",
	}}}, nil, log.DefaultLogger)
	svc := NewCatalogService(uc, nil, nil, nil, nil, nil, nil)
	srv := transporthttp.NewServer()
	srv.Route("/api/v1").GET("/models/list", svc.List)

	res := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/models/list", nil)
	srv.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", res.Code, res.Body.String())
	}

	var envelope struct {
		Data struct {
			Items []map[string]any `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if len(envelope.Data.Items) != 1 {
		t.Fatalf("items = %#v", envelope.Data.Items)
	}
	if got := envelope.Data.Items[0]["family"]; got != "Anthropic" {
		t.Fatalf("family = %#v, want Anthropic", got)
	}
	if _, exists := envelope.Data.Items[0]["vendor"]; exists {
		t.Fatalf("model response still exposes vendor: %s", res.Body.String())
	}
}

func TestCatalogListExposesTimeRangePricingContract(t *testing.T) {
	uc := biz.NewCatalogUsecase(catalogContractRepo{models: []*biz.CatalogModel{{
		Slug: "gpt-4.1", Family: "OpenAI", Status: "live", PricingTimeZone: "Asia/Shanghai", PricingUTCOffset: "+08:00",
		TimeRangePrices: []biz.CatalogTimeRangePrice{{
			RangeGroupID: "night", Name: "Night", Weekdays: []int{1, 2, 3, 4, 5}, StartMinute: 1380, EndMinute: 900,
			PricingHeadline: json.RawMessage(`{"input_usd_per_1m":0.3}`),
			PriceItems:      json.RawMessage(`[{"id":"input","price":0.3,"unit":"/1M"}]`),
		}},
	}}}, nil, log.DefaultLogger)
	svc := NewCatalogService(uc, nil, nil, nil, nil, nil, nil)
	srv := transporthttp.NewServer()
	srv.Route("/api/v1").GET("/models/list", svc.List)

	res := httptest.NewRecorder()
	srv.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/api/v1/models/list", nil))
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", res.Code, res.Body.String())
	}
	var envelope struct {
		Data struct {
			PricingTimeZone json.RawMessage `json:"pricing_time_zone"`
			Items           []struct {
				TimeZone        string `json:"time_zone"`
				UTCOffset       string `json:"utc_offset"`
				TimeRangePrices []struct {
					RangeGroupID    string          `json:"range_group_id"`
					Weekdays        []int           `json:"weekdays"`
					StartMinute     int             `json:"start_minute"`
					EndMinute       int             `json:"end_minute"`
					PricingHeadline json.RawMessage `json:"pricing_headline"`
				} `json:"time_range_prices"`
			} `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if len(envelope.Data.PricingTimeZone) != 0 || len(envelope.Data.Items) != 1 || len(envelope.Data.Items[0].TimeRangePrices) != 1 {
		t.Fatalf("time-range contract = %+v; body=%s", envelope.Data, res.Body.String())
	}
	if envelope.Data.Items[0].TimeZone != "Asia/Shanghai" || envelope.Data.Items[0].UTCOffset != "+08:00" {
		t.Fatalf("per-model timezone = %+v", envelope.Data.Items[0])
	}
	got := envelope.Data.Items[0].TimeRangePrices[0]
	if got.RangeGroupID != "night" || !reflect.DeepEqual(got.Weekdays, []int{1, 2, 3, 4, 5}) || got.StartMinute != 1380 || got.EndMinute != 900 || !bytes.Contains(got.PricingHeadline, []byte(`0.3`)) {
		t.Fatalf("time-range view = %+v", got)
	}
}

func TestCatalogListProjectsUTCPriceRangesIntoAuthorizedWorkspaceTimezone(t *testing.T) {
	workspaceID := int64(42)
	userID := int64(7)
	uc := biz.NewCatalogUsecase(catalogContractRepo{models: []*biz.CatalogModel{{
		Slug: "gpt-utc", Family: "OpenAI", Status: "live", PricingTimeZone: "UTC", PricingUTCOffset: "+00:00",
		TimeRangePrices: []biz.CatalogTimeRangePrice{{
			RangeGroupID: "night", Name: "Night", Weekdays: []int{1, 7}, StartMinute: 1380, EndMinute: 120,
			PricingHeadline: json.RawMessage(`{"input_usd_per_1m":0.3}`),
			PriceItems:      json.RawMessage(`[{"id":"input","price":0.3,"unit":"/1M"}]`),
		}},
	}}}, nil, log.DefaultLogger)
	workspaces := &catalogContractWorkspaceRepo{allowed: true, timezone: "Asia/Shanghai"}
	svc := NewCatalogService(uc, nil, nil, workspaces, nil, nil, nil)
	svc.now = func() time.Time { return time.Date(2026, time.August, 28, 12, 0, 0, 0, time.UTC) }
	srv := transporthttp.NewServer()
	srv.Route("/api/v1").GET("/models/list", svc.List)

	path := "/api/v1/models/list?workspace_id=" + idcodec.Encode(idcodec.PrefixWorkspace, workspaceID)
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req = req.WithContext(context.WithValue(req.Context(), middleware.CtxUserID, idcodec.Encode(idcodec.PrefixUser, userID)))
	res := httptest.NewRecorder()
	srv.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", res.Code, res.Body.String())
	}
	if got := res.Header().Get("Cache-Control"); got != "private, no-store" {
		t.Fatalf("Cache-Control = %q", got)
	}

	var envelope struct {
		Data struct {
			Items []struct {
				TimeZone               string               `json:"time_zone"`
				UTCOffset              string               `json:"utc_offset"`
				DisplayTimeZone        string               `json:"display_time_zone"`
				DisplayUTCOffset       string               `json:"display_utc_offset"`
				TimeRangePrices        []timeRangePriceView `json:"time_range_prices"`
				DisplayTimeRangePrices []timeRangePriceView `json:"display_time_range_prices"`
			} `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if len(envelope.Data.Items) != 1 {
		t.Fatalf("items = %#v", envelope.Data.Items)
	}
	item := envelope.Data.Items[0]
	if item.TimeZone != "UTC" || item.UTCOffset != "+00:00" {
		t.Fatalf("authoritative timezone changed: %+v", item)
	}
	if len(item.TimeRangePrices) != 1 || !reflect.DeepEqual(item.TimeRangePrices[0].Weekdays, []int{1, 7}) || item.TimeRangePrices[0].StartMinute != 1380 || item.TimeRangePrices[0].EndMinute != 120 {
		t.Fatalf("authoritative range changed: %+v", item.TimeRangePrices)
	}
	if item.DisplayTimeZone != "Asia/Shanghai" || item.DisplayUTCOffset != "+08:00" || len(item.DisplayTimeRangePrices) != 1 {
		t.Fatalf("display projection = %+v", item)
	}
	display := item.DisplayTimeRangePrices[0]
	if !reflect.DeepEqual(display.Weekdays, []int{1, 2}) || display.StartMinute != 420 || display.EndMinute != 600 {
		t.Fatalf("display range = %+v", display)
	}
	if workspaces.timezoneCalls != 1 {
		t.Fatalf("timezone calls = %d, want 1", workspaces.timezoneCalls)
	}
}

func TestCatalogListDoesNotExposeWorkspaceTimezoneWithoutMembership(t *testing.T) {
	uc := biz.NewCatalogUsecase(catalogContractRepo{models: []*biz.CatalogModel{{
		Slug: "gpt-utc", Family: "OpenAI", Status: "live", PricingTimeZone: "UTC", PricingUTCOffset: "+00:00",
	}}}, nil, log.DefaultLogger)
	workspaces := &catalogContractWorkspaceRepo{timezone: "Asia/Shanghai"}
	svc := NewCatalogService(uc, nil, nil, workspaces, nil, nil, nil)
	srv := transporthttp.NewServer()
	srv.Route("/api/v1").GET("/models/list", svc.List)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/models/list?workspace_id="+idcodec.Encode(idcodec.PrefixWorkspace, 42), nil)
	req = req.WithContext(context.WithValue(req.Context(), middleware.CtxUserID, idcodec.Encode(idcodec.PrefixUser, 7)))
	res := httptest.NewRecorder()
	srv.ServeHTTP(res, req)
	if res.Code != http.StatusOK || strings.Contains(res.Body.String(), "display_time_zone") {
		t.Fatalf("unauthorized response leaked Workspace timezone: status=%d body=%s", res.Code, res.Body.String())
	}
	if workspaces.timezoneCalls != 0 {
		t.Fatalf("unauthorized timezone calls = %d, want 0", workspaces.timezoneCalls)
	}
}

func TestCatalogByAPIKeyUsesOwningWorkspaceTimezoneForUTCDisplay(t *testing.T) {
	uc := biz.NewCatalogUsecase(catalogContractRepo{models: []*biz.CatalogModel{{
		Slug: "gpt-utc", Family: "OpenAI", Status: "live", PricingTimeZone: "UTC", PricingUTCOffset: "+00:00",
		TimeRangePrices: []biz.CatalogTimeRangePrice{{Weekdays: []int{1}, StartMinute: 60, EndMinute: 180}},
	}}}, nil, log.DefaultLogger)
	workspaces := &catalogContractWorkspaceRepo{timezone: "America/New_York"}
	keys := catalogContractKeyRepo{key: &biz.APIKey{
		WorkspaceID: 42, MemberID: 9, SecretPrefix: "sk-test", BillingType: "credit_balance", Status: biz.APIKeyActive,
	}}
	svc := NewCatalogService(uc, nil, keys, workspaces, nil, nil, nil)
	svc.now = func() time.Time { return time.Date(2026, time.July, 15, 12, 0, 0, 0, time.UTC) }
	srv := transporthttp.NewServer()
	srv.Route("/api/v1").POST("/models/by_api_key", svc.ByAPIKey)

	res := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/models/by_api_key", strings.NewReader(`{"api_key":"secret"}`))
	req.Header.Set("Content-Type", "application/json")
	srv.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", res.Code, res.Body.String())
	}
	var envelope struct {
		Data struct {
			AvailableModels []struct {
				DisplayTimeZone        string               `json:"display_time_zone"`
				DisplayUTCOffset       string               `json:"display_utc_offset"`
				DisplayTimeRangePrices []timeRangePriceView `json:"display_time_range_prices"`
			} `json:"available_models"`
		} `json:"data"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if len(envelope.Data.AvailableModels) != 1 {
		t.Fatalf("models = %+v", envelope.Data.AvailableModels)
	}
	model := envelope.Data.AvailableModels[0]
	if model.DisplayTimeZone != "America/New_York" || model.DisplayUTCOffset != "-04:00" || len(model.DisplayTimeRangePrices) != 1 {
		t.Fatalf("display projection = %+v", model)
	}
	rangeView := model.DisplayTimeRangePrices[0]
	if !reflect.DeepEqual(rangeView.Weekdays, []int{7}) || rangeView.StartMinute != 1260 || rangeView.EndMinute != 1380 {
		t.Fatalf("display range = %+v", rangeView)
	}
}

func TestWorkspaceTimeDisplayUsesOffsetAtResponseTime(t *testing.T) {
	base := modelView{TimeZone: "UTC", TimeRangePrices: []timeRangePriceView{{
		Weekdays: []int{1}, StartMinute: 60, EndMinute: 180,
	}}}
	for _, tc := range []struct {
		name       string
		now        time.Time
		wantOffset string
		wantStart  int
		wantEnd    int
	}{
		{name: "winter", now: time.Date(2026, time.January, 15, 12, 0, 0, 0, time.UTC), wantOffset: "-05:00", wantStart: 1200, wantEnd: 1320},
		{name: "summer DST", now: time.Date(2026, time.July, 15, 12, 0, 0, 0, time.UTC), wantOffset: "-04:00", wantStart: 1260, wantEnd: 1380},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := &CatalogService{now: func() time.Time { return tc.now }}
			got := svc.applyWorkspaceTimeDisplay(base, "America/New_York")
			if got.DisplayUTCOffset != tc.wantOffset || got.DisplayTimeRangePrices == nil || len(*got.DisplayTimeRangePrices) != 1 {
				t.Fatalf("projection = %+v", got)
			}
			rangeView := (*got.DisplayTimeRangePrices)[0]
			if !reflect.DeepEqual(rangeView.Weekdays, []int{7}) || rangeView.StartMinute != tc.wantStart || rangeView.EndMinute != tc.wantEnd {
				t.Fatalf("range = %+v", rangeView)
			}
		})
	}
}

func TestWorkspaceTimeDisplayProjectsNonUTCModelScheduleThroughUTC(t *testing.T) {
	svc := &CatalogService{now: func() time.Time {
		return time.Date(2026, time.July, 15, 12, 0, 0, 0, time.UTC)
	}}
	base := modelView{TimeZone: "Asia/Shanghai", UTCOffset: "+09:00", TimeRangePrices: []timeRangePriceView{{
		Weekdays: []int{1}, StartMinute: 60, EndMinute: 180,
	}}}
	got := svc.applyWorkspaceTimeDisplay(base, "America/New_York")
	if got.DisplayTimeZone != "America/New_York" || got.DisplayUTCOffset != "-04:00" || got.DisplayTimeRangePrices == nil || len(*got.DisplayTimeRangePrices) != 1 {
		t.Fatalf("projection = %+v", got)
	}
	rangeView := (*got.DisplayTimeRangePrices)[0]
	if !reflect.DeepEqual(rangeView.Weekdays, []int{7}) || rangeView.StartMinute != 780 || rangeView.EndMinute != 900 {
		t.Fatalf("range = %+v", rangeView)
	}
	if !reflect.DeepEqual(got.TimeRangePrices, base.TimeRangePrices) || got.UTCOffset != "+09:00" {
		t.Fatalf("authoritative fields changed: %+v", got)
	}
}

func TestWorkspaceTimeDisplayUsesBothIANATimezonesAtResponseTime(t *testing.T) {
	base := modelView{TimeZone: "America/New_York", UTCOffset: "+00:00", TimeRangePrices: []timeRangePriceView{{
		Weekdays: []int{1}, StartMinute: 60, EndMinute: 180,
	}}}
	for _, tc := range []struct {
		name      string
		now       time.Time
		wantStart int
		wantEnd   int
	}{
		{name: "source winter", now: time.Date(2026, time.January, 15, 12, 0, 0, 0, time.UTC), wantStart: 840, wantEnd: 960},
		{name: "source summer DST", now: time.Date(2026, time.July, 15, 12, 0, 0, 0, time.UTC), wantStart: 780, wantEnd: 900},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := &CatalogService{now: func() time.Time { return tc.now }}
			got := svc.applyWorkspaceTimeDisplay(base, "Asia/Shanghai")
			if got.DisplayUTCOffset != "+08:00" || got.DisplayTimeRangePrices == nil || len(*got.DisplayTimeRangePrices) != 1 {
				t.Fatalf("projection = %+v", got)
			}
			rangeView := (*got.DisplayTimeRangePrices)[0]
			if !reflect.DeepEqual(rangeView.Weekdays, []int{1}) || rangeView.StartMinute != tc.wantStart || rangeView.EndMinute != tc.wantEnd {
				t.Fatalf("range = %+v", rangeView)
			}
		})
	}
}

func TestProjectTimeRangePricesSplitsShiftedFullDay(t *testing.T) {
	got := projectTimeRangePrices([]timeRangePriceView{{
		RangeGroupID: "full", Weekdays: []int{7}, StartMinute: 0, EndMinute: 1440,
	}}, 8*60)
	if len(got) != 2 || !reflect.DeepEqual(got[0].Weekdays, []int{7}) || got[0].StartMinute != 480 || got[0].EndMinute != 1440 ||
		!reflect.DeepEqual(got[1].Weekdays, []int{1}) || got[1].StartMinute != 0 || got[1].EndMinute != 480 {
		t.Fatalf("full-day projection = %+v", got)
	}
}

func TestCatalogListEmitsEmptyTimeRangePricesWhenUnconfigured(t *testing.T) {
	uc := biz.NewCatalogUsecase(catalogContractRepo{models: []*biz.CatalogModel{{
		Slug: "gpt-default", Family: "OpenAI", Status: "live", PricingTimeZone: "UTC", PricingUTCOffset: "+00:00",
	}}}, nil, log.DefaultLogger)
	svc := NewCatalogService(uc, nil, nil, nil, nil, nil, nil)
	srv := transporthttp.NewServer()
	srv.Route("/api/v1").GET("/models/list", svc.List)

	res := httptest.NewRecorder()
	srv.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/api/v1/models/list", nil))
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", res.Code, res.Body.String())
	}
	if !bytes.Contains(res.Body.Bytes(), []byte(`"time_range_prices":[]`)) {
		t.Fatalf("unconfigured time range must be [], body=%s", res.Body.String())
	}
}

func TestCatalogSummaryExposesOnlyLiveModelTotal(t *testing.T) {
	var filter biz.ModelFilter
	uc := biz.NewCatalogUsecase(catalogContractRepo{models: []*biz.CatalogModel{
		{Slug: "gpt-live", Family: "OpenAI", Status: "live"},
		{Slug: "claude-live", Family: "Anthropic", Status: "live"},
	}, onList: func(got biz.ModelFilter) { filter = got }}, nil, log.DefaultLogger)
	svc := NewCatalogService(uc, nil, nil, nil, nil, nil, nil)
	srv := transporthttp.NewServer()
	srv.Route("/api/v1").GET("/models/summary", svc.Summary)

	res := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/models/summary", nil)
	srv.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", res.Code, res.Body.String())
	}
	if got := res.Header().Get("Cache-Control"); got != "public, max-age=300" {
		t.Fatalf("Cache-Control = %q", got)
	}

	var envelope struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if got := envelope.Data["total"]; got != float64(2) {
		t.Fatalf("total = %#v, want 2", got)
	}
	if _, exists := envelope.Data["items"]; exists {
		t.Fatalf("summary must not expose catalog rows: %s", res.Body.String())
	}
	if len(filter.Statuses) != 1 || filter.Statuses[0] != "live" {
		t.Fatalf("statuses = %#v, want default live scope", filter.Statuses)
	}
}

func TestCatalogDetailCanSkipPerformanceWithoutBreakingDefaultContract(t *testing.T) {
	performanceRepo := &catalogContractPerformanceRepo{performance: &biz.CatalogPerformance{
		DataStatus: "complete", ObservedRequests: 12,
	}}
	uc := biz.NewCatalogUsecase(catalogContractRepo{models: []*biz.CatalogModel{{
		Slug: "claude-test", Family: "Anthropic", Status: "live",
	}}}, performanceRepo, log.DefaultLogger)
	svc := NewCatalogService(uc, nil, nil, nil, nil, nil, nil)
	srv := transporthttp.NewServer()
	srv.Route("/api/v1").GET("/models/detail", svc.Detail)

	withoutPerformance := httptest.NewRecorder()
	srv.ServeHTTP(withoutPerformance, httptest.NewRequest(
		http.MethodGet,
		"/api/v1/models/detail?slug=claude-test&include_performance=false",
		nil,
	))
	if withoutPerformance.Code != http.StatusOK {
		t.Fatalf("skip status = %d, body = %s", withoutPerformance.Code, withoutPerformance.Body.String())
	}
	if performanceRepo.calls != 0 {
		t.Fatalf("performance calls = %d, want 0", performanceRepo.calls)
	}
	var skipped struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(withoutPerformance.Body.Bytes(), &skipped); err != nil {
		t.Fatal(err)
	}
	if _, exists := skipped.Data["performance"]; exists {
		t.Fatalf("skip response still embeds performance: %s", withoutPerformance.Body.String())
	}

	compatible := httptest.NewRecorder()
	srv.ServeHTTP(compatible, httptest.NewRequest(
		http.MethodGet,
		"/api/v1/models/detail?slug=claude-test",
		nil,
	))
	if compatible.Code != http.StatusOK {
		t.Fatalf("default status = %d, body = %s", compatible.Code, compatible.Body.String())
	}
	if performanceRepo.calls != 1 {
		t.Fatalf("performance calls = %d, want 1", performanceRepo.calls)
	}
	var legacy struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(compatible.Body.Bytes(), &legacy); err != nil {
		t.Fatal(err)
	}
	if _, exists := legacy.Data["performance"]; !exists {
		t.Fatalf("default response lost performance: %s", compatible.Body.String())
	}
}

func TestCatalogPerformanceIsIndependentAndPubliclyCacheable(t *testing.T) {
	performanceRepo := &catalogContractPerformanceRepo{performance: &biz.CatalogPerformance{
		DataStatus: "complete", ObservedRequests: 12,
	}}
	uc := biz.NewCatalogUsecase(catalogContractRepo{models: []*biz.CatalogModel{{
		Slug: "claude-test", Family: "Anthropic", Status: "live",
	}}}, performanceRepo, log.DefaultLogger)
	svc := NewCatalogService(uc, nil, nil, nil, nil, nil, nil)
	srv := transporthttp.NewServer()
	srv.Route("/api/v1").GET("/models/performance", svc.Performance)

	res := httptest.NewRecorder()
	srv.ServeHTTP(res, httptest.NewRequest(
		http.MethodGet,
		"/api/v1/models/performance?slug=claude-test&range=7d",
		nil,
	))
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", res.Code, res.Body.String())
	}
	if got := res.Header().Get("Cache-Control"); got != "public, max-age=60, stale-while-revalidate=300" {
		t.Fatalf("Cache-Control = %q", got)
	}
	if performanceRepo.calls != 1 {
		t.Fatalf("performance calls = %d, want 1", performanceRepo.calls)
	}
	var envelope struct {
		Data biz.CatalogPerformance `json:"data"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Data.Range != "7d" || envelope.Data.ObservedRequests != 12 {
		t.Fatalf("performance = %#v", envelope.Data)
	}
}

func TestCatalogPerformancePartsAreIndependentAndOneDayTrends(t *testing.T) {
	performanceRepo := &catalogContractPerformanceRepo{performance: &biz.CatalogPerformance{ObservedRequests: 12}}
	uc := biz.NewCatalogUsecase(catalogContractRepo{models: []*biz.CatalogModel{{Slug: "claude-test", Family: "Anthropic", Status: "live"}}}, performanceRepo, log.DefaultLogger)
	svc := NewCatalogService(uc, nil, nil, nil, nil, nil, nil)
	srv := transporthttp.NewServer()
	route := srv.Route("/api/v1/models/performance")
	route.GET("/summary", svc.PerformanceSummary)
	route.GET("/tokens", svc.PerformanceTokens)
	route.GET("/trends", svc.PerformanceTrends)

	for _, path := range []string{"summary", "tokens", "trends"} {
		res := httptest.NewRecorder()
		srv.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/api/v1/models/performance/"+path+"?slug=claude-test&range=7d", nil))
		if res.Code != http.StatusOK {
			t.Fatalf("%s status=%d body=%s", path, res.Code, res.Body.String())
		}
		if got := res.Header().Get("Cache-Control"); got != "public, max-age=60, stale-while-revalidate=300" {
			t.Fatalf("%s Cache-Control=%q", path, got)
		}
		if path == "trends" && !strings.Contains(res.Body.String(), `"bucket_seconds":86400`) {
			t.Fatalf("trends body=%s", res.Body.String())
		}
	}
	if performanceRepo.summaryCalls != 1 || performanceRepo.tokenCalls != 1 || performanceRepo.trendCalls != 1 || performanceRepo.calls != 0 {
		t.Fatalf("calls summary=%d tokens=%d trends=%d legacy=%d", performanceRepo.summaryCalls, performanceRepo.tokenCalls, performanceRepo.trendCalls, performanceRepo.calls)
	}
}
