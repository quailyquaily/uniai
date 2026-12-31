package oaicompat

import (
	"bytes"
	"encoding/json"
)

// String returns a pointer to v.
func String(v string) *string { return &v }

// Bool returns a pointer to v.
func Bool(v bool) *bool { return &v }

// Int64 returns a pointer to v.
func Int64(v int64) *int64 { return &v }

// Float64 returns a pointer to v.
func Float64(v float64) *float64 { return &v }

// ChatParams holds the wire-level JSON request payload for an OpenAI-compatible
// Chat Completions POST /chat/completions call. Pointer fields preserve
// explicit zero (0, 0.0, "") and false values while omitting unset fields.
type ChatParams struct {
	Model                string               `json:"model"`
	Messages             []MessageParam       `json:"messages"`
	Temperature          *float64             `json:"temperature,omitempty"`
	TopP                 *float64             `json:"top_p,omitempty"`
	N                    *int64               `json:"n,omitempty"`
	MaxTokens            *int64               `json:"max_tokens,omitempty"`
	MaxCompletionTokens  *int64               `json:"max_completion_tokens,omitempty"`
	Stop                 []string             `json:"stop,omitempty"`
	PresencePenalty      *float64             `json:"presence_penalty,omitempty"`
	FrequencyPenalty     *float64             `json:"frequency_penalty,omitempty"`
	LogitBias            map[string]int64     `json:"logit_bias,omitempty"`
	Logprobs             *bool                `json:"logprobs,omitempty"`
	TopLogprobs          *int64               `json:"top_logprobs,omitempty"`
	User                 *string              `json:"user,omitempty"`
	Seed                 *int64               `json:"seed,omitempty"`
	Tools                []ToolParam          `json:"tools,omitempty"`
	ToolChoice           *ToolChoiceParam     `json:"tool_choice,omitempty"`
	ParallelToolCalls    *bool                `json:"parallel_tool_calls,omitempty"`
	ResponseFormat       *ResponseFormatParam `json:"response_format,omitempty"`
	Store                *bool                `json:"store,omitempty"`
	Metadata             map[string]string    `json:"metadata,omitempty"`
	ReasoningEffort      string               `json:"reasoning_effort,omitempty"`
	Modalities           []string             `json:"modalities,omitempty"`
	ServiceTier          string               `json:"service_tier,omitempty"`
	Verbosity            string               `json:"verbosity,omitempty"`
	SafetyIdentifier     *string              `json:"safety_identifier,omitempty"`
	PromptCacheKey       *string              `json:"prompt_cache_key,omitempty"`
	PromptCacheRetention string               `json:"prompt_cache_retention,omitempty"`
	PromptCacheOptions   *PromptCacheOptions  `json:"prompt_cache_options,omitempty"`
	Thinking             *ThinkingParam       `json:"thinking,omitempty"`
	Stream               *bool                `json:"stream,omitempty"`
	StreamOptions        *StreamOptionsParam  `json:"stream_options,omitempty"`
}

// ThinkingParam toggles provider-specific thinking mode (such as DeepSeek and
// Volcengine Ark Seed thinking.type = "disabled").
type ThinkingParam struct {
	Type string `json:"type"`
}

// StreamOptionsParam configures streaming options on Chat Completions requests.
type StreamOptionsParam struct {
	IncludeUsage       *bool `json:"include_usage,omitempty"`
	IncludeObfuscation *bool `json:"include_obfuscation,omitempty"`
}

// MessageParam represents a single message in a Chat Completions request.
type MessageParam struct {
	Role             string          `json:"role"`
	Content          *MessageContent `json:"content,omitempty"`
	Name             string          `json:"name,omitempty"`
	ToolCalls        []ToolCallParam `json:"tool_calls,omitempty"`
	ToolCallID       string          `json:"tool_call_id,omitempty"`
	ReasoningContent string          `json:"reasoning_content,omitempty"`
	EncryptedContent string          `json:"encrypted_content,omitempty"`
}

// MessageContent encodes either a JSON string or an array of content parts.
type MessageContent struct {
	Text  *string
	Parts []ContentPartParam
}

// StringContent returns a MessageContent marshaling as a JSON string.
func StringContent(s string) *MessageContent {
	return &MessageContent{Text: &s}
}

// PartsContent returns a MessageContent marshaling as a JSON array of parts.
func PartsContent(parts []ContentPartParam) *MessageContent {
	cp := make([]ContentPartParam, len(parts))
	copy(cp, parts)
	return &MessageContent{Parts: cp}
}

// MarshalJSON encodes MessageContent as either a string or a content-part array.
func (c MessageContent) MarshalJSON() ([]byte, error) {
	if c.Parts != nil {
		return json.Marshal(c.Parts)
	}
	if c.Text != nil {
		return json.Marshal(*c.Text)
	}
	return []byte(`""`), nil
}

// ContentPartParam represents a text or image_url content part in a message.
type ContentPartParam struct {
	Text                  *string                     `json:"text,omitempty"`
	ImageURL              *ImageURLParam              `json:"image_url,omitempty"`
	PromptCacheBreakpoint *PromptCacheBreakpointParam `json:"prompt_cache_breakpoint,omitempty"`
	Type                  string                      `json:"type"`
}

// ImageURLParam holds the URL or data URI for an image_url content part.
type ImageURLParam struct {
	URL string `json:"url"`
}

// PromptCacheBreakpointParam marks an explicit OpenAI prompt cache breakpoint.
type PromptCacheBreakpointParam struct {
	Mode string `json:"mode"`
}

// NewExplicitPromptCacheBreakpoint returns a breakpoint with mode="explicit".
func NewExplicitPromptCacheBreakpoint() *PromptCacheBreakpointParam {
	return &PromptCacheBreakpointParam{Mode: "explicit"}
}

// ToolParam represents a function tool definition in a Chat Completions request.
type ToolParam struct {
	Type     string                  `json:"type"`
	Function FunctionDefinitionParam `json:"function"`
}

// FunctionDefinitionParam describes a callable function tool.
type FunctionDefinitionParam struct {
	Name        string         `json:"name"`
	Description *string        `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters,omitzero"`
	Strict      *bool          `json:"strict,omitempty"`
}

// ToolChoiceParam represents tool_choice as either a mode string ("auto",
// "none", "required") or a named function tool choice object.
type ToolChoiceParam struct {
	Mode         string
	FunctionName string
}

// IsAuto reports whether c selects automatic tool choice.
func (c *ToolChoiceParam) IsAuto() bool {
	return c != nil && (c.Mode == "" || c.Mode == "auto")
}

// MarshalJSON encodes ToolChoiceParam in the OpenAI Chat Completions wire shape.
func (c ToolChoiceParam) MarshalJSON() ([]byte, error) {
	switch c.Mode {
	case "none":
		return []byte(`"none"`), nil
	case "required":
		return []byte(`"required"`), nil
	case "function":
		return json.Marshal(struct {
			Type     string `json:"type"`
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
		}{
			Type: "function",
			Function: struct {
				Name string `json:"name"`
			}{Name: c.FunctionName},
		})
	default:
		return []byte(`"auto"`), nil
	}
}

// ToolCallParam represents an assistant tool call replayed in request history.
type ToolCallParam struct {
	ID           string                `json:"id"`
	Type         string                `json:"type"`
	Function     ToolCallFunctionParam `json:"function"`
	ExtraContent *ToolCallExtraContent `json:"extra_content,omitempty"`
}

// ToolCallFunctionParam holds a tool call's function name and JSON arguments.
type ToolCallFunctionParam struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// ToolCallExtraContent carries vendor-specific tool-call metadata (such as
// Google Gemini thought signatures on OpenAI-compatible endpoints).
type ToolCallExtraContent struct {
	Google *GoogleExtraContent `json:"google,omitempty"`
}

// GoogleExtraContent carries Gemini thought_signature metadata.
type GoogleExtraContent struct {
	ThoughtSignature string `json:"thought_signature,omitempty"`
}

// ResponseFormatParam represents response_format ("text", "json_object", or "json_schema").
type ResponseFormatParam struct {
	Type       string                         `json:"type"`
	JSONSchema *ResponseFormatJSONSchemaParam `json:"json_schema,omitempty"`
}

// ResponseFormatJSONSchemaParam holds structured output schema settings.
type ResponseFormatJSONSchemaParam struct {
	Name        string  `json:"name"`
	Description *string `json:"description,omitempty"`
	Schema      any     `json:"schema,omitempty"`
	Strict      *bool   `json:"strict,omitempty"`
}

// ChatCompletion represents a non-streaming Chat Completions response payload.
type ChatCompletion struct {
	ID          string                 `json:"id,omitempty"`
	Object      string                 `json:"object,omitempty"`
	Created     int64                  `json:"created,omitempty"`
	Model       string                 `json:"model,omitempty"`
	ServiceTier string                 `json:"service_tier,omitempty"`
	Choices     []ChatCompletionChoice `json:"choices,omitempty"`
	Usage       CompletionUsage        `json:"usage,omitempty"`

	raw json.RawMessage
}

// UnmarshalJSON decodes ChatCompletion while retaining a copy of the exact JSON bytes.
func (r *ChatCompletion) UnmarshalJSON(data []byte) error {
	type plain ChatCompletion
	var dst plain
	if err := json.Unmarshal(data, &dst); err != nil {
		return err
	}
	*r = ChatCompletion(dst)
	r.raw = json.RawMessage(bytes.Clone(data))
	return nil
}

// RawJSON returns a copy of the raw JSON bytes when ChatCompletion was decoded
// from JSON, or marshals the struct when constructed in memory.
func (r *ChatCompletion) RawJSON() json.RawMessage {
	if r == nil {
		return nil
	}
	if len(r.raw) > 0 {
		return json.RawMessage(bytes.Clone(r.raw))
	}
	data, err := json.Marshal(r)
	if err != nil {
		return nil
	}
	return json.RawMessage(data)
}

// ChatCompletionChoice represents one choice in a non-streaming response.
type ChatCompletionChoice struct {
	Index        int64                 `json:"index"`
	Message      ChatCompletionMessage `json:"message"`
	FinishReason string                `json:"finish_reason,omitempty"`
}

// ChatCompletionMessage represents an assistant message in a response choice.
type ChatCompletionMessage struct {
	Role             string                   `json:"role,omitempty"`
	Content          string                   `json:"content,omitempty"`
	Refusal          string                   `json:"refusal,omitempty"`
	ToolCalls        []ChatCompletionToolCall `json:"tool_calls,omitempty"`
	ReasoningContent string                   `json:"reasoning_content,omitempty"`
	EncryptedContent string                   `json:"encrypted_content,omitempty"`
}

// ChatCompletionToolCall represents a tool call in a non-streaming response.
type ChatCompletionToolCall struct {
	ID       string                         `json:"id,omitempty"`
	Type     string                         `json:"type,omitempty"`
	Function ChatCompletionToolCallFunction `json:"function"`
}

// ChatCompletionToolCallFunction holds a response tool call's name and arguments.
type ChatCompletionToolCallFunction struct {
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments,omitempty"`
}

// ChatCompletionChunk represents a single SSE data chunk in a streaming response.
type ChatCompletionChunk struct {
	ID          string                      `json:"id,omitempty"`
	Object      string                      `json:"object,omitempty"`
	Created     int64                       `json:"created,omitempty"`
	Model       string                      `json:"model,omitempty"`
	ServiceTier string                      `json:"service_tier,omitempty"`
	Choices     []ChatCompletionChunkChoice `json:"choices,omitempty"`
	Usage       *CompletionUsage            `json:"usage,omitempty"`
	Error       json.RawMessage             `json:"error,omitempty"`
}

// ChatCompletionChunkChoice represents one choice delta in a streaming chunk.
type ChatCompletionChunkChoice struct {
	Index        int64                    `json:"index"`
	Delta        ChatCompletionChunkDelta `json:"delta"`
	FinishReason string                   `json:"finish_reason,omitempty"`
}

// ChatCompletionChunkDelta represents incremental assistant fields in a chunk.
type ChatCompletionChunkDelta struct {
	Role             string                             `json:"role,omitempty"`
	Content          string                             `json:"content,omitempty"`
	Refusal          string                             `json:"refusal,omitempty"`
	ToolCalls        []ChatCompletionChunkDeltaToolCall `json:"tool_calls,omitempty"`
	ReasoningContent string                             `json:"reasoning_content,omitempty"`
	EncryptedContent string                             `json:"encrypted_content,omitempty"`
}

// ChatCompletionChunkDeltaToolCall represents an indexed tool-call delta.
type ChatCompletionChunkDeltaToolCall struct {
	Index    int64                          `json:"index"`
	ID       string                         `json:"id,omitempty"`
	Type     string                         `json:"type,omitempty"`
	Function ChatCompletionToolCallFunction `json:"function"`
}

// CompletionUsage represents token usage in a Chat Completions response or chunk.
type CompletionUsage struct {
	PromptTokens        int64               `json:"prompt_tokens,omitempty"`
	CompletionTokens    int64               `json:"completion_tokens,omitempty"`
	TotalTokens         int64               `json:"total_tokens,omitempty"`
	CachedTokens        *int64              `json:"cached_tokens,omitempty"`
	PromptTokensDetails PromptTokensDetails `json:"prompt_tokens_details,omitzero"`
}

// PromptTokensDetails holds detailed prompt token breakdowns.
type PromptTokensDetails struct {
	CachedTokens     *int64 `json:"cached_tokens,omitempty"`
	CacheWriteTokens int64  `json:"cache_write_tokens,omitempty"`
}
