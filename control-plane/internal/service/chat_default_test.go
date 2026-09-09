package service

import (
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
)

func TestResolveConfiguredChatDefaultUsesOnlyAvailableChatModel(t *testing.T) {
	models := []*biz.CatalogModel{{Slug: "claude-sonnet"}, {Slug: "deepseek-v3.2"}}

	if got := resolveConfiguredChatDefault(models, "claude-sonnet", "deepseek-v3.2"); got != "deepseek-v3.2" {
		t.Fatalf("configured default = %q", got)
	}
	if got := resolveConfiguredChatDefault(models, "claude-sonnet", "retired-model"); got != "claude-sonnet" {
		t.Fatalf("retired configured model fallback = %q", got)
	}
	if got := resolveConfiguredChatDefault(models, "claude-sonnet", ""); got != "claude-sonnet" {
		t.Fatalf("missing configured model fallback = %q", got)
	}
}
