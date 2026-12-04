package httpapi

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/robert-mcdermott/phlox-gw/internal/store"
)

// providerCanServeResponses reports whether a provider type can have its own
// Responses API: OpenAI and the servers that copy its API, and Azure OpenAI.
func providerCanServeResponses(p store.Provider) bool {
	return p.Type == "openai" || p.Type == "azure-openai"
}

// responsesNative reports whether Responses requests for a provider are sent
// to its own Responses endpoint instead of being translated to chat.
func responsesNative(p store.Provider) bool {
	return p.ResponsesAPI == "native" && providerCanServeResponses(p)
}

// openAIResponsesEndpoint returns the provider's Responses URL. Azure OpenAI
// serves it under its v1 path, where the deployment is named in the body and
// no api-version is needed.
func openAIResponsesEndpoint(p store.Provider) string {
	base := strings.TrimRight(p.BaseURL, "/")
	if p.Type == "azure-openai" {
		return base + "/openai/v1/responses"
	}
	return base + "/responses"
}

// nativeResponsesRequest prepares a client's Responses request for a
// provider's own Responses API. It returns a message when the request asks
// for something the gateway cannot serve.
func nativeResponsesRequest(raw map[string]any) (map[string]any, string) {
	if background, _ := raw["background"].(bool); background {
		return nil, "background responses are not supported: the gateway has no endpoint to retrieve a response later"
	}
	out := cloneJSONMap(raw)
	// Providers keep responses for weeks unless told not to. The gateway
	// keeps that off unless the client asks for it by name, which it must do
	// to continue from a response with previous_response_id.
	if _, set := out["store"]; !set {
		out["store"] = false
	}
	return out, ""
}

// openAIResponsesNative serves POST /v1/responses for a route whose provider
// has its own Responses API. The request is forwarded as the client sent it,
// so hosted tools, reasoning items, and conversation state held by the
// provider work. API key policy, budgets, rate limits, guardrails, fallback
// to other native routes, and usage accounting apply as they do to chat.
func (s *Server) openAIResponsesNative(w http.ResponseWriter, r *http.Request, user store.User, key store.APIKey, raw map[string]any, plan routePlan) {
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
	stream, _ := raw["stream"].(bool)
	if stream && guardrailRejectsStreamingOutput(guardrails) {
		openAIError(w, http.StatusBadRequest, "streaming requests are blocked while output guardrail action is block", "content_policy_violation")
		return
	}
	request, problem := nativeResponsesRequest(raw)
	if problem != "" {
		openAIError(w, http.StatusBadRequest, problem, "invalid_request_error")
		return
	}
	// A request in the provider's own format can only fall back to routes
	// that also speak it.
	candidates := make([]store.RoutedModel, 0, len(plan.Candidates))
	for _, candidate := range plan.Candidates {
		if responsesNative(candidate.Provider) {
			candidates = append(candidates, candidate)
		}
	}
	route := candidates[0]
	if blocked, status, reason, typ := s.checkAPIKeyPolicy(r.Context(), key, route); blocked {
		openAIError(w, status, reason, typ)
		return
	}
	if blocked, reason := s.checkBudget(r.Context(), user, route.Model); blocked {
		openAIError(w, http.StatusPaymentRequired, reason, "insufficient_quota")
		return
	}
	if blocked, status, reason, typ := s.checkRateLimits(r.Context(), user, route); blocked {
		openAIError(w, status, reason, typ)
		return
	}
	policy := reliabilityPolicy(plan.Requested.Model)
	requestID := requestID()

	if stream {
		eventMeta := s.requestEventFromHTTP(r, true)
		selected, status, reason, typ, ok := s.selectOpenAIStreamCandidate(r.Context(), candidates, user, key, policy)
		if !ok {
			openAIError(w, status, reason, typ)
			return
		}
		start := time.Now()
		statusCode, usage, errText := s.proxyResponsesNativeStream(w, r, selected, request, guardrails)
		s.recordProviderOutcome(r.Context(), selected.Provider.ID, statusCode, errText)
		s.recordUsage(r.Context(), requestID, user, key, selected, "openai", usage, time.Since(start).Milliseconds(), statusCode, errText, eventMeta)
		return
	}

	eventMeta := s.requestEventFromHTTP(r, false)
	var last upstreamResult
	attemptSeq := 0
	for idx, candidate := range candidates {
		if policy.HealthRoutingEnabled {
			if open, reason := providerCircuitOpen(candidate.Provider, time.Now().UTC()); open {
				last = openAIPlanError(candidate, http.StatusServiceUnavailable, reason)
				continue
			}
		}
		if idx > 0 {
			if blocked, status, reason, _ := s.checkRouteAdmission(r.Context(), user, key, candidate); blocked {
				last = openAIPlanError(candidate, status, reason)
				continue
			}
		}
		attempts := policy.RetryAttempts + 1
		for attempt := 0; attempt < attempts; attempt++ {
			attemptSeq++
			result := s.postOpenAIJSON(r.Context(), candidate, openAIResponsesEndpoint(candidate.Provider), "responses", request, policy.RequestTimeout)
			s.recordProviderOutcome(r.Context(), candidate.Provider.ID, result.Status, result.ErrorText)
			usage := parseResponsesUsage(result.Body)
			result = applyOutputGuardrailsToResult(guardrails, result)
			s.recordUsage(r.Context(), attemptRequestID(requestID, attemptSeq), user, key, candidate, "openai", usage, result.LatencyMS, result.Status, result.ErrorText, eventMeta)
			last = result
			if !providerStatusIsFailure(result.Status) {
				writeOpenAIResult(w, result)
				return
			}
			if attempt+1 < attempts && providerStatusAllowsRetry(result.Status) {
				continue
			}
			break
		}
	}
	if last.Status == 0 {
		last = upstreamResult{Status: http.StatusServiceUnavailable, ErrorText: "no available provider candidate for Responses request"}
	}
	writeOpenAIResult(w, last)
}

// proxyResponsesNativeStream forwards a streaming Responses request and
// relays the provider's events. It returns the status sent to the client,
// the usage to bill, and an error description when the request failed.
func (s *Server) proxyResponsesNativeStream(w http.ResponseWriter, r *http.Request, route store.RoutedModel, request map[string]any, guardrails store.GuardrailPolicy) (int, tokenUsage, string) {
	attempt := cloneJSONMap(request)
	attempt["model"] = openAIUpstreamModel(route.Provider, route.Model.ModelID)
	body, err := json.Marshal(attempt)
	if err != nil {
		openAIError(w, http.StatusInternalServerError, err.Error(), "server_error")
		return http.StatusInternalServerError, tokenUsage{}, err.Error()
	}
	ctx, finishTrace := s.upstreamTrace(r.Context(), route, "openai", "responses")
	start := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, openAIResponsesEndpoint(route.Provider), bytes.NewReader(body))
	if err != nil {
		finishTrace(http.StatusInternalServerError, err.Error(), 0)
		openAIError(w, http.StatusInternalServerError, err.Error(), "server_error")
		return http.StatusInternalServerError, tokenUsage{}, err.Error()
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("User-Agent", "Phlox-GW/0.1")
	resp, err := s.sendUpstream(req, route.Provider)
	if err != nil {
		finishTrace(http.StatusBadGateway, err.Error(), time.Since(start))
		openAIError(w, http.StatusBadGateway, err.Error(), "provider_error")
		return http.StatusBadGateway, tokenUsage{}, err.Error()
	}
	defer resp.Body.Close()
	for name, values := range resp.Header {
		if shouldProxyHeader(name) {
			for _, value := range values {
				w.Header().Add(name, value)
			}
		}
	}
	w.WriteHeader(resp.StatusCode)
	if resp.StatusCode >= 400 {
		// The provider refused the request before any event; relay its answer.
		responseBody, _ := io.ReadAll(resp.Body)
		_, _ = w.Write(responseBody)
		finishTrace(resp.StatusCode, string(responseBody), time.Since(start))
		return resp.StatusCode, tokenUsage{}, string(responseBody)
	}
	usage, err := relayResponsesStream(w, resp.Body, estimateResponsesInputTokens(request), guardrails)
	if err != nil {
		finishTrace(resp.StatusCode, err.Error(), time.Since(start))
		return resp.StatusCode, usage, err.Error()
	}
	finishTrace(resp.StatusCode, "", time.Since(start))
	return resp.StatusCode, usage, ""
}

// relayResponsesStream copies a provider's Responses event stream to the
// client, applying output redaction to each event, and returns the usage the
// provider reported. When the stream ends without a usage report, as when a
// connection drops, usage is estimated from what was relayed.
func relayResponsesStream(w http.ResponseWriter, body io.Reader, fallbackInputTokens int, guardrails store.GuardrailPolicy) (tokenUsage, error) {
	var usage tokenUsage
	reported := false
	estimatedOutput := 0
	reader := bufio.NewReader(body)
	flusher := httpFlusher(w)
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			if _, writeErr := w.Write(applyGuardrailToSSELine(guardrails, line)); writeErr != nil {
				return finishResponsesStreamUsage(usage, reported, fallbackInputTokens, estimatedOutput), writeErr
			}
			if flusher != nil {
				flusher.Flush()
			}
			if payload, ok := openAISSEPayload(line); ok && payload != "[DONE]" {
				var event struct {
					Type     string          `json:"type"`
					Delta    string          `json:"delta"`
					Response json.RawMessage `json:"response"`
				}
				if json.Unmarshal([]byte(payload), &event) == nil {
					switch event.Type {
					case "response.completed", "response.incomplete", "response.failed":
						if parsed := parseResponsesUsage(event.Response); parsed.Input > 0 || parsed.Output > 0 {
							usage = parsed
							reported = true
						}
					case "response.output_text.delta", "response.function_call_arguments.delta", "response.reasoning_summary_text.delta":
						estimatedOutput += estimateTextTokens(event.Delta)
					}
				}
			}
		}
		if err == nil {
			continue
		}
		usage = finishResponsesStreamUsage(usage, reported, fallbackInputTokens, estimatedOutput)
		if errors.Is(err, io.EOF) {
			return usage, nil
		}
		return usage, err
	}
}

func finishResponsesStreamUsage(usage tokenUsage, reported bool, fallbackInputTokens, estimatedOutput int) tokenUsage {
	if reported {
		return usage
	}
	return mergeEstimatedUsage(usage, fallbackInputTokens, estimatedOutput)
}

// parseResponsesUsage reads the usage object of a Responses API response.
// As with chat completions, input tokens include the cached ones and output
// tokens include the reasoning ones.
func parseResponsesUsage(body []byte) tokenUsage {
	var resp struct {
		Usage struct {
			InputTokens        int `json:"input_tokens"`
			OutputTokens       int `json:"output_tokens"`
			TotalTokens        int `json:"total_tokens"`
			InputTokensDetails struct {
				CachedTokens int `json:"cached_tokens"`
			} `json:"input_tokens_details"`
			OutputTokensDetails struct {
				ReasoningTokens int `json:"reasoning_tokens"`
			} `json:"output_tokens_details"`
		} `json:"usage"`
	}
	if len(body) == 0 || json.Unmarshal(body, &resp) != nil {
		return tokenUsage{}
	}
	usage := tokenUsage{
		Input:     max(resp.Usage.InputTokens, 0),
		Output:    max(resp.Usage.OutputTokens, 0),
		Total:     max(resp.Usage.TotalTokens, 0),
		CacheRead: max(resp.Usage.InputTokensDetails.CachedTokens, 0),
		Reasoning: max(resp.Usage.OutputTokensDetails.ReasoningTokens, 0),
	}
	if usage.Total == 0 {
		usage.Total = usage.Input + usage.Output
	}
	// The details are subsets of the totals. Clamp them so a malformed
	// report can never price more tokens than were used.
	usage.CacheRead = min(usage.CacheRead, usage.Input)
	usage.Reasoning = min(usage.Reasoning, usage.Output)
	return usage
}

// estimateResponsesInputTokens sizes a request's instructions and input for
// the case where the provider never reports usage.
func estimateResponsesInputTokens(request map[string]any) int {
	total := 0
	for _, field := range []string{"instructions", "input"} {
		switch value := request[field].(type) {
		case nil:
		case string:
			total += estimateTextTokens(value)
		default:
			if encoded, err := json.Marshal(value); err == nil {
				total += estimateTextTokens(string(encoded))
			}
		}
	}
	return total
}
