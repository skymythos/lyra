package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

func TestWalletBalanceViewIncludesSoftCreditProjection(t *testing.T) {
	view := walletBalanceView(42, &biz.Wallet{
		WorkspaceID: 42,
		BalanceUSD:  "-12.125", CreditLimitUSD: "100.25",
		CreditUsedUSD: "12.125", AvailableUSD: "88.125",
		Currency: "USD",
	}, nil)

	for key, want := range map[string]any{
		"credit_limit_usd_exact": "100.25",
		"credit_used_usd_exact":  "12.125",
		"available_usd_exact":    "88.125",
		"credit_limit_usd":       100.25,
		"credit_used_usd":        12.125,
		"available_usd":          88.125,
	} {
		if got := view[key]; got != want {
			t.Fatalf("%s = %#v, want %#v", key, got, want)
		}
	}
}

func TestCreditLimitAdminViewKeepsAllMoneyAsExactStrings(t *testing.T) {
	view := creditLimitAdminView("ws_16", &biz.Wallet{
		BalanceUSD: "-0.000000000000000001", CreditLimitUSD: "1.000000000000000001",
		CreditUsedUSD: "0.000000000000000001", AvailableUSD: "1", Currency: "USD",
	})
	for _, key := range []string{"balance_usd", "credit_limit_usd", "credit_used_usd", "available_usd"} {
		if _, ok := view[key].(string); !ok {
			t.Fatalf("%s = %#v, want exact string", key, view[key])
		}
	}
}

type creditLimitServiceBillingRepo struct {
	biz.BillingRepo
	wallet *biz.Wallet
}

func (r *creditLimitServiceBillingRepo) GetWallet(context.Context, int64) (*biz.Wallet, error) {
	return r.wallet, nil
}

func (r *creditLimitServiceBillingRepo) SetCreditLimit(context.Context, int64, string, string) (*biz.CreditLimitChange, error) {
	return &biz.CreditLimitChange{
		WorkspaceID: r.wallet.WorkspaceID,
		BeforeUSD:   "2.5",
		AfterUSD:    r.wallet.CreditLimitUSD,
		Wallet:      r.wallet,
	}, nil
}

func (r *creditLimitServiceBillingRepo) AdjustBalance(context.Context, int64, string, string) (*biz.BalanceChange, error) {
	return &biz.BalanceChange{
		WorkspaceID: r.wallet.WorkspaceID,
		BeforeUSD:   "2.5",
		AfterUSD:    r.wallet.BalanceUSD,
		Wallet:      r.wallet,
	}, nil
}

type creditLimitServiceWorkspaceRepo struct {
	biz.WorkspaceRepo
}

func (creditLimitServiceWorkspaceRepo) Get(context.Context, int64) (*biz.Workspace, error) {
	return &biz.Workspace{ID: 42, Type: biz.WorkspaceTypeEnterprise}, nil
}

func TestSetCreditLimitAdminHandlerReturnsFlatExactContract(t *testing.T) {
	walletRepo := &creditLimitServiceBillingRepo{wallet: &biz.Wallet{
		WorkspaceID: 42, BalanceUSD: "-0.125", CreditLimitUSD: "10.5", Currency: "USD",
	}}
	workspaceUC := biz.NewWorkspaceUsecase(
		creditLimitServiceWorkspaceRepo{}, nil, nil, nil, nil, log.NewStdLogger(io.Discard),
	)
	svc := NewBillingService(
		biz.NewBillingUsecase(walletRepo, workspaceUC, nil, nil, log.NewStdLogger(io.Discard)),
		nil,
	)
	srv := transporthttp.NewServer()
	srv.Route("/inner/api/v1/admin").POST("/wallet/credit_limit/set", svc.SetCreditLimit)
	workspaceID := idcodec.Encode(idcodec.PrefixWorkspace, 42)
	req := httptest.NewRequest(http.MethodPost, "/inner/api/v1/admin/wallet/credit_limit/set",
		strings.NewReader(`{"workspace_id":"`+workspaceID+`","credit_limit_usd":"10.500","reason":"annual review"}`))
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	srv.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", res.Code, res.Body.String())
	}
	var envelope struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"workspace_id": workspaceID, "balance_usd": "-0.125",
		"credit_limit_usd": "10.5", "credit_used_usd": "0.125",
		"available_usd": "10.375", "currency": "USD",
		"previous_credit_limit_usd": "2.5",
	}
	for key, expected := range want {
		value, ok := envelope.Data[key].(string)
		if !ok || value != expected {
			t.Fatalf("%s = %#v, want exact string %q", key, envelope.Data[key], expected)
		}
	}
}

func TestAdjustBalanceAdminHandlerReturnsExactBeforeAndAfter(t *testing.T) {
	walletRepo := &creditLimitServiceBillingRepo{wallet: &biz.Wallet{
		WorkspaceID: 42, BalanceUSD: "3.75", CreditLimitUSD: "0", Currency: "USD",
	}}
	svc := NewBillingService(
		biz.NewBillingUsecase(walletRepo, nil, nil, nil, log.NewStdLogger(io.Discard)),
		nil,
	)
	srv := transporthttp.NewServer()
	srv.Route("/inner/api/v1/admin").POST("/wallet/balance/adjust", svc.AdjustBalance)
	workspaceID := idcodec.Encode(idcodec.PrefixWorkspace, 42)
	req := httptest.NewRequest(http.MethodPost, "/inner/api/v1/admin/wallet/balance/adjust",
		strings.NewReader(`{"workspace_id":"`+workspaceID+`","delta_usd":"1.25","reason":"correction"}`))
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	srv.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", res.Code, res.Body.String())
	}
	var envelope struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	for key, expected := range map[string]string{
		"workspace_id":         workspaceID,
		"previous_balance_usd": "2.5",
		"balance_usd":          "3.75",
		"available_usd":        "3.75",
	} {
		if got, ok := envelope.Data[key].(string); !ok || got != expected {
			t.Fatalf("%s = %#v, want %q", key, envelope.Data[key], expected)
		}
	}
}
