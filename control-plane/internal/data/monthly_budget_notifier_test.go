package data

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/configcrypt"
)

type monthlyBudgetMailPayloadMatcher struct {
	kind      string
	sourceRef string
	timezone  string
}

func (m monthlyBudgetMailPayloadMatcher) Match(value driver.Value) bool {
	raw, ok := value.([]byte)
	if !ok {
		return false
	}
	var payload struct {
		Kind      string `json:"kind"`
		SourceRef string `json:"source_ref"`
		Timezone  string `json:"timezone"`
	}
	return json.Unmarshal(raw, &payload) == nil &&
		payload.Kind == m.kind && payload.SourceRef == m.sourceRef && payload.Timezone == m.timezone
}

func intPointer(value int) *int          { return &value }
func stringPointer(value string) *string { return &value }

func TestBudgetNotificationThresholdRoundsUpWithoutOverflow(t *testing.T) {
	tests := []struct {
		budget  int64
		percent int
		want    int64
	}{
		{budget: 10_000, percent: 80, want: 8_000},
		{budget: 1, percent: 80, want: 1},
		{budget: 101, percent: 80, want: 81},
		{budget: 101, percent: 100, want: 101},
	}
	for _, test := range tests {
		if got := budgetNotificationThreshold(test.budget, test.percent); got != test.want {
			t.Fatalf("threshold(%d, %d) = %d, want %d", test.budget, test.percent, got, test.want)
		}
	}
}

func TestReachedMonthlyBudgetStagesUsesFixed80And100Boundaries(t *testing.T) {
	tests := []struct {
		spend int64
		want  []int
	}{
		{spend: 7_999, want: nil},
		{spend: 8_000, want: []int{80}},
		{spend: 9_999, want: []int{80}},
		{spend: 10_000, want: []int{80, 100}},
	}
	for _, test := range tests {
		got := reachedMonthlyBudgetStages(test.spend, 10_000)
		if len(got) != len(test.want) {
			t.Fatalf("spend %d stages = %v, want %v", test.spend, got, test.want)
		}
		for index := range got {
			if got[index] != test.want[index] {
				t.Fatalf("spend %d stages = %v, want %v", test.spend, got, test.want)
			}
		}
	}
}

func TestMonthlyBudgetFixedStageIdentityRejectsLegacyCadenceRows(t *testing.T) {
	for _, stage := range monthlyBudgetStages {
		issuance := &MonthlyBudgetNotificationIssuance{StagePercent: intPointer(stage)}
		got, ok := fixedMonthlyBudgetStage(issuance)
		if !ok || got != stage {
			t.Fatalf("fixed stage = %d, %v; want %d, true", got, ok, stage)
		}
	}
	if _, ok := fixedMonthlyBudgetStage(&MonthlyBudgetNotificationIssuance{NotificationPercent: 80}); ok {
		t.Fatal("legacy cadence row without stage_percent was treated as fixed")
	}
}

func TestCurrentWorkspaceMonthSpendUsesAuthoritativePhysicalUsageRange(t *testing.T) {
	db, mock := newGatewaySettlementMock(t)
	window, err := biz.ResolveWorkspaceMonth(
		time.Date(2026, 3, 15, 12, 0, 0, 0, time.UTC), "America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	mock.ExpectQuery(`SELECT LEAST\(ROUND\(COALESCE\(SUM\(cost_usd\), 0\) \* 100\), 9223372036854775807\)::bigint FROM "enterprise_usage_records"`).
		WithArgs(int64(42), window.RangeStart, window.RangeEnd).
		WillReturnRows(sqlmock.NewRows([]string{"total"}).AddRow(int64(8123)))

	got, err := currentWorkspaceMonthSpendUsdCents(
		db, 42, biz.WorkspaceTypeEnterprise, window)
	if err != nil {
		t.Fatal(err)
	}
	if got != 8123 {
		t.Fatalf("spend = %d, want 8123", got)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestEnsureMonthlyBudgetIssuancesCreates80Then100AtFullBudget(t *testing.T) {
	db, mock := newGatewaySettlementMock(t)
	repo := &monthlyBudgetNotificationRepo{data: &Data{primary: db}}
	now := time.Date(2026, 7, 31, 16, 30, 0, 0, time.UTC) // August in Shanghai.

	mock.ExpectQuery(`SELECT ug\.workspace_id, ug\.monthly_budget_usd_cents,.*ws\.type AS workspace_type, ws\.timezone FROM usage_guards AS ug JOIN workspaces AS ws.*ORDER BY ug\.workspace_id`).
		WillReturnRows(sqlmock.NewRows([]string{
			"workspace_id", "monthly_budget_usd_cents", "workspace_type", "timezone",
		}).AddRow(int64(42), int64(10_000), biz.WorkspaceTypePersonal, "Asia/Shanghai"))
	mock.ExpectQuery(`SELECT LEAST\(ROUND\(COALESCE\(SUM\(cost_usd\), 0\) \* 100\), 9223372036854775807\)::bigint FROM "personal_usage_records"`).
		WithArgs(
			int64(42),
			time.Date(2026, 7, 31, 16, 0, 0, 0, time.UTC),
			time.Date(2026, 8, 31, 16, 0, 0, 0, time.UTC),
		).
		WillReturnRows(sqlmock.NewRows([]string{"total"}).AddRow(int64(10_000)))
	// Stable sequence values sort 80 before 100 and do not collide with legacy 1..30.
	mock.ExpectExec(`INSERT INTO "monthly_budget_notification_issuances".*"sequence".*"stage_percent".*ON CONFLICT DO NOTHING`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO "monthly_budget_notification_issuances".*"sequence".*"stage_percent".*ON CONFLICT DO NOTHING`).
		WillReturnResult(sqlmock.NewResult(0, 1))

	created, err := repo.EnsureMonthlyBudgetIssuances(context.Background(), now)
	if err != nil {
		t.Fatal(err)
	}
	if created != 2 {
		t.Fatalf("created = %d, want fixed 80 and 100 stages", created)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestEnsureMonthlyBudgetIssuancesBelow80CreatesNothing(t *testing.T) {
	db, mock := newGatewaySettlementMock(t)
	repo := &monthlyBudgetNotificationRepo{data: &Data{primary: db}}
	now := time.Date(2026, 7, 20, 0, 0, 0, 0, time.UTC)

	mock.ExpectQuery(`SELECT ug\.workspace_id, ug\.monthly_budget_usd_cents,.*ws\.timezone FROM usage_guards AS ug`).
		WillReturnRows(sqlmock.NewRows([]string{
			"workspace_id", "monthly_budget_usd_cents", "workspace_type", "timezone",
		}).AddRow(int64(42), int64(10_000), biz.WorkspaceTypePersonal, "UTC"))
	mock.ExpectQuery(`SELECT LEAST\(ROUND\(COALESCE\(SUM\(cost_usd\), 0\) \* 100\), 9223372036854775807\)::bigint FROM "personal_usage_records"`).
		WillReturnRows(sqlmock.NewRows([]string{"total"}).AddRow(int64(7_999)))

	created, err := repo.EnsureMonthlyBudgetIssuances(context.Background(), now)
	if err != nil || created != 0 {
		t.Fatalf("created, err = %d, %v; want 0, nil", created, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestProcessNextMonthlyBudgetIssuanceOrders80Before100(t *testing.T) {
	db, mock := newGatewaySettlementMock(t)
	repo := &monthlyBudgetNotificationRepo{data: &Data{primary: db}}
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT \* FROM "monthly_budget_notification_issuances".*ORDER BY next_attempt_at, created_at, workspace_id, sequence ASC.*FOR UPDATE SKIP LOCKED`).
		WillReturnRows(sqlmock.NewRows([]string{"workspace_id"}))
	mock.ExpectCommit()

	users, processed, err := repo.ProcessNextMonthlyBudgetIssuance(context.Background())
	if err != nil || processed || len(users) != 0 {
		t.Fatalf("users, processed, err = %v, %v, %v", users, processed, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestQueuedMonthlyBudgetIssuanceRevalidationDeletesNoLongerEligibleClaim(t *testing.T) {
	db, mock := newGatewaySettlementMock(t)
	repo := &monthlyBudgetNotificationRepo{data: &Data{primary: db}}
	now := time.Now()
	periodStart := time.Date(now.UTC().Year(), now.UTC().Month(), 1, 0, 0, 0, 0, time.UTC)

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT \* FROM "monthly_budget_notification_issuances".*FOR UPDATE SKIP LOCKED`).
		WillReturnRows(sqlmock.NewRows([]string{
			"workspace_id", "period_start", "sequence", "stage_percent",
			"budget_usd_cents", "notification_percent", "spend_usd_cents",
			"attempt", "next_attempt_at", "created_at",
		}).AddRow(int64(42), periodStart, 80, 80, int64(10_000), 80, int64(8_000), 0, now.Add(-time.Minute), now.Add(-time.Minute)))
	mock.ExpectQuery(`SELECT \* FROM "usage_guards".*FOR SHARE`).
		WillReturnRows(sqlmock.NewRows([]string{"workspace_id", "monthly_budget_usd_cents"}).
			AddRow(int64(42), int64(20_000))) // Budget increased; 8,000 is now below 80%.
	mock.ExpectQuery(`SELECT \* FROM "workspaces".*FOR SHARE`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "type", "timezone"}).
			AddRow(int64(42), biz.WorkspaceTypeEnterprise, "UTC"))
	mock.ExpectQuery(`SELECT LEAST\(ROUND\(COALESCE\(SUM\(cost_usd\), 0\) \* 100\), 9223372036854775807\)::bigint FROM "enterprise_usage_records"`).
		WillReturnRows(sqlmock.NewRows([]string{"total"}).AddRow(int64(8_000)))
	mock.ExpectExec(`DELETE FROM "monthly_budget_notification_issuances" WHERE workspace_id = .*period_start = .*sequence =`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	users, processed, err := repo.ProcessNextMonthlyBudgetIssuance(context.Background())
	if err != nil || !processed || len(users) != 0 {
		t.Fatalf("users, processed, err = %v, %v, %v", users, processed, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestDeliverMonthlyBudgetStageWritesBothChannelsWithStageSourceRef(t *testing.T) {
	db, mock := newGatewaySettlementMock(t)
	repo := &monthlyBudgetNotificationRepo{
		data:  &Data{primary: db},
		crypt: configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"),
	}
	stage := 100
	periodStart := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	rangeEnd := time.Date(2026, 8, 1, 4, 0, 0, 0, time.UTC)
	sourceRef := "monthly-budget:42:2026-07:100"
	userID := int64(10)
	email := "admin@example.com"
	issuance := &MonthlyBudgetNotificationIssuance{
		WorkspaceID: 42, PeriodStart: periodStart, Sequence: 100,
		StagePercent: &stage, Timezone: stringPointer("America/New_York"),
		RangeEnd: &rangeEnd, BudgetUsdCents: 10_000, SpendUsdCents: 10_123,
	}
	workspace := &Workspace{ID: 42, Type: biz.WorkspaceTypeEnterprise, Label: "Acme"}

	mock.ExpectQuery(`SELECT wm\.user_id, u\.email FROM workspace_members wm.*wm\.role IN.*ORDER BY wm\.user_id`).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "email"}).AddRow(userID, email))
	mock.ExpectQuery(`INSERT INTO "notifications"`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(1))
	mailSourceRef := sourceRef + ":" + strconv.FormatInt(userID, 10)
	mock.ExpectExec(`INSERT INTO email_dedupe`).
		WithArgs(mailSourceRef, rangeEnd.Add(24*time.Hour)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`INSERT INTO "event_outbox"`).
		WithArgs(
			"mail.delivery", mailSourceRef, mailKindMonthlyBudgetThreshold,
			monthlyBudgetMailPayloadMatcher{kind: mailKindMonthlyBudgetThreshold, sourceRef: mailSourceRef, timezone: "America/New_York"},
			0, sqlmock.AnyArg(), nil, sqlmock.AnyArg(), sqlmock.AnyArg(),
		).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(2))

	users, err := repo.deliverMonthlyBudgetIssuance(db, issuance, workspace)
	if err != nil || len(users) != 1 || users[0] != userID {
		t.Fatalf("users, err = %v, %v", users, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestMonthlyBudgetRecipientsIncludeEnterpriseAdminsManagersAndPersonalOwner(t *testing.T) {
	enterprise := monthlyBudgetRecipientRoles(biz.WorkspaceTypeEnterprise)
	if len(enterprise) != 2 || enterprise[0] != biz.RoleAdmin || enterprise[1] != biz.RoleManager {
		t.Fatalf("enterprise roles = %v", enterprise)
	}
	personal := monthlyBudgetRecipientRoles(biz.WorkspaceTypePersonal)
	if len(personal) != 1 || personal[0] != biz.RoleOwner {
		t.Fatalf("personal roles = %v", personal)
	}
}

func TestMonthlyBudgetRetryStopsAfterFiveAttempts(t *testing.T) {
	if got := monthlyBudgetRetryDelay(1); got != 5*time.Minute {
		t.Fatalf("attempt 1 delay = %v", got)
	}
	if got := monthlyBudgetRetryDelay(4); got != 40*time.Minute {
		t.Fatalf("attempt 4 delay = %v", got)
	}
}
