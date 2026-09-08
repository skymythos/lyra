package data

import (
	"strings"
	"testing"
)

func TestUsageAnalyticsScopeExcludesPreviewExecutionsByDefault(t *testing.T) {
	for _, alias := range []string{"", "ur"} {
		scope, _ := usageScope(alias, nil)
		if !strings.Contains(scope, `"preview":true`) || !strings.Contains(scope, "billing_breakdown") {
			t.Fatalf("alias=%q scope=%q", alias, scope)
		}
	}
}
