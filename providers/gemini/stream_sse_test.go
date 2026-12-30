package gemini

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

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestChatStreamFragmentedCRLFCommentsAndMultilineMatchBaseline(t *testing.T) {
	chunks := []string{
		`{"modelVersion":"gemini-2.5-pro","candidates":[{"content":{"parts":[{"thought":true,"text":"think "}]}}]}`,
		`{"candidates":[{"content":{"parts":[{"thought":true,"text":"more","thoughtSignature":"sig_t"}]}}]}`,
		`{"candidates":[{"content":{"parts":[{"text":"Hello 🌍 "}]}}]}`,
		`{"candidates":[{"content":{"parts":[{"thoughtSignature":"sig_call","functionCall":{"name":"lookup","args":{"q":"go"}}},{"text":"done"}]}}]}`,
		`{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":4,"cachedContentTokenCount":1,"candidatesTokenCount":5,"totalTokenCount":11,"thoughtsTokenCount":2}}`,
	}

	var baselineBuilder strings.Builder
	for _, c := range chunks {
		baselineBuilder.WriteString("data: ")
		baselineBuilder.WriteString(c)
		baselineBuilder.WriteString("\n\n")
	}

	// Decorate with CRLF, comments, ignored fields, multiline data JSON, and [DONE].
	decorated := ": keep-alive\r\n\r\n" +
		"id: 1\r\nretry: 500\r\n" +
		"data: {\"modelVersion\":\"gemini-2.5-pro\",\r\n" +
		"data: \"candidates\":[{\"content\":{\"parts\":[{\"thought\":true,\"text\":\"think \"}]}}]}\r\n\r\n" +
		"data: " + chunks[1] + "\r\n\r\n" +
		": heartbeat\r\n\r\n" +
		"data: " + chunks[2] + "\r\n\r\n" +
		"data: " + chunks[3] + "\r\n\r\n" +
		"data: " + chunks[4] + "\r\n\r\n" +
		"data: [DONE]\r\n\r\n"

	run := func(r io.Reader) (*chat.Result, []chat.StreamEvent) {
		var events []chat.StreamEvent
		res, err := (&Provider{}).chatStream(r, "gemini-2.5-pro", true, func(ev chat.StreamEvent) error {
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
		res.Raw = nil
		return res, events
	}

	wantRes, wantEvents := run(strings.NewReader(baselineBuilder.String()))
	gotRes, gotEvents := run(&oneByteReader{data: []byte(decorated)})

	if !reflect.DeepEqual(gotEvents, wantEvents) {
		t.Fatalf("event sequence mismatch:\ngot:  %#v\nwant: %#v", gotEvents, wantEvents)
	}
	if !reflect.DeepEqual(gotRes, wantRes) {
		t.Fatalf("result mismatch:\ngot:  %#v\nwant: %#v", gotRes, wantRes)
	}
}

func TestChatStreamTruncatedReadErrorAndLargePayload(t *testing.T) {
	t.Run("undispatched finish chunk at EOF fails", func(t *testing.T) {
		stream := "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"partial\"}]}}]}\n\n" +
			"data: {\"candidates\":[{\"finishReason\":\"STOP\"}]}\n" // missing blank line
		done := false
		_, err := (&Provider{}).chatStream(strings.NewReader(stream), "gemini-2.5-pro", false, func(ev chat.StreamEvent) error {
			done = done || ev.Done
			return nil
		})
		if err == nil || !strings.Contains(err.Error(), "finish reason") || done {
			t.Fatalf("done=%t err=%v, want finish reason error", done, err)
		}
	})

	t.Run("mid-line truncated EOF fails", func(t *testing.T) {
		stream := "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"partial\""
		done := false
		_, err := (&Provider{}).chatStream(strings.NewReader(stream), "gemini-2.5-pro", false, func(ev chat.StreamEvent) error {
			done = done || ev.Done
			return nil
		})
		if err == nil || !strings.Contains(err.Error(), "finish reason") || done {
			t.Fatalf("done=%t err=%v, want finish reason error", done, err)
		}
	})

	t.Run("underlying read error propagates", func(t *testing.T) {
		readErr := errors.New("upstream connection reset")
		body := &trackingStreamBody{
			firstChunk: []byte("data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"hi\"}]}}]}\n\n"),
			nextErr:    readErr,
		}
		done := false
		_, err := (&Provider{}).chatStream(body, "gemini-2.5-pro", false, func(ev chat.StreamEvent) error {
			done = done || ev.Done
			return nil
		})
		if !errors.Is(err, readErr) || done {
			t.Fatalf("done=%t err=%v, want %v", done, err, readErr)
		}
	})

	t.Run("large >64KiB data line succeeds", func(t *testing.T) {
		bigText := strings.Repeat("G", 200*1024)
		stream := fmt.Sprintf("data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":%q}]},\"finishReason\":\"STOP\"}]}\n\n", bigText)
		res, err := (&Provider{}).chatStream(strings.NewReader(stream), "gemini-2.5-pro", false, func(chat.StreamEvent) error { return nil })
		if err != nil {
			t.Fatalf("large stream failed: %v", err)
		}
		if res.Text != bigText {
			t.Fatalf("large text length = %d, want %d", len(res.Text), len(bigText))
		}
	})
}

func TestChatCallbackCancellationStopsReadsAndClosesBody(t *testing.T) {
	firstChunk := "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"stop-now\"}]}}]}\n\n"
	body := &trackingStreamBody{firstChunk: []byte(firstChunk)}

	p, err := New(Config{
		APIKey:       "test-key",
		BaseURL:      "https://generativelanguage.googleapis.com",
		DefaultModel: "gemini-2.5-pro",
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
	if err != nil {
		t.Fatalf("new provider: %v", err)
	}

	cancelErr := errors.New("caller cancelled stream")
	_, err = p.Chat(context.Background(), &chat.Request{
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
