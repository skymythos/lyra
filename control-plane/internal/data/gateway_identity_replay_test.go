package data

import (
	"encoding/json"
	"testing"
)

func TestUsageReplayComparesUserIdentityByValue(t *testing.T) {
	for _, path := range []struct {
		name  string
		match func(*UsageRecord, *UsageRecord) bool
	}{
		{"terminal_replay", sameTerminalUsageFacts},
		{"unknown_confirmation", sameUnknownConfirmationIdentity},
	} {
		t.Run(path.name, func(t *testing.T) {
			for _, scenario := range []struct {
				name    string
				leftID  *int64
				rightID *int64
				want    bool
			}{
				{"same_user_separate_allocations", replayUserID(42), replayUserID(42), true},
				{"different_users", replayUserID(42), replayUserID(43), false},
				{"missing_stored_user", nil, replayUserID(42), false},
				{"missing_report_user", replayUserID(42), nil, false},
				{"both_users_missing", nil, nil, true},
				{"missing_is_not_explicit_zero", nil, replayUserID(0), false},
				{"explicit_zero_separate_allocations", replayUserID(0), replayUserID(0), true},
			} {
				t.Run(scenario.name, func(t *testing.T) {
					stored := UsageRecord{
						UserID: scenario.leftID, Model: "fixture-model",
						CostUSD: "0.0031", ToolCostUSD: "0",
					}
					// A database read and a decoded retry own independent allocations.
					wire, err := json.Marshal(stored)
					if err != nil {
						t.Fatal(err)
					}
					var replay UsageRecord
					if err := json.Unmarshal(wire, &replay); err != nil {
						t.Fatal(err)
					}
					replay.UserID = scenario.rightID
					if stored.UserID != nil && stored.UserID == replay.UserID {
						t.Fatal("test must not reuse the stored identity pointer")
					}
					if got := path.match(&stored, &replay); got != scenario.want {
						t.Fatalf("identity match = %v, want %v", got, scenario.want)
					}
				})
			}
		})
	}
}

func replayUserID(value int64) *int64 { return &value }
