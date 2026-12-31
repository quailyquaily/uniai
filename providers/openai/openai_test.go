package openai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/quailyquaily/uniai/chat"
	"github.com/quailyquaily/uniai/internal/oaicompat"
	"github.com/quailyquaily/uniai/jsonmap"
)

func TestBuildRequestMapping(t *testing.T) {
	temp := 0.4
	topP := 0.8
	maxTokens := 256
	presence := 0.1
	frequency := 0.2
	user := "end-user-1"

	req := &chat.Request{
		Model: "gpt-4.1-mini",
		Messages: []chat.Message{
			chat.User("hello"),
		},
		Options: chat.Options{
			Temperature:      &temp,
			TopP:             &topP,
			MaxTokens:        &maxTokens,
			Stop:             []string{"END"},
			PresencePenalty:  &presence,
			FrequencyPenalty: &frequency,
			User:             &user,
		},
		Tools: []chat.Tool{
			chat.FunctionTool("get_weather", "desc", []byte(`{"type":"object"}`)),
		},
		ToolChoice: func() *chat.ToolChoice {
			c := chat.ToolChoiceFunction("get_weather")
			return &c
		}(),
	}

	params, err := buildParams(req, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if params.Model != "gpt-4.1-mini" {
		t.Fatalf("model mismatch")
	}
	if params.Temperature == nil || *params.Temperature != temp {
		t.Fatalf("temperature mismatch")
	}
	if params.TopP == nil || *params.TopP != topP {
		t.Fatalf("temperature/top_p mismatch")
	}
	if params.MaxCompletionTokens == nil || *params.MaxCompletionTokens != int64(maxTokens) {
		t.Fatalf("max completion tokens mismatch")
	}
	if len(params.Stop) != 1 || params.Stop[0] != "END" {
		t.Fatalf("stop mismatch")
	}
	if params.PresencePenalty == nil || *params.PresencePenalty != presence {
		t.Fatalf("presence penalty mismatch")
	}
	if params.FrequencyPenalty == nil || *params.FrequencyPenalty != frequency {
		t.Fatalf("penalty mismatch")
	}
	if params.User == nil || *params.User != user {
		t.Fatalf("user mismatch")
	}
	if len(params.Tools) != 1 {
		t.Fatalf("tools not mapped")
	}
	if params.ToolChoice == nil || params.ToolChoice.Mode != "function" || params.ToolChoice.FunctionName != "get_weather" {
		t.Fatalf("tool choice not mapped")
	}
}

func TestMaxCompletionTokensHeuristic(t *testing.T) {
	req := &chat.Request{
		Model: "o1-mini",
		Messages: []chat.Message{
			chat.User("hello"),
		},
	}
	maxTokens := 128
	req.Options.MaxTokens = &maxTokens
	params, err := buildParams(req, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if params.MaxCompletionTokens == nil || *params.MaxCompletionTokens != int64(maxTokens) {
		t.Fatalf("expected max_completion_tokens for o1 models")
	}
}

func TestBuildParamsMapsReasoningEffort(t *testing.T) {
	req := &chat.Request{
		Model: "gpt-5",
		Messages: []chat.Message{
			chat.User("hello"),
		},
		Options: chat.Options{
			ReasoningEffort: func() *chat.ReasoningEffort {
				v := chat.ReasoningEffortHigh
				return &v
			}(),
		},
	}

	params, err := buildParams(req, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if params.ReasoningEffort != "high" {
		t.Fatalf("unexpected reasoning effort: %q", params.ReasoningEffort)
	}
}

func TestBuildParamsDropsKimiK26FixedSamplingParams(t *testing.T) {
	temp := 0.2
	topP := 0.9
	presence := 0.1
	frequency := 0.2
	req := &chat.Request{
		Model: "moonshotai/kimi-k2.6",
		Messages: []chat.Message{
			chat.User("hello"),
		},
		Options: chat.Options{
			Temperature:      &temp,
			TopP:             &topP,
			PresencePenalty:  &presence,
			FrequencyPenalty: &frequency,
			OpenAI: jsonmap.JSONMap{
				"n": 2,
			},
		},
	}

	params, err := buildParams(req, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if params.Temperature != nil || params.TopP != nil || params.N != nil ||
		params.PresencePenalty != nil || params.FrequencyPenalty != nil {
		t.Fatalf("expected fixed Kimi sampling params to be omitted, got %#v", params)
	}
}

func TestBuildParamsDropsKimiK3FixedSamplingParamsAndMapsXHighEffort(t *testing.T) {
	temp := 0.2
	topP := 0.9
	presence := 0.1
	frequency := 0.2
	effort := chat.ReasoningEffortXHigh
	req := &chat.Request{
		Model: "moonshotai/kimi-k3",
		Messages: []chat.Message{
			chat.User("hello"),
		},
		Options: chat.Options{
			Temperature:      &temp,
			TopP:             &topP,
			PresencePenalty:  &presence,
			FrequencyPenalty: &frequency,
			ReasoningEffort:  &effort,
			OpenAI: jsonmap.JSONMap{
				"n": 2,
			},
		},
	}

	params, err := buildParams(req, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if params.Temperature != nil || params.TopP != nil || params.N != nil ||
		params.PresencePenalty != nil || params.FrequencyPenalty != nil {
		t.Fatalf("expected fixed Kimi K3 sampling params to be omitted, got %#v", params)
	}
	if params.ReasoningEffort != "max" {
		t.Fatalf("expected Kimi K3 xhigh effort to map to max, got %q", params.ReasoningEffort)
	}
}

func TestBuildParamsRejectsUnsupportedKimiK3ReasoningEffort(t *testing.T) {
	effort := chat.ReasoningEffortMedium
	req := &chat.Request{
		Model: "kimi-k3",
		Messages: []chat.Message{
			chat.User("hello"),
		},
		Options: chat.Options{
			ReasoningEffort: &effort,
		},
	}

	_, err := buildParams(req, "")
	if err == nil || !strings.Contains(err.Error(), "kimi-k3") || !strings.Contains(err.Error(), "medium") {
		t.Fatalf("expected unsupported Kimi K3 reasoning effort error, got %v", err)
	}
}

func TestBuildParamsDropsGPT5ReasoningSamplingParams(t *testing.T) {
	temp := 0.2
	topP := 0.9
	req := &chat.Request{
		Model: "gpt-5.2",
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
				"logprobs":     true,
				"top_logprobs": 3,
			},
		},
	}

	params, err := buildParams(req, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if params.Temperature != nil || params.TopP != nil || params.Logprobs != nil || params.TopLogprobs != nil {
		t.Fatalf("expected GPT-5 reasoning sampling params to be omitted, got %#v", params)
	}
	if params.ReasoningEffort != "high" {
		t.Fatalf("unexpected reasoning effort: %q", params.ReasoningEffort)
	}
}

func TestBuildParamsKeepsGPT52SamplingWithReasoningNone(t *testing.T) {
	temp := 0.2
	topP := 0.9
	req := &chat.Request{
		Model: "gpt-5.2",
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

	params, err := buildParams(req, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if params.Temperature == nil || *params.Temperature != temp {
		t.Fatalf("expected temperature to be preserved, got %#v", params.Temperature)
	}
	if params.TopP == nil || *params.TopP != topP {
		t.Fatalf("expected top_p to be preserved, got %#v", params.TopP)
	}
}

func TestBuildParamsDropsOlderGPT5SamplingParams(t *testing.T) {
	temp := 0.2
	req := &chat.Request{
		Model: "gpt-5",
		Messages: []chat.Message{
			chat.User("hello"),
		},
		Options: chat.Options{
			Temperature: &temp,
		},
	}

	params, err := buildParams(req, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if params.Temperature != nil {
		t.Fatalf("expected older GPT-5 temperature to be omitted, got %#v", params.Temperature)
	}
}

func TestBuildParamsMapsPromptCacheRetention(t *testing.T) {
	req := &chat.Request{
		Model: "gpt-4.1-mini",
		Messages: []chat.Message{
			chat.User("hello"),
		},
		Options: chat.Options{
			OpenAI: jsonmap.JSONMap{
				"prompt_cache_retention": "24h",
			},
		},
	}

	params, err := buildParams(req, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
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
				Model: "gpt-4.1-mini",
				Messages: []chat.Message{
					chat.User("hello"),
				},
				Options: chat.Options{
					OpenAI: jsonmap.JSONMap{
						"prompt_cache_key": tt.key,
					},
				},
			}

			_, err := buildParams(req, "")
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

	params, err := buildParams(req, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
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

	params, err := buildParams(req, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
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

	params, err := buildParams(req, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	data, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}
	payload := string(data)
	if !strings.Contains(payload, `"content":[{"text":"stable system prompt","prompt_cache_breakpoint":{"mode":"explicit"},"type":"text"}]`) {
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

	params, err := buildParams(req, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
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
		Model: "gpt-5.6-terra",
		Messages: []chat.Message{
			chat.User("hello"),
		},
		Options: chat.Options{
			OpenAI: jsonmap.JSONMap{
				"prompt_cache_retention": "in_memory",
			},
		},
	}

	params, err := buildParams(req, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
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

	params, err := buildParams(req, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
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

	_, err := buildParams(req, "")
	if err == nil || !strings.Contains(err.Error(), "minimal") || !strings.Contains(err.Error(), "gpt-5.6") {
		t.Fatalf("expected GPT-5.6 minimal reasoning effort error, got %v", err)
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

			_, err := buildParams(req, "")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected invalid %s error, got %v", tc.want, err)
			}
		})
	}
}

func TestBuildParamsRejectsReasoningBudget(t *testing.T) {
	budget := 4096
	req := &chat.Request{
		Model: "gpt-5",
		Messages: []chat.Message{
			chat.User("hello"),
		},
		Options: chat.Options{
			ReasoningBudget: &budget,
		},
	}

	_, err := buildParams(req, "")
	if err == nil {
		t.Fatalf("expected error")
	}
	if got := err.Error(); got == "" || !strings.Contains(got, "reasoning budget") || !strings.Contains(got, "reasoning effort") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestBuildParamsAllowsReasoningDetailsRegardlessOfModel(t *testing.T) {
	tests := []struct {
		name     string
		provider string
		model    string
	}{
		{name: "DeepSeek route", provider: "deepseek", model: "deepseek-chat"},
		{name: "DeepSeek model", provider: "openai", model: "deepseek-reasoner"},
		{name: "Kimi model", provider: "openai", model: "moonshotai/kimi-k2.6"},
		{name: "Kimi K3", provider: "openai", model: "kimi-k3"},
		{name: "OpenAI model", provider: "openai", model: "gpt-5.4"},
		{name: "custom model", provider: "openai", model: "deployment-alias"},
		{name: "compatible provider", provider: "xai", model: "deployment-alias"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := &chat.Request{
				Provider: tt.provider,
				Model:    tt.model,
				Messages: []chat.Message{chat.User("hello")},
				Options: chat.Options{
					ReasoningDetails: true,
				},
			}

			if _, err := buildParams(req, ""); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestBuildParamsRejectsExplicitCacheControl(t *testing.T) {
	req := &chat.Request{
		Model: "gpt-4.1-mini",
		Messages: []chat.Message{
			chat.UserParts(chat.WithPartCacheControl(chat.TextPart("hello"), chat.CacheTTL5m())),
		},
	}

	_, err := buildParams(req, "")
	if err == nil {
		t.Fatalf("expected error")
	}
	if !strings.Contains(err.Error(), "explicit cache control") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestToolSchemaAddsArrayItems(t *testing.T) {
	req := &chat.Request{
		Model: "gpt-4.1-mini",
		Messages: []chat.Message{
			chat.User("hello"),
		},
		Tools: []chat.Tool{
			chat.FunctionTool("url_fetch", "desc", []byte(`{"type":"object","properties":{"body":{"type":["string","object","array","number","boolean","null"]}}}`)),
		},
	}

	params, err := buildParams(req, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(params.Tools) != 1 {
		t.Fatalf("expected function tool parameters")
	}
	schema := params.Tools[0].Function.Parameters
	props, ok := schema["properties"].(map[string]any)
	if !ok {
		t.Fatalf("expected properties map in schema")
	}
	body, ok := props["body"].(map[string]any)
	if !ok {
		t.Fatalf("expected body schema map")
	}
	if _, ok := body["items"]; !ok {
		t.Fatalf("expected items to be added for array type")
	}
}

func TestBuildRequestMapsUserImageBase64Part(t *testing.T) {
	req := &chat.Request{
		Model: "gpt-5.2",
		Messages: []chat.Message{
			chat.UserParts(
				chat.TextPart("describe this"),
				chat.ImageBase64Part("image/jpeg", "QUJD"),
			),
		},
	}

	params, err := buildParams(req, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(params.Messages) != 1 || params.Messages[0].Role != chat.RoleUser || params.Messages[0].Content == nil {
		t.Fatalf("expected one user message")
	}
	parts := params.Messages[0].Content.Parts
	if len(parts) != 2 {
		t.Fatalf("expected two user content parts, got %d", len(parts))
	}
	if parts[0].Type != "text" || parts[0].Text == nil || *parts[0].Text != "describe this" {
		t.Fatalf("expected first part as text, got %#v", parts[0])
	}
	if parts[1].Type != "image_url" || parts[1].ImageURL == nil {
		t.Fatalf("expected second part as image_url, got %#v", parts[1])
	}
	if got := parts[1].ImageURL.URL; got != "data:image/jpeg;base64,QUJD" {
		t.Fatalf("unexpected image url payload: %q", got)
	}
}

func TestToResultAddsTextPart(t *testing.T) {
	resp := &oaicompat.ChatCompletion{
		Model: "gpt-5.2",
		Usage: oaicompat.CompletionUsage{
			PromptTokensDetails: oaicompat.PromptTokensDetails{
				CachedTokens: oaicompat.Int64(9),
			},
		},
		Choices: []oaicompat.ChatCompletionChoice{
			{
				Message: oaicompat.ChatCompletionMessage{
					Content: "hello",
				},
			},
		},
	}

	out := toResult(resp)
	if len(out.Parts) != 1 {
		t.Fatalf("expected one text part, got %d", len(out.Parts))
	}
	if out.Parts[0].Type != chat.PartTypeText || out.Parts[0].Text != "hello" {
		t.Fatalf("unexpected parts: %#v", out.Parts)
	}
	if out.Usage.Cache.CachedInputTokens != 9 {
		t.Fatalf("unexpected cache usage: %#v", out.Usage.Cache)
	}
}

func TestToResultPreservesAssistantReasoningContent(t *testing.T) {
	var resp oaicompat.ChatCompletion
	if err := json.Unmarshal([]byte(`{
		"model": "custom-thinking-model",
		"choices": [
			{
				"message": {
					"role": "assistant",
					"reasoning_content": "real reasoning",
					"content": "using a tool",
					"tool_calls": [
						{
							"id": "call_1",
							"type": "function",
							"function": {
								"name": "read_file",
								"arguments": "{\"path\":\"README.md\"}"
							}
						}
					]
				}
			}
		]
	}`), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}

	out := toResult(&resp)
	if len(out.Messages) != 1 {
		t.Fatalf("expected one replay message, got %#v", out.Messages)
	}
	if out.Messages[0].ReasoningContent != "real reasoning" {
		t.Fatalf("unexpected reasoning_content: %q", out.Messages[0].ReasoningContent)
	}
	if len(out.Messages[0].ToolCalls) != 1 || out.Messages[0].ToolCalls[0].ID != "call_1" {
		t.Fatalf("unexpected replay tool calls: %#v", out.Messages[0].ToolCalls)
	}
	if len(out.ToolCalls) != 1 || out.ToolCalls[0].ID != "call_1" {
		t.Fatalf("unexpected result tool calls: %#v", out.ToolCalls)
	}
}

func TestToResultUnwrapsFencedJSONContent(t *testing.T) {
	data, err := json.Marshal(map[string]any{
		"model": "custom-thinking-model",
		"choices": []map[string]any{
			{
				"message": map[string]any{
					"role":              "assistant",
					"content":           "```json\n{\n  \"type\": \"final\",\n  \"output\": \"ok\"\n}\n```",
					"reasoning_content": "real reasoning",
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal response: %v", err)
	}

	var resp oaicompat.ChatCompletion
	if err := json.Unmarshal(data, &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}

	out := toResult(&resp)
	want := "{\n  \"type\": \"final\",\n  \"output\": \"ok\"\n}"
	if out.Text != want {
		t.Fatalf("unexpected text:\n%s", out.Text)
	}
	if len(out.Parts) != 1 || out.Parts[0].Text != want {
		t.Fatalf("unexpected parts: %#v", out.Parts)
	}
	if len(out.Messages) != 1 || out.Messages[0].Content != want {
		t.Fatalf("unexpected replay messages: %#v", out.Messages)
	}
	if out.Messages[0].ReasoningContent != "real reasoning" {
		t.Fatalf("unexpected reasoning_content: %q", out.Messages[0].ReasoningContent)
	}
	var payload struct {
		Type   string `json:"type"`
		Output string `json:"output"`
	}
	if err := json.Unmarshal([]byte(out.Text), &payload); err != nil {
		t.Fatalf("normalized text should be json: %v", err)
	}
	if payload.Type != "final" || payload.Output != "ok" {
		t.Fatalf("unexpected payload: %#v", payload)
	}
}

func TestToResultReadsTopLevelCachedTokensFallback(t *testing.T) {
	var resp oaicompat.ChatCompletion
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
			"cached_tokens": 6
		}
	}`), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}

	out := toResult(&resp)
	if out.Usage.Cache.CachedInputTokens != 6 {
		t.Fatalf("unexpected cache usage: %#v", out.Usage.Cache)
	}
}

func TestToResultPrefersPromptTokensDetailsCachedTokensOverTopLevelFallback(t *testing.T) {
	var resp oaicompat.ChatCompletion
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
			"cached_tokens": 6,
			"prompt_tokens_details": {
				"cached_tokens": 4
			}
		}
	}`), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}

	out := toResult(&resp)
	if out.Usage.Cache.CachedInputTokens != 4 {
		t.Fatalf("unexpected cache usage: %#v", out.Usage.Cache)
	}
}

func TestToResultReadsPromptTokensDetailsCacheWriteTokens(t *testing.T) {
	var resp oaicompat.ChatCompletion
	if err := json.Unmarshal([]byte(`{
		"model": "gpt-5.6",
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
			"prompt_tokens_details": {
				"cached_tokens": 4,
				"cache_write_tokens": 5
			}
		}
	}`), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}

	out := toResult(&resp)
	if out.Usage.Cache.CacheCreationInputTokens != 5 {
		t.Fatalf("unexpected cache usage: %#v", out.Usage.Cache)
	}
}

func TestChatAppliesCustomHeaders(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		if got := r.Header.Get("X-Test-Header"); got != "test-value" {
			t.Fatalf("expected custom header, got %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(map[string]any{
			"id":      "chatcmpl_test",
			"object":  "chat.completion",
			"created": 0,
			"model":   "gpt-4.1-mini",
			"choices": []map[string]any{
				{
					"index": 0,
					"message": map[string]any{
						"role":    "assistant",
						"content": "ok",
					},
					"finish_reason": "stop",
				},
			},
			"usage": map[string]any{
				"prompt_tokens":     1,
				"completion_tokens": 1,
				"total_tokens":      2,
			},
		}); err != nil {
			t.Fatalf("encode response: %v", err)
		}
	}))
	defer server.Close()

	p, err := New(Config{
		APIKey:       "test-key",
		BaseURL:      server.URL + "/v1",
		DefaultModel: "gpt-4.1-mini",
		Headers: map[string]string{
			"X-Test-Header": "test-value",
		},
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
	if resp.Text != "ok" {
		t.Fatalf("unexpected text: %q", resp.Text)
	}
}

func TestChatAggregatesEventStreamOnNonStreamingRequest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		writeOpenAIChatSSE(t, w, `{"id":"chatcmpl_test","object":"chat.completion.chunk","created":0,"model":"gpt-5.4","choices":[{"index":0,"delta":{"role":"assistant","content":"hello"},"finish_reason":null}]}`)
		writeOpenAIChatSSE(t, w, `{"id":"chatcmpl_test","object":"chat.completion.chunk","created":0,"model":"gpt-5.4","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`)
		writeOpenAIChatSSE(t, w, `{"id":"chatcmpl_test","object":"chat.completion.chunk","created":0,"model":"gpt-5.4","choices":[],"usage":{"prompt_tokens":2,"completion_tokens":1,"total_tokens":3}}`)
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

func TestChatStreamsKimiReasoningDetails(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		writeOpenAIChatSSE(t, w, `{"id":"chatcmpl_kimi","object":"chat.completion.chunk","created":0,"model":"kimi-k3","choices":[{"index":0,"delta":{"reasoning_content":"inspect"},"finish_reason":null}]}`)
		writeOpenAIChatSSE(t, w, `{"id":"chatcmpl_kimi","object":"chat.completion.chunk","created":0,"model":"kimi-k3","choices":[{"index":0,"delta":{"content":"answer"},"finish_reason":null}]}`)
		writeOpenAIChatSSE(t, w, `{"id":"chatcmpl_kimi","object":"chat.completion.chunk","created":0,"model":"kimi-k3","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`)
		writeOpenAIChatSSE(t, w, `{"id":"chatcmpl_kimi","object":"chat.completion.chunk","created":0,"model":"kimi-k3","choices":[],"usage":{"prompt_tokens":2,"completion_tokens":2,"total_tokens":4}}`)
	}))
	defer server.Close()

	p, err := New(Config{
		APIKey:       "test-key",
		BaseURL:      server.URL + "/v1",
		DefaultModel: "kimi-k3",
	})
	if err != nil {
		t.Fatalf("new provider: %v", err)
	}

	var events []chat.StreamEvent
	result, err := p.Chat(context.Background(), &chat.Request{
		Messages: []chat.Message{chat.User("hello")},
		Options: chat.Options{
			ReasoningDetails: true,
			OnStream: func(event chat.StreamEvent) error {
				events = append(events, event)
				return nil
			},
		},
	})
	if err != nil {
		t.Fatalf("chat: %v", err)
	}
	if len(events) != 3 || events[0].ReasoningDelta == nil || events[0].ReasoningDelta.Delta != "inspect" || events[1].Delta != "answer" || !events[2].Done {
		t.Fatalf("unexpected stream events: %#v", events)
	}
	if result.Reasoning == nil || len(result.Reasoning.Blocks) != 1 || result.Reasoning.Blocks[0].Text != "inspect" {
		t.Fatalf("unexpected reasoning result: %#v", result.Reasoning)
	}
	if len(result.Messages) != 1 || result.Messages[0].ReasoningContent != "inspect" {
		t.Fatalf("reasoning replay was not preserved: %#v", result.Messages)
	}
}

func TestBuildParamsMapsAssistantReasoningContent(t *testing.T) {
	req := &chat.Request{
		Model: "custom-thinking-model",
		Messages: []chat.Message{
			chat.User("run tool"),
			{
				Role:             chat.RoleAssistant,
				ReasoningContent: "real reasoning",
				ToolCalls: []chat.ToolCall{
					{
						ID:   "call_1",
						Type: "function",
						Function: chat.ToolCallFunction{
							Name:      "read_file",
							Arguments: `{"path":"/tmp/a.txt"}`,
						},
					},
				},
			},
		},
	}

	params, err := buildParams(req, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	got := readReasoningContentFromAssistantMessageParam(t, &params.Messages[1])
	if got != "real reasoning" {
		t.Fatalf("expected reasoning_content, got %q", got)
	}
}

func TestBuildParamsDoesNotInjectMissingReasoningContent(t *testing.T) {
	req := &chat.Request{
		Model: "custom-model",
		Messages: []chat.Message{
			chat.User("run tool"),
			{
				Role: chat.RoleAssistant,
				ToolCalls: []chat.ToolCall{
					{
						ID:   "call_1",
						Type: "function",
						Function: chat.ToolCallFunction{
							Name:      "read_file",
							Arguments: `{"path":"/tmp/a.txt"}`,
						},
					},
				},
			},
		},
	}

	params, err := buildParams(req, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	got := readReasoningContentFromAssistantMessageParam(t, &params.Messages[1])
	if got != "" {
		t.Fatalf("request should not inject missing reasoning_content, got %q", got)
	}
}

func TestBuildParamsGeminiAddsThoughtSignatureFallback(t *testing.T) {
	req := &chat.Request{
		Model: "gemini-3-flash",
		Messages: []chat.Message{
			chat.User("run tool"),
			{
				Role: chat.RoleAssistant,
				ToolCalls: []chat.ToolCall{
					{
						ID:   "call_1",
						Type: "function",
						Function: chat.ToolCallFunction{
							Name:      "read_file",
							Arguments: `{"path":"/tmp/a.txt"}`,
						},
					},
				},
			},
		},
	}

	params, err := buildParams(req, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	sig := readThoughtSignatureFromAssistantToolCallParam(t, &params.Messages[1].ToolCalls[0])
	if sig != "skip_thought_signature_validator" {
		t.Fatalf("unexpected fallback signature: %q", sig)
	}
}

func TestBuildParamsGeminiPreservesThoughtSignature(t *testing.T) {
	req := &chat.Request{
		Model: "gemini-3-flash",
		Messages: []chat.Message{
			chat.User("run tool"),
			{
				Role: chat.RoleAssistant,
				ToolCalls: []chat.ToolCall{
					{
						ID:   "call_1",
						Type: "function",
						Function: chat.ToolCallFunction{
							Name:      "read_file",
							Arguments: `{"path":"/tmp/a.txt"}`,
						},
						ThoughtSignature: "sig_from_user",
					},
				},
			},
		},
	}

	params, err := buildParams(req, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	sig := readThoughtSignatureFromAssistantToolCallParam(t, &params.Messages[1].ToolCalls[0])
	if sig != "sig_from_user" {
		t.Fatalf("unexpected signature: %q", sig)
	}
}

func TestBuildParamsGeminiEmptyThoughtSignatureFallsBack(t *testing.T) {
	req := &chat.Request{
		Model: "gemini-3-flash",
		Messages: []chat.Message{
			chat.User("run tool"),
			{
				Role: chat.RoleAssistant,
				ToolCalls: []chat.ToolCall{
					{
						ID:   "call_1",
						Type: "function",
						Function: chat.ToolCallFunction{
							Name:      "read_file",
							Arguments: `{"path":"/tmp/a.txt"}`,
						},
						ThoughtSignature: "   ",
					},
				},
			},
		},
	}

	params, err := buildParams(req, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	sig := readThoughtSignatureFromAssistantToolCallParam(t, &params.Messages[1].ToolCalls[0])
	if sig != "skip_thought_signature_validator" {
		t.Fatalf("empty thought signature should fallback, got %q", sig)
	}
}

func TestBuildParamsNonGeminiDoesNotInjectThoughtSignature(t *testing.T) {
	req := &chat.Request{
		Model: "gpt-4.1-mini",
		Messages: []chat.Message{
			chat.User("run tool"),
			{
				Role: chat.RoleAssistant,
				ToolCalls: []chat.ToolCall{
					{
						ID:   "call_1",
						Type: "function",
						Function: chat.ToolCallFunction{
							Name:      "read_file",
							Arguments: `{"path":"/tmp/a.txt"}`,
						},
					},
				},
			},
		},
	}

	params, err := buildParams(req, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	sig := readThoughtSignatureFromAssistantToolCallParam(t, &params.Messages[1].ToolCalls[0])
	if sig != "" {
		t.Fatalf("non-gemini model should not inject thought signature, got %q", sig)
	}
}

func TestChatStreamLogsRawHTTPOnDecodeError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if _, err := w.Write([]byte("data: {\n\n")); err != nil {
			t.Fatalf("write response: %v", err)
		}
	}))
	defer server.Close()

	provider, err := New(Config{
		APIKey:       "test-key",
		BaseURL:      server.URL + "/v1",
		DefaultModel: "gpt-test",
	})
	if err != nil {
		t.Fatalf("new provider: %v", err)
	}

	debug := map[string]string{}
	_, err = provider.Chat(context.Background(), &chat.Request{
		Messages: []chat.Message{chat.User("hello")},
		Options: chat.Options{
			DebugFn: func(label, payload string) {
				debug[label] = payload
			},
			OnStream: func(chat.StreamEvent) error { return nil },
		},
	})
	if err == nil {
		t.Fatalf("expected stream decode error")
	}

	rawPayload := debug["openai.chat.stream.raw_error"]
	if rawPayload == "" {
		t.Fatalf("missing raw stream debug payload; debug=%#v", debug)
	}
	if strings.Contains(rawPayload, "test-key") {
		t.Fatalf("raw stream debug leaked api key: %s", rawPayload)
	}

	var payload struct {
		Error    string `json:"error"`
		Attempts int    `json:"attempts"`
		Response struct {
			StatusCode int `json:"status_code"`
		} `json:"response"`
		Body struct {
			BytesRead     int64  `json:"bytes_read"`
			CapturedBytes int    `json:"captured_bytes"`
			Truncated     bool   `json:"truncated"`
			Preview       string `json:"preview"`
			PreviewBase64 string `json:"preview_base64"`
		} `json:"body"`
	}
	if err := json.Unmarshal([]byte(rawPayload), &payload); err != nil {
		t.Fatalf("raw stream debug payload is not JSON: %v\n%s", err, rawPayload)
	}
	if !strings.Contains(payload.Error, "unexpected end of JSON input") {
		t.Fatalf("unexpected error in payload: %#v", payload)
	}
	if payload.Attempts != 1 || payload.Response.StatusCode != http.StatusOK {
		t.Fatalf("unexpected response metadata: %#v", payload)
	}
	if payload.Body.BytesRead != int64(len("data: {\n\n")) ||
		payload.Body.CapturedBytes != len("data: {\n\n") ||
		payload.Body.Truncated ||
		payload.Body.Preview != "data: {\n\n" ||
		payload.Body.PreviewBase64 == "" {
		t.Fatalf("unexpected body capture: %#v", payload.Body)
	}
}

func readThoughtSignatureFromAssistantToolCallParam(t *testing.T, call *oaicompat.ToolCallParam) string {
	t.Helper()
	if call == nil {
		return ""
	}
	raw, err := json.Marshal(call)
	if err != nil {
		t.Fatalf("marshal tool call: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("unmarshal tool call payload: %v", err)
	}
	extra, ok := payload["extra_content"].(map[string]any)
	if !ok {
		return ""
	}
	google, ok := extra["google"].(map[string]any)
	if !ok {
		return ""
	}
	sig, _ := google["thought_signature"].(string)
	return sig
}

func readReasoningContentFromAssistantMessageParam(t *testing.T, msg *oaicompat.MessageParam) string {
	t.Helper()
	if msg == nil {
		return ""
	}
	raw, err := json.Marshal(msg)
	if err != nil {
		t.Fatalf("marshal assistant message: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("unmarshal assistant message payload: %v", err)
	}
	value, _ := payload["reasoning_content"].(string)
	return value
}

func writeOpenAIChatSSE(t *testing.T, w http.ResponseWriter, data string) {
	t.Helper()
	if _, err := w.Write([]byte("data: " + data + "\n\n")); err != nil {
		t.Fatalf("write sse: %v", err)
	}
}

func TestBuildParamsMuseRules(t *testing.T) {
	newReq := func(model string) *chat.Request {
		return &chat.Request{Model: model, Messages: []chat.Message{chat.User("hello")}}
	}

	t.Run("overlay", func(t *testing.T) {
		req := newReq("muse-spark-1.3")
		maxTokens, temp, presence, frequency := 512, 0.7, 0.1, 0.2
		effort := chat.ReasoningEffortMax
		auto := chat.ToolChoiceAuto()
		req.Options.MaxTokens = &maxTokens
		req.Options.Temperature = &temp
		req.Options.PresencePenalty = &presence
		req.Options.FrequencyPenalty = &frequency
		req.Options.ReasoningEffort = &effort
		req.ToolChoice = &auto
		req.Options.OpenAI = jsonmap.JSONMap{
			"logprobs":     true,
			"top_logprobs": 3,
			"logit_bias":   map[string]any{"42": 5},
			"n":            1,
		}
		params, err := buildParamsForBase(req, "", false)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if params.MaxCompletionTokens == nil || *params.MaxCompletionTokens != 512 || params.MaxTokens != nil {
			t.Fatalf("expected max_completion_tokens only, got %+v / %+v", params.MaxCompletionTokens, params.MaxTokens)
		}
		if params.Temperature == nil || params.ReasoningEffort != "max" {
			t.Fatalf("temperature and effort must be kept, got %+v / %q", params.Temperature, params.ReasoningEffort)
		}
		if params.PresencePenalty != nil || params.FrequencyPenalty != nil || params.Logprobs != nil || params.TopLogprobs != nil || len(params.LogitBias) != 0 {
			t.Fatalf("penalties, logprobs and logit_bias must be dropped: %+v", params)
		}
		if _, ok := req.Options.OpenAI["logprobs"]; !ok || req.Options.PresencePenalty == nil {
			t.Fatal("caller options must not be mutated")
		}
	})

	rejects := []struct {
		name  string
		model string
		edit  func(*chat.Request)
		want  string
	}{
		{"effort none", "muse-ember-1.1", func(r *chat.Request) { e := chat.ReasoningEffortNone; r.Options.ReasoningEffort = &e }, "none"},
		{"raw effort none overrides public", "muse-wonder-1.0", func(r *chat.Request) {
			e := chat.ReasoningEffortHigh
			r.Options.ReasoningEffort = &e
			r.Options.OpenAI = jsonmap.JSONMap{"reasoning_effort": "none"}
		}, "none"},
		{"max on spark 1.2", "muse-spark-1.2", func(r *chat.Request) { e := chat.ReasoningEffortMax; r.Options.ReasoningEffort = &e }, "max"},
		{"max on contributor", "muse-spark-1.3-contributor", func(r *chat.Request) { e := chat.ReasoningEffortMax; r.Options.ReasoningEffort = &e }, "max"},
		{"stop", "muse-spark-1.3", func(r *chat.Request) { r.Options.Stop = []string{"END"} }, "stop"},
		{"raw n", "muse-spark-1.3", func(r *chat.Request) { r.Options.OpenAI = jsonmap.JSONMap{"n": 2} }, "n=1"},
		{"required tool choice", "muse-spark-1.3", func(r *chat.Request) { c := chat.ToolChoiceRequired(); r.ToolChoice = &c }, "tool choice auto"},
		{"none tool choice", "muse-ember-1.0", func(r *chat.Request) { c := chat.ToolChoiceNone(); r.ToolChoice = &c }, "tool choice auto"},
		{"function tool choice", "muse-wonder-1.0", func(r *chat.Request) { c := chat.ToolChoiceFunction("f"); r.ToolChoice = &c }, "tool choice auto"},
		{"raw verbosity", "muse-spark-1.3", func(r *chat.Request) { r.Options.OpenAI = jsonmap.JSONMap{"verbosity": "low"} }, "verbosity"},
		{"raw modalities", "muse-spark-1.3", func(r *chat.Request) { r.Options.OpenAI = jsonmap.JSONMap{"modalities": []any{"text"}} }, "modalities"},
	}
	for _, tc := range rejects {
		t.Run(tc.name, func(t *testing.T) {
			req := newReq(tc.model)
			tc.edit(req)
			_, err := buildParamsForBase(req, "", false)
			if err == nil || !strings.Contains(err.Error(), tc.model) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected error naming %q and %q, got %v", tc.model, tc.want, err)
			}
		})
	}
}

func TestChatPreservesExplicitZeroAndFalseOnWire(t *testing.T) {
	var capturedBody []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var err error
		capturedBody = make([]byte, r.ContentLength)
		_, err = r.Body.Read(capturedBody)
		if err != nil && err.Error() != "EOF" {
			t.Errorf("read body: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"c1","object":"chat.completion","model":"custom-zero-model","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"ok"}}],"extra_field":"kept"}`))
	}))
	defer server.Close()

	zeroInt := 0
	zeroFloat := 0.0
	emptyUser := ""
	falseBool := false

	tool := chat.FunctionTool("check_item", "desc", []byte(`{"type":"object"}`))
	tool.Function.Strict = &falseBool

	p, err := New(Config{
		APIKey:     "sk-test",
		BaseURL:    server.URL + "/v1",
		HTTPClient: server.Client(),
		MaxRetries: &zeroInt,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	res, err := p.Chat(context.Background(), &chat.Request{
		Model:    "custom-zero-model",
		Messages: []chat.Message{chat.User("")},
		Tools:    []chat.Tool{tool},
		Options: chat.Options{
			Temperature:      &zeroFloat,
			TopP:             &zeroFloat,
			MaxTokens:        &zeroInt,
			PresencePenalty:  &zeroFloat,
			FrequencyPenalty: &zeroFloat,
			User:             &emptyUser,
			OpenAI: jsonmap.JSONMap{
				"seed":                0,
				"logprobs":            false,
				"top_logprobs":        0,
				"parallel_tool_calls": false,
				"store":               false,
				"logit_bias":          map[string]any{"50256": 0},
				"response_format": map[string]any{
					"type": "json_schema",
					"json_schema": map[string]any{
						"name":   "out",
						"strict": false,
						"schema": map[string]any{"type": "object"},
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}

	rawMsg, ok := res.Raw.(json.RawMessage)
	if !ok || !strings.Contains(string(rawMsg), `"extra_field":"kept"`) {
		t.Fatalf("expected exact response body in Result.Raw json.RawMessage, got %T (%s)", res.Raw, rawMsg)
	}

	var wire map[string]any
	if err := json.Unmarshal(capturedBody, &wire); err != nil {
		t.Fatalf("unmarshal captured wire body: %v (%s)", err, capturedBody)
	}
	for _, key := range []string{"temperature", "top_p", "max_tokens", "presence_penalty", "frequency_penalty", "seed", "top_logprobs"} {
		v, exists := wire[key]
		if !exists || v != float64(0) {
			t.Errorf("wire[%q] = %#v (exists=%v), want 0", key, v, exists)
		}
	}
	for _, key := range []string{"logprobs", "parallel_tool_calls", "store"} {
		v, exists := wire[key]
		if !exists || v != false {
			t.Errorf("wire[%q] = %#v (exists=%v), want false", key, v, exists)
		}
	}
	if v, exists := wire["user"]; !exists || v != "" {
		t.Errorf("wire[user] = %#v (exists=%v), want empty string", v, exists)
	}
	bias, _ := wire["logit_bias"].(map[string]any)
	if v, exists := bias["50256"]; !exists || v != float64(0) {
		t.Errorf("wire[logit_bias][50256] = %#v (exists=%v), want 0", v, exists)
	}
	toolsWire, _ := wire["tools"].([]any)
	fnWire, _ := toolsWire[0].(map[string]any)["function"].(map[string]any)
	if v, exists := fnWire["strict"]; !exists || v != false {
		t.Errorf("tool.function.strict = %#v (exists=%v), want false", v, exists)
	}
	rfWire, _ := wire["response_format"].(map[string]any)
	jsWire, _ := rfWire["json_schema"].(map[string]any)
	if v, exists := jsWire["strict"]; !exists || v != false {
		t.Errorf("response_format.json_schema.strict = %#v (exists=%v), want false", v, exists)
	}
}

func TestChatHeaderOverrideAndBlockingInvalid2xxResponses(t *testing.T) {
	t.Run("caller Authorization header overrides APIKey", func(t *testing.T) {
		var gotAuth string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotAuth = r.Header.Get("Authorization")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"1","model":"gpt-4.1-mini","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"ok"}}]}`))
		}))
		defer server.Close()

		p, err := New(Config{
			APIKey:       "default-key",
			BaseURL:      server.URL + "/v1",
			DefaultModel: "gpt-4.1-mini",
			Headers:      map[string]string{"authorization": "Bearer custom-override"},
			HTTPClient:   server.Client(),
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.Chat(context.Background(), &chat.Request{Messages: []chat.Message{chat.User("hi")}}); err != nil {
			t.Fatal(err)
		}
		if gotAuth != "Bearer custom-override" {
			t.Fatalf("Authorization = %q, want %q", gotAuth, "Bearer custom-override")
		}
	})

	for _, tc := range []struct {
		name string
		body string
	}{
		{name: "empty 200 body", body: ""},
		{name: "non-JSON 200 body", body: "<html>ok</html>"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			zero := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()

			p, err := New(Config{
				APIKey:       "k",
				BaseURL:      server.URL + "/v1",
				DefaultModel: "gpt-4.1-mini",
				HTTPClient:   server.Client(),
				MaxRetries:   &zero,
			})
			if err != nil {
				t.Fatal(err)
			}
			_, err = p.Chat(context.Background(), &chat.Request{Messages: []chat.Message{chat.User("hi")}})
			if err == nil {
				t.Fatal("expected JSON decode error")
			}
		})
	}
}
