package data

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
)

func TestBuildChatUpstreamMessageRequestMapsAttachmentsAcrossProtocols(t *testing.T) {
	pdf := base64.StdEncoding.EncodeToString([]byte("%PDF-1.7\n"))
	text := base64.StdEncoding.EncodeToString([]byte("sheet value"))
	prompt := &biz.Message{Role: "user", Content: "inspect", Attachments: []*biz.Attachment{
		{Filename: "sample.pdf", MIMEType: "application/pdf", Representation: "native", Encoding: "base64", Data: pdf},
		{Filename: "book.xlsx", MIMEType: "text/plain", SourceMIMEType: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", Representation: "extracted_text", Encoding: "base64", Data: text},
	}}
	tests := []struct {
		name     string
		model    *biz.CatalogModel
		wantPath string
		markers  []string
	}{
		{"OpenAI Chat", &biz.CatalogModel{APIProtocols: []string{biz.APIProtocolOpenAIChatCompletions}}, "/v1/chat/completions", []string{`"type":"file"`, `"file_data":"JVBERi0xLjcK"`, "sheet value"}},
		{"OpenAI Responses", &biz.CatalogModel{APIProtocols: []string{biz.APIProtocolOpenAIResponses}}, "/v1/responses", []string{`"type":"input_file"`, `"file_data":"JVBERi0xLjcK"`, "sheet value"}},
		{"Anthropic", &biz.CatalogModel{APIProtocols: []string{biz.APIProtocolAnthropicMessages}, MaxOutputTokens: 4096}, "/v1/messages", []string{`"type":"document"`, `"type":"base64"`, "sheet value"}},
		{"Gemini", &biz.CatalogModel{APIProtocols: []string{biz.APIProtocolGeminiGenerateContent}}, "/v1beta/models/test-model:streamGenerateContent?alt=sse", []string{`"inline_data"`, `"mime_type":"application/pdf"`, "sheet value"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req, err := buildChatUpstreamMessageRequest(tt.model, "test-model", nil, prompt, "", "")
			if err != nil {
				t.Fatalf("build request: %v", err)
			}
			if req.Path != tt.wantPath {
				t.Fatalf("path = %q, want %q", req.Path, tt.wantPath)
			}
			for _, marker := range tt.markers {
				if !strings.Contains(string(req.Body), marker) {
					t.Fatalf("request missing %q: %s", marker, req.Body)
				}
			}
			if strings.Contains(string(req.Body), `"file_data":"data:`) {
				t.Fatalf("OpenAI file_data must contain raw Base64, not a data URL: %s", req.Body)
			}
		})
	}
}

func TestParseOpenAIResponsesCompletedUsage(t *testing.T) {
	frame := parseChatStreamFrame(chatProtocolResponses, `{"type":"response.completed","response":{"usage":{"input_tokens":12,"output_tokens":7,"output_tokens_details":{"reasoning_tokens":3}}}}`)
	if !frame.Done || frame.TokensInput != 12 || frame.TokensOutput != 7 || frame.TokensReasoning != 3 {
		raw, _ := json.Marshal(frame)
		t.Fatalf("unexpected frame: %s", raw)
	}
}
