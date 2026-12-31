package openairesp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/quailyquaily/uniai/chat"
	"github.com/quailyquaily/uniai/jsonmap"
)

func TestBuildParamsMapsResponsesRequest(t *testing.T) {
	maxTokens := 256
	req := &chat.Request{
		Model: "gpt-5.4",
		Messages: []chat.Message{
			chat.UserParts(
				chat.TextPart("describe this"),
				chat.ImageBase64Part("image/png", "QUJD"),
			),
		},
		Options: chat.Options{
			MaxTokens: &maxTokens,
			ReasoningEffort: func() *chat.ReasoningEffort {
				v := chat.ReasoningEffortHigh
				return &v
			}(),
			ReasoningDetails: true,
			OpenAI: jsonmap.JSONMap{
				"previous_response_id": "resp_prev",
				"parallel_tool_calls":  true,
				"verbosity":            "high",
				"response_format":      "json_object",
			},
		},
		Tools: []chat.Tool{
			chat.FunctionTool("get_weather", "desc", []byte(`{"type":"object","properties":{"city":{"type":"string"}}}`)),
		},
		ToolChoice: func() *chat.ToolChoice {
			c := chat.ToolChoiceFunction("get_weather")
			return &c
		}(),
	}

	params, err := buildParams(req, "", false)
	if err != nil {
		t.Fatalf("buildParams: %v", err)
	}
	if params.Model != "gpt-5.4" {
		t.Fatalf("unexpected model: %q", params.Model)
	}
	if params.MaxOutputTokens == nil || *params.MaxOutputTokens != int64(maxTokens) {
		t.Fatalf("unexpected max_output_tokens: %#v", params.MaxOutputTokens)
	}
	if params.reasoningEffort() != "high" {
		t.Fatalf("unexpected reasoning effort: %q", params.reasoningEffort())
	}
	if params.Reasoning == nil || params.Reasoning.Summary != "auto" {
		t.Fatalf("unexpected reasoning summary: %#v", params.Reasoning)
	}
	if params.PreviousResponseID == nil || *params.PreviousResponseID != "resp_prev" {
		t.Fatalf("unexpected previous_response_id: %#v", params.PreviousResponseID)
	}
	if params.ParallelToolCalls == nil || !*params.ParallelToolCalls {
		t.Fatalf("parallel_tool_calls not set")
	}
	if params.Text == nil || params.Text.Verbosity != "high" {
		t.Fatalf("unexpected verbosity: %#v", params.Text)
	}
	if got := params.Text.formatType(); got != "json_object" {
		t.Fatalf("unexpected response format type: %q", got)
	}
	if len(params.Tools) != 1 || params.Tools[0].Function == nil {
		t.Fatalf("expected one function tool, got %#v", params.Tools)
	}
	if params.Tools[0].Function.Strict == nil || *params.Tools[0].Function.Strict {
		t.Fatalf("expected compat tool strict=false by default, got %#v", params.Tools[0].Function.Strict)
	}
	if _, ok := params.Tools[0].Function.Parameters["additionalProperties"]; ok {
		t.Fatalf("expected default compat schema to preserve additionalProperties, got %#v", params.Tools[0].Function.Parameters["additionalProperties"])
	}
	var inputItems []map[string]any
	if err := json.Unmarshal(params.Input, &inputItems); err != nil || len(inputItems) != 1 {
		t.Fatalf("expected one input message, got %s (%v)", string(params.Input), err)
	}
	content, ok := inputItems[0]["content"].([]any)
	if !ok || len(content) != 2 {
		t.Fatalf("expected 2 user content items, got %#v", inputItems[0]["content"])
	}
	firstPart, _ := content[0].(map[string]any)
	if firstPart["type"] != "input_text" || firstPart["text"] != "describe this" {
		t.Fatalf("unexpected first content item: %#v", content[0])
	}
	secondPart, _ := content[1].(map[string]any)
	if secondPart["type"] != "input_image" {
		t.Fatalf("expected input_image content item: %#v", content[1])
	}
	if got, _ := secondPart["image_url"].(string); got != "data:image/png;base64,QUJD" {
		t.Fatalf("unexpected image url: %q", got)
	}
}

func TestChatAggregatesEventStreamOnNonStreamingRequest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		writeOpenAIResponseSSE(t, w, map[string]any{
			"type":            "response.completed",
			"sequence_number": 1,
			"response": map[string]any{
				"id":                  "resp_123",
				"model":               "gpt-5.4",
				"object":              "response",
				"parallel_tool_calls": true,
				"status":              "completed",
				"output": []any{
					map[string]any{
						"id":     "msg_1",
						"type":   "message",
						"role":   "assistant",
						"status": "completed",
						"content": []any{
							map[string]any{
								"type":        "output_text",
								"text":        "hello",
								"annotations": []any{},
							},
						},
					},
				},
				"usage": map[string]any{
					"input_tokens":         2,
					"input_tokens_details": map[string]any{},
					"output_tokens":        1,
					"output_tokens_details": map[string]any{
						"reasoning_tokens": 0,
					},
					"total_tokens": 3,
				},
				"text": map[string]any{
					"format": map[string]any{"type": "text"},
				},
			},
		})
	}))
	defer server.Close()

	p, err := New(Config{
		APIKey:       "test-key",
		BaseURL:      server.URL + "/v1",
		DefaultModel: "gpt-5.4",
	})
	if err != nil {
		t.Fatalf("new provider: %v", err)
	}

	resp, err := p.Chat(context.Background(), &chat.Request{
		Messages: []chat.Message{
			chat.User("hello"),
		},
	})
	if err != nil {
		t.Fatalf("chat: %v", err)
	}
	if resp.Text != "hello" {
		t.Fatalf("unexpected text: %q", resp.Text)
	}
	if resp.Usage.TotalTokens != 3 {
		t.Fatalf("unexpected usage: %#v", resp.Usage)
	}
}

func TestChatRetriesEmptyEventStreamOnNonStreamingRequest(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		requests++
		data, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}

		w.Header().Set("Content-Type", "text/event-stream")
		if requests == 1 {
			if strings.Contains(string(data), `"stream":true`) {
				t.Fatalf("first request should be non-streaming, body: %s", string(data))
			}
			return
		}
		if requests != 2 {
			t.Fatalf("unexpected request count: %d", requests)
		}
		if !strings.Contains(string(data), `"stream":true`) {
			t.Fatalf("retry should request a real stream, body: %s", string(data))
		}
		writeOpenAIResponseSSE(t, w, map[string]any{
			"type":            "response.completed",
			"sequence_number": 1,
			"response": map[string]any{
				"id":                  "resp_retry",
				"model":               "gpt-5.4",
				"object":              "response",
				"parallel_tool_calls": true,
				"status":              "completed",
				"output": []any{
					map[string]any{
						"id":     "msg_1",
						"type":   "message",
						"role":   "assistant",
						"status": "completed",
						"content": []any{
							map[string]any{
								"type":        "output_text",
								"text":        "hello",
								"annotations": []any{},
							},
						},
					},
				},
				"usage": map[string]any{
					"input_tokens":         2,
					"input_tokens_details": map[string]any{},
					"output_tokens":        1,
					"output_tokens_details": map[string]any{
						"reasoning_tokens": 0,
					},
					"total_tokens": 3,
				},
				"text": map[string]any{
					"format": map[string]any{"type": "text"},
				},
			},
		})
	}))
	defer server.Close()

	p, err := New(Config{
		APIKey:       "test-key",
		BaseURL:      server.URL + "/v1",
		DefaultModel: "gpt-5.4",
	})
	if err != nil {
		t.Fatalf("new provider: %v", err)
	}

	resp, err := p.Chat(context.Background(), &chat.Request{
		Messages: []chat.Message{
			chat.User("hello"),
		},
	})
	if err != nil {
		t.Fatalf("chat: %v", err)
	}
	if requests != 2 {
		t.Fatalf("requests = %d, want 2", requests)
	}
	if resp.Text != "hello" {
		t.Fatalf("unexpected text: %q", resp.Text)
	}
}

func TestBuildParamsDropsGPT5ReasoningSamplingParams(t *testing.T) {
	temp := 0.2
	topP := 0.9
	req := &chat.Request{
		Model: "gpt-5.4",
		Messages: []chat.Message{
			chat.User("hello"),
		},
		Options: chat.Options{
			Temperature: &temp,
			TopP:        &topP,
			ReasoningEffort: func() *chat.ReasoningEffort {
				v := chat.ReasoningEffortHigh
				return &v
			}(),
			OpenAI: jsonmap.JSONMap{
				"top_logprobs": 3,
			},
		},
	}

	params, err := buildParams(req, "", false)
	if err != nil {
		t.Fatalf("buildParams: %v", err)
	}
	if params.Temperature != nil || params.TopP != nil || params.TopLogprobs != nil {
		t.Fatalf("expected GPT-5 reasoning sampling params to be omitted, got %#v", params)
	}
	if params.reasoningEffort() != "high" {
		t.Fatalf("unexpected reasoning effort: %q", params.reasoningEffort())
	}
}

func TestBuildParamsKeepsGPT54SamplingWithReasoningNone(t *testing.T) {
	temp := 0.2
	topP := 0.9
	req := &chat.Request{
		Model: "gpt-5.4",
		Messages: []chat.Message{
			chat.User("hello"),
		},
		Options: chat.Options{
			Temperature: &temp,
			TopP:        &topP,
			ReasoningEffort: func() *chat.ReasoningEffort {
				v := chat.ReasoningEffortNone
				return &v
			}(),
		},
	}

	params, err := buildParams(req, "", false)
	if err != nil {
		t.Fatalf("buildParams: %v", err)
	}
	if params.Temperature == nil || *params.Temperature != temp {
		t.Fatalf("expected temperature to be preserved, got %#v", params.Temperature)
	}
	if params.TopP == nil || *params.TopP != topP {
		t.Fatalf("expected top_p to be preserved, got %#v", params.TopP)
	}
}

func TestBuildParamsDropsGPT55SamplingParams(t *testing.T) {
	temp := 0.2
	req := &chat.Request{
		Model: "gpt-5.5",
		Messages: []chat.Message{
			chat.User("hello"),
		},
		Options: chat.Options{
			Temperature: &temp,
		},
	}

	params, err := buildParams(req, "", false)
	if err != nil {
		t.Fatalf("buildParams: %v", err)
	}
	if params.Temperature != nil {
		t.Fatalf("expected GPT-5.5 temperature to be omitted, got %#v", params.Temperature)
	}
}

func TestBuildParamsRejectsInputConflict(t *testing.T) {
	req := &chat.Request{
		Model: "gpt-5.4",
		Messages: []chat.Message{
			chat.User("hello"),
		},
		Options: chat.Options{
			OpenAI: jsonmap.JSONMap{
				"input": []map[string]any{
					{"role": "user", "content": "raw"},
				},
			},
		},
	}

	_, err := buildParams(req, "", false)
	if err == nil || !strings.Contains(err.Error(), "openai.input") {
		t.Fatalf("expected input conflict error, got %v", err)
	}
}

func TestBuildParamsAllowsRawInputWithoutMessages(t *testing.T) {
	req := &chat.Request{
		Model: "gpt-5.4",
		Options: chat.Options{
			OpenAI: jsonmap.JSONMap{
				"input": "raw input",
			},
		},
	}

	params, err := buildParams(req, "", false)
	if err != nil {
		t.Fatalf("buildParams: %v", err)
	}
	var gotInput string
	if err := json.Unmarshal(params.Input, &gotInput); err != nil || gotInput != "raw input" {
		t.Fatalf("expected raw string input, got %s (%v)", string(params.Input), err)
	}
}

func TestBuildParamsPreservesRawInputWhenSDKUnionDecodeFails(t *testing.T) {
	tests := []struct {
		name  string
		input string
	}{
		{
			name:  "easy message without type",
			input: `[{"role":"user","content":"hello"}]`,
		},
		{
			name: "message and function history",
			input: `[
				{"role":"user","content":"run uname"},
				{"type":"function_call","call_id":"call_1","name":"bash","arguments":"{\"cmd\":\"uname -a\"}"},
				{"type":"function_call_output","call_id":"call_1","output":"Linux"}
			]`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var input any
			if err := json.Unmarshal([]byte(tt.input), &input); err != nil {
				t.Fatal(err)
			}
			req := &chat.Request{
				Model: "grok-4.5",
				Options: chat.Options{OpenAI: jsonmap.JSONMap{
					"input": input,
				}},
			}

			params, err := buildParams(req, "", false)
			if err != nil {
				t.Fatalf("buildParams: %v", err)
			}
			data, err := json.Marshal(params)
			if err != nil {
				t.Fatal(err)
			}
			var payload map[string]any
			if err := json.Unmarshal(data, &payload); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(payload["input"], input) {
				t.Fatalf("input = %#v, want %#v", payload["input"], input)
			}
		})
	}
}

func TestBuildParamsMapsPromptCacheRetention(t *testing.T) {
	req := &chat.Request{
		Model: "gpt-5.4",
		Messages: []chat.Message{
			chat.User("hello"),
		},
		Options: chat.Options{
			OpenAI: jsonmap.JSONMap{
				"prompt_cache_retention": "24h",
			},
		},
	}

	params, err := buildParams(req, "", false)
	if err != nil {
		t.Fatalf("buildParams: %v", err)
	}
	data, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}
	if !strings.Contains(string(data), `"prompt_cache_retention":"24h"`) {
		t.Fatalf("expected prompt_cache_retention in payload, got %s", string(data))
	}
}

func TestBuildParamsValidatesPromptCacheKeyLength(t *testing.T) {
	tests := []struct {
		name    string
		key     string
		wantErr bool
	}{
		{name: "64 ASCII characters", key: strings.Repeat("a", 64)},
		{name: "65 ASCII characters", key: strings.Repeat("a", 65), wantErr: true},
		{name: "64 Unicode characters", key: strings.Repeat("界", 64)},
		{name: "65 Unicode characters", key: strings.Repeat("界", 65), wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := &chat.Request{
				Model: "gpt-5.4",
				Messages: []chat.Message{
					chat.User("hello"),
				},
				Options: chat.Options{
					OpenAI: jsonmap.JSONMap{
						"prompt_cache_key": tt.key,
					},
				},
			}

			_, err := buildParams(req, "", false)
			if !tt.wantErr {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("expected prompt_cache_key length error")
			}
			if !strings.Contains(err.Error(), "prompt_cache_key must not exceed 64 characters") {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestBuildParamsForcesGPT55PromptCacheRetentionTo24h(t *testing.T) {
	req := &chat.Request{
		Model: "gpt-5.5",
		Messages: []chat.Message{
			chat.User("hello"),
		},
		Options: chat.Options{
			OpenAI: jsonmap.JSONMap{
				"prompt_cache_key":       "abc",
				"prompt_cache_retention": "in_memory",
			},
		},
	}

	params, err := buildParams(req, "", false)
	if err != nil {
		t.Fatalf("buildParams: %v", err)
	}
	data, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}
	if !strings.Contains(string(data), `"prompt_cache_retention":"24h"`) {
		t.Fatalf("expected prompt_cache_retention=24h in payload, got %s", string(data))
	}
	if strings.Contains(string(data), "in_memory") {
		t.Fatalf("expected in_memory to be replaced, got %s", string(data))
	}
}

func TestBuildParamsMapsGPT56PromptCacheOptions(t *testing.T) {
	req := &chat.Request{
		Model: "gpt-5.6",
		Messages: []chat.Message{
			chat.User("hello"),
		},
		Options: chat.Options{
			OpenAI: jsonmap.JSONMap{
				"prompt_cache_options": map[string]any{
					"mode": "explicit",
					"ttl":  "30m",
				},
			},
		},
	}

	params, err := buildParams(req, "", false)
	if err != nil {
		t.Fatalf("buildParams: %v", err)
	}
	data, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}
	payload := string(data)
	if !strings.Contains(payload, `"prompt_cache_options"`) ||
		!strings.Contains(payload, `"mode":"explicit"`) ||
		!strings.Contains(payload, `"ttl":"30m"`) {
		t.Fatalf("expected GPT-5.6 prompt_cache_options, got %s", payload)
	}
}

func TestBuildParamsMapsGPT56SystemPromptCacheBreakpoint(t *testing.T) {
	req := &chat.Request{
		Model: "gpt-5.6",
		Messages: []chat.Message{
			chat.SystemParts(chat.WithPartCacheControl(
				chat.TextPart("stable system prompt"),
				chat.CacheControl{},
			)),
			chat.User("dynamic user input"),
		},
		Options: chat.Options{
			OpenAI: jsonmap.JSONMap{
				"prompt_cache_key": "cache-key",
				"prompt_cache_options": map[string]any{
					"mode": "explicit",
					"ttl":  "30m",
				},
			},
		},
	}

	params, err := buildParams(req, "", false)
	if err != nil {
		t.Fatalf("buildParams: %v", err)
	}
	data, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}
	payload := string(data)
	if !strings.Contains(payload, `"content":[{"text":"stable system prompt","prompt_cache_breakpoint":{"mode":"explicit"},"type":"input_text"}]`) {
		t.Fatalf("expected system prompt cache breakpoint, got %s", payload)
	}
	if strings.Count(payload, `"prompt_cache_breakpoint"`) != 1 {
		t.Fatalf("expected exactly one prompt cache breakpoint, got %s", payload)
	}
}

func TestBuildParamsMapsGPT56LunaSystemPromptCacheBreakpoint(t *testing.T) {
	req := &chat.Request{
		Model: "gpt-5.6-luna",
		Messages: []chat.Message{
			chat.SystemParts(chat.WithPartCacheControl(
				chat.TextPart("stable system prompt"),
				chat.CacheControl{},
			)),
			chat.User("dynamic user input"),
		},
	}

	params, err := buildParams(req, "", false)
	if err != nil {
		t.Fatalf("buildParams: %v", err)
	}
	data, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}
	if !strings.Contains(string(data), `"prompt_cache_breakpoint":{"mode":"explicit"}`) {
		t.Fatalf("expected Luna prompt cache breakpoint, got %s", string(data))
	}
}

func TestBuildParamsMapsGPT56LegacyPromptCacheRetention(t *testing.T) {
	req := &chat.Request{
		Model: "gpt-5.6-sol",
		Messages: []chat.Message{
			chat.User("hello"),
		},
		Options: chat.Options{
			OpenAI: jsonmap.JSONMap{
				"prompt_cache_retention": "24h",
			},
		},
	}

	params, err := buildParams(req, "", false)
	if err != nil {
		t.Fatalf("buildParams: %v", err)
	}
	data, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}
	payload := string(data)
	if strings.Contains(payload, `"prompt_cache_retention"`) {
		t.Fatalf("expected legacy prompt_cache_retention to be removed, got %s", payload)
	}
	if !strings.Contains(payload, `"prompt_cache_options"`) || !strings.Contains(payload, `"ttl":"30m"`) {
		t.Fatalf("expected legacy retention to map to prompt_cache_options.ttl=30m, got %s", payload)
	}
}

func TestBuildParamsPrefersGPT56PromptCacheOptionsOverLegacyRetention(t *testing.T) {
	req := &chat.Request{
		Model: "gpt-5.6-luna",
		Messages: []chat.Message{
			chat.User("hello"),
		},
		Options: chat.Options{
			OpenAI: jsonmap.JSONMap{
				"prompt_cache_retention": "24h",
				"prompt_cache_options": map[string]any{
					"mode": "explicit",
				},
			},
		},
	}

	params, err := buildParams(req, "", false)
	if err != nil {
		t.Fatalf("buildParams: %v", err)
	}
	data, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}
	payload := string(data)
	if strings.Contains(payload, `"prompt_cache_retention"`) {
		t.Fatalf("expected legacy prompt_cache_retention to be removed, got %s", payload)
	}
	if !strings.Contains(payload, `"mode":"explicit"`) {
		t.Fatalf("expected explicit prompt_cache_options to win, got %s", payload)
	}
}

func TestBuildParamsMapsGPT56ReasoningOptions(t *testing.T) {
	req := &chat.Request{
		Model: "gpt-5.6",
		Messages: []chat.Message{
			chat.User("hello"),
		},
		Options: chat.Options{
			OpenAI: jsonmap.JSONMap{
				"reasoning": map[string]any{
					"effort":  "max",
					"mode":    "pro",
					"context": "all_turns",
				},
			},
		},
	}

	params, err := buildParams(req, "", false)
	if err != nil {
		t.Fatalf("buildParams: %v", err)
	}
	data, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}
	payload := string(data)
	for _, want := range []string{`"effort":"max"`, `"mode":"pro"`, `"context":"all_turns"`} {
		if !strings.Contains(payload, want) {
			t.Fatalf("expected %s in GPT-5.6 reasoning options, got %s", want, payload)
		}
	}
}

func TestBuildParamsMapsGPT56LunaReasoningDetails(t *testing.T) {
	effort := chat.ReasoningEffortMedium
	req := &chat.Request{
		Model:    "gpt-5.6-luna",
		Messages: []chat.Message{chat.User("hello")},
		Options: chat.Options{
			ReasoningEffort:  &effort,
			ReasoningDetails: true,
		},
	}

	params, err := buildParams(req, "", false)
	if err != nil {
		t.Fatalf("buildParams: %v", err)
	}
	if params.Model != "gpt-5.6-luna" {
		t.Fatalf("unexpected model: %q", params.Model)
	}
	if params.Reasoning == nil || params.Reasoning.Effort != "medium" || params.Reasoning.Summary != "auto" {
		t.Fatalf("unexpected Luna reasoning config: %#v", params.Reasoning)
	}
}

func TestBuildParamsMapsGPT56RawPromptCacheBreakpoint(t *testing.T) {
	req := &chat.Request{
		Model: "gpt-5.6",
		Options: chat.Options{
			OpenAI: jsonmap.JSONMap{
				"input": []map[string]any{
					{
						"role": "user",
						"content": []map[string]any{
							{
								"type": "input_text",
								"text": "stable prompt prefix",
								"prompt_cache_breakpoint": map[string]any{
									"mode": "explicit",
								},
							},
						},
					},
				},
				"prompt_cache_options": map[string]any{
					"mode": "explicit",
				},
			},
		},
	}

	params, err := buildParams(req, "", false)
	if err != nil {
		t.Fatalf("buildParams: %v", err)
	}
	data, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}
	if !strings.Contains(string(data), `"prompt_cache_breakpoint":{"mode":"explicit"}`) {
		t.Fatalf("expected raw prompt cache breakpoint, got %s", string(data))
	}
}

func TestBuildParamsMapsGPT56LunaRawPromptCacheBreakpoint(t *testing.T) {
	req := &chat.Request{
		Model: "gpt-5.6-luna",
		Options: chat.Options{
			OpenAI: jsonmap.JSONMap{
				"input": []map[string]any{
					{
						"role": "user",
						"content": []map[string]any{
							{
								"type": "input_text",
								"text": "stable prompt prefix",
								"prompt_cache_breakpoint": map[string]any{
									"mode": "explicit",
								},
							},
						},
					},
				},
			},
		},
	}

	params, err := buildParams(req, "", false)
	if err != nil {
		t.Fatalf("buildParams: %v", err)
	}
	data, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}
	if !strings.Contains(string(data), `"prompt_cache_breakpoint":{"mode":"explicit"}`) {
		t.Fatalf("expected Luna raw prompt cache breakpoint, got %s", string(data))
	}
}

func TestBuildParamsRejectsInvalidGPT56RawPromptCacheBreakpoint(t *testing.T) {
	req := &chat.Request{
		Model: "gpt-5.6",
		Options: chat.Options{
			OpenAI: jsonmap.JSONMap{
				"input": []map[string]any{
					{
						"role": "user",
						"content": []map[string]any{
							{
								"type": "input_text",
								"text": "stable prompt prefix",
								"prompt_cache_breakpoint": map[string]any{
									"mode": "implicit",
								},
							},
						},
					},
				},
			},
		},
	}

	_, err := buildParams(req, "", false)
	if err == nil || !strings.Contains(err.Error(), "prompt_cache_breakpoint") || !strings.Contains(err.Error(), "explicit") {
		t.Fatalf("expected invalid prompt cache breakpoint error, got %v", err)
	}
}

func TestBuildParamsRejectsGPT56MinimalReasoningEffort(t *testing.T) {
	req := &chat.Request{
		Model: "gpt-5.6",
		Messages: []chat.Message{
			chat.User("hello"),
		},
		Options: chat.Options{
			ReasoningEffort: func() *chat.ReasoningEffort {
				v := chat.ReasoningEffortMinimal
				return &v
			}(),
		},
	}

	_, err := buildParams(req, "", false)
	if err == nil || !strings.Contains(err.Error(), "minimal") || !strings.Contains(err.Error(), "gpt-5.6") {
		t.Fatalf("expected GPT-5.6 minimal reasoning effort error, got %v", err)
	}
}

func TestBuildParamsRejectsInvalidGPT56ReasoningOptions(t *testing.T) {
	cases := []struct {
		name  string
		field string
		value string
	}{
		{name: "mode", field: "mode", value: "automatic"},
		{name: "context", field: "context", value: "conversation"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := &chat.Request{
				Model:    "gpt-5.6",
				Messages: []chat.Message{chat.User("hello")},
				Options: chat.Options{
					OpenAI: jsonmap.JSONMap{
						"reasoning": map[string]any{tc.field: tc.value},
					},
				},
			}

			_, err := buildParams(req, "", false)
			if err == nil || !strings.Contains(err.Error(), tc.field) || !strings.Contains(err.Error(), tc.value) {
				t.Fatalf("expected invalid reasoning %s error, got %v", tc.field, err)
			}
		})
	}
}

func TestBuildParamsRejectsInvalidGPT56PromptCacheOptions(t *testing.T) {
	cases := []struct {
		name    string
		options map[string]any
		want    string
	}{
		{
			name: "ttl",
			options: map[string]any{
				"ttl": "24h",
			},
			want: "ttl",
		},
		{
			name: "mode",
			options: map[string]any{
				"mode": "automatic",
			},
			want: "mode",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := &chat.Request{
				Model:    "gpt-5.6",
				Messages: []chat.Message{chat.User("hello")},
				Options: chat.Options{
					OpenAI: jsonmap.JSONMap{
						"prompt_cache_options": tc.options,
					},
				},
			}

			_, err := buildParams(req, "", false)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected invalid %s error, got %v", tc.want, err)
			}
		})
	}
}

func TestBuildParamsRejectsExplicitCacheControl(t *testing.T) {
	req := &chat.Request{
		Model: "gpt-5.4",
		Messages: []chat.Message{
			chat.UserParts(chat.WithPartCacheControl(chat.TextPart("hello"), chat.CacheTTL5m())),
		},
	}

	_, err := buildParams(req, "", false)
	if err == nil {
		t.Fatalf("expected error")
	}
	if !strings.Contains(err.Error(), "explicit cache control") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestBuildParamsRejectsUnsupportedSharedOptions(t *testing.T) {
	cases := []struct {
		name  string
		apply func(*chat.Request)
		want  string
	}{
		{
			name: "stop",
			apply: func(req *chat.Request) {
				req.Options.Stop = []string{"END"}
			},
			want: "stop sequences",
		},
		{
			name: "presence penalty",
			apply: func(req *chat.Request) {
				v := 0.1
				req.Options.PresencePenalty = &v
			},
			want: "presence penalty",
		},
		{
			name: "frequency penalty",
			apply: func(req *chat.Request) {
				v := 0.2
				req.Options.FrequencyPenalty = &v
			},
			want: "frequency penalty",
		},
		{
			name: "reasoning budget",
			apply: func(req *chat.Request) {
				v := 2048
				req.Options.ReasoningBudget = &v
			},
			want: "reasoning budget tokens",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := &chat.Request{
				Model: "gpt-5.4",
				Messages: []chat.Message{
					chat.User("hello"),
				},
			}
			tc.apply(req)

			_, err := buildParams(req, "", false)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected error containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestBuildParamsRejectsUnsupportedOpenAIOptionKeys(t *testing.T) {
	req := &chat.Request{
		Model: "gpt-5.4",
		Messages: []chat.Message{
			chat.User("hello"),
		},
		Options: chat.Options{
			OpenAI: jsonmap.JSONMap{
				"unsupported_key": true,
			},
		},
	}

	_, err := buildParams(req, "", false)
	if err == nil || !strings.Contains(err.Error(), "unsupported_key") {
		t.Fatalf("expected unsupported openai option error, got %v", err)
	}
}

func TestBuildParamsRejectsResponsesConflicts(t *testing.T) {
	cases := []struct {
		name string
		req  *chat.Request
		want string
	}{
		{
			name: "reasoning raw plus compat",
			req: &chat.Request{
				Model: "gpt-5.4",
				Messages: []chat.Message{
					chat.User("hello"),
				},
				Options: chat.Options{
					ReasoningEffort: func() *chat.ReasoningEffort {
						v := chat.ReasoningEffortHigh
						return &v
					}(),
					OpenAI: jsonmap.JSONMap{
						"reasoning": map[string]any{"effort": "high"},
					},
				},
			},
			want: "openai.reasoning",
		},
		{
			name: "tool choice raw plus compat",
			req: &chat.Request{
				Model: "gpt-5.4",
				Messages: []chat.Message{
					chat.User("hello"),
				},
				Options: chat.Options{
					OpenAI: jsonmap.JSONMap{
						"tool_choice": "auto",
					},
				},
				ToolChoice: func() *chat.ToolChoice {
					v := chat.ToolChoiceRequired()
					return &v
				}(),
			},
			want: "openai.tool_choice",
		},
		{
			name: "previous response id plus conversation",
			req: &chat.Request{
				Model: "gpt-5.4",
				Messages: []chat.Message{
					chat.User("hello"),
				},
				Options: chat.Options{
					OpenAI: jsonmap.JSONMap{
						"previous_response_id": "resp_prev",
						"conversation":         map[string]any{"id": "conv_123"},
					},
				},
			},
			want: "openai.previous_response_id",
		},
		{
			name: "text plus verbosity shortcut",
			req: &chat.Request{
				Model: "gpt-5.4",
				Messages: []chat.Message{
					chat.User("hello"),
				},
				Options: chat.Options{
					OpenAI: jsonmap.JSONMap{
						"text":      map[string]any{"format": map[string]any{"type": "text"}},
						"verbosity": "high",
					},
				},
			},
			want: "openai.text",
		},
		{
			name: "raw user plus compat user",
			req: &chat.Request{
				Model: "gpt-5.4",
				Messages: []chat.Message{
					chat.User("hello"),
				},
				Options: chat.Options{
					User: func() *string {
						v := "compat-user"
						return &v
					}(),
					OpenAI: jsonmap.JSONMap{
						"user": "raw-user",
					},
				},
			},
			want: "openai.user",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := buildParams(tc.req, "", false)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected error containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestBuildParamsMergesRawAndCompatTools(t *testing.T) {
	req := &chat.Request{
		Model: "gpt-5.4",
		Messages: []chat.Message{
			chat.User("hello"),
		},
		Options: chat.Options{
			OpenAI: jsonmap.JSONMap{
				"tools": []map[string]any{
					{
						"type":       "function",
						"name":       "raw_tool",
						"parameters": map[string]any{"type": "object"},
						"strict":     true,
					},
				},
			},
		},
		Tools: []chat.Tool{
			chat.FunctionTool("compat_tool", "desc", []byte(`{"type":"object"}`)),
		},
	}

	params, err := buildParams(req, "", false)
	if err != nil {
		t.Fatalf("buildParams: %v", err)
	}
	if len(params.Tools) != 2 {
		t.Fatalf("expected 2 merged tools, got %d", len(params.Tools))
	}
	if params.Tools[0].Function == nil || params.Tools[0].Function.Name != "raw_tool" {
		t.Fatalf("unexpected raw tool: %#v", params.Tools[0])
	}
	if params.Tools[1].Function == nil || params.Tools[1].Function.Name != "compat_tool" {
		t.Fatalf("unexpected compat tool: %#v", params.Tools[1])
	}
	if params.Tools[1].Function.Strict == nil || *params.Tools[1].Function.Strict {
		t.Fatalf("expected compat tool strict=false by default, got %#v", params.Tools[1].Function.Strict)
	}
	if _, ok := params.Tools[1].Function.Parameters["additionalProperties"]; ok {
		t.Fatalf("expected compat tool schema to preserve additionalProperties by default, got %#v", params.Tools[1].Function.Parameters["additionalProperties"])
	}
}

func TestBuildParamsNormalizesStrictSchemasRecursively(t *testing.T) {
	strict := true
	req := &chat.Request{
		Model: "gpt-5.4",
		Messages: []chat.Message{
			chat.User("hello"),
		},
		Tools: []chat.Tool{
			{
				Type: "function",
				Function: chat.ToolFunction{
					Name:        "compat_tool",
					Description: "desc",
					ParametersJSONSchema: []byte(`{
						"type":"object",
						"properties":{
							"payload":{
								"type":"object",
								"properties":{
									"city":{"type":"string"}
								}
							}
						}
					}`),
					Strict: &strict,
				},
			},
		},
	}

	params, err := buildParams(req, "", false)
	if err != nil {
		t.Fatalf("buildParams: %v", err)
	}
	tool := params.Tools[0].Function
	if tool == nil {
		t.Fatalf("expected compat function tool, got %#v", params.Tools)
	}
	if tool.Strict == nil || !*tool.Strict {
		t.Fatalf("expected strict=true, got %#v", tool.Strict)
	}
	payload, ok := tool.Parameters["properties"].(map[string]any)["payload"].(map[string]any)
	if !ok {
		t.Fatalf("expected nested payload object, got %#v", tool.Parameters)
	}
	if got, ok := payload["additionalProperties"].(bool); !ok || got {
		t.Fatalf("expected nested additionalProperties=false, got %#v", payload["additionalProperties"])
	}
}

func TestBuildParamsPreservesOptionalFieldsWhenStrictIsDefaultedOff(t *testing.T) {
	req := &chat.Request{
		Model: "gpt-5.4",
		Messages: []chat.Message{
			chat.User("hello"),
		},
		Tools: []chat.Tool{
			chat.FunctionTool("bash", "desc", []byte(`{
				"type":"object",
				"properties":{
					"cmd":{"type":"string"},
					"cwd":{"type":"string"},
					"timeout_seconds":{"type":"number"}
				},
				"required":["cmd"]
			}`)),
		},
	}

	params, err := buildParams(req, "", false)
	if err != nil {
		t.Fatalf("buildParams: %v", err)
	}
	tool := params.Tools[0].Function
	if tool == nil {
		t.Fatalf("expected compat function tool, got %#v", params.Tools)
	}
	if tool.Strict == nil || *tool.Strict {
		t.Fatalf("expected strict=false by default, got %#v", tool.Strict)
	}
	required, ok := tool.Parameters["required"].([]any)
	if !ok {
		t.Fatalf("expected required array, got %#v", tool.Parameters["required"])
	}
	if len(required) != 1 || required[0] != "cmd" {
		t.Fatalf("expected required to preserve only cmd, got %#v", required)
	}
	if _, ok := tool.Parameters["additionalProperties"]; ok {
		t.Fatalf("expected default schema to avoid strict normalization, got %#v", tool.Parameters["additionalProperties"])
	}
}

func TestBuildParamsRejectsUnsupportedMessageShapes(t *testing.T) {
	cases := []struct {
		name string
		msg  chat.Message
		want string
	}{
		{
			name: "message name",
			msg: chat.Message{
				Role:    chat.RoleUser,
				Content: "hello",
				Name:    "named-user",
			},
			want: "message names",
		},
		{
			name: "image base64 missing mime type",
			msg: chat.UserParts(chat.Part{
				Type:       chat.PartTypeImageBase64,
				DataBase64: "QUJD",
			}),
			want: "requires mime_type",
		},
		{
			name: "tool message missing tool call id",
			msg: chat.Message{
				Role:    chat.RoleTool,
				Content: "result",
			},
			want: "tool_call_id is required",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := &chat.Request{
				Model: "gpt-5.4",
				Messages: []chat.Message{
					tc.msg,
				},
			}

			_, err := buildParams(req, "", false)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected error containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestToResultParsesResponsesOutput(t *testing.T) {
	resp, raw := mustDecodeResponse(t, map[string]any{
		"id":                  "resp_123",
		"model":               "gpt-5.4",
		"object":              "response",
		"parallel_tool_calls": true,
		"temperature":         1,
		"tool_choice":         "auto",
		"tools":               []any{},
		"top_p":               1,
		"status":              "completed",
		"output": []any{
			map[string]any{
				"id":     "msg_1",
				"type":   "message",
				"role":   "assistant",
				"status": "completed",
				"content": []any{
					map[string]any{
						"type":        "output_text",
						"text":        "hello",
						"annotations": []any{},
					},
				},
			},
			map[string]any{
				"id":        "fc_1",
				"type":      "function_call",
				"status":    "completed",
				"call_id":   "call_1",
				"name":      "get_weather",
				"arguments": `{"city":"Tokyo"}`,
			},
			map[string]any{
				"id":                "rs_1",
				"type":              "reasoning",
				"status":            "completed",
				"summary":           []any{map[string]any{"type": "summary_text", "text": "summary"}},
				"content":           []any{map[string]any{"type": "reasoning_text", "text": "thought"}},
				"encrypted_content": "enc",
			},
		},
		"usage": map[string]any{
			"input_tokens": 10,
			"input_tokens_details": map[string]any{
				"cached_tokens":      6,
				"cache_write_tokens": 4,
			},
			"output_tokens": 5,
			"output_tokens_details": map[string]any{
				"reasoning_tokens": 0,
			},
			"total_tokens": 15,
		},
		"text": map[string]any{
			"format": map[string]any{"type": "text"},
		},
	})

	result := toResult(resp, raw)
	if result.ID != "resp_123" {
		t.Fatalf("unexpected result id: %q", result.ID)
	}
	if result.Text != "hello" {
		t.Fatalf("unexpected text: %q", result.Text)
	}
	if len(result.Parts) != 1 || result.Parts[0].Text != "hello" {
		t.Fatalf("unexpected parts: %#v", result.Parts)
	}
	if len(result.ToolCalls) != 1 || result.ToolCalls[0].ID != "call_1" {
		t.Fatalf("unexpected tool calls: %#v", result.ToolCalls)
	}
	if result.Reasoning == nil || len(result.Reasoning.Summary) != 1 || result.Reasoning.Summary[0] != "summary" {
		t.Fatalf("unexpected reasoning summary: %#v", result.Reasoning)
	}
	if len(result.Reasoning.Blocks) != 2 {
		t.Fatalf("unexpected reasoning blocks: %#v", result.Reasoning.Blocks)
	}
	if result.Usage.TotalTokens != 15 {
		t.Fatalf("unexpected usage: %#v", result.Usage)
	}
	if result.Usage.Cache.CachedInputTokens != 6 {
		t.Fatalf("unexpected cache usage: %#v", result.Usage.Cache)
	}
	if result.Usage.Cache.CacheCreationInputTokens != 4 {
		t.Fatalf("unexpected cache usage: %#v", result.Usage.Cache)
	}
}

func TestToResultIncludesSakanaOrchestrationTokens(t *testing.T) {
	resp, raw := mustDecodeResponse(t, map[string]any{
		"id":                  "resp_sakana",
		"object":              "response",
		"model":               "fugu-ultra",
		"parallel_tool_calls": true,
		"status":              "completed",
		"output": []any{
			map[string]any{
				"id":     "msg_1",
				"type":   "message",
				"role":   "assistant",
				"status": "completed",
				"content": []any{
					map[string]any{
						"type":        "output_text",
						"text":        "hello",
						"annotations": []any{},
					},
				},
			},
		},
		"usage": map[string]any{
			"input_tokens": 120,
			"input_tokens_details": map[string]any{
				"cached_tokens":                     10,
				"orchestration_input_tokens":        20,
				"orchestration_input_cached_tokens": 5,
			},
			"output_tokens": 80,
			"output_tokens_details": map[string]any{
				"reasoning_tokens":            0,
				"orchestration_output_tokens": 30,
			},
			"total_tokens": 250,
		},
		"text": map[string]any{
			"format": map[string]any{"type": "text"},
		},
	})

	result := toResult(resp, raw)
	if result.Usage.InputTokens != 140 {
		t.Fatalf("input tokens = %d, want 140", result.Usage.InputTokens)
	}
	if result.Usage.Cache.CachedInputTokens != 15 {
		t.Fatalf("cached input tokens = %d, want 15", result.Usage.Cache.CachedInputTokens)
	}
	if result.Usage.OutputTokens != 110 {
		t.Fatalf("output tokens = %d, want 110", result.Usage.OutputTokens)
	}
	if result.Usage.TotalTokens != 250 {
		t.Fatalf("total tokens = %d, want 250", result.Usage.TotalTokens)
	}
}

func TestResponseStatusError(t *testing.T) {
	cases := []struct {
		name string
		resp *wireResponse
		want string
	}{
		{
			name: "failed",
			resp: mustDecodeResponseOnly(t, map[string]any{
				"id":     "resp_fail",
				"object": "response",
				"model":  "gpt-5.4",
				"status": "failed",
				"error": map[string]any{
					"message": "boom",
				},
			}),
			want: "boom",
		},
		{
			name: "incomplete",
			resp: mustDecodeResponseOnly(t, map[string]any{
				"id":     "resp_incomplete",
				"object": "response",
				"model":  "gpt-5.4",
				"status": "incomplete",
				"incomplete_details": map[string]any{
					"reason": "max_output_tokens",
				},
			}),
			want: "max_output_tokens",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := responseStatusError(tc.resp)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected error containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestProcessStreamEventParsesDeltasAndCompletion(t *testing.T) {
	events := []wireStreamEvent{
		mustDecodeStreamEvent(t, map[string]any{
			"type":            "response.output_item.added",
			"output_index":    0,
			"sequence_number": 1,
			"item": map[string]any{
				"id":        "fc_1",
				"type":      "function_call",
				"status":    "in_progress",
				"call_id":   "call_1",
				"name":      "get_weather",
				"arguments": "",
			},
		}),
		mustDecodeStreamEvent(t, map[string]any{
			"type":            "response.function_call_arguments.delta",
			"output_index":    0,
			"sequence_number": 2,
			"item_id":         "fc_1",
			"delta":           `{"city":"To`,
		}),
		mustDecodeStreamEvent(t, map[string]any{
			"type":            "response.function_call_arguments.done",
			"output_index":    0,
			"sequence_number": 3,
			"item_id":         "fc_1",
			"name":            "get_weather",
			"arguments":       `{"city":"Tokyo"}`,
		}),
		mustDecodeStreamEvent(t, map[string]any{
			"type":            "response.reasoning_summary_text.delta",
			"output_index":    1,
			"summary_index":   0,
			"sequence_number": 4,
			"item_id":         "rs_1",
			"delta":           "first summary",
		}),
		mustDecodeStreamEvent(t, map[string]any{
			"type":            "response.reasoning_summary_text.delta",
			"output_index":    2,
			"summary_index":   0,
			"sequence_number": 5,
			"item_id":         "rs_2",
			"delta":           "second summary",
		}),
		mustDecodeStreamEvent(t, map[string]any{
			"type":            "response.reasoning_text.delta",
			"output_index":    1,
			"content_index":   0,
			"sequence_number": 6,
			"item_id":         "rs_1",
			"delta":           "private thought",
		}),
		mustDecodeStreamEvent(t, map[string]any{
			"type":            "response.output_text.delta",
			"output_index":    3,
			"content_index":   0,
			"sequence_number": 7,
			"item_id":         "msg_1",
			"delta":           "Hello",
			"logprobs":        []any{},
		}),
		mustDecodeStreamEvent(t, map[string]any{
			"type":            "response.completed",
			"sequence_number": 8,
			"response": map[string]any{
				"id":                  "resp_456",
				"model":               "gpt-5.4",
				"object":              "response",
				"parallel_tool_calls": true,
				"temperature":         1,
				"tool_choice":         "auto",
				"tools":               []any{},
				"top_p":               1,
				"status":              "completed",
				"output": []any{
					map[string]any{
						"id":     "msg_1",
						"type":   "message",
						"role":   "assistant",
						"status": "completed",
						"content": []any{
							map[string]any{
								"type":        "output_text",
								"text":        "Hello",
								"annotations": []any{},
							},
						},
					},
				},
				"usage": map[string]any{
					"input_tokens":         8,
					"input_tokens_details": map[string]any{},
					"output_tokens":        3,
					"output_tokens_details": map[string]any{
						"reasoning_tokens": 0,
					},
					"total_tokens": 11,
				},
				"text": map[string]any{
					"format": map[string]any{"type": "text"},
				},
			},
		}),
	}

	state := &responseStreamState{toolCalls: map[int]streamToolCallState{}}
	var textDeltas []string
	var toolDeltas []chat.ToolCallDelta
	var reasoningDeltas []chat.ReasoningDelta
	for _, ev := range events {
		err := processStreamEvent(ev, state, true, func(event chat.StreamEvent) error {
			if event.Delta != "" {
				textDeltas = append(textDeltas, event.Delta)
			}
			if event.ReasoningDelta != nil {
				reasoningDeltas = append(reasoningDeltas, *event.ReasoningDelta)
				if event.Raw == nil {
					t.Fatalf("reasoning event must preserve its raw event")
				}
			}
			if event.ToolCallDelta != nil {
				toolDeltas = append(toolDeltas, *event.ToolCallDelta)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("processStreamEvent: %v", err)
		}
	}

	if strings.Join(textDeltas, "") != "Hello" {
		t.Fatalf("unexpected text deltas: %#v", textDeltas)
	}
	if state.text.String() != "Hello" {
		t.Fatalf("unexpected accumulated stream text: %q", state.text.String())
	}
	if len(reasoningDeltas) != 3 {
		t.Fatalf("unexpected reasoning deltas: %#v", reasoningDeltas)
	}
	if reasoningDeltas[0].Type != chat.ReasoningDeltaSummary || reasoningDeltas[0].Index != 0 || reasoningDeltas[0].Delta != "first summary" {
		t.Fatalf("unexpected first summary delta: %#v", reasoningDeltas[0])
	}
	if reasoningDeltas[1].Type != chat.ReasoningDeltaSummary || reasoningDeltas[1].Index != 1 || reasoningDeltas[1].Delta != "second summary" {
		t.Fatalf("unexpected second summary delta: %#v", reasoningDeltas[1])
	}
	if reasoningDeltas[2].Type != chat.ReasoningDeltaThinking || reasoningDeltas[2].Index != 0 || reasoningDeltas[2].Delta != "private thought" {
		t.Fatalf("unexpected thinking delta: %#v", reasoningDeltas[2])
	}
	if len(toolDeltas) != 2 {
		t.Fatalf("unexpected tool deltas: %#v", toolDeltas)
	}
	if toolDeltas[0].ID != "call_1" || toolDeltas[0].Name != "get_weather" || toolDeltas[0].ArgsChunk == "" {
		t.Fatalf("unexpected first tool delta: %#v", toolDeltas[0])
	}
	if toolDeltas[1].ID != "call_1" || toolDeltas[1].Name != "get_weather" {
		t.Fatalf("unexpected done tool delta: %#v", toolDeltas[1])
	}
	if got := state.toolCalls[0].Arguments; got != `{"city":"Tokyo"}` {
		t.Fatalf("unexpected accumulated tool call arguments: %q", got)
	}
	if state.completed == nil || state.completed.ID != "resp_456" {
		t.Fatalf("expected completed response, got %#v", state.completed)
	}
	result, err := finalizeStreamResult(state)
	if err != nil {
		t.Fatalf("finalize stream result: %v", err)
	}
	if result.Reasoning == nil || len(result.Reasoning.Summary) != 2 || result.Reasoning.Summary[0] != "first summary" || result.Reasoning.Summary[1] != "second summary" {
		t.Fatalf("unexpected fallback summaries: %#v", result.Reasoning)
	}
	if len(result.Reasoning.Blocks) != 1 || result.Reasoning.Blocks[0].Text != "private thought" {
		t.Fatalf("unexpected fallback thinking: %#v", result.Reasoning)
	}
}

func TestProcessStreamEventForwardsRawLifecycleEvents(t *testing.T) {
	response := map[string]any{
		"id":                  "resp_lifecycle",
		"object":              "response",
		"model":               "gpt-5.4",
		"status":              "completed",
		"output":              []any{},
		"parallel_tool_calls": true,
		"text":                map[string]any{"format": map[string]any{"type": "text"}},
	}
	payloads := []map[string]any{
		{"type": "response.created", "sequence_number": 1, "response": response},
		{"type": "response.in_progress", "sequence_number": 2, "response": response},
		{
			"type": "response.output_item.added", "sequence_number": 3, "output_index": 0,
			"item": map[string]any{"id": "msg_1", "type": "message", "status": "in_progress", "role": "assistant", "content": []any{}},
		},
		{
			"type": "response.content_part.added", "sequence_number": 4, "output_index": 0, "content_index": 0, "item_id": "msg_1",
			"part": map[string]any{"type": "output_text", "text": "", "annotations": []any{}},
		},
		{
			"type": "response.output_text.done", "sequence_number": 5, "output_index": 0, "content_index": 0, "item_id": "msg_1",
			"text": "hello", "logprobs": []any{},
		},
		{
			"type": "response.content_part.done", "sequence_number": 6, "output_index": 0, "content_index": 0, "item_id": "msg_1",
			"part": map[string]any{"type": "output_text", "text": "hello", "annotations": []any{}},
		},
		{
			"type": "response.output_item.done", "sequence_number": 7, "output_index": 0,
			"item": map[string]any{"id": "msg_1", "type": "message", "status": "completed", "role": "assistant", "content": []any{}},
		},
		{"type": "response.completed", "sequence_number": 8, "response": response},
	}

	state := &responseStreamState{toolCalls: map[int]streamToolCallState{}}
	for _, payload := range payloads {
		ev := mustDecodeStreamEvent(t, payload)
		calls := 0
		var rawType string
		err := processStreamEvent(ev, state, false, func(event chat.StreamEvent) error {
			calls++
			data, err := json.Marshal(event.Raw)
			if err != nil {
				return err
			}
			var envelope struct {
				Type string `json:"type"`
			}
			if err := json.Unmarshal(data, &envelope); err != nil {
				return err
			}
			rawType = envelope.Type
			return nil
		})
		if err != nil {
			t.Fatalf("process %q: %v", payload["type"], err)
		}
		if calls != 1 || rawType != payload["type"] {
			t.Fatalf("event %q callbacks=%d raw_type=%q", payload["type"], calls, rawType)
		}
	}
}

func TestFinalizeStreamResultKeepsCompletedReasoningAuthoritative(t *testing.T) {
	state := &responseStreamState{
		toolCalls: map[int]streamToolCallState{},
		completed: mustDecodeResponseOnly(t, map[string]any{
			"id":                  "resp_reasoning",
			"model":               "gpt-5.4",
			"object":              "response",
			"parallel_tool_calls": true,
			"status":              "completed",
			"output": []any{
				map[string]any{
					"id":      "rs_1",
					"type":    "reasoning",
					"status":  "completed",
					"summary": []any{map[string]any{"type": "summary_text", "text": "complete summary"}},
					"content": []any{map[string]any{"type": "reasoning_text", "text": "complete thought"}},
				},
			},
			"usage": map[string]any{
				"input_tokens":          1,
				"input_tokens_details":  map[string]any{},
				"output_tokens":         1,
				"output_tokens_details": map[string]any{},
				"total_tokens":          2,
			},
			"text": map[string]any{"format": map[string]any{"type": "text"}},
		}),
	}
	state.summaries.append(responseReasoningKey{itemID: "rs_1", outputIndex: 0, partIndex: 0}, "stream summary")
	state.thinking.append(responseReasoningKey{itemID: "rs_1", outputIndex: 0, partIndex: 0}, "stream thought")

	result, err := finalizeStreamResult(state)
	if err != nil {
		t.Fatalf("finalize stream result: %v", err)
	}
	if result.Reasoning == nil || len(result.Reasoning.Summary) != 1 || result.Reasoning.Summary[0] != "complete summary" {
		t.Fatalf("completed summary was not authoritative: %#v", result.Reasoning)
	}
	if len(result.Reasoning.Blocks) != 1 || result.Reasoning.Blocks[0].Text != "complete thought" {
		t.Fatalf("completed thinking was not authoritative: %#v", result.Reasoning)
	}
}

func TestFinalizeStreamResultFallsBackToAccumulatedTextDelta(t *testing.T) {
	state := &responseStreamState{
		toolCalls: map[int]streamToolCallState{},
		completed: mustDecodeResponseOnly(t, map[string]any{
			"id":                  "resp_789",
			"model":               "gpt-5.4",
			"object":              "response",
			"parallel_tool_calls": true,
			"temperature":         1,
			"tool_choice":         "auto",
			"tools":               []any{},
			"top_p":               1,
			"status":              "completed",
			"output":              []any{},
			"usage": map[string]any{
				"input_tokens":         8,
				"input_tokens_details": map[string]any{},
				"output_tokens":        3,
				"output_tokens_details": map[string]any{
					"reasoning_tokens": 0,
				},
				"total_tokens": 11,
			},
			"text": map[string]any{
				"format": map[string]any{"type": "text"},
			},
		}),
	}
	state.text.WriteString(`{"ok":true}`)

	result, err := finalizeStreamResult(state)
	if err != nil {
		t.Fatalf("finalizeStreamResult: %v", err)
	}
	if result.Text != `{"ok":true}` {
		t.Fatalf("unexpected fallback text: %q", result.Text)
	}
	if len(result.Parts) != 1 || result.Parts[0].Text != `{"ok":true}` {
		t.Fatalf("unexpected fallback parts: %#v", result.Parts)
	}
	if result.Usage.TotalTokens != 11 {
		t.Fatalf("unexpected usage: %#v", result.Usage)
	}
}

func TestFinalizeStreamResultFallsBackToAccumulatedToolCalls(t *testing.T) {
	state := &responseStreamState{
		toolCalls: map[int]streamToolCallState{
			0: {
				CallID:    "call_1",
				ItemID:    "fc_1",
				Name:      "get_weather",
				Arguments: `{"city":"Tokyo"}`,
			},
		},
		completed: mustDecodeResponseOnly(t, map[string]any{
			"id":                  "resp_790",
			"model":               "gpt-5.4",
			"object":              "response",
			"parallel_tool_calls": true,
			"temperature":         1,
			"tool_choice":         "auto",
			"tools":               []any{},
			"top_p":               1,
			"status":              "completed",
			"output":              []any{},
			"usage": map[string]any{
				"input_tokens":         8,
				"input_tokens_details": map[string]any{},
				"output_tokens":        0,
				"output_tokens_details": map[string]any{
					"reasoning_tokens": 0,
				},
				"total_tokens": 8,
			},
			"text": map[string]any{
				"format": map[string]any{"type": "text"},
			},
		}),
	}

	result, err := finalizeStreamResult(state)
	if err != nil {
		t.Fatalf("finalizeStreamResult: %v", err)
	}
	if len(result.ToolCalls) != 1 {
		t.Fatalf("unexpected fallback tool calls: %#v", result.ToolCalls)
	}
	if result.ToolCalls[0].ID != "call_1" || result.ToolCalls[0].Function.Name != "get_weather" || result.ToolCalls[0].Function.Arguments != `{"city":"Tokyo"}` {
		t.Fatalf("unexpected fallback tool call: %#v", result.ToolCalls[0])
	}
	if len(result.Messages) != 1 || len(result.Messages[0].ToolCalls) != 1 {
		t.Fatalf("unexpected fallback messages: %#v", result.Messages)
	}
}

func mustDecodeResponse(t *testing.T, payload map[string]any) (*wireResponse, json.RawMessage) {
	t.Helper()
	data, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal response payload: %v", err)
	}
	var out wireResponse
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	return &out, json.RawMessage(data)
}

func mustDecodeResponseOnly(t *testing.T, payload map[string]any) *wireResponse {
	t.Helper()
	resp, _ := mustDecodeResponse(t, payload)
	return resp
}

func mustDecodeStreamEvent(t *testing.T, payload map[string]any) wireStreamEvent {
	t.Helper()
	data, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal stream payload: %v", err)
	}
	out, err := decodeWireStreamEvent(data)
	if err != nil {
		t.Fatalf("unmarshal stream event: %v", err)
	}
	return out
}

func writeOpenAIResponseSSE(t *testing.T, w http.ResponseWriter, payload map[string]any) {
	t.Helper()
	data, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal sse payload: %v", err)
	}
	if _, err := w.Write(append(append([]byte("data: "), data...), []byte("\n\n")...)); err != nil {
		t.Fatalf("write sse: %v", err)
	}
}

func TestBuildParamsMuseRules(t *testing.T) {
	newReq := func() *chat.Request {
		return &chat.Request{Model: "muse-spark-1.3", Messages: []chat.Message{chat.User("hello")}}
	}

	req := newReq()
	auto := chat.ToolChoiceAuto()
	effort := chat.ReasoningEffortMax
	req.ToolChoice = &auto
	req.Options.ReasoningEffort = &effort
	params, err := buildParams(req, "", false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if params.reasoningEffort() != "max" {
		t.Fatalf("effort = %q, want max", params.reasoningEffort())
	}

	req = newReq()
	required := chat.ToolChoiceRequired()
	req.ToolChoice = &required
	if _, err := buildParams(req, "", false); err == nil || !strings.Contains(err.Error(), "tool choice auto") {
		t.Fatalf("expected forced tool choice to be rejected, got %v", err)
	}

	req = newReq()
	req.Options.OpenAI = jsonmap.JSONMap{"tool_choice": "required"}
	if _, err := buildParams(req, "", false); err == nil || !strings.Contains(err.Error(), "tool choice auto") {
		t.Fatalf("expected raw forced tool choice to be rejected, got %v", err)
	}

	req = newReq()
	none := chat.ReasoningEffortNone
	req.Options.ReasoningEffort = &none
	if _, err := buildParams(req, "", false); err == nil || !strings.Contains(err.Error(), "none") {
		t.Fatalf("expected effort none to be rejected, got %v", err)
	}
}

func TestCapturedWireRequestExplicitZeroFalseHeadersAndNoEnvLeak(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "sk-env-must-not-be-used")
	t.Setenv("OPENAI_BASE_URL", "https://env-leak.example/v1")
	t.Setenv("OPENAI_ORG_ID", "org-env-leak")
	t.Setenv("OPENAI_PROJECT_ID", "proj-env-leak")
	t.Setenv("OPENAI_CUSTOM_HEADERS", "X-Env-Leak: leaked")

	const exactResponseBody = `{"id":"resp_wire","object":"response","model":"gpt-4.1","status":"completed","output":[{"id":"ts_1","type":"tool_search_call","arguments":{"query":"weather"}},{"id":"msg_1","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"wire ok","annotations":[]}]}],"usage":{"input_tokens":5,"output_tokens":2,"total_tokens":7}}`

	var gotURL string
	var gotHeader http.Header
	var gotBody map[string]any
	p, err := New(Config{
		APIKey:       "sk-explicit-key",
		DefaultModel: "gpt-4.1",
		Headers:      map[string]string{"X-Custom": "custom-val"},
		HTTPClient: &http.Client{Transport: countRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			gotURL = r.URL.String()
			gotHeader = r.Header.Clone()
			if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
				return nil, err
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(exactResponseBody)),
			}, nil
		})},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	zeroFloat := 0.0
	zeroInt := 0
	result, err := p.Chat(context.Background(), &chat.Request{
		Messages: []chat.Message{chat.User("hello")},
		Options: chat.Options{
			Temperature: &zeroFloat,
			TopP:        &zeroFloat,
			MaxTokens:   &zeroInt,
			OpenAI: jsonmap.JSONMap{
				"max_tool_calls":      0,
				"top_logprobs":        0,
				"parallel_tool_calls": false,
				"store":               false,
				"background":          false,
			},
		},
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}

	if gotURL != "https://api.openai.com/v1/responses" {
		t.Fatalf("URL = %q, want default https://api.openai.com/v1/responses", gotURL)
	}
	if gotHeader.Get("Authorization") != "Bearer sk-explicit-key" {
		t.Fatalf("Authorization = %q", gotHeader.Get("Authorization"))
	}
	if gotHeader.Get("X-Custom") != "custom-val" || gotHeader.Get("Accept") != "application/json" || gotHeader.Get("Content-Type") != "application/json" {
		t.Fatalf("unexpected headers: %#v", gotHeader)
	}
	for _, forbiddenHeader := range []string{"OpenAI-Organization", "OpenAI-Project", "X-Env-Leak"} {
		if gotHeader.Get(forbiddenHeader) != "" {
			t.Fatalf("leaked ambient env header %s=%q", forbiddenHeader, gotHeader.Get(forbiddenHeader))
		}
	}

	for _, zeroKey := range []string{"temperature", "top_p", "max_output_tokens", "max_tool_calls", "top_logprobs"} {
		v, exists := gotBody[zeroKey]
		if !exists || v != float64(0) {
			t.Fatalf("expected explicit zero %s=0 on wire, got %#v (exists=%t)", zeroKey, v, exists)
		}
	}
	for _, falseKey := range []string{"parallel_tool_calls", "store", "background"} {
		v, exists := gotBody[falseKey]
		if !exists || v != false {
			t.Fatalf("expected explicit false %s=false on wire, got %#v (exists=%t)", falseKey, v, exists)
		}
	}

	rawMsg, ok := result.Raw.(json.RawMessage)
	if !ok || string(rawMsg) != exactResponseBody {
		t.Fatalf("Result.Raw = %T (%s), want exact json.RawMessage %s", result.Raw, string(rawMsg), exactResponseBody)
	}
	if result.Text != "wire ok" || result.FinishReason != "stop" {
		t.Fatalf("unexpected result: %+v", result)
	}
}
