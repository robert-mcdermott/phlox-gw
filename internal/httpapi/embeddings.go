package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/robert-mcdermott/phlox-gw/internal/store"
)

// openAIEmbeddings serves POST /v1/embeddings.
//
// Embedding requests go through the same gates as chat requests: API key
// policy, budgets, rate limits, input guardrails, health-aware routing with
// fallbacks and retries, and the usage ledger. OpenAI-protocol providers get
// the request as it is. Bedrock and Vertex AI embedding models are called in
// their own formats; see embeddings_translate.go.
func (s *Server) openAIEmbeddings(w http.ResponseWriter, r *http.Request, user store.User, key store.APIKey) {
	_, raw, ok := readObjectBody(w, r, true)
	if !ok {
		return
	}
	if _, present := raw["input"]; !present {
		openAIError(w, http.StatusBadRequest, "input is required", "invalid_request_error")
		return
	}
	guardrails, err := s.store.GetGuardrailPolicy(r.Context())
	if err != nil {
		openAIError(w, http.StatusInternalServerError, err.Error(), "server_error")
		return
	}
	raw, guardrailEval := applyGuardrailToMap(guardrails, "input", raw)
	if guardrailEval.Blocked {
		openAIError(w, http.StatusBadRequest, guardrailReason("input", guardrailEval.Findings), "content_policy_violation")
		return
	}
	modelName, _ := raw["model"].(string)
	plan, err := s.resolveRoutePlan(r.Context(), modelName)
	if err != nil {
		openAIError(w, http.StatusBadRequest, "unknown or disabled model", "invalid_request_error")
		return
	}
	candidates := plan.Candidates
	route := candidates[0]
	if !providerSupportsEmbeddings(route.Provider) {
		openAIError(w, http.StatusBadRequest, "embeddings are not supported for models on this provider type", "invalid_request_error")
		return
	}
	if blocked, status, reason, typ := s.checkRouteAdmission(r.Context(), user, key, route); blocked {
		openAIError(w, status, reason, typ)
		return
	}
	policy := reliabilityPolicy(plan.Requested.Model)
	result := s.executeEmbeddingsPlan(r.Context(), candidates, raw, user, key, requestID(), policy, s.requestEventFromHTTP(r, false))
	writeOpenAIResult(w, result)
}

func providerSupportsEmbeddings(p store.Provider) bool {
	return providerProtocol(p) == "openai" || p.Type == "bedrock"
}

// providerTranslatesEmbeddings reports whether the provider's embedding
// models are called in the provider's own format. Vertex AI's
// OpenAI-compatible endpoint is used for chat only.
func providerTranslatesEmbeddings(p store.Provider) bool {
	return p.Type == "bedrock" || p.Type == "vertex"
}

// executeEmbeddingsPlan walks the route candidates the way executeOpenAIPlan
// does for chat: it skips providers whose circuit is open, checks admission
// for fallback routes, retries within a route, and records every attempt.
func (s *Server) executeEmbeddingsPlan(ctx context.Context, candidates []store.RoutedModel, raw map[string]any, user store.User, key store.APIKey, requestID string, policy routeReliabilityPolicy, eventMeta requestEventMeta) upstreamResult {
	var last upstreamResult
	attemptSeq := 0
	for idx, route := range candidates {
		if !providerSupportsEmbeddings(route.Provider) {
			continue
		}
		if policy.HealthRoutingEnabled {
			if open, reason := providerCircuitOpen(route.Provider, time.Now().UTC()); open {
				last = openAIPlanError(route, http.StatusServiceUnavailable, reason)
				continue
			}
		}
		if idx > 0 {
			if blocked, status, reason, _ := s.checkRouteAdmission(ctx, user, key, route); blocked {
				last = openAIPlanError(route, status, reason)
				continue
			}
		}
		attempts := policy.RetryAttempts + 1
		for attempt := 0; attempt < attempts; attempt++ {
			attemptSeq++
			var result upstreamResult
			if providerTranslatesEmbeddings(route.Provider) {
				result = s.callTranslatedEmbeddings(ctx, route, raw, policy.RequestTimeout)
			} else {
				endpoint := openAIEmbeddingsEndpoint(route.Provider, route.Model.ModelID)
				result = s.postOpenAIJSON(ctx, route, endpoint, "embeddings", raw, policy.RequestTimeout)
			}
			s.recordProviderOutcome(ctx, route.Provider.ID, result.Status, result.ErrorText)
			usage := embeddingsUsage(raw, result)
			s.recordUsage(ctx, attemptRequestID(requestID, attemptSeq), user, key, route, providerProtocol(route.Provider), usage, result.LatencyMS, result.Status, result.ErrorText, eventMeta)
			last = result
			if !providerStatusIsFailure(result.Status) {
				return result
			}
			if attempt+1 < attempts && providerStatusAllowsRetry(result.Status) {
				continue
			}
			break
		}
	}
	if last.Status == 0 {
		return upstreamResult{Status: http.StatusServiceUnavailable, ErrorText: "no available provider candidate for the embeddings request"}
	}
	return last
}

// embeddingsUsage reads the provider's token usage for an embeddings call.
// Embeddings have input tokens only. When a successful response omits usage,
// as some local servers do, the input is estimated so the request is not
// recorded as free.
func embeddingsUsage(raw map[string]any, result upstreamResult) tokenUsage {
	usage := parseOpenAIUsage(result.Body)
	if usage.Input == 0 && usage.Total > 0 {
		usage.Input = usage.Total
	}
	if usage.Input == 0 && result.Status < 400 && result.Body != nil {
		usage.Input = estimateEmbeddingsInputTokens(raw["input"])
	}
	usage.Output = 0
	usage.Reasoning = 0
	usage.Total = usage.Input
	return usage
}

// estimateEmbeddingsInputTokens approximates the tokens in an embeddings
// input, which may be a string, a list of strings, a list of token IDs, or a
// list of token ID lists.
func estimateEmbeddingsInputTokens(input any) int {
	switch v := input.(type) {
	case string:
		return estimateTextTokens(v)
	case []any:
		total := 0
		for _, item := range v {
			switch element := item.(type) {
			case string:
				total += estimateTextTokens(element)
			case []any:
				// A pre-tokenized input: one entry per token.
				total += len(element)
			case float64, json.Number:
				// A flat list of token IDs.
				total++
			}
		}
		return total
	default:
		return 0
	}
}
