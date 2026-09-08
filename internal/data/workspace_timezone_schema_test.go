package data

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestWorkspaceTimezoneSchema(t *testing.T) {
	content, err := os.ReadFile("../../migrations/001_schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := string(content)
	for _, fragment := range []string{"timezone", "Asia/Shanghai", "NOT NULL"} {
		if !strings.Contains(sql, fragment) {
			t.Fatalf("canonical schema missing %q", fragment)
		}
	}
}

func TestWorkspaceTimezoneLookupReadsOnlyAuthoritativeTimezone(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB, PreferSimpleProtocol: true}), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatal(err)
	}
	repo := &workspaceRepo{data: &Data{primary: db}}
	mock.ExpectQuery(`SELECT "timezone" FROM "workspaces" WHERE id = \$1 LIMIT \$2`).
		WithArgs(int64(42), 1).
		WillReturnRows(sqlmock.NewRows([]string{"timezone"}).AddRow("America/New_York"))

	timezone, err := repo.WorkspaceTimezone(context.Background(), 42)
	if err != nil {
		t.Fatal(err)
	}
	if timezone != "America/New_York" {
		t.Fatalf("timezone = %q", timezone)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestWorkspaceCreationTimezoneUsesCreatorOrDefault(t *testing.T) {
	if got := workspaceTimezoneForCreator("America/New_York"); got != "America/New_York" {
		t.Fatalf("valid creator timezone = %q", got)
	}
	for _, value := range []string{"", "Not/AZone"} {
		if got := workspaceTimezoneForCreator(value); got != "Asia/Shanghai" {
			t.Fatalf("creator timezone %q fallback = %q", value, got)
		}
	}
}
