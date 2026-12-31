package oaicompat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"github.com/quailyquaily/uniai/chat"
	"github.com/quailyquaily/uniai/internal/sse"
)

// ChatStream performs a streaming Chat Completions call using native HTTP and
// the shared SSE reader.
//
// For each delta event emitted on choice 0, StreamEvent.Raw is a
// json.RawMessage holding that SSE event's trimmed JSON payload (without the
// "data:" field prefix or trailing newline). On the final Done event,
// StreamEvent.Raw and Result.Raw hold []json.RawMessage of all parsed chunk
// payloads in arrival order.
func ChatStream(
	ctx context.Context,
	client *Client,
	params ChatParams,
	reasoningDetails bool,
	onStream chat.OnStreamFunc,
	middlewares ...Middleware,
) (*chat.Result, error) {
	ensureChatCompletionStreamIncludesUsage(&params)
	params.Stream = Bool(true)
	resp, err := client.PostJSON(ctx, params, middlewares...)
	if err != nil {
		return nil, err
	}
	return chatStreamFromResponse(ctx, resp, reasoningDetails, onStream)
}

// ChatStreamFromResponse parses an SSE Chat Completions response body into a
// chat.Result and emits incremental StreamEvents to onStream when non-nil.
func ChatStreamFromResponse(resp *http.Response, reasoningDetails bool, onStream chat.OnStreamFunc) (*chat.Result, error) {
	var ctx context.Context
	if resp != nil && resp.Request != nil {
		ctx = resp.Request.Context()
	}
	return chatStreamFromResponse(ctx, resp, reasoningDetails, onStream)
}

func chatStreamFromResponse(ctx context.Context, resp *http.Response, reasoningDetails bool, onStream chat.OnStreamFunc) (*chat.Result, error) {
	if resp == nil || resp.Body == nil {
		return nil, fmt.Errorf("openai chat stream response is empty")
	}
	closeOnce := sync.OnceFunc(func() {
		_ = resp.Body.Close()
	})
	defer closeOnce()
	if ctx != nil {
		stop := context.AfterFunc(ctx, closeOnce)
		defer stop()
	}

	reader := sse.NewReader(resp.Body)
	choices := map[int64]*streamChoiceState{}
	var finalUsage chat.Usage
	var streamModel string
	rawChunks := make([]json.RawMessage, 0)
	finishedChoices := map[int64]bool{}
	done := false

	for reader.Next() {
		data := bytes.TrimSpace(reader.Event().Data)
		if len(data) == 0 {
			continue
		}
		if bytes.Equal(data, []byte("[DONE]")) {
			done = true
			break
		}

		var chunk ChatCompletionChunk
		if err := json.Unmarshal(data, &chunk); err != nil {
			if ctx != nil {
				if ctxErr := ctx.Err(); ctxErr != nil {
					return nil, ctxErr
				}
			}
			return nil, err
		}
		if errDetail, hasErr := extractStreamErrorDetail(chunk.Error); hasErr {
			return nil, fmt.Errorf("received error while streaming: %s", errDetail)
		}

		rawChunk := json.RawMessage(bytes.Clone(data))
		rawChunks = append(rawChunks, rawChunk)
		if streamModel == "" && chunk.Model != "" {
			streamModel = chunk.Model
		}
		if chunk.Usage != nil {
			finalUsage = ChatCompletionUsageToChatUsage(*chunk.Usage)
		}

		// Every choice in a frame is read and kept apart by its index, so
		// interleaved choices never mix reasoning, ciphertext, or tool calls.
		// Negative indexes are clamped to 0.
		for _, choice := range chunk.Choices {
			choiceIndex := max(choice.Index, int64(0))
			finishedChoices[choiceIndex] = finishedChoices[choiceIndex] || choice.FinishReason != ""
			state := choices[choiceIndex]
			if state == nil {
				state = &streamChoiceState{}
				choices[choiceIndex] = state
			}
			// StreamEvent has no choice index, so only choice 0 is emitted;
			// events from several choices would interleave in one stream.
			emit := onStream != nil && choiceIndex == 0

			state.content.WriteString(choice.Delta.Content)
			state.refusal.WriteString(choice.Delta.Refusal)
			if choice.FinishReason != "" {
				state.finishReason = choice.FinishReason
			}

			// Each encrypted_content value is a complete ciphertext, so a later
			// one replaces an earlier one instead of being appended. It is
			// opaque replay state, not displayable reasoning, so no stream
			// event is emitted for it.
			if choice.Delta.EncryptedContent != "" {
				state.encryptedContent = choice.Delta.EncryptedContent
			}
			if content := choice.Delta.ReasoningContent; content != "" {
				state.reasoningContent.WriteString(content)
				if reasoningDetails && emit {
					if err := onStream(chat.StreamEvent{
						ReasoningDelta: &chat.ReasoningDelta{
							Index: 0,
							Type:  chat.ReasoningDeltaThinking,
							Delta: content,
						},
						Raw: rawChunk,
					}); err != nil {
						return nil, err
					}
				}
			}

			if delta := choice.Delta.Content; emit && delta != "" {
				if err := onStream(chat.StreamEvent{
					Delta: delta,
					Raw:   rawChunk,
				}); err != nil {
					return nil, err
				}
			}

			for _, tc := range choice.Delta.ToolCalls {
				toolCallDelta := state.toolCalls.addDelta(tc)
				if emit {
					if err := onStream(chat.StreamEvent{
						ToolCallDelta: &toolCallDelta,
						Raw:           rawChunk,
					}); err != nil {
						return nil, err
					}
				}
			}
		}
	}

	if err := reader.Err(); err != nil {
		if ctx != nil {
			if ctxErr := ctx.Err(); ctxErr != nil && !errors.Is(err, ctxErr) {
				return nil, ctxErr
			}
		}
		return nil, err
	}
	if ctx != nil {
		if ctxErr := ctx.Err(); ctxErr != nil && !done {
			return nil, ctxErr
		}
	}
	if !done {
		finished := len(finishedChoices) > 0
		for _, complete := range finishedChoices {
			finished = finished && complete
		}
		if !finished {
			return nil, fmt.Errorf("openai chat stream ended without finish_reason or [DONE]")
		}
	}

	result := streamChoicesToResult(streamModel, choices, finalUsage, rawChunks)
	if reasoningDetails {
		ApplyReasoningDetails(result)
	}

	if onStream != nil {
		if err := onStream(chat.StreamEvent{
			FinishReason: result.FinishReason,
			Done:         true,
			Usage:        &result.Usage,
			Raw:          rawChunks,
		}); err != nil {
			return nil, err
		}
	}

	return result, nil
}

func extractStreamErrorDetail(raw json.RawMessage) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", false
	}
	var str string
	if err := json.Unmarshal(trimmed, &str); err == nil {
		return str, true
	}
	return string(trimmed), true
}

func ensureChatCompletionStreamIncludesUsage(params *ChatParams) {
	if params == nil {
		return
	}
	var opts StreamOptionsParam
	if params.StreamOptions != nil {
		opts = *params.StreamOptions
	}
	opts.IncludeUsage = Bool(true)
	params.StreamOptions = &opts
}

type streamToolCallAccumulator struct {
	calls []streamToolCallState
}

type streamToolCallState struct {
	ID        string
	Type      string
	Name      string
	Arguments string
}

func (acc *streamToolCallAccumulator) addDelta(delta ChatCompletionChunkDeltaToolCall) chat.ToolCallDelta {
	index := int(delta.Index)
	if index < 0 {
		index = 0
	}
	acc.calls = expandStreamToolCallStates(acc.calls, index)
	call := &acc.calls[index]
	if delta.ID != "" {
		call.ID = delta.ID
	}
	if delta.Type != "" {
		call.Type = delta.Type
	}
	nameDelta := call.addNameDelta(delta.Function.Name)
	call.Arguments += delta.Function.Arguments
	return chat.ToolCallDelta{
		Index:     index,
		ID:        delta.ID,
		Name:      nameDelta,
		ArgsChunk: delta.Function.Arguments,
	}
}

func (call *streamToolCallState) addNameDelta(delta string) string {
	if delta == "" {
		return ""
	}
	if call.Name == "" {
		call.Name = delta
		return delta
	}
	if delta == call.Name {
		return ""
	}
	if strings.HasPrefix(delta, call.Name) {
		nameDelta := strings.TrimPrefix(delta, call.Name)
		call.Name = delta
		return nameDelta
	}
	call.Name += delta
	return delta
}

func (acc *streamToolCallAccumulator) toolCalls() []chat.ToolCall {
	out := make([]chat.ToolCall, 0, len(acc.calls))
	for _, call := range acc.calls {
		if call.ID == "" && call.Type == "" && call.Name == "" && call.Arguments == "" {
			continue
		}
		callType := call.Type
		if callType == "" {
			callType = "function"
		}
		out = append(out, chat.ToolCall{
			ID:   call.ID,
			Type: callType,
			Function: chat.ToolCallFunction{
				Name:      call.Name,
				Arguments: call.Arguments,
			},
		})
	}
	return out
}

// streamChoiceState accumulates one choice across every frame: content,
// refusal, reasoning text, the latest ciphertext, the last finish reason, and
// tool calls with tolerant name and index handling.
type streamChoiceState struct {
	content          strings.Builder
	refusal          strings.Builder
	finishReason     string
	reasoningContent strings.Builder
	encryptedContent string
	toolCalls        streamToolCallAccumulator
}

func (s *streamChoiceState) replayFields() replayFields {
	return replayFields{
		ReasoningContent: s.reasoningContent.String(),
		EncryptedContent: s.encryptedContent,
	}
}

func expandStreamToolCallStates(calls []streamToolCallState, index int) []streamToolCallState {
	if index < len(calls) {
		return calls
	}
	next := make([]streamToolCallState, index+1)
	copy(next, calls)
	return next
}
