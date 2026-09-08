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

func TestApprovalResendOutboxIDIsStableAndApplicationScoped(t *testing.T) {
	const operationID = "019f9697-1ab2-7000-8000-000000000001"
	first := approvalResendOutboxID(42, operationID)
	if first != approvalResendOutboxID(42, operationID) {
		t.Fatal("same application and operation must produce a stable outbox id")
	}
	if first == approvalResendOutboxID(43, operationID) {
		t.Fatal("operation ids must be scoped to the application")
	}
	if first < 1<<62 {
		t.Fatalf("outbox id %d is outside the reserved high namespace", first)
	}
}

func TestEnterpriseApprovalResendRollsBackCredentialRotationWhenOutboxInsertFails(t *testing.T) {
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
	expiresAt := time.Now().Add(7 * 24 * time.Hour)

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT .* FROM "enterprise_applications".*WHERE id = \$1.*FOR UPDATE`).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "email", "company_name", "status", "activated_at",
		}).AddRow(42, "owner@example.com", "Acme", "approved", nil))
	mock.ExpectQuery(`SELECT .* FROM "enterprise_approval_notification_issuances".*WHERE operation_id = \$1`).
		WillReturnRows(sqlmock.NewRows([]string{"operation_id"}))
	mock.ExpectExec(`UPDATE "enterprise_applications" SET .*"invite_code_hash".*WHERE id = \$[0-9]+ AND status = \$[0-9]+ AND activated_at IS NULL`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`INSERT INTO "event_outbox"`).
		WillReturnError(errors.New("outbox unavailable"))
	mock.ExpectRollback()

	_, _, err = repo.RequeueApprovalNotification(
		context.Background(),
		42,
		"019f9697-1ab2-7000-8000-000000000001",
		"admin@example.com",
		"replacement-hash",
		expiresAt,
		biz.MailIntent{
			Kind:      biz.MailKindEnterpriseApproved,
			To:        "owner@example.com",
			SourceRef: "enterprise_application:42:approval_resend:019f9697-1ab2-7000-8000-000000000001",
			ExpiresAt: expiresAt,
			Vars:      map[string]string{"company_name": "Acme", "invite_code": "SECRET"},
		},
	)
	if err == nil || err.Error() != "outbox unavailable" {
		t.Fatalf("RequeueApprovalNotification error = %v, want outbox unavailable", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
