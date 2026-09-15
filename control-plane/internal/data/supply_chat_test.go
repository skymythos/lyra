package data

import "testing"

func TestPlaygroundProtocolForOffer(t *testing.T) {
	tests := []struct {
		name string
		c    chatSupplyCandidate
		want string
	}{
		{
			name: "openai family prefers chat completions",
			c: chatSupplyCandidate{
				SupplyModelOffer: SupplyModelOffer{Protocols: []byte(`["openai_chat_completions","anthropic_messages"]`)},
				ProviderProtocol: "openai",
				BaseURL:          "https://api.example.com",
			},
			want: "openai_chat_completions",
		},
		{
			name: "anthropic family uses messages",
			c: chatSupplyCandidate{
				SupplyModelOffer: SupplyModelOffer{Protocols: []byte(`["anthropic_messages"]`)},
				ProviderProtocol: "anthropic",
				BaseURL:          "https://api.anthropic.example.com",
			},
			want: "anthropic_messages",
		},
		{
			name: "openai family with responses only uses listed protocol",
			c: chatSupplyCandidate{
				SupplyModelOffer: SupplyModelOffer{Protocols: []byte(`["openai_responses"]`)},
				ProviderProtocol: "openai",
				BaseURL:          "https://api.example.com",
			},
			want: "openai_responses",
		},
		{
			name: "empty protocol list uses family default",
			c: chatSupplyCandidate{
				ProviderProtocol: "openai",
				BaseURL:          "https://api.example.com",
			},
			want: "openai_chat_completions",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := playgroundProtocolForOffer(&tt.c); got != tt.want {
				t.Fatalf("playgroundProtocolForOffer() = %q, want %q", got, tt.want)
			}
		})
	}
}
