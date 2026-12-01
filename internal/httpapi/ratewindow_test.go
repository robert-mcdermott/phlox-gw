package httpapi

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/robert-mcdermott/phlox-gw/internal/store"
)

// fakeClock is a settable time source for window tests.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func newTestRateWindow() (*rateWindow, *fakeClock) {
	clock := &fakeClock{now: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)}
	w := newRateWindow()
	w.now = clock.Now
	return w, clock
}

func TestRateWindowCountsRequestsAndTokensPerScope(t *testing.T) {
	w, clock := newTestRateWindow()
	user := rateScope{rateScopeUser, "u1"}
	other := rateScope{rateScopeUser, "u2"}
	provider := rateScope{rateScopeProvider, "p1"}

	w.Add(clock.Now(), 100, user, provider)
	w.Add(clock.Now(), 50, user, provider)
	w.Add(clock.Now(), 7, other, provider)

	if requests, tokens := w.Usage(user); requests != 2 || tokens != 150 {
		t.Fatalf("user usage = %d requests, %d tokens; want 2, 150", requests, tokens)
	}
	if requests, tokens := w.Usage(provider); requests != 3 || tokens != 157 {
		t.Fatalf("provider usage = %d requests, %d tokens; want 3, 157", requests, tokens)
	}
	if requests, tokens := w.Usage(rateScope{rateScopeUser, "nobody"}); requests != 0 || tokens != 0 {
		t.Fatalf("unknown scope usage = %d, %d; want zero", requests, tokens)
	}
}

func TestRateWindowForgetsActivityOlderThanAMinute(t *testing.T) {
	w, clock := newTestRateWindow()
	scope := rateScope{rateScopeAPIKey, "k1"}

	w.Add(clock.Now(), 10, scope)
	clock.Advance(30 * time.Second)
	w.Add(clock.Now(), 20, scope)

	clock.Advance(29 * time.Second) // first request is 59s old
	if requests, tokens := w.Usage(scope); requests != 2 || tokens != 30 {
		t.Fatalf("at 59s: %d requests, %d tokens; want 2, 30", requests, tokens)
	}
	clock.Advance(1 * time.Second) // first request is 60s old and leaves the window
	if requests, tokens := w.Usage(scope); requests != 1 || tokens != 20 {
		t.Fatalf("at 60s: %d requests, %d tokens; want 1, 20", requests, tokens)
	}
	clock.Advance(30 * time.Second)
	if requests, tokens := w.Usage(scope); requests != 0 || tokens != 0 {
		t.Fatalf("at 90s: %d requests, %d tokens; want zero", requests, tokens)
	}
}

func TestRateWindowReusesSlotsAfterWrapping(t *testing.T) {
	w, clock := newTestRateWindow()
	scope := rateScope{rateScopeModel, "p/m"}

	w.Add(clock.Now(), 5, scope)
	// Exactly one window later the same slot index is used for a new second.
	clock.Advance(rateWindowSeconds * time.Second)
	w.Add(clock.Now(), 9, scope)

	if requests, tokens := w.Usage(scope); requests != 1 || tokens != 9 {
		t.Fatalf("after wrap: %d requests, %d tokens; want 1, 9", requests, tokens)
	}
}

func TestRateWindowIgnoresStaleAndClampsFutureTimestamps(t *testing.T) {
	w, clock := newTestRateWindow()
	scope := rateScope{rateScopeUser, "u1"}

	w.Add(clock.Now().Add(-2*time.Minute), 100, scope) // too old to matter
	w.Add(clock.Now().Add(-10*time.Second), 3, scope)  // replayed ledger row
	w.Add(clock.Now().Add(5*time.Minute), 4, scope)    // clock skew: counted as now
	w.Add(clock.Now(), -50, scope)                     // negative tokens never subtract
	w.Add(clock.Now(), 1, rateScope{rateScopeDepartment, ""})

	if requests, tokens := w.Usage(scope); requests != 3 || tokens != 7 {
		t.Fatalf("usage = %d requests, %d tokens; want 3, 7", requests, tokens)
	}
	if requests, _ := w.Usage(rateScope{rateScopeDepartment, ""}); requests != 0 {
		t.Fatal("an empty scope value must not be counted")
	}
}

func TestRateWindowSweepsIdleScopes(t *testing.T) {
	w, clock := newTestRateWindow()
	for _, id := range []string{"a", "b", "c"} {
		w.Add(clock.Now(), 1, rateScope{rateScopeAPIKey, id})
	}
	clock.Advance(3 * time.Minute)

	w.Add(clock.Now(), 1, rateScope{rateScopeAPIKey, "live"})

	w.mu.Lock()
	remaining := len(w.scopes)
	w.mu.Unlock()
	if remaining != 1 {
		t.Fatalf("scopes kept = %d, want only the live one", remaining)
	}
}

func TestRateWindowIsSafeForConcurrentUse(t *testing.T) {
	w := newRateWindow()
	scope := rateScope{rateScopeProvider, "p1"}
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				w.Add(time.Now(), 2, scope)
				w.Usage(scope)
			}
		}()
	}
	wg.Wait()

	if requests, tokens := w.Usage(scope); requests != 5000 || tokens != 10000 {
		t.Fatalf("usage = %d requests, %d tokens; want 5000, 10000", requests, tokens)
	}
}

func TestRateWindowIsDisabledInClusterMode(t *testing.T) {
	if rateWindowForMode("cluster-postgres") != nil {
		t.Fatal("cluster mode must use the shared ledger, not per-node counters")
	}
	for _, mode := range []string{"single-sqlite", "single-postgres"} {
		if rateWindowForMode(mode) == nil {
			t.Fatalf("%s should use in-memory counters", mode)
		}
	}
}

func chatUpstream(tokens string) roundTripFunc {
	return func(r *http.Request) (*http.Response, error) {
		return upstreamResponse(r, "application/json", `{"id":"chatcmpl_1","object":"chat.completion","model":"upstream-model",
			"choices":[{"index":0,"message":{"role":"assistant","content":"hi"},"finish_reason":"stop"}],
			"usage":`+tokens+`}`), nil
	}
}

func chatRequest(t *testing.T, handler http.Handler, key, route string) int {
	t.Helper()
	resp := jsonRequest(t, handler, http.MethodPost, "/v1/chat/completions", key, map[string]any{
		"model":    route,
		"messages": []map[string]string{{"role": "user", "content": "Hello"}},
	})
	if resp.Code != http.StatusOK && resp.Code != http.StatusTooManyRequests {
		t.Fatalf("unexpected status %d body = %s", resp.Code, resp.Body.String())
	}
	return resp.Code
}

func TestRequestsPerMinuteLimitCountsLiveTraffic(t *testing.T) {
	for _, scopeType := range []string{"user", "department", "provider", "model"} {
		t.Run(scopeType, func(t *testing.T) {
			handler, st, user, key, model := accountingGateway(t, "openai", chatUpstream(`{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}`))
			value := map[string]string{"user": user.ID, "department": user.Department, "provider": model.ProviderID, "model": model.Route}[scopeType]
			if err := st.CreateRateLimit(context.Background(), store.RateLimit{ID: "limit_live", ScopeType: scopeType, ScopeValue: value, RPMLimit: 2, IsActive: true}); err != nil {
				t.Fatalf("CreateRateLimit: %v", err)
			}

			statuses := []int{chatRequest(t, handler, key, model.Route), chatRequest(t, handler, key, model.Route), chatRequest(t, handler, key, model.Route)}

			want := []int{http.StatusOK, http.StatusOK, http.StatusTooManyRequests}
			for i := range want {
				if statuses[i] != want[i] {
					t.Fatalf("statuses = %v, want %v", statuses, want)
				}
			}
		})
	}
}

func TestTokensPerMinuteLimitCountsLiveTraffic(t *testing.T) {
	handler, st, user, key, model := accountingGateway(t, "openai", chatUpstream(`{"prompt_tokens":700,"completion_tokens":300,"total_tokens":1000}`))
	if err := st.CreateRateLimit(context.Background(), store.RateLimit{ID: "limit_tpm", ScopeType: "user", ScopeValue: user.ID, TPMLimit: 1500, IsActive: true}); err != nil {
		t.Fatalf("CreateRateLimit: %v", err)
	}

	// 1,000 tokens used: under the limit. 2,000 used: the third is blocked.
	statuses := []int{chatRequest(t, handler, key, model.Route), chatRequest(t, handler, key, model.Route), chatRequest(t, handler, key, model.Route)}

	want := []int{http.StatusOK, http.StatusOK, http.StatusTooManyRequests}
	for i := range want {
		if statuses[i] != want[i] {
			t.Fatalf("statuses = %v, want %v", statuses, want)
		}
	}
}

func TestAPIKeyLimitsCountLiveTraffic(t *testing.T) {
	handler, st, _, key, model := accountingGateway(t, "openai", chatUpstream(`{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}`))
	if err := st.UpdateAPIKeyControls(context.Background(), store.APIKey{ID: "key_accounting", Name: "Accounting key", IsActive: true, RPMLimit: 1}); err != nil {
		t.Fatalf("UpdateAPIKeyControls: %v", err)
	}

	first := chatRequest(t, handler, key, model.Route)
	resp := jsonRequest(t, handler, http.MethodPost, "/v1/chat/completions", key, map[string]any{
		"model":    model.Route,
		"messages": []map[string]string{{"role": "user", "content": "Hello"}},
	})

	if first != http.StatusOK || resp.Code != http.StatusTooManyRequests {
		t.Fatalf("statuses = %d, %d; want 200 then 429", first, resp.Code)
	}
	if !strings.Contains(resp.Body.String(), "API key requests per minute limit exceeded") {
		t.Fatalf("unexpected body: %s", resp.Body.String())
	}
}
