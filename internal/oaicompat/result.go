package oaicompat

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"

	openai "github.com/openai/openai-go/v3"
	"github.com/quailyquaily/uniai/chat"
	"github.com/quailyquaily/uniai/internal/jsonoutput"
)

// ChatCompletionToResult converts an OpenAI-compatible Chat Completions response
// into the unified chat result while preserving assistant message replay fields.
func ChatCompletionToResult(resp *openai.ChatCompletion) *chat.Result {
	return chatCompletionToResult(resp, nil)
}

// chatCompletionToResult converts resp. streamed holds the stream parser's
// per-choice state, keyed by choice index; when a choice has one, its content,
// tool calls, replay fields, and finish reason take precedence over what the
// SDK accumulator kept, because the accumulator drops whole frames it cannot
// merge (for example after a changed chunk id).
func chatCompletionToResult(resp *openai.ChatCompletion, streamed map[int64]*streamChoiceState) *chat.Result {
	if resp == nil {
		return &chat.Result{Warnings: []string{"response is nil"}}
	}
	choices := make([]chat.Choice, 0, len(resp.Choices))
	used := map[int64]bool{}
	for i, choice := range resp.Choices {
		index := choice.Index
		if streamed != nil {
			// The accumulator places each choice at its index and leaves
			// zero-valued padding, whose Index is 0, for indexes it never saw.
			index = int64(i)
		}
		toolCalls := ToToolCalls(choice.Message.ToolCalls)
		replay := replayFieldsFromRawJSON(choice.Message.RawJSON())
		content, refusal, finish := choice.Message.Content, choice.Message.Refusal, choice.FinishReason
		if state := streamed[index]; state != nil && !used[index] {
			used[index] = true
			toolCalls = mergeStreamToolCalls(choice.Message.ToolCalls, state.toolCalls.states())
			replay = state.replayFields()
			content, refusal = state.content.String(), state.refusal.String()
			if state.finishReason != "" {
				finish = state.finishReason
			}
		}
		choices = append(choices, newChoice(int(index), content, refusal, finish, toolCalls, replay))
	}
	// Restore the choices the SDK accumulator never saw.
	for _, index := range slices.Sorted(maps.Keys(streamed)) {
		if used[index] {
			continue
		}
		state := streamed[index]
		choices = append(choices, newChoice(int(index), state.content.String(), state.refusal.String(), state.finishReason, state.toolCalls.toolCalls(), state.replayFields()))
	}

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
		Model:        resp.Model,
		Messages:     messages,
		ToolCalls:    toolCalls,
		Usage:        ChatCompletionUsageToChatUsage(resp.Usage),
		Raw:          resp,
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
	ReasoningContent string `json:"reasoning_content"`
	// EncryptedContent is opaque (for example Ark's encrypted thinking) and is
	// kept byte-for-byte.
	EncryptedContent string `json:"encrypted_content"`
}

func replayFieldsFromRawJSON(raw string) replayFields {
	var payload replayFields
	if raw == "" {
		return payload
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return replayFields{}
	}
	return payload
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
