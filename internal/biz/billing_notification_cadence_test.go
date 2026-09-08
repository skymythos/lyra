package biz

import "testing"

func TestBalanceAlertCadenceUsesPlatformDefaults(t *testing.T) {
	wallet := &Wallet{}
	if wallet.EffectiveBalanceAlertNotificationIntervalHours() != 24 ||
		wallet.EffectiveBalanceAlertNotificationMaxCount() != 3 ||
		!wallet.BalanceAlertNotificationIntervalUsesPlatformDefault() ||
		!wallet.BalanceAlertNotificationMaxCountUsesPlatformDefault() {
		t.Fatalf("default cadence = %+v", wallet)
	}

	interval, maximum := 6, 5
	wallet.BalanceAlertNotificationIntervalHours = &interval
	wallet.BalanceAlertNotificationMaxCount = &maximum
	if wallet.EffectiveBalanceAlertNotificationIntervalHours() != 6 ||
		wallet.EffectiveBalanceAlertNotificationMaxCount() != 5 ||
		wallet.BalanceAlertNotificationIntervalUsesPlatformDefault() ||
		wallet.BalanceAlertNotificationMaxCountUsesPlatformDefault() {
		t.Fatalf("override cadence = %+v", wallet)
	}
}
