package openai

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	openai "github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared/constant"
	uniai "github.com/quailyquaily/uniai"
	"github.com/quailyquaily/uniai/chat"
	"github.com/quailyquaily/uniai/jsonmap"
)

type Client struct {
	base *uniai.Client
}

func New(client *uniai.Client) *Client {
	return &Client{base: client}
}

func (c *Client) CreateChatCompletion(ctx context.Context, req openai.ChatCompletionNewParams) (openai.ChatCompletion, error) {
	opts, err := ToChatOptions(req)
	if err != nil {
		return openai.ChatCompletion{}, err
	}
	result, err := c.base.Chat(ctx, opts...)
	if err != nil {
		return openai.ChatCompletion{}, err
	}
	return ToOpenAIResponse(result, string(req.Model)), nil
}

// ToChatOptions converts an OpenAI Chat Completions request into uniai options.
// It is useful to HTTP adapters that need to add their own options before
// calling Client.Chat.
func ToChatOptions(req openai.ChatCompletionNewParams) ([]chat.Option, error) {
	opts := []chat.Option{}
	if req.Model != "" {
		opts = append(opts, chat.WithModel(string(req.Model)))
	}

	if len(req.Messages) > 0 {
		msgs := make([]chat.Message, 0, len(req.Messages))
		for _, m := range req.Messages {
			msg, err := toChatMessage(m)
			if err != nil {
				return nil, err
			}
			msgs = append(msgs, msg)
		}
		opts = append(opts, chat.WithMessages(msgs...))
	}

	if req.Temperature.Valid() {
		opts = append(opts, chat.WithTemperature(req.Temperature.Value))
	}
	if req.TopP.Valid() {
		opts = append(opts, chat.WithTopP(req.TopP.Value))
	}
	if req.MaxCompletionTokens.Valid() {
		// Keeps the answer-plus-reasoning meaning where a provider has a
		// separate field for it (ark).
		opts = append(opts, chat.WithMaxCompletionTokens(int(req.MaxCompletionTokens.Value)))
	} else if req.MaxTokens.Valid() {
		opts = append(opts, chat.WithMaxTokens(int(req.MaxTokens.Value)))
	}
	if len(req.Stop.OfStringArray) > 0 {
		opts = append(opts, chat.WithStopWords(req.Stop.OfStringArray...))
	} else if req.Stop.OfString.Valid() {
		opts = append(opts, chat.WithStopWords(req.Stop.OfString.Value))
	}
	if req.PresencePenalty.Valid() {
		opts = append(opts, chat.WithPresencePenalty(req.PresencePenalty.Value))
	}
	if req.FrequencyPenalty.Valid() {
		opts = append(opts, chat.WithFrequencyPenalty(req.FrequencyPenalty.Value))
	}
	if req.User.Valid() {
		opts = append(opts, chat.WithUser(req.User.Value))
	}
	if req.ReasoningEffort != "" {
		opts = append(opts, chat.WithReasoningEffort(chat.ReasoningEffort(req.ReasoningEffort)))
	}

	if len(req.Tools) > 0 {
		tools, err := toTools(req.Tools)
		if err != nil {
			return nil, err
		}
		if len(tools) > 0 {
			opts = append(opts, chat.WithTools(tools))
		}
	}

	if choice, ok := toToolChoice(req.ToolChoice); ok {
		opts = append(opts, chat.WithToolChoice(choice))
	}

	if extra := toOpenAIOptions(req); len(extra) > 0 {
		opts = append(opts, chat.WithOpenAIOptions(extra))
	}

	return opts, nil
}

func toChatMessage(m openai.ChatCompletionMessageParamUnion) (chat.Message, error) {
	switch {
	case m.OfDeveloper != nil:
		content, err := readTextFromDeveloper(m.OfDeveloper.Content)
		if err != nil {
			return chat.Message{}, err
		}
		return chat.Message{Role: chat.RoleSystem, Content: content, Name: m.OfDeveloper.Name.Or("")}, nil
	case m.OfSystem != nil:
		content, err := readTextFromSystem(m.OfSystem.Content)
		if err != nil {
			return chat.Message{}, err
		}
		return chat.Message{Role: chat.RoleSystem, Content: content, Name: m.OfSystem.Name.Or("")}, nil
	case m.OfUser != nil:
		content, parts, err := readUserContent(m.OfUser.Content)
		if err != nil {
			return chat.Message{}, err
		}
		msg := chat.Message{Role: chat.RoleUser, Content: content, Name: m.OfUser.Name.Or("")}
		if len(parts) > 0 {
			msg.Parts = parts
		}
		return msg, nil
	case m.OfAssistant != nil:
		content, err := readTextFromAssistant(m.OfAssistant.Content)
		if err != nil {
			return chat.Message{}, err
		}
		msg := chat.Message{Role: chat.RoleAssistant, Content: content, Name: m.OfAssistant.Name.Or("")}
		if len(m.OfAssistant.ToolCalls) > 0 {
			msg.ToolCalls = toToolCalls(m.OfAssistant.ToolCalls)
		}
		msg.ReasoningContent, msg.EncryptedContent = replayFieldsFromAssistantParam(m.OfAssistant)
		return msg, nil
	case m.OfTool != nil:
		content := readTextFromTool(m.OfTool.Content)
		return chat.Message{Role: chat.RoleTool, Content: content, ToolCallID: m.OfTool.ToolCallID}, nil
	case m.OfFunction != nil:
		if m.OfFunction.Name == "" {
			return chat.Message{}, fmt.Errorf("function message name is required")
		}
		return chat.Message{Role: chat.RoleAssistant, Content: m.OfFunction.Content.Or(""), Name: m.OfFunction.Name}, nil
	default:
		return chat.Message{}, fmt.Errorf("unsupported message type")
	}
}

func readTextFromSystem(content openai.ChatCompletionSystemMessageParamContentUnion) (string, error) {
	if content.OfString.Valid() {
		return content.OfString.Value, nil
	}
	if len(content.OfArrayOfContentParts) == 0 {
		return "", nil
	}
	parts := make([]string, 0, len(content.OfArrayOfContentParts))
	for _, part := range content.OfArrayOfContentParts {
		text := strings.TrimSpace(part.Text)
		if text != "" {
			parts = append(parts, text)
		}
	}
	if len(parts) == 0 {
		return "", fmt.Errorf("unsupported system content parts")
	}
	return strings.Join(parts, "\n"), nil
}

func readTextFromDeveloper(content openai.ChatCompletionDeveloperMessageParamContentUnion) (string, error) {
	if content.OfString.Valid() {
		return content.OfString.Value, nil
	}
	if len(content.OfArrayOfContentParts) == 0 {
		return "", nil
	}
	parts := make([]string, 0, len(content.OfArrayOfContentParts))
	for _, part := range content.OfArrayOfContentParts {
		text := strings.TrimSpace(part.Text)
		if text != "" {
			parts = append(parts, text)
		}
	}
	if len(parts) == 0 {
		return "", fmt.Errorf("unsupported developer content parts")
	}
	return strings.Join(parts, "\n"), nil
}

func readUserContent(content openai.ChatCompletionUserMessageParamContentUnion) (string, []chat.Part, error) {
	if content.OfString.Valid() {
		return content.OfString.Value, nil, nil
	}
	if len(content.OfArrayOfContentParts) == 0 {
		return "", nil, nil
	}
	outParts := make([]chat.Part, 0, len(content.OfArrayOfContentParts))
	parts := make([]string, 0, len(content.OfArrayOfContentParts))
	for _, part := range content.OfArrayOfContentParts {
		if part.OfText != nil {
			text := strings.TrimSpace(part.OfText.Text)
			if text != "" {
				parts = append(parts, text)
				outParts = append(outParts, chat.TextPart(text))
			}
		} else if part.OfImageURL != nil {
			url := strings.TrimSpace(part.OfImageURL.ImageURL.URL)
			if url != "" {
				outParts = append(outParts, chat.ImageURLPart(url))
			}
		}
	}
	if len(outParts) == 0 {
		return "", nil, fmt.Errorf("unsupported user content parts")
	}
	return strings.Join(parts, "\n"), outParts, nil
}

func readTextFromAssistant(content openai.ChatCompletionAssistantMessageParamContentUnion) (string, error) {
	if content.OfString.Valid() {
		return content.OfString.Value, nil
	}
	if len(content.OfArrayOfContentParts) == 0 {
		return "", nil
	}
	parts := make([]string, 0, len(content.OfArrayOfContentParts))
	for _, part := range content.OfArrayOfContentParts {
		if part.OfText != nil {
			text := strings.TrimSpace(part.OfText.Text)
			if text != "" {
				parts = append(parts, text)
			}
		} else if part.OfRefusal != nil {
			text := strings.TrimSpace(part.OfRefusal.Refusal)
			if text != "" {
				parts = append(parts, text)
			}
		}
	}
	if len(parts) == 0 {
		return "", fmt.Errorf("unsupported assistant content parts")
	}
	return strings.Join(parts, "\n"), nil
}

func readTextFromTool(content openai.ChatCompletionToolMessageParamContentUnion) string {
	if content.OfString.Valid() {
		return content.OfString.Value
	}
	if len(content.OfArrayOfContentParts) == 0 {
		return ""
	}
	parts := make([]string, 0, len(content.OfArrayOfContentParts))
	for _, part := range content.OfArrayOfContentParts {
		text := strings.TrimSpace(part.Text)
		if text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n")
}

func toTools(in []openai.ChatCompletionToolUnionParam) ([]chat.Tool, error) {
	tools := make([]chat.Tool, 0, len(in))
	for _, t := range in {
		fn := t.GetFunction()
		if fn == nil {
			continue
		}
		tool := chat.Tool{
			Type: "function",
			Function: chat.ToolFunction{
				Name: fn.Name,
			},
		}
		if fn.Description.Valid() {
			tool.Function.Description = fn.Description.Value
		}
		if fn.Strict.Valid() {
			v := fn.Strict.Value
			tool.Function.Strict = &v
		}
		if len(fn.Parameters) > 0 {
			data, err := json.Marshal(fn.Parameters)
			if err != nil {
				return nil, err
			}
			tool.Function.ParametersJSONSchema = data
		}
		tools = append(tools, tool)
	}
	return tools, nil
}

func toToolChoice(choice openai.ChatCompletionToolChoiceOptionUnionParam) (chat.ToolChoice, bool) {
	if choice.OfAuto.Valid() {
		switch choice.OfAuto.Value {
		case string(openai.ChatCompletionToolChoiceOptionAutoAuto):
			return chat.ToolChoiceAuto(), true
		case string(openai.ChatCompletionToolChoiceOptionAutoNone):
			return chat.ToolChoiceNone(), true
		case string(openai.ChatCompletionToolChoiceOptionAutoRequired):
			return chat.ToolChoiceRequired(), true
		}
	}
	if choice.OfFunctionToolChoice != nil {
		name := choice.OfFunctionToolChoice.Function.Name
		if name != "" {
			return chat.ToolChoiceFunction(name), true
		}
	}
	return chat.ToolChoice{}, false
}

func toToolCalls(calls []openai.ChatCompletionMessageToolCallUnionParam) []chat.ToolCall {
	out := make([]chat.ToolCall, 0, len(calls))
	for _, call := range calls {
		if call.OfFunction == nil {
			continue
		}
		sig := thoughtSignatureFromToolCallParam(call.OfFunction)
		out = append(out, chat.ToolCall{
			ID:   call.OfFunction.ID,
			Type: "function",
			Function: chat.ToolCallFunction{
				Name:      call.OfFunction.Function.Name,
				Arguments: call.OfFunction.Function.Arguments,
			},
			ThoughtSignature: sig,
		})
	}
	return out
}

func thoughtSignatureFromToolCallParam(call *openai.ChatCompletionMessageFunctionToolCallParam) string {
	if call == nil {
		return ""
	}
	raw, err := json.Marshal(call)
	if err != nil {
		return ""
	}
	var payload struct {
		ExtraContent any `json:"extra_content"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return ""
	}
	extraMap, ok := payload.ExtraContent.(map[string]any)
	if !ok {
		return ""
	}
	googleMap, ok := extraMap["google"].(map[string]any)
	if !ok {
		return ""
	}
	if sig, ok := googleMap["thought_signature"].(string); ok {
		return strings.TrimSpace(sig)
	}
	if sig, ok := googleMap["thoughtSignature"].(string); ok {
		return strings.TrimSpace(sig)
	}
	return ""
}

// replayFieldsFromAssistantParam returns the assistant message's
// reasoning_content and opaque encrypted_content extra fields.
func replayFieldsFromAssistantParam(msg *openai.ChatCompletionAssistantMessageParam) (string, string) {
	if msg == nil {
		return "", ""
	}
	raw, err := json.Marshal(msg)
	if err != nil {
		return "", ""
	}
	var payload struct {
		ReasoningContent string `json:"reasoning_content"`
		EncryptedContent string `json:"encrypted_content"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return "", ""
	}
	return payload.ReasoningContent, payload.EncryptedContent
}

// ToOpenAIResponse converts a uniai result into a non-streaming OpenAI Chat
// Completions response.
//
// A multi-choice Chat Completions result (Result.Choices, from n > 1) becomes
// one SDK choice per choice, each with its own content, tool calls, replay
// fields, and finish reason. Any other result, including a Responses turn
// whose several assistant messages form one answer, becomes a single choice
// with Result.Text, Result.ToolCalls, and Result.FinishReason.
//
// Each assistant message keeps its replay fields, reasoning_content and opaque
// encrypted_content (for example Ark's encrypted thinking), as SDK extra
// fields: they are in Message.RawJSON() and Message.JSON.ExtraFields. Use
// AssistantMessageParam to send the message back on the next turn with those
// fields intact. A plain json.Marshal of the SDK response struct does not
// write extra fields.
func ToOpenAIResponse(result *chat.Result, model string) openai.ChatCompletion {
	if result == nil {
		result = &chat.Result{}
	}
	var choices []openai.ChatCompletionChoice
	if len(result.Choices) > 1 {
		choices = make([]openai.ChatCompletionChoice, 0, len(result.Choices))
		for _, choice := range result.Choices {
			text := choice.Message.Content
			if joined, err := chat.MessageText(choice.Message); err == nil && joined != "" {
				text = joined
			}
			choices = append(choices, openai.ChatCompletionChoice{
				Index:        int64(choice.Index),
				Message:      toOpenAIAssistantMessage(text, choice.Message.ToolCalls, &choice.Message),
				FinishReason: finishReasonOr(choice.FinishReason, choice.Message.ToolCalls),
			})
		}
	} else {
		choices = []openai.ChatCompletionChoice{{
			Index:        0,
			Message:      toOpenAIAssistantMessage(result.Text, result.ToolCalls, replayMessage(result)),
			FinishReason: finishReason(result),
		}}
	}

	resp := openai.ChatCompletion{
		ID:      result.ID,
		Object:  constant.ValueOf[constant.ChatCompletion](),
		Created: time.Now().Unix(),
		Model:   model,
		Choices: choices,
		Usage: openai.CompletionUsage{
			PromptTokens:     int64(result.Usage.InputTokens),
			CompletionTokens: int64(result.Usage.OutputTokens),
			TotalTokens:      int64(result.Usage.TotalTokens),
			PromptTokensDetails: openai.CompletionUsagePromptTokensDetails{
				CachedTokens: int64(result.Usage.Cache.CachedInputTokens),
			},
		},
	}
	if result.Model != "" {
		resp.Model = result.Model
	}
	return resp
}

// toOpenAIAssistantMessage builds the SDK message by decoding JSON, as a real
// response would be, so that replay fields from replay land in its extra
// fields.
func toOpenAIAssistantMessage(text string, calls []chat.ToolCall, replay *chat.Message) openai.ChatCompletionMessage {
	payload := map[string]any{
		"role":    "assistant",
		"content": text,
	}
	if len(calls) > 0 {
		toolCalls := make([]map[string]any, 0, len(calls))
		for _, tc := range calls {
			toolCalls = append(toolCalls, map[string]any{
				"id":   tc.ID,
				"type": "function",
				"function": map[string]any{
					"name":      tc.Function.Name,
					"arguments": tc.Function.Arguments,
				},
			})
		}
		payload["tool_calls"] = toolCalls
	}
	if replay != nil {
		if replay.ReasoningContent != "" {
			payload["reasoning_content"] = replay.ReasoningContent
		}
		if replay.EncryptedContent != "" {
			payload["encrypted_content"] = replay.EncryptedContent
		}
	}
	var msg openai.ChatCompletionMessage
	data, err := json.Marshal(payload)
	if err == nil {
		err = json.Unmarshal(data, &msg)
	}
	if err != nil {
		// Strings and maps of strings always encode; keep a usable message.
		msg = openai.ChatCompletionMessage{Role: constant.ValueOf[constant.Assistant](), Content: text}
	}
	return msg
}

// replayMessage returns the assistant message whose replay fields belong to
// a single-choice result: the one carrying the result's tool calls, else the
// first assistant message with replay fields, else the first assistant
// message.
func replayMessage(result *chat.Result) *chat.Message {
	var first, withReplay *chat.Message
	for i := range result.Messages {
		msg := &result.Messages[i]
		if msg.Role != chat.RoleAssistant {
			continue
		}
		if len(result.ToolCalls) > 0 && len(msg.ToolCalls) > 0 && msg.ToolCalls[0].ID == result.ToolCalls[0].ID {
			return msg
		}
		if first == nil {
			first = msg
		}
		if withReplay == nil && (msg.ReasoningContent != "" || msg.EncryptedContent != "") {
			withReplay = msg
		}
	}
	if withReplay != nil {
		return withReplay
	}
	return first
}

// AssistantMessageParam converts an assistant message from a Chat Completions
// response into a request message for the next turn. Unlike the SDK's
// ToParam, it keeps the reasoning_content and encrypted_content extra fields,
// which providers such as Ark require to be replayed unchanged on tool-call
// turns.
func AssistantMessageParam(msg openai.ChatCompletionMessage) openai.ChatCompletionMessageParamUnion {
	param := msg.ToAssistantMessageParam()
	var replay struct {
		ReasoningContent string `json:"reasoning_content"`
		EncryptedContent string `json:"encrypted_content"`
	}
	if raw := msg.RawJSON(); raw != "" {
		_ = json.Unmarshal([]byte(raw), &replay)
	}
	extra := map[string]any{}
	if replay.ReasoningContent != "" {
		extra["reasoning_content"] = replay.ReasoningContent
	}
	if replay.EncryptedContent != "" {
		extra["encrypted_content"] = replay.EncryptedContent
	}
	if len(extra) > 0 {
		param.SetExtraFields(extra)
	}
	return openai.ChatCompletionMessageParamUnion{OfAssistant: &param}
}

func finishReason(result *chat.Result) string {
	return finishReasonOr(result.FinishReason, result.ToolCalls)
}

func finishReasonOr(reason string, calls []chat.ToolCall) string {
	if reason != "" {
		return reason
	}
	if len(calls) > 0 {
		return "tool_calls"
	}
	return "stop"
}

func toOpenAIOptions(req openai.ChatCompletionNewParams) jsonmap.JSONMap {
	opts := jsonmap.NewJSONMap()
	if req.N.Valid() && req.N.Value > 1 {
		opts["n"] = req.N.Value
	}
	if req.Seed.Valid() {
		opts["seed"] = req.Seed.Value
	}
	if req.Logprobs.Valid() && req.Logprobs.Value {
		opts["logprobs"] = req.Logprobs.Value
	}
	if req.TopLogprobs.Valid() {
		opts["top_logprobs"] = req.TopLogprobs.Value
	}
	if req.ParallelToolCalls.Valid() {
		opts["parallel_tool_calls"] = req.ParallelToolCalls.Value
	}
	if req.Store.Valid() {
		opts["store"] = req.Store.Value
	}
	if req.PromptCacheKey.Valid() {
		opts["prompt_cache_key"] = req.PromptCacheKey.Value
	}
	if req.PromptCacheRetention != "" {
		opts["prompt_cache_retention"] = string(req.PromptCacheRetention)
	}
	if req.PromptCacheOptions.Mode != "" || req.PromptCacheOptions.Ttl != "" {
		cacheOptions := map[string]any{}
		if req.PromptCacheOptions.Mode != "" {
			cacheOptions["mode"] = req.PromptCacheOptions.Mode
		}
		if req.PromptCacheOptions.Ttl != "" {
			cacheOptions["ttl"] = req.PromptCacheOptions.Ttl
		}
		opts["prompt_cache_options"] = cacheOptions
	}
	if req.SafetyIdentifier.Valid() {
		opts["safety_identifier"] = req.SafetyIdentifier.Value
	}
	if req.Verbosity != "" {
		opts["verbosity"] = string(req.Verbosity)
	}
	if req.ServiceTier != "" {
		opts["service_tier"] = string(req.ServiceTier)
	}
	if len(req.Modalities) > 0 && !(len(req.Modalities) == 1 && req.Modalities[0] == "text") {
		opts["modalities"] = append([]string{}, req.Modalities...)
	}
	if len(req.LogitBias) > 0 {
		bias := make(map[string]any, len(req.LogitBias))
		for k, v := range req.LogitBias {
			bias[k] = v
		}
		opts["logit_bias"] = bias
	}
	if len(req.Metadata) > 0 {
		meta := make(map[string]any, len(req.Metadata))
		for k, v := range req.Metadata {
			meta[k] = v
		}
		opts["metadata"] = meta
	}
	if rf := toResponseFormatOption(req.ResponseFormat); rf != nil {
		opts["response_format"] = rf
	}
	if len(opts) == 0 {
		return nil
	}
	return opts
}

func toResponseFormatOption(format openai.ChatCompletionNewParamsResponseFormatUnion) any {
	if format.OfText != nil {
		return "text"
	}
	if format.OfJSONObject != nil {
		return "json_object"
	}
	if format.OfJSONSchema == nil {
		return nil
	}
	schema := format.OfJSONSchema.JSONSchema
	if schema.Name == "" {
		return nil
	}
	jsonSchema := map[string]any{
		"name": schema.Name,
	}
	if schema.Strict.Valid() {
		jsonSchema["strict"] = schema.Strict.Value
	}
	if schema.Description.Valid() {
		jsonSchema["description"] = schema.Description.Value
	}
	if schema.Schema != nil {
		jsonSchema["schema"] = schema.Schema
	}
	return map[string]any{
		"type":        "json_schema",
		"json_schema": jsonSchema,
	}
}
