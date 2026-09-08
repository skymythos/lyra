//go:build integration

package data

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

func TestUsagePartitionSafeToDropExecutesAgainstPostgres(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("PLATFORM_TEST_POSTGRES_DSN"))
	if dsn == "" {
		t.Fatal("PLATFORM_TEST_POSTGRES_DSN is required")
	}
	admin, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: gormlogger.Default.LogMode(gormlogger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	schema := fmt.Sprintf("partition_retention_%d", time.Now().UnixNano())
	if err := admin.Exec(`CREATE SCHEMA "` + schema + `"`).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Exec(`DROP SCHEMA IF EXISTS "` + schema + `" CASCADE`).Error })

	db, err := gorm.Open(postgres.Open(withSearchPath(t, dsn, schema)), &gorm.Config{
		Logger: gormlogger.Default.LogMode(gormlogger.Silent),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`
CREATE TABLE event_outbox (
  aggregate varchar(64) NOT NULL,
  payload jsonb NOT NULL,
  processed_at timestamptz
);
CREATE TABLE workspaces (
  id bigint PRIMARY KEY,
  type varchar(32) NOT NULL
);
CREATE TABLE personal_usage_records_20260526 (
  workspace_id bigint NOT NULL,
  api_key_id bigint NOT NULL,
  member_id bigint NOT NULL,
  model varchar(255) NOT NULL,
  ok boolean NOT NULL,
  settled boolean NOT NULL,
  billing_status varchar(32) NOT NULL,
  input_tokens bigint NOT NULL,
  output_tokens bigint NOT NULL,
  cost_usd_cents bigint NOT NULL,
  cost_usd numeric(20,12) NOT NULL
);
CREATE TABLE usage_daily_agg (
  workspace_id bigint NOT NULL,
  day date NOT NULL,
  api_key_id bigint NOT NULL,
  member_id bigint NOT NULL,
  model varchar(255) NOT NULL,
  requests bigint NOT NULL,
  input_tokens bigint NOT NULL,
  output_tokens bigint NOT NULL,
  cost_usd_cents bigint NOT NULL,
  cost_usd numeric(20,12) NOT NULL,
  updated_at timestamptz NOT NULL
);
CREATE TABLE billing_export_jobs (
  workspace_id bigint NOT NULL,
  status varchar(32) NOT NULL,
  range_start timestamptz NOT NULL,
  range_end timestamptz NOT NULL
);
INSERT INTO workspaces (id, type) VALUES (7, 'personal');
INSERT INTO event_outbox (aggregate, payload)
VALUES ('usage', '{"WorkspaceID":"7","Ts":"2026-05-28T00:00:00Z"}');
`).Error; err != nil {
		t.Fatal(err)
	}

	repo := &partitionRepo{
		data: &Data{primary: db},
		log:  log.NewHelper(log.NewStdLogger(os.Stderr)),
	}
	day := time.Date(2026, 5, 26, 0, 0, 0, 0, time.UTC)
	safe, reason, err := repo.usagePartitionSafeToDrop(
		context.Background(),
		db,
		usagePartitionPolicy{
			parent:        "personal_usage_records",
			workspaceType: "personal",
			retentionDays: 60,
		},
		"personal_usage_records_20260526",
		day,
	)
	if err != nil {
		t.Fatalf("usagePartitionSafeToDrop() error = %v", err)
	}
	if !safe || reason != "" {
		t.Fatalf("usagePartitionSafeToDrop() = (%v, %q), want (true, empty)", safe, reason)
	}

	if err := db.Exec(`
INSERT INTO event_outbox (aggregate, payload)
VALUES ('usage', '{"WorkspaceID":"7","Ts":"2026-05-26T12:00:00Z"}')
`).Error; err != nil {
		t.Fatal(err)
	}
	safe, reason, err = repo.usagePartitionSafeToDrop(
		context.Background(),
		db,
		usagePartitionPolicy{
			parent:        "personal_usage_records",
			workspaceType: "personal",
			retentionDays: 60,
		},
		"personal_usage_records_20260526",
		day,
	)
	if err != nil {
		t.Fatalf("usagePartitionSafeToDrop() with same-day event error = %v", err)
	}
	if safe || reason != "pending_usage_outbox" {
		t.Fatalf(
			"usagePartitionSafeToDrop() with same-day event = (%v, %q), want (false, %q)",
			safe,
			reason,
			"pending_usage_outbox",
		)
	}

	// An unavailable official bill is terminal but deliberately has no monetary
	// settlement. It must not retain the partition or require a usage aggregate.
	if err := db.Exec(`
DELETE FROM event_outbox;
INSERT INTO personal_usage_records_20260526
  (workspace_id, api_key_id, member_id, model, ok, settled, billing_status, input_tokens, output_tokens, cost_usd_cents, cost_usd)
VALUES
  (7, 11, 12, 'unavailable-model', true, false, 'unavailable', 3, 5, 0, 0);
`).Error; err != nil {
		t.Fatal(err)
	}
	safe, reason, err = repo.usagePartitionSafeToDrop(
		context.Background(), db, usagePartitionPolicy{parent: "personal_usage_records", workspaceType: "personal", retentionDays: 60},
		"personal_usage_records_20260526", day,
	)
	if err != nil {
		t.Fatalf("usagePartitionSafeToDrop() with unavailable bill error = %v", err)
	}
	if !safe || reason != "" {
		t.Fatalf("usagePartitionSafeToDrop() with unavailable bill = (%v, %q), want (true, empty)", safe, reason)
	}

	if err := db.Exec(`
INSERT INTO personal_usage_records_20260526
  (workspace_id, api_key_id, member_id, model, ok, settled, billing_status, input_tokens, output_tokens, cost_usd_cents, cost_usd)
VALUES
  (7, 21, 22, 'waiting-model', true, false, 'waiting_bill', 1, 2, 3, 0.03);
`).Error; err != nil {
		t.Fatal(err)
	}
	safe, reason, err = repo.usagePartitionSafeToDrop(
		context.Background(), db, usagePartitionPolicy{parent: "personal_usage_records", workspaceType: "personal", retentionDays: 60},
		"personal_usage_records_20260526", day,
	)
	if err != nil {
		t.Fatalf("usagePartitionSafeToDrop() with waiting bill error = %v", err)
	}
	if safe || reason != "unsettled_usage" {
		t.Fatalf("usagePartitionSafeToDrop() with waiting bill = (%v, %q), want (false, %q)", safe, reason, "unsettled_usage")
	}

	if err := db.Exec(`
DELETE FROM personal_usage_records_20260526 WHERE billing_status = 'waiting_bill';
INSERT INTO personal_usage_records_20260526
  (workspace_id, api_key_id, member_id, model, ok, settled, billing_status, input_tokens, output_tokens, cost_usd_cents, cost_usd)
VALUES
  (7, 31, 32, 'settled-model', true, true, 'settled', 4, 6, 8, 0.08);
`).Error; err != nil {
		t.Fatal(err)
	}
	safe, reason, err = repo.usagePartitionSafeToDrop(
		context.Background(), db, usagePartitionPolicy{parent: "personal_usage_records", workspaceType: "personal", retentionDays: 60},
		"personal_usage_records_20260526", day,
	)
	if err != nil {
		t.Fatalf("usagePartitionSafeToDrop() with missing settled aggregate error = %v", err)
	}
	if safe || reason != "daily_aggregate_incomplete" {
		t.Fatalf("usagePartitionSafeToDrop() with missing settled aggregate = (%v, %q), want (false, %q)", safe, reason, "daily_aggregate_incomplete")
	}

	if err := db.Exec(`
INSERT INTO usage_daily_agg
  (workspace_id, day, api_key_id, member_id, model, requests, input_tokens, output_tokens, cost_usd_cents, cost_usd, updated_at)
VALUES
  (7, '2026-05-26', 31, 32, 'settled-model', 1, 4, 6, 8, 0.08, '2026-05-27T00:00:00Z');
`).Error; err != nil {
		t.Fatal(err)
	}
	safe, reason, err = repo.usagePartitionSafeToDrop(
		context.Background(), db, usagePartitionPolicy{parent: "personal_usage_records", workspaceType: "personal", retentionDays: 60},
		"personal_usage_records_20260526", day,
	)
	if err != nil {
		t.Fatalf("usagePartitionSafeToDrop() with complete settled aggregate error = %v", err)
	}
	if !safe || reason != "" {
		t.Fatalf("usagePartitionSafeToDrop() with complete settled aggregate = (%v, %q), want (true, empty)", safe, reason)
	}
}
