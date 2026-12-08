package openai

import (
	"testing"

	openai "github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
	"github.com/quailyquaily/uniai/chat"
)

func TestToOpenAIResponseHandlesNilResult(t *testing.T) {
	response := ToOpenAIResponse(nil, "model")
	if response.Model != "model" || len(response.Choices) != 1 {
		t.Fatalf("response = %+v", response)
	}
}

func TestToOpenAIResponseFinishReason(t *testing.T) {
	for _, tt := range []struct {
		name, reason, want string
		tool               bool
	}{
		{name: "legacy text", want: "stop"},
		{name: "legacy tool", want: "tool_calls", tool: true},
		{name: "normal stop", reason: "stop", want: "stop"},
		{name: "truncated text", reason: "length", want: "length"},
		{name: "truncated tool", reason: "length", want: "length", tool: true},
		{name: "tool use", reason: "tool_calls", want: "tool_calls", tool: true},
		{name: "refusal", reason: "content_filter", want: "content_filter"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			result := &chat.Result{Text: "{", FinishReason: tt.reason}
			if tt.tool {
				result.ToolCalls = []chat.ToolCall{{ID: "call_1", Function: chat.ToolCallFunction{Name: "lookup", Arguments: `{"n":`}}}
			}
			response := ToOpenAIResponse(result, "model")
			if len(response.Choices) != 1 || response.Choices[0].FinishReason != tt.want {
				t.Fatalf("choices=%+v want reason=%s", response.Choices, tt.want)
			}
		})
	}
}

func TestToChatOptions(t *testing.T) {
	req := openai.ChatCompletionNewParams{
		Model: openai.ChatModel("gpt-4.1-mini"),
		Messages: []openai.ChatCompletionMessageParamUnion{
			openai.UserMessage("hello"),
		},
		Temperature:      openai.Float(0.7),
		TopP:             openai.Float(0.9),
		MaxTokens:        openai.Int(123),
		Stop:             openai.ChatCompletionNewParamsStopUnion{OfStringArray: []string{"END"}},
		PresencePenalty:  openai.Float(0.1),
		FrequencyPenalty: openai.Float(0.2),
		User:             openai.String("u1"),
		Tools: []openai.ChatCompletionToolUnionParam{
			openai.ChatCompletionFunctionTool(shared.FunctionDefinitionParam{
				Name:        "get_weather",
				Description: openai.String("desc"),
				Parameters:  shared.FunctionParameters(map[string]any{"type": "object"}),
			}),
		},
		ToolChoice: openai.ToolChoiceOptionFunctionToolChoice(openai.ChatCompletionNamedToolChoiceFunctionParam{
			Name: "get_weather",
		}),
	}

	opts, err := ToChatOptions(req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	chatReq, err := chat.BuildRequest(opts...)
	if err != nil {
		t.Fatalf("unexpected build error: %v", err)
	}
	if chatReq.Model != "gpt-4.1-mini" {
		t.Fatalf("model mismatch")
	}
	if len(chatReq.Messages) != 1 || chatReq.Messages[0].Content != "hello" {
		t.Fatalf("messages mismatch")
	}
	if chatReq.Options.MaxTokens == nil || *chatReq.Options.MaxTokens != 123 {
		t.Fatalf("max tokens mismatch")
	}
	if chatReq.ToolChoice == nil || chatReq.ToolChoice.FunctionName != "get_weather" {
		t.Fatalf("tool choice mismatch")
	}
	if len(chatReq.Tools) != 1 {
		t.Fatalf("tools mismatch")
	}
}

func TestToChatOptionsMapsReasoningEffort(t *testing.T) {
	req := openai.ChatCompletionNewParams{
		Model:           openai.ChatModel("gpt-5.4"),
		Messages:        []openai.ChatCompletionMessageParamUnion{openai.UserMessage("hello")},
		ReasoningEffort: shared.ReasoningEffortHigh,
	}

	opts, err := ToChatOptions(req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	chatReq, err := chat.BuildRequest(opts...)
	if err != nil {
		t.Fatalf("unexpected build error: %v", err)
	}
	if chatReq.Options.ReasoningEffort == nil || *chatReq.Options.ReasoningEffort != chat.ReasoningEffortHigh {
		t.Fatalf("unexpected reasoning effort: %#v", chatReq.Options.ReasoningEffort)
	}
	if chatReq.Options.OpenAI.HasKey("reasoning_effort") {
		t.Fatalf("reasoning_effort must use the provider-neutral option: %#v", chatReq.Options.OpenAI)
	}
}

func TestToChatOptionsMapsPromptCacheOptions(t *testing.T) {
	req := openai.ChatCompletionNewParams{
		Model:                openai.ChatModel("gpt-5.6"),
		Messages:             []openai.ChatCompletionMessageParamUnion{openai.UserMessage("hello")},
		PromptCacheRetention: openai.ChatCompletionNewParamsPromptCacheRetention24h,
		PromptCacheOptions: openai.ChatCompletionNewParamsPromptCacheOptions{
			Mode: "explicit",
			Ttl:  "30m",
		},
	}

	opts, err := ToChatOptions(req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	chatReq, err := chat.BuildRequest(opts...)
	if err != nil {
		t.Fatalf("unexpected build error: %v", err)
	}
	if got := chatReq.Options.OpenAI.GetString("prompt_cache_retention"); got != "24h" {
		t.Fatalf("unexpected prompt_cache_retention: %q", got)
	}
	cacheOptions, ok := chatReq.Options.OpenAI["prompt_cache_options"].(map[string]any)
	if !ok {
		t.Fatalf("unexpected prompt_cache_options: %#v", chatReq.Options.OpenAI["prompt_cache_options"])
	}
	if cacheOptions["mode"] != "explicit" || cacheOptions["ttl"] != "30m" {
		t.Fatalf("unexpected prompt_cache_options: %#v", cacheOptions)
	}
}

func TestToChatOptionsWithUserImageParts(t *testing.T) {
	req := openai.ChatCompletionNewParams{
		Model: openai.ChatModel("gpt-5.2"),
		Messages: []openai.ChatCompletionMessageParamUnion{
			openai.UserMessage([]openai.ChatCompletionContentPartUnionParam{
				openai.TextContentPart("describe"),
				openai.ImageContentPart(openai.ChatCompletionContentPartImageImageURLParam{
					URL: "https://example.com/a.png",
				}),
			}),
		},
	}

	opts, err := ToChatOptions(req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	chatReq, err := chat.BuildRequest(opts...)
	if err != nil {
		t.Fatalf("unexpected build error: %v", err)
	}
	if len(chatReq.Messages) != 1 {
		t.Fatalf("expected one message, got %d", len(chatReq.Messages))
	}
	msg := chatReq.Messages[0]
	if len(msg.Parts) != 2 {
		t.Fatalf("expected 2 parts, got %d", len(msg.Parts))
	}
	if msg.Parts[0].Type != chat.PartTypeText || msg.Parts[0].Text != "describe" {
		t.Fatalf("unexpected first part: %#v", msg.Parts[0])
	}
	if msg.Parts[1].Type != chat.PartTypeImageURL || msg.Parts[1].URL != "https://example.com/a.png" {
		t.Fatalf("unexpected second part: %#v", msg.Parts[1])
	}
}

func TestToChatOptionsReadsThoughtSignatureFromExtraContent(t *testing.T) {
	call := openai.ChatCompletionMessageFunctionToolCallParam{
		ID: "call_1",
		Function: openai.ChatCompletionMessageFunctionToolCallFunctionParam{
			Name:      "read_file",
			Arguments: `{"path":"/tmp/a.txt"}`,
		},
	}
	call.SetExtraFields(map[string]any{
		"extra_content": map[string]any{
			"google": map[string]any{
				"thought_signature": "sig_from_caller",
			},
		},
	})
	req := openai.ChatCompletionNewParams{
		Model: openai.ChatModel("gemini-3-flash"),
		Messages: []openai.ChatCompletionMessageParamUnion{
			{
				OfAssistant: &openai.ChatCompletionAssistantMessageParam{
					ToolCalls: []openai.ChatCompletionMessageToolCallUnionParam{
						{OfFunction: &call},
					},
				},
			},
		},
	}

	opts, err := ToChatOptions(req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	chatReq, err := chat.BuildRequest(opts...)
	if err != nil {
		t.Fatalf("unexpected build error: %v", err)
	}
	if len(chatReq.Messages) != 1 || len(chatReq.Messages[0].ToolCalls) != 1 {
		t.Fatalf("expected one assistant tool call in chat request")
	}
	if got := chatReq.Messages[0].ToolCalls[0].ThoughtSignature; got != "sig_from_caller" {
		t.Fatalf("unexpected thought signature: %q", got)
	}
}

func TestToChatOptionsReadsAssistantReasoningContent(t *testing.T) {
	assistant := openai.ChatCompletionAssistantMessageParam{}
	assistant.SetExtraFields(map[string]any{
		"reasoning_content": "real reasoning",
		"encrypted_content": "opaque/encrypted==",
	})
	req := openai.ChatCompletionNewParams{
		Model: openai.ChatModel("custom-thinking-model"),
		Messages: []openai.ChatCompletionMessageParamUnion{
			{OfAssistant: &assistant},
		},
	}

	opts, err := ToChatOptions(req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	chatReq, err := chat.BuildRequest(opts...)
	if err != nil {
		t.Fatalf("unexpected build error: %v", err)
	}
	if len(chatReq.Messages) != 1 {
		t.Fatalf("expected one message, got %d", len(chatReq.Messages))
	}
	if chatReq.Messages[0].ReasoningContent != "real reasoning" {
		t.Fatalf("unexpected reasoning_content: %q", chatReq.Messages[0].ReasoningContent)
	}
	if chatReq.Messages[0].EncryptedContent != "opaque/encrypted==" {
		t.Fatalf("unexpected encrypted_content: %q", chatReq.Messages[0].EncryptedContent)
	}
}
