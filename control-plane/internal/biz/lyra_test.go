package biz

import (
	"fmt"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"testing"
)

func TestLyraAutoCandidateLimits(t *testing.T) {
	for _, count := range []int{255, 256, 257} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			candidates := make([]LyraCandidate, 0, count+1)
			for i := 0; i < count; i++ {
				candidates = append(candidates, LyraCandidate{Model: fmt.Sprintf("model-%03d", i)})
			}
			candidates = append(candidates, candidates[0])
			available := map[string][]LyraCandidate{LyraProtocolChat: candidates}
			model := LyraModel{Mode: "auto", APIProtocols: []string{LyraProtocolChat}, RouterModels: map[string]string{LyraProtocolChat: candidates[0].Model}}
			_, err := BuildLyraDefinition(model, 1, available)
			if count <= 256 && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if count > 256 && (err == nil || apierr.From(err).Code != apierr.ValidationFailed) {
				t.Fatalf("expected validation error, got %v", err)
			}
		})
	}
}

func TestLyraAutoTotalCandidateLimit(t *testing.T) {
	chat := make([]LyraCandidate, 256)
	for i := range chat {
		chat[i].Model = fmt.Sprintf("model-%03d", i)
	}
	available := map[string][]LyraCandidate{LyraProtocolChat: chat, LyraProtocolResponses: {{Model: "other"}}}
	model := LyraModel{Mode: "auto", APIProtocols: []string{LyraProtocolChat, LyraProtocolResponses}, RouterModels: map[string]string{LyraProtocolChat: chat[0].Model, LyraProtocolResponses: "other"}}
	_, err := BuildLyraDefinition(model, 1, available)
	if err == nil || apierr.From(err).Code != apierr.ValidationFailed {
		t.Fatalf("expected validation error, got %v", err)
	}
}

func TestLyraCompositionCandidateLimit(t *testing.T) {
	candidates := []LyraCandidate{{Model: "a"}, {Model: "b"}, {Model: "c"}, {Model: "d"}, {Model: "e"}}
	available := map[string][]LyraCandidate{LyraProtocolChat: candidates}
	model := LyraModel{Mode: "composition", APIProtocols: []string{LyraProtocolChat}, ProtocolCompositions: map[string]LyraComposition{LyraProtocolChat: {CandidateModels: []string{"a", "b", "c", "d"}, SynthesizerModel: "e"}}}
	if _, err := BuildLyraDefinition(model, 1, available); err != nil {
		t.Fatalf("four candidates: %v", err)
	}
	model.ProtocolCompositions[LyraProtocolChat] = LyraComposition{CandidateModels: []string{"a", "b", "c", "d", "e"}, SynthesizerModel: "e"}
	if _, err := BuildLyraDefinition(model, 1, available); err == nil || apierr.From(err).Code != apierr.ValidationFailed {
		t.Fatalf("five candidates: %v", err)
	}
}
