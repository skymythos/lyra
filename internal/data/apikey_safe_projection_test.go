package data

import (
	"strings"
	"testing"
)

func TestAPIKeySafeProjectionExcludesSecretMaterial(t *testing.T) {
	normalized := strings.ToLower(apiKeySafeColumns)
	for _, forbidden := range []string{"secret_hash", "secret_encrypted"} {
		if strings.Contains(normalized, forbidden) {
			t.Fatalf("apiKeySafeColumns includes sensitive column %q", forbidden)
		}
	}
	for _, required := range []string{"api_keys.id", "api_keys.secret_prefix", "api_keys.status"} {
		if !strings.Contains(normalized, required) {
			t.Fatalf("apiKeySafeColumns is missing required summary column %q", required)
		}
	}
}
