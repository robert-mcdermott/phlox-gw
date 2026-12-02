package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/robert-mcdermott/phlox-gw/internal/auth"
	"github.com/robert-mcdermott/phlox-gw/internal/config"
	"github.com/robert-mcdermott/phlox-gw/internal/store"
)

const vertexTestTokenURL = "https://oauth.test/token"

var (
	vertexTestKeyOnce sync.Once
	vertexTestKeyPEM  string
)

// vertexTestServiceAccount returns a service-account key file whose token
// endpoint is vertexTestTokenURL, so tests can answer the token exchange.
func vertexTestServiceAccount(t *testing.T) string {
	t.Helper()
	vertexTestKeyOnce.Do(func() {
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatalf("GenerateKey: %v", err)
		}
		der, err := x509.MarshalPKCS8PrivateKey(key)
		if err != nil {
			t.Fatalf("MarshalPKCS8PrivateKey: %v", err)
		}
		vertexTestKeyPEM = string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	})
	body, err := json.Marshal(map[string]string{
		"type":           "service_account",
		"project_id":     "key-project",
		"private_key_id": "key-1",
		"private_key":    vertexTestKeyPEM,
		"client_email":   "gateway@key-project.iam.gserviceaccount.com",
		"token_uri":      vertexTestTokenURL,
	})
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	return string(body)
}

// vertexUpstream records what the gateway sent to Google: token exchanges and
// model calls.
type vertexUpstream struct {
	mu          sync.Mutex
	tokenHits   int
	tokenStatus int
	requests    []vertexUpstreamRequest
	respond     func(r *http.Request, body map[string]any) *http.Response
}

type vertexUpstreamRequest struct {
	URL    string
	Header http.Header
	Body   map[string]any
}

func (u *vertexUpstream) roundTrip(r *http.Request) (*http.Response, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if r.URL.String() == vertexTestTokenURL {
		u.tokenHits++
		raw, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(raw), "grant_type=urn%3Aietf%3Aparams%3Aoauth%3Agrant-type%3Ajwt-bearer") {
			return upstreamStatus(r, http.StatusBadRequest, "application/json", `{"error":"unsupported_grant_type"}`), nil
		}
		if u.tokenStatus != 0 && u.tokenStatus != http.StatusOK {
			return upstreamStatus(r, u.tokenStatus, "application/json", `{"error":"invalid_grant","error_description":"Invalid JWT Signature."}`), nil
		}
		return upstreamResponse(r, "application/json", `{"access_token":"vertex-token-1","token_type":"Bearer","expires_in":3600}`), nil
	}
	var body map[string]any
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	u.requests = append(u.requests, vertexUpstreamRequest{URL: r.URL.String(), Header: r.Header.Clone(), Body: body})
	return u.respond(r, body), nil
}

func (u *vertexUpstream) only(t *testing.T) vertexUpstreamRequest {
	t.Helper()
	u.mu.Lock()
	defer u.mu.Unlock()
	if len(u.requests) != 1 {
		t.Fatalf("upstream requests = %d, want 1", len(u.requests))
	}
	return u.requests[0]
}

func upstreamStatus(r *http.Request, status int, contentType, body string) *http.Response {
	resp := upstreamResponse(r, contentType, body)
	resp.StatusCode = status
	return resp
}

// vertexGateway builds a gateway with one Vertex AI provider and model.
func vertexGateway(t *testing.T, provider store.Provider, upstreamModel string, upstream *vertexUpstream) (http.Handler, *store.Store, string) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	user := store.User{ID: "user_vertex", Username: "vertex-user", Department: "AI", Role: "user", PasswordHash: "unused", AuthProvider: "local", IsActive: true}
	if err := st.CreateUser(ctx, user); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	plain, prefix, keyHash, err := auth.NewAPIKey()
	if err != nil {
		t.Fatalf("NewAPIKey: %v", err)
	}
	if err := st.CreateAPIKey(ctx, store.APIKey{ID: "key_vertex", UserID: user.ID, Name: "Vertex key", Prefix: prefix, KeyHash: keyHash}); err != nil {
		t.Fatalf("CreateAPIKey: %v", err)
	}
	provider.ID = "vertex-test"
	provider.Name = "Vertex test"
	provider.Enabled = true
	if err := st.CreateProvider(ctx, provider); err != nil {
		t.Fatalf("CreateProvider: %v", err)
	}
	model := store.Model{
		ID: "model_vertex", ProviderID: provider.ID, ModelID: upstreamModel, Route: "vertex/model", DisplayName: "Vertex model",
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
		HTTPClient: &http.Client{Transport: roundTripFunc(upstream.roundTrip)},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return handler, st, plain
}

func vertexProvider(t *testing.T, providerType, location string) store.Provider {
	return store.Provider{
		Type: providerType, GCPProject: "my-project", GCPLocation: location,
		GCPAuthMethod: vertexAuthServiceAccount, GCPCredentialsJSON: vertexTestServiceAccount(t),
	}
}

const vertexChatCompletion = `{"id":"chatcmpl-1","object":"chat.completion","model":"google/gemini-3.5-flash",
	"choices":[{"index":0,"message":{"role":"assistant","content":"Hello from Gemini"},"finish_reason":"stop"}],
	"usage":{"prompt_tokens":11,"completion_tokens":4,"total_tokens":15}}`

const vertexClaudeMessage = `{"id":"msg_1","type":"message","role":"assistant","model":"claude-sonnet-5-5",
	"content":[{"type":"text","text":"Hello from Claude"}],"stop_reason":"end_turn",
	"usage":{"input_tokens":12,"output_tokens":5}}`

var vertexClaudeStream = strings.Join([]string{
	"event: message_start\n",
	`data: {"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"claude-sonnet-5-5","content":[],"usage":{"input_tokens":12,"output_tokens":1}}}` + "\n\n",
	"event: content_block_start\n",
	`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}` + "\n\n",
	"event: content_block_delta\n",
	`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hello from Claude"}}` + "\n\n",
	"event: content_block_stop\n",
	`data: {"type":"content_block_stop","index":0}` + "\n\n",
	"event: message_delta\n",
	`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":5}}` + "\n\n",
	"event: message_stop\n",
	`data: {"type":"message_stop"}` + "\n\n",
}, "")

func TestVertexHostByLocation(t *testing.T) {
	for location, want := range map[string]string{
		"global":      "aiplatform.googleapis.com",
		"us":          "aiplatform.us.rep.googleapis.com",
		"eu":          "aiplatform.eu.rep.googleapis.com",
		"us-east5":    "us-east5-aiplatform.googleapis.com",
		"europe-west": "europe-west-aiplatform.googleapis.com",
	} {
		if got := vertexHost(location); got != want {
			t.Errorf("vertexHost(%q) = %q, want %q", location, got, want)
		}
	}
}

func TestVertexGeminiChatUsesOpenAIEndpointWithAccessToken(t *testing.T) {
	upstream := &vertexUpstream{respond: func(r *http.Request, _ map[string]any) *http.Response {
		return upstreamResponse(r, "application/json", vertexChatCompletion)
	}}
	handler, st, key := vertexGateway(t, vertexProvider(t, "vertex", "global"), "gemini-3.5-flash", upstream)

	request := map[string]any{"model": "vertex/model", "messages": []map[string]string{{"role": "user", "content": "Hello"}}}
	resp := jsonRequest(t, handler, http.MethodPost, "/v1/chat/completions", key, request)
	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", resp.Code, resp.Body.String())
	}
	if !strings.Contains(resp.Body.String(), "Hello from Gemini") {
		t.Fatalf("body = %s", resp.Body.String())
	}

	sent := upstream.only(t)
	if want := "https://aiplatform.googleapis.com/v1/projects/my-project/locations/global/endpoints/openapi/chat/completions"; sent.URL != want {
		t.Fatalf("upstream URL = %q, want %q", sent.URL, want)
	}
	if got := sent.Header.Get("Authorization"); got != "Bearer vertex-token-1" {
		t.Fatalf("Authorization = %q", got)
	}
	if sent.Body["model"] != "google/gemini-3.5-flash" {
		t.Fatalf("upstream model = %v, want the google publisher prefix added", sent.Body["model"])
	}
	entry := onlyRequestLog(t, st)
	if entry.InputTokens != 11 || entry.OutputTokens != 4 {
		t.Fatalf("recorded usage = %d in, %d out", entry.InputTokens, entry.OutputTokens)
	}

	// A second request reuses the cached access token.
	if again := jsonRequest(t, handler, http.MethodPost, "/v1/chat/completions", key, request); again.Code != http.StatusOK {
		t.Fatalf("second status = %d body = %s", again.Code, again.Body.String())
	}
	if upstream.tokenHits != 1 {
		t.Fatalf("token exchanges = %d, want 1 for two requests", upstream.tokenHits)
	}
}

func TestVertexGeminiKeepsExplicitPublisherAndAsksForStreamUsage(t *testing.T) {
	upstream := &vertexUpstream{respond: func(r *http.Request, _ map[string]any) *http.Response {
		return upstreamResponse(r, "text/event-stream", strings.Join([]string{
			`data: {"id":"c1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","content":"Hi"}}]}` + "\n\n",
			`data: {"id":"c1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":9,"completion_tokens":2,"total_tokens":11}}` + "\n\n",
			"data: [DONE]\n\n",
		}, ""))
	}}
	handler, st, key := vertexGateway(t, vertexProvider(t, "vertex", "us-central1"), "meta/llama-4-maas", upstream)

	resp := jsonRequest(t, handler, http.MethodPost, "/v1/chat/completions", key, map[string]any{
		"model": "vertex/model", "stream": true, "messages": []map[string]string{{"role": "user", "content": "Hello"}},
	})
	if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), `"content":"Hi"`) {
		t.Fatalf("status = %d body = %s", resp.Code, resp.Body.String())
	}
	sent := upstream.only(t)
	if want := "https://us-central1-aiplatform.googleapis.com/v1/projects/my-project/locations/us-central1/endpoints/openapi/chat/completions"; sent.URL != want {
		t.Fatalf("upstream URL = %q, want %q", sent.URL, want)
	}
	if sent.Body["model"] != "meta/llama-4-maas" {
		t.Fatalf("upstream model = %v, want it unchanged", sent.Body["model"])
	}
	options, _ := sent.Body["stream_options"].(map[string]any)
	if options["include_usage"] != true {
		t.Fatalf("stream_options = %v, want include_usage", sent.Body["stream_options"])
	}
	if entry := onlyRequestLog(t, st); entry.InputTokens != 9 || entry.OutputTokens != 2 {
		t.Fatalf("recorded usage = %d in, %d out", entry.InputTokens, entry.OutputTokens)
	}
}

func TestVertexClaudeMessagesUseRawPredict(t *testing.T) {
	upstream := &vertexUpstream{respond: func(r *http.Request, _ map[string]any) *http.Response {
		return upstreamResponse(r, "application/json", vertexClaudeMessage)
	}}
	handler, st, key := vertexGateway(t, vertexProvider(t, "vertex-anthropic", "us-east5"), "claude-sonnet-5-5", upstream)

	resp := jsonRequestWithHeaders(t, handler, http.MethodPost, "/anthropic/v1/messages", map[string]string{
		"x-api-key":         key,
		"anthropic-version": "2023-06-01",
		"anthropic-beta":    "interleaved-thinking-2025-05-14,files-api-2025-04-14",
	}, map[string]any{
		"model": "vertex/model", "max_tokens": 64, "messages": []map[string]string{{"role": "user", "content": "Hello"}},
	})
	if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), "Hello from Claude") {
		t.Fatalf("status = %d body = %s", resp.Code, resp.Body.String())
	}

	sent := upstream.only(t)
	if want := "https://us-east5-aiplatform.googleapis.com/v1/projects/my-project/locations/us-east5/publishers/anthropic/models/claude-sonnet-5-5:rawPredict"; sent.URL != want {
		t.Fatalf("upstream URL = %q, want %q", sent.URL, want)
	}
	if _, present := sent.Body["model"]; present {
		t.Fatalf("upstream body names the model; Vertex AI takes it from the URL: %v", sent.Body)
	}
	if sent.Body["anthropic_version"] != vertexAnthropicVersion {
		t.Fatalf("anthropic_version = %v", sent.Body["anthropic_version"])
	}
	if got := sent.Header.Get("Authorization"); got != "Bearer vertex-token-1" {
		t.Fatalf("Authorization = %q", got)
	}
	if sent.Header.Get("anthropic-version") != "" || sent.Header.Get("x-api-key") != "" {
		t.Fatalf("upstream got first-party Anthropic headers: %v", sent.Header)
	}
	if got := sent.Header.Get("anthropic-beta"); got != "interleaved-thinking-2025-05-14" {
		t.Fatalf("anthropic-beta = %q, want only the beta Vertex AI supports", got)
	}
	if entry := onlyRequestLog(t, st); entry.InputTokens != 12 || entry.OutputTokens != 5 {
		t.Fatalf("recorded usage = %d in, %d out", entry.InputTokens, entry.OutputTokens)
	}
}

func TestVertexClaudeStreamUsesStreamRawPredict(t *testing.T) {
	upstream := &vertexUpstream{respond: func(r *http.Request, _ map[string]any) *http.Response {
		return upstreamResponse(r, "text/event-stream", vertexClaudeStream)
	}}
	handler, st, key := vertexGateway(t, vertexProvider(t, "vertex-anthropic", "global"), "claude-sonnet-5-5", upstream)

	resp := jsonRequestWithHeaders(t, handler, http.MethodPost, "/anthropic/v1/messages", map[string]string{"x-api-key": key}, map[string]any{
		"model": "vertex/model", "max_tokens": 64, "stream": true, "messages": []map[string]string{{"role": "user", "content": "Hello"}},
	})
	if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), "Hello from Claude") {
		t.Fatalf("status = %d body = %s", resp.Code, resp.Body.String())
	}
	sent := upstream.only(t)
	if want := "https://aiplatform.googleapis.com/v1/projects/my-project/locations/global/publishers/anthropic/models/claude-sonnet-5-5:streamRawPredict"; sent.URL != want {
		t.Fatalf("upstream URL = %q, want %q", sent.URL, want)
	}
	if sent.Body["stream"] != true || sent.Body["anthropic_version"] != vertexAnthropicVersion {
		t.Fatalf("upstream body = %v", sent.Body)
	}
	if _, present := sent.Body["model"]; present {
		t.Fatalf("upstream body names the model: %v", sent.Body)
	}
	if entry := onlyRequestLog(t, st); entry.InputTokens != 12 || entry.OutputTokens != 5 {
		t.Fatalf("recorded usage = %d in, %d out", entry.InputTokens, entry.OutputTokens)
	}
}

func TestOpenAIClientReachesVertexClaude(t *testing.T) {
	upstream := &vertexUpstream{respond: func(r *http.Request, body map[string]any) *http.Response {
		if body["stream"] == true {
			return upstreamResponse(r, "text/event-stream", vertexClaudeStream)
		}
		return upstreamResponse(r, "application/json", vertexClaudeMessage)
	}}
	handler, _, key := vertexGateway(t, vertexProvider(t, "vertex-anthropic", "eu"), "claude-sonnet-5-5", upstream)

	for _, stream := range []bool{false, true} {
		resp := jsonRequest(t, handler, http.MethodPost, "/v1/chat/completions", key, map[string]any{
			"model": "vertex/model", "stream": stream, "messages": []map[string]string{{"role": "user", "content": "Hello"}},
		})
		if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), "Hello from Claude") {
			t.Fatalf("stream=%v status = %d body = %s", stream, resp.Code, resp.Body.String())
		}
	}
	upstream.mu.Lock()
	defer upstream.mu.Unlock()
	if len(upstream.requests) != 2 {
		t.Fatalf("upstream requests = %d", len(upstream.requests))
	}
	prefix := "https://aiplatform.eu.rep.googleapis.com/v1/projects/my-project/locations/eu/publishers/anthropic/models/claude-sonnet-5-5:"
	if upstream.requests[0].URL != prefix+"rawPredict" || upstream.requests[1].URL != prefix+"streamRawPredict" {
		t.Fatalf("upstream URLs = %q, %q", upstream.requests[0].URL, upstream.requests[1].URL)
	}
	for _, sent := range upstream.requests {
		if _, present := sent.Body["model"]; present || sent.Body["anthropic_version"] != vertexAnthropicVersion {
			t.Fatalf("translated body is not in Vertex AI form: %v", sent.Body)
		}
	}
}

func TestVertexBaseURLOverridesHost(t *testing.T) {
	upstream := &vertexUpstream{respond: func(r *http.Request, _ map[string]any) *http.Response {
		return upstreamResponse(r, "application/json", vertexClaudeMessage)
	}}
	provider := vertexProvider(t, "vertex-anthropic", "us-east5")
	provider.BaseURL = "https://vertex.internal.example"
	handler, _, key := vertexGateway(t, provider, "claude-sonnet-5-5", upstream)

	resp := jsonRequestWithHeaders(t, handler, http.MethodPost, "/anthropic/v1/messages", map[string]string{"x-api-key": key}, map[string]any{
		"model": "vertex/model", "max_tokens": 64, "messages": []map[string]string{{"role": "user", "content": "Hello"}},
	})
	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", resp.Code, resp.Body.String())
	}
	if want := "https://vertex.internal.example/v1/projects/my-project/locations/us-east5/publishers/anthropic/models/claude-sonnet-5-5:rawPredict"; upstream.only(t).URL != want {
		t.Fatalf("upstream URL = %q, want %q", upstream.only(t).URL, want)
	}
}

func TestVertexCountTokens(t *testing.T) {
	respond := func(r *http.Request, _ map[string]any) *http.Response {
		return upstreamResponse(r, "application/json", `{"input_tokens":77}`)
	}
	upstream := &vertexUpstream{respond: func(r *http.Request, body map[string]any) *http.Response { return respond(r, body) }}
	handler, _, key := vertexGateway(t, vertexProvider(t, "vertex-anthropic", "global"), "claude-sonnet-5-5", upstream)
	request := map[string]any{"model": "vertex/model", "messages": []map[string]string{{"role": "user", "content": "Count these tokens please."}}}

	status, source, body := countTokens(t, handler, key, request)
	if status != http.StatusOK || source != "provider" || body["input_tokens"] != float64(77) {
		t.Fatalf("status=%d source=%q body=%v", status, source, body)
	}
	sent := upstream.only(t)
	if want := "https://aiplatform.googleapis.com/v1/projects/my-project/locations/global/publishers/anthropic/models/count-tokens:rawPredict"; sent.URL != want {
		t.Fatalf("upstream URL = %q, want %q", sent.URL, want)
	}
	if sent.Body["model"] != "claude-sonnet-5-5" {
		t.Fatalf("count-tokens body model = %v; Vertex AI takes it from the body here", sent.Body["model"])
	}

	// A location that cannot count tokens answers in Google's error format;
	// the client gets an estimate instead of an error it cannot parse.
	respond = func(r *http.Request, _ map[string]any) *http.Response {
		return upstreamStatus(r, http.StatusBadRequest, "application/json", `{"error":{"code":400,"message":"count-tokens is not supported in this location","status":"FAILED_PRECONDITION"}}`)
	}
	status, source, body = countTokens(t, handler, key, request)
	if status != http.StatusOK || source != "estimated" {
		t.Fatalf("fallback status=%d source=%q body=%v", status, source, body)
	}
	if count, _ := body["input_tokens"].(float64); count < 1 {
		t.Fatalf("estimate = %v", body["input_tokens"])
	}
}

func TestVertexCredentialFailureIsReportedAsProviderError(t *testing.T) {
	upstream := &vertexUpstream{tokenStatus: http.StatusBadRequest, respond: func(r *http.Request, _ map[string]any) *http.Response {
		t.Error("the model endpoint was called without an access token")
		return upstreamResponse(r, "application/json", vertexChatCompletion)
	}}
	handler, st, key := vertexGateway(t, vertexProvider(t, "vertex", "global"), "gemini-3.5-flash", upstream)

	resp := jsonRequest(t, handler, http.MethodPost, "/v1/chat/completions", key, map[string]any{
		"model": "vertex/model", "messages": []map[string]string{{"role": "user", "content": "Hello"}},
	})
	if resp.Code != http.StatusBadGateway {
		t.Fatalf("status = %d body = %s", resp.Code, resp.Body.String())
	}
	if body := resp.Body.String(); !strings.Contains(body, "Vertex AI access token") || !strings.Contains(body, "invalid_grant") {
		t.Fatalf("error does not explain the credential failure: %s", body)
	}
	if strings.Contains(resp.Body.String(), "PRIVATE KEY") {
		t.Fatalf("error leaked the private key: %s", resp.Body.String())
	}
	provider, err := st.GetProvider(context.Background(), "vertex-test")
	if err != nil {
		t.Fatalf("GetProvider: %v", err)
	}
	if provider.ConsecutiveFailures != 1 {
		t.Fatalf("consecutive failures = %d, want the credential failure counted against provider health", provider.ConsecutiveFailures)
	}
}

func TestVertexUsesApplicationDefaultCredentials(t *testing.T) {
	path := filepath.Join(t.TempDir(), "adc.json")
	if err := os.WriteFile(path, []byte(vertexTestServiceAccount(t)), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", path)
	upstream := &vertexUpstream{respond: func(r *http.Request, _ map[string]any) *http.Response {
		return upstreamResponse(r, "application/json", vertexChatCompletion)
	}}
	provider := store.Provider{Type: "vertex", GCPProject: "my-project", GCPLocation: "global", GCPAuthMethod: vertexAuthADC}
	handler, _, key := vertexGateway(t, provider, "gemini-3.5-flash", upstream)

	resp := jsonRequest(t, handler, http.MethodPost, "/v1/chat/completions", key, map[string]any{
		"model": "vertex/model", "messages": []map[string]string{{"role": "user", "content": "Hello"}},
	})
	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", resp.Code, resp.Body.String())
	}
	if got := upstream.only(t).Header.Get("Authorization"); got != "Bearer vertex-token-1" {
		t.Fatalf("Authorization = %q", got)
	}
}

func TestVertexEmbeddingsAreRejected(t *testing.T) {
	upstream := &vertexUpstream{respond: func(r *http.Request, _ map[string]any) *http.Response {
		t.Error("embeddings were sent to Vertex AI")
		return upstreamResponse(r, "application/json", `{}`)
	}}
	handler, _, key := vertexGateway(t, vertexProvider(t, "vertex", "global"), "gemini-embedding-001", upstream)

	resp := jsonRequest(t, handler, http.MethodPost, "/v1/embeddings", key, map[string]any{"model": "vertex/model", "input": "hello"})
	if resp.Code != http.StatusBadRequest {
		t.Fatalf("status = %d body = %s", resp.Code, resp.Body.String())
	}
}

func TestAdminVertexProviderSettings(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()
	hash, err := auth.HashPassword("admin")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if err := st.EnsureSeedData(hash); err != nil {
		t.Fatalf("EnsureSeedData: %v", err)
	}
	handler, err := New(Options{
		Config: config.Config{SessionSecret: "test-secret"},
		Store:  st,
		Frontend: fstest.MapFS{
			"frontend/dist/index.html": &fstest.MapFile{Data: []byte("<html></html>")},
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	loginResp := jsonRequest(t, handler, http.MethodPost, "/api/auth/login", "", map[string]any{"username": "admin", "password": "admin"})
	var login struct {
		Token string `json:"token"`
	}
	decodeRecorder(t, loginResp, &login)
	ctx := context.Background()
	key := vertexTestServiceAccount(t)

	rejected := []struct {
		name string
		body map[string]any
	}{
		{"service account without a key", map[string]any{"id": "v", "name": "V", "type": "vertex", "gcp_project": "p", "gcp_auth_method": "service_account"}},
		{"key that is not JSON", map[string]any{"id": "v", "name": "V", "type": "vertex", "gcp_project": "p", "gcp_auth_method": "service_account", "gcp_credentials_json": "not json"}},
		{"key of another credential type", map[string]any{"id": "v", "name": "V", "type": "vertex", "gcp_project": "p", "gcp_auth_method": "service_account",
			"gcp_credentials_json": `{"type":"external_account","audience":"x","credential_source":{"url":"http://169.254.169.254/"}}`}},
		{"missing project", map[string]any{"id": "v", "name": "V", "type": "vertex", "gcp_auth_method": "adc"}},
		{"project with a path", map[string]any{"id": "v", "name": "V", "type": "vertex", "gcp_project": "p/../q", "gcp_auth_method": "adc"}},
		{"bad location", map[string]any{"id": "v", "name": "V", "type": "vertex", "gcp_project": "p", "gcp_location": "us east", "gcp_auth_method": "adc"}},
		{"unknown auth method", map[string]any{"id": "v", "name": "V", "type": "vertex", "gcp_project": "p", "gcp_auth_method": "api_key"}},
		{"base URL without a scheme", map[string]any{"id": "v", "name": "V", "type": "vertex", "gcp_project": "p", "gcp_auth_method": "adc", "base_url": "vertex.internal"}},
	}
	for _, tc := range rejected {
		if resp := jsonRequest(t, handler, http.MethodPost, "/api/admin/providers", login.Token, tc.body); resp.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d body = %s", tc.name, resp.Code, resp.Body.String())
		}
	}

	// The project defaults to the one in the key, and the location to global.
	createResp := jsonRequest(t, handler, http.MethodPost, "/api/admin/providers", login.Token, map[string]any{
		"id": "vertex-claude", "name": "Vertex Claude", "type": "vertex-anthropic", "enabled": true,
		"gcp_auth_method": "service_account", "gcp_credentials_json": key,
		"api_key": "ignored", "api_key_env": "IGNORED",
	})
	if createResp.Code != http.StatusCreated {
		t.Fatalf("create status = %d body = %s", createResp.Code, createResp.Body.String())
	}
	if strings.Contains(createResp.Body.String(), "PRIVATE KEY") {
		t.Fatalf("create response leaked the service-account key: %s", createResp.Body.String())
	}
	stored, err := st.GetProvider(ctx, "vertex-claude")
	if err != nil {
		t.Fatalf("GetProvider: %v", err)
	}
	if stored.GCPProject != "key-project" || stored.GCPLocation != "global" || stored.GCPCredentialsJSON != key {
		t.Fatalf("stored provider = project %q location %q", stored.GCPProject, stored.GCPLocation)
	}
	if stored.APIKey != "" || stored.APIKeyEnv != "" {
		t.Fatalf("API key settings were kept on a Vertex AI provider: %#v", stored)
	}

	listResp := jsonRequest(t, handler, http.MethodGet, "/api/admin/providers", login.Token, nil)
	if strings.Contains(listResp.Body.String(), "PRIVATE KEY") {
		t.Fatalf("list leaked the service-account key")
	}
	var listed []store.Provider
	decodeRecorder(t, listResp, &listed)
	found := false
	for _, p := range listed {
		if p.ID == "vertex-claude" {
			found = true
			if !p.HasGCPCredentials || p.GCPProject != "key-project" {
				t.Fatalf("listed provider = %#v", p)
			}
		}
	}
	if !found {
		t.Fatal("provider missing from list")
	}

	// A blank key on update keeps the stored one.
	updateResp := jsonRequest(t, handler, http.MethodPut, "/api/admin/providers/vertex-claude", login.Token, map[string]any{
		"name": "Vertex Claude", "type": "vertex-anthropic", "enabled": true,
		"gcp_project": "other-project", "gcp_location": "US-East5", "gcp_auth_method": "service_account",
	})
	if updateResp.Code != http.StatusOK {
		t.Fatalf("update status = %d body = %s", updateResp.Code, updateResp.Body.String())
	}
	stored, _ = st.GetProvider(ctx, "vertex-claude")
	if stored.GCPCredentialsJSON != key || stored.GCPProject != "other-project" || stored.GCPLocation != "us-east5" {
		t.Fatalf("update changed the wrong things: project %q location %q key kept %v", stored.GCPProject, stored.GCPLocation, stored.GCPCredentialsJSON == key)
	}

	// Switching to Application Default Credentials removes the stored key.
	adcResp := jsonRequest(t, handler, http.MethodPut, "/api/admin/providers/vertex-claude", login.Token, map[string]any{
		"name": "Vertex Claude", "type": "vertex-anthropic", "enabled": true, "gcp_project": "other-project", "gcp_auth_method": "adc",
	})
	if adcResp.Code != http.StatusOK {
		t.Fatalf("adc update status = %d body = %s", adcResp.Code, adcResp.Body.String())
	}
	if stored, _ = st.GetProvider(ctx, "vertex-claude"); stored.GCPCredentialsJSON != "" {
		t.Fatal("the service-account key was kept after switching to Application Default Credentials")
	}

	// Changing the provider to another type clears the Google Cloud settings.
	if resp := jsonRequest(t, handler, http.MethodPut, "/api/admin/providers/vertex-claude", login.Token, map[string]any{
		"name": "Vertex Claude", "type": "vertex-anthropic", "enabled": true, "gcp_auth_method": "service_account", "gcp_credentials_json": key,
	}); resp.Code != http.StatusOK {
		t.Fatalf("restore key status = %d body = %s", resp.Code, resp.Body.String())
	}
	if resp := jsonRequest(t, handler, http.MethodPut, "/api/admin/providers/vertex-claude", login.Token, map[string]any{
		"name": "Now Anthropic", "type": "anthropic", "enabled": true, "base_url": "https://api.anthropic.com",
	}); resp.Code != http.StatusOK {
		t.Fatalf("type change status = %d body = %s", resp.Code, resp.Body.String())
	}
	stored, _ = st.GetProvider(ctx, "vertex-claude")
	if stored.GCPCredentialsJSON != "" || stored.GCPProject != "" || stored.GCPLocation != "" || stored.GCPAuthMethod != "" {
		t.Fatalf("Google Cloud settings were kept after the type changed: %#v", stored)
	}
}
