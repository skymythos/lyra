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
	view := toAPIKeyView(&biz.APIKey{ID: 1, UserID: 2, CanReveal: true})
	if !view.CanReveal {
		t.Fatal("API-key view must project can_reveal")
	}
}

func TestAPIKeyViewNeverIncludesSecretMaterial(t *testing.T) {
	raw, err := json.Marshal(toAPIKeyView(&biz.APIKey{ID: 1, UserID: 2, CanReveal: true, SecretEncrypted: "encrypted-secret"}))
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"full_secret", "secret_encrypted", "workspace_id", "member_id", "owner_user_id"} {
		if _, ok := fields[field]; ok {
			t.Fatalf("unexpected field %s", field)
		}
	}
}
