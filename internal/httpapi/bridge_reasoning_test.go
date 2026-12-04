package httpapi

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/robert-mcdermott/phlox-gw/internal/store"
)

// streamAsAnthropic translates an OpenAI-style stream and returns the
// Anthropic events written to the client.
func streamAsAnthropic(t *testing.T, chunks ...string) string {
	t.Helper()
	var upstream strings.Builder
	for _, chunk := range chunks {
		upstream.WriteString("data: " + chunk + "\n\n")
	}
	upstream.WriteString("data: [DONE]\n\n")
	recorder := httptest.NewRecorder()
	route := store.RoutedModel{Model: store.Model{Route: "reasoning/model"}}
	if _, _, err := proxyOpenAIStreamAsAnthropic(recorder, strings.NewReader(upstream.String()), route, 0, store.GuardrailPolicy{}); err != nil {
		t.Fatalf("proxyOpenAIStreamAsAnthropic: %v", err)
	}
	return recorder.Body.String()
}

// streamedText joins the text deltas of an Anthropic event stream.
func streamedText(t *testing.T, events string) string {
	t.Helper()
	var text strings.Builder
	for _, line := range strings.Split(events, "\n") {
		payload, ok := strings.CutPrefix(line, "data: ")
		if !ok {
			continue
		}
		var event struct {
			Delta struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"delta"`
		}
		if err := json.Unmarshal([]byte(payload), &event); err != nil {
			t.Fatalf("event is not JSON: %v: %s", err, payload)
		}
		if event.Delta.Type == "text_delta" {
			text.WriteString(event.Delta.Text)
		}
	}
	return text.String()
}

func delta(fields string) string {
	return `{"choices":[{"index":0,"delta":{` + fields + `},"finish_reason":null}]}`
}

func TestAnthropicStreamKeepsReasoningOutOfTheAnswer(t *testing.T) {
	for _, key := range []string{"reasoning", "reasoning_content"} {
		events := streamAsAnthropic(t,
			delta(`"role":"assistant"`),
			delta(`"`+key+`":"The user wants one word. "`),
			delta(`"`+key+`":"I will answer ok."`),
			delta(`"content":"o"`),
			delta(`"content":"k","`+key+`":" Done."`),
		)
		if got := streamedText(t, events); got != "ok" {
			t.Errorf("%s: streamed text = %q; want %q\n%s", key, got, "ok", events)
		}
		if strings.Contains(events, "The user wants") {
			t.Errorf("%s: the stream carries the reasoning:\n%s", key, events)
		}
	}
}

func TestAnthropicStreamUsesReasoningWhenThereIsNoOtherOutput(t *testing.T) {
	events := streamAsAnthropic(t,
		delta(`"role":"assistant"`),
		delta(`"reasoning":"po"`),
		delta(`"reasoning":"ng"`),
	)
	if got := streamedText(t, events); got != "pong" {
		t.Fatalf("streamed text = %q; want %q\n%s", got, "pong", events)
	}
	// One text block, opened and closed, before the message ends.
	for _, want := range []string{`"content_block":{"text":"","type":"text"}`, "event: content_block_stop", "event: message_stop"} {
		if !strings.Contains(events, want) {
			t.Errorf("stream lacks %s:\n%s", want, events)
		}
	}
}

func TestAnthropicStreamDropsReasoningBeforeAToolCall(t *testing.T) {
	events := streamAsAnthropic(t,
		delta(`"reasoning":"I should read the file."`),
		delta(`"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"Read","arguments":"{}"}}]`),
		delta(`"reasoning":" Still thinking."`),
	)
	if got := streamedText(t, events); got != "" {
		t.Fatalf("streamed text = %q; want none\n%s", got, events)
	}
	if !strings.Contains(events, `"name":"Read"`) || strings.Contains(events, "read the file") {
		t.Fatalf("unexpected stream:\n%s", events)
	}
}

func TestAnthropicStreamPingsWhileOnlyReasoningArrives(t *testing.T) {
	recorder := httptest.NewRecorder()
	state := &anthropicOpenAIStreamState{w: recorder, textBlockIndex: -1, toolBlocks: map[int]*anthropicOpenAIStreamToolBlock{}}
	if err := state.writeMessageStart(); err != nil {
		t.Fatal(err)
	}
	if err := state.writeReasoning("thinking"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(recorder.Body.String(), "event: ping") {
		t.Fatalf("pinged right after another event:\n%s", recorder.Body.String())
	}
	// Nothing has been written for longer than the interval.
	state.lastWrite = time.Now().Add(-2 * reasoningPingInterval)
	if err := state.writeReasoning(" more"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(recorder.Body.String(), "event: ping\ndata: {\"type\":\"ping\"}\n\n"); got != 1 {
		t.Fatalf("pings = %d; want 1\n%s", got, recorder.Body.String())
	}
	if err := state.writeReasoning(" and more"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(recorder.Body.String(), "event: ping"); got != 1 {
		t.Fatalf("pings = %d; want still 1", got)
	}
	if got := state.reasoning.String(); got != "thinking more and more" {
		t.Fatalf("held reasoning = %q", got)
	}
}

func TestAnthropicStreamBoundsHeldReasoning(t *testing.T) {
	state := &anthropicOpenAIStreamState{w: httptest.NewRecorder(), lastWrite: time.Now()}
	chunk := strings.Repeat("x", maxHeldReasoningBytes/2+1)
	for i := 0; i < 4; i++ {
		if err := state.writeReasoning(chunk); err != nil {
			t.Fatal(err)
		}
	}
	if state.reasoning.Len() > maxHeldReasoningBytes {
		t.Fatalf("held %d bytes; the limit is %d", state.reasoning.Len(), maxHeldReasoningBytes)
	}
}

func TestAnthropicResponseUsesReasoningOnlyWhenThereIsNoOtherOutput(t *testing.T) {
	route := store.RoutedModel{Model: store.Model{Route: "reasoning/model"}}
	cases := []struct {
		name    string
		message string
		want    string // the content blocks, as "type:value" joined by ","
	}{
		{"an answer and reasoning", `{"role":"assistant","content":"ok","reasoning":"The user wants one word."}`, "text:ok"},
		{"reasoning alone", `{"role":"assistant","content":"","reasoning":"pong"}`, "text:pong"},
		{"reasoning_content alone", `{"role":"assistant","content":null,"reasoning_content":"pong"}`, "text:pong"},
		{"reasoning and a tool call", `{"role":"assistant","content":"","reasoning":"I should read the file.","tool_calls":[{"id":"call_1","type":"function","function":{"name":"Read","arguments":"{}"}}]}`, "tool_use:Read"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := `{"id":"c1","choices":[{"index":0,"message":` + tc.message + `,"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`
			out, err := anthropicResponseFromOpenAI(route, []byte(body))
			if err != nil {
				t.Fatalf("anthropicResponseFromOpenAI: %v", err)
			}
			var response struct {
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
					Name string `json:"name"`
				} `json:"content"`
			}
			if err := json.Unmarshal(out, &response); err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, block := range response.Content {
				got = append(got, block.Type+":"+block.Text+block.Name)
			}
			if strings.Join(got, ",") != tc.want {
				t.Fatalf("content = %q; want %q", got, tc.want)
			}
		})
	}
}
