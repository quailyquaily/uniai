package oaicompat

import (
	"maps"
	"slices"
	"strings"

	"github.com/quailyquaily/uniai/chat"
	"github.com/quailyquaily/uniai/internal/jsonoutput"
)

// ChatCompletionToResult converts an OpenAI-compatible Chat Completions response
// into the unified chat result while preserving assistant message replay fields.
// Result.Raw holds a json.RawMessage of the response JSON.
func ChatCompletionToResult(resp *ChatCompletion) *chat.Result {
	if resp == nil {
		return &chat.Result{Warnings: []string{"response is nil"}}
	}
	choices := make([]chat.Choice, 0, len(resp.Choices))
	for _, choice := range resp.Choices {
		toolCalls := ToToolCalls(choice.Message.ToolCalls)
		replay := replayFields{
			ReasoningContent: choice.Message.ReasoningContent,
			EncryptedContent: choice.Message.EncryptedContent,
		}
		choices = append(choices, newChoice(
			int(choice.Index),
			choice.Message.Content,
			choice.Message.Refusal,
			choice.FinishReason,
			toolCalls,
			replay,
		))
	}
	return buildResultFromChoices(resp.Model, choices, ChatCompletionUsageToChatUsage(resp.Usage), resp.RawJSON())
}

func streamChoicesToResult(model string, streamed map[int64]*streamChoiceState, usage chat.Usage, raw any) *chat.Result {
	choices := make([]chat.Choice, 0, len(streamed))
	for _, index := range slices.Sorted(maps.Keys(streamed)) {
		state := streamed[index]
		if state == nil {
			continue
		}
		choices = append(choices, newChoice(
			int(index),
			state.content.String(),
			state.refusal.String(),
			state.finishReason,
			state.toolCalls.toolCalls(),
			state.replayFields(),
		))
	}
	return buildResultFromChoices(model, choices, usage, raw)
}

func buildResultFromChoices(model string, choices []chat.Choice, usage chat.Usage, raw any) *chat.Result {
	text := ""
	parts := make([]chat.Part, 0, 1)
	messages := make([]chat.Message, 0, len(choices))
	var toolCalls []chat.ToolCall
	for _, choice := range choices {
		message := choice.Message
		text += message.Content
		if len(message.ToolCalls) > 0 && len(toolCalls) == 0 {
			toolCalls = message.ToolCalls
		}
		if message.Content != "" || len(message.ToolCalls) > 0 || message.ReasoningContent != "" || message.EncryptedContent != "" {
			messages = append(messages, message)
		}
	}
	if text != "" {
		parts = append(parts, chat.TextPart(text))
	}

	finishReason := ""
	if len(choices) > 0 {
		finishReason = choices[0].FinishReason
	}
	for _, choice := range choices {
		if choice.FinishReason == "content_filter" {
			finishReason = "content_filter"
			break
		}
	}
	result := &chat.Result{
		FinishReason: finishReason,
		Text:         text,
		Parts:        parts,
		Model:        model,
		Messages:     messages,
		ToolCalls:    toolCalls,
		Usage:        usage,
		Raw:          raw,
	}
	if len(choices) > 1 {
		result.Choices = choices
	}
	return result
}

// newChoice builds one choice's message with its own content, tool calls,
// replay fields, and normalized finish reason.
func newChoice(index int, content, refusal, finish string, toolCalls []chat.ToolCall, replay replayFields) chat.Choice {
	if normalized, ok := jsonoutput.NormalizeSingleJSONContent(content); ok {
		content = normalized
	}
	if len(toolCalls) == 0 {
		toolCalls = nil
	}
	switch {
	case refusal != "":
		finish = "content_filter"
	case finish == "function_call":
		finish = "tool_calls"
	}
	return chat.Choice{
		Index: index,
		Message: chat.Message{
			Role:             chat.RoleAssistant,
			Content:          content,
			ToolCalls:        toolCalls,
			ReasoningContent: replay.ReasoningContent,
			EncryptedContent: replay.EncryptedContent,
		},
		FinishReason: finish,
	}
}

// replayFields are the non-standard assistant message fields that
// OpenAI-compatible providers return and expect back on later turns.
type replayFields struct {
	ReasoningContent string
	// EncryptedContent is opaque (for example Ark's encrypted thinking) and is
	// kept byte-for-byte.
	EncryptedContent string
}

// ApplyReasoningDetails normalizes preserved OpenAI-compatible
// reasoning_content fields into the public reasoning result.
func ApplyReasoningDetails(result *chat.Result) {
	if result == nil {
		return
	}
	var blocks []chat.ReasoningBlock
	for _, message := range result.Messages {
		if message.Role != chat.RoleAssistant || strings.TrimSpace(message.ReasoningContent) == "" {
			continue
		}
		blocks = append(blocks, chat.ReasoningBlock{
			Type: "thinking",
			Text: message.ReasoningContent,
		})
	}
	if len(blocks) > 0 {
		result.Reasoning = &chat.ReasoningResult{Blocks: blocks}
	}
}
