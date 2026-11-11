package service

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/gin-gonic/gin"
)

type reserveV2ServiceRepo struct {
	biz.SupplyRepo
	input biz.SupplyReserveInput
	calls int
}

func (r *reserveV2ServiceRepo) Reserve(_ context.Context, in biz.SupplyReserveInput) (*biz.SupplyReservation, error) {
	r.input, r.calls = in, r.calls+1
	upstream, family := in.Protocol, "openai"
	if in.ConversionContract == biz.SupplyConversionTextV1 {
		upstream, family = "anthropic_messages", "anthropic"
	}
	return &biz.SupplyReservation{ContractVersion: 2, EntryProtocol: in.Protocol, UpstreamProtocol: upstream,
		Protocol: family, Stream: in.Stream, ConversionContract: in.ConversionContract,
		MaxInputTokens: *in.InputBound, MaxOutputTokens: 1000}, nil
}

func TestSupplyReserveV2HTTPFreezesConversionContract(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name     string
		contract string
		stream   bool
	}{
		{"old native request", "", false},
		{"converted request", biz.SupplyConversionTextV1, false},
		{"converted stream", biz.SupplyConversionTextV1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &reserveV2ServiceRepo{}
			svc := &SupplyService{uc: biz.NewSupplyUsecase(repo, nil, nil, nil)}
			router := gin.New()
			router.POST("/reserve-v2", svc.reserveV2)
			payload := map[string]any{"apikey_id": 12, "request_id": "00000000-0000-4000-8000-000000000001", "model": "m",
				"entry_protocol": "openai_responses", "candidate_protocols": []string{"openai_responses", "anthropic_messages"},
				"input_bound": 100, "max_output_tokens": nil}
			if tc.contract != "" {
				payload["conversion_contract"], payload["stream"] = tc.contract, tc.stream
			}
			body, err := json.Marshal(payload)
			if err != nil {
				t.Fatal(err)
			}
			response := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodPost, "/reserve-v2", bytes.NewReader(body))
			request.Header.Set("Content-Type", "application/json")
			router.ServeHTTP(response, request)
			if response.Code != http.StatusOK || repo.calls != 1 {
				t.Fatalf("response %d: %s", response.Code, response.Body.String())
			}
			if repo.input.Stream != tc.stream || repo.input.ConversionContract != tc.contract || repo.input.MaxOutputTokens != nil ||
				!reflect.DeepEqual(repo.input.CandidateProtocols, []string{"openai_responses", "anthropic_messages"}) {
				t.Fatalf("HTTP request changed the contract: %+v", repo.input)
			}
			var result struct {
				Data map[string]any `json:"data"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			wantProtocol := "openai_responses"
			if tc.contract != "" {
				wantProtocol = "anthropic_messages"
			}
			if result.Data["conversion_contract"] != tc.contract || result.Data["stream"] != tc.stream ||
				result.Data["upstream_protocol"] != wantProtocol || result.Data["entry_protocol"] != "openai_responses" {
				t.Fatalf("response lost frozen route facts: %v", result.Data)
			}
		})
	}
}
