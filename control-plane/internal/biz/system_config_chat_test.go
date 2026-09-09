package biz

import (
	"encoding/json"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/conf/live"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/configcrypt"
)

func TestChatSystemConfigRequiresOnlyDefaultModelSlug(t *testing.T) {
	valid := map[string]any{"default_model_slug": "  deepseek-v3.2  "}
	if err := validateSystemConfigMap(SystemConfigKeyChat, valid); err != nil {
		t.Fatalf("validate chat config: %v", err)
	}
	if got := valid["default_model_slug"]; got != "deepseek-v3.2" {
		t.Fatalf("normalized default_model_slug = %v", got)
	}

	for _, value := range []map[string]any{
		{},
		{"default_model_slug": ""},
		{"default_model_slug": "deepseek-v3.2", "unexpected": true},
	} {
		if err := validateSystemConfigMap(SystemConfigKeyChat, value); err == nil {
			t.Fatalf("expected invalid chat config: %#v", value)
		}
	}
}

func TestChatSystemConfigOverlayUpdatesLiveDefault(t *testing.T) {
	snapshot := &live.Snapshot{}
	rows := []SystemConfig{{
		Key:   SystemConfigKeyChat,
		Value: json.RawMessage(`{"default_model_slug":"deepseek-v3.2"}`),
	}}
	if err := ApplyDBOverlay(snapshot, rows, configcrypt.New("")); err != nil {
		t.Fatalf("ApplyDBOverlay: %v", err)
	}
	if got := snapshot.Chat.DefaultModelSlug; got != "deepseek-v3.2" {
		t.Fatalf("default model = %q", got)
	}
}
