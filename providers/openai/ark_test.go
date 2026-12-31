package openai

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/quailyquaily/uniai/chat"
	"github.com/quailyquaily/uniai/internal/oaicompat"
	"github.com/quailyquaily/uniai/jsonmap"
)

// Ark (Volcengine / BytePlus) is not api.openai.com, so these tests build
// parameters the way the ark provider does.
func buildArkParams(t *testing.T, req *chat.Request) string {
	t.Helper()
	params, err := buildChatParams(req, "", chatRoute{ark: true})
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
		// Volcengine Ark.
		"doubao-seed-evolving", "doubao-seed-2-2-turbo-261215", "doubao-seed-2-1-pro-260915", "doubao-seed-2-1-lite-260915",
		"doubao-seed-2-1-turbo-260628", "doubao-seed-2-1-pro-260628", "doubao-seed-2-0-pro-260215",
		"doubao-seed-2-0-lite-260428", "doubao-seed-2-0-mini-260428", "doubao-seed-character-260628",
		"Doubao-Seed-2.1-Pro-260915",
		// BytePlus ModelArk regional IDs.
		"dola-seed-2-1-turbo-260628", "seed-2-0-pro-260328", "seed-2-0-lite-260428",
		"seed-2-0-mini-260428", "seed-2-0-code-preview-260328",
	} {
		for _, raw := range []bool{false, true} {
			effort := chat.ReasoningEffortNone
			req := &chat.Request{Model: model, Messages: []chat.Message{chat.User("hello")}}
			if raw {
				req.Options.OpenAI = jsonmap.JSONMap{"reasoning_effort": "none"}
			} else {
				req.Options.ReasoningEffort = &effort
			}
			data := buildArkParams(t, req)
			if !strings.Contains(data, `"thinking":{"type":"disabled"}`) || strings.Contains(data, `"reasoning_effort"`) {
				t.Errorf("%s raw=%v: wrong thinking toggle: %s", model, raw, data)
			}
			// The caller's model ID is forwarded unchanged.
			if !strings.Contains(data, `"model":"`+model+`"`) {
				t.Errorf("%s raw=%v: model ID not forwarded: %s", model, raw, data)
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
		// Neither model has deep thinking on the Volcengine model list.
		{"non-thinking character model", "doubao-seed-character-251128", &none, `"reasoning_effort":"none"`},
		{"non-thinking translation model", "doubao-seed-translation-250915", &none, `"reasoning_effort":"none"`},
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
	var resp oaicompat.ChatCompletion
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
	var resp oaicompat.ChatCompletion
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
	if _, err := buildChatParams(req, "", chatRoute{ark: true}); err == nil || !strings.Contains(err.Error(), "explicit cache control") {
		t.Fatalf("expected explicit cache control error, got %v", err)
	}
}

// With a thinking summary, Ark returns reasoning_content (the summary) and
// encrypted_content (the encrypted thinking). Both must be replayed unchanged
// on the assistant tool-call turn; encrypted_content takes priority upstream.
const arkEncryptedThinking = "gAAAAB+enc/opaque==\u003cdo-not-touch\u003e"

func assertArkEncryptedReplay(t *testing.T, result *chat.Result) {
	t.Helper()
	if len(result.Messages) != 1 {
		t.Fatalf("expected one assistant message, got %#v", result.Messages)
	}
	msg := result.Messages[0]
	if msg.ReasoningContent != "Summary: call get_weather." || msg.EncryptedContent != "gAAAAB+enc/opaque==<do-not-touch>" {
		t.Fatalf("replay fields not preserved: %#v", msg)
	}
	if len(msg.ToolCalls) != 1 || msg.ToolCalls[0].ID != "call_ark_1" {
		t.Fatalf("tool call not preserved: %#v", msg.ToolCalls)
	}

	messages := append([]chat.Message{chat.User("Weather in Beijing?")}, chat.AssistantReplayMessages(result)...)
	messages = append(messages, chat.ToolResult("call_ark_1", `{"temp_c":3}`))
	params, err := buildChatParams(&chat.Request{
		Model:    "seed-2-0-lite-260428",
		Messages: messages,
		Tools:    []chat.Tool{chat.FunctionTool("get_weather", "", nil)},
	}, "", chatRoute{ark: true})
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Messages []map[string]any `json:"messages"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Messages) != 3 {
		t.Fatalf("unexpected messages: %s", data)
	}
	assistant := payload.Messages[1]
	if assistant["role"] != "assistant" || assistant["encrypted_content"] != "gAAAAB+enc/opaque==<do-not-touch>" ||
		assistant["reasoning_content"] != "Summary: call get_weather." || assistant["tool_calls"] == nil {
		t.Fatalf("assistant turn not replayed verbatim: %#v", assistant)
	}
	if payload.Messages[2]["tool_call_id"] != "call_ark_1" {
		t.Fatalf("tool result not linked: %#v", payload.Messages[2])
	}
}

func TestArkToolCallTurnRoundTripsEncryptedContent(t *testing.T) {
	var resp oaicompat.ChatCompletion
	if err := json.Unmarshal([]byte(`{
		"id": "021",
		"object": "chat.completion",
		"created": 1765000000,
		"model": "seed-2-0-lite-260428",
		"choices": [{
			"index": 0,
			"finish_reason": "tool_calls",
			"message": {
				"role": "assistant",
				"content": "",
				"reasoning_content": "Summary: call get_weather.",
				"encrypted_content": "`+arkEncryptedThinking+`",
				"tool_calls": [{"id": "call_ark_1", "type": "function", "function": {"name": "get_weather", "arguments": "{\"city\":\"Beijing\"}"}}]
			}
		}]
	}`), &resp); err != nil {
		t.Fatal(err)
	}
	assertArkEncryptedReplay(t, toResult(&resp))
}

// Encrypted-only messages (no content, tool calls, or summary) are kept too.
func TestArkEncryptedContentOnlyMessageIsKept(t *testing.T) {
	var resp oaicompat.ChatCompletion
	if err := json.Unmarshal([]byte(`{"model":"seed-2-0-lite-260428","choices":[{"index":0,"finish_reason":"stop",
		"message":{"role":"assistant","content":"","encrypted_content":"opaque"}}]}`), &resp); err != nil {
		t.Fatal(err)
	}
	result := toResult(&resp)
	if len(result.Messages) != 1 || result.Messages[0].EncryptedContent != "opaque" {
		t.Fatalf("encrypted-only message dropped: %#v", result.Messages)
	}
}

func TestArkStreamToolCallTurnRoundTripsEncryptedContent(t *testing.T) {
	chunks := []string{
		`{"id":"021","object":"chat.completion.chunk","created":0,"model":"seed-2-0-lite-260428","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"Summary: "},"finish_reason":null}]}`,
		`{"id":"021","object":"chat.completion.chunk","created":0,"model":"seed-2-0-lite-260428","choices":[{"index":0,"delta":{"reasoning_content":"call get_weather."},"finish_reason":null}]}`,
		// Each encrypted_content value is a complete ciphertext, so the later
		// full value replaces the earlier one; only the second is replayed.
		`{"id":"021","object":"chat.completion.chunk","created":0,"model":"seed-2-0-lite-260428","choices":[{"index":0,"delta":{"encrypted_content":"gAAAAB+stale/first=="},"finish_reason":null}]}`,
		`{"id":"021","object":"chat.completion.chunk","created":0,"model":"seed-2-0-lite-260428","choices":[{"index":0,"delta":{"encrypted_content":"` + arkEncryptedThinking + `"},"finish_reason":null}]}`,
		`{"id":"021","object":"chat.completion.chunk","created":0,"model":"seed-2-0-lite-260428","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_ark_1","type":"function","function":{"name":"get_weather","arguments":"{\"city\":"}}]},"finish_reason":null}]}`,
		`{"id":"021","object":"chat.completion.chunk","created":0,"model":"seed-2-0-lite-260428","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"Beijing\"}"}}]},"finish_reason":"tool_calls"}]}`,
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, chunk := range chunks {
			fmt.Fprintf(w, "data: %s\n\n", chunk)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	p, err := New(Config{APIKey: "ark-key", BaseURL: server.URL + "/api/v3", Ark: true})
	if err != nil {
		t.Fatal(err)
	}
	var events int
	result, err := p.Chat(context.Background(), &chat.Request{
		Model:    "seed-2-0-lite-260428",
		Messages: []chat.Message{chat.User("Weather in Beijing?")},
		Tools:    []chat.Tool{chat.FunctionTool("get_weather", "", nil)},
		Options: chat.Options{OnStream: func(ev chat.StreamEvent) error {
			if strings.Contains(ev.Delta, "gAAAAB") || (ev.ReasoningDelta != nil && strings.Contains(ev.ReasoningDelta.Delta, "gAAAAB")) {
				t.Errorf("encrypted content leaked into a display delta: %#v", ev)
			}
			events++
			return nil
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if events == 0 {
		t.Fatal("stream callback not invoked")
	}
	if result.ToolCalls[0].Function.Arguments != `{"city":"Beijing"}` {
		t.Fatalf("tool call arguments: %#v", result.ToolCalls)
	}
	assertArkEncryptedReplay(t, result)
}

// Seed 2.0+ models do not support frequency_penalty or presence_penalty, and
// deep-thinking models do not support logprobs, top_logprobs, or logit_bias.
// Public and raw options are merged first, then the fields are removed from
// the final body; other models keep them, and the caller's options are not
// modified.
func TestArkSeedDropsUnsupportedSamplingFields(t *testing.T) {
	penalties := []string{`"frequency_penalty"`, `"presence_penalty"`}
	logprobs := []string{`"logprobs"`, `"top_logprobs"`, `"logit_bias"`}
	for _, tt := range []struct {
		model                     string
		dropPenalties, dropLogits bool
	}{
		{"seed-2-0-lite-260428", true, true},
		{"seed-2-0-code-preview-260328", true, true},
		{"dola-seed-2-1-turbo-260628", true, true},
		{"doubao-seed-2-2-turbo-261215", true, true},
		{"doubao-seed-2-1-pro-260915", true, true},
		{"Doubao-Seed-2.0-Lite-260428", true, true},
		// Deep thinking, but not named in the Seed 2.0+ penalty rule.
		{"doubao-seed-character-260628", false, true},
		{"doubao-seed-evolving", false, true},
		// Neither rule applies.
		{"doubao-seed-character-251128", false, false},
		{"ep-20261207123456-abcde", false, false},
	} {
		for _, effort := range []chat.ReasoningEffort{"", chat.ReasoningEffortNone} {
			t.Run(tt.model+"/"+string(effort), func(t *testing.T) {
				frequency, presence := 0.5, 0.25
				req := &chat.Request{
					Model:    tt.model,
					Messages: []chat.Message{chat.User("hello")},
					Options: chat.Options{
						FrequencyPenalty: &frequency,
						PresencePenalty:  &presence,
						OpenAI: jsonmap.JSONMap{
							"logprobs":     true,
							"top_logprobs": 3,
							"logit_bias":   map[string]any{"50256": -100},
						},
					},
				}
				if effort != "" {
					req.Options.ReasoningEffort = &effort
				}
				data := buildArkParams(t, req)
				for _, field := range penalties {
					if strings.Contains(data, field) == tt.dropPenalties {
						t.Errorf("%s present=%v, want drop=%v: %s", field, !tt.dropPenalties, tt.dropPenalties, data)
					}
				}
				for _, field := range logprobs {
					if strings.Contains(data, field) == tt.dropLogits {
						t.Errorf("%s present=%v, want drop=%v: %s", field, !tt.dropLogits, tt.dropLogits, data)
					}
				}
				if *req.Options.FrequencyPenalty != 0.5 || *req.Options.PresencePenalty != 0.25 || req.Options.OpenAI["logprobs"] != true || req.Options.OpenAI["logit_bias"] == nil {
					t.Errorf("caller options modified: %#v", req.Options)
				}
			})
		}
	}
}

// The Seed rules belong to the Ark route. An OpenAI-compatible gateway that
// serves the same model ID gets the fields as the caller set them.
func TestArkSeedRulesOnlyOnArkRoute(t *testing.T) {
	none := chat.ReasoningEffortNone
	frequency := 0.5
	req := &chat.Request{
		Model:    "seed-2-0-lite-260428",
		Messages: []chat.Message{chat.User("hello")},
		Options: chat.Options{
			ReasoningEffort:  &none,
			FrequencyPenalty: &frequency,
			Stop:             []string{"END"},
			OpenAI:           jsonmap.JSONMap{"logprobs": true, "prompt_cache_options": map[string]any{"mode": "explicit", "ttl": "30m"}},
		},
	}
	for _, officialAPI := range []bool{false, true} {
		params, err := buildChatParams(req, "", chatRoute{officialAPI: officialAPI})
		if err != nil {
			t.Fatalf("officialAPI=%v: %v", officialAPI, err)
		}
		data, err := json.Marshal(params)
		if err != nil {
			t.Fatal(err)
		}
		for _, field := range []string{`"reasoning_effort":"none"`, `"frequency_penalty":0.5`, `"logprobs":true`, `"stop":["END"]`} {
			if !strings.Contains(string(data), field) {
				t.Errorf("officialAPI=%v: missing %s: %s", officialAPI, field, data)
			}
		}
		if strings.Contains(string(data), `"thinking"`) {
			t.Errorf("officialAPI=%v: unexpected thinking field: %s", officialAPI, data)
		}
	}
}

// Ark accepts stop on deep-thinking models only with thinking disabled.
func TestArkSeedStopRequiresThinkingDisabled(t *testing.T) {
	none, high, minimal := chat.ReasoningEffortNone, chat.ReasoningEffortHigh, chat.ReasoningEffortMinimal
	for _, tt := range []struct {
		name, model string
		effort      *chat.ReasoningEffort
		rawEffort   string
		wantErr     bool
	}{
		{"default thinking", "seed-2-0-lite-260428", nil, "", true},
		{"high effort", "doubao-seed-2-1-pro-260915", &high, "", true},
		{"raw high effort", "seed-2-0-lite-260428", nil, "high", true},
		{"thinking disabled", "seed-2-0-lite-260428", &none, "", false},
		{"raw thinking disabled", "seed-2-0-lite-260428", nil, "none", false},
		// Raw options override public ones, so raw high re-enables thinking.
		{"raw high over public none", "seed-2-0-lite-260428", &none, "high", true},
		// Ark turns thinking off for minimal on these models.
		{"minimal effort", "seed-2-0-lite-260428", &minimal, "", false},
		{"minimal effort on seed 2.2", "doubao-seed-2-2-turbo-261215", &minimal, "", false},
		{"minimal effort on seed 2.1", "doubao-seed-2-1-pro-260915", &minimal, "", false},
		{"raw minimal effort", "seed-2-0-lite-260428", nil, "minimal", false},
		{"raw minimal over public high", "seed-2-0-lite-260428", &high, "minimal", false},
		{"raw low over public minimal", "seed-2-0-lite-260428", &minimal, "low", true},
		{"non-thinking model", "doubao-seed-character-251128", nil, "", false},
		{"endpoint id", "ep-20261207123456-abcde", nil, "", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			req := &chat.Request{Model: tt.model, Messages: []chat.Message{chat.User("hello")}, Options: chat.Options{ReasoningEffort: tt.effort, Stop: []string{"END"}}}
			if tt.rawEffort != "" {
				req.Options.OpenAI = jsonmap.JSONMap{"reasoning_effort": tt.rawEffort}
			}
			params, err := buildChatParams(req, "", chatRoute{ark: true})
			if tt.wantErr {
				if err == nil || !strings.Contains(err.Error(), "stop only with thinking disabled") {
					t.Fatalf("expected stop/thinking error, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			data, _ := json.Marshal(params)
			if !strings.Contains(string(data), `"stop":["END"]`) {
				t.Fatalf("stop not sent: %s", data)
			}
			if effort := string(params.ReasoningEffort); effort == "minimal" && strings.Contains(string(data), `"thinking"`) {
				t.Fatalf("minimal must be sent as reasoning_effort, not a thinking field: %s", data)
			}
		})
	}
}

// Ark has no prompt_cache_options, in any mode.
func TestArkRejectsPromptCacheOptions(t *testing.T) {
	for _, mode := range []string{"explicit", "implicit"} {
		req := &chat.Request{
			Model:    "seed-2-0-lite-260428",
			Messages: []chat.Message{chat.User("hello")},
			Options:  chat.Options{OpenAI: jsonmap.JSONMap{"prompt_cache_options": map[string]any{"mode": mode, "ttl": "30m"}}},
		}
		if _, err := buildChatParams(req, "", chatRoute{ark: true}); err == nil || !strings.Contains(err.Error(), "prompt_cache_options") {
			t.Fatalf("%s: expected prompt_cache_options error, got %v", mode, err)
		}
	}
}

// WithMaxCompletionTokens keeps OpenAI's answer-plus-reasoning meaning on Ark
// by sending max_completion_tokens alone. Other routes send the model's usual
// field, as WithMaxTokens does.
func TestArkMaxCompletionTokens(t *testing.T) {
	for _, tt := range []struct {
		name          string
		route         chatRoute
		model         string
		opts          []chat.Option
		want, without string
	}{
		{"ark completion tokens", chatRoute{ark: true}, "seed-2-0-lite-260428", []chat.Option{chat.WithMaxCompletionTokens(100)}, "max_completion_tokens", "max_tokens"},
		{"ark endpoint id", chatRoute{ark: true}, "ep-20261207123456-abcde", []chat.Option{chat.WithMaxCompletionTokens(100)}, "max_completion_tokens", "max_tokens"},
		{"ark max tokens", chatRoute{ark: true}, "seed-2-0-lite-260428", []chat.Option{chat.WithMaxTokens(100)}, "max_tokens", "max_completion_tokens"},
		{"ark last option wins", chatRoute{ark: true}, "seed-2-0-lite-260428", []chat.Option{chat.WithMaxCompletionTokens(50), chat.WithMaxTokens(100)}, "max_tokens", "max_completion_tokens"},
		{"gateway keeps max_tokens", chatRoute{}, "seed-2-0-lite-260428", []chat.Option{chat.WithMaxCompletionTokens(100)}, "max_tokens", "max_completion_tokens"},
		{"openai gpt", chatRoute{officialAPI: true}, "gpt-4.1", []chat.Option{chat.WithMaxCompletionTokens(100)}, "max_completion_tokens", "max_tokens"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			req, err := chat.BuildRequest(append([]chat.Option{chat.WithModel(tt.model), chat.WithMessages(chat.User("hi"))}, tt.opts...)...)
			if err != nil {
				t.Fatal(err)
			}
			params, err := buildChatParams(req, "", tt.route)
			if err != nil {
				t.Fatal(err)
			}
			data, _ := json.Marshal(params)
			var body map[string]any
			_ = json.Unmarshal(data, &body)
			if body[tt.want] != float64(100) {
				t.Fatalf("%s = %v: %s", tt.want, body[tt.want], data)
			}
			if _, ok := body[tt.without]; ok {
				t.Fatalf("%s also sent: %s", tt.without, data)
			}
		})
	}
}
