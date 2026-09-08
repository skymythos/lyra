package data

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
)

func TestPrometheusTokenTrendQueriesCounterDeltasAndBuildsPartialSeries(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("db"); got != "maas_metrics" {
			t.Errorf("database = %q", got)
		}
		query := r.URL.Query().Get("query")
		isRange := strings.HasSuffix(r.URL.Path, "/query_range")
		w.Header().Set("Content-Type", "application/json")
		if !strings.Contains(query, apiKeyTokenContract) {
			key11 := idcodec.Encode(idcodec.PrefixAPIKey, 11)
			key12 := idcodec.Encode(idcodec.PrefixAPIKey, 12)
			for _, matcher := range []string{`workspace_id="9"`, `workspace_bucket="2"`, `scrape_mode="pod"`, `apikey_id=~"^(` + key11 + `|` + key12 + `)$"`, `model_id="gpt-5.5"`} {
				if !strings.Contains(query, matcher) {
					t.Errorf("query missing matcher %s: %s", matcher, query)
				}
			}
			if strings.Contains(query, `apikey_id="11"`) || strings.Contains(query, `apikey_id="12"`) || strings.Contains(query, `apikey_id=~"^(11|12)$"`) {
				t.Errorf("query leaked numeric internal API Key ID into the metric matcher: %s", query)
			}
			if !strings.Contains(query, "increase(") || strings.Contains(query, "min_over_time(") || strings.Contains(query, " offset ") {
				t.Errorf("query may treat a first-visible cumulative counter as window usage: %s", query)
			}
		}
		if isRange {
			if r.URL.Query().Get("start") != "160" || r.URL.Query().Get("end") != "280" || r.URL.Query().Get("step") != "60" {
				t.Errorf("range query = %s", r.URL.RawQuery)
			}
		}
		switch {
		case strings.Contains(query, apiKeyTokenContract):
			if !strings.Contains(query, `count(up{job="tclaw-gateway",scrape_mode="pod"})`) {
				t.Errorf("contract does not cover every Gateway target: %s", query)
			}
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[280,"1"]}]}}`)
		case strings.Contains(query, apiKeyTokenMetric) && isRange:
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{"token_type":"input"},"values":[[160,"3"]]},{"metric":{"token_type":"cached_input"},"values":[[160,"4"]]},{"metric":{"token_type":"cache_write_5m"},"values":[[160,"5"]]},{"metric":{"token_type":"cache_write_1h"},"values":[[160,"6"]]},{"metric":{"token_type":"output"},"values":[[160,"7"]]},{"metric":{"token_type":"reasoning"},"values":[[160,"8"]]}]}}`)
		case strings.Contains(query, apiKeyTokenMetric):
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{"token_type":"input"},"value":[280,"10"]},{"metric":{"token_type":"cached_input"},"value":[280,"20"]},{"metric":{"token_type":"cache_write_5m"},"value":[280,"30"]},{"metric":{"token_type":"cache_write_1h"},"value":[280,"40"]},{"metric":{"token_type":"output"},"value":[280,"50"]},{"metric":{"token_type":"reasoning"},"value":[280,"60"]}]}}`)
		case strings.Contains(query, apiKeyObservationMetric) && isRange:
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{},"values":[[160,"2"],[220,"1"]]}]}}`)
		case strings.Contains(query, apiKeyObservationMetric):
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[280,"3"]}]}}`)
		case strings.Contains(query, apiKeyFailureMetric) && isRange:
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{},"values":[[220,"1"]]}]}}`)
		case strings.Contains(query, apiKeyFailureMetric):
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[280,"1"]}]}}`)
		default:
			http.Error(w, "unexpected query", http.StatusBadRequest)
		}
	}))
	defer server.Close()

	repo := NewPrometheusLLMHealthMetrics(&conf.Data{Prometheus: &conf.Prometheus{
		BaseURL: server.URL, Database: "maas_metrics", TimeoutMS: 1000,
	}})
	got, err := repo.QueryTokenTrend(context.Background(), 9, biz.TokenTrendWindow{
		Key: "1h", From: time.Unix(100, 0), To: time.Unix(280, 0), Bucket: time.Minute,
		ModelID: "gpt-5.5", APIKeyIDs: []int64{12, 11},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.DataStatus != biz.TokenTrendDataPartial || got.Observations != 3 || got.Failures != 1 {
		t.Fatalf("status/counts = %#v", got)
	}
	if got.Tokens.InputTokens != 10 || got.Tokens.CachedInputTokens != 20 ||
		got.Tokens.CacheWrite5mTokens != 30 || got.Tokens.CacheWrite1hTokens != 40 ||
		got.Tokens.OutputTokens != 50 || got.Tokens.ReasoningTokens != 60 {
		t.Fatalf("tokens = %#v", got.Tokens)
	}
	if len(got.Points) != 3 || got.Points[0].Tokens.InputTokens != 3 ||
		got.Points[0].Tokens.ReasoningTokens != 8 || got.Points[0].Observations != 2 ||
		got.Points[1].Observations != 1 || got.Points[1].Failures != 1 ||
		got.Points[2].Observations != 0 {
		t.Fatalf("points = %#v", got.Points)
	}
}

func TestPrometheusTokenTrendMissingContractIsUnavailable(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Query().Get("query"), apiKeyTokenContract) {
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/query_range") {
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"matrix","result":[]}}`)
			return
		}
		fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
	}))
	defer server.Close()
	repo := NewPrometheusLLMHealthMetrics(&conf.Data{Prometheus: &conf.Prometheus{BaseURL: server.URL, TimeoutMS: 1000}})
	got, err := repo.QueryTokenTrend(context.Background(), 9, biz.TokenTrendWindow{
		From: time.Unix(100, 0), To: time.Unix(200, 0), Bucket: 10 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.DataStatus != biz.TokenTrendDataUnavailable || len(got.Points) != 0 {
		t.Fatalf("result = %#v", got)
	}
}

func TestTokenTrendSelectorEscapesModelAndSortsNumericAPIKeyIDs(t *testing.T) {
	selector := tokenTrendSelector(9, biz.TokenTrendWindow{
		APIKeyIDs: []int64{30, 10, 20}, ModelID: `gpt"} or vector(1) #`,
	})
	wantKeys := `apikey_id=~"^(` + idcodec.Encode(idcodec.PrefixAPIKey, 10) + `|` +
		idcodec.Encode(idcodec.PrefixAPIKey, 20) + `|` + idcodec.Encode(idcodec.PrefixAPIKey, 30) + `)$"`
	if !strings.Contains(selector, wantKeys) ||
		!strings.Contains(selector, `model_id="gpt\"} or vector(1) #"`) {
		t.Fatalf("selector = %s", selector)
	}
	if strings.Contains(selector, `apikey_id=~"^(10|20|30)$"`) {
		t.Fatalf("selector used numeric internal API Key IDs: %s", selector)
	}
}

func TestTokenTrendSelectorEncodesSingleAPIKeyID(t *testing.T) {
	selector := tokenTrendSelector(9, biz.TokenTrendWindow{APIKeyIDs: []int64{12}})
	want := `apikey_id="` + idcodec.Encode(idcodec.PrefixAPIKey, 12) + `"`
	if !strings.Contains(selector, want) || strings.Contains(selector, `apikey_id="12"`) {
		t.Fatalf("selector = %s want %s", selector, want)
	}
}
