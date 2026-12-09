package anthropic

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/quailyquaily/uniai/chat"
)

func sseEvents(events ...string) string {
	var b strings.Builder
	for _, event := range events {
		b.WriteString("data: " + event + "\n\n")
	}
	return b.String()
}

// A tool without arguments streams an empty partial_json. The stream must still
// complete, report {} like the blocking path, and keep replay content valid.
func TestChatStreamToolCallWithEmptyInput(t *testing.T) {
	stream := sseEvents(
		`{"type":"message_start","message":{"id":"m","model":"x","usage":{"input_tokens":1}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"t1","name":"now","input":{}}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":""}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":3}}`,
		`{"type":"message_stop"}`,
	)
	result, err := (&Provider{}).chatStream(strings.NewReader(stream), false, func(chat.StreamEvent) error { return nil })
	if err != nil {
		t.Fatalf("stream: %v", err)
	}
	if len(result.ToolCalls) != 1 || result.ToolCalls[0].Function.Arguments != "{}" {
		t.Fatalf("unexpected tool calls: %#v", result.ToolCalls)
	}
	var blocks []map[string]json.RawMessage
	if len(result.Messages) != 1 || json.Unmarshal(result.Messages[0].AnthropicContent, &blocks) != nil || len(blocks) != 1 {
		t.Fatalf("unexpected replay messages: %#v", result.Messages)
	}
	if string(blocks[0]["input"]) != "{}" {
		t.Fatalf("unexpected replay input: %s", blocks[0]["input"])
	}
}

func TestChatStreamReplayAccumulatesDeltasPerBlock(t *testing.T) {
	stream := sseEvents(
		`{"type":"message_start","message":{"id":"m","model":"x","usage":{"input_tokens":1}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":"A"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"b"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"c"}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"t1","name":"f","input":{}}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"a\""}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":":1}"}}`,
		`{"type":"content_block_stop","index":1}`,
		`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":3}}`,
		`{"type":"message_stop"}`,
	)
	result, err := (&Provider{}).chatStream(strings.NewReader(stream), false, func(chat.StreamEvent) error { return nil })
	if err != nil {
		t.Fatalf("stream: %v", err)
	}
	want := `[{"text":"Abc","type":"text"},{"id":"t1","input":{"a":1},"name":"f","type":"tool_use"}]`
	if got := string(result.Messages[0].AnthropicContent); got != want {
		t.Fatalf("replay content = %s, want %s", got, want)
	}
	if result.ToolCalls[0].Function.Arguments != `{"a":1}` {
		t.Fatalf("unexpected arguments: %q", result.ToolCalls[0].Function.Arguments)
	}
}

// Blocking and streaming must agree on how adjacent text blocks form Text.
func TestBlockingTextBlocksConcatenateLikeStream(t *testing.T) {
	var out anthropicResponse
	if err := json.Unmarshal([]byte(`{"id":"m","model":"x","stop_reason":"end_turn","content":[{"type":"text","text":"Hello "},{"type":"text","text":"World"}]}`), &out); err != nil {
		t.Fatal(err)
	}
	result, err := toResult(&out, false)
	if err != nil {
		t.Fatal(err)
	}
	if result.Text != "Hello World" {
		t.Fatalf("text = %q", result.Text)
	}
}
