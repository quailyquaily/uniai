package openairesp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/quailyquaily/uniai/chat"
)

func newRespErrorTestProvider(t *testing.T, handler http.HandlerFunc) *Provider {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	zero := 0
	p, err := New(Config{
		APIKey:       "sk-resp-secret-key",
		BaseURL:      srv.URL + "/v1",
		DefaultModel: "gpt-5.4",
		HTTPClient:   srv.Client(),
		MaxRetries:   &zero,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return p
}

func TestResponsesHTTPErrorContract(t *testing.T) {
	t.Run("blocking 400 JSON", func(t *testing.T) {
		p := newRespErrorTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"code":"unknown_parameter","message":"Unknown parameter: 'top_k'.","param":"top_k","type":"invalid_request_error","echo":"`+r.Header.Get("Authorization")+`"}}`)
		})

		_, err := p.Chat(context.Background(), &chat.Request{
			Messages: []chat.Message{chat.User("hello")},
		})
		var httpErr *chat.HTTPError
		if !errors.As(err, &httpErr) {
			t.Fatalf("expected *chat.HTTPError, got %v", err)
		}
		if httpErr.Provider != "openai_resp" ||
			httpErr.StatusCode != http.StatusBadRequest ||
			httpErr.Code != "unknown_parameter" ||
			httpErr.Param != "top_k" ||
			httpErr.Type != "invalid_request_error" ||
			httpErr.Message != "Unknown parameter: 'top_k'." {
			t.Fatalf("unexpected HTTPError: %+v", httpErr)
		}
		if !strings.Contains(string(httpErr.Body), `"param":"top_k"`) {
			t.Fatalf("expected Body detail, got %q", string(httpErr.Body))
		}
		if strings.Contains(err.Error(), "sk-resp-secret-key") || strings.Contains(err.Error(), "Bearer") {
			t.Fatalf("Error() leaked credential: %q", err.Error())
		}
	})

	t.Run("flat and string-error gateway JSON envelopes", func(t *testing.T) {
		for _, tc := range []struct {
			name, body, wantCode, wantMsg string
		}{
			{
				name:     "flat object with numeric code",
				body:     `{"code":422,"message":"flat gateway rejection","type":"gateway_error"}`,
				wantCode: "422",
				wantMsg:  "flat gateway rejection",
			},
			{
				name:    "string error field",
				body:    `{"error":"upstream gateway unavailable"}`,
				wantMsg: "upstream gateway unavailable",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				p := newRespErrorTestProvider(t, func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusBadGateway)
					_, _ = io.WriteString(w, tc.body)
				})
				_, err := p.Chat(context.Background(), &chat.Request{
					Messages: []chat.Message{chat.User("hello")},
				})
				var httpErr *chat.HTTPError
				if !errors.As(err, &httpErr) {
					t.Fatalf("expected *chat.HTTPError, got %v", err)
				}
				if httpErr.Code != tc.wantCode || httpErr.Message != tc.wantMsg || string(httpErr.Body) != tc.body {
					t.Fatalf("unexpected HTTPError: %+v", httpErr)
				}
			})
		}
	})

	t.Run("error Body capped at MaxHTTPErrorBodyBytes", func(t *testing.T) {
		oversized := `{"error":{"code":"oversized","message":"too big","pad":"` + strings.Repeat("A", chat.MaxHTTPErrorBodyBytes+2048) + `"}}`
		p := newRespErrorTestProvider(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, oversized)
		})
		_, err := p.Chat(context.Background(), &chat.Request{
			Messages: []chat.Message{chat.User("hello")},
		})
		var httpErr *chat.HTTPError
		if !errors.As(err, &httpErr) {
			t.Fatalf("expected *chat.HTTPError, got %v", err)
		}
		if len(httpErr.Body) != chat.MaxHTTPErrorBodyBytes {
			t.Fatalf("len(Body) = %d, want %d", len(httpErr.Body), chat.MaxHTTPErrorBodyBytes)
		}
		if !bytes.HasPrefix(httpErr.Body, []byte(`{"error":{"code":"oversized"`)) {
			t.Fatalf("unexpected Body prefix: %q", string(httpErr.Body[:40]))
		}
	})

	t.Run("gateway echoing Go http.Header map with featureless opaque keys", func(t *testing.T) {
		longTail := strings.Repeat("Q", 1024)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			echoHeader := http.Header{
				"Authorization": r.Header.Values("Authorization"),
				"X-Api-Key":     r.Header.Values("X-Api-Key"),
			}
			msgBytes, _ := json.Marshal(fmt.Sprintf("rejected %v %s", echoHeader, longTail))
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":{"code":"gateway_header_rejected","message":`+string(msgBytes)+`,"param":"reasoning.effort","type":"authentication_error"}}`)
		}))
		t.Cleanup(srv.Close)

		zero := 0
		p, err := New(Config{
			APIKey:       "opaque_gateway_key_123",
			BaseURL:      srv.URL + "/v1",
			DefaultModel: "gpt-5.4",
			Headers:      map[string]string{"X-Api-Key": "opaque_x_api_key_456"},
			HTTPClient:   srv.Client(),
			MaxRetries:   &zero,
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		for _, streaming := range []bool{false, true} {
			req := &chat.Request{Messages: []chat.Message{chat.User("hello")}}
			if streaming {
				req.Options.OnStream = func(chat.StreamEvent) error { return nil }
			}
			_, err := p.Chat(context.Background(), req)
			if err == nil {
				t.Fatalf("streaming=%t: expected error", streaming)
			}
			rendered := fmt.Sprintf("%v", err)
			for _, forbidden := range []string{"opaque_gateway_key_123", "opaque_x_api_key_456", "Bearer", "Authorization", "X-Api-Key", longTail} {
				if strings.Contains(rendered, forbidden) {
					t.Fatalf("streaming=%t: %%v leaked %q: %q", streaming, forbidden, rendered)
				}
			}
			if runes := utf8.RuneCountInString(rendered); runes > 600 {
				t.Fatalf("streaming=%t: rendered length %d runes exceeds bound", streaming, runes)
			}
			var httpErr *chat.HTTPError
			if !errors.As(err, &httpErr) {
				t.Fatalf("streaming=%t: expected *chat.HTTPError, got %T", streaming, err)
			}
			if httpErr.Param != "reasoning.effort" || !strings.Contains(httpErr.Message, "opaque_gateway_key_123") || !strings.Contains(httpErr.Message, "opaque_x_api_key_456") {
				t.Fatalf("streaming=%t: structured fields not preserved: %+v", streaming, httpErr)
			}
		}
	})

	t.Run("blocking 429 Retry-After and Retry-After-Ms", func(t *testing.T) {
		p := newRespErrorTestProvider(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Retry-After", "9")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":{"code":"rate_limit_exceeded","message":"Rate limit reached","type":"requests"}}`)
		})

		_, err := p.Chat(context.Background(), &chat.Request{
			Messages: []chat.Message{chat.User("hello")},
		})
		var httpErr *chat.HTTPError
		if !errors.As(err, &httpErr) || httpErr.Provider != "openai_resp" || httpErr.StatusCode != http.StatusTooManyRequests || httpErr.RetryAfter != "9" {
			t.Fatalf("unexpected 429 HTTPError: %+v (err=%v)", httpErr, err)
		}

		pMs := newRespErrorTestProvider(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Retry-After-Ms", "250")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":{"code":"rate_limit_exceeded","message":"Rate limit reached"}}`)
		})
		_, err = pMs.Chat(context.Background(), &chat.Request{
			Messages: []chat.Message{chat.User("hello")},
		})
		httpErr = nil
		if !errors.As(err, &httpErr) || httpErr.RetryAfter != "250ms" {
			t.Fatalf("unexpected Retry-After-Ms HTTPError: %+v (err=%v)", httpErr, err)
		}
	})

	t.Run("blocking non-JSON 500", func(t *testing.T) {
		const rawBody = "<html>500 Internal Server Error sk-resp-secret-key</html>"
		p := newRespErrorTestProvider(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, rawBody)
		})

		_, err := p.Chat(context.Background(), &chat.Request{
			Messages: []chat.Message{chat.User("hello")},
		})
		var httpErr *chat.HTTPError
		if !errors.As(err, &httpErr) {
			t.Fatalf("expected *chat.HTTPError, got %v", err)
		}
		if httpErr.Provider != "openai_resp" || httpErr.StatusCode != http.StatusInternalServerError || httpErr.Code != "" || httpErr.Param != "" {
			t.Fatalf("unexpected non-JSON 500 HTTPError: %+v", httpErr)
		}
		if string(httpErr.Body) != rawBody {
			t.Fatalf("Body = %q, want %q", string(httpErr.Body), rawBody)
		}
		if strings.Contains(err.Error(), "sk-resp-secret-key") || strings.Contains(err.Error(), "<html>") {
			t.Fatalf("Error() leaked Body/secret: %q", err.Error())
		}
	})

	t.Run("streaming 400 JSON", func(t *testing.T) {
		p := newRespErrorTestProvider(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"code":"invalid_value","message":"Unsupported reasoning effort","param":"reasoning.effort","type":"invalid_request_error"}}`)
		})

		_, err := p.Chat(context.Background(), &chat.Request{
			Messages: []chat.Message{chat.User("hello")},
			Options: chat.Options{
				OnStream: func(chat.StreamEvent) error { return nil },
			},
		})
		var httpErr *chat.HTTPError
		if !errors.As(err, &httpErr) {
			t.Fatalf("expected *chat.HTTPError, got %v", err)
		}
		if httpErr.Provider != "openai_resp" ||
			httpErr.StatusCode != http.StatusBadRequest ||
			httpErr.Code != "invalid_value" ||
			httpErr.Param != "reasoning.effort" {
			t.Fatalf("unexpected streaming HTTPError: %+v", httpErr)
		}
	})

	t.Run("mid-stream error event maps to HTTPError and keeps legacy substring", func(t *testing.T) {
		p := newRespErrorTestProvider(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"type\":\"error\",\"sequence_number\":1,\"code\":\"invalid_prompt\",\"param\":\"input\",\"message\":\"Prompt blocked mid-stream\"}\n\n")
		})

		_, err := p.Chat(context.Background(), &chat.Request{
			Messages: []chat.Message{chat.User("hello")},
			Options: chat.Options{
				OnStream: func(chat.StreamEvent) error { return nil },
			},
		})
		if err == nil {
			t.Fatal("expected stream error")
		}
		if !strings.Contains(err.Error(), "openai responses stream error") || !strings.Contains(err.Error(), "Prompt blocked mid-stream") {
			t.Fatalf("expected legacy stream error substring, got %q", err.Error())
		}
		var httpErr *chat.HTTPError
		if !errors.As(err, &httpErr) {
			t.Fatalf("expected *chat.HTTPError, got %v", err)
		}
		if httpErr.Provider != "openai_resp" ||
			httpErr.StatusCode != 0 ||
			httpErr.Code != "invalid_prompt" ||
			httpErr.Param != "input" ||
			httpErr.Message != "Prompt blocked mid-stream" ||
			httpErr.Body != nil {
			t.Fatalf("unexpected mid-stream HTTPError: %+v", httpErr)
		}
	})

	t.Run("200 response.failed and response.incomplete stay non-HTTPError", func(t *testing.T) {
		for _, tc := range []struct {
			name, body, want string
		}{
			{
				name: "failed",
				body: `{"id":"resp_fail","object":"response","status":"failed","error":{"code":"server_error","message":"generation failed"}}`,
				want: "generation failed",
			},
			{
				name: "incomplete",
				body: `{"id":"resp_inc","object":"response","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"}}`,
				want: "max_output_tokens",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				p := newRespErrorTestProvider(t, func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					_, _ = io.WriteString(w, tc.body)
				})

				_, err := p.Chat(context.Background(), &chat.Request{
					Messages: []chat.Message{chat.User("hello")},
				})
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("expected %s response error, got %v", tc.name, err)
				}
				var httpErr *chat.HTTPError
				if errors.As(err, &httpErr) {
					t.Fatalf("2xx %s must not match *chat.HTTPError: %+v", tc.name, httpErr)
				}
			})
		}
	})

	t.Run("context canceled is not HTTPError", func(t *testing.T) {
		p := newRespErrorTestProvider(t, func(_ http.ResponseWriter, r *http.Request) {
			<-r.Context().Done()
		})

		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := p.Chat(ctx, &chat.Request{
			Messages: []chat.Message{chat.User("hello")},
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		var httpErr *chat.HTTPError
		if errors.As(err, &httpErr) {
			t.Fatalf("context.Canceled must not match *chat.HTTPError: %+v", httpErr)
		}
	})

	t.Run("CountTokens 405, 501, 400 and invalid input_tokens", func(t *testing.T) {
		status := http.StatusMethodNotAllowed
		body := "method not allowed"
		p := newRespErrorTestProvider(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = io.WriteString(w, body)
		})

		for _, code := range []int{http.StatusMethodNotAllowed, http.StatusNotImplemented} {
			status = code
			_, err := p.CountTokens(context.Background(), &chat.Request{
				Messages: []chat.Message{chat.User("hello")},
			})
			if !errors.Is(err, chat.ErrTokenCountUnsupported) {
				t.Fatalf("expected ErrTokenCountUnsupported on %d, got %v", code, err)
			}
			var httpErr *chat.HTTPError
			if !errors.As(err, &httpErr) || httpErr.StatusCode != code {
				t.Fatalf("expected *chat.HTTPError(%d), got %+v (err=%v)", code, httpErr, err)
			}
		}

		status = http.StatusBadRequest
		body = `{"error":{"code":"invalid_value","param":"reasoning","message":"bad reasoning"}}`
		_, err := p.CountTokens(context.Background(), &chat.Request{
			Messages: []chat.Message{chat.User("hello")},
		})
		if errors.Is(err, chat.ErrTokenCountUnsupported) {
			t.Fatalf("400 must not match ErrTokenCountUnsupported: %v", err)
		}
		var httpErr *chat.HTTPError
		if !errors.As(err, &httpErr) || httpErr.Provider != "openai_resp" || httpErr.StatusCode != http.StatusBadRequest || httpErr.Param != "reasoning" {
			t.Fatalf("expected *chat.HTTPError(400) on CountTokens, got %+v (err=%v)", httpErr, err)
		}

		for _, badBody := range []string{`{}`, `{"input_tokens":-1}`} {
			status = http.StatusOK
			body = badBody
			_, err = p.CountTokens(context.Background(), &chat.Request{
				Messages: []chat.Message{chat.User("hello")},
			})
			if err == nil || !strings.Contains(err.Error(), "missing or invalid input_tokens") {
				t.Fatalf("body=%s: expected invalid input_tokens error, got %v", badBody, err)
			}
		}
	})
	t.Run("cross-origin redirect rejected on Chat and CountTokens", func(t *testing.T) {
		var calls atomic.Int32
		p, err := New(Config{
			APIKey:       "sk-resp-secret-key",
			BaseURL:      "https://api.openai.com/v1",
			DefaultModel: "gpt-6-sol",
			HTTPClient: &http.Client{Transport: countRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls.Add(1)
				if r.URL.Host != "api.openai.com" {
					t.Fatalf("leaked request to cross-origin host %s with Authorization=%q", r.URL.Host, r.Header.Get("Authorization"))
				}
				return &http.Response{
					StatusCode: http.StatusTemporaryRedirect,
					Header:     http.Header{"Location": {"https://evil.example/v1/responses"}},
					Body:       io.NopCloser(strings.NewReader("")),
					Request:    r,
				}, nil
			})},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.Chat(context.Background(), &chat.Request{Messages: []chat.Message{chat.User("hello")}}); err == nil {
			t.Fatal("expected cross-origin redirect rejection on Chat")
		}
		if calls.Load() != 1 {
			t.Fatalf("Chat calls = %d, want 1 (must not retry cross-origin redirect)", calls.Load())
		}
		calls.Store(0)
		if _, err := p.CountTokens(context.Background(), &chat.Request{Messages: []chat.Message{chat.User("hello")}}); err == nil {
			t.Fatal("expected cross-origin redirect rejection on CountTokens")
		}
		if calls.Load() != 1 {
			t.Fatalf("CountTokens calls = %d, want 1", calls.Load())
		}
	})
}

func TestResponsesRetryPolicy(t *testing.T) {
	t.Run("default retries replay request body and stop on non-retryable or x-should-retry false", func(t *testing.T) {
		for _, tc := range []struct {
			name          string
			status        int
			shouldRetry   string
			transportFail int
			maxRetries    *int
			wantAttempts  int32
			wantSuccess   bool
		}{
			{name: "nil MaxRetries defaults to 3 attempts on 503", status: http.StatusServiceUnavailable, wantAttempts: 3},
			{name: "408 retries", status: http.StatusRequestTimeout, wantAttempts: 3},
			{name: "409 retries", status: http.StatusConflict, wantAttempts: 3},
			{name: "429 retries", status: http.StatusTooManyRequests, wantAttempts: 3},
			{name: "400 does not retry", status: http.StatusBadRequest, wantAttempts: 1},
			{name: "x-should-retry false suppresses 503 retry", status: http.StatusServiceUnavailable, shouldRetry: "false", wantAttempts: 1},
			{name: "x-should-retry true retries 400", status: http.StatusBadRequest, shouldRetry: "true", wantAttempts: 3},
			{name: "transport failure retries then succeeds", transportFail: 2, wantAttempts: 3, wantSuccess: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var attempts atomic.Int32
				var bodies []string
				transport := countRoundTripFunc(func(r *http.Request) (*http.Response, error) {
					n := attempts.Add(1)
					b, err := io.ReadAll(r.Body)
					if err != nil {
						return nil, err
					}
					bodies = append(bodies, string(b))
					if int(n) <= tc.transportFail {
						return nil, errors.New("temporary connection reset")
					}
					if tc.wantSuccess {
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": {"application/json"}},
							Body:       io.NopCloser(strings.NewReader(`{"id":"resp_ok","status":"completed","model":"gpt-5.4","output":[{"type":"message","content":[{"type":"output_text","text":"recovered"}]}]}`)),
						}, nil
					}
					h := http.Header{"Content-Type": {"application/json"}, "Retry-After-Ms": {"1"}}
					if tc.shouldRetry != "" {
						h.Set("x-should-retry", tc.shouldRetry)
					}
					return &http.Response{
						StatusCode: tc.status,
						Header:     h,
						Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"fail"}}`)),
					}, nil
				})

				p, err := New(Config{
					APIKey:       "sk-test",
					DefaultModel: "gpt-5.4",
					HTTPClient:   &http.Client{Transport: transport},
					MaxRetries:   tc.maxRetries,
				})
				if err != nil {
					t.Fatal(err)
				}
				p.baseRetryDelay = time.Millisecond

				res, err := p.Chat(context.Background(), &chat.Request{
					Messages: []chat.Message{chat.User("hello retry")},
				})
				if tc.wantSuccess {
					if err != nil || res == nil || res.Text != "recovered" {
						t.Fatalf("expected recovery, got res=%+v err=%v", res, err)
					}
				} else if err == nil {
					t.Fatal("expected error")
				}
				if got := attempts.Load(); got != tc.wantAttempts {
					t.Fatalf("attempts = %d, want %d", got, tc.wantAttempts)
				}
				for i, body := range bodies {
					if i > 0 && body != bodies[0] {
						t.Fatalf("attempt %d body differed from attempt 0: %q vs %q", i, body, bodies[0])
					}
				}
			})
		}
	})

	t.Run("streaming retries before first event only and never after 200 stream starts", func(t *testing.T) {
		// 1. Pre-stream 503 retries and succeeds on attempt 2.
		var preAttempts atomic.Int32
		pPre, err := New(Config{
			APIKey:       "sk-test",
			DefaultModel: "gpt-5.4",
			HTTPClient: &http.Client{Transport: countRoundTripFunc(func(*http.Request) (*http.Response, error) {
				if preAttempts.Add(1) == 1 {
					return &http.Response{
						StatusCode: http.StatusServiceUnavailable,
						Header:     http.Header{"Content-Type": {"application/json"}, "Retry-After-Ms": {"1"}},
						Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"overloaded"}}`)),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"text/event-stream"}},
					Body: io.NopCloser(strings.NewReader(
						"data: {\"type\":\"response.output_text.delta\",\"delta\":\"hi\"}\n\n" +
							"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_ok\",\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"hi\"}]}]}}\n\n",
					)),
				}, nil
			})},
		})
		if err != nil {
			t.Fatal(err)
		}
		pPre.baseRetryDelay = time.Millisecond

		var deltas []string
		res, err := pPre.Chat(context.Background(), &chat.Request{
			Messages: []chat.Message{chat.User("hello")},
			Options: chat.Options{
				OnStream: func(ev chat.StreamEvent) error {
					if ev.Delta != "" {
						deltas = append(deltas, ev.Delta)
					}
					return nil
				},
			},
		})
		if err != nil || res == nil || res.Text != "hi" || preAttempts.Load() != 2 || strings.Join(deltas, "") != "hi" {
			t.Fatalf("preAttempts=%d deltas=%v res=%+v err=%v", preAttempts.Load(), deltas, res, err)
		}

		// 2. Mid-stream interruption after 200 OK never retries.
		var midAttempts atomic.Int32
		pMid, err := New(Config{
			APIKey:       "sk-test",
			DefaultModel: "gpt-5.4",
			HTTPClient: &http.Client{Transport: countRoundTripFunc(func(*http.Request) (*http.Response, error) {
				midAttempts.Add(1)
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"text/event-stream"}},
					Body:       io.NopCloser(strings.NewReader("data: {\"type\":\"response.output_text.delta\",\"delta\":\"partial\"}\n\n")),
				}, nil
			})},
		})
		if err != nil {
			t.Fatal(err)
		}
		pMid.baseRetryDelay = time.Millisecond
		_, err = pMid.Chat(context.Background(), &chat.Request{
			Messages: []chat.Message{chat.User("hello")},
			Options: chat.Options{
				OnStream: func(chat.StreamEvent) error { return nil },
			},
		})
		if err == nil || midAttempts.Load() != 1 {
			t.Fatalf("mid-stream failure retried: attempts=%d err=%v", midAttempts.Load(), err)
		}
	})

	t.Run("CountTokens is pinned to a single attempt regardless of MaxRetries", func(t *testing.T) {
		two := 2
		for _, mr := range []*int{nil, &two} {
			var attempts atomic.Int32
			p, err := New(Config{
				APIKey:       "sk-test",
				DefaultModel: "gpt-6-sol",
				MaxRetries:   mr,
				HTTPClient: &http.Client{Transport: countRoundTripFunc(func(*http.Request) (*http.Response, error) {
					attempts.Add(1)
					return &http.Response{
						StatusCode: http.StatusInternalServerError,
						Header:     http.Header{"Content-Type": {"application/json"}, "Retry-After-Ms": {"1"}},
						Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"server error"}}`)),
					}, nil
				})},
			})
			if err != nil {
				t.Fatal(err)
			}
			p.baseRetryDelay = time.Millisecond
			_, err = p.CountTokens(context.Background(), &chat.Request{
				Messages: []chat.Message{chat.User("hello")},
			})
			if err == nil || attempts.Load() != 1 {
				t.Fatalf("CountTokens attempts=%d err=%v", attempts.Load(), err)
			}
		}
	})
}
