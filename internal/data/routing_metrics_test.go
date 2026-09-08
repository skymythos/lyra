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
)

func TestPrometheusRoutingMetricsScopesQueriesAndZeroFillsBuckets(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query().Get("query")
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(query, "routing_policy_metrics_info"):
			if !strings.Contains(query, `count(up{job="tclaw-gateway"} == 1)`) ||
				!strings.Contains(query, "* on(instance)") ||
				!strings.Contains(query, "== bool count") ||
				!strings.Contains(query, "> 0") {
				t.Errorf("contract query does not fail closed on scrape outages: %s", query)
			}
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[280,"1"]}]}}`)
		case strings.HasSuffix(r.URL.Path, "/query_range"):
			if !strings.Contains(query, `workspace_id="9",policy_id="42"`) {
				t.Errorf("trend query is not policy scoped: %s", query)
			}
			if got := r.URL.Query().Get("db"); got != "maas_metrics" {
				t.Errorf("database=%q, want maas_metrics", got)
			}
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{},"values":[[160,"2"],[280,"1"]]}]}}`)
		default:
			if !strings.Contains(query, `workspace_id="9",policy_id="42"`) ||
				!strings.Contains(query, "increase(tclaw_gateway_routing_policy_matches_total") {
				t.Errorf("total query is not fixed and scoped: %s", query)
			}
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[290,"7"]}]}}`)
		}
	}))
	defer server.Close()

	repo := NewPrometheusRoutingMetrics(NewPrometheusLLMHealthMetrics(&conf.Data{
		Prometheus: &conf.Prometheus{
			BaseURL: server.URL, Database: "maas_metrics", TimeoutMS: 1000,
		},
	}))
	got, err := repo.QueryRoutingPolicy(context.Background(), 9, 42, biz.RoutingMetricsWindow{
		Key: "custom", From: time.Unix(100, 0), To: time.Unix(290, 0), Bucket: time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.TotalHits != 7 || len(got.Points) != 4 {
		t.Fatalf("metrics=%#v", got)
	}
	if got.Points[0].Hits != 2 || got.Points[1].Hits != 0 ||
		got.Points[2].Hits != 1 || got.Points[3].Hits != 4 {
		t.Fatalf("zero-filled points=%#v", got.Points)
	}
}

func TestPrometheusRoutingMetricsFailsClosedWithoutFullGatewayContract(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
	}))
	defer server.Close()

	repo := NewPrometheusRoutingMetrics(NewPrometheusLLMHealthMetrics(&conf.Data{
		Prometheus: &conf.Prometheus{BaseURL: server.URL, TimeoutMS: 1000},
	}))
	_, err := repo.QueryRoutingPolicy(context.Background(), 9, 42, biz.RoutingMetricsWindow{
		Key: "1h", From: time.Unix(100, 0), To: time.Unix(200, 0), Bucket: time.Minute,
	})
	if err == nil || !strings.Contains(err.Error(), "unavailable") {
		t.Fatalf("err=%v, want unavailable contract", err)
	}
}
