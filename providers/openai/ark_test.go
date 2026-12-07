package openai

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/lyricat/goutils/structs"
	openai "github.com/openai/openai-go/v3"
	"github.com/quailyquaily/uniai/chat"
)

// Ark (Volcengine / BytePlus) is not api.openai.com, so these tests build
// parameters the way the ark provider does.
func buildArkParams(t *testing.T, req *chat.Request) string {
	t.Helper()
	params, err := buildParamsForBase(req, "", false)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestArkSeedThinkingModelsDisableThinking(t *testing.T) {
	for _, model := range []string{
		"doubao-seed-2-1-pro-260915", "doubao-seed-2-1-lite-260915", "doubao-seed-2-1-turbo-260628",
		"doubao-seed-2-1-pro-260628", "doubao-seed-2-0-pro-260215", "doubao-seed-2-0-lite-260428",
		"doubao-seed-2-0-mini-260428", "doubao-seed-character-260628", "doubao-seed-translation-250915",
		"Doubao-Seed-2.1-Pro-260915",
	} {
		for _, raw := range []bool{false, true} {
			effort := chat.ReasoningEffortNone
			req := &chat.Request{Model: model, Messages: []chat.Message{chat.User("hello")}}
			if raw {
				req.Options.OpenAI = structs.JSONMap{"reasoning_effort": "none"}
			} else {
				req.Options.ReasoningEffort = &effort
			}
			data := buildArkParams(t, req)
			if !strings.Contains(data, `"thinking":{"type":"disabled"}`) || strings.Contains(data, `"reasoning_effort"`) {
				t.Errorf("%s raw=%v: wrong thinking toggle: %s", model, raw, data)
			}
		}
	}
}

func TestArkSeedThinkingToggleOnlyForConfirmedModelsAndNone(t *testing.T) {
	none, high := chat.ReasoningEffortNone, chat.ReasoningEffortHigh
	for _, tt := range []struct {
		name, model string
		effort      *chat.ReasoningEffort
		wantEffort  string
	}{
		// doubao-seed-character-251128 has no deep thinking.
		{"non-thinking model", "doubao-seed-character-251128", &none, `"reasoning_effort":"none"`},
		// Endpoint IDs do not identify the model, so nothing is added.
		{"endpoint id", "ep-20261207123456-abcde", &none, `"reasoning_effort":"none"`},
		{"real effort", "doubao-seed-2-1-pro-260915", &high, `"reasoning_effort":"high"`},
		{"default effort", "doubao-seed-2-1-pro-260915", nil, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			req := &chat.Request{Model: tt.model, Messages: []chat.Message{chat.User("hello")}, Options: chat.Options{ReasoningEffort: tt.effort}}
			data := buildArkParams(t, req)
			if strings.Contains(data, `"thinking"`) {
				t.Errorf("unexpected thinking field: %s", data)
			}
			if tt.wantEffort == "" && strings.Contains(data, `"reasoning_effort"`) {
				t.Errorf("unexpected reasoning_effort: %s", data)
			}
			if tt.wantEffort != "" && !strings.Contains(data, tt.wantEffort) {
				t.Errorf("missing %s: %s", tt.wantEffort, data)
			}
		})
	}
}

func TestArkSeedUsesMaxTokens(t *testing.T) {
	maxTokens := 4096
	data := buildArkParams(t, &chat.Request{Model: "doubao-seed-2-1-pro-260915", Messages: []chat.Message{chat.User("hello")}, Options: chat.Options{MaxTokens: &maxTokens}})
	if !strings.Contains(data, `"max_tokens":4096`) || strings.Contains(data, `"max_completion_tokens"`) {
		t.Fatalf("expected max_tokens: %s", data)
	}
}

// An Ark-shaped tool-call turn: the assistant returns reasoning_content with a
// tool call, and the caller replays the turn with the tool result.
func TestArkToolCallTurnRoundTripsReasoningContent(t *testing.T) {
	var resp openai.ChatCompletion
	if err := json.Unmarshal([]byte(`{
		"id": "0217650000000000000000000000000000000000000000",
		"object": "chat.completion",
		"created": 1765000000,
		"model": "doubao-seed-2-1-pro-260915",
		"service_tier": "default",
		"choices": [{
			"index": 0,
			"finish_reason": "tool_calls",
			"logprobs": null,
			"message": {
				"role": "assistant",
				"content": "",
				"reasoning_content": "The user wants the weather, so call get_weather.",
				"tool_calls": [{
					"id": "call_ark_1",
					"type": "function",
					"function": {"name": "get_weather", "arguments": "{\"city\":\"Beijing\"}"}
				}]
			}
		}],
		"usage": {
			"prompt_tokens": 120,
			"completion_tokens": 30,
			"total_tokens": 150,
			"prompt_tokens_details": {"cached_tokens": 0},
			"completion_tokens_details": {"reasoning_tokens": 18}
		}
	}`), &resp); err != nil {
		t.Fatal(err)
	}
	result := toResult(&resp)
	if len(result.Messages) != 1 || result.Messages[0].ReasoningContent != "The user wants the weather, so call get_weather." {
		t.Fatalf("reasoning_content not parsed: %#v", result.Messages)
	}
	if len(result.ToolCalls) != 1 || result.ToolCalls[0].ID != "call_ark_1" {
		t.Fatalf("tool call not parsed: %#v", result.ToolCalls)
	}

	high := chat.ReasoningEffortHigh
	messages := append([]chat.Message{chat.User("Weather in Beijing?")}, result.Messages...)
	messages = append(messages, chat.Message{Role: chat.RoleTool, ToolCallID: "call_ark_1", Content: `{"temp_c":3}`})
	data := buildArkParams(t, &chat.Request{
		Model:    "doubao-seed-2-1-pro-260915",
		Messages: messages,
		Tools:    []chat.Tool{chat.FunctionTool("get_weather", "", nil)},
		Options:  chat.Options{ReasoningEffort: &high},
	})
	for _, field := range []string{
		`"reasoning_content":"The user wants the weather, so call get_weather."`,
		`"id":"call_ark_1"`,
		`"tool_call_id":"call_ark_1"`,
		`"reasoning_effort":"high"`,
	} {
		if !strings.Contains(data, field) {
			t.Errorf("missing %s in %s", field, data)
		}
	}
	if strings.Contains(data, `"thinking"`) {
		t.Errorf("unexpected thinking field: %s", data)
	}
}

func TestArkCachedTokenUsage(t *testing.T) {
	var resp openai.ChatCompletion
	if err := json.Unmarshal([]byte(`{
		"model": "doubao-seed-2-1-lite-260915",
		"choices": [{"index": 0, "finish_reason": "stop", "message": {"role": "assistant", "content": "ok"}}],
		"usage": {
			"prompt_tokens": 2048,
			"completion_tokens": 64,
			"total_tokens": 2112,
			"prompt_tokens_details": {"cached_tokens": 1536},
			"completion_tokens_details": {"reasoning_tokens": 40}
		}
	}`), &resp); err != nil {
		t.Fatal(err)
	}
	usage := toResult(&resp).Usage
	if usage.InputTokens != 2048 || usage.OutputTokens != 64 || usage.TotalTokens != 2112 {
		t.Fatalf("unexpected usage: %#v", usage)
	}
	if usage.Cache.CachedInputTokens != 1536 || usage.Cache.CacheCreationInputTokens != 0 {
		t.Fatalf("unexpected cache usage: %#v", usage.Cache)
	}
}

func TestArkRejectsExplicitCacheControl(t *testing.T) {
	req := &chat.Request{
		Model:    "doubao-seed-2-1-pro-260915",
		Messages: []chat.Message{chat.UserParts(chat.WithPartCacheControl(chat.TextPart("hello"), chat.CacheTTL5m()))},
	}
	if _, err := buildParamsForBase(req, "", false); err == nil || !strings.Contains(err.Error(), "explicit cache control") {
		t.Fatalf("expected explicit cache control error, got %v", err)
	}
}
