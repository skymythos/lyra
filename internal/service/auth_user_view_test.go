package service

import (
	"encoding/json"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
)

func TestUserViewAlwaysSerializesOAuthBindingsAsArray(t *testing.T) {
	payload, err := json.Marshal(toUserView(&biz.User{}))
	if err != nil {
		t.Fatal(err)
	}

	var decoded map[string]any
	if err := json.Unmarshal(payload, &decoded); err != nil {
		t.Fatal(err)
	}
	bindings, exists := decoded["oauth_bindings"]
	if !exists {
		t.Fatal("oauth_bindings is missing")
	}
	if list, ok := bindings.([]any); !ok || len(list) != 0 {
		t.Fatalf("oauth_bindings = %#v, want []", bindings)
	}
}
