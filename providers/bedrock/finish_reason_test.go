package bedrock

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/quailyquaily/uniai/chat"
)

func TestChatPreservesCompletionStateForEvaluate(t *testing.T) {
	for _, tc := range []struct{ reason, kind, want string }{
		{"end_turn", "text", "stop"}, {"stop_sequence", "text", "stop"},
		{"max_tokens", "text", "length"}, {"model_context_window_exceeded", "text", "length"},
		{"refusal", "text", "content_filter"},
		{"tool_use", "text", "tool_calls"}, {"pause_turn", "text", "pause_turn"},
		{"", "text", ""}, {"", "tool_use", "tool_calls"},
	} {
		t.Run(tc.reason+tc.kind, func(t *testing.T) {
			body := fmt.Sprintf(`{"content":[{"type":%q,"text":"{}"}],"stop_reason":%q}`, tc.kind, tc.reason)
			p := New(Config{
				AwsKey:    "AKIAEXAMPLE",
				AwsSecret: "secret",
				ModelArn:  "anthropic.claude-sonnet-4-20250514-v1:0",
				HTTPClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": {"application/json"}},
						Body:       io.NopCloser(strings.NewReader(body)),
						Request:    r,
					}, nil
				})},
			})
			out, err := p.Chat(context.Background(), &chat.Request{Messages: []chat.Message{chat.User("judge")}})
			if err != nil || out.FinishReason != tc.want {
				t.Fatalf("result=%+v err=%v want=%s", out, err, tc.want)
			}
		})
	}

	p := New(Config{
		AwsKey:    "AKIAEXAMPLE",
		AwsSecret: "secret",
		ModelArn:  "global.anthropic.claude-opus-5-6",
		HTTPClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"content":[{"type":"text","text":"{"}],"stop_reason":"schema_enforcement_failed"}`)),
				Request:    r,
			}, nil
		})},
	})
	if out, err := p.Chat(context.Background(), &chat.Request{Messages: []chat.Message{chat.User("judge")}}); err == nil {
		t.Fatalf("expected schema_enforcement_failed error, got %+v", out)
	}
}
