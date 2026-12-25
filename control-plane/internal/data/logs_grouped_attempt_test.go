package data

import "testing"

func TestLyraCallAttemptValidation(t *testing.T) {
	str := func(value string) *string { return &value }
	start := str("2026-10-08T12:00:00.123456789Z")
	end := str("2026-10-08T12:00:01Z")
	for _, role := range []string{"panel", "researcher", "analyst", "verifier", "synthesizer", "router", "answer"} {
		for _, status := range []string{"running", "succeeded", "failed", "cancelled"} {
			row := lyraCallRow{AttemptRole: str(role), AttemptStatus: str(status), AttemptStartedAt: start, AttemptEndedAt: end}
			if got := row.lyraAttempt(); got == nil || got.Role != role || got.Status != status || got.EndedAt == nil {
				t.Errorf("role=%q status=%q attempt=%+v", role, status, got)
			}
		}
	}
	for _, row := range []lyraCallRow{
		{AttemptRole: nil, AttemptStatus: str("failed"), AttemptStartedAt: start},
		{AttemptRole: str("unknown"), AttemptStatus: str("failed"), AttemptStartedAt: start},
		{AttemptRole: str("panel"), AttemptStatus: nil, AttemptStartedAt: start},
		{AttemptRole: str("panel"), AttemptStatus: str("unknown"), AttemptStartedAt: start},
		{AttemptRole: str("panel"), AttemptStatus: str("failed"), AttemptStartedAt: nil},
		{AttemptRole: str("panel"), AttemptStatus: str("failed"), AttemptStartedAt: str("not-a-time")},
		{AttemptRole: str("panel"), AttemptStatus: str("failed"), AttemptStartedAt: start, AttemptEndedAt: str("not-a-time")},
	} {
		if got := row.lyraAttempt(); got != nil {
			t.Errorf("invalid row=%+v projected as %+v", row, got)
		}
	}
	row := lyraCallRow{AttemptRole: str("panel"), AttemptStatus: str("running"), AttemptStartedAt: start}
	if got := row.lyraAttempt(); got == nil || got.EndedAt != nil {
		t.Fatalf("running attempt=%+v, want no end time", got)
	}
}
