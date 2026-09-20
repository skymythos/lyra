package biz

import "testing"

func TestParseDeepSeekBalancePrefersUSDAndReportsAlternatives(t *testing.T) {
	// Shape captured from GET api.deepseek.com/user/balance on 2026-09-19.
	payload := []byte(`{
		"is_available": true,
		"balance_infos": [
			{"currency": "CNY", "total_balance": "13.83", "granted_balance": "0.00", "topped_up_balance": "13.83"},
			{"currency": "USD", "total_balance": "0.00", "granted_balance": "0.00", "topped_up_balance": "0.00"}
		]
	}`)
	probe, err := parseDeepSeekBalance(payload)
	if err != nil {
		t.Fatalf("parseDeepSeekBalance: %v", err)
	}
	if !probe.Available {
		t.Fatal("expected available=true")
	}
	if probe.Currency != "USD" || probe.Total != "0" {
		t.Fatalf("expected USD/0, got %s/%s", probe.Currency, probe.Total)
	}
	if len(probe.Alternatives) != 1 || probe.Alternatives[0].Currency != "CNY" || probe.Alternatives[0].Total != "13.83" {
		t.Fatalf("unexpected alternatives: %+v", probe.Alternatives)
	}
}

func TestParseDeepSeekBalanceRejectsEmptyInfos(t *testing.T) {
	if _, err := parseDeepSeekBalance([]byte(`{"is_available": false, "balance_infos": []}`)); err == nil {
		t.Fatal("expected an error for empty balance_infos")
	}
}

func TestParseMoonshotBalanceDocumentedShape(t *testing.T) {
	// Documented example from platform.kimi.com/docs/api/balance.md.
	payload := []byte(`{
		"code": 0,
		"data": {
			"available_balance": 49.58894,
			"voucher_balance": 46.58893,
			"cash_balance": 3.00001
		},
		"scode": "0x0",
		"status": true
	}`)
	probe, err := parseMoonshotBalance(payload, "CNY")
	if err != nil {
		t.Fatalf("parseMoonshotBalance: %v", err)
	}
	if !probe.Available {
		t.Fatal("expected available=true for a positive balance")
	}
	if probe.Currency != "CNY" {
		t.Fatalf("expected CNY, got %s", probe.Currency)
	}
	if probe.Total != "49.58894" {
		t.Fatalf("expected 49.58894, got %s", probe.Total)
	}
	if len(probe.Alternatives) != 2 {
		t.Fatalf("expected cash and voucher breakdowns, got %+v", probe.Alternatives)
	}
}

func TestParseMoonshotBalanceZeroIsUnavailable(t *testing.T) {
	payload := []byte(`{"code": 0, "data": {"available_balance": 0, "voucher_balance": 0, "cash_balance": -5}, "scode": "0x0", "status": true}`)
	probe, err := parseMoonshotBalance(payload, "CNY")
	if err != nil {
		t.Fatalf("parseMoonshotBalance: %v", err)
	}
	if probe.Available {
		t.Fatal("expected available=false for a zero balance")
	}
}

func TestParseMoonshotBalanceRejectsUpstreamFailure(t *testing.T) {
	payload := []byte(`{"code": 5, "data": {"available_balance": 10, "voucher_balance": 0, "cash_balance": 10}, "scode": "0x5", "status": false}`)
	if _, err := parseMoonshotBalance(payload, "CNY"); err == nil {
		t.Fatal("expected an error for a rejected upstream response")
	}
}

func TestParseMoonshotBalanceRequiresDeclaredCurrency(t *testing.T) {
	payload := []byte(`{"code": 0, "data": {"available_balance": 10, "voucher_balance": 0, "cash_balance": 10}, "scode": "0x0", "status": true}`)
	if _, err := parseMoonshotBalance(payload, ""); err == nil {
		t.Fatal("expected an error when no currency is declared")
	}
}

func TestParseStepFunBalance(t *testing.T) {
	// Shape documented at platform.stepfun.com (GET /v1/accounts).
	payload := []byte(`{"object": "account", "type": "prepaid", "balance": 128.5, "total_cash_balance": 200, "total_voucher_balance": 0}`)
	probe, err := parseStepFunBalance(payload, "CNY")
	if err != nil {
		t.Fatalf("parseStepFunBalance: %v", err)
	}
	if !probe.Available || probe.Currency != "CNY" || probe.Total != "128.5" {
		t.Fatalf("unexpected probe: %+v", probe)
	}
}

func TestParseSiliconFlowBalance(t *testing.T) {
	// Shape documented at docs.siliconflow.com (GET /v1/user/info).
	payload := []byte(`{"code": 20000, "message": "OK", "status": true, "data": {"id": "u1", "balance": "0.88", "status": "normal", "chargeBalance": "88.00", "totalBalance": "88.88"}}`)
	probe, err := parseSiliconFlowBalance(payload, "USD")
	if err != nil {
		t.Fatalf("parseSiliconFlowBalance: %v", err)
	}
	if !probe.Available || probe.Currency != "USD" || probe.Total != "88.88" {
		t.Fatalf("unexpected probe: %+v", probe)
	}
	if len(probe.Alternatives) != 1 || probe.Alternatives[0].Total != "0.88" {
		t.Fatalf("expected usable-balance breakdown, got %+v", probe.Alternatives)
	}
}

func TestParseOpenRouterBalanceComputesRemaining(t *testing.T) {
	// Shape documented at openrouter.ai (GET /api/v1/credits).
	payload := []byte(`{"data": {"total_credits": 10.0, "total_usage": 2.34}}`)
	probe, err := parseOpenRouterBalance(payload, "USD")
	if err != nil {
		t.Fatalf("parseOpenRouterBalance: %v", err)
	}
	if !probe.Available || probe.Total != "7.66" {
		t.Fatalf("expected remaining 7.66, got %+v", probe)
	}
}

func TestParseOpenRouterBalanceClampsNegative(t *testing.T) {
	payload := []byte(`{"data": {"total_credits": 1.0, "total_usage": 5.0}}`)
	probe, err := parseOpenRouterBalance(payload, "USD")
	if err != nil {
		t.Fatalf("parseOpenRouterBalance: %v", err)
	}
	if probe.Available || probe.Total != "0" {
		t.Fatalf("expected clamped zero, got %+v", probe)
	}
}
