package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
	"github.com/robert-mcdermott/phlox-gw/internal/auth"
	"github.com/robert-mcdermott/phlox-gw/internal/config"
	"github.com/robert-mcdermott/phlox-gw/internal/store"
)

// embeddingsReply is the part of an embeddings response the tests read.
type embeddingsReply struct {
	Model string `json:"model"`
	Data  []struct {
		Index     int       `json:"index"`
		Embedding []float32 `json:"embedding"`
	} `json:"data"`
	Usage struct {
		PromptTokens int `json:"prompt_tokens"`
		TotalTokens  int `json:"total_tokens"`
	} `json:"usage"`
}

// --- Bedrock ---

// fakeBedrockEmbedClient answers InvokeModel calls and records them.
type fakeBedrockEmbedClient struct {
	fakeBedrockClient
	mu      sync.Mutex
	models  []string
	bodies  []map[string]any
	respond func(body map[string]any) (string, error)
}

func (f *fakeBedrockEmbedClient) InvokeModel(_ context.Context, input *bedrockruntime.InvokeModelInput, _ ...func(*bedrockruntime.Options)) (*bedrockruntime.InvokeModelOutput, error) {
	var body map[string]any
	if err := json.Unmarshal(input.Body, &body); err != nil {
		return nil, err
	}
	f.mu.Lock()
	f.models = append(f.models, *input.ModelId)
	f.bodies = append(f.bodies, body)
	f.mu.Unlock()
	reply, err := f.respond(body)
	if err != nil {
		return nil, err
	}
	return &bedrockruntime.InvokeModelOutput{Body: []byte(reply)}, nil
}

// bedrockStatusError is a provider error that carries an HTTP status, as the
// SDK's errors do.
type bedrockStatusError struct {
	status  int
	message string
}

func (e bedrockStatusError) Error() string       { return e.message }
func (e bedrockStatusError) HTTPStatusCode() int { return e.status }

// bedrockEmbeddingsGateway builds a gateway with one Bedrock provider and one
// model routed as bedrock/embed.
func bedrockEmbeddingsGateway(t *testing.T, provider store.Provider, modelID string, configure func(*Options)) (http.Handler, *store.Store, store.User, string) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	user := store.User{ID: "user_embed", Username: "embed-user", Department: "AI", Role: "user", PasswordHash: "unused", AuthProvider: "local", IsActive: true}
	if err := st.CreateUser(ctx, user); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	plain, prefix, keyHash, err := auth.NewAPIKey()
	if err != nil {
		t.Fatalf("NewAPIKey: %v", err)
	}
	if err := st.CreateAPIKey(ctx, store.APIKey{ID: "key_embed", UserID: user.ID, Name: "Embed key", Prefix: prefix, KeyHash: keyHash}); err != nil {
		t.Fatalf("CreateAPIKey: %v", err)
	}
	provider.ID, provider.Name, provider.Type, provider.Enabled = "bedrock", "Bedrock", "bedrock", true
	if provider.AWSRegion == "" {
		provider.AWSRegion = "us-east-1"
	}
	if err := st.CreateProvider(ctx, provider); err != nil {
		t.Fatalf("CreateProvider: %v", err)
	}
	model := store.Model{ID: "model_embed", ProviderID: provider.ID, ModelID: modelID, Route: "bedrock/embed", DisplayName: "Embed", InputCostPerMillion: 2, Enabled: true}
	if err := st.CreateModel(ctx, model); err != nil {
		t.Fatalf("CreateModel: %v", err)
	}
	opts := Options{
		Config:   config.Config{SessionSecret: "test-secret"},
		Store:    st,
		Frontend: fstest.MapFS{"frontend/dist/index.html": &fstest.MapFile{Data: []byte("<html></html>")}},
	}
	configure(&opts)
	handler, err := New(opts)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return handler, st, user, plain
}

func withBedrockClient(client BedrockConverseClient) func(*Options) {
	return func(o *Options) {
		o.BedrockClientFactory = func(context.Context, store.Provider) (BedrockConverseClient, error) { return client, nil }
	}
}

func bedrockEmbedRequest(input any, extra map[string]any) map[string]any {
	req := map[string]any{"model": "bedrock/embed", "input": input}
	for k, v := range extra {
		req[k] = v
	}
	return req
}

func TestBedrockTitanEmbeddingsCallOncePerInput(t *testing.T) {
	client := &fakeBedrockEmbedClient{respond: func(body map[string]any) (string, error) {
		text, _ := body["inputText"].(string)
		// The first value identifies the input, so the order can be checked.
		return fmt.Sprintf(`{"embedding":[%d,0.5],"inputTextTokenCount":%d}`, len(text), len(strings.Fields(text))), nil
	}}
	handler, st, user, key := bedrockEmbeddingsGateway(t, store.Provider{}, "amazon.titan-embed-text-v2:0", withBedrockClient(client))

	resp := jsonRequest(t, handler, http.MethodPost, "/v1/embeddings", key,
		bedrockEmbedRequest([]string{"a", "bb bb", "ccc ccc ccc"}, map[string]any{"dimensions": 256}))
	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", resp.Code, resp.Body.String())
	}
	var reply embeddingsReply
	decodeRecorder(t, resp, &reply)
	if reply.Model != "bedrock/embed" || len(reply.Data) != 3 || reply.Usage.PromptTokens != 6 || reply.Usage.TotalTokens != 6 {
		t.Fatalf("unexpected reply: %s", resp.Body.String())
	}
	for i, want := range []float32{1, 5, 11} {
		if reply.Data[i].Index != i || reply.Data[i].Embedding[0] != want || reply.Data[i].Embedding[1] != 0.5 {
			t.Fatalf("data[%d] = %#v: embeddings are not in input order", i, reply.Data[i])
		}
	}
	if len(client.bodies) != 3 {
		t.Fatalf("InvokeModel calls = %d, want one per input", len(client.bodies))
	}
	for i, body := range client.bodies {
		if client.models[i] != "amazon.titan-embed-text-v2:0" || body["dimensions"] != float64(256) || len(body) != 2 {
			t.Fatalf("call %d: model = %q body = %#v", i, client.models[i], body)
		}
	}
	usage, err := st.UsageForUser(context.Background(), user.ID)
	if err != nil {
		t.Fatalf("UsageForUser: %v", err)
	}
	// One ledger entry for the request, with the tokens of all three calls.
	if usage.Requests != 1 || usage.InputTokens != 6 || usage.OutputTokens != 0 || usage.CostUSD != 0.000012 {
		t.Fatalf("unexpected stored usage: %#v", usage)
	}
	if entry := onlyRequestLog(t, st); entry.Endpoint != "/v1/embeddings" || entry.StatusCode != http.StatusOK {
		t.Fatalf("unexpected request log entry: %#v", entry)
	}
}

func TestBedrockCohereEmbeddingsBatchAndOptions(t *testing.T) {
	client := &fakeBedrockEmbedClient{respond: func(body map[string]any) (string, error) {
		texts, _ := body["texts"].([]any)
		vectors := make([]string, len(texts))
		for i, text := range texts {
			vectors[i] = "[" + strings.TrimPrefix(text.(string), "t") + "]"
		}
		// The form Bedrock returns when embedding types are requested.
		return `{"id":"x","response_type":"embeddings_by_type","embeddings":{"float":[` + strings.Join(vectors, ",") + `]}}`, nil
	}}
	handler, _, _, key := bedrockEmbeddingsGateway(t, store.Provider{}, "us.cohere.embed-v4:0", withBedrockClient(client))

	texts := make([]string, 100)
	for i := range texts {
		texts[i] = fmt.Sprintf("t%d", i)
	}
	resp := jsonRequest(t, handler, http.MethodPost, "/v1/embeddings", key,
		bedrockEmbedRequest(texts, map[string]any{"dimensions": 512, "input_type": "search_query", "truncate": "RIGHT"}))
	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", resp.Code, resp.Body.String())
	}
	var reply embeddingsReply
	decodeRecorder(t, resp, &reply)
	if len(reply.Data) != 100 {
		t.Fatalf("embeddings = %d, want 100", len(reply.Data))
	}
	for i, item := range reply.Data {
		if item.Embedding[0] != float32(i) {
			t.Fatalf("data[%d] = %v: embeddings are not in input order", i, item.Embedding)
		}
	}
	// No token count comes back for Cohere here, so the input is estimated.
	if reply.Usage.PromptTokens == 0 {
		t.Fatal("usage was not estimated")
	}
	if len(client.bodies) != 2 {
		t.Fatalf("InvokeModel calls = %d, want 2 for 100 texts", len(client.bodies))
	}
	sizes := map[int]bool{}
	for _, body := range client.bodies {
		sizes[len(body["texts"].([]any))] = true
		if body["input_type"] != "search_query" || body["truncate"] != "RIGHT" || body["output_dimension"] != float64(512) {
			t.Fatalf("unexpected Cohere request: %#v", body)
		}
	}
	if !sizes[96] || !sizes[4] {
		t.Fatalf("batch sizes = %v, want 96 and 4", sizes)
	}
}

func TestBedrockCohereV3DefaultsAndListResponse(t *testing.T) {
	client := &fakeBedrockEmbedClient{respond: func(map[string]any) (string, error) {
		return `{"id":"x","response_type":"embeddings_floats","embeddings":[[0.25,0.75]],"texts":["hello"]}`, nil
	}}
	handler, _, _, key := bedrockEmbeddingsGateway(t, store.Provider{}, "cohere.embed-english-v3", withBedrockClient(client))

	resp := jsonRequest(t, handler, http.MethodPost, "/v1/embeddings", key, bedrockEmbedRequest("hello", nil))
	if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), `"embedding":[0.25,0.75]`) {
		t.Fatalf("status = %d body = %s", resp.Code, resp.Body.String())
	}
	body := client.bodies[0]
	if body["input_type"] != "search_document" {
		t.Fatalf("input_type = %#v, want the search_document default", body["input_type"])
	}
	if _, present := body["truncate"]; present {
		t.Fatalf("truncate was sent without being asked for: %#v", body)
	}
	if _, present := body["output_dimension"]; present {
		t.Fatalf("output_dimension was sent without being asked for: %#v", body)
	}

	// Embed v3 has one output size.
	resp = jsonRequest(t, handler, http.MethodPost, "/v1/embeddings", key, bedrockEmbedRequest("hello", map[string]any{"dimensions": 256}))
	if resp.Code != http.StatusBadRequest || !strings.Contains(resp.Body.String(), "dimensions") {
		t.Fatalf("dimensions on v3: status = %d body = %s", resp.Code, resp.Body.String())
	}
	if len(client.bodies) != 1 {
		t.Fatalf("a refused request reached Bedrock: calls = %d", len(client.bodies))
	}
}

func TestBedrockEmbeddingsRejectWhatCannotBeSent(t *testing.T) {
	client := &fakeBedrockEmbedClient{respond: func(map[string]any) (string, error) {
		t.Error("Bedrock was called")
		return `{}`, nil
	}}
	handler, _, _, key := bedrockEmbeddingsGateway(t, store.Provider{}, "anthropic.claude-sonnet-5-5-v1:0", withBedrockClient(client))
	resp := jsonRequest(t, handler, http.MethodPost, "/v1/embeddings", key, bedrockEmbedRequest("hello", nil))
	if resp.Code != http.StatusBadRequest || !strings.Contains(resp.Body.String(), "not a supported embedding model") {
		t.Fatalf("chat model: status = %d body = %s", resp.Code, resp.Body.String())
	}

	handler, _, _, key = bedrockEmbeddingsGateway(t, store.Provider{}, "amazon.titan-embed-text-v1", withBedrockClient(client))
	for name, req := range map[string]map[string]any{
		"token ids":  bedrockEmbedRequest([]int{1, 2, 3}, nil),
		"dimensions": bedrockEmbedRequest("hello", map[string]any{"dimensions": 256}),
		"format":     bedrockEmbedRequest("hello", map[string]any{"encoding_format": "hex"}),
	} {
		if resp := jsonRequest(t, handler, http.MethodPost, "/v1/embeddings", key, req); resp.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d body = %s", name, resp.Code, resp.Body.String())
		}
	}

	// A client without InvokeModel cannot serve embeddings.
	handler, _, _, key = bedrockEmbeddingsGateway(t, store.Provider{}, "amazon.titan-embed-text-v2:0", withBedrockClient(&fakeBedrockClient{}))
	if resp := jsonRequest(t, handler, http.MethodPost, "/v1/embeddings", key, bedrockEmbedRequest("hello", nil)); resp.Code != http.StatusNotImplemented {
		t.Fatalf("client without InvokeModel: status = %d body = %s", resp.Code, resp.Body.String())
	}
}

func TestBedrockEmbeddingsRelayProviderErrors(t *testing.T) {
	client := &fakeBedrockEmbedClient{respond: func(map[string]any) (string, error) {
		return "", bedrockStatusError{status: http.StatusTooManyRequests, message: "ThrottlingException: Too many requests"}
	}}
	handler, st, _, key := bedrockEmbeddingsGateway(t, store.Provider{}, "amazon.titan-embed-text-v2:0", withBedrockClient(client))

	resp := jsonRequest(t, handler, http.MethodPost, "/v1/embeddings", key, bedrockEmbedRequest("hello", nil))
	if resp.Code != http.StatusTooManyRequests || !strings.Contains(resp.Body.String(), "Too many requests") {
		t.Fatalf("status = %d body = %s", resp.Code, resp.Body.String())
	}
	if entry := onlyRequestLog(t, st); entry.StatusCode != http.StatusTooManyRequests || entry.InputTokens != 0 {
		t.Fatalf("unexpected request log entry: %#v", entry)
	}
}

func TestBedrockEmbeddingsBase64(t *testing.T) {
	client := &fakeBedrockEmbedClient{respond: func(map[string]any) (string, error) {
		return `{"embedding":[1,2],"inputTextTokenCount":1}`, nil
	}}
	handler, _, _, key := bedrockEmbeddingsGateway(t, store.Provider{}, "amazon.titan-embed-text-v2:0", withBedrockClient(client))

	resp := jsonRequest(t, handler, http.MethodPost, "/v1/embeddings", key, bedrockEmbedRequest("hello", map[string]any{"encoding_format": "base64"}))
	// 1.0 and 2.0 as little-endian 32-bit floats.
	if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), `"embedding":"AACAPwAAAEA="`) {
		t.Fatalf("status = %d body = %s", resp.Code, resp.Body.String())
	}
}

// TestBedrockEmbeddingsThroughTheSDK runs the real AWS client against a fake
// HTTP transport, to check the call it makes and the token-count header.
func TestBedrockEmbeddingsThroughTheSDK(t *testing.T) {
	var path, auth, sent string
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		path, auth = r.URL.EscapedPath(), r.Header.Get("Authorization")
		raw, _ := io.ReadAll(r.Body)
		sent = string(raw)
		resp := upstreamResponse(r, "application/json", `{"id":"x","response_type":"embeddings_floats","embeddings":[[0.5,1.5]]}`)
		resp.Header.Set("X-Amzn-Bedrock-Input-Token-Count", "41")
		return resp, nil
	})
	provider := store.Provider{AWSRegion: "us-west-2", AWSAuthMethod: "keys", AWSAccessKeyID: "AKIAEXAMPLE", AWSSecretAccessKey: "example-secret"}
	handler, _, _, key := bedrockEmbeddingsGateway(t, provider, "cohere.embed-multilingual-v3", func(o *Options) {
		o.HTTPClient = &http.Client{Transport: transport}
	})

	resp := jsonRequest(t, handler, http.MethodPost, "/v1/embeddings", key, bedrockEmbedRequest("hello", nil))
	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", resp.Code, resp.Body.String())
	}
	var reply embeddingsReply
	decodeRecorder(t, resp, &reply)
	if len(reply.Data) != 1 || reply.Data[0].Embedding[1] != 1.5 || reply.Usage.PromptTokens != 41 {
		t.Fatalf("unexpected reply: %s", resp.Body.String())
	}
	if path != "/model/cohere.embed-multilingual-v3/invoke" || !strings.HasPrefix(auth, "AWS4-HMAC-SHA256 ") {
		t.Fatalf("path = %q authorization = %q", path, auth)
	}
	if !strings.Contains(sent, `"texts":["hello"]`) {
		t.Fatalf("request body = %s", sent)
	}
}

func TestBedrockEmbeddingFamily(t *testing.T) {
	for id, want := range map[string]string{
		"amazon.titan-embed-text-v2:0":  bedrockEmbedTitanV2,
		"amazon.titan-embed-text-v1":    bedrockEmbedTitanV1,
		"amazon.titan-embed-g1-text-02": bedrockEmbedTitanV1,
		"cohere.embed-english-v3":       bedrockEmbedCohereV3,
		"cohere.embed-multilingual-v3":  bedrockEmbedCohereV3,
		"cohere.embed-v4:0":             bedrockEmbedCohereV4,
		"global.cohere.embed-v4:0":      bedrockEmbedCohereV4,
		"arn:aws:bedrock:us-east-1:111122223333:inference-profile/us.cohere.embed-v4:0": bedrockEmbedCohereV4,
		"amazon.titan-embed-image-v1":      "",
		"anthropic.claude-sonnet-5-5-v1:0": "",
	} {
		if got := bedrockEmbeddingFamily(id); got != want {
			t.Errorf("bedrockEmbeddingFamily(%q) = %q, want %q", id, got, want)
		}
	}
}

// --- Vertex AI ---

func vertexEmbedRequest(input any, extra map[string]any) map[string]any {
	req := map[string]any{"model": "vertex/model", "input": input}
	for k, v := range extra {
		req[k] = v
	}
	return req
}

func TestVertexTextEmbeddingsUsePredict(t *testing.T) {
	upstream := &vertexUpstream{respond: func(r *http.Request, _ map[string]any) *http.Response {
		return upstreamResponse(r, "application/json", `{"predictions":[
			{"embeddings":{"values":[0.1,0.2],"statistics":{"truncated":false,"token_count":4}}},
			{"embeddings":{"values":[0.3,0.4],"statistics":{"truncated":false,"token_count":5}}}]}`)
	}}
	handler, st, key := vertexGateway(t, vertexProvider(t, "vertex", "us-central1"), "text-embedding-005", upstream)

	resp := jsonRequest(t, handler, http.MethodPost, "/v1/embeddings", key,
		vertexEmbedRequest([]string{"first passage", "second passage"}, map[string]any{"dimensions": 256, "task_type": "RETRIEVAL_DOCUMENT"}))
	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", resp.Code, resp.Body.String())
	}
	var reply embeddingsReply
	decodeRecorder(t, resp, &reply)
	if reply.Model != "vertex/model" || len(reply.Data) != 2 || reply.Data[1].Embedding[0] != 0.3 || reply.Usage.PromptTokens != 9 {
		t.Fatalf("unexpected reply: %s", resp.Body.String())
	}
	sent := upstream.only(t)
	wantURL := "https://us-central1-aiplatform.googleapis.com/v1/projects/my-project/locations/us-central1/publishers/google/models/text-embedding-005:predict"
	if sent.URL != wantURL || sent.Header.Get("Authorization") != "Bearer vertex-token-1" {
		t.Fatalf("url = %q authorization = %q", sent.URL, sent.Header.Get("Authorization"))
	}
	instances, _ := sent.Body["instances"].([]any)
	parameters, _ := sent.Body["parameters"].(map[string]any)
	if len(instances) != 2 || parameters["outputDimensionality"] != float64(256) {
		t.Fatalf("unexpected predict request: %#v", sent.Body)
	}
	second, _ := instances[1].(map[string]any)
	if second["content"] != "second passage" || second["task_type"] != "RETRIEVAL_DOCUMENT" {
		t.Fatalf("unexpected instance: %#v", second)
	}
	if entry := onlyRequestLog(t, st); entry.Endpoint != "/v1/embeddings" || entry.InputTokens != 9 || entry.StatusCode != http.StatusOK {
		t.Fatalf("unexpected request log entry: %#v", entry)
	}
}

func TestVertexGeminiEmbedding001SendsOneInputPerCall(t *testing.T) {
	upstream := &vertexUpstream{respond: func(r *http.Request, body map[string]any) *http.Response {
		instances, _ := body["instances"].([]any)
		if len(instances) != 1 {
			t.Errorf("instances in one call = %d, want 1", len(instances))
			return upstreamStatus(r, http.StatusBadRequest, "application/json", `{}`)
		}
		content, _ := instances[0].(map[string]any)["content"].(string)
		return upstreamResponse(r, "application/json", fmt.Sprintf(`{"predictions":[{"embeddings":{"values":[%d],"statistics":{"token_count":2}}}]}`, len(content)))
	}}
	handler, _, key := vertexGateway(t, vertexProvider(t, "vertex", "us-central1"), "gemini-embedding-001", upstream)

	resp := jsonRequest(t, handler, http.MethodPost, "/v1/embeddings", key, vertexEmbedRequest([]string{"a", "bb", "ccc"}, nil))
	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", resp.Code, resp.Body.String())
	}
	var reply embeddingsReply
	decodeRecorder(t, resp, &reply)
	if len(reply.Data) != 3 || reply.Usage.PromptTokens != 6 {
		t.Fatalf("unexpected reply: %s", resp.Body.String())
	}
	for i, want := range []float32{1, 2, 3} {
		if reply.Data[i].Embedding[0] != want {
			t.Fatalf("data[%d] = %v: embeddings are not in input order", i, reply.Data[i].Embedding)
		}
	}
	if len(upstream.requests) != 3 {
		t.Fatalf("upstream requests = %d, want 3", len(upstream.requests))
	}
	if _, present := upstream.requests[0].Body["parameters"]; present {
		t.Fatalf("parameters were sent without dimensions: %#v", upstream.requests[0].Body)
	}
}

func TestVertexLaterGeminiEmbeddingsUseEmbedContent(t *testing.T) {
	upstream := &vertexUpstream{respond: func(r *http.Request, _ map[string]any) *http.Response {
		return upstreamResponse(r, "application/json", `{"embedding":{"values":[0.5,0.25]},"usageMetadata":{"promptTokenCount":7,"totalTokenCount":7},"truncated":false}`)
	}}
	handler, _, key := vertexGateway(t, vertexProvider(t, "vertex", "global"), "gemini-embedding-2", upstream)

	resp := jsonRequest(t, handler, http.MethodPost, "/v1/embeddings", key, vertexEmbedRequest("task: search result | query: hello", map[string]any{"dimensions": 768}))
	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", resp.Code, resp.Body.String())
	}
	var reply embeddingsReply
	decodeRecorder(t, resp, &reply)
	if len(reply.Data) != 1 || reply.Data[0].Embedding[1] != 0.25 || reply.Usage.PromptTokens != 7 {
		t.Fatalf("unexpected reply: %s", resp.Body.String())
	}
	sent := upstream.only(t)
	wantURL := "https://aiplatform.googleapis.com/v1/projects/my-project/locations/global/publishers/google/models/gemini-embedding-2:embedContent"
	if sent.URL != wantURL {
		t.Fatalf("url = %q", sent.URL)
	}
	raw, _ := json.Marshal(sent.Body)
	if string(raw) != `{"content":{"parts":[{"text":"task: search result | query: hello"}]},"embedContentConfig":{"outputDimensionality":768}}` {
		t.Fatalf("unexpected embedContent request: %s", raw)
	}

	// This model takes the task in the text, not as a field.
	resp = jsonRequest(t, handler, http.MethodPost, "/v1/embeddings", key, vertexEmbedRequest("hello", map[string]any{"task_type": "RETRIEVAL_QUERY"}))
	if resp.Code != http.StatusBadRequest || !strings.Contains(resp.Body.String(), "task_type") {
		t.Fatalf("task_type: status = %d body = %s", resp.Code, resp.Body.String())
	}
	if len(upstream.requests) != 1 {
		t.Fatalf("a refused request reached Vertex AI: requests = %d", len(upstream.requests))
	}
}

func TestVertexEmbeddingsRelayProviderErrors(t *testing.T) {
	upstream := &vertexUpstream{respond: func(r *http.Request, _ map[string]any) *http.Response {
		return upstreamStatus(r, http.StatusBadRequest, "application/json",
			`{"error":{"code":400,"message":"Unable to submit request because the input token count is 30000 but the model supports up to 20000.","status":"INVALID_ARGUMENT"}}`)
	}}
	handler, _, key := vertexGateway(t, vertexProvider(t, "vertex", "us-central1"), "google/text-multilingual-embedding-002", upstream)

	resp := jsonRequest(t, handler, http.MethodPost, "/v1/embeddings", key, vertexEmbedRequest("hello", nil))
	if resp.Code != http.StatusBadRequest || !strings.Contains(resp.Body.String(), "INVALID_ARGUMENT: Unable to submit request") {
		t.Fatalf("status = %d body = %s", resp.Code, resp.Body.String())
	}
	// A publisher in the model ID is used as it is.
	if got := upstream.only(t).URL; !strings.HasSuffix(got, "/publishers/google/models/text-multilingual-embedding-002:predict") {
		t.Fatalf("url = %q", got)
	}
}

func TestVertexPredictSpans(t *testing.T) {
	short := make([]string, 600)
	for i := range short {
		short[i] = "short text"
	}
	spans := vertexPredictSpans("text-embedding-005", short)
	if len(spans) != 3 || spans[0] != (embeddingSpan{0, 250}) || spans[2] != (embeddingSpan{500, 600}) {
		t.Fatalf("short texts: spans = %v", spans)
	}

	// About 5,000 estimated tokens each: two fit in one request, three do not.
	long := strings.Repeat("word ", 4000)
	spans = vertexPredictSpans("text-embedding-005", []string{long, long, long, "tail"})
	if len(spans) != 2 || spans[0] != (embeddingSpan{0, 2}) || spans[1] != (embeddingSpan{2, 4}) {
		t.Fatalf("long texts: spans = %v", spans)
	}

	// A text over the budget still goes out, alone.
	huge := strings.Repeat("word ", 20000)
	spans = vertexPredictSpans("text-embedding-005", []string{"head", huge, "tail"})
	if len(spans) != 3 {
		t.Fatalf("oversized text: spans = %v", spans)
	}

	if spans = vertexPredictSpans("gemini-embedding-001", []string{"a", "b", "c"}); len(spans) != 3 {
		t.Fatalf("gemini-embedding-001: spans = %v", spans)
	}
}
