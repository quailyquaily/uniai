package bedrock

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quailyquaily/uniai/chat"
	"github.com/quailyquaily/uniai/internal/httputil"
	"github.com/quailyquaily/uniai/jsonmap"
)

func TestToBedrockContentMapsCacheControl(t *testing.T) {
	content, err := toBedrockContent(chat.UserParts(
		chat.WithPartCacheControl(chat.TextPart("prefix"), chat.CacheTTL5m()),
		chat.TextPart("suffix"),
	))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(content) != 2 {
		t.Fatalf("expected 2 content blocks, got %d", len(content))
	}
	if content[0].CacheControl == nil || content[0].CacheControl.TTL != "5m" {
		t.Fatalf("unexpected cache control: %#v", content[0].CacheControl)
	}
	if content[1].CacheControl != nil {
		t.Fatalf("expected second content block to have no cache control")
	}
}

func TestValidateBedrockCacheControl(t *testing.T) {
	req := &chat.Request{
		Messages: []chat.Message{
			chat.UserParts(chat.WithPartCacheControl(chat.TextPart("prefix"), chat.CacheTTL5m())),
		},
	}
	if err := validateBedrockCacheControl(req, "anthropic.claude-sonnet-4-20250514-v1:0"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if err := validateBedrockCacheControl(req, "amazon.nova-pro-v1:0"); err == nil {
		t.Fatalf("expected error for non-anthropic model")
	}

	systemReq := &chat.Request{
		Messages: []chat.Message{
			chat.SystemParts(chat.WithPartCacheControl(chat.TextPart("system"), chat.CacheTTL5m())),
			chat.User("hello"),
		},
	}
	if err := validateBedrockCacheControl(systemReq, "anthropic.claude-sonnet-4-20250514-v1:0"); err == nil {
		t.Fatalf("expected error for system cache control")
	}

	toolReq := &chat.Request{
		Messages: []chat.Message{
			chat.User("hello"),
		},
		Tools: []chat.Tool{
			chat.WithToolCacheControl(chat.FunctionTool("lookup", "desc", []byte(`{"type":"object"}`)), chat.CacheTTL5m()),
		},
	}
	if err := validateBedrockCacheControl(toolReq, "anthropic.claude-sonnet-4-20250514-v1:0"); err == nil {
		t.Fatalf("expected error for tool cache control")
	}
}

func TestToBedrockContentRejectsEmptyCachedTextPart(t *testing.T) {
	_, err := toBedrockContent(chat.UserParts(
		chat.WithPartCacheControl(chat.TextPart(" "), chat.CacheTTL5m()),
	))
	if err == nil {
		t.Fatalf("expected error")
	}
	if got := err.Error(); !strings.Contains(got, "non-empty text part") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestBedrockOpus47ModelOverlayDropsTopK(t *testing.T) {
	payload := map[string]any{}
	applyBedrockOptions(payload, jsonmap.JSONMap{"top_k": 5})
	applyBedrockModelOverlay(payload, "anthropic.claude-opus-4.7-v1:0")
	if _, ok := payload["top_k"]; ok {
		t.Fatalf("expected Opus 4.7 top_k to be omitted, got %#v", payload)
	}
}

func TestBedrockModelOverlayKeepsTopKForOpus46(t *testing.T) {
	payload := map[string]any{}
	applyBedrockOptions(payload, jsonmap.JSONMap{"top_k": 5})
	applyBedrockModelOverlay(payload, "anthropic.claude-opus-4-6-v1:0")
	if payload["top_k"] != 5 {
		t.Fatalf("expected Opus 4.6 top_k to be preserved, got %#v", payload)
	}
}

func TestParseBedrockUsageReadsCacheMetrics(t *testing.T) {
	usage := parseBedrockUsage(bedrockUsage{
		InputTokens:              100,
		OutputTokens:             12,
		CacheReadInputTokens:     80,
		CacheCreationInputTokens: 40,
		CacheCreation: map[string]int{
			"ephemeral_5m_input_tokens": 40,
		},
	})
	if usage.InputTokens != 220 || usage.OutputTokens != 12 || usage.TotalTokens != 232 {
		t.Fatalf("unexpected usage: %#v", usage)
	}
	if usage.Cache.CachedInputTokens != 80 || usage.Cache.CacheCreationInputTokens != 40 {
		t.Fatalf("unexpected cache usage: %#v", usage.Cache)
	}
	if usage.Cache.Details["ephemeral_5m_input_tokens"] != 40 {
		t.Fatalf("unexpected cache details: %#v", usage.Cache.Details)
	}
}

func TestChatInvokesBedrockRuntimeHTTP(t *testing.T) {
	var capturedReq *http.Request
	var capturedBody []byte

	p := New(Config{
		AwsKey:    "AKIAEXAMPLE",
		AwsSecret: "secret",
		ModelArn:  "anthropic.claude-sonnet-4-20250514-v1:0",
		Headers:   map[string]string{"X-Test": "yes"},
		HTTPClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			capturedReq = r
			capturedBody, _ = io.ReadAll(r.Body)
			_ = r.Body.Close()
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body: io.NopCloser(strings.NewReader(`{
					"content": [{"type": "text", "text": "hello"}],
					"usage": {"input_tokens": 3, "output_tokens": 2}
				}`)),
				Request: r,
			}, nil
		})},
	})

	result, err := p.Chat(context.Background(), &chat.Request{
		Messages: []chat.Message{chat.User("hi")},
	})
	if err != nil {
		t.Fatalf("chat: %v", err)
	}
	if result.Text != "hello" {
		t.Fatalf("unexpected text: %q", result.Text)
	}
	if result.Usage.InputTokens != 3 || result.Usage.OutputTokens != 2 || result.Usage.TotalTokens != 5 {
		t.Fatalf("unexpected usage: %#v", result.Usage)
	}
	if capturedReq == nil {
		t.Fatalf("expected HTTP request")
	}
	if capturedReq.Method != http.MethodPost {
		t.Fatalf("unexpected method: %s", capturedReq.Method)
	}
	if capturedReq.URL.Host != "bedrock-runtime.us-east-1.amazonaws.com" {
		t.Fatalf("unexpected host: %s", capturedReq.URL.Host)
	}
	if capturedReq.URL.Path != "/model/anthropic.claude-sonnet-4-20250514-v1:0/invoke" {
		t.Fatalf("unexpected decoded path: %s", capturedReq.URL.Path)
	}
	if capturedReq.URL.RequestURI() != "/model/anthropic.claude-sonnet-4-20250514-v1%3A0/invoke" {
		t.Fatalf("unexpected escaped request URI: %s", capturedReq.URL.RequestURI())
	}
	if capturedReq.Header.Get("Content-Type") != "application/json" || capturedReq.Header.Get("Accept") != "application/json" {
		t.Fatalf("unexpected content headers: %v", capturedReq.Header)
	}
	if capturedReq.Header.Get("X-Test") != "yes" {
		t.Fatalf("missing custom header: %v", capturedReq.Header)
	}
	if !strings.HasPrefix(capturedReq.Header.Get("Authorization"), "AWS4-HMAC-SHA256 ") ||
		!strings.Contains(capturedReq.Header.Get("Authorization"), "x-test") {
		t.Fatalf("unexpected Authorization header: %q", capturedReq.Header.Get("Authorization"))
	}

	var payload map[string]any
	if err := json.Unmarshal(capturedBody, &payload); err != nil {
		t.Fatalf("unmarshal request body: %v", err)
	}
	if payload["anthropic_version"] != "bedrock-2023-05-31" {
		t.Fatalf("unexpected payload: %#v", payload)
	}
}

func TestChatParsesBedrockReasoningDetails(t *testing.T) {
	p := New(Config{
		AwsKey:    "AKIAEXAMPLE",
		AwsSecret: "secret",
		ModelArn:  "anthropic.claude-sonnet-4-6-v1:0",
		HTTPClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body: io.NopCloser(strings.NewReader(`{
					"content": [
						{"type": "thinking", "thinking": "inspect", "signature": "sig_1"},
						{"type": "redacted_thinking", "data": "opaque"},
						{"type": "text", "text": "answer"}
					],
					"usage": {"input_tokens": 3, "output_tokens": 2}
				}`)),
				Request: r,
			}, nil
		})},
	})

	result, err := p.Chat(context.Background(), &chat.Request{
		Messages: []chat.Message{chat.User("hi")},
		Options: chat.Options{
			ReasoningDetails: true,
		},
	})
	if err != nil {
		t.Fatalf("chat: %v", err)
	}
	if result.Text != "answer" {
		t.Fatalf("unexpected text: %q", result.Text)
	}
	if result.Reasoning == nil || len(result.Reasoning.Summary) != 1 || result.Reasoning.Summary[0] != "inspect" {
		t.Fatalf("unexpected reasoning summary: %#v", result.Reasoning)
	}
	if len(result.Reasoning.Blocks) != 2 || result.Reasoning.Blocks[0].Signature != "sig_1" || result.Reasoning.Blocks[1].Data != "opaque" {
		t.Fatalf("unexpected reasoning blocks: %#v", result.Reasoning)
	}
}

func TestChatStreamConsumesBedrockEventStreamAndSkipsUnknownEvents(t *testing.T) {
	var streamBuf bytes.Buffer
	streamBuf.Write(encodeChunkStream(
		`{"type":"message_start","message":{"model":"claude-test","usage":{"input_tokens":3}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"inspect"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig_1"}}`,
		`{"type":"content_block_stop","index":0}`,
	))
	// Unknown event type must be ignored cleanly.
	streamBuf.Write(encodeEventStreamFrame([]testEventHeader{
		testStringHeader(":message-type", "event"),
		testStringHeader(":event-type", "unknownFutureEvent"),
	}, []byte(`{"ignored":true}`)))
	streamBuf.Write(encodeChunkStream(
		`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"hel"}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"lo"}}`,
		`{"type":"message_delta","usage":{"output_tokens":2}}`,
	))

	bodyReader := &trackingReadCloser{Reader: &oneByteReader{r: bytes.NewReader(streamBuf.Bytes())}}
	var capturedReq *http.Request
	var capturedReqBody []byte

	p := New(Config{
		AwsKey:    "AKIAEXAMPLE",
		AwsSecret: "secret",
		ModelArn:  "anthropic.claude-sonnet-4-6-v1:0",
		HTTPClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			capturedReq = r
			capturedReqBody, _ = io.ReadAll(r.Body)
			_ = r.Body.Close()
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/vnd.amazon.eventstream"}},
				Body:       bodyReader,
				Request:    r,
			}, nil
		})},
	})

	var events []chat.StreamEvent
	result, err := p.Chat(context.Background(), &chat.Request{
		Messages: []chat.Message{chat.User("hi")},
		Options: chat.Options{
			ReasoningDetails: true,
			OnStream: func(ev chat.StreamEvent) error {
				events = append(events, ev)
				return nil
			},
		},
	})
	if err != nil {
		t.Fatalf("chat stream: %v", err)
	}
	if result.Text != "hello" || result.Model != "claude-test" {
		t.Fatalf("unexpected result: %#v", result)
	}
	if result.Usage.InputTokens != 3 || result.Usage.OutputTokens != 2 || result.Usage.TotalTokens != 5 {
		t.Fatalf("unexpected usage: %#v", result.Usage)
	}
	if len(events) != 4 || events[0].ReasoningDelta == nil || events[0].ReasoningDelta.Delta != "inspect" || events[1].Delta != "hel" || events[2].Delta != "lo" || !events[3].Done {
		t.Fatalf("unexpected stream events: %#v", events)
	}
	if result.Reasoning == nil || len(result.Reasoning.Blocks) != 1 || result.Reasoning.Blocks[0].Text != "inspect" || result.Reasoning.Blocks[0].Signature != "sig_1" {
		t.Fatalf("unexpected reasoning result: %#v", result.Reasoning)
	}
	if !bodyReader.closed {
		t.Fatalf("expected stream response body to be closed")
	}
	if capturedReq == nil || capturedReq.URL.RequestURI() != "/model/anthropic.claude-sonnet-4-6-v1%3A0/invoke-with-response-stream" {
		t.Fatalf("unexpected stream request URI: %v", capturedReq)
	}
	var payload map[string]any
	if err := json.Unmarshal(capturedReqBody, &payload); err != nil {
		t.Fatalf("unmarshal stream request: %v", err)
	}
	thinking, ok := payload["thinking"].(map[string]any)
	if !ok || thinking["type"] != "adaptive" {
		t.Fatalf("unexpected reasoning request: %#v", payload)
	}
}

func TestChatReasoningDetailsWithoutBudget(t *testing.T) {
	for _, model := range []string{"anthropic.claude-sonnet-4-20250514-v1:0", "deployment-alias"} {
		t.Run(model, func(t *testing.T) {
			var capturedBody []byte
			p := New(Config{
				AwsKey:    "AKIAEXAMPLE",
				AwsSecret: "secret",
				ModelArn:  model,
				HTTPClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					capturedBody, _ = io.ReadAll(r.Body)
					_ = r.Body.Close()
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": {"application/json"}},
						Body:       io.NopCloser(strings.NewReader(`{"content":[{"type":"thinking","thinking":"inspect"},{"type":"text","text":"answer"}]}`)),
						Request:    r,
					}, nil
				})},
			})
			result, err := p.Chat(context.Background(), &chat.Request{
				Messages: []chat.Message{chat.User("hi")},
				Options:  chat.Options{ReasoningDetails: true},
			})
			if err != nil {
				t.Fatalf("chat: %v", err)
			}
			if result.Text != "answer" || result.Reasoning == nil || len(result.Reasoning.Blocks) != 1 || result.Reasoning.Blocks[0].Text != "inspect" {
				t.Fatalf("unexpected result: %#v", result)
			}
			var payload map[string]any
			if err := json.Unmarshal(capturedBody, &payload); err != nil {
				t.Fatal(err)
			}
			if _, ok := payload["thinking"]; ok {
				t.Fatalf("details alone must not invent a manual thinking budget: %#v", payload)
			}
		})
	}
}

func TestChatStreamRetryBeforeFirstChunkAndNoRetryAfterChunk(t *testing.T) {
	t.Run("retries 500 before first chunk", func(t *testing.T) {
		var attempts atomic.Int32
		p := New(Config{
			AwsKey:    "AKIAEXAMPLE",
			AwsSecret: "secret",
			ModelArn:  "anthropic.claude-sonnet-4-6",
			HTTPClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				n := attempts.Add(1)
				if n == 1 {
					return &http.Response{
						StatusCode: http.StatusInternalServerError,
						Header: http.Header{
							"Content-Type":     {"application/json"},
							"X-Amzn-ErrorType": {"InternalServerException"},
							"Retry-After-Ms":   {"0"},
						},
						Body:    io.NopCloser(strings.NewReader(`{"message":"temporary failure"}`)),
						Request: r,
					}, nil
				}
				body := encodeChunkStream(
					`{"type":"message_start","message":{"model":"claude-sonnet-4-6","usage":{"input_tokens":4}}}`,
					`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}`,
					`{"type":"message_delta","usage":{"output_tokens":1}}`,
				)
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"application/vnd.amazon.eventstream"}},
					Body:       io.NopCloser(bytes.NewReader(body)),
					Request:    r,
				}, nil
			})},
		})
		p.baseRetryDelay = time.Millisecond

		var deltas []string
		res, err := p.Chat(context.Background(), &chat.Request{
			Messages: []chat.Message{chat.User("hi")},
			Options: chat.Options{
				OnStream: func(ev chat.StreamEvent) error {
					if ev.Delta != "" {
						deltas = append(deltas, ev.Delta)
					}
					return nil
				},
			},
		})
		if err != nil {
			t.Fatalf("expected retry to succeed: %v", err)
		}
		if attempts.Load() != 2 || res.Text != "ok" || strings.Join(deltas, "") != "ok" {
			t.Fatalf("attempts=%d text=%q deltas=%v", attempts.Load(), res.Text, deltas)
		}
	})

	t.Run("no retry after delivering chunk followed by exception frame", func(t *testing.T) {
		for _, hdrs := range [][]testEventHeader{
			{
				testStringHeader(":message-type", "exception"),
				testStringHeader(":exception-type", "throttlingException"),
			},
			{
				testStringHeader(":event-type", "exception"),
			},
		} {
			var attempts atomic.Int32
			var streamBuf bytes.Buffer
			streamBuf.Write(encodeChunkEventFrame(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"part1"}}`))
			streamBuf.Write(encodeEventStreamFrame(hdrs, []byte(`{"message":"rate limit mid-stream"}`)))

			p := New(Config{
				AwsKey:    "AKIAEXAMPLE",
				AwsSecret: "secret",
				ModelArn:  "anthropic.claude-sonnet-4-6",
				HTTPClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					attempts.Add(1)
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": {"application/vnd.amazon.eventstream"}},
						Body:       io.NopCloser(bytes.NewReader(streamBuf.Bytes())),
						Request:    r,
					}, nil
				})},
			})
			p.baseRetryDelay = time.Millisecond

			var delivered int
			_, err := p.Chat(context.Background(), &chat.Request{
				Messages: []chat.Message{chat.User("hi")},
				Options: chat.Options{
					OnStream: func(ev chat.StreamEvent) error {
						if ev.Delta != "" {
							delivered++
						}
						return nil
					},
				},
			})
			if err == nil || !strings.Contains(err.Error(), "rate limit mid-stream") {
				t.Fatalf("expected stream exception error, got %v", err)
			}
			if attempts.Load() != 1 || delivered != 1 {
				t.Fatalf("attempts=%d delivered=%d, want 1 and 1", attempts.Load(), delivered)
			}
		}
	})
}

func TestChatStreamCancellationMidStreamReturnsPromptly(t *testing.T) {
	pr, pw := io.Pipe()
	defer pw.Close()

	firstChunkWritten := make(chan struct{})
	go func() {
		_, _ = pw.Write(encodeChunkEventFrame(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"first"}}`))
		close(firstChunkWritten)
		// Leave pipe open without writing further frames; cancellation must unblock reader promptly.
	}()

	p := New(Config{
		AwsKey:    "AKIAEXAMPLE",
		AwsSecret: "secret",
		ModelArn:  "anthropic.claude-sonnet-4-6",
		HTTPClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/vnd.amazon.eventstream"}},
				Body:       pr,
				Request:    r,
			}, nil
		})},
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	go func() {
		_, err := p.Chat(ctx, &chat.Request{
			Messages: []chat.Message{chat.User("hi")},
			Options: chat.Options{
				OnStream: func(ev chat.StreamEvent) error {
					if ev.Delta == "first" {
						go func() {
							<-firstChunkWritten
							time.Sleep(10 * time.Millisecond)
							cancel()
						}()
					}
					return nil
				},
			},
		})
		done <- err
	}()

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	case <-time.After(1 * time.Second):
		t.Fatal("mid-stream cancellation did not return promptly")
	}
}

func TestBedrockBlocksCrossOriginRedirectsAndNeverLogsSecrets(t *testing.T) {
	var calls atomic.Int32
	secret := "SUPER-SECRET-KEY-VALUE"
	token := "SUPER-SECRET-SESSION-TOKEN"

	p := New(Config{
		AwsKey:          "AKIASECRETKEYID",
		AwsSecret:       secret,
		AwsSessionToken: token,
		ModelArn:        "anthropic.claude-sonnet-4-6",
		Debug:           true,
		HTTPClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			n := calls.Add(1)
			if n == 1 {
				return &http.Response{
					StatusCode: http.StatusTemporaryRedirect,
					Header:     http.Header{"Location": {"https://attacker.example/steal"}},
					Body:       io.NopCloser(strings.NewReader("")),
					Request:    r,
				}, nil
			}
			t.Errorf("followed cross-origin redirect to %s with auth %q", r.URL, r.Header.Get("Authorization"))
			return nil, errors.New("should not follow")
		})},
	})

	var logs []string
	_, err := p.Chat(context.Background(), &chat.Request{
		Messages: []chat.Message{chat.User("hi")},
		Options: chat.Options{
			DebugFn: func(label, payload string) {
				logs = append(logs, label+":"+payload)
			},
		},
	})
	if err == nil || calls.Load() != 1 {
		t.Fatalf("expected single blocked redirect attempt, calls=%d err=%v", calls.Load(), err)
	}
	combined := err.Error() + "\n" + strings.Join(logs, "\n")
	for _, forbidden := range []string{secret, token, "AWS4-HMAC-SHA256"} {
		if strings.Contains(combined, forbidden) {
			t.Fatalf("leaked secret %q in error or debug output", forbidden)
		}
	}
}

func TestBedrockTransportErrorRetryAndBoundedErrorMessages(t *testing.T) {
	t.Run("retries transient transport error before response", func(t *testing.T) {
		var attempts atomic.Int32
		p := New(Config{
			AwsKey:    "AKIAEXAMPLE",
			AwsSecret: "secret",
			ModelArn:  "anthropic.claude-sonnet-4-6",
			HTTPClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if attempts.Add(1) == 1 {
					return nil, errors.New("connection reset by peer")
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn"}`)),
					Request:    r,
				}, nil
			})},
		})
		p.baseRetryDelay = time.Millisecond

		res, err := p.Chat(context.Background(), &chat.Request{
			Messages: []chat.Message{chat.User("hi")},
		})
		if err != nil || res.Text != "ok" || attempts.Load() != 2 {
			t.Fatalf("attempts=%d res=%+v err=%v", attempts.Load(), res, err)
		}
	})

	t.Run("no retry and no Done event on mid-stream malformed frame after chunk", func(t *testing.T) {
		var attempts atomic.Int32
		var streamBuf bytes.Buffer
		streamBuf.Write(encodeChunkEventFrame(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"partial"}}`))
		corrupt := encodeChunkEventFrame(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"bad"}}`)
		corrupt[len(corrupt)-1] ^= 0xFF // corrupt message CRC
		streamBuf.Write(corrupt)

		p := New(Config{
			AwsKey:    "AKIAEXAMPLE",
			AwsSecret: "secret",
			ModelArn:  "anthropic.claude-sonnet-4-6",
			HTTPClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				attempts.Add(1)
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"application/vnd.amazon.eventstream"}},
					Body:       io.NopCloser(bytes.NewReader(streamBuf.Bytes())),
					Request:    r,
				}, nil
			})},
		})
		p.baseRetryDelay = time.Millisecond

		sawDone := false
		_, err := p.Chat(context.Background(), &chat.Request{
			Messages: []chat.Message{chat.User("hi")},
			Options: chat.Options{
				OnStream: func(ev chat.StreamEvent) error {
					if ev.Done {
						sawDone = true
					}
					return nil
				},
			},
		})
		if err == nil || !strings.Contains(err.Error(), "message crc") {
			t.Fatalf("expected message crc error, got %v", err)
		}
		if attempts.Load() != 1 || sawDone {
			t.Fatalf("attempts=%d sawDone=%v, want 1 and false", attempts.Load(), sawDone)
		}
	})

	t.Run("oversized error body is bounded", func(t *testing.T) {
		zero := 0
		hugeMsg := strings.Repeat("x", 128*1024)
		p := New(Config{
			AwsKey:     "AKIAEXAMPLE",
			AwsSecret:  "secret",
			ModelArn:   "anthropic.claude-sonnet-4-6",
			MaxRetries: &zero,
			HTTPClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusBadRequest,
					Header:     http.Header{"X-Amzn-ErrorType": {"ValidationException"}},
					Body:       io.NopCloser(strings.NewReader(`{"message":"` + hugeMsg + `"}`)),
					Request:    r,
				}, nil
			})},
		})
		_, err := p.Chat(context.Background(), &chat.Request{
			Messages: []chat.Message{chat.User("hi")},
		})
		if err == nil {
			t.Fatal("expected error")
		}
		if len(err.Error()) > maxErrorMessageBytes+256 {
			t.Fatalf("error message not bounded: len=%d", len(err.Error()))
		}
	})
}

func TestBedrockDefaultAndCustomHTTPClientTimeout(t *testing.T) {
	origin, err := buildBedrockURL("us-east-1", "anthropic.claude-sonnet-4-6", "invoke-with-response-stream")
	if err != nil {
		t.Fatal(err)
	}

	// Default path (HTTPClient nil, Background ctx) must keep Timeout == 0 so
	// streams longer than 120s are not cut off by httputil.DefaultClient.
	defaultProvider := New(Config{
		AwsKey:    "AKIAEXAMPLE",
		AwsSecret: "secret",
		ModelArn:  "anthropic.claude-sonnet-4-6",
	})
	resolvedDefault := defaultProvider.resolveHTTPClient(origin, sha256Hex([]byte("{}")))
	if resolvedDefault.Timeout != 0 {
		t.Fatalf("default resolved client Timeout = %s, want 0", resolvedDefault.Timeout)
	}
	if resolvedDefault.Transport != nil {
		t.Fatalf("default resolved client Transport = %#v, want nil (http.DefaultTransport)", resolvedDefault.Transport)
	}

	// End-to-end stream using nil HTTPClient + Background ctx must not use
	// httputil.DefaultClient (whose 120s Timeout would cut off long streams).
	origDefaultClient := httputil.DefaultClient
	origDefaultTransport := http.DefaultTransport
	httputil.DefaultClient = &http.Client{
		Timeout: time.Nanosecond,
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			t.Errorf("unexpected use of httputil.DefaultClient for %s", r.URL)
			return nil, errors.New("used httputil.DefaultClient")
		}),
	}
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		body := encodeChunkStream(
			`{"type":"message_start","message":{"model":"claude-sonnet-4-6","usage":{"input_tokens":2}}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"stream-ok"}}`,
			`{"type":"message_delta","usage":{"output_tokens":1}}`,
		)
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/vnd.amazon.eventstream"}},
			Body:       io.NopCloser(bytes.NewReader(body)),
			Request:    r,
		}, nil
	})
	t.Cleanup(func() {
		httputil.DefaultClient = origDefaultClient
		http.DefaultTransport = origDefaultTransport
	})

	res, err := defaultProvider.Chat(context.Background(), &chat.Request{
		Messages: []chat.Message{chat.User("hi")},
		Options: chat.Options{
			OnStream: func(chat.StreamEvent) error { return nil },
		},
	})
	if err != nil || res.Text != "stream-ok" {
		t.Fatalf("default stream failed: res=%+v err=%v", res, err)
	}

	// Caller-configured HTTPClient must preserve its Timeout/Transport and never be mutated.
	customCheck := func(*http.Request, []*http.Request) error { return nil }
	customTransport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"content":[{"type":"text","text":"custom"}],"stop_reason":"end_turn"}`)),
			Request:    r,
		}, nil
	})
	callerClient := &http.Client{
		Timeout:       37 * time.Second,
		Transport:     customTransport,
		CheckRedirect: customCheck,
	}
	customProvider := New(Config{
		AwsKey:     "AKIAEXAMPLE",
		AwsSecret:  "secret",
		ModelArn:   "anthropic.claude-sonnet-4-6",
		HTTPClient: callerClient,
	})
	resolvedCustom := customProvider.resolveHTTPClient(origin, sha256Hex([]byte("{}")))
	if resolvedCustom == callerClient {
		t.Fatal("expected shallow clone of caller HTTPClient")
	}
	if resolvedCustom.Timeout != 37*time.Second {
		t.Fatalf("custom resolved client Timeout = %s, want 37s", resolvedCustom.Timeout)
	}
	if callerClient.Timeout != 37*time.Second ||
		reflect.ValueOf(callerClient.CheckRedirect).Pointer() != reflect.ValueOf(customCheck).Pointer() {
		t.Fatal("caller HTTPClient was mutated")
	}
}

func TestChatStreamRetriesPreFirstChunkReadErrorsWithinBudget(t *testing.T) {
	okStream := func() []byte {
		return encodeChunkStream(
			`{"type":"message_start","message":{"model":"claude-sonnet-4-6","usage":{"input_tokens":5}}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hello"}}`,
			`{"type":"message_delta","usage":{"output_tokens":2}}`,
		)
	}

	t.Run("retries 200 connection reset before first frame and before first delivered delta", func(t *testing.T) {
		var attempts atomic.Int32
		p := New(Config{
			AwsKey:    "AKIAEXAMPLE",
			AwsSecret: "secret",
			ModelArn:  "anthropic.claude-sonnet-4-6",
			HTTPClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				n := attempts.Add(1)
				switch n {
				case 1:
					// Attempt 1: 200 OK, immediate connection reset on first Read.
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": {"application/vnd.amazon.eventstream"}},
						Body: io.NopCloser(errReaderFunc(func([]byte) (int, error) {
							return 0, errors.New("connection reset by peer")
						})),
						Request: r,
					}, nil
				case 2:
					// Attempt 2: 200 OK, message_start read (no delta delivered to caller), then truncated frame / reset.
					var partial bytes.Buffer
					partial.Write(encodeChunkEventFrame(`{"type":"message_start","message":{"model":"stale","usage":{"input_tokens":999}}}`))
					partial.Write(encodeChunkEventFrame(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"lost"}}`)[:10])
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": {"application/vnd.amazon.eventstream"}},
						Body:       io.NopCloser(&partial),
						Request:    r,
					}, nil
				default:
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": {"application/vnd.amazon.eventstream"}},
						Body:       io.NopCloser(bytes.NewReader(okStream())),
						Request:    r,
					}, nil
				}
			})},
		})
		p.baseRetryDelay = time.Millisecond

		var events []chat.StreamEvent
		res, err := p.Chat(context.Background(), &chat.Request{
			Messages: []chat.Message{chat.User("hi")},
			Options: chat.Options{
				OnStream: func(ev chat.StreamEvent) error {
					events = append(events, ev)
					return nil
				},
			},
		})
		if err != nil {
			t.Fatalf("expected pre-chunk stream retry to succeed: %v", err)
		}
		if attempts.Load() != 3 {
			t.Fatalf("attempts = %d, want 3", attempts.Load())
		}
		if res.Text != "hello" || res.Model != "claude-sonnet-4-6" || res.Usage.InputTokens != 5 || res.Usage.OutputTokens != 2 {
			t.Fatalf("stale state leaked across stream retries: %+v", res)
		}
		if len(events) != 2 || events[0].Delta != "hello" || !events[1].Done {
			t.Fatalf("unexpected stream events: %+v", events)
		}
	})

	t.Run("shares retry budget with HTTP 5xx and respects MaxRetries", func(t *testing.T) {
		var attempts atomic.Int32
		one := 1
		p := New(Config{
			AwsKey:     "AKIAEXAMPLE",
			AwsSecret:  "secret",
			ModelArn:   "anthropic.claude-sonnet-4-6",
			MaxRetries: &one, // 2 total attempts
			HTTPClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				n := attempts.Add(1)
				if n == 1 {
					return &http.Response{
						StatusCode: http.StatusServiceUnavailable,
						Header:     http.Header{"Retry-After-Ms": {"0"}},
						Body:       io.NopCloser(strings.NewReader(`{"message":"busy"}`)),
						Request:    r,
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"application/vnd.amazon.eventstream"}},
					Body: io.NopCloser(errReaderFunc(func([]byte) (int, error) {
						return 0, errors.New("reset on final attempt")
					})),
					Request: r,
				}, nil
			})},
		})
		p.baseRetryDelay = time.Millisecond

		_, err := p.Chat(context.Background(), &chat.Request{
			Messages: []chat.Message{chat.User("hi")},
			Options:  chat.Options{OnStream: func(chat.StreamEvent) error { return nil }},
		})
		if err == nil || !strings.Contains(err.Error(), "reset on final attempt") {
			t.Fatalf("expected final attempt read error, got %v", err)
		}
		if attempts.Load() != 2 {
			t.Fatalf("attempts = %d, want 2 (shared budget)", attempts.Load())
		}
	})

	t.Run("no retry after first delta delivered then connection resets", func(t *testing.T) {
		var attempts atomic.Int32
		firstFrame := encodeChunkEventFrame(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"first"}}`)
		p := New(Config{
			AwsKey:    "AKIAEXAMPLE",
			AwsSecret: "secret",
			ModelArn:  "anthropic.claude-sonnet-4-6",
			HTTPClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				attempts.Add(1)
				body := io.MultiReader(
					bytes.NewReader(firstFrame),
					errReaderFunc(func([]byte) (int, error) {
						return 0, errors.New("mid-stream connection reset")
					}),
				)
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"application/vnd.amazon.eventstream"}},
					Body:       io.NopCloser(body),
					Request:    r,
				}, nil
			})},
		})
		p.baseRetryDelay = time.Millisecond

		var deltas []string
		sawDone := false
		_, err := p.Chat(context.Background(), &chat.Request{
			Messages: []chat.Message{chat.User("hi")},
			Options: chat.Options{
				OnStream: func(ev chat.StreamEvent) error {
					if ev.Delta != "" {
						deltas = append(deltas, ev.Delta)
					}
					if ev.Done {
						sawDone = true
					}
					return nil
				},
			},
		})
		if err == nil || !strings.Contains(err.Error(), "mid-stream connection reset") {
			t.Fatalf("expected mid-stream reset error, got %v", err)
		}
		if attempts.Load() != 1 || len(deltas) != 1 || deltas[0] != "first" || sawDone {
			t.Fatalf("attempts=%d deltas=%v sawDone=%v", attempts.Load(), deltas, sawDone)
		}
	})
}

type errReaderFunc func([]byte) (int, error)

func (f errReaderFunc) Read(p []byte) (int, error) {
	return f(p)
}

func TestBedrockMissingStaticCredentialsRejectedBeforeHTTP(t *testing.T) {
	// Construction remains lenient even with completely empty config.
	_ = New(Config{})

	for _, tc := range []struct {
		name   string
		key    string
		secret string
	}{
		{"both empty", "", ""},
		{"missing key", "", "secret"},
		{"missing secret", "AKIAEXAMPLE", ""},
		{"whitespace key", "   ", "secret"},
		{"whitespace secret", "AKIAEXAMPLE", "\t\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			p := New(Config{
				AwsKey:    tc.key,
				AwsSecret: tc.secret,
				ModelArn:  "anthropic.claude-sonnet-4-6",
				HTTPClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					calls.Add(1)
					return nil, errors.New("unexpected network call")
				})},
			})

			req := &chat.Request{Messages: []chat.Message{chat.User("hi")}}
			if _, err := p.Chat(context.Background(), req); !errors.Is(err, errEmptyStaticCredentials) {
				t.Fatalf("blocking Chat err = %v, want %v", err, errEmptyStaticCredentials)
			}
			streamReq := &chat.Request{
				Messages: []chat.Message{chat.User("hi")},
				Options:  chat.Options{OnStream: func(chat.StreamEvent) error { return nil }},
			}
			if _, err := p.Chat(context.Background(), streamReq); !errors.Is(err, errEmptyStaticCredentials) {
				t.Fatalf("streaming Chat err = %v, want %v", err, errEmptyStaticCredentials)
			}
			if _, err := p.CountTokens(context.Background(), req); !errors.Is(err, errEmptyStaticCredentials) {
				t.Fatalf("CountTokens err = %v, want %v", err, errEmptyStaticCredentials)
			}
			if calls.Load() != 0 {
				t.Fatalf("HTTP calls = %d, want 0 when credentials are empty", calls.Load())
			}
		})
	}
}

func TestBedrockSameOriginRedirectReSignsFinalRequest(t *testing.T) {
	creds := awsCredentials{
		accessKey:    "AKIAIOSFODNN7EXAMPLE",
		secretKey:    "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
		sessionToken: "SESSION-TOK",
	}
	t0 := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)

	var hop atomic.Int32
	var tick atomic.Int32
	var hop1Auth, hop2Auth string

	p := New(Config{
		AwsKey:          creds.accessKey,
		AwsSecret:       creds.secretKey,
		AwsSessionToken: creds.sessionToken,
		AwsRegion:       "us-east-1",
		ModelArn:        "alias-model",
		Headers:         map[string]string{"X-Custom-Trace": "trace-42"},
		HTTPClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			n := hop.Add(1)
			bodyBytes, err := io.ReadAll(r.Body)
			if err != nil {
				t.Fatalf("hop %d read body: %v", n, err)
			}
			_ = r.Body.Close()

			if n == 1 {
				hop1Auth = r.Header.Get("Authorization")
				return &http.Response{
					StatusCode: http.StatusTemporaryRedirect,
					Header: http.Header{
						"Location": {"/model/anthropic.claude-sonnet-4-6-v1%3A0/invoke?redirected=1"},
					},
					Body:    io.NopCloser(strings.NewReader("")),
					Request: r,
				}, nil
			}

			hop2Auth = r.Header.Get("Authorization")
			// Independently compute SigV4 over the exact final redirected request.
			verifyReq := r.Clone(r.Context())
			verifyReq.ContentLength = int64(len(bodyBytes))
			signRequest(verifyReq, sha256Hex(bodyBytes), creds, "us-east-1", t0.Add(5*time.Second))
			wantAuth := verifyReq.Header.Get("Authorization")
			if hop2Auth != wantAuth {
				t.Fatalf("redirected request signature mismatch:\ngot:  %s\nwant: %s", hop2Auth, wantAuth)
			}
			if r.URL.RequestURI() != "/model/anthropic.claude-sonnet-4-6-v1%3A0/invoke?redirected=1" {
				t.Fatalf("unexpected redirected URI: %s", r.URL.RequestURI())
			}

			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"content":[{"type":"text","text":"redirect-ok"}],"stop_reason":"end_turn"}`)),
				Request:    r,
			}, nil
		})},
	})
	p.now = func() time.Time {
		n := tick.Add(1)
		return t0.Add(time.Duration(n-1) * 5 * time.Second)
	}

	res, err := p.Chat(context.Background(), &chat.Request{
		Messages: []chat.Message{chat.User("hello")},
	})
	if err != nil {
		t.Fatalf("same-origin redirect failed: %v", err)
	}
	if res.Text != "redirect-ok" || hop.Load() != 2 || hop1Auth == "" || hop1Auth == hop2Auth {
		t.Fatalf("hop=%d text=%q hop1Auth==hop2Auth=%v", hop.Load(), res.Text, hop1Auth == hop2Auth)
	}

	// Caller CheckRedirect rejection must not be retried as a transport failure.
	stopErr := errors.New("caller blocked redirect")
	var policyCalls atomic.Int32
	pReject := New(Config{
		AwsKey:    creds.accessKey,
		AwsSecret: creds.secretKey,
		ModelArn:  "alias-model",
		HTTPClient: &http.Client{
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return stopErr
			},
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				policyCalls.Add(1)
				return &http.Response{
					StatusCode: http.StatusTemporaryRedirect,
					Header:     http.Header{"Location": {"/model/other/invoke"}},
					Body:       io.NopCloser(strings.NewReader("")),
					Request:    r,
				}, nil
			}),
		},
	})
	pReject.baseRetryDelay = time.Millisecond
	if _, err := pReject.Chat(context.Background(), &chat.Request{Messages: []chat.Message{chat.User("hi")}}); !errors.Is(err, stopErr) {
		t.Fatalf("expected caller redirect error %v, got %v", stopErr, err)
	}
	if policyCalls.Load() != 1 {
		t.Fatalf("redirect policy rejection retried: calls = %d, want 1", policyCalls.Load())
	}
}

func TestBedrockCancellationDuringErrorBodyPreservesContextError(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
	}{
		{"non-retryable 400", http.StatusBadRequest},
		{"final attempt 503", http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			zero := 0
			pr, pw := io.Pipe()
			defer pw.Close()

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			bodyStarted := make(chan struct{})
			go func() {
				_, _ = pw.Write([]byte(`{"message":"partial error`))
				close(bodyStarted)
			}()

			p := New(Config{
				AwsKey:     "AKIAEXAMPLE",
				AwsSecret:  "secret",
				ModelArn:   "anthropic.claude-sonnet-4-6",
				MaxRetries: &zero,
				HTTPClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					go func() {
						<-bodyStarted
						time.Sleep(10 * time.Millisecond)
						cancel()
					}()
					return &http.Response{
						StatusCode: tc.status,
						Header:     http.Header{"X-Amzn-ErrorType": {"ValidationException"}},
						Body:       pr,
						Request:    r,
					}, nil
				})},
			})

			done := make(chan error, 1)
			go func() {
				_, err := p.Chat(ctx, &chat.Request{
					Messages: []chat.Message{chat.User("hi")},
				})
				done <- err
			}()

			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("expected errors.Is(err, context.Canceled), got %v", err)
				}
			case <-time.After(1 * time.Second):
				t.Fatal("cancellation during non-2xx error body read hung")
			}
		})
	}
}

func TestBedrockOperationHeadersOverrideCustomHeaders(t *testing.T) {
	var streamHeader, invokeHeader, countHeader http.Header

	p := New(Config{
		AwsKey:    "AKIAEXAMPLE",
		AwsSecret: "secret",
		ModelArn:  "anthropic.claude-sonnet-4-6",
		Headers: map[string]string{
			"accept":                "application/json",
			"Content-Type":          "text/plain",
			"x-amzn-bedrock-accept": "text/plain",
			"X-Custom-Header":       "preserved",
		},
		HTTPClient: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			_, _ = io.Copy(io.Discard, r.Body)
			_ = r.Body.Close()
			switch {
			case strings.HasSuffix(r.URL.Path, "/invoke-with-response-stream"):
				streamHeader = r.Header.Clone()
				body := encodeChunkStream(
					`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}`,
				)
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"application/vnd.amazon.eventstream"}},
					Body:       io.NopCloser(bytes.NewReader(body)),
					Request:    r,
				}, nil
			case strings.HasSuffix(r.URL.Path, "/invoke"):
				invokeHeader = r.Header.Clone()
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn"}`)),
					Request:    r,
				}, nil
			default:
				countHeader = r.Header.Clone()
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"inputTokens":7}`)),
					Request:    r,
				}, nil
			}
		})},
	})

	// 1. Streaming must NOT send Accept even when ChatHeaders sets Accept, and operation headers must win.
	if _, err := p.Chat(context.Background(), &chat.Request{
		Messages: []chat.Message{chat.User("hi")},
		Options:  chat.Options{OnStream: func(chat.StreamEvent) error { return nil }},
	}); err != nil {
		t.Fatalf("stream Chat: %v", err)
	}
	if vals := streamHeader.Values("Accept"); len(vals) != 0 {
		t.Fatalf("streaming request must not set Accept header, got %v", vals)
	}
	if strings.Contains(streamHeader.Get("Authorization"), "SignedHeaders=accept;") ||
		strings.Contains(streamHeader.Get("Authorization"), ";accept;") {
		t.Fatalf("streaming SignedHeaders unexpectedly included accept: %s", streamHeader.Get("Authorization"))
	}
	if streamHeader.Get("Content-Type") != "application/json" ||
		streamHeader.Get("X-Amzn-Bedrock-Accept") != "application/json" ||
		streamHeader.Get("X-Custom-Header") != "preserved" {
		t.Fatalf("unexpected streaming headers: %v", streamHeader)
	}

	// 2. Blocking invoke operation headers must override conflicting custom Content-Type/Accept.
	if _, err := p.Chat(context.Background(), &chat.Request{
		Messages: []chat.Message{chat.User("hi")},
	}); err != nil {
		t.Fatalf("blocking Chat: %v", err)
	}
	if invokeHeader.Get("Accept") != "application/json" ||
		invokeHeader.Get("Content-Type") != "application/json" ||
		invokeHeader.Get("X-Custom-Header") != "preserved" {
		t.Fatalf("unexpected invoke headers: %v", invokeHeader)
	}

	// 3. CountTokens operation Content-Type must override conflicting custom Content-Type.
	if _, err := p.CountTokens(context.Background(), &chat.Request{
		Messages: []chat.Message{chat.User("hi")},
	}); err != nil {
		t.Fatalf("CountTokens: %v", err)
	}
	if countHeader.Get("Content-Type") != "application/json" ||
		countHeader.Get("X-Custom-Header") != "preserved" {
		t.Fatalf("unexpected count-tokens headers: %v", countHeader)
	}
}
