package main

import (
	"os"
	"strings"
	"testing"
)

func TestOpenSourceCompositionDisablesCustomerProvisioningAndWalletNotifications(t *testing.T) {
	source, err := os.ReadFile("composition.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(source)

	for _, forbidden := range []string{
		"NewStripeCustomerGateway(",
		"NewStripeCustomerProvisioner(",
		"NewStripeCustomerBackfillWorker(",
		"NewWorkspaceMissingCustomerScanner(",
		"NewSubscriptionExpiryNotifier(",
		"NewBalanceAlertNotifier(",
		"NewBalanceAlertMailer(",
	} {
		if strings.Contains(text, forbidden) {
			t.Errorf("open-source composition still contains %s", forbidden)
		}
	}

}
