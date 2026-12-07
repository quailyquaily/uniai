package oaicompat

import (
	"encoding/json"
	"strings"

	openai "github.com/openai/openai-go/v3"
	"github.com/quailyquaily/uniai/chat"
	"github.com/quailyquaily/uniai/internal/jsonoutput"
)

// ChatCompletionToResult converts an OpenAI-compatible Chat Completions response
// into the unified chat result while preserving assistant message replay fields.
func ChatCompletionToResult(resp *openai.ChatCompletion) *chat.Result {
	if resp == nil {
		return &chat.Result{Warnings: []string{"response is nil"}}
	}
	text := ""
	parts := make([]chat.Part, 0, 1)
	messages := make([]chat.Message, 0, len(resp.Choices))
	var toolCalls []chat.ToolCall
	for _, choice := range resp.Choices {
		messageToolCalls := ToToolCalls(choice.Message.ToolCalls)
		content := choice.Message.Content
		if normalized, ok := jsonoutput.NormalizeSingleJSONContent(content); ok {
			content = normalized
		}
		text += content
		if len(messageToolCalls) > 0 && len(toolCalls) == 0 {
			toolCalls = messageToolCalls
		}
		replay := replayFieldsFromRawJSON(choice.Message.RawJSON())
		message := chat.Message{
			Role:             chat.RoleAssistant,
			Content:          content,
			ToolCalls:        messageToolCalls,
			ReasoningContent: replay.ReasoningContent,
			EncryptedContent: replay.EncryptedContent,
		}
		if message.Content != "" || len(message.ToolCalls) > 0 || message.ReasoningContent != "" || message.EncryptedContent != "" {
			messages = append(messages, message)
		}
	}
	if text != "" {
		parts = append(parts, chat.TextPart(text))
	}

	finishReason := ""
	if len(resp.Choices) > 0 {
		finishReason = string(resp.Choices[0].FinishReason)
		if finishReason == "function_call" {
			finishReason = "tool_calls"
		}
	}
	for _, choice := range resp.Choices {
		if choice.Message.Refusal != "" {
			finishReason = "content_filter"
			break
		}
	}
	return &chat.Result{
		FinishReason: finishReason,
		Text:         text,
		Parts:        parts,
		Model:        resp.Model,
		Messages:     messages,
		ToolCalls:    toolCalls,
		Usage:        ChatCompletionUsageToChatUsage(resp.Usage),
		Raw:          resp,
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

func applyReplayFieldsToResult(result *chat.Result, fields replayFields) {
	if result == nil || (fields.ReasoningContent == "" && fields.EncryptedContent == "") {
		return
	}
	for i := range result.Messages {
		if result.Messages[i].Role == chat.RoleAssistant {
			if fields.ReasoningContent != "" {
				result.Messages[i].ReasoningContent = fields.ReasoningContent
			}
			if fields.EncryptedContent != "" {
				result.Messages[i].EncryptedContent = fields.EncryptedContent
			}
			return
		}
	}
	result.Messages = append(result.Messages, chat.Message{
		Role:             chat.RoleAssistant,
		Content:          result.Text,
		ToolCalls:        chat.CloneToolCalls(result.ToolCalls),
		ReasoningContent: fields.ReasoningContent,
		EncryptedContent: fields.EncryptedContent,
	})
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
