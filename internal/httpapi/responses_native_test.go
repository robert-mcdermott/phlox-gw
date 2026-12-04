package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/robert-mcdermott/phlox-gw/internal/store"
)

// nativeResponsesGateway is accountingGateway with its provider set to serve
// the Responses API itself.
func nativeResponsesGateway(t *testing.T, providerType string, upstream roundTripFunc) (http.Handler, *store.Store, store.User, string) {
	t.Helper()
	handler, st, user, key, model := accountingGateway(t, providerType, upstream)
	provider, err := st.GetProvider(context.Background(), model.ProviderID)
	if err != nil {
		t.Fatalf("GetProvider: %v", err)
	}
	provider.ResponsesAPI = "native"
	if err := st.UpdateProvider(context.Background(), provider, store.ProviderSecretUpdate{}); err != nil {
		t.Fatalf("UpdateProvider: %v", err)
	}
	return handler, st, user, key
}

const nativeResponseBody = `{"id":"resp_upstream_1","object":"response","status":"completed","model":"upstream-model",
	"output":[
		{"type":"web_search_call","id":"ws_1","status":"completed"},
		{"type":"reasoning","id":"rs_1","encrypted_content":"opaque-blob","summary":[]},
		{"type":"message","id":"msg_1","role":"assistant","status":"completed","content":[{"type":"output_text","text":"Hello there.","annotations":[]}]}],
	"usage":{"input_tokens":20,"output_tokens":6,"total_tokens":26,"input_tokens_details":{"cached_tokens":8},"output_tokens_details":{"reasoning_tokens":2}}}`

func TestNativeResponsesForwardsTheRequestAsSent(t *testing.T) {
	var upstreamPath string
	var upstreamRequest map[string]any
	handler, st, user, key := nativeResponsesGateway(t, "openai", func(r *http.Request) (*http.Response, error) {
		upstreamPath = r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&upstreamRequest)
		return upstreamResponse(r, "application/json", nativeResponseBody), nil
	})

	status, body, response := postResponses(t, handler, key, map[string]any{
		"model":                "accounting/model",
		"input":                "What changed today?",
		"tools":                []map[string]any{{"type": "web_search"}},
		"previous_response_id": "resp_earlier",
		"include":              []string{"reasoning.encrypted_content"},
	})
	if status != http.StatusOK {
		t.Fatalf("status = %d body = %s", status, body)
	}
	if upstreamPath != "/responses" {
		t.Fatalf("upstream path = %q; want /responses", upstreamPath)
	}
	// The route name becomes the provider's model, storage is switched off,
	// and everything else arrives untouched, including what translation
	// would have dropped or refused.
	if upstreamRequest["model"] != "upstream-model" || upstreamRequest["store"] != false || upstreamRequest["previous_response_id"] != "resp_earlier" {
		t.Fatalf("unexpected upstream request: %#v", upstreamRequest)
	}
	tools, _ := upstreamRequest["tools"].([]any)
	if len(tools) != 1 || tools[0].(map[string]any)["type"] != "web_search" {
		t.Fatalf("hosted tool was not forwarded: %#v", upstreamRequest["tools"])
	}
	// The provider's answer is returned as it is.
	output, _ := response["output"].([]any)
	if response["id"] != "resp_upstream_1" || len(output) != 3 || output[0].(map[string]any)["type"] != "web_search_call" ||
		output[1].(map[string]any)["encrypted_content"] != "opaque-blob" {
		t.Fatalf("unexpected response: %s", body)
	}

	stored, err := st.UsageForUser(context.Background(), user.ID)
	if err != nil {
		t.Fatalf("UsageForUser: %v", err)
	}
	if stored.Requests != 1 || stored.InputTokens != 20 || stored.OutputTokens != 6 || stored.CostUSD <= 0 {
		t.Fatalf("unexpected stored usage: %#v", stored)
	}
	entry := onlyRequestLog(t, st)
	if entry.Endpoint != "/v1/responses" || entry.CacheReadTokens != 8 || entry.ReasoningTokens != 2 || entry.StatusCode != http.StatusOK {
		t.Fatalf("unexpected request log entry: %#v", entry)
	}
}

func TestNativeResponsesHonorsAnExplicitStore(t *testing.T) {
	var upstreamRequest map[string]any
	handler, _, _, key := nativeResponsesGateway(t, "openai", func(r *http.Request) (*http.Response, error) {
		_ = json.NewDecoder(r.Body).Decode(&upstreamRequest)
		return upstreamResponse(r, "application/json", nativeResponseBody), nil
	})
	if status, body, _ := postResponses(t, handler, key, map[string]any{"model": "accounting/model", "input": "hi", "store": true}); status != http.StatusOK {
		t.Fatalf("status = %d body = %s", status, body)
	}
	if upstreamRequest["store"] != true {
		t.Fatalf("store = %#v; want the client's true", upstreamRequest["store"])
	}
}

func TestNativeResponsesRefusesBackgroundMode(t *testing.T) {
	hits := 0
	handler, _, _, key := nativeResponsesGateway(t, "openai", func(r *http.Request) (*http.Response, error) {
		hits++
		return upstreamResponse(r, "application/json", nativeResponseBody), nil
	})
	status, body, _ := postResponses(t, handler, key, map[string]any{"model": "accounting/model", "input": "hi", "background": true})
	if status != http.StatusBadRequest || !strings.Contains(body, "background") || hits != 0 {
		t.Fatalf("status = %d hits = %d body = %s", status, hits, body)
	}
}

func TestNativeResponsesUsesAzureV1Path(t *testing.T) {
	var upstreamURL string
	handler, _, _, key := nativeResponsesGateway(t, "azure-openai", func(r *http.Request) (*http.Response, error) {
		upstreamURL = r.URL.String()
		return upstreamResponse(r, "application/json", nativeResponseBody), nil
	})
	if status, body, _ := postResponses(t, handler, key, map[string]any{"model": "accounting/model", "input": "hi"}); status != http.StatusOK {
		t.Fatalf("status = %d body = %s", status, body)
	}
	if upstreamURL != "http://accounting.test/openai/v1/responses" {
		t.Fatalf("upstream URL = %q", upstreamURL)
	}
}

func TestNativeResponsesRelaysProviderErrors(t *testing.T) {
	handler, st, _, key := nativeResponsesGateway(t, "openai", func(r *http.Request) (*http.Response, error) {
		resp := upstreamResponse(r, "application/json", `{"error":{"message":"Unknown parameter: 'nope'.","type":"invalid_request_error"}}`)
		resp.StatusCode = http.StatusBadRequest
		return resp, nil
	})
	for _, stream := range []bool{false, true} {
		status, body, _ := postResponses(t, handler, key, map[string]any{"model": "accounting/model", "input": "hi", "nope": 1, "stream": stream})
		if status != http.StatusBadRequest || !strings.Contains(body, "Unknown parameter") {
			t.Fatalf("stream=%v: status = %d body = %s", stream, status, body)
		}
	}
	result, err := st.SearchRequestLogs(context.Background(), store.RequestLogQuery{})
	if err != nil || len(result.Items) != 2 {
		t.Fatalf("request log entries = %d, err = %v", len(result.Items), err)
	}
	for _, entry := range result.Items {
		if entry.StatusCode != http.StatusBadRequest {
			t.Fatalf("logged status = %d", entry.StatusCode)
		}
	}
}

func responsesSSE(events ...string) string {
	var b strings.Builder
	for _, event := range events {
		var typed struct {
			Type string `json:"type"`
		}
		_ = json.Unmarshal([]byte(event), &typed)
		b.WriteString("event: " + typed.Type + "\ndata: " + event + "\n\n")
	}
	return b.String()
}

func TestNativeResponsesStreamIsRelayedAndBilled(t *testing.T) {
	upstreamStream := responsesSSE(
		`{"type":"response.created","response":{"id":"resp_upstream_1","status":"in_progress"}}`,
		`{"type":"response.web_search_call.completed","item_id":"ws_1","output_index":0}`,
		`{"type":"response.output_text.delta","item_id":"msg_1","delta":"Hello "}`,
		`{"type":"response.output_text.delta","item_id":"msg_1","delta":"there."}`,
		`{"type":"response.completed","response":{"id":"resp_upstream_1","status":"completed","usage":{"input_tokens":120,"output_tokens":30,"total_tokens":150,"input_tokens_details":{"cached_tokens":100},"output_tokens_details":{"reasoning_tokens":10}}}}`,
	)
	var upstreamRequest map[string]any
	var accept string
	handler, st, user, key := nativeResponsesGateway(t, "openai", func(r *http.Request) (*http.Response, error) {
		accept = r.Header.Get("Accept")
		_ = json.NewDecoder(r.Body).Decode(&upstreamRequest)
		return upstreamResponse(r, "text/event-stream", upstreamStream), nil
	})

	resp := jsonRequest(t, handler, http.MethodPost, "/v1/responses", key, map[string]any{"model": "accounting/model", "input": "hi", "stream": true})
	if resp.Code != http.StatusOK || !strings.HasPrefix(resp.Header().Get("Content-Type"), "text/event-stream") {
		t.Fatalf("status = %d content type = %q body = %s", resp.Code, resp.Header().Get("Content-Type"), resp.Body.String())
	}
	if resp.Body.String() != upstreamStream {
		t.Fatalf("the stream was changed:\n%s", resp.Body.String())
	}
	if upstreamRequest["stream"] != true || upstreamRequest["model"] != "upstream-model" || accept != "text/event-stream" {
		t.Fatalf("unexpected upstream request: %#v accept=%q", upstreamRequest, accept)
	}
	stored, err := st.UsageForUser(context.Background(), user.ID)
	if err != nil {
		t.Fatalf("UsageForUser: %v", err)
	}
	if stored.Requests != 1 || stored.InputTokens != 120 || stored.OutputTokens != 30 {
		t.Fatalf("unexpected stored usage: %#v", stored)
	}
	if entry := onlyRequestLog(t, st); !entry.Streaming || entry.CacheReadTokens != 100 || entry.ReasoningTokens != 10 {
		t.Fatalf("unexpected request log entry: %#v", entry)
	}
}

func TestNativeResponsesStreamWithoutUsageIsEstimated(t *testing.T) {
	// The connection drops before response.completed.
	upstreamStream := responsesSSE(
		`{"type":"response.created","response":{"id":"resp_upstream_1","status":"in_progress"}}`,
		`{"type":"response.output_text.delta","item_id":"msg_1","delta":"A fairly long partial answer that was cut off before the end."}`,
	)
	recorder := httptest.NewRecorder()
	usage, err := relayResponsesStream(recorder, strings.NewReader(upstreamStream), 40, store.GuardrailPolicy{})
	if err != nil {
		t.Fatalf("relayResponsesStream: %v", err)
	}
	if usage.Input != 40 || usage.Output == 0 {
		t.Fatalf("usage = %#v; want the estimated input and some output", usage)
	}
	if recorder.Body.String() != upstreamStream {
		t.Fatalf("the stream was changed:\n%s", recorder.Body.String())
	}
}

func TestParseResponsesUsage(t *testing.T) {
	usage := parseResponsesUsage([]byte(`{"usage":{"input_tokens":10,"output_tokens":4,"input_tokens_details":{"cached_tokens":50},"output_tokens_details":{"reasoning_tokens":9}}}`))
	// Details are clamped to the totals, and a missing total is the sum.
	if usage.Input != 10 || usage.Output != 4 || usage.Total != 14 || usage.CacheRead != 10 || usage.Reasoning != 4 {
		t.Fatalf("usage = %#v", usage)
	}
	if got := parseResponsesUsage(nil); got != (tokenUsage{}) {
		t.Fatalf("usage of nothing = %#v", got)
	}
	if got := parseResponsesUsage([]byte(`not json`)); got != (tokenUsage{}) {
		t.Fatalf("usage of bad JSON = %#v", got)
	}
}

func TestTranslatedResponsesAreTheDefault(t *testing.T) {
	var upstreamPath string
	handler, _, _, key, _ := accountingGateway(t, "openai", func(r *http.Request) (*http.Response, error) {
		upstreamPath = r.URL.Path
		_, _ = io.Copy(io.Discard, r.Body)
		return upstreamResponse(r, "application/json", `{"id":"c1","choices":[{"index":0,"message":{"role":"assistant","content":"hi"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`), nil
	})
	if status, body, _ := postResponses(t, handler, key, map[string]any{"model": "accounting/model", "input": "hi"}); status != http.StatusOK {
		t.Fatalf("status = %d body = %s", status, body)
	}
	if upstreamPath != "/chat/completions" {
		t.Fatalf("upstream path = %q; a provider that is not set to native must be translated", upstreamPath)
	}
}

func TestProviderResponsesAPISetting(t *testing.T) {
	base := providerInput{ID: "p1", Name: "P1", Type: "openai", BaseURL: "https://api.example.com/v1", Enabled: true}
	for value, want := range map[string]string{"": "", "translate": "", "native": "native", " Native ": "native"} {
		input := base
		input.ResponsesAPI = value
		provider, _, err := normalizeProviderInput(input, false)
		if err != nil || provider.ResponsesAPI != want {
			t.Errorf("responses_api %q: got %q, %v; want %q", value, provider.ResponsesAPI, err, want)
		}
	}
	input := base
	input.ResponsesAPI = "sometimes"
	if _, _, err := normalizeProviderInput(input, false); err == nil {
		t.Error("an unknown responses_api value was accepted")
	}
	input = base
	input.Type = "anthropic"
	input.BaseURL = "https://api.anthropic.com"
	input.ResponsesAPI = "native"
	// Like other settings that apply to some provider types only, it is
	// cleared rather than refused on a type that cannot use it.
	if provider, _, err := normalizeProviderInput(input, false); err != nil || provider.ResponsesAPI != "" {
		t.Errorf("native on an Anthropic provider: got %q, %v; want it cleared", provider.ResponsesAPI, err)
	}
}

func TestGuardrailsLeaveOpaqueProviderValuesAlone(t *testing.T) {
	for _, key := range []string{"encrypted_content", "previous_response_id", "call_id", "item_id"} {
		if !guardrailSkipStringKey(key) {
			t.Errorf("%s would be scanned and could be rewritten", key)
		}
	}
	if guardrailSkipStringKey("text") {
		t.Error("text must be scanned")
	}
}

func TestConfigExportCarriesTheResponsesSetting(t *testing.T) {
	exported := exportProviders([]store.Provider{
		{ID: "native", Type: "openai", ResponsesAPI: "native"},
		{ID: "translated", Type: "openai"},
	})
	body, err := json.Marshal(exported)
	if err != nil {
		t.Fatal(err)
	}
	if exported[0].ResponsesAPI != "native" || strings.Count(string(body), "responses_api") != 1 {
		t.Fatalf("unexpected export: %s", body)
	}
}
