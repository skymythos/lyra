package data

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
)

func TestPrometheusObservabilityAppliesEveryMatcherAndReturnsRealSignals(t *testing.T) {
	var mu sync.Mutex
	queries := make([]string, 0)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query().Get("query")
		mu.Lock()
		queries = append(queries, query)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if got := r.URL.Query().Get("db"); got != "maas_metrics" {
			t.Errorf("database = %q", got)
		}
		if strings.Contains(query, "_metrics_info") {
			if got := r.URL.Query().Get("time"); got != "280" {
				t.Errorf("contract time = %q", got)
			}
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[280,"1"]}]}}`)
			return
		}
		for _, matcher := range []string{
			`scrape_mode="pod"`,
			`apikey_id="` + idcodec.Encode(idcodec.PrefixAPIKey, 12) + `"`,
			`model_id=~"^(supplier/a|supplier/b)$"`,
			`provider_id="21"`,
		} {
			if !strings.Contains(query, matcher) {
				t.Errorf("query missing matcher %s: %s", matcher, query)
			}
		}
		isRange := strings.HasSuffix(r.URL.Path, "/query_range")
		if isRange && (r.URL.Query().Get("start") != "160" || r.URL.Query().Get("end") != "280" || r.URL.Query().Get("step") != "60") {
			t.Errorf("range query = %s", r.URL.RawQuery)
		}
		if !isRange && r.URL.Query().Get("time") != "280" {
			t.Errorf("instant query = %s", r.URL.RawQuery)
		}
		switch {
		case strings.Contains(query, "sum by (provider_id,model_id,outcome)"):
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{"provider_id":"21","model_id":"supplier/a","outcome":"success"},"value":[280,"4"]},{"metric":{"provider_id":"21","model_id":"supplier/a","outcome":"http_5xx"},"value":[280,"1"]},{"metric":{"provider_id":"21","model_id":"supplier/b","outcome":"success"},"value":[280,"3"]},{"metric":{"provider_id":"21","model_id":"supplier/b","outcome":"http_4xx"},"value":[280,"2"]}]}}`)
		case strings.Contains(query, observabilityRequestMetric) && strings.Contains(query, "sum by (outcome)"):
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{"outcome":"success"},"values":[[160,"2"],[220,"1"]]},{"metric":{"outcome":"http_5xx"},"values":[[160,"1"]]}]}}`)
		case strings.Contains(query, apiKeyTokenMetric) && isRange:
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{"token_type":"input"},"values":[[160,"6"],[220,"3"]]},{"metric":{"token_type":"cached_input"},"values":[[160,"4"]]},{"metric":{"token_type":"output"},"values":[[160,"2"],[220,"1"]]}]}}`)
		case strings.Contains(query, apiKeyTokenMetric):
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{"token_type":"input"},"value":[280,"60"]},{"metric":{"token_type":"cached_input"},"value":[280,"40"]},{"metric":{"token_type":"output"},"value":[280,"20"]}]}}`)
		case strings.Contains(query, apiKeyObservationMetric) && isRange:
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{},"values":[[160,"2"],[220,"1"]]}]}}`)
		case strings.Contains(query, apiKeyObservationMetric):
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[280,"8"]}]}}`)
		case strings.Contains(query, apiKeyFailureMetric):
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
		case strings.Contains(query, observabilityConcurrencyMetric):
			selector := observabilitySelector(biz.ObservabilityWindow{
				APIKeyIDs: []int64{12}, ModelIDs: []string{"supplier/b", "supplier/a"},
				Providers: []biz.ObservabilityProviderModels{{ProviderID: 21}},
			})
			want := `max_over_time((sum(` + observabilityConcurrencyMetric + `{` + selector + `}))[1m:5s])`
			if query != want {
				t.Errorf("concurrency query = %q, want %q", query, want)
			}
			if strings.Contains(query, "sum(max_over_time") {
				t.Errorf("concurrency query sums per-series peaks: %s", query)
			}
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{},"values":[[160,"5"],[220,"3"],[280,"0"]]}]}}`)
		case strings.Contains(query, "histogram_quantile(0.5"):
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{},"values":[[160,"1.25"],[220,"0.8"]]}]}}`)
		case strings.Contains(query, "histogram_quantile(0.95"):
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{},"values":[[160,"2.5"],[220,"1.6"]]}]}}`)
		case strings.Contains(query, "histogram_quantile(0.99"):
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{},"values":[[160,"NaN"],[220,"2.1"]]}]}}`)
		default:
			http.Error(w, "unexpected query: "+query, http.StatusBadRequest)
		}
	}))
	defer server.Close()

	repo := NewPrometheusLLMHealthMetrics(&conf.Data{Prometheus: &conf.Prometheus{
		BaseURL: server.URL, Database: "maas_metrics", TimeoutMS: 1000, TrendTimeoutMS: 1000,
	}})
	got, err := repo.QueryObservability(context.Background(), biz.ObservabilityWindow{
		Key: "1h", From: time.Unix(100, 0), To: time.Unix(280, 0), Bucket: time.Minute,
		APIKeyIDs: []int64{12}, ModelIDs: []string{"supplier/b", "supplier/a"},
		Providers: []biz.ObservabilityProviderModels{{ProviderID: 21, ModelIDs: []string{"supplier/a", "supplier/b"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.TokenStatus != biz.TokenTrendDataComplete || got.RuntimeStatus != biz.TokenTrendDataComplete ||
		got.LatencyStatus != biz.TokenTrendDataComplete || got.CacheStatus != biz.TokenTrendDataComplete {
		t.Fatalf("statuses = %#v", got)
	}
	if got.Tokens.InputTokens != 60 || got.Tokens.CachedInputTokens != 40 || got.TokenObservations != 8 {
		t.Fatalf("tokens = %#v observations=%v", got.Tokens, got.TokenObservations)
	}
	if len(got.Points) != 3 || got.Points[0].Requests != 3 || got.Points[0].SuccessfulRequests != 2 ||
		got.Points[0].Concurrency != 5 || got.Points[0].P50MS == nil || *got.Points[0].P50MS != 1250 ||
		got.Points[0].P99MS != nil || got.Points[1].P99MS == nil || *got.Points[1].P99MS != 2100 {
		t.Fatalf("points = %#v", got.Points)
	}
	if len(got.Providers) != 1 || got.Providers[0].Requests != 10 || got.Providers[0].SuccessfulRequests != 7 {
		t.Fatalf("provider denominator = %#v", got.Providers)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(queries) != 14 {
		t.Fatalf("queries = %d, want 14", len(queries))
	}
}

func TestObservabilitySelectorEscapesAndSortsAllDimensions(t *testing.T) {
	selector := observabilitySelector(biz.ObservabilityWindow{
		APIKeyIDs: []int64{30, 10},
		ModelIDs:  []string{`vendor/b.*`, `vendor/a"}`},
		Providers: []biz.ObservabilityProviderModels{{ProviderID: 22}, {ProviderID: 21}},
	})
	wantKeys := `apikey_id=~"^(` + idcodec.Encode(idcodec.PrefixAPIKey, 10) + `|` + idcodec.Encode(idcodec.PrefixAPIKey, 30) + `)$"`
	for _, want := range []string{
		`scrape_mode="pod"`, wantKeys,
		`model_id=~"^(vendor/a\"\\}|vendor/b\\.\\*)$"`,
		`provider_id=~"^(21|22)$"`,
	} {
		if !strings.Contains(selector, want) {
			t.Fatalf("selector missing %s: %s", want, selector)
		}
	}
}

func TestAggregateObservabilityProvidersUsesMetricProviderLabelForSharedLogicalModel(t *testing.T) {
	got := aggregateObservabilityProviders([]promSeries{
		{Metric: map[string]string{"provider_id": "21", "model_id": "supplier/shared", "outcome": "success"}, Value: 4},
		{Metric: map[string]string{"provider_id": "21", "model_id": "supplier/shared", "outcome": "http_5xx"}, Value: 1},
		{Metric: map[string]string{"provider_id": "22", "model_id": "supplier/shared", "outcome": "success"}, Value: 3},
		{Metric: map[string]string{"provider_id": "22", "model_id": "supplier/shared", "outcome": "http_4xx"}, Value: 2},
	})
	if len(got) != 2 || got[0].ProviderID != 21 || got[0].Requests != 5 || got[0].SuccessfulRequests != 4 ||
		got[1].ProviderID != 22 || got[1].Requests != 5 || got[1].SuccessfulRequests != 3 {
		t.Fatalf("providers = %#v", got)
	}
}
