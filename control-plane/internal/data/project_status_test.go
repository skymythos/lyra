package data

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type recordingAPIKeyCache struct {
	changed []int64
}

func (r *recordingAPIKeyCache) OnAPIKeyChange(_ context.Context, id int64) {
	r.changed = append(r.changed, id)
}
func (r *recordingAPIKeyCache) OnPlatformChange(context.Context)      {}
func (r *recordingAPIKeyCache) RefreshPlatform(context.Context) error { return nil }
func (r *recordingAPIKeyCache) HydrateBySecretHash(context.Context, string) (int64, bool, error) {
	return 0, false, nil
}
func (r *recordingAPIKeyCache) DeleteByHashes(context.Context, int64, []string) {}
func (r *recordingAPIKeyCache) HydrateAll(context.Context) (int, error)         { return 0, nil }

func TestProjectSetStatusWritesOwnedAPIKeyStatus(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	db, err := gorm.Open(
		postgres.New(postgres.Config{Conn: sqlDB, PreferSimpleProtocol: true}),
		&gorm.Config{Logger: logger.Default.LogMode(logger.Silent)},
	)
	if err != nil {
		t.Fatal(err)
	}
	cache := &recordingAPIKeyCache{}
	repo := &projectRepo{data: &Data{primary: db}, cache: cache}
	now := time.Date(2026, 9, 15, 3, 0, 0, 0, time.UTC)

	mock.ExpectBegin()
	mock.ExpectExec(`UPDATE "projects" SET "status"=\$1,"updated_at"=\$2 WHERE id = \$3`).
		WithArgs(biz.ProjectDisabled, now, int64(9)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE "api_keys" SET "status"=\$1,"updated_at"=\$2 WHERE scope_type = \$3 AND scope_id = \$4 AND status <> \$5`).
		WithArgs(biz.APIKeyDisabled, now, biz.APIKeyScopeProject, int64(9), biz.APIKeyDeleted).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`SELECT "id" FROM "api_keys" WHERE scope_type = \$1 AND scope_id = \$2 AND status <> \$3`).
		WithArgs(biz.APIKeyScopeProject, int64(9), biz.APIKeyDeleted).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(44)))
	mock.ExpectCommit()
	mock.ExpectQuery(`SELECT \* FROM "projects" WHERE id = \$1 ORDER BY "projects"\."id" LIMIT \$2`).
		WithArgs(int64(9), 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "description", "status", "created_at", "updated_at"}).
			AddRow(int64(9), "ops", nil, biz.ProjectDisabled, now, now))
	mock.ExpectQuery(`SELECT pm\.project_id, pm\.user_id, u\.name, u\.email, u\.avatar_url, pm\.created_at AS joined_at FROM project_members pm JOIN users u ON u\.id = pm\.user_id WHERE pm\.project_id IN \(\$1\)`).
		WithArgs(int64(9)).
		WillReturnRows(sqlmock.NewRows([]string{"project_id", "user_id", "name", "email", "avatar_url", "joined_at"}))
	mock.ExpectQuery(`SELECT id, scope_id, secret_prefix, status FROM "api_keys" WHERE scope_type = \$1 AND scope_id IN \(\$2\) AND status <> \$3`).
		WithArgs(biz.APIKeyScopeProject, int64(9), biz.APIKeyDeleted).
		WillReturnRows(sqlmock.NewRows([]string{"id", "scope_id", "secret_prefix", "status"}).
			AddRow(int64(44), int64(9), "sk-proj", biz.APIKeyDisabled))

	project, err := repo.SetStatus(context.Background(), 9, biz.ProjectDisabled, now)
	if err != nil {
		t.Fatal(err)
	}
	if project == nil || project.Status != biz.ProjectDisabled {
		t.Fatalf("project=%+v", project)
	}
	if project.Key == nil || project.Key.Status != biz.APIKeyDisabled {
		t.Fatalf("key=%+v", project.Key)
	}
	if len(cache.changed) != 1 || cache.changed[0] != 44 {
		t.Fatalf("cache refresh=%v", cache.changed)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestProjectReconcileKeyStatusesRepairsDrift(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	db, err := gorm.Open(
		postgres.New(postgres.Config{Conn: sqlDB, PreferSimpleProtocol: true}),
		&gorm.Config{Logger: logger.Default.LogMode(logger.Silent)},
	)
	if err != nil {
		t.Fatal(err)
	}
	cache := &recordingAPIKeyCache{}
	repo := &projectRepo{data: &Data{primary: db}, cache: cache}
	now := time.Date(2026, 9, 15, 12, 0, 0, 0, time.UTC)

	mock.ExpectQuery(`
			UPDATE api_keys AS k
			SET status = p\.status::text::apikey_status, updated_at = \$1
			FROM projects AS p
			WHERE k\.scope_type = \$2 AND k\.scope_id = p\.id
				AND k\.status <> \$3 AND k\.status::text <> p\.status::text
			RETURNING k\.id`).
		WithArgs(now, biz.APIKeyScopeProject, biz.APIKeyDeleted).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(44)).AddRow(int64(45)))

	ids, err := repo.ReconcileKeyStatuses(context.Background(), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 2 || ids[0] != 44 || ids[1] != 45 {
		t.Fatalf("ids=%v", ids)
	}
	if len(cache.changed) != 2 || cache.changed[0] != 44 || cache.changed[1] != 45 {
		t.Fatalf("cache refresh=%v", cache.changed)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
