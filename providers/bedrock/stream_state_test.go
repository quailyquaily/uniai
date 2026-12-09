package bedrock

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime/types"
	"github.com/quailyquaily/uniai/chat"
)

func streamChunk(payload string) types.ResponseStream {
	return &types.ResponseStreamMemberChunk{Value: types.PayloadPart{Bytes: []byte(payload)}}
}

func runBedrockStream(chunks ...types.ResponseStream) (*chat.Result, []chat.StreamEvent, error) {
	p := &Provider{
		client:   &fakeBedrockRuntimeClient{stream: newFakeBedrockResponseStream(chunks...)},
		modelArn: "anthropic.claude-sonnet-4-20250514-v1:0",
	}
	var events []chat.StreamEvent
	result, err := p.Chat(context.Background(), &chat.Request{
		Messages: []chat.Message{chat.User("hi")},
		Options:  chat.Options{OnStream: func(ev chat.StreamEvent) error { events = append(events, ev); return nil }},
	})
	return result, events, err
}

func TestChatStreamReportsFinishReason(t *testing.T) {
	result, events, err := runBedrockStream(
		streamChunk(`{"type":"message_start","message":{"model":"m","usage":{"input_tokens":3}}}`),
		streamChunk(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"partial"}}`),
		streamChunk(`{"type":"message_delta","delta":{"stop_reason":"max_tokens"},"usage":{"output_tokens":2}}`),
		streamChunk(`{"type":"message_stop"}`),
	)
	if err != nil {
		t.Fatal(err)
	}
	last := events[len(events)-1]
	if result.FinishReason != "length" || !last.Done || last.FinishReason != "length" {
		t.Fatalf("finish reason: result=%q done=%v event=%q", result.FinishReason, last.Done, last.FinishReason)
	}
}

func TestChatStreamRejectsIncompleteStreams(t *testing.T) {
	start := streamChunk(`{"type":"message_start","message":{"model":"m","usage":{"input_tokens":3}}}`)
	text := streamChunk(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"partial"}}`)
	cases := map[string][]types.ResponseStream{
		"truncated":   {start, text},
		"error event": {start, text, streamChunk(`{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`), streamChunk(`{"type":"message_stop"}`)},
		"malformed":   {start, streamChunk(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"b"`), streamChunk(`{"type":"message_stop"}`)},
	}
	for name, chunks := range cases {
		t.Run(name, func(t *testing.T) {
			result, events, err := runBedrockStream(chunks...)
			if err == nil {
				t.Fatalf("expected an error, got result %#v", result)
			}
			for _, ev := range events {
				if ev.Done {
					t.Fatal("Done must not be emitted for a failed stream")
				}
			}
		})
	}
}

func TestBuildRequestSerializesSamplingOptions(t *testing.T) {
	temperature, topP := 0.2, 0.9
	body, err := buildRequest(&chat.Request{
		Messages: []chat.Message{chat.User("hi")},
		Options:  chat.Options{Temperature: &temperature, TopP: &topP, Stop: []string{"END"}},
	}, "anthropic.claude-sonnet-4-20250514-v1:0", false)
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatal(err)
	}
	if payload["temperature"] != 0.2 || payload["top_p"] != 0.9 || !strings.Contains(string(body), `"stop_sequences":["END"]`) {
		t.Fatalf("sampling options missing: %s", body)
	}
}
