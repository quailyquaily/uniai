package oaicompat

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	openai "github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"github.com/quailyquaily/uniai/chat"
)

func TestEnsureChatCompletionStreamIncludesUsage(t *testing.T) {
	params := openai.ChatCompletionNewParams{
		StreamOptions: openai.ChatCompletionStreamOptionsParam{
			IncludeObfuscation: openai.Bool(false),
			IncludeUsage:       openai.Bool(false),
		},
	}

	ensureChatCompletionStreamIncludesUsage(&params)

	if !params.StreamOptions.IncludeUsage.Valid() || !params.StreamOptions.IncludeUsage.Value {
		t.Fatalf("expected include_usage=true, got %#v", params.StreamOptions.IncludeUsage)
	}
	if !params.StreamOptions.IncludeObfuscation.Valid() || params.StreamOptions.IncludeObfuscation.Value {
		t.Fatalf("expected include_obfuscation to stay false, got %#v", params.StreamOptions.IncludeObfuscation)
	}
}

func TestChatCompletionToResultReadsTopLevelCachedTokensFallback(t *testing.T) {
	var resp openai.ChatCompletion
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
}

func TestChatStreamExposesRawChunks(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		writeSSE(t, w, `{"id":"chatcmpl_test","object":"chat.completion.chunk","created":0,"model":"gpt-test","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"think "},"finish_reason":null}]}`)
		writeSSE(t, w, `{"id":"chatcmpl_test","object":"chat.completion.chunk","created":0,"model":"gpt-test","choices":[{"index":0,"delta":{"reasoning_content":"first","content":"hello"},"finish_reason":null}]}`)
		writeSSE(t, w, `{"id":"chatcmpl_test","object":"chat.completion.chunk","created":0,"model":"gpt-test","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`)
		writeSSE(t, w, `{"id":"chatcmpl_test","object":"chat.completion.chunk","created":0,"model":"gpt-test","choices":[],"usage":{"prompt_tokens":2,"completion_tokens":1,"total_tokens":3,"custom_usage_tokens":99}}`)
		if _, err := fmt.Fprint(w, "data: [DONE]\n\n"); err != nil {
			t.Fatalf("write done: %v", err)
		}
	}))
	defer server.Close()

	client := openai.NewClient(
		option.WithAPIKey("test-key"),
		option.WithBaseURL(server.URL+"/v1"),
	)
	messages, err := ToMessages([]chat.Message{chat.User("hello")}, "gpt-test")
	if err != nil {
		t.Fatalf("messages: %v", err)
	}
	params := openai.ChatCompletionNewParams{
		Model:    openai.ChatModel("gpt-test"),
		Messages: messages,
	}

	var deltaRaw openai.ChatCompletionChunk
	var doneEvent chat.StreamEvent
	var contentEvents []string
	result, err := ChatStream(context.Background(), &client, params, true, func(ev chat.StreamEvent) error {
		if ev.ReasoningDelta != nil {
			contentEvents = append(contentEvents, "reasoning:"+ev.ReasoningDelta.Delta)
		}
		if ev.Delta == "hello" {
			contentEvents = append(contentEvents, "text:"+ev.Delta)
			chunk, ok := ev.Raw.(openai.ChatCompletionChunk)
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

	if !strings.Contains(deltaRaw.RawJSON(), `"content":"hello"`) {
		t.Fatalf("expected raw delta chunk, got %q", deltaRaw.RawJSON())
	}
	if len(result.Messages) != 1 || result.Messages[0].ReasoningContent != "think first" {
		t.Fatalf("unexpected replay messages: %#v", result.Messages)
	}
	if len(result.Reasoning.Blocks) != 1 || result.Reasoning.Blocks[0].Type != "thinking" || result.Reasoning.Blocks[0].Text != "think first" {
		t.Fatalf("unexpected normalized reasoning: %#v", result.Reasoning)
	}
	var blocking openai.ChatCompletion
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
	doneChunks, ok := doneEvent.Raw.([]openai.ChatCompletionChunk)
	if !ok {
		t.Fatalf("done raw type = %T", doneEvent.Raw)
	}
	resultChunks, ok := result.Raw.([]openai.ChatCompletionChunk)
	if !ok {
		t.Fatalf("result raw type = %T", result.Raw)
	}
	if len(doneChunks) != 4 || len(resultChunks) != 4 {
		t.Fatalf("expected 4 raw chunks, got done=%d result=%d", len(doneChunks), len(resultChunks))
	}
	last := doneChunks[len(doneChunks)-1]
	if !strings.Contains(last.RawJSON(), `"custom_usage_tokens":99`) {
		t.Fatalf("expected final raw usage chunk to keep extension fields, got %q", last.RawJSON())
	}
	if !strings.Contains(last.Usage.RawJSON(), `"custom_usage_tokens":99`) {
		t.Fatalf("expected raw usage to keep extension fields, got %q", last.Usage.RawJSON())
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

	client := openai.NewClient(
		option.WithAPIKey("test-key"),
		option.WithBaseURL(server.URL+"/v1"),
	)
	messages, err := ToMessages([]chat.Message{chat.User("hello")}, "gpt-test")
	if err != nil {
		t.Fatalf("messages: %v", err)
	}
	params := openai.ChatCompletionNewParams{
		Model:    openai.ChatModel("gpt-test"),
		Messages: messages,
	}

	var reasoningEvents int
	result, err := ChatStream(context.Background(), &client, params, false, func(ev chat.StreamEvent) error {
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

	client := openai.NewClient(
		option.WithAPIKey("test-key"),
		option.WithBaseURL(server.URL+"/v1"),
	)
	messages, err := ToMessages([]chat.Message{chat.User("read README")}, "gpt-test")
	if err != nil {
		t.Fatalf("messages: %v", err)
	}
	params := openai.ChatCompletionNewParams{
		Model:    openai.ChatModel("gpt-test"),
		Messages: messages,
	}

	var toolDeltas []chat.ToolCallDelta
	result, err := ChatStream(context.Background(), &client, params, false, func(ev chat.StreamEvent) error {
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

	client := openai.NewClient(
		option.WithAPIKey("test-key"),
		option.WithBaseURL(server.URL+"/v1"),
	)
	messages, err := ToMessages([]chat.Message{chat.User("read README")}, "gpt-test")
	if err != nil {
		t.Fatalf("messages: %v", err)
	}
	params := openai.ChatCompletionNewParams{
		Model:    openai.ChatModel("gpt-test"),
		Messages: messages,
	}

	var toolDeltas []chat.ToolCallDelta
	result, err := ChatStream(context.Background(), &client, params, false, func(ev chat.StreamEvent) error {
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

	client := openai.NewClient(option.WithAPIKey("test-key"), option.WithBaseURL(server.URL+"/v1"))
	var deltas, reasoning []string
	var toolDeltas []chat.ToolCallDelta
	result, err := ChatStream(context.Background(), &client, openai.ChatCompletionNewParams{Model: "seed-test"}, true, func(ev chat.StreamEvent) error {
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

// The SDK accumulator rejects a frame whose id changed; the stream parser's
// state for a choice it never recorded is still returned.
func TestChatStreamKeepsChoiceStateTheAccumulatorDropped(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		writeSSE(t, w, `{"id":"a","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"role":"assistant","content":"hi"},"finish_reason":"stop"}]}`)
		writeSSE(t, w, `{"id":"b","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":1,"delta":{"encrypted_content":"enc-1","tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"f","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	client := openai.NewClient(option.WithAPIKey("k"), option.WithBaseURL(server.URL+"/v1"))
	result, err := ChatStream(context.Background(), &client, openai.ChatCompletionNewParams{Model: "m"}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Messages) != 2 || result.Messages[0].Content != "hi" || result.Messages[0].EncryptedContent != "" {
		t.Fatalf("messages: %#v", result.Messages)
	}
	if msg := result.Messages[1]; msg.EncryptedContent != "enc-1" || len(msg.ToolCalls) != 1 || msg.ToolCalls[0].ID != "call_1" {
		t.Fatalf("dropped choice state lost: %#v", msg)
	}
	if len(result.ToolCalls) != 1 || result.ToolCalls[0].ID != "call_1" {
		t.Fatalf("tool calls: %#v", result.ToolCalls)
	}
}

// A choice restored from a frame the SDK accumulator dropped keeps its own
// text with its ciphertext, and an appended content frame for a choice the
// accumulator did record is kept too.
func TestChatStreamKeepsContentTheAccumulatorDropped(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		writeSSE(t, w, `{"id":"a","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"role":"assistant","content":"A"},"finish_reason":null}]}`)
		writeSSE(t, w, `{"id":"b","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":1,"delta":{"role":"assistant","content":"B","encrypted_content":"eB"},"finish_reason":"stop"}]}`)
		writeSSE(t, w, `{"id":"b","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"content":"2"},"finish_reason":"length"}]}`)
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	client := openai.NewClient(option.WithAPIKey("k"), option.WithBaseURL(server.URL+"/v1"))
	result, err := ChatStream(context.Background(), &client, openai.ChatCompletionNewParams{Model: "m"}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Messages) != 2 {
		t.Fatalf("messages: %#v", result.Messages)
	}
	if msg := result.Messages[0]; msg.Content != "A2" {
		t.Fatalf("choice 0 lost a dropped frame's text: %#v", msg)
	}
	if msg := result.Messages[1]; msg.Content != "B" || msg.EncryptedContent != "eB" {
		t.Fatalf("restored choice lost its text: %#v", msg)
	}
	if result.Text != "A2B" || result.FinishReason != "length" {
		t.Fatalf("text = %q, finish = %q", result.Text, result.FinishReason)
	}
}

// The SDK accumulator drops frame 2 (its id changed), so choice 1 exists only
// in the stream parser's state. The restored message keeps its text with its
// ciphertext rather than carrying eB with empty content.
func TestChatStreamRestoresDroppedChoiceText(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		writeSSE(t, w, `{"id":"a","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"role":"assistant","content":"A"},"finish_reason":"stop"}]}`)
		writeSSE(t, w, `{"id":"b","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":1,"delta":{"role":"assistant","content":"B","encrypted_content":"eB"},"finish_reason":"stop"}]}`)
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	client := openai.NewClient(option.WithAPIKey("k"), option.WithBaseURL(server.URL+"/v1"))
	result, err := ChatStream(context.Background(), &client, openai.ChatCompletionNewParams{Model: "m"}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Messages) != 2 {
		t.Fatalf("messages: %#v", result.Messages)
	}
	if msg := result.Messages[0]; msg.Content != "A" || msg.EncryptedContent != "" {
		t.Errorf("choice 0: %#v", msg)
	}
	if msg := result.Messages[1]; msg.Content != "B" || msg.EncryptedContent != "eB" {
		t.Errorf("restored choice 1 = content %q, ciphertext %q; want B, eB", msg.Content, msg.EncryptedContent)
	}
	if result.Text != "AB" {
		t.Errorf("text = %q, want AB", result.Text)
	}
}

// A tool call carried only by a frame the SDK accumulator drops is merged in
// by its tool-call index; the calls the accumulator kept stay in place.
func TestChatStreamKeepsToolCallTheAccumulatorDropped(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		writeSSE(t, w, `{"id":"a","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"c0","type":"function","function":{"name":"f0","arguments":"{}"}}]},"finish_reason":null}]}`)
		writeSSE(t, w, `{"id":"b","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"c1","type":"function","function":{"name":"f1","arguments":"{\"x\":1}"}}]},"finish_reason":"tool_calls"}]}`)
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	client := openai.NewClient(option.WithAPIKey("k"), option.WithBaseURL(server.URL+"/v1"))
	result, err := ChatStream(context.Background(), &client, openai.ChatCompletionNewParams{Model: "m"}, false, nil)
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

func TestMergeStreamToolCallsByIndex(t *testing.T) {
	sdk := []openai.ChatCompletionMessageToolCallUnion{
		{ID: "c0", Type: "function", Function: openai.ChatCompletionMessageFunctionToolCallFunction{Name: "f0f0", Arguments: "{}"}},
		{},
		{ID: "c2", Type: "function", Function: openai.ChatCompletionMessageFunctionToolCallFunction{Name: "f2", Arguments: "{}"}},
	}
	local := []streamToolCallState{
		{ID: "c0", Type: "function", Name: "f0", Arguments: "{}"},
		{ID: "c1", Name: "f1", Arguments: "{}"},
	}
	got := mergeStreamToolCalls(sdk, local)
	var ids, names []string
	for _, call := range got {
		ids = append(ids, call.ID)
		names = append(names, call.Function.Name)
	}
	if !reflect.DeepEqual(ids, []string{"c0", "c1", "c2"}) || !reflect.DeepEqual(names, []string{"f0", "f1", "f2"}) {
		t.Fatalf("merged = %#v", got)
	}
}

// A multi-choice result lists each choice with its own message and finish
// reason; a single-choice result has no Choices.

// A multi-choice result lists each choice with its own message and finish
// reason; a single-choice result has no Choices.
func TestChatCompletionToResultListsChoices(t *testing.T) {
	var resp openai.ChatCompletion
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
