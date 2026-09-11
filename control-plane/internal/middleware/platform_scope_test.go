package middleware

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
)

type platformScopeResolverStub struct {
	identity *biz.UserIdentity
	err      error
}

func (s platformScopeResolverStub) Resolve(context.Context, int64) (*biz.UserIdentity, error) {
	return s.identity, s.err
}

func TestPlatformScopeFilterAttachesIdentityWithoutRewritingRequest(t *testing.T) {
	body := `{"workspace_id":"untrusted","name":"Ada"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/member/update?workspace_id=untrusted", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(context.WithValue(req.Context(), CtxUserID, idcodec.Encode(idcodec.PrefixUser, 7)))
	recorder := httptest.NewRecorder()
	resolver := platformScopeResolverStub{identity: &biz.UserIdentity{UserID: 7, Role: biz.RoleMember}}
	handler := PlatformScopeFilter(resolver)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotBody, _ := io.ReadAll(r.Body)
		if string(gotBody) != body || r.URL.Query().Get("workspace_id") != "untrusted" {
			t.Fatalf("request was rewritten: query=%q body=%q", r.URL.RawQuery, gotBody)
		}
		if PlatformUserIDFromContext(r.Context()) != 7 || PlatformRoleFromContext(r.Context()) != biz.RoleMember {
			t.Fatalf("identity missing from context")
		}
	}))
	handler.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d", recorder.Code)
	}
}

func TestPlatformScopeFilterRejectsUnauthenticatedRequest(t *testing.T) {
	recorder := httptest.NewRecorder()
	handler := PlatformScopeFilter(platformScopeResolverStub{})(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Fatal("next handler called")
	}))
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/", nil))
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d body=%s", recorder.Code, recorder.Body.String())
	}
}
