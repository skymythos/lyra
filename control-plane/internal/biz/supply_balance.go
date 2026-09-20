package biz

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
)

// SupplyBalanceProbe is the normalized upstream balance answer.
type SupplyBalanceProbe struct {
	// Available mirrors the upstream "can still serve requests" flag.
	Available bool
	// Currency is the upstream account currency, e.g. USD or CNY.
	Currency string
	// Total is the total balance as an exact decimal string.
	Total string
	// Alternatives lists additional currency entries the upstream reported,
	// e.g. a CNY balance alongside the preferred USD one.
	Alternatives []SupplyBalanceAlternative
}

// SupplyBalanceAlternative is a non-chosen currency entry of the probe answer.
type SupplyBalanceAlternative struct {
	Currency string
	Total    string
}

// ProviderForManagement returns one provider including the decrypted API key.
// It backs console flows that need live upstream credentials.
func (uc *SupplyUsecase) ProviderForManagement(ctx context.Context, userID, providerID int64) (*SupplyProvider, error) {
	if err := uc.authorizeManagement(ctx, userID); err != nil {
		return nil, err
	}
	repo, ok := uc.repo.(SupplyCatalogRepo)
	if !ok {
		return nil, fmt.Errorf("supply provider repository unavailable")
	}
	provider, err := repo.ProviderCredentials(ctx, providerID)
	if err != nil {
		return nil, err
	}
	if provider == nil {
		return nil, apierr.New(apierr.ResourceNotFound, "provider not found")
	}
	return provider, nil
}

// ProviderBalanceProbeForCredentials queries the template-declared upstream
// balance endpoint with explicit credentials (create drawer drafts). The
// declared currency covers parsers whose response does not report one.
func (uc *SupplyUsecase) ProviderBalanceProbeForCredentials(ctx context.Context, userID int64, style, path, currency, baseURL, apiKey string) (*SupplyBalanceProbe, error) {
	if err := uc.authorizeManagement(ctx, userID); err != nil {
		return nil, err
	}
	return probeUpstreamBalance(ctx, style, path, currency, baseURL, apiKey)
}

func probeUpstreamBalance(ctx context.Context, style, path, currency, baseURL, apiKey string) (*SupplyBalanceProbe, error) {
	if strings.TrimSpace(apiKey) == "" {
		return nil, apierr.New(apierr.ValidationFailed, "provider API key is required to query the balance")
	}
	if err := ValidateProviderUpstreamBaseURL(baseURL); err != nil {
		return nil, err
	}
	requestURL := strings.TrimRight(strings.TrimSpace(baseURL), "/") + path
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
	if err != nil {
		return nil, apierr.New(apierr.ValidationFailed, "balance query request could not be built")
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(apiKey))
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(req)
	if err != nil {
		return nil, apierr.New(apierr.ValidationFailed, "balance query request failed")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		message := fmt.Sprintf("balance query returned HTTP %d", response.StatusCode)
		if snippet := upstreamErrorSnippet(response.Body); snippet != "" {
			message += ": " + snippet
		}
		return nil, apierr.New(apierr.ValidationFailed, message)
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, 1*1024*1024+1))
	if err != nil || len(raw) > 1*1024*1024 {
		return nil, apierr.New(apierr.ValidationFailed, "balance query response exceeds limit")
	}
	switch style {
	case "deepseek":
		return parseDeepSeekBalance(raw)
	case "moonshot":
		return parseMoonshotBalance(raw, currency)
	case "stepfun":
		return parseStepFunBalance(raw, currency)
	case "siliconflow":
		return parseSiliconFlowBalance(raw, currency)
	case "openrouter":
		return parseOpenRouterBalance(raw, currency)
	default:
		return nil, apierr.New(apierr.ValidationFailed, "unsupported balance query style")
	}
}

func parseDeepSeekBalance(raw []byte) (*SupplyBalanceProbe, error) {
	var payload struct {
		IsAvailable  bool `json:"is_available"`
		BalanceInfos []struct {
			Currency     string `json:"currency"`
			TotalBalance string `json:"total_balance"`
		} `json:"balance_infos"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, apierr.New(apierr.ValidationFailed, "balance query response is not valid JSON")
	}
	// DeepSeek accounts are single-currency; prefer USD when a multi-currency
	// payload ever appears, otherwise take the first entry.
	chosen := -1
	for i, info := range payload.BalanceInfos {
		if strings.EqualFold(info.Currency, "USD") {
			chosen = i
			break
		}
		if chosen < 0 {
			chosen = i
		}
	}
	if chosen < 0 {
		return nil, apierr.New(apierr.ValidationFailed, "balance query returned no balance information")
	}
	info := payload.BalanceInfos[chosen]
	total, err := money.ParseDecimal(info.TotalBalance)
	if err != nil || total.Sign() < 0 {
		return nil, apierr.New(apierr.ValidationFailed, "balance query returned an invalid amount")
	}
	probe := &SupplyBalanceProbe{Available: payload.IsAvailable, Currency: strings.ToUpper(strings.TrimSpace(info.Currency)), Total: total.String()}
	for i, entry := range payload.BalanceInfos {
		if i == chosen {
			continue
		}
		amount, err := money.ParseDecimal(entry.TotalBalance)
		if err != nil || amount.Sign() <= 0 {
			continue
		}
		currency := strings.ToUpper(strings.TrimSpace(entry.Currency))
		if currency == probe.Currency {
			continue
		}
		probe.Alternatives = append(probe.Alternatives, SupplyBalanceAlternative{Currency: currency, Total: amount.String()})
	}
	return probe, nil
}

// parseMoonshotBalance decodes the Kimi balance payload documented at
// platform.kimi.com: available_balance bundles cash and voucher amounts and
// determines whether the account can still serve requests.
func parseMoonshotBalance(raw []byte, declaredCurrency string) (*SupplyBalanceProbe, error) {
	if !supplyBalanceCurrencyValid(declaredCurrency) {
		return nil, apierr.New(apierr.ValidationFailed, "moonshot balance queries require a declared template currency")
	}
	var payload struct {
		Code int `json:"code"`
		Data struct {
			AvailableBalance json.Number `json:"available_balance"`
			VoucherBalance   json.Number `json:"voucher_balance"`
			CashBalance      json.Number `json:"cash_balance"`
		} `json:"data"`
		Status bool `json:"status"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, apierr.New(apierr.ValidationFailed, "balance query response is not valid JSON")
	}
	if payload.Code != 0 || !payload.Status {
		return nil, apierr.New(apierr.ValidationFailed, "balance query was rejected by the upstream")
	}
	total, err := money.ParseDecimal(payload.Data.AvailableBalance.String())
	if err != nil {
		return nil, apierr.New(apierr.ValidationFailed, "balance query returned an invalid amount")
	}
	probe := &SupplyBalanceProbe{Available: total.Sign() > 0, Currency: declaredCurrency, Total: total.String()}
	for _, part := range []struct {
		Label string
		Value json.Number
	}{
		{Label: "cash", Value: payload.Data.CashBalance},
		{Label: "voucher", Value: payload.Data.VoucherBalance},
	} {
		amount, err := money.ParseDecimal(part.Value.String())
		if err != nil || amount.Sign() <= 0 {
			continue
		}
		probe.Alternatives = append(probe.Alternatives, SupplyBalanceAlternative{Currency: part.Label, Total: amount.String()})
	}
	return probe, nil
}

func supplyBalanceCurrencyValid(currency string) bool {
	return len(currency) == 3 && currency == strings.ToUpper(currency)
}

// requireDeclaredCurrency rejects endpoints whose response carries no
// currency and no template declaration to fall back on.
func requireDeclaredCurrency(style, currency string) error {
	if !supplyBalanceCurrencyValid(currency) {
		return apierr.New(apierr.ValidationFailed, style+" balance queries require a declared template currency")
	}
	return nil
}

func probeTotal(style, currency string, total money.Decimal, available bool) (*SupplyBalanceProbe, error) {
	if err := requireDeclaredCurrency(style, currency); err != nil {
		return nil, err
	}
	return &SupplyBalanceProbe{Available: available, Currency: currency, Total: total.String()}, nil
}

// parseStepFunBalance decodes GET /v1/accounts: balance is the usable amount
// (prepaid accounts), documented at platform.stepfun.com.
func parseStepFunBalance(raw []byte, currency string) (*SupplyBalanceProbe, error) {
	var payload struct {
		Balance json.Number `json:"balance"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, apierr.New(apierr.ValidationFailed, "balance query response is not valid JSON")
	}
	total, err := money.ParseDecimal(payload.Balance.String())
	if err != nil {
		return nil, apierr.New(apierr.ValidationFailed, "balance query returned an invalid amount")
	}
	return probeTotal("stepfun", currency, total, total.Sign() > 0)
}

// parseSiliconFlowBalance decodes GET /v1/user/info: totalBalance bundles the
// charged amount and granted credit, which is what the account can spend.
func parseSiliconFlowBalance(raw []byte, currency string) (*SupplyBalanceProbe, error) {
	var payload struct {
		Data struct {
			Status       string `json:"status"`
			TotalBalance string `json:"totalBalance"`
			Balance      string `json:"balance"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, apierr.New(apierr.ValidationFailed, "balance query response is not valid JSON")
	}
	total, err := money.ParseDecimal(payload.Data.TotalBalance)
	if err != nil {
		return nil, apierr.New(apierr.ValidationFailed, "balance query returned an invalid amount")
	}
	probe, err := probeTotal("siliconflow", currency, total, payload.Data.Status == "normal" && total.Sign() > 0)
	if err != nil {
		return nil, err
	}
	if usable, err := money.ParseDecimal(payload.Data.Balance); err == nil && usable.Sign() > 0 && usable.String() != probe.Total {
		probe.Alternatives = []SupplyBalanceAlternative{{Currency: "usable", Total: usable.String()}}
	}
	return probe, nil
}

// parseOpenRouterBalance decodes GET /api/v1/credits: remaining credits are
// total_credits minus total_usage.
func parseOpenRouterBalance(raw []byte, currency string) (*SupplyBalanceProbe, error) {
	var payload struct {
		Data struct {
			TotalCredits json.Number `json:"total_credits"`
			TotalUsage   json.Number `json:"total_usage"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, apierr.New(apierr.ValidationFailed, "balance query response is not valid JSON")
	}
	credits, err := money.ParseDecimal(payload.Data.TotalCredits.String())
	if err != nil {
		return nil, apierr.New(apierr.ValidationFailed, "balance query returned an invalid amount")
	}
	usage, err := money.ParseDecimal(payload.Data.TotalUsage.String())
	if err != nil {
		return nil, apierr.New(apierr.ValidationFailed, "balance query returned an invalid amount")
	}
	remaining, err := money.DecimalFromRat(new(big.Rat).Sub(credits.Rat(), usage.Rat()))
	if err != nil {
		return nil, apierr.New(apierr.ValidationFailed, "balance query returned an invalid amount")
	}
	if remaining.Sign() < 0 {
		remaining = money.ZeroDecimal()
	}
	return probeTotal("openrouter", currency, remaining, remaining.Sign() > 0)
}
