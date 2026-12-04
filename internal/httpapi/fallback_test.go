package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/robert-mcdermott/phlox-gw/internal/config"
	"github.com/robert-mcdermott/phlox-gw/internal/store"
)

func newFallbackTestHandler(t *testing.T) http.Handler {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	handler, err := New(Options{
		Config: config.Config{SessionSecret: "test-secret"},
		Store:  st,
		Frontend: fstest.MapFS{
			"frontend/dist/index.html": &fstest.MapFile{Data: []byte("<html>dashboard</html>")},
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return handler
}

func TestUnknownAPIPathsReturnJSONNotFound(t *testing.T) {
	handler := newFallbackTestHandler(t)
	tests := []struct {
		name      string
		method    string
		path      string
		errorType string
	}{
		// PATCH is the registered method for a budget; PUT matches no route.
		{"dashboard API wrong method", http.MethodPut, "/api/admin/budgets/budget_1", ""},
		{"dashboard API unknown path", http.MethodGet, "/api/admin/no-such-thing", ""},
		{"dashboard API root", http.MethodGet, "/api", ""},
		{"OpenAI unknown path", http.MethodPost, "/v1/completions", "invalid_request_error"},
		{"OpenAI wrong method", http.MethodGet, "/v1/chat/completions", "invalid_request_error"},
		{"Anthropic unknown path", http.MethodPost, "/anthropic/v1/complete", "not_found_error"},
		{"Anthropic wrong method", http.MethodGet, "/anthropic/v1/messages", "not_found_error"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := jsonRequest(t, handler, tt.method, tt.path, "", nil)
			if resp.Code != http.StatusNotFound {
				t.Fatalf("status = %d, want 404; body = %s", resp.Code, resp.Body.String())
			}
			if contentType := resp.Header().Get("Content-Type"); !strings.HasPrefix(contentType, "application/json") {
				t.Fatalf("Content-Type = %q, want JSON", contentType)
			}
			var body struct {
				Error struct {
					Type    string `json:"type"`
					Message string `json:"message"`
				} `json:"error"`
			}
			if err := json.Unmarshal(resp.Body.Bytes(), &body); err != nil {
				t.Fatalf("body is not JSON: %v; body = %s", err, resp.Body.String())
			}
			want := "no API route for " + tt.method + " " + tt.path
			if body.Error.Message != want {
				t.Fatalf("message = %q, want %q", body.Error.Message, want)
			}
			if body.Error.Type != tt.errorType {
				t.Fatalf("error type = %q, want %q", body.Error.Type, tt.errorType)
			}
		})
	}
}

func TestDashboardFallbackServesPageForGETOnly(t *testing.T) {
	handler := newFallbackTestHandler(t)
	// Dashboard paths that are not files, including ones that merely begin
	// with the letters of an API prefix, still get the page.
	for _, path := range []string{"/", "/admin/providers", "/apidocs", "/v1beta"} {
		resp := jsonRequest(t, handler, http.MethodGet, path, "", nil)
		if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), "dashboard") {
			t.Fatalf("GET %s: status = %d body = %s", path, resp.Code, resp.Body.String())
		}
	}
	resp := jsonRequest(t, handler, http.MethodPost, "/admin/providers", "", map[string]any{})
	if resp.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST to a dashboard path: status = %d, want 405", resp.Code)
	}
	if allow := resp.Header().Get("Allow"); allow != "GET, HEAD" {
		t.Fatalf("Allow = %q", allow)
	}
}

func TestUpstreamRequestsCarryVersionedUserAgent(t *testing.T) {
	if !regexp.MustCompile(`^Phlox-GW/[0-9]+\.[0-9]+\.[0-9]+`).MatchString(upstreamUserAgent) {
		t.Fatalf("upstreamUserAgent = %q, want Phlox-GW/<version>", upstreamUserAgent)
	}
	var got string
	fixture := newOpenAIGuardrailFixture(t, store.DefaultGuardrailPolicy(), func(r *http.Request) (*http.Response, error) {
		got = r.Header.Get("User-Agent")
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"ok"}}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`)),
		}, nil
	})
	resp := jsonRequest(t, fixture.Handler, http.MethodPost, "/v1/chat/completions", fixture.APIKey, map[string]any{
		"model":    fixture.Route,
		"messages": []map[string]string{{"role": "user", "content": "Hello"}},
	})
	if resp.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", resp.Code, resp.Body.String())
	}
	if got != upstreamUserAgent {
		t.Fatalf("upstream User-Agent = %q, want %q", got, upstreamUserAgent)
	}
}
