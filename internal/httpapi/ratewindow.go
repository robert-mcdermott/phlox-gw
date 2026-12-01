package httpapi

import (
	"context"
	"sync"
	"time"

	"github.com/robert-mcdermott/phlox-gw/internal/store"
)

// rateWindowSeconds is the length of the rolling window used for requests
// per minute and tokens per minute limits.
const rateWindowSeconds = 60

// rateScope identifies one thing a limit can apply to, such as a user or a
// provider.
type rateScope struct {
	kind  string
	value string
}

const (
	rateScopeAPIKey     = "apikey"
	rateScopeUser       = "user"
	rateScopeDepartment = "department"
	rateScopeProvider   = "provider"
	rateScopeModel      = "model"
)

// rateBuckets holds one scope's activity in one-second slots. A slot is
// reused when the window wraps, so seconds records which second each slot
// currently describes.
type rateBuckets struct {
	seconds  [rateWindowSeconds]int64
	requests [rateWindowSeconds]int64
	tokens   [rateWindowSeconds]int64
}

// rateWindow counts completed requests and their tokens over the last minute,
// per scope, in memory. It answers the same question the usage ledger does,
// "how much did this scope use in the last 60 seconds", without a database
// query on every gateway request.
//
// The counts live in one process, so they are only correct when a single
// gateway process writes the ledger. Cluster deployments keep using the
// shared ledger instead.
type rateWindow struct {
	mu        sync.Mutex
	now       func() time.Time
	scopes    map[rateScope]*rateBuckets
	lastSweep int64
}

func newRateWindow() *rateWindow {
	return &rateWindow{now: time.Now, scopes: map[rateScope]*rateBuckets{}}
}

// rateWindowForMode returns an in-memory window for single-node deployments
// and nil for cluster deployments, where limits must be shared across nodes.
func rateWindowForMode(deploymentMode string) *rateWindow {
	if deploymentMode == "cluster-postgres" {
		return nil
	}
	return newRateWindow()
}

// Add records one completed request with its total tokens against every
// given scope. Requests older than the window are ignored, which lets
// startup replay recent ledger rows without filtering them first.
func (w *rateWindow) Add(at time.Time, tokens int64, scopes ...rateScope) {
	w.mu.Lock()
	defer w.mu.Unlock()
	nowSec := w.now().Unix()
	sec := at.Unix()
	if sec > nowSec {
		sec = nowSec
	}
	if sec <= nowSec-rateWindowSeconds {
		return
	}
	if tokens < 0 {
		tokens = 0
	}
	slot := int(sec % rateWindowSeconds)
	for _, scope := range scopes {
		if scope.value == "" {
			continue
		}
		buckets := w.scopes[scope]
		if buckets == nil {
			buckets = &rateBuckets{}
			w.scopes[scope] = buckets
		}
		if buckets.seconds[slot] != sec {
			buckets.seconds[slot] = sec
			buckets.requests[slot] = 0
			buckets.tokens[slot] = 0
		}
		buckets.requests[slot]++
		buckets.tokens[slot] += tokens
	}
	w.sweepLocked(nowSec)
}

// Usage returns the requests and tokens recorded for a scope in the last
// minute.
func (w *rateWindow) Usage(scope rateScope) (requests, tokens int64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	buckets := w.scopes[scope]
	if buckets == nil {
		return 0, 0
	}
	oldest := w.now().Unix() - rateWindowSeconds
	for i, sec := range buckets.seconds {
		if sec > oldest {
			requests += buckets.requests[i]
			tokens += buckets.tokens[i]
		}
	}
	return requests, tokens
}

// sweepLocked drops scopes with no activity left in the window so the map
// does not grow with every key and user ever seen.
func (w *rateWindow) sweepLocked(nowSec int64) {
	if nowSec-w.lastSweep < rateWindowSeconds {
		return
	}
	w.lastSweep = nowSec
	oldest := nowSec - rateWindowSeconds
	for scope, buckets := range w.scopes {
		active := false
		for _, sec := range buckets.seconds {
			if sec > oldest {
				active = true
				break
			}
		}
		if !active {
			delete(w.scopes, scope)
		}
	}
}

// usageScopes lists every scope one request counts against.
func usageScopes(user store.User, key store.APIKey, route store.RoutedModel) []rateScope {
	return []rateScope{
		{rateScopeAPIKey, key.ID},
		{rateScopeUser, user.ID},
		{rateScopeDepartment, user.Department},
		{rateScopeProvider, route.Provider.ID},
		{rateScopeModel, route.Model.Route},
	}
}

// seedRateWindow replays the last minute of the usage ledger so limits keep
// counting across a restart.
func (s *Server) seedRateWindow(ctx context.Context) error {
	if s.rateWindow == nil {
		return nil
	}
	rows, err := s.store.RecentUsageActivity(ctx, time.Now().UTC().Add(-rateWindowSeconds*time.Second))
	if err != nil {
		return err
	}
	for _, row := range rows {
		s.rateWindow.Add(row.CreatedAt, row.TotalTokens,
			rateScope{rateScopeAPIKey, row.APIKeyID},
			rateScope{rateScopeUser, row.UserID},
			rateScope{rateScopeDepartment, row.Department},
			rateScope{rateScopeProvider, row.ProviderID},
			rateScope{rateScopeModel, row.Model},
		)
	}
	return nil
}

// apiKeyWindowUsage returns an API key's requests and tokens in the last
// minute, from memory when available and from the ledger otherwise.
func (s *Server) apiKeyWindowUsage(ctx context.Context, keyID string) (requests, tokens int64, err error) {
	if s.rateWindow != nil {
		requests, tokens = s.rateWindow.Usage(rateScope{rateScopeAPIKey, keyID})
		return requests, tokens, nil
	}
	usage, err := s.store.APIKeyWindowUsage(ctx, keyID, time.Now().UTC().Add(-time.Minute))
	return usage.Requests, usage.TotalTokens, err
}

// rateLimitWindowUsage returns the last minute of usage for the scope a
// configured rate limit applies to.
func (s *Server) rateLimitWindowUsage(ctx context.Context, limit store.RateLimit) (requests, tokens int64, err error) {
	if s.rateWindow != nil {
		switch limit.ScopeType {
		case rateScopeUser, rateScopeDepartment, rateScopeProvider, rateScopeModel:
			requests, tokens = s.rateWindow.Usage(rateScope{limit.ScopeType, limit.ScopeValue})
		}
		return requests, tokens, nil
	}
	usage, err := s.store.RateLimitWindowUsage(ctx, limit, time.Now().UTC().Add(-time.Minute))
	return usage.Requests, usage.TotalTokens, err
}
