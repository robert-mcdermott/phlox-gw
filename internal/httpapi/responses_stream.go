package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
)

// responsesStreamWriter stands in for the client's connection while the chat
// handler streams a chat completion. It reads the chat chunks the handler
// writes and re-emits them to the real client as Responses API events.
//
// If the chat handler answers with a plain JSON error instead of a stream,
// which is what happens when a request is rejected before any provider is
// called, that error is passed to the client unchanged.
type responsesStreamWriter struct {
	client   http.ResponseWriter
	envelope *responseEnvelope

	header  http.Header
	status  int
	started bool
	plain   bytes.Buffer
	pending []byte
	seq     int

	nextIndex int
	items     map[int]map[string]any

	messageOpen  bool
	messageID    string
	messageIndex int
	messageText  strings.Builder

	calls     map[int]*responsesStreamCall
	callOrder []int

	finishReason string
	sawDone      bool
	streamError  string
	usage        *tokenUsage
}

type responsesStreamCall struct {
	itemID      string
	callID      string
	name        string
	arguments   strings.Builder
	outputIndex int
	announced   bool
}

func newResponsesStreamWriter(client http.ResponseWriter, envelope *responseEnvelope) *responsesStreamWriter {
	return &responsesStreamWriter{
		client:   client,
		envelope: envelope,
		header:   http.Header{},
		items:    map[int]map[string]any{},
		calls:    map[int]*responsesStreamCall{},
	}
}

func (s *responsesStreamWriter) Header() http.Header { return s.header }

func (s *responsesStreamWriter) WriteHeader(status int) {
	if s.status == 0 {
		s.status = status
	}
}

func (s *responsesStreamWriter) Flush() {
	if flusher, ok := s.client.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (s *responsesStreamWriter) Write(p []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	if s.status >= 400 || !strings.HasPrefix(s.header.Get("Content-Type"), "text/event-stream") {
		return s.plain.Write(p)
	}
	s.start()
	s.pending = append(s.pending, p...)
	for {
		newline := bytes.IndexByte(s.pending, '\n')
		if newline < 0 {
			break
		}
		line := s.pending[:newline]
		s.pending = s.pending[newline+1:]
		s.handleLine(line)
	}
	return len(p), nil
}

// start sends the stream headers and the opening events to the client.
func (s *responsesStreamWriter) start() {
	if s.started {
		return
	}
	s.started = true
	header := s.client.Header()
	header.Set("Content-Type", "text/event-stream")
	header.Set("Cache-Control", "no-cache")
	header.Set("Connection", "keep-alive")
	header.Set("X-Accel-Buffering", "no")
	s.client.WriteHeader(http.StatusOK)
	s.emit("response.created", map[string]any{"response": s.envelope.object("in_progress", nil, nil, "")})
	s.emit("response.in_progress", map[string]any{"response": s.envelope.object("in_progress", nil, nil, "")})
}

// emit writes one server-sent event. Every event carries its type and a
// sequence number, and the event line repeats the type.
func (s *responsesStreamWriter) emit(eventType string, fields map[string]any) {
	fields["type"] = eventType
	fields["sequence_number"] = s.seq
	s.seq++
	payload, err := json.Marshal(fields)
	if err != nil {
		return
	}
	_, _ = s.client.Write([]byte("event: " + eventType + "\ndata: "))
	_, _ = s.client.Write(payload)
	_, _ = s.client.Write([]byte("\n\n"))
	s.Flush()
}

func (s *responsesStreamWriter) handleLine(line []byte) {
	text := strings.TrimSpace(string(line))
	if !strings.HasPrefix(text, "data:") {
		return
	}
	payload := strings.TrimSpace(strings.TrimPrefix(text, "data:"))
	if payload == "" {
		return
	}
	if payload == "[DONE]" {
		s.sawDone = true
		return
	}
	var chunk map[string]any
	if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
		return
	}
	s.handleChunk(chunk)
}

func (s *responsesStreamWriter) handleChunk(chunk map[string]any) {
	if failure, ok := chunk["error"].(map[string]any); ok {
		message, _ := failure["message"].(string)
		if message == "" {
			message = "the provider reported an error"
		}
		s.streamError = message
		return
	}
	if usage, ok := chunk["usage"].(map[string]any); ok && usage != nil {
		if body, err := json.Marshal(map[string]any{"usage": usage}); err == nil {
			parsed := parseOpenAIUsage(body)
			s.usage = &parsed
		}
	}
	choices, _ := chunk["choices"].([]any)
	if len(choices) == 0 {
		return
	}
	choice, _ := choices[0].(map[string]any)
	if choice == nil {
		return
	}
	if delta, ok := choice["delta"].(map[string]any); ok {
		if content, _ := delta["content"].(string); content != "" {
			s.textDelta(content)
		}
		if calls, ok := delta["tool_calls"].([]any); ok {
			for _, item := range calls {
				if call, ok := item.(map[string]any); ok {
					s.toolCallDelta(call)
				}
			}
		}
	}
	if reason, _ := choice["finish_reason"].(string); reason != "" {
		s.finishReason = reason
	}
}

func (s *responsesStreamWriter) textDelta(delta string) {
	if !s.messageOpen {
		s.messageOpen = true
		s.messageID = newResponsesID("msg")
		s.messageIndex = s.nextIndex
		s.nextIndex++
		s.messageText.Reset()
		item := responsesMessageItem(s.messageID, "", "", "in_progress")
		item["content"] = []any{}
		s.emit("response.output_item.added", map[string]any{"output_index": s.messageIndex, "item": item})
		s.emit("response.content_part.added", map[string]any{
			"item_id": s.messageID, "output_index": s.messageIndex, "content_index": 0,
			"part": map[string]any{"type": "output_text", "text": "", "annotations": []any{}, "logprobs": []any{}},
		})
	}
	s.messageText.WriteString(delta)
	s.emit("response.output_text.delta", map[string]any{
		"item_id": s.messageID, "output_index": s.messageIndex, "content_index": 0, "delta": delta, "logprobs": []any{},
	})
}

// closeMessage finishes the open text message, if there is one.
func (s *responsesStreamWriter) closeMessage() {
	if !s.messageOpen {
		return
	}
	s.messageOpen = false
	text := s.messageText.String()
	s.emit("response.output_text.done", map[string]any{
		"item_id": s.messageID, "output_index": s.messageIndex, "content_index": 0, "text": text, "logprobs": []any{},
	})
	s.emit("response.content_part.done", map[string]any{
		"item_id": s.messageID, "output_index": s.messageIndex, "content_index": 0,
		"part": map[string]any{"type": "output_text", "text": text, "annotations": []any{}, "logprobs": []any{}},
	})
	item := responsesMessageItem(s.messageID, text, "", "completed")
	s.items[s.messageIndex] = item
	s.emit("response.output_item.done", map[string]any{"output_index": s.messageIndex, "item": item})
}

func (s *responsesStreamWriter) toolCallDelta(delta map[string]any) {
	index := 0
	if v, ok := delta["index"].(float64); ok {
		index = int(v)
	}
	call := s.calls[index]
	if call == nil {
		// Text that came before a tool call is its own, finished, output item.
		s.closeMessage()
		call = &responsesStreamCall{itemID: newResponsesID("fc"), outputIndex: s.nextIndex}
		s.nextIndex++
		s.calls[index] = call
		s.callOrder = append(s.callOrder, index)
	}
	if id, _ := delta["id"].(string); id != "" && call.callID == "" {
		call.callID = id
	}
	fragment := ""
	if function, ok := delta["function"].(map[string]any); ok {
		if name, _ := function["name"].(string); name != "" && call.name == "" {
			call.name = name
		}
		fragment, _ = function["arguments"].(string)
	}
	if !call.announced && call.name != "" {
		s.announceCall(call)
	}
	if fragment == "" {
		return
	}
	call.arguments.WriteString(fragment)
	if call.announced {
		s.emit("response.function_call_arguments.delta", map[string]any{
			"item_id": call.itemID, "output_index": call.outputIndex, "delta": fragment,
		})
	}
}

// announceCall emits the event that introduces a function call. It waits for
// the function name, which some providers send after the first chunk, and
// then catches the client up on any arguments already received.
func (s *responsesStreamWriter) announceCall(call *responsesStreamCall) {
	call.announced = true
	if call.callID == "" {
		call.callID = newResponsesID("call")
	}
	s.emit("response.output_item.added", map[string]any{
		"output_index": call.outputIndex,
		"item":         responsesFunctionCallItem(call.itemID, call.callID, call.name, "", "in_progress"),
	})
	if buffered := call.arguments.String(); buffered != "" {
		s.emit("response.function_call_arguments.delta", map[string]any{
			"item_id": call.itemID, "output_index": call.outputIndex, "delta": buffered,
		})
	}
}

// finish is called after the chat handler returns. It closes every open
// output item and sends the final event, or, if no stream was ever started,
// passes the chat handler's error to the client.
func (s *responsesStreamWriter) finish() {
	if !s.started {
		status := s.status
		if status < 400 {
			status = http.StatusBadGateway
		}
		if s.plain.Len() == 0 {
			openAIError(s.client, status, "the provider returned no response", "provider_error")
			return
		}
		writeCapturedError(s.client, status, s.plain.Bytes())
		return
	}
	if len(s.pending) > 0 {
		s.handleLine(s.pending)
		s.pending = nil
	}
	s.closeMessage()
	for _, index := range s.callOrder {
		call := s.calls[index]
		if !call.announced {
			s.announceCall(call)
		}
		arguments := call.arguments.String()
		s.emit("response.function_call_arguments.done", map[string]any{
			"item_id": call.itemID, "output_index": call.outputIndex, "arguments": arguments,
		})
		item := responsesFunctionCallItem(call.itemID, call.callID, call.name, arguments, "completed")
		s.items[call.outputIndex] = item
		s.emit("response.output_item.done", map[string]any{"output_index": call.outputIndex, "item": item})
	}

	indexes := make([]int, 0, len(s.items))
	for index := range s.items {
		indexes = append(indexes, index)
	}
	sort.Ints(indexes)
	output := make([]any, 0, len(indexes))
	for _, index := range indexes {
		output = append(output, s.items[index])
	}

	if s.streamError == "" && s.finishReason == "" && !s.sawDone {
		s.streamError = "the provider stream ended before the response was complete"
	}
	if s.streamError != "" {
		response := s.envelope.object("failed", output, s.usage, "")
		response["error"] = map[string]any{"code": "server_error", "message": s.streamError}
		s.emit("response.failed", map[string]any{"response": response})
		return
	}
	status, incompleteReason := responsesStatusForFinish(s.finishReason)
	eventType := "response.completed"
	if status == "incomplete" {
		eventType = "response.incomplete"
	}
	s.emit(eventType, map[string]any{"response": s.envelope.object(status, output, s.usage, incompleteReason)})
}
