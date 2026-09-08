package service

import (
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
)

func TestWalletBalanceViewReturnsEffectiveCadenceAndDefaultSources(t *testing.T) {
	maximum := 5
	view := walletBalanceView(42, &biz.Wallet{
		BalanceAlertNotificationMaxCount: &maximum,
	}, nil)
	if view["balance_alert_notification_interval_hours"] != 24 ||
		view["balance_alert_notification_max_count"] != 5 ||
		view["balance_alert_notification_interval_uses_platform_default"] != true ||
		view["balance_alert_notification_max_count_uses_platform_default"] != false {
		t.Fatalf("cadence view = %#v", view)
	}
}
