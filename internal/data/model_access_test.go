package data

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func newModelAccessRepoTest(t *testing.T) (*modelAccessRepo, sqlmock.Sqlmock) {
	t.Helper()
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB, PreferSimpleProtocol: true}), &gorm.Config{
		SkipDefaultTransaction: true,
		Logger:                 logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatal(err)
	}
	return NewModelAccessRepo(&Data{primary: db}, log.NewStdLogger(io.Discard)).(*modelAccessRepo), mock
}

func TestModelAccessRepoRollsBackDeleteWhenProjectionOutboxFails(t *testing.T) {
	repo, mock := newModelAccessRepoTest(t)
	outboxErr := errors.New("outbox unavailable")
	mock.ExpectBegin()
	mock.ExpectExec(`DELETE FROM "workspace_model_entitlements"`).
		WithArgs(int64(42), "example/custom-model", "manual").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`INSERT INTO "event_outbox"`).WillReturnError(outboxErr)
	mock.ExpectRollback()

	err := repo.DeleteEntitlement(context.Background(), 42, "example/custom-model", "manual")
	if !errors.Is(err, outboxErr) {
		t.Fatalf("error = %v, want %v", err, outboxErr)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestModelAccessRepoListsVirtualModelAndWorkspaceEntitlement(t *testing.T) {
	repo, mock := newModelAccessRepoTest(t)
	now := time.Date(2026, 8, 8, 0, 0, 0, 0, time.UTC)
	mock.ExpectQuery(`SELECT \* FROM "virtual_models"`).WillReturnRows(sqlmock.NewRows([]string{
		"slug", "family", "name", "description", "status", "default_visibility", "api_protocols",
		"capabilities", "modality_input", "modality_output", "context_window", "max_output_tokens",
		"billing_unit", "publish_timestamp", "created_at", "updated_at",
	}).AddRow("example/custom-model", "ApiGo", "Custom model", "Workspace-specific model", "preview", "restricted",
		`["openai_chat_completions"]`, `["chat"]`, `["text"]`, `["text"]`, 128000, 8192,
		"per_execution", int64(1), now, now))
	models, err := repo.ListVirtualModels(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 1 || models[0].Model.Slug != "example/custom-model" || models[0].DefaultVisibility != biz.ModelVisibilityRestricted {
		t.Fatalf("models = %#v", models)
	}

	mock.ExpectQuery(`SELECT \* FROM "workspace_model_entitlements" WHERE workspace_id = \$1 ORDER BY model_slug, source`).
		WithArgs(int64(42)).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "workspace_id", "model_slug", "effect", "source", "created_at", "updated_at",
		}).AddRow(int64(7), int64(42), "example/custom-model", "allow", "manual", now, now))
	items, err := repo.ListEntitlements(context.Background(), 42)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].WorkspaceID != 42 || items[0].ModelSlug != "example/custom-model" {
		t.Fatalf("items = %#v", items)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
