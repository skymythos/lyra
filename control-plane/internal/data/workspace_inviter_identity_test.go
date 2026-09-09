package data

import (
	"context"
	"io"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestWorkspaceRepoUserDisplayNameUsesNameAndFallsBackToEmail(t *testing.T) {
	tests := []struct {
		name     string
		userName string
		email    string
		want     string
	}{
		{name: "account name", userName: "  Trusted Admin  ", email: "admin@example.com", want: "Trusted Admin"},
		{name: "blank name", userName: "  ", email: "admin@example.com", want: "admin@example.com"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sqlDB, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = sqlDB.Close() })
			db, err := gorm.Open(postgres.New(postgres.Config{
				Conn: sqlDB, PreferSimpleProtocol: true,
			}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
			if err != nil {
				t.Fatal(err)
			}
			repo := &workspaceRepo{
				data: &Data{primary: db},
				log:  log.NewHelper(log.NewStdLogger(io.Discard)),
			}

			mock.ExpectQuery(regexp.QuoteMeta(
				`SELECT "name","email" FROM "users" WHERE id = $1 ORDER BY "users"."id" LIMIT $2`,
			)).
				WithArgs(int64(9), 1).
				WillReturnRows(sqlmock.NewRows([]string{"name", "email"}).AddRow(tt.userName, tt.email))

			got, err := repo.UserDisplayName(context.Background(), 9)
			if err != nil {
				t.Fatalf("UserDisplayName error = %v", err)
			}
			if got != tt.want {
				t.Fatalf("UserDisplayName = %q, want %q", got, tt.want)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
