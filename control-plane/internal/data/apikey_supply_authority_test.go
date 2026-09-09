package data

import (
	"context"
	"testing"
)

type emptySupplyAuthority struct{}

func (emptySupplyAuthority) WorkspaceSupplyProjection(context.Context, int64) (bool, []string, map[string][]string, error) {
	return false, []string{}, map[string][]string{}, nil
}

func TestEmptySupplyInventoryCannotFallBackToLegacyFunding(t *testing.T) {
	writer := &APIKeyCacheWriter{supply: emptySupplyAuthority{}}
	enabled, models, _, err := writer.workspaceSupplyProjection(context.Background(), 1)
	if err != nil || !enabled || len(models) != 0 {
		t.Fatalf("empty supply must remain authoritative: enabled=%v models=%v err=%v", enabled, models, err)
	}
}
