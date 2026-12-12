package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

func TestConsoleConfigReflectsOnlyPublicSettings(t *testing.T) {
	for _, cfg := range []conf.Console{
		{SiteURL: "https://first.example", TurnstileSiteKey: "first-public-key", DevProxyURL: "http://127.0.0.1:5173"},
		{SiteURL: "https://second.example", TurnstileSiteKey: "second-public-key", DevProxyURL: "http://127.0.0.1:5284"},
		{},
	} {
		srv := transporthttp.NewServer()
		WithConsoleConfig(cfg)(&HTTPServers{Public: srv})
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/console/config", nil))
		var actual map[string]string
		err := json.Unmarshal(rec.Body.Bytes(), &actual)
		want := map[string]string{"site_url": cfg.SiteURL, "turnstile_site_key": cfg.TurnstileSiteKey}
		if err != nil || !reflect.DeepEqual(actual, want) || rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("console config response = %q, HTTP %d, headers %v, decode error = %v", rec.Body.String(), rec.Code, rec.Header(), err)
		}
	}
}
