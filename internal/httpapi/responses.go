package httpapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/robert-mcdermott/phlox-gw/internal/auth"
	"github.com/robert-mcdermott/phlox-gw/internal/store"
)

// openAIResponses serves POST /v1/responses, the OpenAI Responses API.
//
// The request is translated to a chat completion and run through the same
// pipeline as /v1/chat/completions, so it reaches every provider type and
// inherits API key policy, budgets, rate limits, guardrails, fallback
// routing, and usage accounting. The chat result, streamed or not, is
// translated back to the Responses shape.
//
// The endpoint is stateless: responses are not stored, so a request cannot
// refer to an earlier one. Only function tools are supported; tools that
// OpenAI runs on its own servers are dropped from the request.
//
// A route whose provider is set to serve the Responses API itself skips the
// translation; see openAIResponsesNative.
func (s *Server) openAIResponses(w http.ResponseWriter, r *http.Request, user store.User, key store.APIKey) {
	_, raw, ok := readObjectBody(w, r, true)
	if !ok {
		return
	}
	modelName, _ := raw["model"].(string)
	if plan, err := s.resolveRoutePlan(r.Context(), modelName); err == nil && responsesNative(plan.Candidates[0].Provider) {
		s.openAIResponsesNative(w, r, user, key, raw, plan)
		return
	}
	chatRaw, err := responsesRequestToChat(raw)
	if err != nil {
		openAIError(w, http.StatusBadRequest, err.Error(), "invalid_request_error")
		return
	}
	chatBody, err := json.Marshal(chatRaw)
	if err != nil {
		openAIError(w, http.StatusInternalServerError, err.Error(), "server_error")
		return
	}
	// The chat handler reads its request from the body, so hand it a copy of
	// this request carrying the translated one. The path stays /v1/responses,
	// which is what the request log records.
	inner := r.Clone(r.Context())
	inner.Body = io.NopCloser(bytes.NewReader(chatBody))
	inner.ContentLength = int64(len(chatBody))

	envelope := newResponseEnvelope(raw)
	if stream, _ := raw["stream"].(bool); stream {
		adapter := newResponsesStreamWriter(w, envelope)
		s.openAIChatCompletions(adapter, inner, user, key)
		adapter.finish()
		return
	}

	capture := &responseCapture{header: http.Header{}, status: http.StatusOK}
	s.openAIChatCompletions(capture, inner, user, key)
	if capture.status >= 400 {
		// Chat errors already use the OpenAI error shape.
		writeCapturedError(w, capture.status, capture.body.Bytes())
		return
	}
	response, err := envelope.fromChatCompletion(capture.body.Bytes())
	if err != nil {
		openAIError(w, http.StatusBadGateway, "the provider returned a response that could not be translated: "+err.Error(), "provider_error")
		return
	}
	respondJSON(w, http.StatusOK, response)
}

func writeCapturedError(w http.ResponseWriter, status int, body []byte) {
	if !json.Valid(body) {
		openAIError(w, status, strings.TrimSpace(string(body)), "provider_error")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// responseCapture collects what the chat handler writes for a non-streaming
// request.
type responseCapture struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (c *responseCapture) Header() http.Header         { return c.header }
func (c *responseCapture) WriteHeader(status int)      { c.status = status }
func (c *responseCapture) Write(p []byte) (int, error) { return c.body.Write(p) }
func (c *responseCapture) Flush()                      {}

// ---------------------------------------------------------------------------
// Request translation
// ---------------------------------------------------------------------------

// responsesRequestToChat converts a Responses API request into a chat
// completions request.
func responsesRequestToChat(raw map[string]any) (map[string]any, error) {
	if id, _ := raw["previous_response_id"].(string); strings.TrimSpace(id) != "" {
		return nil, fmt.Errorf("previous_response_id is not supported: this gateway does not store responses, so send the full conversation in input")
	}
	if conversation, present := raw["conversation"]; present && conversation != nil {
		return nil, fmt.Errorf("conversation is not supported: this gateway does not store conversations, so send the full conversation in input")
	}
	if background, _ := raw["background"].(bool); background {
		return nil, fmt.Errorf("background responses are not supported")
	}
	model, _ := raw["model"].(string)
	if strings.TrimSpace(model) == "" {
		return nil, fmt.Errorf("model is required")
	}

	messages := []any{}
	switch instructions := raw["instructions"].(type) {
	case string:
		if strings.TrimSpace(instructions) != "" {
			messages = append(messages, map[string]any{"role": "system", "content": instructions})
		}
	case []any:
		converted, err := responsesInputToChatMessages(instructions)
		if err != nil {
			return nil, fmt.Errorf("instructions: %w", err)
		}
		for _, item := range converted {
			if msg, ok := item.(map[string]any); ok {
				msg["role"] = "system"
			}
			messages = append(messages, item)
		}
	}
	switch input := raw["input"].(type) {
	case string:
		messages = append(messages, map[string]any{"role": "user", "content": input})
	case []any:
		converted, err := responsesInputToChatMessages(input)
		if err != nil {
			return nil, err
		}
		messages = append(messages, converted...)
	case nil:
		return nil, fmt.Errorf("input is required")
	default:
		return nil, fmt.Errorf("input must be a string or an array of items")
	}
	if len(messages) == 0 {
		return nil, fmt.Errorf("input contains no messages")
	}

	out := map[string]any{"model": model, "messages": messages}
	if stream, _ := raw["stream"].(bool); stream {
		out["stream"] = true
		// The final usage chunk is needed to report usage in response.completed.
		out["stream_options"] = map[string]any{"include_usage": true}
	}
	if v, ok := raw["max_output_tokens"]; ok && v != nil {
		out["max_tokens"] = v
	}
	for _, name := range []string{"temperature", "top_p", "parallel_tool_calls", "user"} {
		if v, ok := raw[name]; ok && v != nil {
			out[name] = v
		}
	}
	if reasoning, ok := raw["reasoning"].(map[string]any); ok {
		if effort, _ := reasoning["effort"].(string); effort != "" {
			out["reasoning_effort"] = effort
		}
	}
	if text, ok := raw["text"].(map[string]any); ok {
		if format, ok := text["format"].(map[string]any); ok {
			switch format["type"] {
			case "json_object":
				out["response_format"] = map[string]any{"type": "json_object"}
			case "json_schema":
				schema := map[string]any{}
				for _, name := range []string{"name", "schema", "strict", "description"} {
					if v, ok := format[name]; ok && v != nil {
						schema[name] = v
					}
				}
				out["response_format"] = map[string]any{"type": "json_schema", "json_schema": schema}
			}
		}
	}
	if tools := responsesToolsToChat(raw["tools"]); len(tools) > 0 {
		out["tools"] = tools
		if choice, ok := responsesToolChoiceToChat(raw["tool_choice"]); ok {
			out["tool_choice"] = choice
		}
	}
	return out, nil
}

// responsesInputToChatMessages converts Responses input items to chat
// messages. Function calls become assistant tool calls, merged into the
// preceding assistant message the way chat completions expects, and function
// call outputs become tool messages.
func responsesInputToChatMessages(items []any) ([]any, error) {
	var messages []any
	// openAssistant is the assistant message that further function calls can
	// still be attached to: the last message, if nothing has followed it.
	var openAssistant map[string]any
	for index, item := range items {
		entry, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("input[%d] must be an object", index)
		}
		itemType, _ := entry["type"].(string)
		if itemType == "" {
			if _, hasRole := entry["role"]; hasRole {
				itemType = "message"
			}
		}
		switch itemType {
		case "message":
			role, _ := entry["role"].(string)
			switch role {
			case "developer":
				// Chat providers other than OpenAI do not know this role.
				role = "system"
			case "user", "system", "assistant":
			default:
				return nil, fmt.Errorf("input[%d] has unsupported role %q", index, role)
			}
			content, err := responsesContentToChat(entry["content"], role)
			if err != nil {
				return nil, fmt.Errorf("input[%d]: %w", index, err)
			}
			msg := map[string]any{"role": role, "content": content}
			messages = append(messages, msg)
			openAssistant = nil
			if role == "assistant" {
				openAssistant = msg
			}
		case "function_call":
			callID, _ := entry["call_id"].(string)
			name, _ := entry["name"].(string)
			arguments, _ := entry["arguments"].(string)
			if callID == "" || name == "" {
				return nil, fmt.Errorf("input[%d]: function_call requires call_id and name", index)
			}
			if arguments == "" {
				arguments = "{}"
			}
			call := map[string]any{"id": callID, "type": "function", "function": map[string]any{"name": name, "arguments": arguments}}
			if openAssistant == nil {
				openAssistant = map[string]any{"role": "assistant", "content": nil}
				messages = append(messages, openAssistant)
			}
			calls, _ := openAssistant["tool_calls"].([]any)
			openAssistant["tool_calls"] = append(calls, call)
		case "function_call_output":
			callID, _ := entry["call_id"].(string)
			if callID == "" {
				return nil, fmt.Errorf("input[%d]: function_call_output requires call_id", index)
			}
			messages = append(messages, map[string]any{"role": "tool", "tool_call_id": callID, "content": responsesToolOutputText(entry["output"])})
			openAssistant = nil
		case "reasoning":
			// Reasoning items cannot be replayed through chat completions.
			continue
		default:
			return nil, fmt.Errorf("input[%d] has unsupported type %q; this gateway supports message, function_call, function_call_output, and reasoning items", index, itemType)
		}
	}
	return messages, nil
}

// responsesContentToChat converts message content to the chat form: a plain
// string when it is text only, or a list of parts when it includes images.
func responsesContentToChat(content any, role string) (any, error) {
	switch v := content.(type) {
	case string:
		return v, nil
	case nil:
		return "", nil
	case []any:
		var parts []any
		var text []string
		hasImage := false
		for _, item := range v {
			part, ok := item.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("content parts must be objects")
			}
			switch part["type"] {
			case "input_text", "output_text", "text":
				value, _ := part["text"].(string)
				text = append(text, value)
				parts = append(parts, map[string]any{"type": "text", "text": value})
			case "refusal":
				value, _ := part["refusal"].(string)
				text = append(text, value)
				parts = append(parts, map[string]any{"type": "text", "text": value})
			case "input_image":
				url, _ := part["image_url"].(string)
				if url == "" {
					return nil, fmt.Errorf("input_image requires image_url; images referenced by file_id are not supported")
				}
				image := map[string]any{"url": url}
				if detail, _ := part["detail"].(string); detail != "" {
					image["detail"] = detail
				}
				parts = append(parts, map[string]any{"type": "image_url", "image_url": image})
				hasImage = true
			default:
				return nil, fmt.Errorf("content part type %q is not supported", part["type"])
			}
		}
		if hasImage && role == "user" {
			return parts, nil
		}
		return strings.Join(text, ""), nil
	default:
		return nil, fmt.Errorf("content must be a string or an array of parts")
	}
}

func responsesToolOutputText(output any) string {
	switch v := output.(type) {
	case string:
		return v
	case []any:
		var text []string
		for _, item := range v {
			if part, ok := item.(map[string]any); ok {
				if value, ok := part["text"].(string); ok {
					text = append(text, value)
				}
			}
		}
		return strings.Join(text, "")
	case nil:
		return ""
	default:
		body, _ := json.Marshal(v)
		return string(body)
	}
}

// responsesToolsToChat keeps function tools and converts them to the nested
// chat form. Tools that only OpenAI's own platform can run, such as web
// search, have no chat equivalent and are left out.
func responsesToolsToChat(value any) []any {
	items, _ := value.([]any)
	var tools []any
	for _, item := range items {
		tool, ok := item.(map[string]any)
		if !ok || tool["type"] != "function" {
			continue
		}
		name, _ := tool["name"].(string)
		if name == "" {
			continue
		}
		function := map[string]any{"name": name}
		for _, field := range []string{"description", "parameters", "strict"} {
			if v, ok := tool[field]; ok && v != nil {
				function[field] = v
			}
		}
		tools = append(tools, map[string]any{"type": "function", "function": function})
	}
	return tools
}

func responsesToolChoiceToChat(value any) (any, bool) {
	switch v := value.(type) {
	case string:
		switch v {
		case "auto", "none", "required":
			return v, true
		}
	case map[string]any:
		if v["type"] == "function" {
			if name, _ := v["name"].(string); name != "" {
				return map[string]any{"type": "function", "function": map[string]any{"name": name}}, true
			}
		}
	}
	return nil, false
}

// ---------------------------------------------------------------------------
// Response translation
// ---------------------------------------------------------------------------

// responseEnvelope holds the parts of a Response object that come from the
// request and stay the same for the whole response.
type responseEnvelope struct {
	id        string
	createdAt int64
	request   map[string]any
}

func newResponseEnvelope(raw map[string]any) *responseEnvelope {
	return &responseEnvelope{id: newResponsesID("resp"), createdAt: time.Now().Unix(), request: raw}
}

func newResponsesID(prefix string) string {
	id, err := auth.RandomID(prefix)
	if err != nil {
		return fmt.Sprintf("%s_%d", prefix, time.Now().UnixNano())
	}
	return id
}

// object builds the Response object for a given state.
func (e *responseEnvelope) object(status string, output []any, usage *tokenUsage, incompleteReason string) map[string]any {
	if output == nil {
		output = []any{}
	}
	tools, _ := e.request["tools"].([]any)
	if tools == nil {
		tools = []any{}
	}
	toolChoice := e.request["tool_choice"]
	if toolChoice == nil {
		toolChoice = "auto"
	}
	parallel := true
	if v, ok := e.request["parallel_tool_calls"].(bool); ok {
		parallel = v
	}
	reasoning := map[string]any{"effort": nil, "summary": nil}
	if requested, ok := e.request["reasoning"].(map[string]any); ok {
		if effort, ok := requested["effort"]; ok {
			reasoning["effort"] = effort
		}
	}
	text := map[string]any{"format": map[string]any{"type": "text"}}
	if requested, ok := e.request["text"].(map[string]any); ok {
		if format, ok := requested["format"].(map[string]any); ok {
			text["format"] = format
		}
	}
	metadata, _ := e.request["metadata"].(map[string]any)
	if metadata == nil {
		metadata = map[string]any{}
	}
	out := map[string]any{
		"id":                   e.id,
		"object":               "response",
		"created_at":           e.createdAt,
		"status":               status,
		"error":                nil,
		"incomplete_details":   nil,
		"instructions":         e.request["instructions"],
		"max_output_tokens":    e.request["max_output_tokens"],
		"metadata":             metadata,
		"model":                e.request["model"],
		"output":               output,
		"parallel_tool_calls":  parallel,
		"previous_response_id": nil,
		"reasoning":            reasoning,
		// Responses are never stored by the gateway, whatever was requested.
		"store":       false,
		"temperature": e.request["temperature"],
		"text":        text,
		"tool_choice": toolChoice,
		"tools":       tools,
		"top_p":       e.request["top_p"],
		"truncation":  "disabled",
		"usage":       nil,
		"user":        e.request["user"],
	}
	if incompleteReason != "" {
		out["incomplete_details"] = map[string]any{"reason": incompleteReason}
	}
	if usage != nil {
		out["usage"] = responsesUsageObject(*usage)
	}
	return out
}

func responsesUsageObject(usage tokenUsage) map[string]any {
	total := usage.Total
	if total < usage.Input+usage.Output {
		total = usage.Input + usage.Output
	}
	return map[string]any{
		"input_tokens": usage.Input,
		"input_tokens_details": map[string]any{
			"cached_tokens":      usage.CacheRead,
			"cache_write_tokens": usage.CacheWrite,
		},
		"output_tokens":         usage.Output,
		"output_tokens_details": map[string]any{"reasoning_tokens": usage.Reasoning},
		"total_tokens":          total,
	}
}

// responsesStatusForFinish maps a chat finish reason to a Responses status
// and, for an incomplete response, the reason.
func responsesStatusForFinish(finishReason string) (status, incompleteReason string) {
	switch finishReason {
	case "length":
		return "incomplete", "max_output_tokens"
	case "content_filter":
		return "incomplete", "content_filter"
	default:
		return "completed", ""
	}
}

func responsesMessageItem(id, text, refusal, status string) map[string]any {
	content := []any{}
	if text != "" || refusal == "" {
		content = append(content, map[string]any{"type": "output_text", "text": text, "annotations": []any{}, "logprobs": []any{}})
	}
	if refusal != "" {
		content = append(content, map[string]any{"type": "refusal", "refusal": refusal})
	}
	return map[string]any{"id": id, "type": "message", "status": status, "role": "assistant", "content": content}
}

func responsesFunctionCallItem(id, callID, name, arguments, status string) map[string]any {
	return map[string]any{"id": id, "type": "function_call", "status": status, "call_id": callID, "name": name, "arguments": arguments}
}

// fromChatCompletion converts a non-streaming chat completion into a Response.
func (e *responseEnvelope) fromChatCompletion(body []byte) (map[string]any, error) {
	var completion struct {
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Message      struct {
				Content   any    `json:"content"`
				Refusal   string `json:"refusal"`
				ToolCalls []struct {
					ID       string `json:"id"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(body, &completion); err != nil {
		return nil, err
	}
	if len(completion.Choices) == 0 {
		return nil, fmt.Errorf("no choices in the completion")
	}
	choice := completion.Choices[0]
	text := chatContentText(choice.Message.Content)
	var output []any
	if text != "" || choice.Message.Refusal != "" || len(choice.Message.ToolCalls) == 0 {
		output = append(output, responsesMessageItem(newResponsesID("msg"), text, choice.Message.Refusal, "completed"))
	}
	for _, call := range choice.Message.ToolCalls {
		callID := call.ID
		if callID == "" {
			callID = newResponsesID("call")
		}
		output = append(output, responsesFunctionCallItem(newResponsesID("fc"), callID, call.Function.Name, call.Function.Arguments, "completed"))
	}
	usage := parseOpenAIUsage(body)
	status, incompleteReason := responsesStatusForFinish(choice.FinishReason)
	return e.object(status, output, &usage, incompleteReason), nil
}

// chatContentText flattens chat message content, which is a string or a list
// of text parts, to plain text.
func chatContentText(content any) string {
	switch v := content.(type) {
	case string:
		return v
	case []any:
		var text []string
		for _, item := range v {
			if part, ok := item.(map[string]any); ok {
				if value, ok := part["text"].(string); ok {
					text = append(text, value)
				}
			}
		}
		return strings.Join(text, "")
	default:
		return ""
	}
}
