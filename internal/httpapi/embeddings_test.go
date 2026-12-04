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

const embeddingsResponse = `{"object":"list","model":"upstream-model",
	"data":[{"object":"embedding","index":0,"embedding":[0.1,0.2,0.3]}],
	"usage":{"prompt_tokens":8,"total_tokens":8}}`

func embeddingsRequest(input any) map[string]any {
	return map[string]any{"model": "accounting/model", "input": input}
}

func TestEmbeddingsRoutesToOpenAIProviderAndRecordsUsage(t *testing.T) {
	var upstreamPath, upstreamModel string
	handler, st, user, key, _ := accountingGateway(t, "openai", func(r *http.Request) (*http.Response, error) {
		upstreamPath = r.URL.Path
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("upstream decode: %v", err)
		}
		upstreamModel, _ = req["model"].(string)
		if req["input"] != "The quick brown fox" {
			t.Fatalf("upstream input = %#v", req["input"])
		}
		return upstreamResponse(r, "application/json", embeddingsResponse), nil
	})

	resp := jsonRequest(t, handler, http.MethodPost, "/v1/embeddings", key, embeddingsRequest("The quick brown fox"))

	if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), `"embedding":[0.1,0.2,0.3]`) {
		t.Fatalf("status = %d body = %s", resp.Code, resp.Body.String())
	}
	if upstreamPath != "/embeddings" || upstreamModel != "upstream-model" {
		t.Fatalf("upstream path = %q model = %q", upstreamPath, upstreamModel)
	}
	usage, err := st.UsageForUser(context.Background(), user.ID)
	if err != nil {
		t.Fatalf("UsageForUser: %v", err)
	}
	// 8 input tokens at $3 per million; embeddings have no output tokens.
	if usage.Requests != 1 || usage.InputTokens != 8 || usage.OutputTokens != 0 || usage.TotalTokens != 8 || usage.CostUSD != 0.000024 {
		t.Fatalf("unexpected stored usage: %#v", usage)
	}
	entry := onlyRequestLog(t, st)
	if entry.Endpoint != "/v1/embeddings" || entry.Streaming || entry.StatusCode != http.StatusOK {
		t.Fatalf("unexpected request log entry: %#v", entry)
	}
}

func TestEmbeddingsEstimatesTokensWhenProviderOmitsUsage(t *testing.T) {
	handler, st, user, key, _ := accountingGateway(t, "openai", func(r *http.Request) (*http.Response, error) {
		return upstreamResponse(r, "application/json", `{"object":"list","data":[{"object":"embedding","index":0,"embedding":[0.5]}]}`), nil
	})

	resp := jsonRequest(t, handler, http.MethodPost, "/v1/embeddings", key,
		embeddingsRequest([]string{"first passage to embed", "second passage to embed"}))
	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", resp.Code, resp.Body.String())
	}

	usage, err := st.UsageForUser(context.Background(), user.ID)
	if err != nil {
		t.Fatalf("UsageForUser: %v", err)
	}
	if usage.InputTokens < 4 || usage.OutputTokens != 0 || usage.CostUSD <= 0 {
		t.Fatalf("a response without usage must not be recorded as free: %#v", usage)
	}
}

func TestEmbeddingsRejectsUnsupportedProviderAndBadRequests(t *testing.T) {
	hits := 0
	handler, _, _, key, _ := accountingGateway(t, "anthropic", func(r *http.Request) (*http.Response, error) {
		hits++
		return nil, errors.New("the provider must not be called")
	})

	resp := jsonRequest(t, handler, http.MethodPost, "/v1/embeddings", key, embeddingsRequest("text"))
	if resp.Code != http.StatusBadRequest || !strings.Contains(resp.Body.String(), "not supported for models on this provider type") {
		t.Fatalf("anthropic route: status = %d body = %s", resp.Code, resp.Body.String())
	}
	resp = jsonRequest(t, handler, http.MethodPost, "/v1/embeddings", key, map[string]any{"model": "accounting/model"})
	if resp.Code != http.StatusBadRequest || !strings.Contains(resp.Body.String(), "input is required") {
		t.Fatalf("missing input: status = %d body = %s", resp.Code, resp.Body.String())
	}
	resp = jsonRequest(t, handler, http.MethodPost, "/v1/embeddings", key, map[string]any{"model": "no/such-route", "input": "text"})
	if resp.Code != http.StatusBadRequest {
		t.Fatalf("unknown model: status = %d", resp.Code)
	}
	resp = jsonRequest(t, handler, http.MethodPost, "/v1/embeddings", "", embeddingsRequest("text"))
	if resp.Code != http.StatusUnauthorized {
		t.Fatalf("missing key: status = %d", resp.Code)
	}
	if hits != 0 {
		t.Fatalf("rejected requests must not reach a provider; upstream hits = %d", hits)
	}
}

func TestEmbeddingsHonorRateLimitsAndGuardrails(t *testing.T) {
	var upstreamBody string
	handler, st, user, key, _ := accountingGateway(t, "openai", func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		upstreamBody = string(raw)
		return upstreamResponse(r, "application/json", embeddingsResponse), nil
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
	if err := st.CreateRateLimit(context.Background(), store.RateLimit{ID: "limit_embed", ScopeType: "user", ScopeValue: user.ID, RPMLimit: 1, IsActive: true}); err != nil {
		t.Fatalf("CreateRateLimit: %v", err)
	}

	first := jsonRequest(t, handler, http.MethodPost, "/v1/embeddings", key, embeddingsRequest("Contact jane.doe@example.com today"))
	if first.Code != http.StatusOK {
		t.Fatalf("first status = %d body = %s", first.Code, first.Body.String())
	}
	if strings.Contains(upstreamBody, "jane.doe@example.com") {
		t.Fatalf("the provider received unredacted input: %s", upstreamBody)
	}

	second := jsonRequest(t, handler, http.MethodPost, "/v1/embeddings", key, embeddingsRequest("another text"))
	if second.Code != http.StatusTooManyRequests {
		t.Fatalf("second status = %d, want the per-minute limit to apply to embeddings", second.Code)
	}
}

func TestEmbeddingsFallBackToAnotherRoute(t *testing.T) {
	var hosts []string
	handler, st, user, key, model := accountingGateway(t, "openai", func(r *http.Request) (*http.Response, error) {
		hosts = append(hosts, r.URL.Host)
		if r.URL.Host == "accounting.test" {
			return &http.Response{StatusCode: http.StatusServiceUnavailable, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"error":"overloaded"}`)), Request: r}, nil
		}
		return upstreamResponse(r, "application/json", embeddingsResponse), nil
	})
	ctx := context.Background()
	if err := st.CreateProvider(ctx, store.Provider{ID: "backup", Name: "Backup", Type: "openai", BaseURL: "http://backup.test", Enabled: true}); err != nil {
		t.Fatalf("CreateProvider: %v", err)
	}
	if err := st.CreateModel(ctx, store.Model{ID: "model_backup", ProviderID: "backup", ModelID: "backup-embed", Route: "backup/embed", InputCostPerMillion: 1, Enabled: true, HealthRoutingEnabled: true}); err != nil {
		t.Fatalf("CreateModel: %v", err)
	}
	model.FallbackRoutes = "backup/embed"
	if err := st.UpdateModel(ctx, model); err != nil {
		t.Fatalf("UpdateModel: %v", err)
	}

	resp := jsonRequest(t, handler, http.MethodPost, "/v1/embeddings", key, embeddingsRequest("text"))

	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", resp.Code, resp.Body.String())
	}
	if len(hosts) != 2 || hosts[0] != "accounting.test" || hosts[1] != "backup.test" {
		t.Fatalf("upstream hosts = %v, want the primary then the fallback", hosts)
	}
	usage, err := st.UsageForUser(ctx, user.ID)
	if err != nil {
		t.Fatalf("UsageForUser: %v", err)
	}
	if usage.Requests != 2 {
		t.Fatalf("both attempts should be recorded, got %d", usage.Requests)
	}
}

func TestOpenAIEmbeddingsEndpoint(t *testing.T) {
	plain := openAIEmbeddingsEndpoint(store.Provider{Type: "openai", BaseURL: "https://api.openai.com/v1/"}, "text-embedding-3-small")
	if plain != "https://api.openai.com/v1/embeddings" {
		t.Fatalf("openai endpoint = %q", plain)
	}
	azure := openAIEmbeddingsEndpoint(store.Provider{Type: "azure-openai", BaseURL: "https://res.openai.azure.com", AzureAPIVersion: "2024-10-21"}, "embed deploy")
	if azure != "https://res.openai.azure.com/openai/deployments/embed%20deploy/embeddings?api-version=2024-10-21" {
		t.Fatalf("azure endpoint = %q", azure)
	}
}

func TestEstimateEmbeddingsInputTokens(t *testing.T) {
	if got := estimateEmbeddingsInputTokens("one two three four"); got < 4 {
		t.Fatalf("string estimate = %d", got)
	}
	if got := estimateEmbeddingsInputTokens([]any{"alpha beta", "gamma delta"}); got < 4 {
		t.Fatalf("string list estimate = %d", got)
	}
	if got := estimateEmbeddingsInputTokens([]any{float64(1), float64(2), float64(3)}); got != 3 {
		t.Fatalf("token id list estimate = %d, want 3", got)
	}
	if got := estimateEmbeddingsInputTokens([]any{[]any{float64(1), float64(2)}, []any{float64(3)}}); got != 3 {
		t.Fatalf("token id lists estimate = %d, want 3", got)
	}
	if got := estimateEmbeddingsInputTokens(nil); got != 0 {
		t.Fatalf("nil estimate = %d", got)
	}
}
