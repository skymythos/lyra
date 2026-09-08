package data

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestModelEntitlementProjectionRepoClaimsDurableEvent(t *testing.T) {
	db, mock := newGatewaySettlementMock(t)
	repo := &modelEntitlementProjectionRepo{data: &Data{primary: db}}

	mock.ExpectQuery(`WITH claimed AS`).
		WithArgs(modelEntitlementProjectionAggregate, 100).
		WillReturnRows(sqlmock.NewRows([]string{"id", "payload"}).
			AddRow(int64(11), []byte(`{"workspace_id":42}`)))
	events, err := repo.ClaimModelEntitlementProjections(context.Background(), 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].ID != 11 || events[0].WorkspaceID != 42 {
		t.Fatalf("events = %#v", events)
	}

	mock.ExpectExec(`UPDATE "event_outbox" SET "processed_at"=\$1 WHERE id = \$2 AND aggregate = \$3 AND processed_at IS NULL`).
		WithArgs(sqlmock.AnyArg(), int64(11), modelEntitlementProjectionAggregate).
		WillReturnResult(sqlmock.NewResult(0, 1))
	if err := repo.CompleteModelEntitlementProjection(context.Background(), 11); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
