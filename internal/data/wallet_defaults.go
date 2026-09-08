package data

import "time"

func newWorkspaceWallet(workspaceID int64, now time.Time) *Wallet {
	return &Wallet{
		WorkspaceID:          workspaceID,
		BalanceUSD:           "0",
		RefundableBalanceUSD: "0",
		MonthSpendUSD:        "0",
		CreditLimitUSD:       "0",
		Currency:             "USD",
		CreatedAt:            now,
		UpdatedAt:            now,
	}
}
