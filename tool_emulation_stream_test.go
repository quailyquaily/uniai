package uniai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/quailyquaily/uniai/chat"
)

func emulationTestServer(t *testing.T, calls *int, contents ...string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*calls++
		if *calls > len(contents) {
			t.Errorf("unexpected request %d", *calls)
			http.Error(w, "unexpected", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "chatcmpl", "object": "chat.completion", "model": "gpt-4.1-mini",
			"choices": []map[string]any{{
				"index":         0,
				"message":       map[string]any{"role": "assistant", "content": contents[*calls-1]},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{"prompt_tokens": 5, "completion_tokens": 1, "total_tokens": 6},
		})
	}))
	t.Cleanup(server.Close)
	return server
}

func TestChatToolEmulationStreamEndsWithDoneForToolCalls(t *testing.T) {
	for _, mode := range []ToolsEmulationMode{ToolsEmulationForce, ToolsEmulationFallback} {
		t.Run(string(mode), func(t *testing.T) {
			var calls int
			contents := []string{"JSON_BEGIN\n{\"tools\":[{\"tool\":\"get_weather\",\"arguments\":{\"city\":\"Tokyo\"}}]}\nJSON_END"}
			if mode == ToolsEmulationFallback {
				contents = append([]string{"native answer without a tool call"}, contents...)
			}
			server := emulationTestServer(t, &calls, contents...)
			client := New(Config{Provider: "openai", OpenAIAPIKey: "k", OpenAIAPIBase: server.URL + "/v1", OpenAIModel: "gpt-4.1-mini"})

			var events []chat.StreamEvent
			resp, err := client.Chat(context.Background(),
				WithMessages(chat.User("weather in Tokyo?")),
				WithTools([]Tool{FunctionTool("get_weather", "Get weather", []byte(`{"type":"object"}`))}),
				WithToolsEmulationMode(mode),
				WithOnStream(func(ev chat.StreamEvent) error { events = append(events, ev); return nil }),
			)
			if err != nil {
				t.Fatalf("chat: %v", err)
			}
			if len(resp.ToolCalls) != 1 || resp.FinishReason != "tool_calls" {
				t.Fatalf("unexpected result: calls=%#v finish=%q", resp.ToolCalls, resp.FinishReason)
			}
			if len(events) != 2 {
				t.Fatalf("expected a tool call delta and a Done event, got %d events", len(events))
			}
			delta := events[0].ToolCallDelta
			if delta == nil || delta.Name != "get_weather" || delta.ID != resp.ToolCalls[0].ID || delta.ArgsChunk != `{"city":"Tokyo"}` {
				t.Fatalf("unexpected tool call delta: %#v", delta)
			}
			done := events[1]
			if !done.Done || done.FinishReason != "tool_calls" || done.Usage == nil || done.Usage.InputTokens != resp.Usage.InputTokens {
				t.Fatalf("unexpected final event: %#v", done)
			}
		})
	}
}

func TestChatToolEmulationSkipsDecisionWhenToolChoiceNone(t *testing.T) {
	for _, mode := range []ToolsEmulationMode{ToolsEmulationForce, ToolsEmulationFallback} {
		t.Run(string(mode), func(t *testing.T) {
			var calls int
			server := emulationTestServer(t, &calls, "plain answer")
			client := New(Config{Provider: "openai", OpenAIAPIKey: "k", OpenAIAPIBase: server.URL + "/v1", OpenAIModel: "gpt-4.1-mini"})
			resp, err := client.Chat(context.Background(),
				WithMessages(chat.User("hello")),
				WithTools([]Tool{FunctionTool("get_weather", "Get weather", []byte(`{"type":"object"}`))}),
				WithToolChoice(chat.ToolChoiceNone()),
				WithToolsEmulationMode(mode),
			)
			if err != nil {
				t.Fatalf("chat: %v", err)
			}
			if calls != 1 || resp.Text != "plain answer" {
				t.Fatalf("expected one request answering directly, got %d requests and %q", calls, resp.Text)
			}
		})
	}
}
