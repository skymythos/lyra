package service

import (
	"encoding/json"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
)

func rawLimits(t *testing.T, values map[string]any) map[string]json.RawMessage {
	t.Helper()
	encoded, err := json.Marshal(values)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	return decoded
}

func TestAPIKeyViewProjectsSecretCapability(t *testing.T) {
	view := toAPIKeyView(&biz.APIKey{ID: 1, WorkspaceID: 2, CanReveal: true})
	if !view.CanReveal {
		t.Fatal("API-key view must project can_reveal")
	}
}

func TestSecretResponsesOmitPlaintextWithoutCapability(t *testing.T) {
	created := createAPIKeyResponse(&biz.CreateResult{
		Key: &biz.APIKey{ID: 1, WorkspaceID: 2, CanReveal: false},
	})
	if _, ok := created["full_secret"]; ok {
		t.Fatal("create response must omit full_secret without capability")
	}

	rotated := rotateAPIKeyResponse(&biz.RotateResult{
		Key: &biz.APIKey{ID: 1, WorkspaceID: 2, CanReveal: false},
	})
	if _, ok := rotated["full_secret"]; ok {
		t.Fatal("rotate response must omit full_secret without capability")
	}
}
