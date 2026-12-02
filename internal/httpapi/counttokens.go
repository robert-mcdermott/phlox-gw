package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/robert-mcdermott/phlox-gw/internal/store"
)

// tokenCountSourceHeader tells the client whether a token count came from the
// provider or was estimated by the gateway.
const tokenCountSourceHeader = "X-Phlox-GW-Token-Count"

// countTokensTimeout bounds the upstream call. Counting is a quick metadata
// request that agents make before a real one, so it must not hang.
const countTokensTimeout = 30 * time.Second

// anthropicCountTokens serves POST /anthropic/v1/messages/count_tokens.
//
// Coding agents call it to size a prompt before sending it. Routes on an
// Anthropic-protocol provider are counted by the provider. Other routes, and
// providers that do not offer the endpoint, get the gateway's own estimate so
// the client always receives an answer. Counting generates nothing, so it is
// not written to the usage ledger and does not count against budgets or rate
// limits; it still requires a key that is allowed to use the model, and input
// guardrails still apply because the prompt is sent to the provider.
func (s *Server) anthropicCountTokens(w http.ResponseWriter, r *http.Request, _ store.User, key store.APIKey) {
	_, raw, ok := readObjectBody(w, r, false)
	if !ok {
		return
	}
	guardrails, err := s.store.GetGuardrailPolicy(r.Context())
	if err != nil {
		anthropicError(w, http.StatusInternalServerError, err.Error())
		return
	}
	raw, guardrailEval := applyGuardrailToMap(guardrails, "input", raw)
	if guardrailEval.Blocked {
		anthropicError(w, http.StatusBadRequest, guardrailReason("input", guardrailEval.Findings))
		return
	}
	modelName, _ := raw["model"].(string)
	plan, err := s.resolveRoutePlan(r.Context(), modelName)
	if err != nil {
		anthropicError(w, http.StatusBadRequest, "unknown or disabled model")
		return
	}
	route := plan.Candidates[0]
	if !apiKeyAllowsModel(key, route.Model) {
		anthropicError(w, http.StatusForbidden, "API key is not allowed to use this model")
		return
	}

	if providerProtocol(route.Provider) == "anthropic" {
		status, body, counted := s.countTokensUpstream(r.Context(), route, raw, r.Header)
		if counted {
			w.Header().Set(tokenCountSourceHeader, "provider")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write(body)
			return
		}
	}

	w.Header().Set(tokenCountSourceHeader, "estimated")
	respondJSON(w, http.StatusOK, map[string]int{"input_tokens": estimateAnthropicInputTokens(raw)})
}

// countTokensUpstream asks an Anthropic-protocol provider to count the
// request. It reports counted=false when the provider cannot be reached or
// does not offer the endpoint, so the caller can fall back to an estimate.
// Any other provider answer, including a rejection of the request itself, is
// returned to the client unchanged.
func (s *Server) countTokensUpstream(parent context.Context, route store.RoutedModel, raw map[string]any, inbound http.Header) (int, []byte, bool) {
	attemptRaw := cloneJSONMap(raw)
	attemptRaw["model"] = route.Model.ModelID
	body, err := json.Marshal(attemptRaw)
	if err != nil {
		return 0, nil, false
	}
	ctx, cancel := context.WithTimeout(parent, countTokensTimeout)
	defer cancel()
	ctx, finishTrace := s.upstreamTrace(ctx, route, "anthropic", "count_tokens")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, anthropicCountTokensEndpoint(route.Provider), bytes.NewReader(body))
	if err != nil {
		finishTrace(http.StatusInternalServerError, err.Error(), 0)
		return 0, nil, false
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Phlox-GW/0.1")
	version := inbound.Get("anthropic-version")
	if version == "" {
		version = "2023-06-01"
	}
	req.Header.Set("anthropic-version", version)
	s.setUpstreamAnthropicBetaHeader(req, route.Provider, inbound)

	start := time.Now()
	resp, err := s.sendUpstream(req, route.Provider)
	latency := time.Since(start)
	if err != nil {
		finishTrace(http.StatusBadGateway, err.Error(), latency)
		return 0, nil, false
	}
	defer resp.Body.Close()
	responseBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		finishTrace(resp.StatusCode, err.Error(), latency)
		return 0, nil, false
	}
	finishTrace(resp.StatusCode, "", latency)
	switch resp.StatusCode {
	case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented:
		// The provider does not offer token counting.
		return 0, nil, false
	}
	if route.Provider.Type == "vertex-anthropic" && resp.StatusCode != http.StatusOK && !looksLikeAnthropicError(responseBody) {
		// Vertex AI counts tokens in only some locations, and reports that in
		// Google's error format, which an Anthropic client cannot read.
		return 0, nil, false
	}
	if resp.StatusCode >= 500 {
		// A provider outage should not stop an agent that only wants a size.
		return 0, nil, false
	}
	return resp.StatusCode, responseBody, true
}

// looksLikeAnthropicError reports whether a response body is an error in the
// Anthropic Messages format.
func looksLikeAnthropicError(body []byte) bool {
	var parsed struct {
		Type string `json:"type"`
	}
	return json.Unmarshal(body, &parsed) == nil && parsed.Type == "error"
}

// estimateAnthropicInputTokens approximates the input tokens of an Anthropic
// Messages request without calling a provider. It is the same estimator used
// for cost accounting when a provider reports no usage.
func estimateAnthropicInputTokens(raw map[string]any) int {
	total := 0
	if openAIRaw, err := anthropicRequestToOpenAI(raw); err == nil {
		total = estimateOpenAIInputTokens(openAIRaw)
	}
	if total == 0 {
		// The request could not be translated; size its JSON instead of
		// reporting zero.
		if body, err := json.Marshal(map[string]any{"system": raw["system"], "messages": raw["messages"], "tools": raw["tools"]}); err == nil {
			total = estimateTextTokens(string(body))
		}
	}
	if total < 1 {
		total = 1
	}
	return total
}
