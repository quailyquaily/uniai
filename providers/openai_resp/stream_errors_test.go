package openairesp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/quailyquaily/uniai/chat"
)

type trackedStreamBody struct {
	io.Reader
	closed bool
}

func (b *trackedStreamBody) Close() error { b.closed = true; return nil }

type afterStreamReader struct{}

func (afterStreamReader) Read([]byte) (int, error) { return 0, errors.New("read past terminal event") }

func TestToResultFinishReasonPrecedence(t *testing.T) {
	text := `{"type":"message","content":[{"type":"output_text","text":""},{"type":"output_text","text":"hello"},{"type":"output_text","text":" world"}]}`
	tool := `{"type":"function_call","call_id":"call_1","name":"lookup","arguments":"{}"}`
	refusal := `{"type":"message","content":[{"type":"refusal","refusal":""}]}`
	for _, tc := range []struct{ name, status, extraOutput, finish string }{
		{name: "text", status: "completed", finish: "stop"},
		{name: "tool", status: "completed", extraOutput: "," + tool, finish: "tool_calls"},
		{name: "empty refusal", status: "completed", extraOutput: "," + refusal, finish: "content_filter"},
		{name: "refusal before tool", status: "completed", extraOutput: "," + refusal + "," + tool, finish: "content_filter"},
		{name: "refusal after tool", status: "completed", extraOutput: "," + tool + "," + refusal, finish: "content_filter"},
		{name: "missing status", extraOutput: "," + tool + "," + refusal},
		{name: "in progress", status: "in_progress", extraOutput: "," + tool + "," + refusal},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := []byte(`{"status":"` + tc.status + `","output":[` + text + tc.extraOutput + `]}`)
			var response wireResponse
			if err := json.Unmarshal(raw, &response); err != nil {
				t.Fatal(err)
			}
			result := toResult(&response, json.RawMessage(raw))
			if result.FinishReason != tc.finish {
				t.Fatalf("finish reason = %q, want %q", result.FinishReason, tc.finish)
			}
			if result.Text != "hello world" || len(result.Parts) != 2 || result.Parts[0].Text != "hello" || result.Parts[1].Text != " world" {
				t.Fatalf("unexpected text or parts: %+v", result)
			}
			if len(result.Messages) == 0 || result.Messages[0].Content != "hello world" || len(result.Messages[0].Parts) != 2 {
				t.Fatalf("unexpected messages: %+v", result.Messages)
			}
		})
	}
}

func TestResponseStreamCompletionStates(t *testing.T) {
	completed := "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_test\",\"status\":\"completed\",\"output\":[]}}\n\n"
	for _, tc := range []struct {
		name, stream, finish, wantErr string
		terminal                      bool
	}{
		{name: "completed", stream: completed, finish: "stop", terminal: true},
		{name: "tool call", stream: "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[{\"type\":\"function_call\",\"call_id\":\"call_1\",\"name\":\"lookup\",\"arguments\":\"{}\"}]}}\n\n", finish: "tool_calls", terminal: true},
		{name: "refusal", stream: "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"content\":[{\"type\":\"refusal\",\"refusal\":\"declined\"}]}]}}\n\n", finish: "content_filter", terminal: true},
		{name: "error event", stream: "data: {\"type\":\"error\",\"code\":\"server_error\",\"message\":\"Overloaded\"}\n\n" + completed, wantErr: "Overloaded"},
		{name: "failed", stream: "data: {\"type\":\"response.failed\",\"response\":{\"status\":\"failed\",\"error\":{\"message\":\"failed generation\"}}}\n\n", wantErr: "failed generation", terminal: true},
		{name: "incomplete", stream: "data: {\"type\":\"response.incomplete\",\"response\":{\"status\":\"incomplete\",\"incomplete_details\":{\"reason\":\"max_output_tokens\"}}}\n\n", wantErr: "max_output_tokens", terminal: true},
		{name: "early EOF", stream: "data: {\"type\":\"response.output_text.delta\",\"delta\":\"partial\"}\n\n", wantErr: "without a completed response"},
		{name: "empty", wantErr: "without a completed response"},
		{name: "invalid JSON", stream: "data: {bad}\n\n", wantErr: "invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var reader io.Reader = strings.NewReader(tc.stream)
			if tc.terminal {
				reader = io.MultiReader(reader, afterStreamReader{})
			}
			body := &trackedStreamBody{Reader: reader}
			var done []chat.StreamEvent
			result, err := consumeResponseStream(context.Background(), body, false, func(ev chat.StreamEvent) error {
				if ev.Done {
					done = append(done, ev)
				}
				return nil
			})
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) || result != nil || len(done) != 0 {
					t.Fatalf("result=%+v done=%+v err=%v, want %q", result, done, err, tc.wantErr)
				}
			} else if err != nil || result == nil || result.FinishReason != tc.finish || len(done) != 1 || done[0].FinishReason != tc.finish {
				t.Fatalf("result=%+v done=%+v err=%v, want %q", result, done, err, tc.finish)
			}
			if !body.closed {
				t.Error("response body was not closed")
			}
		})
	}
}

func TestResponseStreamPartialFunctionArgumentDeltasAndRawContract(t *testing.T) {
	sseData := strings.Join([]string{
		`data: {"type":"response.output_item.added","sequence_number":1,"output_index":0,"item":{"id":"fc_1","type":"function_call","status":"in_progress","call_id":"call_1","name":"lookup","arguments":""}}`,
		`data: {"type":"response.function_call_arguments.delta","sequence_number":2,"output_index":0,"item_id":"fc_1","delta":"{\"ci"}`,
		`data: {"type":"response.function_call_arguments.delta","sequence_number":3,"output_index":0,"item_id":"fc_1","delta":"ty\":\"To"}`,
		`data: {"type":"response.function_call_arguments.delta","sequence_number":4,"output_index":0,"item_id":"fc_1","delta":"kyo\"}"}`,
		`data: {"type":"response.completed","sequence_number":5,"response":{"id":"resp_partial","status":"completed","output":[]}}`,
	}, "\n\n") + "\n\n"

	body := &trackedStreamBody{Reader: strings.NewReader(sseData)}
	var chunks []string
	var rawEvents []json.RawMessage
	var doneRaw json.RawMessage
	result, err := consumeResponseStream(context.Background(), body, false, func(ev chat.StreamEvent) error {
		rawMsg, ok := ev.Raw.(json.RawMessage)
		if !ok || !json.Valid(rawMsg) {
			t.Fatalf("StreamEvent.Raw must be valid json.RawMessage, got %T (%v)", ev.Raw, ev.Raw)
		}
		if ev.Done {
			doneRaw = rawMsg
			return nil
		}
		rawEvents = append(rawEvents, rawMsg)
		if ev.ToolCallDelta != nil && ev.ToolCallDelta.ArgsChunk != "" {
			chunks = append(chunks, ev.ToolCallDelta.ArgsChunk)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("consumeResponseStream: %v", err)
	}
	if strings.Join(chunks, "") != `{"city":"Tokyo"}` {
		t.Fatalf("chunks = %q", chunks)
	}
	if len(result.ToolCalls) != 1 || result.ToolCalls[0].ID != "call_1" || result.ToolCalls[0].Function.Name != "lookup" || result.ToolCalls[0].Function.Arguments != `{"city":"Tokyo"}` {
		t.Fatalf("tool calls = %#v", result.ToolCalls)
	}
	if result.FinishReason != "tool_calls" {
		t.Fatalf("finish reason = %q, want tool_calls", result.FinishReason)
	}
	if len(rawEvents) != 5 {
		t.Fatalf("raw event count = %d, want 5", len(rawEvents))
	}
	resRaw, ok := result.Raw.(json.RawMessage)
	if !ok || string(resRaw) != `{"id":"resp_partial","status":"completed","output":[]}` || string(doneRaw) != string(resRaw) {
		t.Fatalf("Result.Raw=%q Done.Raw=%q", string(resRaw), string(doneRaw))
	}
}

func TestResponseStreamClosesOnCallbackErrorAndContextCancel(t *testing.T) {
	body := &trackedStreamBody{Reader: strings.NewReader("data: {\"type\":\"response.output_text.delta\",\"delta\":\"answer\"}\n\n")}
	want := errors.New("consumer stopped")
	_, err := consumeResponseStream(context.Background(), body, false, func(chat.StreamEvent) error { return want })
	if !errors.Is(err, want) || !body.closed {
		t.Fatalf("closed=%t err=%v", body.closed, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancelBody := &trackedStreamBody{Reader: strings.NewReader(
		"data: {\"type\":\"response.output_text.delta\",\"delta\":\"first\"}\n\n" +
			"data: {\"type\":\"response.output_text.delta\",\"delta\":\"second\"}\n\n",
	)}
	_, err = consumeResponseStream(ctx, cancelBody, false, func(chat.StreamEvent) error {
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) || !cancelBody.closed {
		t.Fatalf("cancel closed=%t err=%v", cancelBody.closed, err)
	}
}
