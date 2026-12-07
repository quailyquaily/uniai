package openai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	openai "github.com/openai/openai-go/v3"
	uniai "github.com/quailyquaily/uniai"
)

// A two-turn Ark tool call through CreateChatCompletion: the first response
// carries reasoning_content and encrypted_content, and the second request
// replays both on the assistant turn unchanged.
func TestCreateChatCompletionReplaysArkThinkingAcrossToolTurn(t *testing.T) {
	const encrypted = "gAAAAB+enc/opaque==<do-not-touch>"
	var bodies []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v3/chat/completions" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode: %v", err)
		}
		bodies = append(bodies, body)
		w.Header().Set("Content-Type", "application/json")
		if len(bodies) == 1 {
			_, _ = w.Write([]byte(`{"id":"021-1","object":"chat.completion","created":0,"model":"seed-2-0-lite-260428",
				"choices":[{"index":0,"finish_reason":"tool_calls","message":{"role":"assistant","content":"",
					"reasoning_content":"Summary: call get_weather.","encrypted_content":"gAAAAB+enc/opaque==<do-not-touch>",
					"tool_calls":[{"id":"call_ark_1","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"Beijing\"}"}}]}}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"021-2","object":"chat.completion","created":0,"model":"seed-2-0-lite-260428",
			"choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"3°C"}}]}`))
	}))
	defer server.Close()

	client := New(uniai.New(uniai.Config{Provider: "ark", OpenAIAPIKey: "ark-key", OpenAIAPIBase: server.URL + "/api/v3"}))
	tools := []openai.ChatCompletionToolUnionParam{openai.ChatCompletionFunctionTool(openai.FunctionDefinitionParam{Name: "get_weather"})}
	messages := []openai.ChatCompletionMessageParamUnion{openai.UserMessage("Weather in Beijing?")}

	first, err := client.CreateChatCompletion(context.Background(), openai.ChatCompletionNewParams{Model: "seed-2-0-lite-260428", Messages: messages, Tools: tools})
	if err != nil {
		t.Fatal(err)
	}
	msg := first.Choices[0].Message
	var fields struct {
		ReasoningContent string `json:"reasoning_content"`
		EncryptedContent string `json:"encrypted_content"`
	}
	if err := json.Unmarshal([]byte(msg.RawJSON()), &fields); err != nil {
		t.Fatalf("raw message: %v", err)
	}
	if fields.ReasoningContent != "Summary: call get_weather." || fields.EncryptedContent != encrypted {
		t.Fatalf("replay fields dropped from the response: %s", msg.RawJSON())
	}
	if _, ok := msg.JSON.ExtraFields["encrypted_content"]; !ok {
		t.Fatalf("encrypted_content not in extra fields: %#v", msg.JSON.ExtraFields)
	}
	if len(msg.ToolCalls) != 1 || msg.ToolCalls[0].ID != "call_ark_1" {
		t.Fatalf("tool calls: %#v", msg.ToolCalls)
	}

	messages = append(messages, AssistantMessageParam(msg), openai.ToolMessage(`{"temp_c":3}`, "call_ark_1"))
	second, err := client.CreateChatCompletion(context.Background(), openai.ChatCompletionNewParams{Model: "seed-2-0-lite-260428", Messages: messages, Tools: tools})
	if err != nil {
		t.Fatal(err)
	}
	if second.Choices[0].Message.Content != "3°C" {
		t.Fatalf("second turn: %#v", second.Choices[0].Message)
	}
	if len(bodies) != 2 {
		t.Fatalf("requests = %d", len(bodies))
	}
	sent, _ := bodies[1]["messages"].([]any)
	if len(sent) != 3 {
		t.Fatalf("second request messages: %#v", bodies[1]["messages"])
	}
	assistant, _ := sent[1].(map[string]any)
	if assistant["role"] != "assistant" || assistant["encrypted_content"] != encrypted ||
		assistant["reasoning_content"] != "Summary: call get_weather." || assistant["tool_calls"] == nil {
		t.Fatalf("assistant turn not replayed verbatim: %#v", assistant)
	}
	if tool, _ := sent[2].(map[string]any); tool["tool_call_id"] != "call_ark_1" {
		t.Fatalf("tool result not linked: %#v", sent[2])
	}
}

// With two choices, Result.Text concatenates them, so the returned message
// must take its content and replay fields from the same choice.
func TestCreateChatCompletionKeepsOneChoicePerMessage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"021","object":"chat.completion","created":0,"model":"seed-2-0-lite-260428","choices":[
			{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"A","reasoning_content":"sumA","encrypted_content":"encA"}},
			{"index":1,"finish_reason":"stop","message":{"role":"assistant","content":"B","reasoning_content":"sumB","encrypted_content":"encB"}}]}`))
	}))
	defer server.Close()

	client := New(uniai.New(uniai.Config{Provider: "ark", OpenAIAPIKey: "ark-key", OpenAIAPIBase: server.URL + "/api/v3"}))
	resp, err := client.CreateChatCompletion(context.Background(), openai.ChatCompletionNewParams{
		Model:    "seed-2-0-lite-260428",
		Messages: []openai.ChatCompletionMessageParamUnion{openai.UserMessage("hi")},
		N:        openai.Int(2),
	})
	if err != nil {
		t.Fatal(err)
	}
	var fields struct {
		Content          string `json:"content"`
		ReasoningContent string `json:"reasoning_content"`
		EncryptedContent string `json:"encrypted_content"`
	}
	if err := json.Unmarshal([]byte(resp.Choices[0].Message.RawJSON()), &fields); err != nil {
		t.Fatal(err)
	}
	if fields.Content != "A" || fields.ReasoningContent != "sumA" || fields.EncryptedContent != "encA" {
		t.Fatalf("message mixes choices: %+v", fields)
	}
}

// A Responses turn can return several assistant messages for one answer. The
// adapter returns one choice with all of the text and the tool calls.
func TestCreateChatCompletionKeepsWholeResponsesTurn(t *testing.T) {
	for _, tt := range []struct {
		name, output, wantContent, wantFinish string
		wantCalls                             int
	}{
		{
			name: "two text messages",
			output: `{"type":"message","id":"m1","role":"assistant","status":"completed","content":[{"type":"output_text","text":"A","annotations":[]}]},
				{"type":"message","id":"m2","role":"assistant","status":"completed","content":[{"type":"output_text","text":"B","annotations":[]}]}`,
			wantContent: "AB", wantFinish: "stop",
		},
		{
			name: "text and function call",
			output: `{"type":"message","id":"m1","role":"assistant","status":"completed","content":[{"type":"output_text","text":"A","annotations":[]}]},
				{"type":"function_call","id":"fc1","call_id":"call_1","name":"get_weather","arguments":"{}","status":"completed"}`,
			wantContent: "A", wantFinish: "tool_calls", wantCalls: 1,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/responses" {
					t.Errorf("unexpected path: %s", r.URL.Path)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"id":"resp_1","object":"response","created_at":0,"status":"completed","model":"gpt-4.1","output":[` + tt.output + `]}`))
			}))
			defer server.Close()

			client := New(uniai.New(uniai.Config{Provider: "openai_resp", OpenAIAPIKey: "k", OpenAIAPIBase: server.URL + "/v1"}))
			resp, err := client.CreateChatCompletion(context.Background(), openai.ChatCompletionNewParams{
				Model:    "gpt-4.1",
				Messages: []openai.ChatCompletionMessageParamUnion{openai.UserMessage("hi")},
				Tools:    []openai.ChatCompletionToolUnionParam{openai.ChatCompletionFunctionTool(openai.FunctionDefinitionParam{Name: "get_weather"})},
			})
			if err != nil {
				t.Fatal(err)
			}
			if len(resp.Choices) != 1 {
				t.Fatalf("choices = %d, want 1", len(resp.Choices))
			}
			choice := resp.Choices[0]
			if choice.Message.Content != tt.wantContent || len(choice.Message.ToolCalls) != tt.wantCalls || choice.FinishReason != tt.wantFinish {
				t.Fatalf("content %q, %d tool calls, finish %q; want %q, %d, %q",
					choice.Message.Content, len(choice.Message.ToolCalls), choice.FinishReason, tt.wantContent, tt.wantCalls, tt.wantFinish)
			}
		})
	}
}

// With n > 1, each Chat Completions choice keeps its own message, replay
// fields, and finish reason, so a caller that dispatches on the finish reason
// finds the tool call on the choice that made it.
func TestCreateChatCompletionKeepsFinishReasonWithItsChoice(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"021","object":"chat.completion","created":0,"model":"seed-2-0-lite-260428","choices":[
			{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"A","encrypted_content":"eA"}},
			{"index":1,"finish_reason":"tool_calls","message":{"role":"assistant","content":"","encrypted_content":"eB",
				"tool_calls":[{"id":"call_1","type":"function","function":{"name":"get_weather","arguments":"{}"}}]}}]}`))
	}))
	defer server.Close()

	client := New(uniai.New(uniai.Config{Provider: "ark", OpenAIAPIKey: "ark-key", OpenAIAPIBase: server.URL + "/api/v3"}))
	resp, err := client.CreateChatCompletion(context.Background(), openai.ChatCompletionNewParams{
		Model:    "seed-2-0-lite-260428",
		Messages: []openai.ChatCompletionMessageParamUnion{openai.UserMessage("hi")},
		Tools:    []openai.ChatCompletionToolUnionParam{openai.ChatCompletionFunctionTool(openai.FunctionDefinitionParam{Name: "get_weather"})},
		N:        openai.Int(2),
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, choice := range resp.Choices {
		var fields struct {
			EncryptedContent string `json:"encrypted_content"`
		}
		_ = json.Unmarshal([]byte(choice.Message.RawJSON()), &fields)
		hasCall := len(choice.Message.ToolCalls) > 0
		if hasCall != (choice.FinishReason == "tool_calls") {
			t.Fatalf("choice %d: finish %q with %d tool calls", choice.Index, choice.FinishReason, len(choice.Message.ToolCalls))
		}
		if want := map[bool]string{false: "eA", true: "eB"}[hasCall]; fields.EncryptedContent != want {
			t.Fatalf("choice %d: ciphertext %q, want %q", choice.Index, fields.EncryptedContent, want)
		}
	}
	if len(resp.Choices) != 2 || resp.Choices[0].Message.Content != "A" || resp.Choices[1].FinishReason != "tool_calls" {
		t.Fatalf("choices: %#v", resp.Choices)
	}
}

// OpenAI's max_completion_tokens caps answer plus reasoning. On Ark Seed
// models max_tokens caps only the answer, so the field is sent as
// max_completion_tokens; max_tokens stays max_tokens.
func TestCreateChatCompletionKeepsMaxCompletionTokensOnArk(t *testing.T) {
	for _, tt := range []struct {
		name          string
		params        openai.ChatCompletionNewParams
		want, without string
	}{
		{"max_completion_tokens", openai.ChatCompletionNewParams{MaxCompletionTokens: openai.Int(100)}, "max_completion_tokens", "max_tokens"},
		{"max_tokens", openai.ChatCompletionNewParams{MaxTokens: openai.Int(100)}, "max_tokens", "max_completion_tokens"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var body map[string]any
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewDecoder(r.Body).Decode(&body)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"id":"x","object":"chat.completion","created":0,"model":"seed-2-0-lite-260428","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"ok"}}]}`))
			}))
			defer server.Close()

			client := New(uniai.New(uniai.Config{Provider: "ark", OpenAIAPIKey: "ark-key", OpenAIAPIBase: server.URL + "/api/v3"}))
			params := tt.params
			params.Model = "seed-2-0-lite-260428"
			params.Messages = []openai.ChatCompletionMessageParamUnion{openai.UserMessage("hi")}
			if _, err := client.CreateChatCompletion(context.Background(), params); err != nil {
				t.Fatal(err)
			}
			if body[tt.want] != float64(100) {
				t.Fatalf("%s not sent: %v", tt.want, body)
			}
			if _, ok := body[tt.without]; ok {
				t.Fatalf("%s sent with %s: %v", tt.without, tt.want, body)
			}
		})
	}
}
