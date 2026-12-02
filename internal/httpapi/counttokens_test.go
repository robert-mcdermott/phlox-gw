package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/robert-mcdermott/phlox-gw/internal/store"
)

var countTokensRequest = map[string]any{
	"model":  "accounting/model",
	"system": "You are a careful assistant.",
	"messages": []map[string]any{
		{"role": "user", "content": "Summarize the attached design document in three bullet points."},
	},
}

func countTokens(t *testing.T, handler http.Handler, key string, body any) (int, string, map[string]any) {
	t.Helper()
	resp := jsonRequest(t, handler, http.MethodPost, "/anthropic/v1/messages/count_tokens", key, body)
	var decoded map[string]any
	_ = json.Unmarshal(resp.Body.Bytes(), &decoded)
	return resp.Code, resp.Header().Get(tokenCountSourceHeader), decoded
}

func TestCountTokensIsCountedByAnthropicProvider(t *testing.T) {
	var upstreamPath, upstreamModel, upstreamVersion string
	hits := 0
	handler, st, user, key, _ := accountingGateway(t, "anthropic", func(r *http.Request) (*http.Response, error) {
		hits++
		upstreamPath = r.URL.Path
		upstreamVersion = r.Header.Get("anthropic-version")
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("upstream decode: %v", err)
		}
		upstreamModel, _ = req["model"].(string)
		return upstreamResponse(r, "application/json", `{"input_tokens":4321}`), nil
	})

	status, source, body := countTokens(t, handler, key, countTokensRequest)

	if status != http.StatusOK || source != "provider" || body["input_tokens"] != float64(4321) {
		t.Fatalf("status=%d source=%q body=%v", status, source, body)
	}
	if hits != 1 || upstreamPath != "/v1/messages/count_tokens" {
		t.Fatalf("upstream hits=%d path=%q", hits, upstreamPath)
	}
	if upstreamModel != "upstream-model" {
		t.Fatalf("upstream model = %q, want the route's upstream model id", upstreamModel)
	}
	if upstreamVersion != "2023-06-01" {
		t.Fatalf("anthropic-version = %q", upstreamVersion)
	}
	usage, err := st.UsageForUser(context.Background(), user.ID)
	if err != nil {
		t.Fatalf("UsageForUser: %v", err)
	}
	if usage.Requests != 0 {
		t.Fatalf("counting tokens must not be written to the usage ledger: %#v", usage)
	}
}

func TestCountTokensFallsBackToEstimateWhenProviderCannotCount(t *testing.T) {
	tests := []struct {
		name     string
		upstream roundTripFunc
	}{
		{name: "endpoint not offered", upstream: func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusNotFound, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"error":"not found"}`)), Request: r}, nil
		}},
		{name: "provider outage", upstream: func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusServiceUnavailable, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`overloaded`)), Request: r}, nil
		}},
		{name: "provider unreachable", upstream: func(r *http.Request) (*http.Response, error) {
			return nil, errors.New("dial tcp: connection refused")
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handler, _, _, key, _ := accountingGateway(t, "anthropic", tt.upstream)

			status, source, body := countTokens(t, handler, key, countTokensRequest)

			count, _ := body["input_tokens"].(float64)
			if status != http.StatusOK || source != "estimated" || count < 1 {
				t.Fatalf("status=%d source=%q body=%v", status, source, body)
			}
		})
	}
}

func TestCountTokensPassesThroughProviderRejection(t *testing.T) {
	handler, _, _, key, _ := accountingGateway(t, "anthropic", func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusBadRequest,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"type":"error","error":{"type":"invalid_request_error","message":"messages: at least one message is required"}}`)),
			Request:    r,
		}, nil
	})

	resp := jsonRequest(t, handler, http.MethodPost, "/anthropic/v1/messages/count_tokens", key, countTokensRequest)

	if resp.Code != http.StatusBadRequest || !strings.Contains(resp.Body.String(), "at least one message is required") {
		t.Fatalf("status=%d body=%s", resp.Code, resp.Body.String())
	}
}

func TestCountTokensIsEstimatedForOtherProviders(t *testing.T) {
	hits := 0
	handler, _, _, key, _ := accountingGateway(t, "openai", func(r *http.Request) (*http.Response, error) {
		hits++
		return nil, errors.New("the provider must not be called")
	})

	status, source, body := countTokens(t, handler, key, countTokensRequest)

	count, _ := body["input_tokens"].(float64)
	if status != http.StatusOK || source != "estimated" || count < 5 {
		t.Fatalf("status=%d source=%q body=%v", status, source, body)
	}
	if hits != 0 {
		t.Fatalf("an OpenAI-compatible provider has no counting endpoint; upstream hits = %d", hits)
	}

	longer := map[string]any{
		"model":    "accounting/model",
		"messages": []map[string]any{{"role": "user", "content": strings.Repeat("A longer prompt needs more tokens. ", 200)}},
	}
	_, _, longBody := countTokens(t, handler, key, longer)
	if longCount, _ := longBody["input_tokens"].(float64); longCount <= count {
		t.Fatalf("a longer prompt should estimate higher: %v vs %v", longCount, count)
	}
}

func TestCountTokensEnforcesModelAccess(t *testing.T) {
	hits := 0
	handler, st, _, key, _ := accountingGateway(t, "anthropic", func(r *http.Request) (*http.Response, error) {
		hits++
		return upstreamResponse(r, "application/json", `{"input_tokens":1}`), nil
	})

	if status, _, _ := countTokens(t, handler, "", countTokensRequest); status != http.StatusUnauthorized {
		t.Fatalf("missing key status = %d", status)
	}
	unknown := map[string]any{"model": "no/such-route", "messages": []map[string]any{{"role": "user", "content": "hi"}}}
	if status, _, _ := countTokens(t, handler, key, unknown); status != http.StatusBadRequest {
		t.Fatalf("unknown model status = %d", status)
	}
	if err := st.UpdateAPIKeyControls(context.Background(), store.APIKey{ID: "key_accounting", Name: "Accounting key", IsActive: true, ModelAllowlist: "some/other-route"}); err != nil {
		t.Fatalf("UpdateAPIKeyControls: %v", err)
	}
	if status, _, _ := countTokens(t, handler, key, countTokensRequest); status != http.StatusForbidden {
		t.Fatalf("disallowed model status = %d", status)
	}
	if hits != 0 {
		t.Fatalf("rejected requests must not reach the provider; upstream hits = %d", hits)
	}
}

func TestCountTokensAppliesInputGuardrails(t *testing.T) {
	var upstreamBody string
	handler, st, _, key, _ := accountingGateway(t, "anthropic", func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		upstreamBody = string(raw)
		return upstreamResponse(r, "application/json", `{"input_tokens":12}`), nil
	})
	policy, err := st.GetGuardrailPolicy(context.Background())
	if err != nil {
		t.Fatalf("GetGuardrailPolicy: %v", err)
	}
	policy.Enabled = true
	policy.DetectEmail = true
	policy.InputAction = "redact"
	if _, err := st.UpdateGuardrailPolicy(context.Background(), policy); err != nil {
		t.Fatalf("UpdateGuardrailPolicy: %v", err)
	}
	request := map[string]any{
		"model":    "accounting/model",
		"messages": []map[string]any{{"role": "user", "content": "Email jane.doe@example.com about the launch."}},
	}

	if status, _, _ := countTokens(t, handler, key, request); status != http.StatusOK {
		t.Fatalf("redact status = %d", status)
	}
	if strings.Contains(upstreamBody, "jane.doe@example.com") {
		t.Fatalf("the provider received unredacted input: %s", upstreamBody)
	}

	policy.InputAction = "block"
	if _, err := st.UpdateGuardrailPolicy(context.Background(), policy); err != nil {
		t.Fatalf("UpdateGuardrailPolicy: %v", err)
	}
	upstreamBody = ""
	if status, _, _ := countTokens(t, handler, key, request); status != http.StatusBadRequest {
		t.Fatalf("block status = %d", status)
	}
	if upstreamBody != "" {
		t.Fatal("a blocked request must not reach the provider")
	}
}
