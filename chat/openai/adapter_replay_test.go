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
