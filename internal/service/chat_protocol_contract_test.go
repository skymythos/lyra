package service

import (
	"encoding/json"
	"testing"
)

func TestSendMessageRequestBindsSelectedAPIProtocol(t *testing.T) {
	var request sendMessageRequest
	if err := json.Unmarshal([]byte(`{"workspace_id":"ws_1","model_slug":"gpt-5","api_protocol":"openai_responses"}`), &request); err != nil {
		t.Fatal(err)
	}
	if request.APIProtocol != "openai_responses" {
		t.Fatalf("api_protocol = %q", request.APIProtocol)
	}
}
