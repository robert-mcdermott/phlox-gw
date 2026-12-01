package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime/types"
	"github.com/robert-mcdermott/phlox-gw/internal/auth"
	"github.com/robert-mcdermott/phlox-gw/internal/config"
	"github.com/robert-mcdermott/phlox-gw/internal/store"
)

func TestParseAnthropicUsageCountsCachedInput(t *testing.T) {
	usage := parseAnthropicUsage([]byte(`{"usage":{"input_tokens":12,"cache_creation_input_tokens":300,"cache_read_input_tokens":5000,"output_tokens":40}}`))

	want := tokenUsage{Input: 5312, Output: 40, Total: 5352, CacheRead: 5000, CacheWrite: 300}
	if usage != want {
		t.Fatalf("usage = %#v, want %#v", usage, want)
	}
	if usage.uncachedInput() != 12 {
		t.Fatalf("uncached input = %d, want 12", usage.uncachedInput())
	}
}

func TestParseOpenAIUsageReadsCachedAndReasoningDetails(t *testing.T) {
	usage := parseOpenAIUsage([]byte(`{"usage":{"prompt_tokens":2000,"completion_tokens":300,"total_tokens":2300,
		"prompt_tokens_details":{"cached_tokens":1500},"completion_tokens_details":{"reasoning_tokens":120}}}`))

	want := tokenUsage{Input: 2000, Output: 300, Total: 2300, CacheRead: 1500, Reasoning: 120}
	if usage != want {
		t.Fatalf("usage = %#v, want %#v", usage, want)
	}
	if usage.uncachedInput() != 500 {
		t.Fatalf("uncached input = %d, want 500", usage.uncachedInput())
	}
}

func TestParseOpenAIUsageClampsDetailsToTotals(t *testing.T) {
	usage := parseOpenAIUsage([]byte(`{"usage":{"prompt_tokens":100,"completion_tokens":10,
		"prompt_tokens_details":{"cached_tokens":900,"cache_write_tokens":50},"completion_tokens_details":{"reasoning_tokens":77}}}`))

	if usage.CacheRead != 100 || usage.CacheWrite != 0 || usage.Reasoning != 10 {
		t.Fatalf("details were not clamped to the reported totals: %#v", usage)
	}
}

func TestAnthropicStreamUsageMergesCacheFields(t *testing.T) {
	lines := []string{
		`data: {"type":"message_start","message":{"usage":{"input_tokens":3,"cache_creation_input_tokens":200,"cache_read_input_tokens":5000,"output_tokens":1}}}`,
		`data: {"type":"content_block_delta","delta":{"type":"text_delta","text":"hi"}}`,
		`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":40}}`,
	}
	var usage tokenUsage
	for _, line := range lines {
		usage = mergeAnthropicUsage(usage, usageFromAnthropicSSELine([]byte(line)))
	}

	want := tokenUsage{Input: 5203, Output: 40, Total: 5243, CacheRead: 5000, CacheWrite: 200}
	if usage != want {
		t.Fatalf("usage = %#v, want %#v", usage, want)
	}
}

func TestAnthropicStreamUsageAcceptsRepeatedInputInDelta(t *testing.T) {
	lines := []string{
		`data: {"type":"message_start","message":{"usage":{"input_tokens":3,"cache_read_input_tokens":5000,"output_tokens":1}}}`,
		`data: {"type":"message_delta","usage":{"input_tokens":3,"cache_creation_input_tokens":0,"cache_read_input_tokens":5000,"output_tokens":25}}`,
	}
	var usage tokenUsage
	for _, line := range lines {
		usage = mergeAnthropicUsage(usage, usageFromAnthropicSSELine([]byte(line)))
	}

	want := tokenUsage{Input: 5003, Output: 25, Total: 5028, CacheRead: 5000}
	if usage != want {
		t.Fatalf("usage = %#v, want %#v", usage, want)
	}
}

func TestUsageBodiesRoundTripCacheBreakdown(t *testing.T) {
	usage := tokenUsage{Input: 5203, Output: 40, Total: 5243, CacheRead: 5000, CacheWrite: 200}

	if got := parseAnthropicUsage(anthropicUsageBody(usage, 10)); got != usage {
		t.Fatalf("anthropic round trip = %#v, want %#v", got, usage)
	}
	withReasoning := usage
	withReasoning.Reasoning = 15
	if got := parseOpenAIUsage(openAIUsageBody(withReasoning, 10)); got != withReasoning {
		t.Fatalf("openai round trip = %#v, want %#v", got, withReasoning)
	}
}

func TestBedrockTokenUsageCountsCachedInput(t *testing.T) {
	usage := bedrockTokenUsage(&types.TokenUsage{
		InputTokens:           aws.Int32(10),
		OutputTokens:          aws.Int32(20),
		TotalTokens:           aws.Int32(30),
		CacheReadInputTokens:  aws.Int32(4000),
		CacheWriteInputTokens: aws.Int32(100),
	})

	want := tokenUsage{Input: 4110, Output: 20, Total: 4130, CacheRead: 4000, CacheWrite: 100}
	if usage != want {
		t.Fatalf("usage = %#v, want %#v", usage, want)
	}
}

// accountingGateway builds a gateway with one user, key, provider, and priced
// model ($3 input, $15 output per million) in front of the given upstream.
func accountingGateway(t *testing.T, providerType string, upstream roundTripFunc) (http.Handler, *store.Store, store.User, string, store.Model) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	user := store.User{ID: "user_accounting", Username: "accounting-user", Department: "AI", Role: "user", PasswordHash: "unused", AuthProvider: "local", IsActive: true}
	if err := st.CreateUser(ctx, user); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	plain, prefix, keyHash, err := auth.NewAPIKey()
	if err != nil {
		t.Fatalf("NewAPIKey: %v", err)
	}
	if err := st.CreateAPIKey(ctx, store.APIKey{ID: "key_accounting", UserID: user.ID, Name: "Accounting key", Prefix: prefix, KeyHash: keyHash}); err != nil {
		t.Fatalf("CreateAPIKey: %v", err)
	}
	provider := store.Provider{ID: "accounting", Name: "Accounting", Type: providerType, BaseURL: "http://accounting.test", Enabled: true}
	if err := st.CreateProvider(ctx, provider); err != nil {
		t.Fatalf("CreateProvider: %v", err)
	}
	model := store.Model{
		ID: "model_accounting", ProviderID: provider.ID, ModelID: "upstream-model", Route: "accounting/model", DisplayName: "Accounting",
		InputCostPerMillion: 3, OutputCostPerMillion: 15, SupportsStreaming: true, Enabled: true,
	}
	if err := st.CreateModel(ctx, model); err != nil {
		t.Fatalf("CreateModel: %v", err)
	}
	handler, err := New(Options{
		Config: config.Config{SessionSecret: "test-secret"},
		Store:  st,
		Frontend: fstest.MapFS{
			"frontend/dist/index.html": &fstest.MapFile{Data: []byte("<html></html>")},
		},
		HTTPClient: &http.Client{Transport: upstream},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return handler, st, user, plain, model
}

func upstreamResponse(r *http.Request, contentType, body string) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{contentType}},
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    r,
	}
}

func onlyRequestLog(t *testing.T, st *store.Store) store.RequestLogRecord {
	t.Helper()
	result, err := st.SearchRequestLogs(context.Background(), store.RequestLogQuery{})
	if err != nil {
		t.Fatalf("SearchRequestLogs: %v", err)
	}
	if len(result.Items) != 1 {
		t.Fatalf("request log entries = %d, want 1", len(result.Items))
	}
	return result.Items[0]
}

func TestAnthropicStreamBillsCachedTokensAtCacheRates(t *testing.T) {
	handler, st, user, key, model := accountingGateway(t, "anthropic", func(r *http.Request) (*http.Response, error) {
		return upstreamResponse(r, "text/event-stream", strings.Join([]string{
			"event: message_start\n",
			`data: {"type":"message_start","message":{"id":"msg_1","usage":{"input_tokens":1000,"cache_creation_input_tokens":1000,"cache_read_input_tokens":8000,"output_tokens":1}}}` + "\n\n",
			"event: content_block_delta\n",
			`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hello"}}` + "\n\n",
			"event: message_delta\n",
			`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":500}}` + "\n\n",
			"event: message_stop\n",
			`data: {"type":"message_stop"}` + "\n\n",
		}, "")), nil
	})

	resp := jsonRequest(t, handler, http.MethodPost, "/anthropic/v1/messages", key, map[string]any{
		"model": model.Route, "stream": true, "max_tokens": 32,
		"messages": []map[string]string{{"role": "user", "content": "Hello"}},
	})
	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", resp.Code, resp.Body.String())
	}

	usage, err := st.UsageForUser(context.Background(), user.ID)
	if err != nil {
		t.Fatalf("UsageForUser: %v", err)
	}
	// 1,000 uncached at $3, 8,000 cache reads at $0.30, 1,000 cache writes
	// at $3.75, and 500 output at $15 per million.
	if usage.InputTokens != 10000 || usage.OutputTokens != 500 || usage.TotalTokens != 10500 || usage.CostUSD != 0.01665 {
		t.Fatalf("unexpected stored usage: %#v", usage)
	}
	entry := onlyRequestLog(t, st)
	if entry.InputTokens != 10000 || entry.CacheReadTokens != 8000 || entry.CacheWriteTokens != 1000 || entry.CostUSD != 0.01665 {
		t.Fatalf("unexpected request log entry: %#v", entry)
	}
}

func TestAnthropicNonStreamingBillsCachedTokensAtConfiguredRates(t *testing.T) {
	handler, st, user, key, model := accountingGateway(t, "anthropic", func(r *http.Request) (*http.Response, error) {
		return upstreamResponse(r, "application/json", `{"id":"msg_1","type":"message","role":"assistant","model":"upstream-model",
			"content":[{"type":"text","text":"hi"}],"stop_reason":"end_turn",
			"usage":{"input_tokens":1000,"cache_creation_input_tokens":1000,"cache_read_input_tokens":8000,"output_tokens":500}}`), nil
	})
	read, write := 0.5, 4.0
	model.CacheReadCostPerMillion, model.CacheWriteCostPerMillion = &read, &write
	if err := st.UpdateModel(context.Background(), model); err != nil {
		t.Fatalf("UpdateModel: %v", err)
	}

	resp := jsonRequest(t, handler, http.MethodPost, "/anthropic/v1/messages", key, map[string]any{
		"model": model.Route, "max_tokens": 32,
		"messages": []map[string]string{{"role": "user", "content": "Hello"}},
	})
	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", resp.Code, resp.Body.String())
	}
	// The client still sees the provider's own usage report.
	if !strings.Contains(resp.Body.String(), `"cache_read_input_tokens":8000`) {
		t.Fatalf("pass-through response lost cache usage: %s", resp.Body.String())
	}

	usage, err := st.UsageForUser(context.Background(), user.ID)
	if err != nil {
		t.Fatalf("UsageForUser: %v", err)
	}
	// 1,000*3 + 8,000*0.5 + 1,000*4 + 500*15 = 18,500 per million.
	if usage.InputTokens != 10000 || usage.CostUSD != 0.0185 {
		t.Fatalf("unexpected stored usage: %#v", usage)
	}
}

func TestOpenAIRouteRecordsCachedAndReasoningTokens(t *testing.T) {
	handler, st, user, key, model := accountingGateway(t, "openai", func(r *http.Request) (*http.Response, error) {
		return upstreamResponse(r, "application/json", `{"id":"chatcmpl_1","object":"chat.completion","model":"upstream-model",
			"choices":[{"index":0,"message":{"role":"assistant","content":"hi"},"finish_reason":"stop"}],
			"usage":{"prompt_tokens":10000,"completion_tokens":500,"total_tokens":10500,
				"prompt_tokens_details":{"cached_tokens":8000},"completion_tokens_details":{"reasoning_tokens":200}}}`), nil
	})
	read := 0.3
	model.CacheReadCostPerMillion = &read
	if err := st.UpdateModel(context.Background(), model); err != nil {
		t.Fatalf("UpdateModel: %v", err)
	}

	resp := jsonRequest(t, handler, http.MethodPost, "/v1/chat/completions", key, map[string]any{
		"model":    model.Route,
		"messages": []map[string]string{{"role": "user", "content": "Hello"}},
	})
	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", resp.Code, resp.Body.String())
	}

	usage, err := st.UsageForUser(context.Background(), user.ID)
	if err != nil {
		t.Fatalf("UsageForUser: %v", err)
	}
	// 2,000 uncached at $3, 8,000 cached at $0.30, 500 output at $15.
	if usage.InputTokens != 10000 || usage.OutputTokens != 500 || usage.CostUSD != 0.0159 {
		t.Fatalf("unexpected stored usage: %#v", usage)
	}
	entry := onlyRequestLog(t, st)
	if entry.CacheReadTokens != 8000 || entry.CacheWriteTokens != 0 || entry.ReasoningTokens != 200 {
		t.Fatalf("unexpected request log entry: %#v", entry)
	}
}

func TestOpenAIClientOnAnthropicRouteSeesCachedTokensInOpenAIShape(t *testing.T) {
	handler, st, user, key, model := accountingGateway(t, "anthropic", func(r *http.Request) (*http.Response, error) {
		return upstreamResponse(r, "application/json", `{"id":"msg_1","type":"message","role":"assistant","model":"upstream-model",
			"content":[{"type":"text","text":"hi"}],"stop_reason":"end_turn",
			"usage":{"input_tokens":1000,"cache_creation_input_tokens":1000,"cache_read_input_tokens":8000,"output_tokens":500}}`), nil
	})

	resp := jsonRequest(t, handler, http.MethodPost, "/v1/chat/completions", key, map[string]any{
		"model":    model.Route,
		"messages": []map[string]string{{"role": "user", "content": "Hello"}},
	})
	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", resp.Code, resp.Body.String())
	}
	var body struct {
		Usage struct {
			PromptTokens        int `json:"prompt_tokens"`
			CompletionTokens    int `json:"completion_tokens"`
			TotalTokens         int `json:"total_tokens"`
			PromptTokensDetails struct {
				CachedTokens int `json:"cached_tokens"`
			} `json:"prompt_tokens_details"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	// OpenAI clients expect prompt_tokens to include cached tokens.
	if body.Usage.PromptTokens != 10000 || body.Usage.CompletionTokens != 500 || body.Usage.TotalTokens != 10500 || body.Usage.PromptTokensDetails.CachedTokens != 8000 {
		t.Fatalf("unexpected translated usage: %s", resp.Body.String())
	}

	usage, err := st.UsageForUser(context.Background(), user.ID)
	if err != nil {
		t.Fatalf("UsageForUser: %v", err)
	}
	if usage.InputTokens != 10000 || usage.CostUSD != 0.01665 {
		t.Fatalf("unexpected stored usage: %#v", usage)
	}
}

func TestAnthropicClientOnOpenAIRouteSeesCachedTokensInAnthropicShape(t *testing.T) {
	handler, st, user, key, model := accountingGateway(t, "openai", func(r *http.Request) (*http.Response, error) {
		return upstreamResponse(r, "application/json", `{"id":"chatcmpl_1","object":"chat.completion","model":"upstream-model",
			"choices":[{"index":0,"message":{"role":"assistant","content":"hi"},"finish_reason":"stop"}],
			"usage":{"prompt_tokens":10000,"completion_tokens":500,"total_tokens":10500,"prompt_tokens_details":{"cached_tokens":8000}}}`), nil
	})

	resp := jsonRequest(t, handler, http.MethodPost, "/anthropic/v1/messages", key, map[string]any{
		"model": model.Route, "max_tokens": 32,
		"messages": []map[string]string{{"role": "user", "content": "Hello"}},
	})
	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", resp.Code, resp.Body.String())
	}
	var body struct {
		Usage anthropicUsageFields `json:"usage"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	// Anthropic clients expect input_tokens to exclude cached tokens.
	if body.Usage.InputTokens != 2000 || body.Usage.CacheReadInputTokens != 8000 || body.Usage.OutputTokens != 500 {
		t.Fatalf("unexpected translated usage: %s", resp.Body.String())
	}

	usage, err := st.UsageForUser(context.Background(), user.ID)
	if err != nil {
		t.Fatalf("UsageForUser: %v", err)
	}
	// No cache price is set and this is not a Claude route, so cached tokens
	// are charged the input price: 10,000*3 + 500*15 = 37,500 per million.
	if usage.InputTokens != 10000 || usage.CostUSD != 0.0375 {
		t.Fatalf("unexpected stored usage: %#v", usage)
	}
}
