package data

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"gorm.io/gorm"
)

func TestLyraCallAttemptsPostgres(t *testing.T) {
	repo := newGroupedLogsPostgresRepo(t)
	db := repo.(*logsRepo).data.analyticsDB()
	if err := db.Exec(`UPDATE usage_records SET model = 'vendor/shared'
		WHERE api_key_id = 1001 AND request_id IN (?, ?)`, groupedCallBefore, groupedCallOne).Error; err != nil {
		t.Fatal(err)
	}
	foreignAt := time.Date(2026, 10, 8, 12, 1, 0, 0, time.UTC)
	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT set_config('app.billing_settlement_version', '2', true)").Error; err != nil {
			return err
		}
		if err := tx.Exec("INSERT INTO usage_settlement_keys (api_key_id, request_id, usage_ts) VALUES (?, ?, ?)", 2002, groupedCallOne, foreignAt).Error; err != nil {
			return err
		}
		return tx.Exec(`INSERT INTO usage_records
			(request_id, lyra_execution_id, api_key_id, user_id, model, family, vendor,
			 first_token_ms, duration_ms, input_tokens, output_tokens, cost_usd_cents, cost_usd,
			 billing_status, settled, ok, ts)
			VALUES (?, 'execution-alpha', 2002, 202, 'vendor/foreign', 'test', 'test', 0, 1000, 1, 1, 0, 0, 'settled', true, true, ?)`,
			groupedCallOne, foreignAt).Error
	}); err != nil {
		t.Fatal(err)
	}
	setReport := func(report any) {
		t.Helper()
		raw, err := json.Marshal(report)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Exec("UPDATE lyra_execution_reports SET report_json = ?::jsonb WHERE execution_id = ?", string(raw), "execution-alpha").Error; err != nil {
			t.Fatal(err)
		}
	}
	start := "2026-10-08T12:00:00.123456789Z"
	end := "2026-10-08T12:00:01.987654321Z"
	makeAttempt := func(id, role, status string, ended any) map[string]any {
		return map[string]any{
			"request_id": id, "role": role, "model": "vendor/shared", "status": status,
			"started_at": start, "ended_at": ended, "private_extra": "must-not-be-projected",
		}
	}
	filter := biz.LogFilter{View: biz.LogViewLyraCalls, ExecutionID: "execution-alpha"}
	alice := biz.UserScope{ActorUserID: 101}
	admin := biz.UserScope{ActorUserID: 101, AllUsers: true}
	ids := []string{groupedCallBefore, groupedCallOne, groupedCallTwo, groupedMatchedParent}

	t.Run("same model, distinct roles and pagination", func(t *testing.T) {
		setReport(map[string]any{"attempts": []any{
			makeAttempt(groupedCallBefore, "panel", "succeeded", end),
			makeAttempt(groupedCallOne, "synthesizer", "running", nil),
			makeAttempt(groupedCallTwo, "verifier", "failed", end),
			makeAttempt(groupedMatchedParent, "analyst", "cancelled", end),
			makeAttempt(groupedWrongKey, "answer", "succeeded", end),
		}})
		items := requireGroupedLogIDs(t, repo, alice, filter, 0, 20, 4, ids)
		if items[0].Model != "vendor/shared" || items[1].Model != items[0].Model {
			t.Fatalf("expected the same physical model: %q %q", items[0].Model, items[1].Model)
		}
		roles := []string{"panel", "synthesizer", "verifier", "analyst"}
		statuses := []string{"succeeded", "running", "failed", "cancelled"}
		startedAt, _ := time.Parse(time.RFC3339Nano, start)
		endedAt, _ := time.Parse(time.RFC3339Nano, end)
		for i, item := range items {
			attempt := item.LyraAttempt
			if item.APIKeyID != 1001 || item.UserID != 101 || attempt == nil || attempt.Role != roles[i] || attempt.Status != statuses[i] || !attempt.StartedAt.Equal(startedAt) {
				t.Fatalf("item %d has unexpected attempt or scope: %+v / %+v", i, item, attempt)
			}
			if i == 1 && attempt.EndedAt != nil || i != 1 && (attempt.EndedAt == nil || !attempt.EndedAt.Equal(endedAt)) {
				t.Fatalf("item %d ended_at=%v", i, attempt.EndedAt)
			}
			page := requireGroupedLogIDs(t, repo, alice, filter, i, 1, 4, ids[i:i+1])
			if page[0].LyraAttempt == nil || page[0].LyraAttempt.Role != roles[i] {
				t.Fatalf("page %d has unexpected attempt: %+v", i, page[0].LyraAttempt)
			}
		}
		requireGroupedLogIDs(t, repo, admin, filter, 0, 20, 4, ids)
		_, _, err := repo.List(context.Background(), biz.UserScope{ActorUserID: 202}, filter, 0, 20)
		if appErr := apierr.From(err); appErr == nil || appErr.Code != apierr.ResourceNotFound {
			t.Fatalf("other user error=%v, want ResourceNotFound", err)
		}
	})

	t.Run("old or malformed reports do not affect calls", func(t *testing.T) {
		for _, report := range []any{
			map[string]any{},
			map[string]any{"attempts": nil},
			map[string]any{"attempts": map[string]any{"request_id": groupedCallBefore}},
			map[string]any{"attempts": []any{
				makeAttempt(groupedCallBefore, "panel", "succeeded", end),
				makeAttempt(groupedCallBefore, "unknown", "succeeded", end),
				makeAttempt(groupedCallOne, "unknown", "succeeded", end),
				makeAttempt(groupedCallTwo, "verifier", "unexpected", end),
				makeAttempt(groupedMatchedParent, "analyst", "failed", "not-a-time"),
				"not-an-object", nil,
			}},
		} {
			setReport(report)
			items := requireGroupedLogIDs(t, repo, alice, filter, 0, 20, 4, ids)
			for _, item := range items {
				if item.LyraAttempt != nil {
					t.Fatalf("report=%v request=%s unexpectedly projected: %+v", report, item.RequestID, item.LyraAttempt)
				}
			}
		}
	})

	t.Run("default view has no attempt projection", func(t *testing.T) {
		setReport(map[string]any{"attempts": []any{makeAttempt(groupedCallOne, "panel", "succeeded", end)}})
		base := time.Date(2026, 10, 8, 12, 0, 0, 0, time.UTC)
		legacy := biz.LogFilter{From: base.Add(-time.Hour), To: base.Add(time.Hour)}
		items, _, err := repo.List(context.Background(), alice, legacy, 0, 100)
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range items {
			if item.LyraAttempt != nil {
				t.Fatalf("default view includes attempt: %+v", item.LyraAttempt)
			}
		}
	})
}

func TestLyraAttemptReportPersistedPostgres(t *testing.T) {
	repo := newGroupedLogsPostgresRepo(t)
	db := repo.(*logsRepo).data.primaryDB()
	if err := db.Exec("INSERT INTO lyra_model_versions (slug, version, definition) VALUES ('lyra/composed', 1, '{}'::jsonb)").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("UPDATE usage_records SET lyra_execution_id = ? WHERE api_key_id = ? AND request_id = ?", "execution-saved", 1001, groupedCallOne).Error; err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(map[string]any{
		"api_key_id": 1001, "parent_request_id": groupedParentAlpha, "execution_id": "execution-saved",
		"status": "completed", "attempt_count": 1, "duration_ms": 500, "model_id": "lyra/composed", "model_version": 1,
		"metadata": map[string]any{"mode": "composition_v1"},
		"attempts": []any{map[string]any{
			"request_id": groupedCallOne, "role": "researcher", "model": "vendor/shared", "status": "succeeded",
			"started_at": "2026-10-08T12:00:00.123456789Z", "ended_at": "2026-10-08T12:00:00.623456789Z",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var report biz.LyraExecutionReport
	if err := json.Unmarshal(raw, &report); err != nil {
		t.Fatal(err)
	}
	report.Raw = raw
	if err := NewLyraRepo(repo.(*logsRepo).data).SaveLyraExecution(context.Background(), report); err != nil {
		t.Fatal(err)
	}
	items := requireGroupedLogIDs(t, repo, biz.UserScope{ActorUserID: 101},
		biz.LogFilter{View: biz.LogViewLyraCalls, ExecutionID: "execution-saved"}, 0, 20, 1, []string{groupedCallOne})
	attempt := items[0].LyraAttempt
	if attempt == nil || attempt.Role != "researcher" || attempt.Status != "succeeded" || attempt.EndedAt == nil ||
		attempt.StartedAt.Format(time.RFC3339Nano) != "2026-10-08T12:00:00.123456789Z" ||
		attempt.EndedAt.Format(time.RFC3339Nano) != "2026-10-08T12:00:00.623456789Z" {
		t.Fatalf("persisted attempt=%+v", attempt)
	}
}
