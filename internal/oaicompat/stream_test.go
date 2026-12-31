package oaicompat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quailyquaily/uniai/chat"
)

func newTestClient(baseURL string) *Client {
	headers := make(http.Header)
	headers.Set("Authorization", "Bearer test-key")
	return &Client{
		BaseURL:    baseURL,
		Headers:    headers,
		HTTPClient: DefaultHTTPClient(),
		MaxRetries: DefaultMaxRetries,
	}
}

func TestEnsureChatCompletionStreamIncludesUsage(t *testing.T) {
	params := ChatParams{
		StreamOptions: &StreamOptionsParam{
			IncludeObfuscation: Bool(false),
			IncludeUsage:       Bool(false),
		},
	}

	ensureChatCompletionStreamIncludesUsage(&params)

	if params.StreamOptions == nil || params.StreamOptions.IncludeUsage == nil || !*params.StreamOptions.IncludeUsage {
		t.Fatalf("expected include_usage=true, got %#v", params.StreamOptions)
	}
	if params.StreamOptions.IncludeObfuscation == nil || *params.StreamOptions.IncludeObfuscation {
		t.Fatalf("expected include_obfuscation to stay false, got %#v", params.StreamOptions)
	}
}

func TestChatCompletionToResultReadsTopLevelCachedTokensFallback(t *testing.T) {
	var resp ChatCompletion
	if err := json.Unmarshal([]byte(`{
		"model": "kimi-k2.6",
		"choices": [
			{
				"message": {
					"role": "assistant",
					"content": "hello"
				}
			}
		],
		"usage": {
			"prompt_tokens": 10,
			"completion_tokens": 3,
			"total_tokens": 13,
			"cached_tokens": 7
		}
	}`), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}

	result := ChatCompletionToResult(&resp)
	if result.Usage.Cache.CachedInputTokens != 7 {
		t.Fatalf("unexpected cache usage: %#v", result.Usage.Cache)
	}
	raw, ok := result.Raw.(json.RawMessage)
	if !ok || !json.Valid(raw) {
		t.Fatalf("expected valid json.RawMessage on blocking result, got %T (%q)", result.Raw, raw)
	}
}

func TestChatStreamExposesRawChunks(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		var reqBody map[string]any
		if err := json.NewDecoder(r.Body).Decode(&reqBody); err != nil {
			t.Fatalf("decode stream request: %v", err)
		}
		if reqBody["stream"] != true {
			t.Fatalf("expected stream=true, got %#v", reqBody["stream"])
		}
		streamOpts, _ := reqBody["stream_options"].(map[string]any)
		if streamOpts["include_usage"] != true {
			t.Fatalf("expected stream_options.include_usage=true, got %#v", reqBody["stream_options"])
		}
		w.Header().Set("Content-Type", "text/event-stream")
		writeSSE(t, w, `{"id":"chatcmpl_test","object":"chat.completion.chunk","created":0,"model":"gpt-test","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"think "},"finish_reason":null}],"usage":null}`)
		writeSSE(t, w, `{"id":"chatcmpl_test","object":"chat.completion.chunk","created":0,"model":"gpt-test","choices":[{"index":0,"delta":{"reasoning_content":"first","content":"hello"},"finish_reason":null}]}`)
		writeSSE(t, w, `{"id":"chatcmpl_test","object":"chat.completion.chunk","created":0,"model":"gpt-test","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`)
		writeSSE(t, w, `{"id":"chatcmpl_test","object":"chat.completion.chunk","created":0,"model":"gpt-test","choices":[],"usage":{"prompt_tokens":2,"completion_tokens":1,"total_tokens":3,"custom_usage_tokens":99}}`)
		if _, err := fmt.Fprint(w, "data: [DONE]\n\n"); err != nil {
			t.Fatalf("write done: %v", err)
		}
	}))
	defer server.Close()

	client := newTestClient(server.URL + "/v1")
	messages, err := ToMessages([]chat.Message{chat.User("hello")}, "gpt-test")
	if err != nil {
		t.Fatalf("messages: %v", err)
	}
	params := ChatParams{
		Model:    "gpt-test",
		Messages: messages,
	}

	var deltaRaw json.RawMessage
	var doneEvent chat.StreamEvent
	var contentEvents []string
	result, err := ChatStream(context.Background(), client, params, true, func(ev chat.StreamEvent) error {
		if ev.ReasoningDelta != nil {
			contentEvents = append(contentEvents, "reasoning:"+ev.ReasoningDelta.Delta)
		}
		if ev.Delta == "hello" {
			contentEvents = append(contentEvents, "text:"+ev.Delta)
			chunk, ok := ev.Raw.(json.RawMessage)
			if !ok {
				t.Fatalf("delta raw type = %T", ev.Raw)
			}
			deltaRaw = chunk
		}
		if ev.Done {
			doneEvent = ev
		}
		return nil
	})
	if err != nil {
		t.Fatalf("chat stream: %v", err)
	}

	if !json.Valid(deltaRaw) || !strings.Contains(string(deltaRaw), `"content":"hello"`) {
		t.Fatalf("expected raw delta chunk JSON, got %q", string(deltaRaw))
	}
	if strings.HasPrefix(string(deltaRaw), "data:") || strings.HasSuffix(string(deltaRaw), "\n") {
		t.Fatalf("expected trimmed SSE JSON payload without data: prefix or trailing newline, got %q", string(deltaRaw))
	}
	if len(result.Messages) != 1 || result.Messages[0].ReasoningContent != "think first" {
		t.Fatalf("unexpected replay messages: %#v", result.Messages)
	}
	if len(result.Reasoning.Blocks) != 1 || result.Reasoning.Blocks[0].Type != "thinking" || result.Reasoning.Blocks[0].Text != "think first" {
		t.Fatalf("unexpected normalized reasoning: %#v", result.Reasoning)
	}
	var blocking ChatCompletion
	if err := json.Unmarshal([]byte(`{
		"model":"gpt-test",
		"choices":[{"message":{"role":"assistant","reasoning_content":"think first","content":"hello"}}]
	}`), &blocking); err != nil {
		t.Fatalf("decode blocking fixture: %v", err)
	}
	blockingResult := ChatCompletionToResult(&blocking)
	ApplyReasoningDetails(blockingResult)
	if blockingResult.Reasoning == nil || len(blockingResult.Reasoning.Blocks) != 1 || blockingResult.Reasoning.Blocks[0] != result.Reasoning.Blocks[0] {
		t.Fatalf("blocking and streaming reasoning differ: blocking=%#v streaming=%#v", blockingResult.Reasoning, result.Reasoning)
	}
	wantContentEvents := []string{"reasoning:think ", "reasoning:first", "text:hello"}
	if len(contentEvents) != len(wantContentEvents) {
		t.Fatalf("unexpected content events: %#v", contentEvents)
	}
	for i := range wantContentEvents {
		if contentEvents[i] != wantContentEvents[i] {
			t.Fatalf("content event %d = %q, want %q", i, contentEvents[i], wantContentEvents[i])
		}
	}
	doneChunks, ok := doneEvent.Raw.([]json.RawMessage)
	if !ok {
		t.Fatalf("done raw type = %T", doneEvent.Raw)
	}
	resultChunks, ok := result.Raw.([]json.RawMessage)
	if !ok {
		t.Fatalf("result raw type = %T", result.Raw)
	}
	if len(doneChunks) != 4 || len(resultChunks) != 4 {
		t.Fatalf("expected 4 raw chunks, got done=%d result=%d", len(doneChunks), len(resultChunks))
	}
	last := doneChunks[len(doneChunks)-1]
	if !json.Valid(last) || !strings.Contains(string(last), `"custom_usage_tokens":99`) {
		t.Fatalf("expected final raw usage chunk to keep extension fields, got %q", string(last))
	}
	if result.Usage.TotalTokens != 3 || doneEvent.Usage == nil || doneEvent.Usage.TotalTokens != 3 {
		t.Fatalf("unexpected usage: result=%#v done=%#v", result.Usage, doneEvent.Usage)
	}
}

func TestChatStreamPreservesReasoningWithoutEmittingDetailsWhenDisabled(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		writeSSE(t, w, `{"id":"chatcmpl_test","object":"chat.completion.chunk","created":0,"model":"gpt-test","choices":[{"index":0,"delta":{"reasoning_content":"private"},"finish_reason":null}]}`)
		writeSSE(t, w, `{"id":"chatcmpl_test","object":"chat.completion.chunk","created":0,"model":"gpt-test","choices":[{"index":0,"delta":{"content":"answer"},"finish_reason":null}]}`)
		if _, err := fmt.Fprint(w, "data: [DONE]\n\n"); err != nil {
			t.Fatalf("write done: %v", err)
		}
	}))
	defer server.Close()

	client := newTestClient(server.URL + "/v1")
	messages, err := ToMessages([]chat.Message{chat.User("hello")}, "gpt-test")
	if err != nil {
		t.Fatalf("messages: %v", err)
	}
	params := ChatParams{
		Model:    "gpt-test",
		Messages: messages,
	}

	var reasoningEvents int
	result, err := ChatStream(context.Background(), client, params, false, func(ev chat.StreamEvent) error {
		if ev.ReasoningDelta != nil {
			reasoningEvents++
		}
		return nil
	})
	if err != nil {
		t.Fatalf("chat stream: %v", err)
	}
	if reasoningEvents != 0 {
		t.Fatalf("reasoning events = %d, want 0", reasoningEvents)
	}
	if result.Reasoning != nil {
		t.Fatalf("reasoning details should stay nil: %#v", result.Reasoning)
	}
	if len(result.Messages) != 1 || result.Messages[0].ReasoningContent != "private" {
		t.Fatalf("reasoning replay was not preserved: %#v", result.Messages)
	}
}

func TestStreamToolCallNameDeltaNormalization(t *testing.T) {
	tests := []struct {
		name     string
		deltas   []string
		wantName string
		wantEmit string
	}{
		{
			name:     "standard fragments",
			deltas:   []string{"read", "_file"},
			wantName: "read_file",
			wantEmit: "read|_file",
		},
		{
			name:     "repeated full name",
			deltas:   []string{"read_file", "read_file", "read_file"},
			wantName: "read_file",
			wantEmit: "read_file||",
		},
		{
			name:     "cumulative name",
			deltas:   []string{"read", "read_file", "read_file"},
			wantName: "read_file",
			wantEmit: "read|_file|",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var call streamToolCallState
			emitted := make([]string, 0, len(tt.deltas))
			for _, delta := range tt.deltas {
				emitted = append(emitted, call.addNameDelta(delta))
			}
			if call.Name != tt.wantName {
				t.Fatalf("name = %q, want %q", call.Name, tt.wantName)
			}
			if got := strings.Join(emitted, "|"); got != tt.wantEmit {
				t.Fatalf("emitted deltas = %q, want %q", got, tt.wantEmit)
			}
		})
	}
}

func TestChatStreamNormalizesRepeatedFullToolCallNameDeltas(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		writeSSE(t, w, `{"id":"chatcmpl_tool","object":"chat.completion.chunk","created":0,"model":"gpt-test","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{\"path\""}}]},"finish_reason":null}]}`)
		writeSSE(t, w, `{"id":"chatcmpl_tool","object":"chat.completion.chunk","created":0,"model":"gpt-test","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"name":"read_file","arguments":":\"README.md\"}"}}]},"finish_reason":null}]}`)
		writeSSE(t, w, `{"id":"chatcmpl_tool","object":"chat.completion.chunk","created":0,"model":"gpt-test","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`)
		writeSSE(t, w, `{"id":"chatcmpl_tool","object":"chat.completion.chunk","created":0,"model":"gpt-test","choices":[],"usage":{"prompt_tokens":2,"completion_tokens":1,"total_tokens":3}}`)
		if _, err := fmt.Fprint(w, "data: [DONE]\n\n"); err != nil {
			t.Fatalf("write done: %v", err)
		}
	}))
	defer server.Close()

	client := newTestClient(server.URL + "/v1")
	messages, err := ToMessages([]chat.Message{chat.User("read README")}, "gpt-test")
	if err != nil {
		t.Fatalf("messages: %v", err)
	}
	params := ChatParams{
		Model:    "gpt-test",
		Messages: messages,
	}

	var toolDeltas []chat.ToolCallDelta
	result, err := ChatStream(context.Background(), client, params, false, func(ev chat.StreamEvent) error {
		if ev.ToolCallDelta != nil {
			toolDeltas = append(toolDeltas, *ev.ToolCallDelta)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("chat stream: %v", err)
	}

	if len(toolDeltas) != 2 {
		t.Fatalf("expected two tool call deltas, got %#v", toolDeltas)
	}
	if toolDeltas[0].Name != "read_file" || toolDeltas[1].Name != "" {
		t.Fatalf("unexpected normalized tool call name deltas: %#v", toolDeltas)
	}
	if len(result.ToolCalls) != 1 {
		t.Fatalf("expected one tool call, got %#v", result.ToolCalls)
	}
	call := result.ToolCalls[0]
	if call.ID != "call_1" || call.Function.Name != "read_file" {
		t.Fatalf("unexpected normalized tool call: %#v", call)
	}
	if call.Function.Arguments != `{"path":"README.md"}` {
		t.Fatalf("unexpected tool call arguments: %q", call.Function.Arguments)
	}
	if len(result.Messages) != 1 || len(result.Messages[0].ToolCalls) != 1 {
		t.Fatalf("expected replay message tool call, got %#v", result.Messages)
	}
	if result.Messages[0].ToolCalls[0].Function.Name != "read_file" {
		t.Fatalf("unexpected replay tool call name: %#v", result.Messages[0].ToolCalls[0])
	}
}

func TestChatStreamNormalizesNegativeToolCallIndexes(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		writeSSE(t, w, `{"id":"chatcmpl_tool","object":"chat.completion.chunk","created":0,"model":"gpt-test","choices":[{"index":-1,"delta":{"role":"assistant","tool_calls":[{"index":-1,"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{\"path\""}}]},"finish_reason":null}]}`)
		writeSSE(t, w, `{"id":"chatcmpl_tool","object":"chat.completion.chunk","created":0,"model":"gpt-test","choices":[{"index":-1,"delta":{"tool_calls":[{"index":-1,"function":{"arguments":":\"README.md\"}"}}]},"finish_reason":null}]}`)
		writeSSE(t, w, `{"id":"chatcmpl_tool","object":"chat.completion.chunk","created":0,"model":"gpt-test","choices":[{"index":-1,"delta":{},"finish_reason":"tool_calls"}]}`)
		writeSSE(t, w, `{"id":"chatcmpl_tool","object":"chat.completion.chunk","created":0,"model":"gpt-test","choices":[],"usage":{"prompt_tokens":2,"completion_tokens":1,"total_tokens":3}}`)
		if _, err := fmt.Fprint(w, "data: [DONE]\n\n"); err != nil {
			t.Fatalf("write done: %v", err)
		}
	}))
	defer server.Close()

	client := newTestClient(server.URL + "/v1")
	messages, err := ToMessages([]chat.Message{chat.User("read README")}, "gpt-test")
	if err != nil {
		t.Fatalf("messages: %v", err)
	}
	params := ChatParams{
		Model:    "gpt-test",
		Messages: messages,
	}

	var toolDeltas []chat.ToolCallDelta
	result, err := ChatStream(context.Background(), client, params, false, func(ev chat.StreamEvent) error {
		if ev.ToolCallDelta != nil {
			toolDeltas = append(toolDeltas, *ev.ToolCallDelta)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("chat stream: %v", err)
	}

	if len(toolDeltas) != 2 {
		t.Fatalf("expected two tool call deltas, got %#v", toolDeltas)
	}
	if toolDeltas[0].Index != 0 || toolDeltas[1].Index != 0 {
		t.Fatalf("negative tool call indexes should normalize to 0, got %#v", toolDeltas)
	}
	if len(result.ToolCalls) != 1 {
		t.Fatalf("expected one tool call, got %#v", result.ToolCalls)
	}
	call := result.ToolCalls[0]
	if call.ID != "call_1" || call.Function.Name != "read_file" || call.Function.Arguments != `{"path":"README.md"}` {
		t.Fatalf("unexpected tool call: %#v", call)
	}
	if result.Usage.TotalTokens != 3 {
		t.Fatalf("unexpected usage: %#v", result.Usage)
	}
}

func writeSSE(t *testing.T, w http.ResponseWriter, data string) {
	t.Helper()
	if _, err := fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
		t.Fatalf("write sse: %v", err)
	}
}

// Two choices arrive interleaved: in separate frames, out of order, and
// together in one frame. Reasoning, ciphertext, and tool calls stay with their
// own choice index, and a later full ciphertext replaces an earlier one.
func TestChatStreamKeepsInterleavedChoicesApart(t *testing.T) {
	frame := func(choices string) string {
		return `{"id":"chatcmpl_n2","object":"chat.completion.chunk","created":0,"model":"seed-test","choices":[` + choices + `]}`
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, data := range []string{
			frame(`{"index":1,"delta":{"role":"assistant","reasoning_content":"B1 ","encrypted_content":"enc-B"}}`),
			frame(`{"index":0,"delta":{"role":"assistant","reasoning_content":"A1 ","encrypted_content":"enc-A-stale"}}`),
			frame(`{"index":1,"delta":{"reasoning_content":"B2","content":"beta"}},{"index":0,"delta":{"reasoning_content":"A2","content":"alpha"}}`),
			frame(`{"index":0,"delta":{"encrypted_content":"enc-A-final","tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"get_a","arguments":"{\"a\":"}}]}}`),
			frame(`{"index":1,"delta":{"tool_calls":[{"index":0,"id":"call_b","type":"function","function":{"name":"get_b","arguments":"{\"b\":2}"}}]}}`),
			frame(`{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"1}"}}]},"finish_reason":"tool_calls"},{"index":1,"delta":{},"finish_reason":"tool_calls"}`),
		} {
			writeSSE(t, w, data)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	client := newTestClient(server.URL + "/v1")
	var deltas, reasoning []string
	var toolDeltas []chat.ToolCallDelta
	result, err := ChatStream(context.Background(), client, ChatParams{Model: "seed-test"}, true, func(ev chat.StreamEvent) error {
		if ev.Delta != "" {
			deltas = append(deltas, ev.Delta)
		}
		if ev.ReasoningDelta != nil {
			reasoning = append(reasoning, ev.ReasoningDelta.Delta)
		}
		if ev.ToolCallDelta != nil {
			toolDeltas = append(toolDeltas, *ev.ToolCallDelta)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// Stream events carry no choice index, so only choice 0 is emitted.
	if strings.Join(deltas, "|") != "alpha" || strings.Join(reasoning, "") != "A1 A2" || len(toolDeltas) != 2 || toolDeltas[0].ID != "call_a" {
		t.Fatalf("events mixed choices: deltas=%q reasoning=%q tools=%#v", deltas, reasoning, toolDeltas)
	}
	if len(result.Messages) != 2 {
		t.Fatalf("expected one message per choice, got %#v", result.Messages)
	}
	for i, want := range []struct {
		content, reasoning, encrypted, callID, name, args string
	}{
		{"alpha", "A1 A2", "enc-A-final", "call_a", "get_a", `{"a":1}`},
		{"beta", "B1 B2", "enc-B", "call_b", "get_b", `{"b":2}`},
	} {
		msg := result.Messages[i]
		if msg.Content != want.content || msg.ReasoningContent != want.reasoning || msg.EncryptedContent != want.encrypted {
			t.Errorf("choice %d replay fields: %#v", i, msg)
		}
		if len(msg.ToolCalls) != 1 || msg.ToolCalls[0].ID != want.callID || msg.ToolCalls[0].Function.Name != want.name || msg.ToolCalls[0].Function.Arguments != want.args {
			t.Errorf("choice %d tool calls: %#v", i, msg.ToolCalls)
		}
	}
	if len(result.ToolCalls) != 1 || result.ToolCalls[0].ID != "call_a" {
		t.Fatalf("top-level tool calls should be the first choice's: %#v", result.ToolCalls)
	}
	if result.Reasoning == nil || len(result.Reasoning.Blocks) != 2 || result.Reasoning.Blocks[1].Text != "B1 B2" {
		t.Fatalf("reasoning blocks: %#v", result.Reasoning)
	}

	// Replaying choice 1 sends only its own ciphertext.
	messages, err := ToMessages([]chat.Message{result.Messages[1]}, "seed-test")
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(messages)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"encrypted_content":"enc-B"`) || strings.Contains(string(data), "enc-A") || !strings.Contains(string(data), `"reasoning_content":"B1 B2"`) {
		t.Fatalf("choice 1 replay mixed ciphertexts: %s", data)
	}
}

// Frames whose chunk id changes mid-stream still preserve every choice's state.
func TestChatStreamKeepsChoiceStateAcrossChangedChunkIDs(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		writeSSE(t, w, `{"id":"a","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"role":"assistant","content":"hi"},"finish_reason":"stop"}]}`)
		writeSSE(t, w, `{"id":"b","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":1,"delta":{"encrypted_content":"enc-1","tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"f","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	client := newTestClient(server.URL + "/v1")
	result, err := ChatStream(context.Background(), client, ChatParams{Model: "m"}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Messages) != 2 || result.Messages[0].Content != "hi" || result.Messages[0].EncryptedContent != "" {
		t.Fatalf("messages: %#v", result.Messages)
	}
	if msg := result.Messages[1]; msg.EncryptedContent != "enc-1" || len(msg.ToolCalls) != 1 || msg.ToolCalls[0].ID != "call_1" {
		t.Fatalf("choice 1 state lost: %#v", msg)
	}
	if len(result.ToolCalls) != 1 || result.ToolCalls[0].ID != "call_1" {
		t.Fatalf("tool calls: %#v", result.ToolCalls)
	}
}

func TestChatStreamKeepsContentAcrossChangedChunkIDs(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		writeSSE(t, w, `{"id":"a","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"role":"assistant","content":"A"},"finish_reason":null}]}`)
		writeSSE(t, w, `{"id":"b","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":1,"delta":{"role":"assistant","content":"B","encrypted_content":"eB"},"finish_reason":"stop"}]}`)
		writeSSE(t, w, `{"id":"b","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"content":"2"},"finish_reason":"length"}]}`)
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	client := newTestClient(server.URL + "/v1")
	result, err := ChatStream(context.Background(), client, ChatParams{Model: "m"}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Messages) != 2 {
		t.Fatalf("messages: %#v", result.Messages)
	}
	if msg := result.Messages[0]; msg.Content != "A2" {
		t.Fatalf("choice 0 lost text: %#v", msg)
	}
	if msg := result.Messages[1]; msg.Content != "B" || msg.EncryptedContent != "eB" {
		t.Fatalf("choice 1 lost text: %#v", msg)
	}
	if result.Text != "A2B" || result.FinishReason != "length" {
		t.Fatalf("text = %q, finish = %q", result.Text, result.FinishReason)
	}
}

func TestChatStreamKeepsToolCallsByIndexAcrossChangedChunkIDs(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		writeSSE(t, w, `{"id":"a","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"c0","type":"function","function":{"name":"f0","arguments":"{}"}}]},"finish_reason":null}]}`)
		writeSSE(t, w, `{"id":"b","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"c1","type":"function","function":{"name":"f1","arguments":"{\"x\":1}"}}]},"finish_reason":"tool_calls"}]}`)
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	client := newTestClient(server.URL + "/v1")
	result, err := ChatStream(context.Background(), client, ChatParams{Model: "m"}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []chat.ToolCall{
		{ID: "c0", Type: "function", Function: chat.ToolCallFunction{Name: "f0", Arguments: "{}"}},
		{ID: "c1", Type: "function", Function: chat.ToolCallFunction{Name: "f1", Arguments: `{"x":1}`}},
	}
	if !reflect.DeepEqual(result.ToolCalls, want) {
		t.Fatalf("tool calls = %#v, want %#v", result.ToolCalls, want)
	}
	if len(result.Messages) != 1 || !reflect.DeepEqual(result.Messages[0].ToolCalls, want) {
		t.Fatalf("messages = %#v", result.Messages)
	}
}

func TestChatCompletionToResultListsChoices(t *testing.T) {
	var resp ChatCompletion
	if err := json.Unmarshal([]byte(`{"id":"x","object":"chat.completion","created":0,"model":"m","choices":[
		{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"A"}},
		{"index":1,"finish_reason":"tool_calls","message":{"role":"assistant","content":"","encrypted_content":"eB",
			"tool_calls":[{"id":"call_1","type":"function","function":{"name":"f","arguments":"{}"}}]}}]}`), &resp); err != nil {
		t.Fatal(err)
	}
	result := ChatCompletionToResult(&resp)
	if len(result.Choices) != 2 {
		t.Fatalf("choices: %#v", result.Choices)
	}
	if c := result.Choices[0]; c.Index != 0 || c.FinishReason != "stop" || c.Message.Content != "A" || len(c.Message.ToolCalls) != 0 {
		t.Fatalf("choice 0: %#v", c)
	}
	if c := result.Choices[1]; c.Index != 1 || c.FinishReason != "tool_calls" || c.Message.EncryptedContent != "eB" || len(c.Message.ToolCalls) != 1 {
		t.Fatalf("choice 1: %#v", c)
	}

	resp.Choices = resp.Choices[:1]
	if result := ChatCompletionToResult(&resp); result.Choices != nil {
		t.Fatalf("single choice listed: %#v", result.Choices)
	}
}

type tinyChunkReader struct {
	data []byte
	pos  int
	step int
}

func (r *tinyChunkReader) Read(p []byte) (int, error) {
	if r.pos >= len(r.data) {
		return 0, io.EOF
	}
	n := min(len(p), r.step, len(r.data)-r.pos)
	copy(p, r.data[r.pos:r.pos+n])
	r.pos += n
	return n, nil
}

func TestChatStreamFragmentedSSEAndRefusal(t *testing.T) {
	rawSSE := strings.Join([]string{
		": keepalive comment",
		"",
		"event: message",
		`data: {"id":"c1","model":"m","choices":[{"index":0,"delta":{"role":"assistant","refusal":"cannot "},"finish_reason":null}]}`,
		"",
		"data:",
		"",
		`data: {"id":"c1","model":"m","choices":[{"index":0,"delta":{"refusal":"assist"},"finish_reason":"stop"}]}`,
		"",
		"data: [DONE]",
		"",
	}, "\r\n")

	body := io.NopCloser(&tinyChunkReader{data: []byte(rawSSE), step: 3})
	result, err := ChatStreamFromResponse(&http.Response{StatusCode: 200, Body: body}, false, nil)
	if err != nil {
		t.Fatalf("fragmented stream failed: %v", err)
	}
	if result.FinishReason != "content_filter" {
		t.Fatalf("FinishReason = %q, want content_filter", result.FinishReason)
	}
	chunks, ok := result.Raw.([]json.RawMessage)
	if !ok || len(chunks) != 2 {
		t.Fatalf("expected 2 raw chunks, got %T len=%d", result.Raw, len(chunks))
	}
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestChatStreamRetriesBeforeFirstChunkButNeverAfterFirstChunk(t *testing.T) {
	t.Run("retries 429 and transport error before first chunk", func(t *testing.T) {
		var attempts atomic.Int32
		httpClient := &http.Client{
			Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
				n := attempts.Add(1)
				switch n {
				case 1:
					return nil, errors.New("temporary dial error")
				case 2:
					return &http.Response{
						StatusCode: http.StatusTooManyRequests,
						Header:     http.Header{"Content-Type": {"application/json"}, "Retry-After-Ms": {"1"}},
						Body:       io.NopCloser(strings.NewReader(`{"error":{"code":"rate_limit","message":"slow down"}}`)),
						Request:    req,
					}, nil
				default:
					ssePayload := "data: {\"id\":\"1\",\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": {"text/event-stream"}},
						Body:       io.NopCloser(strings.NewReader(ssePayload)),
						Request:    req,
					}, nil
				}
			}),
		}

		client := &Client{
			BaseURL:    "https://example.invalid/v1",
			HTTPClient: httpClient,
			MaxRetries: 2,
		}
		var deltas []string
		res, err := ChatStream(context.Background(), client, ChatParams{Model: "m"}, false, func(ev chat.StreamEvent) error {
			if ev.Delta != "" {
				deltas = append(deltas, ev.Delta)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("expected retry recovery, got %v", err)
		}
		if attempts.Load() != 3 || res.Text != "ok" || strings.Join(deltas, "") != "ok" {
			t.Fatalf("attempts=%d text=%q deltas=%v", attempts.Load(), res.Text, deltas)
		}
	})

	t.Run("does not retry after first stream chunk delivered", func(t *testing.T) {
		var attempts atomic.Int32
		httpClient := &http.Client{
			Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
				attempts.Add(1)
				pr, pw := io.Pipe()
				go func() {
					_, _ = io.WriteString(pw, "data: {\"id\":\"1\",\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"first\"},\"finish_reason\":null}]}\n\n")
					_ = pw.CloseWithError(errors.New("mid-stream connection reset"))
				}()
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"text/event-stream"}},
					Body:       pr,
					Request:    req,
				}, nil
			}),
		}

		client := &Client{
			BaseURL:    "https://example.invalid/v1",
			HTTPClient: httpClient,
			MaxRetries: 2,
		}
		var deltas []string
		var sawDone bool
		_, err := ChatStream(context.Background(), client, ChatParams{Model: "m"}, false, func(ev chat.StreamEvent) error {
			if ev.Delta != "" {
				deltas = append(deltas, ev.Delta)
			}
			if ev.Done {
				sawDone = true
			}
			return nil
		})
		if err == nil || !strings.Contains(err.Error(), "mid-stream connection reset") {
			t.Fatalf("expected mid-stream error, got %v", err)
		}
		if attempts.Load() != 1 {
			t.Fatalf("attempts = %d, want 1 (must not retry after first chunk)", attempts.Load())
		}
		if len(deltas) != 1 || deltas[0] != "first" || sawDone {
			t.Fatalf("deltas=%v sawDone=%t", deltas, sawDone)
		}
	})

	t.Run("context cancel aborts retry wait and mid-stream read", func(t *testing.T) {
		// 1. Cancel during long Retry-After sleep.
		var retryAttempts atomic.Int32
		ctxRetry, cancelRetry := context.WithCancel(context.Background())
		retryClient := &Client{
			BaseURL: "https://example.invalid/v1",
			HTTPClient: &http.Client{
				Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
					retryAttempts.Add(1)
					go func() {
						time.Sleep(10 * time.Millisecond)
						cancelRetry()
					}()
					return &http.Response{
						StatusCode: http.StatusTooManyRequests,
						Header:     http.Header{"Retry-After": {"60"}},
						Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"wait"}}`)),
						Request:    req,
					}, nil
				}),
			},
			MaxRetries: 2,
		}
		_, err := retryClient.PostJSON(ctxRetry, map[string]any{"model": "m"})
		if !errors.Is(err, context.Canceled) || retryAttempts.Load() != 1 {
			t.Fatalf("retry cancel: attempts=%d err=%v", retryAttempts.Load(), err)
		}

		// 2. Cancel during mid-stream SSE read.
		ctxStream, cancelStream := context.WithCancel(context.Background())
		streamClient := &Client{
			BaseURL: "https://example.invalid/v1",
			HTTPClient: &http.Client{
				Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
					pr, pw := io.Pipe()
					go func() {
						_, _ = io.WriteString(pw, "data: {\"id\":\"1\",\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"part\"},\"finish_reason\":null}]}\n\n")
					}()
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": {"text/event-stream"}},
						Body:       pr,
						Request:    req,
					}, nil
				}),
			},
			MaxRetries: 0,
		}
		var sawDone bool
		_, err = ChatStream(ctxStream, streamClient, ChatParams{Model: "m"}, false, func(ev chat.StreamEvent) error {
			if ev.Delta == "part" {
				cancelStream()
			}
			if ev.Done {
				sawDone = true
			}
			return nil
		})
		if !errors.Is(err, context.Canceled) || sawDone {
			t.Fatalf("stream cancel: sawDone=%t err=%v", sawDone, err)
		}
	})
}
