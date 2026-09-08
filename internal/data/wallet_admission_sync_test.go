package data

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestWalletAdmissionSyncRepoClaimsAndCompletesDurableEvent(t *testing.T) {
	db, mock := newGatewaySettlementMock(t)
	repo := &walletAdmissionSyncRepo{data: &Data{primary: db}}

	mock.ExpectQuery(`WITH claimed AS`).
		WithArgs(walletAdmissionAggregate, 100).
		WillReturnRows(sqlmock.NewRows([]string{"id", "payload"}).
			AddRow(int64(11), []byte(`{"workspace_id":7}`)))

	events, err := repo.ClaimWalletAdmissionSync(context.Background(), 100)
	if err != nil {
		t.Fatalf("ClaimWalletAdmissionSync: %v", err)
	}
	if len(events) != 1 || events[0].ID != 11 || events[0].WorkspaceID != 7 {
		t.Fatalf("claimed events = %#v", events)
	}

	mock.ExpectExec(`UPDATE "event_outbox" SET "processed_at"=\$1 WHERE id = \$2 AND aggregate = \$3 AND processed_at IS NULL`).
		WithArgs(sqlmock.AnyArg(), int64(11), walletAdmissionAggregate).
		WillReturnResult(sqlmock.NewResult(0, 1))
	if err := repo.CompleteWalletAdmissionSync(context.Background(), 11); err != nil {
		t.Fatalf("CompleteWalletAdmissionSync: %v", err)
	}

	mock.ExpectExec(`UPDATE "event_outbox" SET "attempt"=attempt \+ 1,"next_attempt_at"=now\(\) \+ LEAST`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	if err := repo.RetryWalletAdmissionSync(context.Background(), 12); err != nil {
		t.Fatalf("RetryWalletAdmissionSync: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestWalletAdmissionSyncRepoReturnsInvalidPayloadForPerEventRetry(t *testing.T) {
	db, mock := newGatewaySettlementMock(t)
	repo := &walletAdmissionSyncRepo{data: &Data{primary: db}}

	mock.ExpectQuery(`WITH claimed AS`).
		WithArgs(walletAdmissionAggregate, 100).
		WillReturnRows(sqlmock.NewRows([]string{"id", "payload"}).
			AddRow(int64(12), []byte(`{"workspace_id":0}`)))

	events, err := repo.ClaimWalletAdmissionSync(context.Background(), 100)
	if err != nil {
		t.Fatalf("ClaimWalletAdmissionSync: %v", err)
	}
	if len(events) != 1 || events[0].ID != 12 || !events[0].InvalidPayload {
		t.Fatalf("claimed invalid event = %#v", events)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
