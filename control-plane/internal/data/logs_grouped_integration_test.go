package data

import (
	"context"
	"fmt"
	"io"
	"math/big"
	"net/url"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const (
	groupedParentAlpha   = "00000000-0000-0000-0000-0000000000a1"
	groupedParentEmpty   = "00000000-0000-0000-0000-0000000000b2"
	groupedParentBob     = "00000000-0000-0000-0000-0000000000c3"
	groupedParentProject = "00000000-0000-0000-0000-0000000000d4"
	groupedCallBefore    = "00000000-0000-0000-0001-000000000001"
	groupedCallOne       = "00000000-0000-0000-0001-000000000002"
	groupedCallTwo       = "00000000-0000-0000-0001-000000000003"
	groupedWrongKey      = "00000000-0000-0000-0001-000000000004"
	groupedOrphan        = "00000000-0000-0000-0001-000000000005"
	groupedOrdinary      = "00000000-0000-0000-0001-000000000006"
	groupedWrongUser     = "00000000-0000-0000-0001-000000000007"
	groupedMatchedParent = "00000000-0000-0000-0001-000000000008"
	groupedWrongParent   = "00000000-0000-0000-0001-000000000009"
	groupedProjectCall   = "00000000-0000-0000-0001-000000000010"
)

func newGroupedLogsPostgresRepo(t *testing.T) biz.LogsRepo {
	t.Helper()
	dsn := os.Getenv("LYRA_LOGS_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("LYRA_LOGS_TEST_POSTGRES_DSN must point to an isolated test database")
	}
	parsed, err := url.Parse(dsn)
	if err != nil || (parsed.Scheme != "postgres" && parsed.Scheme != "postgresql") || !strings.HasSuffix(parsed.Path, "_test") {
		t.Fatal("LYRA_LOGS_TEST_POSTGRES_DSN must be a PostgreSQL URL for a database ending in _test")
	}
	admin, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	adminSQL, err := admin.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := adminSQL.Close(); err != nil {
			t.Errorf("close admin database: %v", err)
		}
	})
	schema := fmt.Sprintf("lyra_logs_%d_%d", os.Getpid(), time.Now().UnixNano())
	if err := admin.Exec("CREATE SCHEMA " + schema).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := admin.Exec("DROP SCHEMA " + schema + " CASCADE").Error; err != nil {
			t.Errorf("drop test schema: %v", err)
		}
	})
	query := parsed.Query()
	query.Set("options", "-c search_path="+schema)
	parsed.RawQuery = query.Encode()
	db, err := gorm.Open(postgres.Open(parsed.String()), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := sqlDB.Close(); err != nil {
			t.Errorf("close test database: %v", err)
		}
	})
	schemaSQL, err := os.ReadFile("../../migrations/001_schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(string(schemaSQL)).Error; err != nil {
		t.Fatal(err)
	}
	seedGroupedLogs(t, db)
	return NewLogsRepo(&Data{primary: db, analytics: db}, log.NewStdLogger(io.Discard))
}

func seedGroupedLogs(t *testing.T, db *gorm.DB) {
	t.Helper()
	if err := db.Exec(`INSERT INTO users (id, email, email_normalized, password_hash, name)
		VALUES (101, 'alice@example.test', 'alice@example.test', '', 'Alice'),
		       (202, 'bob@example.test', 'bob@example.test', '', 'Bob')`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO projects (id, name) VALUES (303, 'Test project')`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO api_keys (id, scope_type, scope_id, name, secret_hash, secret_prefix)
		VALUES (1001, 'user', 101, 'Alice key', 'test-hash-alice', 'alice'),
		       (2002, 'user', 202, 'Bob key', 'test-hash-bob', 'bob'),
		       (3003, 'project', 303, 'Project key', 'test-hash-project', 'project')`).Error; err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 10, 8, 12, 0, 0, 0, time.UTC)
	reports := []struct {
		id, parent, model, status string
		key                       int64
		user                      any
		at                        time.Time
		input, output             int
	}{
		{"execution-alpha", groupedParentAlpha, "lyra/composed", "completed", 1001, 101, base, 130, 23},
		{"execution-empty", groupedParentEmpty, "lyra/empty", "failed", 1001, 101, base.Add(6 * time.Minute), 9, 4},
		{"execution-bob", groupedParentBob, "lyra/bob", "completed", 2002, 202, base.Add(7 * time.Minute), 5, 2},
		{"execution-project", groupedParentProject, "lyra/project", "completed", 3003, nil, base.Add(8 * time.Minute), 10, 3},
	}
	for _, report := range reports {
		if err := db.Exec(`INSERT INTO lyra_execution_reports
			(execution_id, api_key_id, actor_user_id, parent_request_id, model, model_version,
			 mode, status, input_tokens, output_tokens, total_tokens, attempt_count, duration_ms,
			 payload_hash, report_json, started_at, finished_at)
			VALUES (?, ?, ?, ?, ?, 1, 'composition_v1', ?, ?, ?, ?, 2, 5000, ?, '{}'::jsonb, ?, ?)`,
			report.id, report.key, report.user, report.parent, report.model, report.status,
			report.input, report.output, report.input+report.output, strings.Repeat("a", 64), report.at, report.at.Add(5*time.Second)).Error; err != nil {
			t.Fatal(err)
		}
	}
	calls := []struct {
		id, execution, parent, model, cost string
		key                                int64
		user                               any
		at                                 time.Time
		settled, ok                        bool
	}{
		{groupedCallBefore, "execution-alpha", "", "vendor/first", "0.001000000000000001", 1001, 101, base.Add(-time.Minute), true, true},
		{groupedCallOne, "execution-alpha", "", "vendor/second", "0.002000000000000002", 1001, 101, base.Add(time.Minute), true, true},
		{groupedCallTwo, "execution-alpha", "", "vendor/third", "0.500000000000000000", 1001, 101, base.Add(time.Minute), false, true},
		{groupedWrongKey, "execution-alpha", "", "vendor/foreign-key", "0.100000000000000000", 2002, 202, base.Add(3 * time.Minute), true, true},
		{groupedOrphan, "execution-missing", "", "vendor/orphan", "0.200000000000000000", 1001, 101, base.Add(4 * time.Minute), true, true},
		{groupedOrdinary, "", "", "vendor/ordinary", "0.300000000000000000", 1001, 101, base.Add(5 * time.Minute), true, false},
		{groupedWrongUser, "execution-alpha", "", "vendor/foreign-user", "0.030000000000000000", 1001, 202, base.Add(2 * time.Minute), true, true},
		{groupedMatchedParent, "execution-alpha", groupedParentAlpha, "vendor/matched-parent", "0.004000000000000004", 1001, 101, base.Add(90 * time.Second), true, true},
		{groupedWrongParent, "execution-alpha", groupedParentBob, "vendor/wrong-parent", "0.070000000000000000", 1001, 101, base.Add(150 * time.Second), true, true},
		{groupedProjectCall, "execution-project", "", "vendor/project", "0.008000000000000008", 3003, nil, base.Add(8*time.Minute + 30*time.Second), true, true},
		{groupedOrdinary, "", "", "vendor/duplicate", "0.900000000000000000", 2002, 202, base.Add(9 * time.Minute), true, true},
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT set_config('app.billing_settlement_version', '2', true)").Error; err != nil {
			return err
		}
		for _, call := range calls {
			var execution, parent any
			if call.execution != "" {
				execution = call.execution
			}
			if call.parent != "" {
				parent = call.parent
			}
			billingStatus := "waiting_bill"
			if call.settled {
				billingStatus = "settled"
			}
			if err := tx.Exec("INSERT INTO usage_settlement_keys (api_key_id, request_id, usage_ts) VALUES (?, ?, ?)", call.key, call.id, call.at).Error; err != nil {
				return err
			}
			if err := tx.Exec(`INSERT INTO usage_records
				(request_id, lyra_execution_id, lyra_parent_request_id, api_key_id, user_id, model, family, vendor,
				 first_token_ms, duration_ms, input_tokens, output_tokens, cost_usd_cents, cost_usd,
				 billing_status, settled, ok, ts)
				VALUES (?, ?, ?, ?, ?, ?, 'test', 'test', 0, 1000, 10, 2, 0, ?, ?, ?, ?, ?)`,
				call.id, execution, parent, call.key, call.user, call.model, call.cost, billingStatus, call.settled, call.ok, call.at).Error; err != nil {
				return err
			}
		}
		return tx.Exec(`UPDATE usage_records
			SET request_path = '/foreign/private', route_trace = '{"policy_name":"Bob-only-policy"}'::jsonb
			WHERE api_key_id = ? AND request_id = ?`, 2002, groupedWrongKey).Error
	}); err != nil {
		t.Fatal(err)
	}
}

func groupedLogIDs(items []*biz.LogItem) []string {
	ids := make([]string, 0, len(items))
	for _, item := range items {
		if item.LyraExecution != nil {
			ids = append(ids, item.LyraExecution.ExecutionID)
		} else {
			ids = append(ids, item.RequestID)
		}
	}
	return ids
}

func requireGroupedLogIDs(t *testing.T, repo biz.LogsRepo, scope biz.UserScope, filter biz.LogFilter, offset, limit int, wantTotal int64, want []string) []*biz.LogItem {
	t.Helper()
	items, total, err := repo.List(context.Background(), scope, filter, offset, limit)
	if err != nil {
		t.Fatalf("list logs: %v", err)
	}
	if total != wantTotal || !reflect.DeepEqual(groupedLogIDs(items), want) {
		t.Fatalf("total=%d ids=%v, want total=%d ids=%v", total, groupedLogIDs(items), wantTotal, want)
	}
	return items
}

func requireGroupedCost(t *testing.T, got, want string) {
	t.Helper()
	actual, ok := new(big.Rat).SetString(got)
	if !ok {
		t.Fatalf("invalid cost %q", got)
	}
	expected, ok := new(big.Rat).SetString(want)
	if !ok || actual.Cmp(expected) != 0 {
		t.Fatalf("cost=%q, want %q", got, want)
	}
}

func TestLogsGroupedPostgres(t *testing.T) {
	repo := newGroupedLogsPostgresRepo(t)
	base := time.Date(2026, 10, 8, 12, 0, 0, 0, time.UTC)
	admin := biz.UserScope{ActorUserID: 101, AllUsers: true}
	alice := biz.UserScope{ActorUserID: 101}
	bob := biz.UserScope{ActorUserID: 202}
	filter := biz.LogFilter{View: biz.LogViewGrouped, From: base, To: base.Add(time.Hour)}
	want := []string{groupedOrdinary, "execution-project", "execution-bob", "execution-empty", groupedOrdinary, groupedOrphan, groupedWrongKey, groupedWrongParent, groupedWrongUser, "execution-alpha"}

	t.Run("legacy view remains raw", func(t *testing.T) {
		legacy := filter
		legacy.View = ""
		items, total, err := repo.List(context.Background(), admin, legacy, 0, 20)
		if err != nil {
			t.Fatal(err)
		}
		if total != 10 || len(items) != 10 {
			t.Fatalf("legacy total=%d items=%d, want 10", total, len(items))
		}
		for _, item := range items {
			if item.LyraExecution != nil {
				t.Fatalf("legacy view contains an execution summary: %+v", item)
			}
		}
	})

	t.Run("legacy search preserves member isolation", func(t *testing.T) {
		legacy := filter
		legacy.View = ""
		for _, query := range []string{"vendor/foreign-key", "/foreign/private", "bob-only-policy"} {
			legacy.Query = query
			requireGroupedLogIDs(t, repo, admin, legacy, 0, 20, 1, []string{groupedWrongKey})
			requireGroupedLogIDs(t, repo, alice, legacy, 0, 20, 0, []string{})
		}
	})

	t.Run("grouping totals pagination and settled cost", func(t *testing.T) {
		items := requireGroupedLogIDs(t, repo, admin, filter, 0, 20, 10, want)
		alpha := items[9]
		if alpha.RequestID != groupedParentAlpha || alpha.APIKeyID != 1001 || !alpha.Time.Equal(base) {
			t.Fatalf("unexpected parent facts: %+v", alpha)
		}
		summary := alpha.LyraExecution
		if !summary.StartedAt.Equal(base) || summary.FinishedAt == nil || !summary.FinishedAt.Equal(base.Add(5*time.Second)) {
			t.Fatalf("unexpected execution times: %+v", summary)
		}
		if summary.Model != "lyra/composed" || summary.Mode != "composition_v1" || summary.Status != "completed" || summary.AttemptCount != 2 {
			t.Fatalf("unexpected execution facts: %+v", summary)
		}
		if summary.InputTokens != 130 || summary.OutputTokens != 23 || summary.TotalTokens != 153 {
			t.Fatalf("unexpected execution tokens: %+v", summary)
		}
		requireGroupedCost(t, summary.CostUSD, "0.007000000000000007")
		if items[3].LyraExecution.Status != "failed" || items[3].LyraExecution.TotalTokens != 13 {
			t.Fatalf("execution without calls missing report facts: %+v", items[3].LyraExecution)
		}
		requireGroupedCost(t, items[3].LyraExecution.CostUSD, "0")
		for offset := 0; offset < len(want); offset += 2 {
			requireGroupedLogIDs(t, repo, admin, filter, offset, 2, 10, want[offset:offset+2])
		}
	})

	t.Run("member and key isolation", func(t *testing.T) {
		aliceRows := []string{"execution-empty", groupedOrdinary, groupedOrphan, groupedWrongParent, "execution-alpha"}
		items := requireGroupedLogIDs(t, repo, alice, filter, 0, 20, 5, aliceRows)
		requireGroupedCost(t, items[4].LyraExecution.CostUSD, "0.007000000000000007")
		key := int64(2002)
		byKey := filter
		byKey.APIKeyID = &key
		requireGroupedLogIDs(t, repo, admin, byKey, 0, 20, 3, []string{groupedOrdinary, "execution-bob", groupedWrongKey})
		user := int64(101)
		byUser := filter
		byUser.UserID = &user
		filtered := requireGroupedLogIDs(t, repo, admin, byUser, 0, 20, 5, aliceRows)
		requireGroupedCost(t, filtered[4].LyraExecution.CostUSD, "0.007000000000000007")
	})

	t.Run("project key groups null owners", func(t *testing.T) {
		key := int64(3003)
		byKey := filter
		byKey.APIKeyID = &key
		items := requireGroupedLogIDs(t, repo, admin, byKey, 0, 20, 1, []string{"execution-project"})
		requireGroupedCost(t, items[0].LyraExecution.CostUSD, "0.008000000000000008")
		calls := filter
		calls.View = biz.LogViewLyraCalls
		calls.ExecutionID = "execution-project"
		requireGroupedLogIDs(t, repo, admin, calls, 0, 20, 1, []string{groupedProjectCall})
	})

	t.Run("search and filters", func(t *testing.T) {
		for _, query := range []string{groupedParentAlpha, groupedCallBefore, groupedMatchedParent, "LYRA/COMPOSED"} {
			t.Run(query, func(t *testing.T) {
				searched := filter
				searched.Query = query
				requireGroupedLogIDs(t, repo, alice, searched, 0, 20, 1, []string{"execution-alpha"})
			})
		}
		searched := filter
		searched.Query = "execution-alpha"
		requireGroupedLogIDs(t, repo, alice, searched, 0, 20, 2, []string{groupedWrongParent, "execution-alpha"})
		searched.Query = groupedWrongParent
		requireGroupedLogIDs(t, repo, alice, searched, 0, 20, 1, []string{groupedWrongParent})
		byModel := filter
		byModel.Model = "lyra/composed"
		requireGroupedLogIDs(t, repo, alice, byModel, 0, 20, 1, []string{"execution-alpha"})
		failed := filter
		failed.Status = "fail"
		requireGroupedLogIDs(t, repo, alice, failed, 0, 20, 2, []string{"execution-empty", groupedOrdinary})
	})

	t.Run("reported children stay grouped when their parent is outside the window", func(t *testing.T) {
		narrow := filter
		narrow.From = base.Add(time.Minute)
		narrow.To = base.Add(5 * time.Minute)
		requireGroupedLogIDs(t, repo, alice, narrow, 0, 20, 2, []string{groupedOrphan, groupedWrongParent})
	})

	t.Run("child calls cross the list window and retain stable order", func(t *testing.T) {
		calls := filter
		calls.View = biz.LogViewLyraCalls
		calls.ExecutionID = "execution-alpha"
		children := []string{groupedCallBefore, groupedCallOne, groupedCallTwo, groupedMatchedParent}
		requireGroupedLogIDs(t, repo, alice, calls, 0, 20, 4, children)
		requireGroupedLogIDs(t, repo, admin, calls, 0, 20, 4, children)
		requireGroupedLogIDs(t, repo, alice, calls, 1, 1, 4, []string{groupedCallOne})
		calls.ExecutionID = "execution-empty"
		requireGroupedLogIDs(t, repo, alice, calls, 0, 20, 0, []string{})
	})

	t.Run("child calls require a visible report", func(t *testing.T) {
		calls := filter
		calls.View = biz.LogViewLyraCalls
		for _, tc := range []struct {
			scope biz.UserScope
			id    string
		}{{bob, "execution-alpha"}, {alice, "execution-bob"}, {alice, "execution-project"}, {admin, "execution-missing"}} {
			calls.ExecutionID = tc.id
			_, _, err := repo.List(context.Background(), tc.scope, calls, 0, 20)
			if appErr := apierr.From(err); appErr == nil || appErr.Code != apierr.ResourceNotFound {
				t.Fatalf("scope=%+v execution=%s error=%v, want ResourceNotFound", tc.scope, tc.id, err)
			}
		}
	})

	t.Run("detail selects duplicate request ids by key without crossing scope", func(t *testing.T) {
		aliceKey, bobKey, missingKey := int64(1001), int64(2002), int64(9999)
		for _, tc := range []struct {
			scope     biz.UserScope
			key       *int64
			wantKey   int64
			wantModel string
		}{
			{admin, &aliceKey, 1001, "vendor/ordinary"},
			{admin, &bobKey, 2002, "vendor/duplicate"},
			{alice, nil, 1001, "vendor/ordinary"},
			{alice, &bobKey, 0, ""},
			{admin, &missingKey, 0, ""},
		} {
			detail, err := repo.Detail(context.Background(), tc.scope, groupedOrdinary, tc.key)
			if err != nil {
				t.Fatalf("detail key=%v: %v", tc.key, err)
			}
			if tc.wantKey == 0 {
				if detail != nil {
					t.Fatalf("detail key=%v crossed scope: %+v", tc.key, detail)
				}
				continue
			}
			if detail == nil || detail.APIKeyID != tc.wantKey || detail.Model != tc.wantModel {
				t.Fatalf("detail=%+v, want key=%d model=%q", detail, tc.wantKey, tc.wantModel)
			}
		}
	})
}
