package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

type integrationServiceTestRepo struct {
	biz.IntegrationRepo
	calls int
}

func (r *integrationServiceTestRepo) EnsureMember(_ context.Context, _ string, in biz.ManagedMemberInput) (*biz.ManagedMember, error) {
	r.calls++
	return &biz.ManagedMember{ExternalID: in.ExternalID, ID: "123"}, nil
}

func TestIntegrationTokenIsSeparateAndCapabilitiesAreVersioned(t *testing.T) {
	token := strings.Repeat("integration-token-", 3)
	svc := NewIntegrationService(nil, nil, conf.Integration{Token: token})
	server := transporthttp.NewServer()
	server.Route("").GET("/capabilities", svc.Capabilities)
	for _, test := range []struct {
		name, header, value string
		status              int
	}{{"missing", "", "", 403}, {"model bearer", "Authorization", "Bearer " + token, 403}, {"internal token", "X-Platform-Authorization", "internal-token", 403}, {"integration", "X-Platform-Authorization", token, 200}} {
		t.Run(test.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/capabilities", nil)
			if test.header != "" {
				req.Header.Set(test.header, test.value)
			}
			response := httptest.NewRecorder()
			server.ServeHTTP(response, req)
			if response.Code != test.status {
				t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
			}
			if strings.Contains(response.Body.String(), token) {
				t.Fatal("token leaked in response")
			}
			if response.Code == 200 {
				var body struct {
					Code int `json:"code"`
					Data struct {
						Version string `json:"version"`
						Catalog string `json:"catalog_version"`
					} `json:"data"`
				}
				if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || body.Code != 0 || body.Data.Version != "v1" || body.Data.Catalog != "ai-gateway.v1" {
					t.Fatalf("invalid capabilities: %v", err)
				}
			}
		})
	}
}

func TestIntegrationRejectsIdentityMismatchBeforeProvisioning(t *testing.T) {
	token := strings.Repeat("integration-token-", 3)
	repo := &integrationServiceTestRepo{}
	c := conf.Integration{InstallationID: "installation", Issuer: "https://identity.example.test/oidc", Token: token}
	svc := NewIntegrationService(biz.NewIntegrationUsecase(repo, c), nil, c)
	server := transporthttp.NewServer()
	server.Route("").POST("/members", svc.EnsureMember)
	body := `{"external_id":"local-subject","subject":"another-subject","issuer":"https://identity.example.test/oidc","email":"member@example.test","name":"Member","role":"member","access_status":"active"}`
	req := httptest.NewRequest(http.MethodPost, "/members", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Platform-Authorization", token)
	response := httptest.NewRecorder()
	server.ServeHTTP(response, req)
	if response.Code != 422 || repo.calls != 0 {
		t.Fatalf("identity validation status=%d calls=%d", response.Code, repo.calls)
	}
}
