package data

import (
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"gorm.io/gorm"
)

func TestBalanceAlertCadenceResetsOnlyAfterObservedRecovery(t *testing.T) {
	now := time.Date(2026, 7, 27, 0, 0, 0, 0, time.UTC)
	wallet := Wallet{BalanceUsdCents: 100, BalanceAlertUsdCents: 500}
	state, issue := advanceBalanceAlertState(wallet, BalanceAlertNotificationState{}, now)
	if !issue || state.CycleNo != 1 || state.NotificationCount != 1 {
		t.Fatalf("first drop = %+v, issue=%v", state, issue)
	}
	state.LastIssuedAt = &now

	// A threshold edit that leaves the balance below the new threshold does not
	// create a new cycle.
	wallet.BalanceAlertUsdCents = 400
	state, issue = advanceBalanceAlertState(wallet, state, now.Add(time.Hour))
	if issue || state.CycleNo != 1 || state.NotificationCount != 1 {
		t.Fatalf("still below after threshold edit = %+v, issue=%v", state, issue)
	}

	wallet.BalanceUsdCents = 400
	state, issue = advanceBalanceAlertState(wallet, state, now.Add(2*time.Hour))
	if issue || state.IsBelow || state.NotificationCount != 0 {
		t.Fatalf("recovery = %+v, issue=%v", state, issue)
	}

	wallet.BalanceUsdCents = 100
	state, issue = advanceBalanceAlertState(wallet, state, now.Add(3*time.Hour))
	if !issue || state.CycleNo != 2 || state.NotificationCount != 1 {
		t.Fatalf("second drop = %+v, issue=%v", state, issue)
	}
}

func TestBalanceAlertCadenceHonorsIntervalAndMaximumPerCycle(t *testing.T) {
	now := time.Date(2026, 7, 27, 0, 0, 0, 0, time.UTC)
	interval, maximum := 2, 2
	wallet := Wallet{
		BalanceUsdCents: 100, BalanceAlertUsdCents: 500,
		BalanceAlertNotificationIntervalHours: &interval,
		BalanceAlertNotificationMaxCount:      &maximum,
	}
	state, issue := advanceBalanceAlertState(wallet, BalanceAlertNotificationState{}, now)
	if !issue {
		t.Fatal("first notification was not issued")
	}
	state.LastIssuedAt = &now
	state, issue = advanceBalanceAlertState(wallet, state, now.Add(time.Hour))
	if issue {
		t.Fatal("notification was issued before the interval")
	}
	state, issue = advanceBalanceAlertState(wallet, state, now.Add(2*time.Hour))
	if !issue || state.NotificationCount != 2 {
		t.Fatalf("second notification = %+v, issue=%v", state, issue)
	}
	second := now.Add(2 * time.Hour)
	state.LastIssuedAt = &second
	state, issue = advanceBalanceAlertState(wallet, state, now.Add(4*time.Hour))
	if issue || state.NotificationCount != 2 {
		t.Fatalf("notification exceeded maximum = %+v, issue=%v", state, issue)
	}
}

func TestBalanceAlertDisableThenReenableBelowStartsNewCycle(t *testing.T) {
	now := time.Date(2026, 7, 27, 0, 0, 0, 0, time.UTC)
	wallet := Wallet{BalanceUsdCents: -100, BalanceAlertUsdCents: 500}
	state, issue := advanceBalanceAlertState(wallet, BalanceAlertNotificationState{}, now)
	if !issue || state.CycleNo != 1 {
		t.Fatalf("initial cycle = %+v, issue=%v", state, issue)
	}

	wallet.BalanceAlertUsdCents = 0
	state, issue = advanceBalanceAlertState(wallet, state, now.Add(time.Hour))
	if issue || state.IsBelow || state.NotificationCount != 0 {
		t.Fatalf("disabled state = %+v, issue=%v", state, issue)
	}

	wallet.BalanceAlertUsdCents = 500
	state, issue = advanceBalanceAlertState(wallet, state, now.Add(2*time.Hour))
	if !issue || state.CycleNo != 2 || state.NotificationCount != 1 {
		t.Fatalf("reenabled cycle = %+v, issue=%v", state, issue)
	}
}

func TestBalanceAlertCadenceWaitsForPendingRoundAndAnchorsOnTerminalTime(t *testing.T) {
	pending := &BalanceAlertNotificationIssuance{}
	if anchor, terminal := balanceAlertIssuanceAnchor(pending); terminal || anchor != nil {
		t.Fatalf("pending issuance anchor = %v, terminal=%v", anchor, terminal)
	}

	processedAt := time.Date(2026, 7, 27, 2, 30, 0, 0, time.UTC)
	anchor, terminal := balanceAlertIssuanceAnchor(&BalanceAlertNotificationIssuance{
		ProcessedAt: &processedAt,
	})
	if !terminal || anchor == nil || !anchor.Equal(processedAt) {
		t.Fatalf("processed issuance anchor = %v, terminal=%v", anchor, terminal)
	}
}

func TestLegacyBalanceAlertStateContinuesFromMigratedAnchor(t *testing.T) {
	now := time.Date(2026, 7, 27, 0, 0, 0, 0, time.UTC)
	legacyIssuedAt := now.Add(-23 * time.Hour)
	state := BalanceAlertNotificationState{
		CycleNo: 1, IsBelow: true, NotificationCount: 1, LastIssuedAt: &legacyIssuedAt,
	}
	wallet := Wallet{BalanceUsdCents: 100, BalanceAlertUsdCents: 500}

	if next, issue := advanceBalanceAlertState(wallet, state, now); issue || next.NotificationCount != 1 {
		t.Fatalf("legacy state notified before 24h: %+v, issue=%v", next, issue)
	}
	if next, issue := advanceBalanceAlertState(wallet, state, now.Add(time.Hour)); !issue || next.NotificationCount != 2 {
		t.Fatalf("legacy state did not continue with sequence 2: %+v, issue=%v", next, issue)
	}
}

func TestBalanceAlertChannelSavepointsKeepMailAfterSiteFailure(t *testing.T) {
	db, mock := newGatewaySettlementMock(t)
	now := time.Date(2026, 7, 27, 0, 0, 0, 0, time.UTC)
	siteFailure := errors.New("notification insert unavailable")

	mock.ExpectBegin()
	mock.ExpectExec(`SAVEPOINT balance_site_test`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`INSERT INTO "notifications"`).WillReturnError(siteFailure)
	mock.ExpectExec(`ROLLBACK TO SAVEPOINT balance_site_test`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`SAVEPOINT balance_mail_test`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`INSERT INTO email_dedupe`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`INSERT INTO "event_outbox"`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(1))
	mock.ExpectCommit()

	err := db.Transaction(func(tx *gorm.DB) error {
		if created, err := createBalanceAlertSiteNotification(
			tx,
			&Notification{ID: 1, UserID: 2, Kind: "low_balance", Severity: "warn", CreatedAt: now},
			"balance_site_test",
		); err == nil || created {
			t.Fatalf("site result = created %v, err %v", created, err)
		}
		return enqueueBalanceAlertMail(
			tx,
			"balance-alert:1:1:1:2",
			now.Add(24*time.Hour),
			&EventOutbox{
				ID: 3, Aggregate: mailDeliveryAggregate, AggregateID: "balance-alert:1:1:1:2",
				Event: mailKindLowBalance, Payload: []byte(`{}`), NextAttemptAt: now, CreatedAt: now,
			},
			"balance_mail_test",
		)
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
