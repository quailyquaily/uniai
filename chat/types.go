package chat

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/quailyquaily/uniai/jsonmap"
)

type JSONMap = jsonmap.JSONMap

const (
	RoleSystem    = "system"
	RoleUser      = "user"
	RoleAssistant = "assistant"
	RoleTool      = "tool"
)

const (
	PartTypeText        = "text"
	PartTypeImageURL    = "image_url"
	PartTypeImageBase64 = "image_base64"
)

type Part struct {
	Type         string        `json:"type"`
	Text         string        `json:"text,omitempty"`
	URL          string        `json:"url,omitempty"`
	DataBase64   string        `json:"data_base64,omitempty"`
	MIMEType     string        `json:"mime_type,omitempty"`
	CacheControl *CacheControl `json:"cache_control,omitempty"`
}

type Message struct {
	Role             string     `json:"role"`
	Content          string     `json:"content,omitempty"`
	Parts            []Part     `json:"parts,omitempty"`
	Name             string     `json:"name,omitempty"`
	ToolCalls        []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID       string     `json:"tool_call_id,omitempty"`
	ReasoningContent string     `json:"reasoning_content,omitempty"`
	// EncryptedContent preserves an OpenAI-compatible Chat Completions
	// message.encrypted_content field, such as the encrypted thinking that
	// Volcengine Ark / BytePlus ModelArk return with a thinking summary. Treat
	// it as opaque replay state: send it back unchanged on the assistant turn.
	EncryptedContent string `json:"encrypted_content,omitempty"`
	// AnthropicContent preserves the native assistant content array, including
	// signed thinking blocks and their order. Treat it as opaque replay state.
	// The Anthropic provider uses it instead of Content, Parts, and ToolCalls.
	AnthropicContent json.RawMessage `json:"anthropic_content,omitempty"`
}

type ToolCall struct {
	ID               string           `json:"id,omitempty"`
	Type             string           `json:"type,omitempty"`
	Function         ToolCallFunction `json:"function,omitempty"`
	ThoughtSignature string           `json:"thought_signature,omitempty"`
}

type ToolCallFunction struct {
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments,omitempty"`
}

type Tool struct {
	Type         string        `json:"type"`
	Function     ToolFunction  `json:"function"`
	CacheControl *CacheControl `json:"cache_control,omitempty"`
}

type ToolFunction struct {
	Name                 string `json:"name"`
	Description          string `json:"description,omitempty"`
	ParametersJSONSchema []byte `json:"parameters,omitempty"`
	Strict               *bool  `json:"strict,omitempty"`
}

type ToolChoice struct {
	Mode         string `json:"mode,omitempty"` // auto|none|required|function
	FunctionName string `json:"function_name,omitempty"`
}

type CacheControl struct {
	TTL string `json:"ttl,omitempty"`
}

type ReasoningEffort string

const (
	ReasoningEffortNone    ReasoningEffort = "none"
	ReasoningEffortMinimal ReasoningEffort = "minimal"
	ReasoningEffortLow     ReasoningEffort = "low"
	ReasoningEffortMedium  ReasoningEffort = "medium"
	ReasoningEffortHigh    ReasoningEffort = "high"
	ReasoningEffortMax     ReasoningEffort = "max"
	ReasoningEffortXHigh   ReasoningEffort = "xhigh"
)

type DebugFn func(label string, payload string)

type ToolsEmulationMode string

const (
	ToolsEmulationOff      ToolsEmulationMode = "off"
	ToolsEmulationFallback ToolsEmulationMode = "fallback"
	ToolsEmulationForce    ToolsEmulationMode = "force"
)

func ToolChoiceAuto() ToolChoice     { return ToolChoice{Mode: "auto"} }
func ToolChoiceNone() ToolChoice     { return ToolChoice{Mode: "none"} }
func ToolChoiceRequired() ToolChoice { return ToolChoice{Mode: "required"} }
func ToolChoiceFunction(name string) ToolChoice {
	return ToolChoice{Mode: "function", FunctionName: name}
}

type Options struct {
	Temperature *float64 `json:"temperature,omitempty"`
	TopP        *float64 `json:"top_p,omitempty"`
	MaxTokens   *int     `json:"max_tokens,omitempty"`
	// MaxTokensIncludeReasoning marks MaxTokens as a cap on answer plus
	// reasoning tokens, the meaning of OpenAI's max_completion_tokens. It is
	// set by WithMaxCompletionTokens and cleared by WithMaxTokens. Only the ark
	// provider reads it: it sends max_completion_tokens instead of max_tokens,
	// which there caps the answer alone. Other providers send MaxTokens as
	// before.
	MaxTokensIncludeReasoning bool               `json:"max_tokens_include_reasoning,omitempty"`
	Stop                      []string           `json:"stop,omitempty"`
	PresencePenalty           *float64           `json:"presence_penalty,omitempty"`
	FrequencyPenalty          *float64           `json:"frequency_penalty,omitempty"`
	User                      *string            `json:"user,omitempty"`
	ReasoningEffort           *ReasoningEffort   `json:"reasoning_effort,omitempty"`
	ReasoningBudget           *int               `json:"reasoning_budget_tokens,omitempty"`
	ReasoningDetails          bool               `json:"reasoning_details,omitempty"`
	OpenAI                    JSONMap            `json:"openai_options,omitempty"`
	Azure                     JSONMap            `json:"azure_options,omitempty"`
	Anthropic                 JSONMap            `json:"anthropic_options,omitempty"`
	Bedrock                   JSONMap            `json:"bedrock_options,omitempty"`
	Cloudflare                JSONMap            `json:"cloudflare_options,omitempty"`
	ToolsEmulationMode        ToolsEmulationMode `json:"tools_emulation_mode,omitempty"`
	OnStream                  OnStreamFunc       `json:"-"`
	DebugFn                   DebugFn            `json:"-"`
}

type Request struct {
	Provider          string      `json:"provider,omitempty"`
	InferenceProvider string      `json:"inference_provider,omitempty"`
	Model             string      `json:"model,omitempty"`
	Messages          []Message   `json:"messages"`
	Options           Options     `json:"options,omitempty"`
	Tools             []Tool      `json:"tools,omitempty"`
	ToolChoice        *ToolChoice `json:"tool_choice,omitempty"`
}

// Usage reports token usage for a Chat operation.
//
// For a single upstream request, these values normalize the provider-reported
// counts: input includes uncached tokens, cache reads and cache writes. When uniai
// internally performs multiple chat requests to satisfy one Chat() call, such as
// tool emulation, the values are aggregated across those internal requests.
//
// Cache is an additional breakdown. It does not replace or redefine the top-level
// input/output/total token counts.
type Usage struct {
	// InputTokens is the total input token count, including cache reads and writes,
	// for the Chat() call.
	InputTokens int `json:"input_tokens"`

	// OutputTokens is the total output token count for the Chat() call.
	OutputTokens int `json:"output_tokens"`

	// TotalTokens is the total token count for the Chat() call when upstream
	// providers report it, or the sum of input and output tokens when uniai derives
	// it.
	TotalTokens int `json:"total_tokens"`

	// Cache contains cache-hit and cache-write breakdown data when the provider
	// returns it.
	Cache UsageCache `json:"cache,omitempty"`

	// Cost is a uniai-estimated cost breakdown derived from the active pricing
	// catalog and the reported usage. It is omitted when no rule matches.
	Cost *UsageCost `json:"cost,omitempty"`
}

// UsageCache contains cache-related token breakdowns.
type UsageCache struct {
	// CachedInputTokens is the number of input tokens read from cache.
	//
	// This is additional breakdown data and should not be subtracted from
	// Usage.InputTokens.
	CachedInputTokens int `json:"cached_input_tokens,omitempty"`

	// CacheCreationInputTokens is the number of input tokens written into cache for
	// future reuse.
	CacheCreationInputTokens int `json:"cache_creation_input_tokens,omitempty"`

	// Details stores provider-specific cache breakdowns, such as TTL bucket counts.
	Details map[string]int `json:"details,omitempty"`
}

// UsageCost is a local cost estimate derived from Usage and the active pricing
// catalog. It is not a verbatim upstream billing record.
type UsageCost struct {
	Currency string `json:"currency"`

	// Estimated is always true for locally-derived cost values.
	Estimated bool `json:"estimated"`

	Input              float64 `json:"input,omitempty"`
	CachedInput        float64 `json:"cached_input,omitempty"`
	CacheCreationInput float64 `json:"cache_creation_input,omitempty"`
	Output             float64 `json:"output,omitempty"`
	Total              float64 `json:"total"`
}

func (u Usage) MarshalJSON() ([]byte, error) {
	type usageJSON struct {
		InputTokens  int         `json:"input_tokens"`
		OutputTokens int         `json:"output_tokens"`
		TotalTokens  int         `json:"total_tokens"`
		Cache        *UsageCache `json:"cache,omitempty"`
		Cost         *UsageCost  `json:"cost,omitempty"`
	}

	var cache *UsageCache
	if !u.Cache.isEmpty() {
		cache = &u.Cache
	}

	return json.Marshal(usageJSON{
		InputTokens:  u.InputTokens,
		OutputTokens: u.OutputTokens,
		TotalTokens:  u.TotalTokens,
		Cache:        cache,
		Cost:         u.Cost,
	})
}

func (u UsageCache) isEmpty() bool {
	return u.CachedInputTokens == 0 && u.CacheCreationInputTokens == 0 && len(u.Details) == 0
}

type Result struct {
	ID        string           `json:"id,omitempty"`
	Text      string           `json:"text,omitempty"`
	Parts     []Part           `json:"parts,omitempty"`
	Model     string           `json:"model,omitempty"`
	Messages  []Message        `json:"messages,omitempty"`
	ToolCalls []ToolCall       `json:"tool_calls,omitempty"`
	Reasoning *ReasoningResult `json:"reasoning,omitempty"`
	Usage     Usage            `json:"usage,omitempty"`
	// Raw holds the provider-specific raw response payload when available.
	// On OpenAI Chat Completions, OpenAI-compatible Chat Completions, and Azure
	// routes, blocking responses set Raw to json.RawMessage (exact response body
	// JSON bytes) and streaming responses set Raw to []json.RawMessage (all SSE
	// chunk JSON payloads in order).
	// On OpenAI Responses routes (openai_resp, openai_codex, sakana, xai_oauth),
	// Raw is a json.RawMessage containing the exact HTTP response body on
	// blocking calls or the terminal "response" JSON object on streaming calls.
	Raw      any      `json:"raw,omitempty"`
	Warnings []string `json:"warnings,omitempty"`

	// FinishReason is stop, length, tool_calls, or content_filter when the
	// provider reports a normalized termination reason. Empty means unavailable.
	// For a multi-choice result it is choice 0's; see Choices.
	FinishReason string `json:"finish_reason,omitempty"`

	// Choices holds every choice, in response order, when an
	// OpenAI-compatible Chat Completions response returned more than one
	// (n > 1). Text concatenates the choices, ToolCalls are the first choice's
	// that has any, and Messages holds one message per non-empty choice, so
	// read Choices to keep one choice's content, tool calls, replay fields,
	// and finish reason together. It is empty for single-choice results and
	// for APIs such as Responses, whose several assistant messages form one
	// answer.
	Choices []Choice `json:"choices,omitempty"`
}

// Choice is one choice of a multi-choice Chat Completions result.
type Choice struct {
	Index        int     `json:"index"`
	Message      Message `json:"message"`
	FinishReason string  `json:"finish_reason,omitempty"`
}

type ReasoningResult struct {
	Summary []string         `json:"summary,omitempty"`
	Blocks  []ReasoningBlock `json:"blocks,omitempty"`
}

type ReasoningBlock struct {
	Type      string `json:"type,omitempty"`
	Text      string `json:"text,omitempty"`
	Signature string `json:"signature,omitempty"`
	Data      string `json:"data,omitempty"`
}

// OnStreamFunc is called for each streaming event.
// Returning a non-nil error cancels the stream.
type OnStreamFunc func(event StreamEvent) error

// ReasoningDeltaType identifies how the provider describes readable reasoning.
type ReasoningDeltaType string

const (
	ReasoningDeltaSummary  ReasoningDeltaType = "summary"
	ReasoningDeltaThinking ReasoningDeltaType = "thinking"
)

// ReasoningDelta represents readable reasoning text exposed by a provider.
type ReasoningDelta struct {
	// Index is a zero-based index among deltas of the same Type.
	Index int
	// Type distinguishes provider summaries from exposed thinking text.
	Type ReasoningDeltaType
	// Delta contains the exact readable text fragment returned by the provider.
	Delta string
}

// StreamEvent represents a single streaming event from an LLM provider.
//
// On OpenAI Responses routes (openai_resp, openai_codex, sakana, xai_oauth),
// Raw is a json.RawMessage of each SSE event JSON payload, and on the final
// Done event Raw is a json.RawMessage of the terminal "response" object.
type StreamEvent struct {
	Delta          string
	ReasoningDelta *ReasoningDelta
	ToolCallDelta  *ToolCallDelta
	Usage          *Usage
	// Raw holds the provider-specific raw stream payload when available.
	// On OpenAI Chat Completions, OpenAI-compatible Chat Completions, and Azure
	// routes, delta events set Raw to json.RawMessage (that SSE event's trimmed
	// chunk JSON payload) and the final Done event sets Raw to []json.RawMessage
	// (all SSE chunk JSON payloads in order).
	Raw  any
	Done bool
	// FinishReason has the same values as Result.FinishReason and is set on
	// the final Done event. Done alone does not imply a complete response.
	FinishReason string
}

// ToolCallDelta represents an incremental update to a tool call during streaming.
type ToolCallDelta struct {
	Index     int
	ID        string
	Name      string
	ArgsChunk string
}

type Option func(*Request)

func BuildRequest(opts ...Option) (*Request, error) {
	req, err := BuildTokenCountRequest(opts...)
	if err != nil {
		return nil, err
	}
	if len(req.Messages) == 0 && !req.Options.OpenAI.HasKey("input") {
		return nil, fmt.Errorf("messages are required")
	}
	return req, nil
}

// BuildTokenCountRequest applies Chat options and validates their content while
// allowing empty messages for token counting of tools, system prompts or prefixes.
func BuildTokenCountRequest(opts ...Option) (*Request, error) {
	req := &Request{}
	for _, opt := range opts {
		if opt != nil {
			opt(req)
		}
	}
	for i := range req.Messages {
		msg := req.Messages[i]
		if err := ValidateMessageParts(msg); err != nil {
			return nil, fmt.Errorf("message[%d]: %w", i, err)
		}
		for _, part := range msg.Parts {
			if part.Type == PartTypeText {
				continue
			}
			if msg.Role != RoleUser {
				return nil, fmt.Errorf("message[%d]: role %q supports only %q part type", i, msg.Role, PartTypeText)
			}
		}
	}
	for i := range req.Tools {
		if err := ValidateCacheControl(req.Tools[i].CacheControl); err != nil {
			return nil, fmt.Errorf("tool[%d]: %w", i, err)
		}
	}
	return req, nil
}

func WithModel(model string) Option {
	return func(r *Request) { r.Model = model }
}

func WithProvider(provider string) Option {
	return func(r *Request) { r.Provider = provider }
}

func WithInferenceProvider(inferenceProvider string) Option {
	return func(r *Request) { r.InferenceProvider = inferenceProvider }
}

func WithMessages(msgs ...Message) Option {
	return func(r *Request) { r.Messages = append(r.Messages, msgs...) }
}

func WithMessage(msg Message) Option {
	return func(r *Request) { r.Messages = append(r.Messages, msg) }
}

func WithReplaceMessages(msgs ...Message) Option {
	return func(r *Request) { r.Messages = append([]Message{}, msgs...) }
}

func WithTemperature(v float64) Option {
	return func(r *Request) { r.Options.Temperature = &v }
}

func WithTopP(v float64) Option {
	return func(r *Request) { r.Options.TopP = &v }
}

// WithMaxTokens sets the output token limit, using each provider's usual
// field. On ark Seed models that field, max_tokens, caps the answer and not
// the reasoning; see WithMaxCompletionTokens.
func WithMaxTokens(v int) Option {
	return func(r *Request) {
		r.Options.MaxTokens = &v
		r.Options.MaxTokensIncludeReasoning = false
	}
}

// WithMaxCompletionTokens sets an output token limit that counts reasoning
// tokens, as OpenAI's max_completion_tokens does. It sets MaxTokens and
// MaxTokensIncludeReasoning: the ark provider sends max_completion_tokens,
// and other providers treat it as WithMaxTokens.
func WithMaxCompletionTokens(v int) Option {
	return func(r *Request) {
		r.Options.MaxTokens = &v
		r.Options.MaxTokensIncludeReasoning = true
	}
}

func WithStop(stop string) Option {
	return func(r *Request) { r.Options.Stop = []string{stop} }
}

func WithStopWords(stops ...string) Option {
	return func(r *Request) { r.Options.Stop = append([]string{}, stops...) }
}

func WithPresencePenalty(v float64) Option {
	return func(r *Request) { r.Options.PresencePenalty = &v }
}

func WithFrequencyPenalty(v float64) Option {
	return func(r *Request) { r.Options.FrequencyPenalty = &v }
}

func WithUser(user string) Option {
	return func(r *Request) { r.Options.User = &user }
}

func WithReasoningEffort(v ReasoningEffort) Option {
	return func(r *Request) { r.Options.ReasoningEffort = &v }
}

func WithReasoningBudgetTokens(v int) Option {
	return func(r *Request) { r.Options.ReasoningBudget = &v }
}

func WithReasoningDetails() Option {
	return func(r *Request) { r.Options.ReasoningDetails = true }
}

func WithToolsEmulationMode(mode ToolsEmulationMode) Option {
	return func(r *Request) { r.Options.ToolsEmulationMode = mode }
}

func WithOnStream(fn OnStreamFunc) Option {
	return func(r *Request) { r.Options.OnStream = fn }
}

func WithDebugFn(fn DebugFn) Option {
	return func(r *Request) { r.Options.DebugFn = fn }
}

func WithOpenAIOptions(opts JSONMap) Option {
	return func(r *Request) { r.Options.OpenAI = opts }
}

func WithAzureOptions(opts JSONMap) Option {
	return func(r *Request) { r.Options.Azure = opts }
}

func WithAnthropicOptions(opts JSONMap) Option {
	return func(r *Request) { r.Options.Anthropic = opts }
}

func WithBedrockOptions(opts JSONMap) Option {
	return func(r *Request) { r.Options.Bedrock = opts }
}

func WithCloudflareOptions(opts JSONMap) Option {
	return func(r *Request) { r.Options.Cloudflare = opts }
}

func WithTools(tools []Tool) Option {
	return func(r *Request) { r.Tools = CloneTools(tools) }
}

func WithToolChoice(choice ToolChoice) Option {
	return func(r *Request) { r.ToolChoice = &choice }
}

func System(text string) Message {
	return Message{Role: RoleSystem, Content: text}
}

func User(text string) Message {
	return Message{Role: RoleUser, Content: text}
}

func UserParts(parts ...Part) Message {
	return Message{Role: RoleUser, Parts: CloneParts(parts)}
}

func Assistant(text string) Message {
	return Message{Role: RoleAssistant, Content: text}
}

func AssistantParts(parts ...Part) Message {
	return Message{Role: RoleAssistant, Parts: CloneParts(parts)}
}

func SystemParts(parts ...Part) Message {
	return Message{Role: RoleSystem, Parts: CloneParts(parts)}
}

// AssistantToolCalls builds an assistant message that replays prior tool calls
// as-is, preserving provider-specific metadata such as Gemini thought signatures.
func AssistantToolCalls(toolCalls ...ToolCall) Message {
	return Message{Role: RoleAssistant, ToolCalls: CloneToolCalls(toolCalls)}
}

// AssistantReplayMessages returns assistant messages that should be appended to
// conversation history before tool results or the next user turn.
//
// It preserves provider-specific replay state carried by Result.Messages, such
// as OpenAI-compatible reasoning_content and Gemini thought signatures. For
// older providers that do not populate Result.Messages, it falls back to
// Result.Text, Result.Parts, and Result.ToolCalls.
func AssistantReplayMessages(result *Result) []Message {
	if result == nil {
		return nil
	}
	if len(result.Messages) > 0 {
		out := make([]Message, 0, len(result.Messages))
		for _, msg := range result.Messages {
			if msg.Role != RoleAssistant {
				continue
			}
			out = append(out, cloneMessage(msg))
		}
		if len(out) > 0 {
			return out
		}
	}
	msg := Message{
		Role:      RoleAssistant,
		Content:   result.Text,
		Parts:     CloneParts(result.Parts),
		ToolCalls: CloneToolCalls(result.ToolCalls),
	}
	if msg.Content == "" && len(msg.Parts) == 0 && len(msg.ToolCalls) == 0 {
		return nil
	}
	return []Message{msg}
}

func ToolResult(toolCallID, content string) Message {
	return Message{Role: RoleTool, Content: content, ToolCallID: toolCallID}
}

// ToolResultValue encodes a structured tool result as a tool message.
//
// JSON objects are preserved as-is. Non-object values such as strings, arrays,
// numbers, booleans, or null are wrapped as {"result": ...} so providers such
// as native Gemini receive an object payload.
func ToolResultValue(toolCallID string, value any) (Message, error) {
	content, err := marshalToolResultValue(value)
	if err != nil {
		return Message{}, err
	}
	return Message{Role: RoleTool, Content: content, ToolCallID: toolCallID}, nil
}

func TextPart(text string) Part {
	return Part{Type: PartTypeText, Text: text}
}

func ImageURLPart(url string) Part {
	return Part{Type: PartTypeImageURL, URL: url}
}

func ImageBase64Part(mimeType, dataBase64 string) Part {
	return Part{Type: PartTypeImageBase64, MIMEType: mimeType, DataBase64: dataBase64}
}

func WithPartCacheControl(part Part, ctrl CacheControl) Part {
	part.CacheControl = CloneCacheControl(&ctrl)
	return part
}

func WithToolCacheControl(tool Tool, ctrl CacheControl) Tool {
	tool.CacheControl = CloneCacheControl(&ctrl)
	return tool
}

func CacheTTL5m() CacheControl {
	return CacheControl{TTL: "5m"}
}

func CacheTTL1h() CacheControl {
	return CacheControl{TTL: "1h"}
}

func FunctionTool(name, description string, paramsJSON []byte) Tool {
	return Tool{
		Type: "function",
		Function: ToolFunction{
			Name:                 name,
			Description:          description,
			ParametersJSONSchema: paramsJSON,
		},
	}
}

func CloneToolCalls(toolCalls []ToolCall) []ToolCall {
	if len(toolCalls) == 0 {
		return nil
	}
	out := make([]ToolCall, len(toolCalls))
	copy(out, toolCalls)
	return out
}

func cloneMessage(msg Message) Message {
	out := msg
	out.Parts = CloneParts(msg.Parts)
	out.ToolCalls = CloneToolCalls(msg.ToolCalls)
	out.AnthropicContent = bytes.Clone(msg.AnthropicContent)
	return out
}

func marshalToolResultValue(value any) (string, error) {
	objectJSON, wrapped, err := normalizeToolResultValue(value)
	if err != nil {
		return "", err
	}
	if objectJSON != "" {
		return objectJSON, nil
	}
	data, err := json.Marshal(map[string]any{"result": wrapped})
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func normalizeToolResultValue(value any) (objectJSON string, wrapped any, err error) {
	switch v := value.(type) {
	case json.RawMessage:
		return normalizeToolResultRawJSON([]byte(v), true)
	case []byte:
		return normalizeToolResultRawJSON(v, false)
	default:
		data, err := json.Marshal(value)
		if err != nil {
			return "", nil, err
		}
		return normalizeToolResultEncodedJSON(data)
	}
}

func normalizeToolResultRawJSON(raw []byte, strict bool) (objectJSON string, wrapped any, err error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return "", "", nil
	}
	if !json.Valid(trimmed) {
		if strict {
			return "", nil, fmt.Errorf("tool result raw JSON is invalid")
		}
		return "", string(raw), nil
	}
	return normalizeToolResultEncodedJSON(trimmed)
}

func normalizeToolResultEncodedJSON(data []byte) (objectJSON string, wrapped any, err error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return "", "", nil
	}
	if trimmed[0] == '{' {
		return string(trimmed), nil, nil
	}
	var decoded any
	if err := json.Unmarshal(trimmed, &decoded); err != nil {
		return "", nil, err
	}
	return "", decoded, nil
}
