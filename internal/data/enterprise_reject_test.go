package data

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/configcrypt"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestEnterpriseRejectRollsBackWhenMailOutboxInsertFails(t *testing.T) {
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
	repo := &enterpriseRepo{
		data:  &Data{primary: db},
		crypt: configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"),
		log:   log.NewHelper(log.DefaultLogger),
	}

	mock.ExpectBegin()
	mock.ExpectExec(`UPDATE "enterprise_applications" SET .*"status"=\$[0-9]+.*WHERE id = \$[0-9]+ AND status IN \(\$[0-9]+,\$[0-9]+\)`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`INSERT INTO "event_outbox"`).
		WillReturnError(errors.New("outbox unavailable"))
	mock.ExpectRollback()

	err = repo.Reject(context.Background(), 42, "admin@example.com", "Unable to verify the business.", biz.MailIntent{
		Kind:      biz.MailKindEnterpriseRejected,
		To:        "owner@example.com",
		SourceRef: "enterprise_application:42",
		ExpiresAt: time.Now().Add(7 * 24 * time.Hour),
		Vars:      map[string]string{"company_name": "Acme", "reason": "Unable to verify the business."},
	})
	if err == nil || err.Error() != "outbox unavailable" {
		t.Fatalf("Reject error = %v, want outbox unavailable", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestEnterpriseRejectDoesNotEnqueueWhenStateCannotTransition(t *testing.T) {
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
	repo := &enterpriseRepo{
		data:  &Data{primary: db},
		crypt: configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"),
		log:   log.NewHelper(log.DefaultLogger),
	}

	mock.ExpectBegin()
	mock.ExpectExec(`UPDATE "enterprise_applications" SET .*WHERE id = \$[0-9]+ AND status IN \(\$[0-9]+,\$[0-9]+\)`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectRollback()

	err = repo.Reject(context.Background(), 42, "admin@example.com", "Already decided.", biz.MailIntent{
		Kind: biz.MailKindEnterpriseRejected, To: "owner@example.com", SourceRef: "enterprise_application:42",
		ExpiresAt: time.Now().Add(7 * 24 * time.Hour), Vars: map[string]string{"company_name": "Acme"},
	})
	if !errors.Is(err, biz.ErrEnterpriseReviewConflict) {
		t.Fatalf("Reject error = %v, want ErrEnterpriseReviewConflict", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
