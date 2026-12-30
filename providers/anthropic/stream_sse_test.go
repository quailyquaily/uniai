package anthropic

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/quailyquaily/uniai/chat"
)

type oneByteReader struct {
	data []byte
}

func (r *oneByteReader) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, io.EOF
	}
	if len(p) == 0 {
		return 0, nil
	}
	p[0] = r.data[0]
	r.data = r.data[1:]
	return 1, nil
}

type trackingStreamBody struct {
	firstChunk []byte
	sentFirst  bool
	extraReads int
	closed     bool
	nextErr    error
}

func (b *trackingStreamBody) Read(p []byte) (int, error) {
	if !b.sentFirst {
		b.sentFirst = true
		n := copy(p, b.firstChunk)
		if n < len(b.firstChunk) {
			b.firstChunk = b.firstChunk[n:]
			b.sentFirst = false
		}
		return n, nil
	}
	b.extraReads++
	if b.nextErr != nil {
		return 0, b.nextErr
	}
	return 0, errors.New("unexpected read after cancellation")
}

func (b *trackingStreamBody) Close() error {
	b.closed = true
	return nil
}

func TestChatStreamFragmentedCRLFCommentsAndMultilineMatchBaseline(t *testing.T) {
	baseline := strings.Join([]string{
		sseEvent("message_start", `{"type":"message_start","message":{"id":"msg_99","model":"claude-sonnet-4-6","usage":{"input_tokens":12}}}`),
		sseEvent("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`),
		sseEvent("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"plan"}}`),
		sseEvent("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig_99"}}`),
		sseEvent("content_block_stop", `{"type":"content_block_stop","index":0}`),
		sseEvent("content_block_start", `{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`),
		sseEvent("content_block_delta", `{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"Hi 🌍"}}`),
		sseEvent("content_block_stop", `{"type":"content_block_stop","index":1}`),
		sseEvent("content_block_start", `{"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"toolu_9","name":"lookup"}}`),
		sseEvent("content_block_delta", `{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"q\":\"ok\"}"}}`),
		sseEvent("content_block_stop", `{"type":"content_block_stop","index":2}`),
		sseEvent("message_delta", `{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":7}}`),
		sseEvent("message_stop", `{"type":"message_stop"}`),
	}, "")

	// Same logical stream with CRLF, keep-alive comments, ignored id/retry fields,
	// and a multiline JSON data event.
	decorated := ": keep-alive\r\n\r\n" +
		"id: 1\r\nretry: 1000\r\nevent: message_start\r\n" +
		"data: {\"type\":\"message_start\",\r\n" +
		"data: \"message\":{\"id\":\"msg_99\",\"model\":\"claude-sonnet-4-6\",\"usage\":{\"input_tokens\":12}}}\r\n\r\n" +
		strings.ReplaceAll(strings.Join([]string{
			sseEvent("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`),
			sseEvent("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"plan"}}`),
			sseEvent("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig_99"}}`),
			sseEvent("content_block_stop", `{"type":"content_block_stop","index":0}`),
			": mid-stream comment\n\n",
			sseEvent("content_block_start", `{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`),
			sseEvent("content_block_delta", `{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"Hi 🌍"}}`),
			sseEvent("content_block_stop", `{"type":"content_block_stop","index":1}`),
			sseEvent("content_block_start", `{"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"toolu_9","name":"lookup"}}`),
			sseEvent("content_block_delta", `{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"q\":\"ok\"}"}}`),
			sseEvent("content_block_stop", `{"type":"content_block_stop","index":2}`),
			sseEvent("message_delta", `{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":7}}`),
			sseEvent("message_stop", `{"type":"message_stop"}`),
		}, ""), "\n", "\r\n")

	run := func(r io.Reader) (*chat.Result, []chat.StreamEvent) {
		var events []chat.StreamEvent
		res, err := (&Provider{}).chatStream(r, true, func(ev chat.StreamEvent) error {
			// Clear Raw before comparison because multiline JSON has an embedded newline in raw JSON bytes.
			ev.Raw = nil
			if ev.Usage != nil {
				u := *ev.Usage
				ev.Usage = &u
			}
			events = append(events, ev)
			return nil
		})
		if err != nil {
			t.Fatalf("chatStream failed: %v", err)
		}
		return res, events
	}

	wantRes, wantEvents := run(strings.NewReader(baseline))
	gotRes, gotEvents := run(&oneByteReader{data: []byte(decorated)})

	if !reflect.DeepEqual(gotEvents, wantEvents) {
		t.Fatalf("event sequence mismatch:\ngot:  %#v\nwant: %#v", gotEvents, wantEvents)
	}
	if !reflect.DeepEqual(gotRes, wantRes) {
		t.Fatalf("result mismatch:\ngot:  %#v\nwant: %#v", gotRes, wantRes)
	}
}

func TestChatStreamTruncatedReadErrorAndLargePayload(t *testing.T) {
	t.Run("undispatched message_stop at EOF fails", func(t *testing.T) {
		stream := sseEvent("message_start", `{"type":"message_start","message":{"model":"claude-sonnet-4-6","usage":{"input_tokens":1}}}`) +
			sseEvent("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}`) +
			"event: message_stop\ndata: {\"type\":\"message_stop\"}\n" // missing blank line
		done := false
		_, err := (&Provider{}).chatStream(strings.NewReader(stream), false, func(ev chat.StreamEvent) error {
			done = done || ev.Done
			return nil
		})
		if err == nil || !strings.Contains(err.Error(), "message_stop") || done {
			t.Fatalf("done=%t err=%v, want message_stop error", done, err)
		}
	})

	t.Run("mid-line truncated EOF fails", func(t *testing.T) {
		stream := sseEvent("message_start", `{"type":"message_start","message":{"model":"claude-sonnet-4-6","usage":{"input_tokens":1}}}`) +
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\""
		done := false
		_, err := (&Provider{}).chatStream(strings.NewReader(stream), false, func(ev chat.StreamEvent) error {
			done = done || ev.Done
			return nil
		})
		if err == nil || !strings.Contains(err.Error(), "message_stop") || done {
			t.Fatalf("done=%t err=%v, want message_stop error", done, err)
		}
	})

	t.Run("underlying read error propagates", func(t *testing.T) {
		readErr := errors.New("upstream connection reset")
		body := &trackingStreamBody{
			firstChunk: []byte(sseEvent("message_start", `{"type":"message_start","message":{"model":"claude-sonnet-4-6","usage":{"input_tokens":1}}}`)),
			nextErr:    readErr,
		}
		done := false
		_, err := (&Provider{}).chatStream(body, false, func(ev chat.StreamEvent) error {
			done = done || ev.Done
			return nil
		})
		if !errors.Is(err, readErr) || done {
			t.Fatalf("done=%t err=%v, want %v", done, err, readErr)
		}
	})

	t.Run("large >64KiB delta line succeeds", func(t *testing.T) {
		bigText := strings.Repeat("A", 200*1024)
		stream := strings.Join([]string{
			sseEvent("message_start", `{"type":"message_start","message":{"model":"claude-sonnet-4-6","usage":{"input_tokens":5}}}`),
			sseEvent("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`),
			sseEvent("content_block_delta", fmt.Sprintf(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":%q}}`, bigText)),
			sseEvent("content_block_stop", `{"type":"content_block_stop","index":0}`),
			sseEvent("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":10}}`),
			sseEvent("message_stop", `{"type":"message_stop"}`),
		}, "")
		res, err := (&Provider{}).chatStream(strings.NewReader(stream), false, func(chat.StreamEvent) error { return nil })
		if err != nil {
			t.Fatalf("large stream failed: %v", err)
		}
		if res.Text != bigText {
			t.Fatalf("large text length = %d, want %d", len(res.Text), len(bigText))
		}
	})
}

func TestChatCallbackCancellationStopsReadsAndClosesBody(t *testing.T) {
	firstChunk := sseEvent("message_start", `{"type":"message_start","message":{"model":"claude-sonnet-4-6","usage":{"input_tokens":2}}}`) +
		sseEvent("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`) +
		sseEvent("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"stop-now"}}`)

	body := &trackingStreamBody{firstChunk: []byte(firstChunk)}
	p := New(Config{
		APIKey:       "test-key",
		APIBase:      "https://api.anthropic.com/v1",
		DefaultModel: "claude-sonnet-4-6",
		HTTPClient: &http.Client{
			Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
					Body:       body,
				}, nil
			}),
		},
	})

	cancelErr := errors.New("caller cancelled stream")
	_, err := p.Chat(context.Background(), &chat.Request{
		Messages: []chat.Message{chat.User("hello")},
		Options: chat.Options{
			OnStream: func(ev chat.StreamEvent) error {
				if ev.Delta != "" {
					return cancelErr
				}
				return nil
			},
		},
	})
	if !errors.Is(err, cancelErr) {
		t.Fatalf("err = %v, want %v", err, cancelErr)
	}
	if !body.closed {
		t.Fatal("expected response body to be closed on callback cancellation")
	}
	if body.extraReads != 0 {
		t.Fatalf("expected 0 reads after callback cancellation, got %d", body.extraReads)
	}
}
