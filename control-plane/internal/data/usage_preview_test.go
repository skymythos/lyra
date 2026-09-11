package data

import (
	"strings"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
)

func TestUsageAnalyticsScopeExcludesPreviewExecutionsByDefault(t *testing.T) {
	for _, alias := range []string{"", "ur"} {
		scope, _ := usageScope(alias, biz.UserScope{AllUsers: true})
		if !strings.Contains(scope, `"preview":true`) || !strings.Contains(scope, "billing_breakdown") {
			t.Fatalf("alias=%q scope=%q", alias, scope)
		}
	}
}
