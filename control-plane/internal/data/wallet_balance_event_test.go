package data

import "github.com/DATA-DOG/go-sqlmock"

func expectWalletBalanceEvent(mock sqlmock.Sqlmock, workspaceID int64, balance string) {
	mock.ExpectQuery(`INSERT INTO "workspace_daily_settlement_projection_state"`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int16(1)))
	mock.ExpectQuery(`SELECT "balance_usd" FROM "wallets" WHERE workspace_id = \$1 LIMIT \$2`).
		WithArgs(workspaceID, 1).
		WillReturnRows(sqlmock.NewRows([]string{"balance_usd"}).AddRow(balance))
	mock.ExpectQuery(`INSERT INTO "wallet_balance_events"`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(1)))
}
