package data

import (
	"testing"
	"time"
)

func TestNewWorkspaceWalletInitializesExactAmounts(t *testing.T) {
	now := time.Now()
	wallet := newWorkspaceWallet(42, now)

	if wallet.WorkspaceID != 42 {
		t.Fatalf("WorkspaceID = %d, want 42", wallet.WorkspaceID)
	}
	if wallet.BalanceUSD != "0" {
		t.Fatalf("BalanceUSD = %q, want 0", wallet.BalanceUSD)
	}
	if wallet.RefundableBalanceUSD != "0" {
		t.Fatalf("RefundableBalanceUSD = %q, want 0", wallet.RefundableBalanceUSD)
	}
	if wallet.MonthSpendUSD != "0" {
		t.Fatalf("MonthSpendUSD = %q, want 0", wallet.MonthSpendUSD)
	}
	if wallet.Currency != "USD" {
		t.Fatalf("Currency = %q, want USD", wallet.Currency)
	}
	if !wallet.CreatedAt.Equal(now) || !wallet.UpdatedAt.Equal(now) {
		t.Fatal("wallet timestamps do not match creation time")
	}
}
