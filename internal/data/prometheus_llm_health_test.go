package data

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf"
)

func TestPrometheusLLMHealthMetricsReportsMissingBaseURLAsTypedConfigurationError(t *testing.T) {
	repo := NewPrometheusLLMHealthMetrics(&conf.Data{})
	if err := repo.validateBaseURL(); !errors.Is(err, biz.ErrMetricsNotConfigured) {
		t.Fatalf("validateBaseURL() error = %v, want ErrMetricsNotConfigured", err)
	}
}

func TestPrometheusLLMHealthMetricsRoutesMetricFamiliesToSeparateDatabases(t *testing.T) {
	var databases []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		databases = append(databases, req.URL.Query().Get("db"))
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
	}))
	defer server.Close()
	repo := NewPrometheusLLMHealthMetrics(&conf.Data{Prometheus: &conf.Prometheus{
		BaseURL: server.URL, RuntimeDatabase: "maas_runtime_metrics", WorkspaceDatabase: "maas_metrics", TimeoutMS: 1000,
	}})
	if _, err := repo.query(context.Background(), "up", time.Unix(200, 0)); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.queryWorkspace(context.Background(), "workspace_metric", time.Unix(200, 0)); err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(databases, ","), "maas_runtime_metrics,maas_metrics"; got != want {
		t.Fatalf("databases = %q, want %q", got, want)
	}
}

func TestPrometheusPublicModelIncludesCacheTokenTrend(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query().Get("query")
		w.Header().Set("Content-Type", "application/json")
		isRange := strings.HasSuffix(r.URL.Path, "/query_range")
		quantileValue := func(p50, p95, p99 string) string {
			switch {
			case strings.Contains(query, "histogram_quantile(0.99"):
				return p99
			case strings.Contains(query, "histogram_quantile(0.95"):
				return p95
			default:
				return p50
			}
		}
		switch {
		case strings.Contains(query, "llm_metrics_info"):
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[200,"1"]}]}}`)
		case strings.Contains(query, "final_model_requests_total") && isRange:
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{"outcome":"success"},"values":[[160,"8"],[220,"4"]]},{"metric":{"outcome":"upstream_error"},"values":[[160,"2"],[220,"0"]]}]}}`)
		case strings.Contains(query, `final_model_requests_total`) && strings.Contains(query, `fallback="true"`):
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[200,"3"]}]}}`)
		case strings.Contains(query, "final_model_requests_total"):
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{"outcome":"success"},"value":[200,"40"]}]}}`)
		case strings.Contains(query, "final_model_first_output_seconds") && isRange:
			if !strings.Contains(query, "final_model_first_output_seconds_count") || !strings.Contains(query, "> 0") {
				t.Errorf("first output trend does not suppress empty histogram buckets: %s", query)
			}
			fmt.Fprintf(w, `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{},"values":[[160,"%s"],[220,"%s"]]}]}}`,
				quantileValue("0.12", "0.16", "0.19"),
				quantileValue("0.2", "0.26", "0.31"),
			)
		case strings.Contains(query, "final_model_request_duration_seconds") && isRange:
			if !strings.Contains(query, "final_model_request_duration_seconds_count") || !strings.Contains(query, "> 0") {
				t.Errorf("duration trend does not suppress empty histogram buckets: %s", query)
			}
			fmt.Fprintf(w, `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{},"values":[[160,"%s"],[220,"%s"]]}]}}`,
				quantileValue("0.8", "1.2", "+Inf"),
				quantileValue("1.1", "1.6", "+Inf"),
			)
		case strings.Contains(query, "final_model_first_output_seconds"):
			fmt.Fprintf(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[200,"%s"]}]}}`,
				quantileValue("0.12", "0.16", "0.19"),
			)
		case strings.Contains(query, "final_model_request_duration_seconds"):
			fmt.Fprintf(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[200,"%s"]}]}}`,
				quantileValue("0.8", "1.2", "+Inf"),
			)
		case strings.Contains(query, "token_observation_metrics_info"):
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[200,"1"]}]}}`)
		case strings.Contains(query, "llm_token_observation_failures_total"):
			if !strings.Contains(query, `model_id="gpt-5.5"`) {
				t.Errorf("token failure query is not model scoped: %s", query)
			}
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[200,"0"]}]}}`)
		case strings.Contains(query, "llm_token_observations_total") && isRange:
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{},"values":[[160,"25"],[220,"5"]]}]}}`)
		case strings.Contains(query, "llm_token_observations_total"):
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[200,"30"]}]}}`)
		case strings.Contains(query, "llm_tokens_total") && isRange:
			if !strings.Contains(query, `model_id="gpt-5.5"`) {
				t.Errorf("cache trend is not model scoped: %s", query)
			}
			if !strings.Contains(query, "output|reasoning") {
				t.Errorf("token trend omitted output buckets: %s", query)
			}
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{"token_type":"input"},"values":[[160,"30"]]},{"metric":{"token_type":"cached_input"},"values":[[160,"10"]]},{"metric":{"token_type":"output"},"values":[[160,"12"]]},{"metric":{"token_type":"reasoning"},"values":[[160,"3"]]}]}}`)
		case strings.Contains(query, "llm_tokens_total"):
			if !strings.Contains(query, `model_id="gpt-5.5"`) {
				t.Errorf("cache summary is not model scoped: %s", query)
			}
			if !strings.Contains(query, "output|reasoning") {
				t.Errorf("token summary omitted output buckets: %s", query)
			}
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{"token_type":"input"},"value":[200,"300"]},{"metric":{"token_type":"cached_input"},"value":[200,"100"]},{"metric":{"token_type":"output"},"value":[200,"120"]},{"metric":{"token_type":"reasoning"},"value":[200,"30"]}]}}`)
		default:
			http.Error(w, "unexpected query", http.StatusBadRequest)
		}
	}))
	defer server.Close()
	repo := NewPrometheusLLMHealthMetrics(&conf.Data{Prometheus: &conf.Prometheus{BaseURL: server.URL, TimeoutMS: 1000}})
	got, err := repo.QueryPublicModel(context.Background(), "gpt-5.5", biz.ModelHealthWindow{
		From: time.Unix(100, 0), To: time.Unix(280, 0), Bucket: time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || got.FallbackRequests != 3 || got.Tokens.DataStatus != "complete" || got.Tokens.CachedInputTokens != 100 || got.Tokens.PromptTokens != 400 || got.Tokens.OutputTokens != 150 || got.Tokens.ObservationCount != 30 {
		t.Fatalf("tokens=%+v", got)
	}
	if got.FirstOutputMsP50 == nil || *got.FirstOutputMsP50 != 120 ||
		got.FirstOutputMsP95 == nil || *got.FirstOutputMsP95 != 160 ||
		got.FirstOutputMsP99 == nil || *got.FirstOutputMsP99 != 190 ||
		got.FullMsP50 == nil || *got.FullMsP50 != 800 ||
		got.FullMsP95 == nil || *got.FullMsP95 != 1200 ||
		got.FullMsP99 != nil {
		t.Fatalf("latency summary=%+v", got)
	}
	if len(got.Tokens.Points) != 3 ||
		got.Tokens.Points[0].CachedInputTokens != 10 ||
		got.Tokens.Points[0].PromptTokens != 40 ||
		got.Tokens.Points[0].OutputTokens != 15 ||
		got.Tokens.Points[0].ObservationCount != 25 ||
		got.Tokens.Points[1].PromptTokens != 0 ||
		got.Tokens.Points[1].ObservationCount != 5 ||
		got.Tokens.Points[2].PromptTokens != 0 {
		t.Fatalf("token points=%+v", got.Tokens.Points)
	}
	if len(got.Points) != 3 ||
		got.Points[0].Outcomes["success"] != 8 ||
		got.Points[0].Outcomes["upstream_error"] != 2 ||
		got.Points[0].FirstOutputMsP50 == nil || *got.Points[0].FirstOutputMsP50 != 120 ||
		got.Points[0].FirstOutputMsP95 == nil || *got.Points[0].FirstOutputMsP95 != 160 ||
		got.Points[0].FirstOutputMsP99 == nil || *got.Points[0].FirstOutputMsP99 != 190 ||
		got.Points[0].FullMsP50 == nil || *got.Points[0].FullMsP50 != 800 ||
		got.Points[0].FullMsP95 == nil || *got.Points[0].FullMsP95 != 1200 ||
		got.Points[0].FullMsP99 != nil ||
		got.Points[2].Outcomes["success"] != 0 ||
		got.Points[2].FirstOutputMsP50 != nil ||
		got.Points[2].FirstOutputMsP95 != nil ||
		got.Points[2].FirstOutputMsP99 != nil {
		t.Fatalf("performance points=%+v", got.Points)
	}
}

func TestPrometheusLLMHealthMetricsFailsOnBackendError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "secret backend detail", http.StatusInternalServerError)
	}))
	defer server.Close()
	repo := NewPrometheusLLMHealthMetrics(&conf.Data{Prometheus: &conf.Prometheus{BaseURL: server.URL, TimeoutMS: 1000}})
	if _, err := repo.Query(context.Background(), 9, biz.LLMHealthWindow{Key: "1h", From: time.Now().Add(-time.Hour), To: time.Now(), Bucket: time.Minute}); err == nil {
		t.Fatal("Prometheus error was treated as zero metrics")
	}
}

func TestPrometheusPublicModelPartsExecuteIndependentQueryFamilies(t *testing.T) {
	for _, part := range []string{"summary", "trends", "tokens"} {
		t.Run(part, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				query := r.URL.Query().Get("query")
				isRange := strings.HasSuffix(r.URL.Path, "/query_range")
				switch part {
				case "summary":
					if isRange || strings.Contains(query, "llm_tokens_total") || strings.Contains(query, "token_observation") {
						t.Errorf("summary leaked another query family: path=%s query=%s", r.URL.Path, query)
					}
				case "trends":
					if !strings.Contains(query, "llm_metrics_info") && !isRange {
						t.Errorf("trend executed non-range data query: %s", query)
					}
					if isRange && r.URL.Query().Get("step") != "86400" {
						t.Errorf("trend step=%s want 86400", r.URL.Query().Get("step"))
					}
					if strings.Contains(query, "llm_tokens_total") || strings.Contains(query, "token_observation") {
						t.Errorf("trend leaked token query: %s", query)
					}
				case "tokens":
					if strings.Contains(query, "final_model_requests_total") || strings.Contains(query, "final_model_request_duration") || strings.Contains(query, "final_model_first_output") {
						t.Errorf("tokens leaked health query: %s", query)
					}
					if isRange && r.URL.Query().Get("step") != "86400" {
						t.Errorf("token step=%s want 86400", r.URL.Query().Get("step"))
					}
				}
				w.Header().Set("Content-Type", "application/json")
				if strings.Contains(query, "metrics_info") {
					fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[200,"1"]}]}}`)
					return
				}
				resultType := "vector"
				if isRange {
					resultType = "matrix"
				}
				fmt.Fprintf(w, `{"status":"success","data":{"resultType":%q,"result":[]}}`, resultType)
			}))
			defer server.Close()
			repo := NewPrometheusLLMHealthMetrics(&conf.Data{Prometheus: &conf.Prometheus{BaseURL: server.URL, TimeoutMS: 1000}})
			window := biz.ModelHealthWindow{From: time.Unix(0, 0), To: time.Unix(7*86400, 0), Bucket: 24 * time.Hour}
			var err error
			switch part {
			case "summary":
				_, err = repo.QueryPublicModelSummary(context.Background(), "gpt-5.6-luna", window)
			case "trends":
				_, err = repo.QueryPublicModelTrends(context.Background(), "gpt-5.6-luna", window)
			case "tokens":
				_, err = repo.QueryPublicModelTokens(context.Background(), "gpt-5.6-luna", window)
			}
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestPrometheusLLMHealthMetricsFailsWhenGatewayMetricsAreUnavailable(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
	}))
	defer server.Close()
	repo := NewPrometheusLLMHealthMetrics(&conf.Data{Prometheus: &conf.Prometheus{BaseURL: server.URL, TimeoutMS: 1000}})
	if _, err := repo.Query(context.Background(), 9, biz.LLMHealthWindow{Key: "1h", From: time.Now().Add(-time.Hour), To: time.Now(), Bucket: time.Minute}); err == nil {
		t.Fatal("missing Gateway metrics were treated as complete zero data")
	}
}

func TestPrometheusModelHealthQueriesWorkspaceAndConvertsSeconds(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query().Get("query")
		if !strings.Contains(query, "workspace_model_metrics_info") &&
			(!strings.Contains(query, `workspace_id="9"`) || !strings.Contains(query, `workspace_bucket="2"`)) {
			t.Errorf("model query is not workspace scoped: %s", query)
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(query, "workspace_model_metrics_info"):
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[200,"1"]}]}}`)
		case strings.Contains(query, "workspace_model_requests_total"):
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{"model_id":"gpt-5.5","outcome":"success"},"value":[200,"8"]},{"metric":{"model_id":"gpt-5.5","outcome":"limited"},"value":[200,"1"]}]}}`)
		case strings.Contains(query, "workspace_model_fallback_total"):
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{"model_id":"gpt-5.5"},"value":[200,"2"]}]}}`)
		case strings.Contains(query, "workspace_model_first_output_seconds"):
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{"model_id":"gpt-5.5"},"value":[200,"0.12"]}]}}`)
		case strings.Contains(query, "workspace_model_request_duration_seconds"):
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{"model_id":"gpt-5.5"},"value":[200,"0.9"]}]}}`)
		default:
			http.Error(w, "unexpected query", http.StatusBadRequest)
		}
	}))
	defer server.Close()
	repo := NewPrometheusLLMHealthMetrics(&conf.Data{Prometheus: &conf.Prometheus{BaseURL: server.URL, TimeoutMS: 1000}})
	rows, err := repo.QueryWorkspaceModels(context.Background(), 9, biz.ModelHealthWindow{From: time.Unix(100, 0), To: time.Unix(200, 0)})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Outcomes["success"] != 8 || rows[0].FallbackRequests != 2 || rows[0].FirstOutputMsP50 == nil || *rows[0].FirstOutputMsP50 != 120 || rows[0].FullMsP95 == nil || *rows[0].FullMsP95 != 900 {
		t.Fatalf("model rows=%+v", rows)
	}
}

func TestPrometheusPublicModelMatcherEscapesModelID(t *testing.T) {
	modelID := `gpt"} or vector(1) #`
	expectedMatcher := `model_id=` + strconv.Quote(modelID)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query().Get("query")
		if !strings.Contains(query, "llm_metrics_info") &&
			!strings.Contains(query, "token_observation_metrics_info") &&
			!strings.Contains(query, expectedMatcher) {
			t.Errorf("public model matcher was not escaped: %s", query)
		}
		if strings.Contains(query, `model_id="gpt"}`) {
			t.Errorf("model matcher allowed PromQL injection: %s", query)
		}
		if strings.Contains(query, "llm_metrics_info") ||
			strings.Contains(query, "token_observation_metrics_info") {
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[200,"1"]}]}}`)
			return
		}
		fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
	}))
	defer server.Close()
	repo := NewPrometheusLLMHealthMetrics(&conf.Data{Prometheus: &conf.Prometheus{BaseURL: server.URL, TimeoutMS: 1000}})
	if _, err := repo.QueryPublicModel(context.Background(), modelID, biz.ModelHealthWindow{From: time.Unix(100, 0), To: time.Unix(200, 0)}); err != nil {
		t.Fatal(err)
	}
}

func TestParsePromSampleRejectsNonFiniteValues(t *testing.T) {
	for _, value := range []string{"NaN", "+Inf", "-Inf"} {
		raw := []json.RawMessage{json.RawMessage(`100`), json.RawMessage(strconv.Quote(value))}
		if _, _, err := parsePromSampleWithPolicy(raw, false); err == nil {
			t.Fatalf("value %s was accepted", value)
		}
	}
}
