package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
)

func mustResponsesToChat(t *testing.T, request string) map[string]any {
	t.Helper()
	var raw map[string]any
	if err := json.Unmarshal([]byte(request), &raw); err != nil {
		t.Fatalf("request JSON: %v", err)
	}
	chat, err := responsesRequestToChat(raw)
	if err != nil {
		t.Fatalf("responsesRequestToChat: %v", err)
	}
	// Round-trip through JSON so assertions see what an upstream would.
	body, _ := json.Marshal(chat)
	var out map[string]any
	_ = json.Unmarshal(body, &out)
	return out
}

func TestResponsesRequestWithStringInput(t *testing.T) {
	chat := mustResponsesToChat(t, `{"model":"m","instructions":"Be brief.","input":"Hello","max_output_tokens":64,"temperature":0.2}`)

	messages := chat["messages"].([]any)
	if len(messages) != 2 {
		t.Fatalf("messages = %#v", messages)
	}
	system := messages[0].(map[string]any)
	user := messages[1].(map[string]any)
	if system["role"] != "system" || system["content"] != "Be brief." || user["role"] != "user" || user["content"] != "Hello" {
		t.Fatalf("unexpected messages: %#v", messages)
	}
	if chat["max_tokens"] != float64(64) || chat["temperature"] != 0.2 {
		t.Fatalf("limits were not carried over: %#v", chat)
	}
	if _, streaming := chat["stream"]; streaming {
		t.Fatal("a non-streaming request must not ask the provider to stream")
	}
}

func TestResponsesRequestConvertsConversationItems(t *testing.T) {
	chat := mustResponsesToChat(t, `{
		"model":"m","stream":true,
		"input":[
			{"role":"developer","content":"Use the tools."},
			{"type":"message","role":"user","content":[{"type":"input_text","text":"What is the weather in "},{"type":"input_text","text":"Paris and Rome?"}]},
			{"type":"reasoning","id":"rs_1","summary":[]},
			{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Checking both."}]},
			{"type":"function_call","call_id":"call_a","name":"get_weather","arguments":"{\"city\":\"Paris\"}"},
			{"type":"function_call","call_id":"call_b","name":"get_weather","arguments":"{\"city\":\"Rome\"}"},
			{"type":"function_call_output","call_id":"call_a","output":"18C"},
			{"type":"function_call_output","call_id":"call_b","output":[{"type":"input_text","text":"24C"}]},
			{"type":"message","role":"user","content":[{"type":"input_text","text":"Look at this"},{"type":"input_image","image_url":"data:image/png;base64,AAAA","detail":"low"}]}
		],
		"tools":[
			{"type":"function","name":"get_weather","description":"Weather by city","parameters":{"type":"object","properties":{"city":{"type":"string"}}},"strict":true},
			{"type":"web_search"}
		],
		"tool_choice":{"type":"function","name":"get_weather"},
		"reasoning":{"effort":"low"},
		"text":{"format":{"type":"json_schema","name":"answer","schema":{"type":"object"},"strict":true}}
	}`)

	messages := chat["messages"].([]any)
	if len(messages) != 6 {
		t.Fatalf("expected 6 chat messages, got %d: %#v", len(messages), messages)
	}
	if messages[0].(map[string]any)["role"] != "system" {
		t.Fatalf("developer should become system: %#v", messages[0])
	}
	if messages[1].(map[string]any)["content"] != "What is the weather in Paris and Rome?" {
		t.Fatalf("text parts should join: %#v", messages[1])
	}
	assistant := messages[2].(map[string]any)
	calls, _ := assistant["tool_calls"].([]any)
	if assistant["role"] != "assistant" || assistant["content"] != "Checking both." || len(calls) != 2 {
		t.Fatalf("function calls should attach to the assistant message: %#v", assistant)
	}
	firstCall := calls[0].(map[string]any)
	if firstCall["id"] != "call_a" || firstCall["function"].(map[string]any)["arguments"] != `{"city":"Paris"}` {
		t.Fatalf("unexpected tool call: %#v", firstCall)
	}
	toolA := messages[3].(map[string]any)
	toolB := messages[4].(map[string]any)
	if toolA["role"] != "tool" || toolA["tool_call_id"] != "call_a" || toolA["content"] != "18C" || toolB["content"] != "24C" {
		t.Fatalf("unexpected tool results: %#v %#v", toolA, toolB)
	}
	parts, _ := messages[5].(map[string]any)["content"].([]any)
	if len(parts) != 2 || parts[1].(map[string]any)["type"] != "image_url" {
		t.Fatalf("an image message should keep its parts: %#v", messages[5])
	}

	tools := chat["tools"].([]any)
	if len(tools) != 1 {
		t.Fatalf("only function tools carry over: %#v", tools)
	}
	function := tools[0].(map[string]any)["function"].(map[string]any)
	if function["name"] != "get_weather" || function["strict"] != true || function["parameters"] == nil {
		t.Fatalf("unexpected tool: %#v", function)
	}
	choice := chat["tool_choice"].(map[string]any)
	if choice["function"].(map[string]any)["name"] != "get_weather" {
		t.Fatalf("unexpected tool_choice: %#v", choice)
	}
	if chat["reasoning_effort"] != "low" {
		t.Fatalf("reasoning effort was not carried over: %#v", chat["reasoning_effort"])
	}
	format := chat["response_format"].(map[string]any)
	if format["type"] != "json_schema" || format["json_schema"].(map[string]any)["name"] != "answer" {
		t.Fatalf("unexpected response_format: %#v", format)
	}
	if chat["stream"] != true || chat["stream_options"].(map[string]any)["include_usage"] != true {
		t.Fatalf("streaming requests must ask for usage: %#v", chat)
	}
}

func TestResponsesRequestRejectsWhatItCannotServe(t *testing.T) {
	for name, request := range map[string]string{
		"stored conversation state": `{"model":"m","input":"hi","previous_response_id":"resp_123"}`,
		"conversation":              `{"model":"m","input":"hi","conversation":"conv_1"}`,
		"background mode":           `{"model":"m","input":"hi","background":true}`,
		"missing model":             `{"input":"hi"}`,
		"missing input":             `{"model":"m"}`,
		"unknown item type":         `{"model":"m","input":[{"type":"computer_call","call_id":"c"}]}`,
		"unknown role":              `{"model":"m","input":[{"role":"tool","content":"x"}]}`,
		"file input":                `{"model":"m","input":[{"role":"user","content":[{"type":"input_file","file_id":"file_1"}]}]}`,
		"output without call id":    `{"model":"m","input":[{"type":"function_call_output","output":"x"}]}`,
	} {
		var raw map[string]any
		if err := json.Unmarshal([]byte(request), &raw); err != nil {
			t.Fatalf("%s: request JSON: %v", name, err)
		}
		if _, err := responsesRequestToChat(raw); err == nil {
			t.Fatalf("%s: expected an error", name)
		}
	}
}

func postResponses(t *testing.T, handler http.Handler, key string, body map[string]any) (int, string, map[string]any) {
	t.Helper()
	resp := jsonRequest(t, handler, http.MethodPost, "/v1/responses", key, body)
	var decoded map[string]any
	_ = json.Unmarshal(resp.Body.Bytes(), &decoded)
	return resp.Code, resp.Body.String(), decoded
}

func TestResponsesNonStreamingTextAnswer(t *testing.T) {
	var upstreamPath string
	var upstreamRequest map[string]any
	handler, st, user, key, _ := accountingGateway(t, "openai", func(r *http.Request) (*http.Response, error) {
		upstreamPath = r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&upstreamRequest)
		return upstreamResponse(r, "application/json", `{"id":"chatcmpl_1","object":"chat.completion","model":"upstream-model",
			"choices":[{"index":0,"message":{"role":"assistant","content":"Hello there."},"finish_reason":"stop"}],
			"usage":{"prompt_tokens":20,"completion_tokens":6,"total_tokens":26,"prompt_tokens_details":{"cached_tokens":8},"completion_tokens_details":{"reasoning_tokens":2}}}`), nil
	})

	status, body, response := postResponses(t, handler, key, map[string]any{
		"model": "accounting/model", "instructions": "Be brief.", "input": "Say hello", "metadata": map[string]any{"trace": "abc"},
	})

	if status != http.StatusOK {
		t.Fatalf("status = %d body = %s", status, body)
	}
	if upstreamPath != "/chat/completions" || upstreamRequest["model"] != "upstream-model" {
		t.Fatalf("upstream path = %q request = %#v", upstreamPath, upstreamRequest)
	}
	if id, _ := response["id"].(string); !strings.HasPrefix(id, "resp_") {
		t.Fatalf("id = %v", response["id"])
	}
	if response["object"] != "response" || response["status"] != "completed" || response["model"] != "accounting/model" || response["store"] != false {
		t.Fatalf("unexpected response fields: %s", body)
	}
	if response["metadata"].(map[string]any)["trace"] != "abc" || response["instructions"] != "Be brief." {
		t.Fatalf("request fields were not echoed: %s", body)
	}
	output := response["output"].([]any)
	if len(output) != 1 {
		t.Fatalf("output = %#v", output)
	}
	message := output[0].(map[string]any)
	part := message["content"].([]any)[0].(map[string]any)
	if message["type"] != "message" || message["role"] != "assistant" || message["status"] != "completed" || part["type"] != "output_text" || part["text"] != "Hello there." {
		t.Fatalf("unexpected output item: %#v", message)
	}
	if _, ok := part["annotations"].([]any); !ok {
		t.Fatalf("output_text must carry an annotations array: %#v", part)
	}
	usage := response["usage"].(map[string]any)
	if usage["input_tokens"] != float64(20) || usage["output_tokens"] != float64(6) || usage["total_tokens"] != float64(26) ||
		usage["input_tokens_details"].(map[string]any)["cached_tokens"] != float64(8) ||
		usage["output_tokens_details"].(map[string]any)["reasoning_tokens"] != float64(2) {
		t.Fatalf("unexpected usage: %#v", usage)
	}

	stored, err := st.UsageForUser(context.Background(), user.ID)
	if err != nil {
		t.Fatalf("UsageForUser: %v", err)
	}
	if stored.Requests != 1 || stored.InputTokens != 20 || stored.OutputTokens != 6 {
		t.Fatalf("unexpected stored usage: %#v", stored)
	}
	if entry := onlyRequestLog(t, st); entry.Endpoint != "/v1/responses" {
		t.Fatalf("request log endpoint = %q", entry.Endpoint)
	}
}

func TestResponsesNonStreamingFunctionCallAndTruncation(t *testing.T) {
	reply := `{"choices":[{"index":0,"message":{"role":"assistant","content":null,"tool_calls":[
		{"id":"call_1","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"Paris\"}"}}]},"finish_reason":"tool_calls"}],
		"usage":{"prompt_tokens":5,"completion_tokens":7,"total_tokens":12}}`
	handler, _, _, key, _ := accountingGateway(t, "openai", func(r *http.Request) (*http.Response, error) {
		return upstreamResponse(r, "application/json", reply), nil
	})

	status, body, response := postResponses(t, handler, key, map[string]any{
		"model": "accounting/model", "input": "Weather in Paris?",
		"tools": []map[string]any{{"type": "function", "name": "get_weather", "parameters": map[string]any{"type": "object"}}},
	})
	if status != http.StatusOK {
		t.Fatalf("status = %d body = %s", status, body)
	}
	output := response["output"].([]any)
	if len(output) != 1 {
		t.Fatalf("a tool-only answer should have one output item: %#v", output)
	}
	call := output[0].(map[string]any)
	if call["type"] != "function_call" || call["call_id"] != "call_1" || call["name"] != "get_weather" || call["arguments"] != `{"city":"Paris"}` || call["status"] != "completed" {
		t.Fatalf("unexpected function call item: %#v", call)
	}
	if tools := response["tools"].([]any); len(tools) != 1 {
		t.Fatalf("the request's tools should be echoed: %#v", tools)
	}

	reply = `{"choices":[{"index":0,"message":{"role":"assistant","content":"Partial ans"},"finish_reason":"length"}],"usage":{"prompt_tokens":5,"completion_tokens":3,"total_tokens":8}}`
	_, body, response = postResponses(t, handler, key, map[string]any{"model": "accounting/model", "input": "Long question", "max_output_tokens": 16})
	if response["status"] != "incomplete" || response["incomplete_details"].(map[string]any)["reason"] != "max_output_tokens" {
		t.Fatalf("a truncated answer should be incomplete: %s", body)
	}
}

func TestResponsesReachAnthropicProviders(t *testing.T) {
	var upstreamPath string
	handler, _, _, key, _ := accountingGateway(t, "anthropic", func(r *http.Request) (*http.Response, error) {
		upstreamPath = r.URL.Path
		return upstreamResponse(r, "application/json", `{"id":"msg_1","type":"message","role":"assistant","model":"upstream-model",
			"content":[{"type":"text","text":"Bonjour."}],"stop_reason":"end_turn","usage":{"input_tokens":9,"output_tokens":3}}`), nil
	})

	status, body, response := postResponses(t, handler, key, map[string]any{"model": "accounting/model", "input": "Say hello in French"})

	if status != http.StatusOK || upstreamPath != "/v1/messages" {
		t.Fatalf("status = %d upstream path = %q body = %s", status, upstreamPath, body)
	}
	part := response["output"].([]any)[0].(map[string]any)["content"].([]any)[0].(map[string]any)
	if part["text"] != "Bonjour." || response["usage"].(map[string]any)["input_tokens"] != float64(9) {
		t.Fatalf("unexpected response: %s", body)
	}
}

func TestResponsesErrorsUseTheOpenAIShape(t *testing.T) {
	hits := 0
	handler, _, _, key, _ := accountingGateway(t, "openai", func(r *http.Request) (*http.Response, error) {
		hits++
		return nil, errors.New("the provider must not be called")
	})

	for name, request := range map[string]map[string]any{
		"unknown model":            {"model": "no/such-route", "input": "hi"},
		"stateful":                 {"model": "accounting/model", "input": "hi", "previous_response_id": "resp_1"},
		"unknown model, streaming": {"model": "no/such-route", "input": "hi", "stream": true},
	} {
		resp := jsonRequest(t, handler, http.MethodPost, "/v1/responses", key, request)
		var decoded struct {
			Error struct {
				Message string `json:"message"`
				Type    string `json:"type"`
			} `json:"error"`
		}
		if err := json.Unmarshal(resp.Body.Bytes(), &decoded); err != nil {
			t.Fatalf("%s: body is not JSON: %s", name, resp.Body.String())
		}
		if resp.Code != http.StatusBadRequest || decoded.Error.Message == "" || decoded.Error.Type == "" {
			t.Fatalf("%s: status = %d body = %s", name, resp.Code, resp.Body.String())
		}
		if strings.HasPrefix(resp.Header().Get("Content-Type"), "text/event-stream") {
			t.Fatalf("%s: a rejected request must not start a stream", name)
		}
	}
	if hits != 0 {
		t.Fatalf("rejected requests must not reach a provider; upstream hits = %d", hits)
	}
}

// responsesEvents parses a Responses event stream into its events, checking
// the framing as it goes.
func responsesEvents(t *testing.T, body string) []map[string]any {
	t.Helper()
	var events []map[string]any
	for _, block := range strings.Split(strings.TrimSpace(body), "\n\n") {
		lines := strings.Split(block, "\n")
		if len(lines) != 2 || !strings.HasPrefix(lines[0], "event: ") || !strings.HasPrefix(lines[1], "data: ") {
			t.Fatalf("malformed event block: %q", block)
		}
		var event map[string]any
		if err := json.Unmarshal([]byte(strings.TrimPrefix(lines[1], "data: ")), &event); err != nil {
			t.Fatalf("event data is not JSON: %q", lines[1])
		}
		if event["type"] != strings.TrimPrefix(lines[0], "event: ") {
			t.Fatalf("event line and type disagree: %q", block)
		}
		if event["sequence_number"] != float64(len(events)) {
			t.Fatalf("sequence_number = %v, want %d", event["sequence_number"], len(events))
		}
		events = append(events, event)
	}
	return events
}

func eventTypes(events []map[string]any) []string {
	types := make([]string, len(events))
	for i, event := range events {
		types[i], _ = event["type"].(string)
	}
	return types
}

func chatSSE(chunks ...string) string {
	var b strings.Builder
	for _, chunk := range chunks {
		b.WriteString("data: " + chunk + "\n\n")
	}
	b.WriteString("data: [DONE]\n\n")
	return b.String()
}

func TestResponsesStreamingTextAnswer(t *testing.T) {
	handler, st, user, key, _ := accountingGateway(t, "openai", func(r *http.Request) (*http.Response, error) {
		return upstreamResponse(r, "text/event-stream", chatSSE(
			`{"id":"c1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","content":""}}]}`,
			`{"id":"c1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":"Hel"}}]}`,
			`{"id":"c1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":"lo"}}]}`,
			`{"id":"c1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
			`{"id":"c1","object":"chat.completion.chunk","choices":[],"usage":{"prompt_tokens":11,"completion_tokens":2,"total_tokens":13}}`,
		)), nil
	})

	resp := jsonRequest(t, handler, http.MethodPost, "/v1/responses", key, map[string]any{"model": "accounting/model", "input": "Say hello", "stream": true})

	if resp.Code != http.StatusOK || !strings.HasPrefix(resp.Header().Get("Content-Type"), "text/event-stream") {
		t.Fatalf("status = %d content type = %q body = %s", resp.Code, resp.Header().Get("Content-Type"), resp.Body.String())
	}
	if strings.Contains(resp.Body.String(), "[DONE]") {
		t.Fatal("a Responses stream does not end with [DONE]")
	}
	events := responsesEvents(t, resp.Body.String())
	want := []string{
		"response.created", "response.in_progress",
		"response.output_item.added", "response.content_part.added",
		"response.output_text.delta", "response.output_text.delta",
		"response.output_text.done", "response.content_part.done", "response.output_item.done",
		"response.completed",
	}
	if got := eventTypes(events); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("event order:\n got %v\nwant %v", got, want)
	}
	if events[4]["delta"] != "Hel" || events[5]["delta"] != "lo" || events[6]["text"] != "Hello" {
		t.Fatalf("unexpected text events: %#v %#v %#v", events[4], events[5], events[6])
	}
	itemID := events[2]["item"].(map[string]any)["id"]
	if events[4]["item_id"] != itemID || events[4]["output_index"] != float64(0) || events[4]["content_index"] != float64(0) {
		t.Fatalf("delta does not point at the announced item: %#v", events[4])
	}
	final := events[len(events)-1]["response"].(map[string]any)
	if final["status"] != "completed" || final["id"] != events[0]["response"].(map[string]any)["id"] {
		t.Fatalf("unexpected final response: %#v", final)
	}
	text := final["output"].([]any)[0].(map[string]any)["content"].([]any)[0].(map[string]any)["text"]
	usage := final["usage"].(map[string]any)
	if text != "Hello" || usage["input_tokens"] != float64(11) || usage["output_tokens"] != float64(2) {
		t.Fatalf("final response lost text or usage: %#v", final)
	}

	stored, err := st.UsageForUser(context.Background(), user.ID)
	if err != nil {
		t.Fatalf("UsageForUser: %v", err)
	}
	if stored.Requests != 1 || stored.InputTokens != 11 || stored.OutputTokens != 2 {
		t.Fatalf("unexpected stored usage: %#v", stored)
	}
}

func TestResponsesStreamingFunctionCall(t *testing.T) {
	handler, _, _, key, _ := accountingGateway(t, "openai", func(r *http.Request) (*http.Response, error) {
		return upstreamResponse(r, "text/event-stream", chatSSE(
			`{"choices":[{"index":0,"delta":{"role":"assistant","content":"Let me check."}}]}`,
			`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_9","type":"function","function":{"name":"get_weather","arguments":""}}]}}]}`,
			`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"city\":"}}]}}]}`,
			`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"Paris\"}"}}]}}]}`,
			`{"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
			`{"choices":[],"usage":{"prompt_tokens":30,"completion_tokens":12,"total_tokens":42}}`,
		)), nil
	})

	resp := jsonRequest(t, handler, http.MethodPost, "/v1/responses", key, map[string]any{
		"model": "accounting/model", "input": "Weather in Paris?", "stream": true,
		"tools": []map[string]any{{"type": "function", "name": "get_weather", "parameters": map[string]any{"type": "object"}}},
	})
	events := responsesEvents(t, resp.Body.String())

	want := []string{
		"response.created", "response.in_progress",
		"response.output_item.added", "response.content_part.added", "response.output_text.delta",
		"response.output_text.done", "response.content_part.done", "response.output_item.done",
		"response.output_item.added",
		"response.function_call_arguments.delta", "response.function_call_arguments.delta",
		"response.function_call_arguments.done", "response.output_item.done",
		"response.completed",
	}
	if got := eventTypes(events); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("event order:\n got %v\nwant %v", got, want)
	}
	added := events[8]["item"].(map[string]any)
	if added["type"] != "function_call" || added["call_id"] != "call_9" || added["name"] != "get_weather" || added["arguments"] != "" || events[8]["output_index"] != float64(1) {
		t.Fatalf("unexpected function call announcement: %#v", events[8])
	}
	if events[11]["arguments"] != `{"city":"Paris"}` || events[11]["item_id"] != added["id"] {
		t.Fatalf("unexpected arguments.done: %#v", events[11])
	}
	output := events[len(events)-1]["response"].(map[string]any)["output"].([]any)
	if len(output) != 2 || output[0].(map[string]any)["type"] != "message" || output[1].(map[string]any)["arguments"] != `{"city":"Paris"}` {
		t.Fatalf("final output should hold the message then the call: %#v", output)
	}
}

func TestResponsesStreamingThroughAnthropicProvider(t *testing.T) {
	handler, _, _, key, _ := accountingGateway(t, "anthropic", func(r *http.Request) (*http.Response, error) {
		return upstreamResponse(r, "text/event-stream", strings.Join([]string{
			"event: message_start\n",
			`data: {"type":"message_start","message":{"id":"msg_1","usage":{"input_tokens":7,"output_tokens":1}}}` + "\n\n",
			"event: content_block_start\n",
			`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}` + "\n\n",
			"event: content_block_delta\n",
			`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Bonjour"}}` + "\n\n",
			"event: content_block_stop\n",
			`data: {"type":"content_block_stop","index":0}` + "\n\n",
			"event: message_delta\n",
			`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":4}}` + "\n\n",
			"event: message_stop\n",
			`data: {"type":"message_stop"}` + "\n\n",
		}, "")), nil
	})

	resp := jsonRequest(t, handler, http.MethodPost, "/v1/responses", key, map[string]any{"model": "accounting/model", "input": "Say hello in French", "stream": true})
	events := responsesEvents(t, resp.Body.String())

	last := events[len(events)-1]
	if last["type"] != "response.completed" {
		t.Fatalf("stream did not complete: %v", eventTypes(events))
	}
	final := last["response"].(map[string]any)
	text := final["output"].([]any)[0].(map[string]any)["content"].([]any)[0].(map[string]any)["text"]
	if text != "Bonjour" || final["usage"].(map[string]any)["output_tokens"] != float64(4) {
		t.Fatalf("unexpected final response: %#v", final)
	}
}

func TestResponsesStreamThatEndsEarlyIsReportedAsFailed(t *testing.T) {
	handler, _, _, key, _ := accountingGateway(t, "openai", func(r *http.Request) (*http.Response, error) {
		// No finish_reason and no [DONE]: the provider dropped the connection.
		return upstreamResponse(r, "text/event-stream", `data: {"choices":[{"index":0,"delta":{"content":"Partial"}}]}`+"\n\n"), nil
	})

	resp := jsonRequest(t, handler, http.MethodPost, "/v1/responses", key, map[string]any{"model": "accounting/model", "input": "hi", "stream": true})
	events := responsesEvents(t, resp.Body.String())

	last := events[len(events)-1]
	if last["type"] != "response.failed" {
		t.Fatalf("an unfinished stream must not be reported as completed: %v", eventTypes(events))
	}
	response := last["response"].(map[string]any)
	if response["status"] != "failed" || response["error"].(map[string]any)["message"] == "" {
		t.Fatalf("unexpected failed response: %#v", response)
	}
}
