package oaicompat

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"strings"

	openai "github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/packages/ssestream"
	"github.com/quailyquaily/uniai/chat"
)

// ChatStream performs a streaming chat completion using the OpenAI SDK.
// It invokes onStream for each chunk, accumulates the result, and returns
// the final chat.Result.
func ChatStream(
	ctx context.Context,
	client *openai.Client,
	params openai.ChatCompletionNewParams,
	reasoningDetails bool,
	onStream chat.OnStreamFunc,
	opts ...option.RequestOption,
) (*chat.Result, error) {
	ensureChatCompletionStreamIncludesUsage(&params)
	var resp *http.Response
	opts = append(opts, option.WithJSONSet("stream", true))
	if err := client.Execute(ctx, http.MethodPost, "chat/completions", params, &resp, opts...); err != nil {
		return nil, err
	}
	return ChatStreamFromResponse(resp, reasoningDetails, onStream)
}

// The SDK consumes past [DONE] until EOF. Stop at the protocol boundary and
// retain it so endpoints that omit finish_reason can still signal completion.
type chatCompletionDecoder struct {
	ssestream.Decoder
	done bool
}

func (d *chatCompletionDecoder) Next() bool {
	if d.done {
		return false
	}
	for d.Decoder.Next() {
		data := bytes.TrimSpace(d.Event().Data)
		if len(data) == 0 {
			continue
		}
		if bytes.Equal(data, []byte("[DONE]")) {
			d.done = true
			return false
		}
		return true
	}
	return false
}

func ChatStreamFromResponse(resp *http.Response, reasoningDetails bool, onStream chat.OnStreamFunc) (*chat.Result, error) {
	if resp == nil || resp.Body == nil {
		return nil, fmt.Errorf("openai chat stream response is empty")
	}
	decoder := &chatCompletionDecoder{Decoder: ssestream.NewDecoder(resp)}
	stream := ssestream.NewStream[openai.ChatCompletionChunk](decoder, nil)
	defer stream.Close()
	acc := openai.ChatCompletionAccumulator{}
	choices := map[int64]*streamChoiceState{}
	var finalUsage *chat.Usage
	rawChunks := make([]openai.ChatCompletionChunk, 0)
	finishedChoices := map[int64]bool{}

	for stream.Next() {
		raw := stream.Current()
		rawChunks = append(rawChunks, raw)
		if err := validateStreamChunkIndexes(raw); err != nil {
			return nil, err
		}
		// Negative indexes are read as 0, for the accumulator and below.
		chunk := sanitizeChatCompletionChunkForAccumulator(raw)
		acc.AddChunk(withoutToolCallDeltas(chunk))
		if raw.JSON.Usage.Valid() {
			usage := ChatCompletionUsageToChatUsage(raw.Usage)
			finalUsage = &usage
		}

		// Every choice in a frame is read and kept apart by its index, so
		// interleaved choices never mix reasoning, ciphertext, or tool calls.
		for _, choice := range chunk.Choices {
			finishedChoices[choice.Index] = finishedChoices[choice.Index] || choice.FinishReason != ""
			state := choices[choice.Index]
			if state == nil {
				state = &streamChoiceState{}
				choices[choice.Index] = state
			}
			// StreamEvent has no choice index, so only choice 0 is emitted;
			// events from several choices would interleave in one stream.
			emit := onStream != nil && choice.Index == 0

			state.content.WriteString(choice.Delta.Content)
			state.refusal.WriteString(choice.Delta.Refusal)
			if choice.FinishReason != "" {
				state.finishReason = choice.FinishReason
			}

			replay := replayFieldsFromRawJSON(choice.Delta.RawJSON())
			// Each encrypted_content value is a complete ciphertext, so a later
			// one replaces an earlier one instead of being appended. It is
			// opaque replay state, not displayable reasoning, so no stream
			// event is emitted for it.
			if replay.EncryptedContent != "" {
				state.encryptedContent = replay.EncryptedContent
			}
			if content := replay.ReasoningContent; content != "" {
				state.reasoningContent.WriteString(content)
				if reasoningDetails && emit {
					if err := onStream(chat.StreamEvent{
						ReasoningDelta: &chat.ReasoningDelta{
							Index: 0,
							Type:  chat.ReasoningDeltaThinking,
							Delta: content,
						},
						Raw: raw,
					}); err != nil {
						return nil, err
					}
				}
			}

			if delta := choice.Delta.Content; emit && delta != "" {
				if err := onStream(chat.StreamEvent{
					Delta: delta,
					Raw:   raw,
				}); err != nil {
					return nil, err
				}
			}

			for _, tc := range choice.Delta.ToolCalls {
				toolCallDelta := state.toolCalls.addDelta(tc)
				if emit {
					if err := onStream(chat.StreamEvent{
						ToolCallDelta: &toolCallDelta,
						Raw:           raw,
					}); err != nil {
						return nil, err
					}
				}
			}
		}
	}

	if err := stream.Err(); err != nil {
		return nil, err
	}
	if !decoder.done {
		finished := len(finishedChoices) > 0
		for _, complete := range finishedChoices {
			finished = finished && complete
		}
		if !finished {
			return nil, fmt.Errorf("openai chat stream ended without finish_reason or [DONE]")
		}
	}

	result := chatCompletionToResult(&acc.ChatCompletion, choices)
	if reasoningDetails {
		ApplyReasoningDetails(result)
	}
	if finalUsage != nil {
		result.Usage = *finalUsage
	}
	result.Raw = rawChunks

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

// maxStreamIndex bounds the choice and tool-call indexes a stream may name.
// Accumulators grow a slice up to the index, so an unchecked value from the
// server would decide how much memory one chunk allocates.
const maxStreamIndex = 1023

func validateStreamChunkIndexes(chunk openai.ChatCompletionChunk) error {
	for _, choice := range chunk.Choices {
		if choice.Index > maxStreamIndex {
			return fmt.Errorf("openai chat stream choice index %d exceeds limit %d", choice.Index, maxStreamIndex)
		}
		for _, call := range choice.Delta.ToolCalls {
			if call.Index > maxStreamIndex {
				return fmt.Errorf("openai chat stream tool call index %d exceeds limit %d", call.Index, maxStreamIndex)
			}
		}
	}
	return nil
}

func sanitizeChatCompletionChunkForAccumulator(chunk openai.ChatCompletionChunk) openai.ChatCompletionChunk {
	for i := range chunk.Choices {
		if chunk.Choices[i].Index < 0 {
			chunk.Choices[i].Index = 0
		}
		for j := range chunk.Choices[i].Delta.ToolCalls {
			if chunk.Choices[i].Delta.ToolCalls[j].Index < 0 {
				chunk.Choices[i].Delta.ToolCalls[j].Index = 0
			}
		}
	}
	return chunk
}

// withoutToolCallDeltas returns a copy of the chunk for the SDK accumulator.
// The stream parser accumulates tool calls from every frame itself; the SDK
// appends argument fragments by string concatenation, which is quadratic in
// the argument size.
func withoutToolCallDeltas(chunk openai.ChatCompletionChunk) openai.ChatCompletionChunk {
	choices := make([]openai.ChatCompletionChunkChoice, len(chunk.Choices))
	copy(choices, chunk.Choices)
	for i := range choices {
		choices[i].Delta.ToolCalls = nil
	}
	chunk.Choices = choices
	return chunk
}

func ensureChatCompletionStreamIncludesUsage(params *openai.ChatCompletionNewParams) {
	if params == nil {
		return
	}
	params.StreamOptions.IncludeUsage = openai.Bool(true)
}

type streamToolCallAccumulator struct {
	calls []streamToolCallState
	// args buffers argument fragments per call. Appending each fragment to
	// streamToolCallState.Arguments would copy the whole string every time.
	args []*strings.Builder
}

// states returns the calls with their buffered arguments applied.
func (acc *streamToolCallAccumulator) states() []streamToolCallState {
	for i, builder := range acc.args {
		if builder != nil && i < len(acc.calls) {
			acc.calls[i].Arguments = builder.String()
		}
	}
	return acc.calls
}

type streamToolCallState struct {
	ID        string
	Type      string
	Name      string
	Arguments string
}

func (acc *streamToolCallAccumulator) addDelta(delta openai.ChatCompletionChunkChoiceDeltaToolCall) chat.ToolCallDelta {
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
		call.Type = string(delta.Type)
	}
	nameDelta := call.addNameDelta(delta.Function.Name)
	for len(acc.args) <= index {
		acc.args = append(acc.args, nil)
	}
	if acc.args[index] == nil {
		acc.args[index] = &strings.Builder{}
		acc.args[index].WriteString(call.Arguments)
	}
	acc.args[index].WriteString(delta.Function.Arguments)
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
	for _, call := range acc.states() {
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

// streamChoiceState is what the stream parser accumulates for one choice from
// every frame, including the ones the SDK accumulator drops: content, refusal,
// reasoning text, the latest ciphertext, the last finish reason, and tool
// calls with tolerant name and index handling.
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

// mergeStreamToolCalls merges the SDK accumulator's tool calls with the
// stream parser's, matching them by tool-call index: both lists are positioned
// by the delta index, with empty slots for indices not seen. The stream parser
// sees every frame, including ones the accumulator drops (for example after a
// changed chunk id), so its non-empty values win and the accumulator fills the
// rest. A call present in only one of the two lists is kept.
func mergeStreamToolCalls(sdk []openai.ChatCompletionMessageToolCallUnion, local []streamToolCallState) []chat.ToolCall {
	merged := make([]streamToolCallState, max(len(sdk), len(local)))
	for i := range merged {
		call := &merged[i]
		if i < len(sdk) {
			call.ID = sdk[i].ID
			call.Type = sdk[i].Type
			call.Name = sdk[i].Function.Name
			call.Arguments = sdk[i].Function.Arguments
		}
		if i >= len(local) {
			continue
		}
		if l := local[i]; l != (streamToolCallState{}) {
			if l.ID != "" {
				call.ID = l.ID
			}
			if l.Type != "" {
				call.Type = l.Type
			}
			if l.Name != "" {
				call.Name = l.Name
			}
			call.Arguments = l.Arguments
		}
	}
	acc := streamToolCallAccumulator{calls: merged}
	return acc.toolCalls()
}

func expandStreamToolCallStates(calls []streamToolCallState, index int) []streamToolCallState {
	if index < len(calls) {
		return calls
	}
	next := make([]streamToolCallState, index+1)
	copy(next, calls)
	return next
}
