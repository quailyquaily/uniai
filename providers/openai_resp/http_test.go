package openairesp

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quailyquaily/uniai/chat"
	"github.com/quailyquaily/uniai/internal/httputil"
)

type wrappedRoundTripper struct {
	inner http.RoundTripper
}

func (w wrappedRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	return w.inner.RoundTrip(r)
}

func TestDefaultHTTPClientTimeoutSemanticsOnBlockingAndStreaming(t *testing.T) {
	stdTransport, ok := http.DefaultTransport.(*http.Transport)
	if !ok || stdTransport == nil {
		t.Fatalf("expected stdlib *http.Transport as http.DefaultTransport, got %T", http.DefaultTransport)
	}
	origHeaderTimeout := stdTransport.ResponseHeaderTimeout

	// Poison httputil.DefaultClient so any accidental fallback to its 120s
	// client fails immediately on either route.
	origHttputilClient := httputil.DefaultClient
	httputil.DefaultClient = &http.Client{
		Timeout: time.Nanosecond,
		Transport: countRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			t.Errorf("unexpected use of httputil.DefaultClient for %s %s", r.Method, r.URL)
			return nil, errors.New("used httputil.DefaultClient")
		}),
	}
	t.Cleanup(func() {
		httputil.DefaultClient = origHttputilClient
	})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/responses/input_tokens":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"input_tokens":7}`)
		case "/v1/responses":
			if strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w,
					"data: {\"type\":\"response.output_text.delta\",\"delta\":\"stream-ok\"}\n\n"+
						"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_s\",\"status\":\"completed\",\"model\":\"gpt-5.4\",\"output\":[{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"stream-ok\"}]}]}}\n\n",
				)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"id":"resp_b","status":"completed","model":"gpt-5.4","output":[{"type":"message","content":[{"type":"output_text","text":"block-ok"}]}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	zero := 0
	p, err := New(Config{
		APIKey:       "sk-default-timeout-test",
		BaseURL:      srv.URL + "/v1",
		DefaultModel: "gpt-5.4",
		MaxRetries:   &zero,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	var observed []*http.Client
	p.onRequestClient = func(c *http.Client) {
		observed = append(observed, c)
	}

	assertDefaultNoDeadlineClient := func(t *testing.T, label string, got *http.Client) *http.Transport {
		t.Helper()
		if got == nil {
			t.Fatalf("%s: observed nil *http.Client", label)
		}
		if got.Timeout != 0 {
			t.Fatalf("%s: effective client Timeout = %s, want 0", label, got.Timeout)
		}
		tr, ok := got.Transport.(*http.Transport)
		if !ok || tr == nil {
			t.Fatalf("%s: effective client Transport = %T, want non-nil *http.Transport", label, got.Transport)
		}
		if tr == stdTransport {
			t.Fatalf("%s: effective client reused http.DefaultTransport without cloning", label)
		}
		if tr.ResponseHeaderTimeout != 10*time.Minute {
			t.Fatalf("%s: effective Transport.ResponseHeaderTimeout = %s, want 10m", label, tr.ResponseHeaderTimeout)
		}
		if stdTransport.ResponseHeaderTimeout != origHeaderTimeout {
			t.Fatalf("%s: mutated http.DefaultTransport.ResponseHeaderTimeout to %s, want %s", label, stdTransport.ResponseHeaderTimeout, origHeaderTimeout)
		}
		return tr
	}

	// 1. Blocking Chat with no HTTPClient and no context deadline.
	blockRes, err := p.Chat(context.Background(), &chat.Request{
		Messages: []chat.Message{chat.User("hello blocking")},
	})
	if err != nil || blockRes == nil || blockRes.Text != "block-ok" {
		t.Fatalf("blocking Chat: res=%+v err=%v", blockRes, err)
	}
	if len(observed) != 1 {
		t.Fatalf("blocking observed %d clients, want 1", len(observed))
	}
	blockTransport := assertDefaultNoDeadlineClient(t, "blocking", observed[0])

	// 2. Streaming Chat with no HTTPClient and no context deadline.
	var streamed strings.Builder
	streamRes, err := p.Chat(context.Background(), &chat.Request{
		Messages: []chat.Message{chat.User("hello streaming")},
		Options: chat.Options{
			OnStream: func(ev chat.StreamEvent) error {
				streamed.WriteString(ev.Delta)
				return nil
			},
		},
	})
	if err != nil || streamRes == nil || streamRes.Text != "stream-ok" || streamed.String() != "stream-ok" {
		t.Fatalf("streaming Chat: res=%+v delta=%q err=%v", streamRes, streamed.String(), err)
	}
	if len(observed) != 2 {
		t.Fatalf("streaming observed %d clients, want 2", len(observed))
	}
	streamTransport := assertDefaultNoDeadlineClient(t, "streaming", observed[1])
	if streamTransport != blockTransport {
		t.Fatalf("expected blocking and streaming routes on the same Provider to share the cloned Transport pool")
	}

	// 3. CountTokens with no HTTPClient and no context deadline.
	countRes, err := p.CountTokens(context.Background(), &chat.Request{
		Messages: []chat.Message{chat.User("hello count")},
	})
	if err != nil || countRes == nil || countRes.InputTokens != 7 {
		t.Fatalf("CountTokens: res=%+v err=%v", countRes, err)
	}
	if len(observed) != 3 {
		t.Fatalf("CountTokens observed %d clients, want 3", len(observed))
	}
	if countTransport := assertDefaultNoDeadlineClient(t, "CountTokens", observed[2]); countTransport != blockTransport {
		t.Fatalf("expected CountTokens to share the cloned Transport pool")
	}

	// 4. Separate Provider instances (as constructed per uniai.Client.Chat call)
	// also reuse the shared default Transport pool when HTTPClient is nil.
	p2, err := New(Config{
		APIKey:       "sk-default-timeout-test-2",
		BaseURL:      srv.URL + "/v1",
		DefaultModel: "gpt-5.4",
		MaxRetries:   &zero,
	})
	if err != nil {
		t.Fatalf("New p2: %v", err)
	}
	var p2Client *http.Client
	p2.onRequestClient = func(c *http.Client) { p2Client = c }
	if _, err := p2.Chat(context.Background(), &chat.Request{
		Messages: []chat.Message{chat.User("hello second provider")},
	}); err != nil {
		t.Fatalf("p2 Chat: %v", err)
	}
	if p2Transport := assertDefaultNoDeadlineClient(t, "second Provider", p2Client); p2Transport != blockTransport {
		t.Fatalf("expected separate default Providers to share the cloned Transport pool")
	}
}

func TestDefaultHTTPClientHeaderTimeoutVsUnboundedBodyOnBothRoutes(t *testing.T) {
	t.Run("stalled response headers time out on both blocking and streaming", func(t *testing.T) {
		release := make(chan struct{})
		defer close(release)

		srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-release:
			}
		}))
		t.Cleanup(srv.Close)
		t.Cleanup(srv.CloseClientConnections)

		zero := 0
		p, err := New(Config{
			APIKey:       "sk-test",
			BaseURL:      srv.URL + "/v1",
			DefaultModel: "gpt-5.4",
			MaxRetries:   &zero,
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		p.responseHeaderTimeout = 40 * time.Millisecond

		for _, streaming := range []bool{false, true} {
			req := &chat.Request{Messages: []chat.Message{chat.User("stall headers")}}
			if streaming {
				req.Options.OnStream = func(chat.StreamEvent) error { return nil }
			}
			_, err := p.Chat(context.Background(), req)
			if err == nil || !strings.Contains(err.Error(), "timeout awaiting response headers") {
				t.Fatalf("streaming=%t: expected response-header timeout error, got %v", streaming, err)
			}
		}
	})

	t.Run("slow body reads after headers exceed header timeout without failing when Timeout is 0", func(t *testing.T) {
		const headerTimeout = 40 * time.Millisecond
		const bodyDelay = 90 * time.Millisecond

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			flusher, ok := w.(http.Flusher)
			if !ok {
				t.Error("ResponseWriter does not implement http.Flusher")
				return
			}
			if strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"slow-\"}\n\n")
				flusher.Flush()
				time.Sleep(bodyDelay)
				_, _ = io.WriteString(w,
					"data: {\"type\":\"response.output_text.delta\",\"delta\":\"stream\"}\n\n"+
						"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_slow_s\",\"status\":\"completed\",\"model\":\"gpt-5.4\",\"output\":[{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"slow-stream\"}]}]}}\n\n",
				)
				flusher.Flush()
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, `{"id":"resp_slow_b",`)
			flusher.Flush()
			time.Sleep(bodyDelay)
			_, _ = io.WriteString(w, `"status":"completed","model":"gpt-5.4","output":[{"type":"message","content":[{"type":"output_text","text":"slow-block"}]}]}`)
			flusher.Flush()
		}))
		t.Cleanup(srv.Close)

		zero := 0
		p, err := New(Config{
			APIKey:       "sk-test",
			BaseURL:      srv.URL + "/v1",
			DefaultModel: "gpt-5.4",
			MaxRetries:   &zero,
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		p.responseHeaderTimeout = headerTimeout

		blockRes, err := p.Chat(context.Background(), &chat.Request{
			Messages: []chat.Message{chat.User("slow body blocking")},
		})
		if err != nil || blockRes == nil || blockRes.Text != "slow-block" {
			t.Fatalf("blocking slow body failed: res=%+v err=%v", blockRes, err)
		}

		streamRes, err := p.Chat(context.Background(), &chat.Request{
			Messages: []chat.Message{chat.User("slow body streaming")},
			Options: chat.Options{
				OnStream: func(chat.StreamEvent) error { return nil },
			},
		})
		if err != nil || streamRes == nil || streamRes.Text != "slow-stream" {
			t.Fatalf("streaming slow body failed: res=%+v err=%v", streamRes, err)
		}
	})
}

func TestHTTPClientRespectsCallerClientAndContextDeadline(t *testing.T) {
	t.Run("caller-supplied HTTPClient is respected as-is without mutation on both routes", func(t *testing.T) {
		var transportCalls atomic.Int32
		customRedirect := func(*http.Request, []*http.Request) error { return nil }
		customTransport := countRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			transportCalls.Add(1)
			if strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"text/event-stream"}},
					Body: io.NopCloser(strings.NewReader(
						"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_cs\",\"status\":\"completed\",\"model\":\"gpt-5.4\",\"output\":[{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"custom-stream\"}]}]}}\n\n",
					)),
					Request: r,
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"id":"resp_cb","status":"completed","model":"gpt-5.4","output":[{"type":"message","content":[{"type":"output_text","text":"custom-block"}]}]}`)),
				Request:    r,
			}, nil
		})
		const customTimeout = 37 * time.Second
		customClient := &http.Client{
			Transport:     customTransport,
			Timeout:       customTimeout,
			CheckRedirect: customRedirect,
		}

		zero := 0
		p, err := New(Config{
			APIKey:       "sk-custom",
			DefaultModel: "gpt-5.4",
			HTTPClient:   customClient,
			MaxRetries:   &zero,
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		var observed []*http.Client
		p.onRequestClient = func(c *http.Client) {
			observed = append(observed, c)
		}

		deadlineCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		for _, tc := range []struct {
			name      string
			ctx       context.Context
			streaming bool
			wantText  string
		}{
			{name: "blocking no deadline", ctx: context.Background(), streaming: false, wantText: "custom-block"},
			{name: "streaming no deadline", ctx: context.Background(), streaming: true, wantText: "custom-stream"},
			{name: "blocking with deadline", ctx: deadlineCtx, streaming: false, wantText: "custom-block"},
			{name: "streaming with deadline", ctx: deadlineCtx, streaming: true, wantText: "custom-stream"},
		} {
			observed = nil
			req := &chat.Request{Messages: []chat.Message{chat.User(tc.name)}}
			if tc.streaming {
				req.Options.OnStream = func(chat.StreamEvent) error { return nil }
			}
			res, err := p.Chat(tc.ctx, req)
			if err != nil || res == nil || res.Text != tc.wantText {
				t.Fatalf("%s: res=%+v err=%v", tc.name, res, err)
			}
			if len(observed) != 1 {
				t.Fatalf("%s: observed %d clients, want 1", tc.name, len(observed))
			}
			got := observed[0]
			if got == customClient {
				t.Fatalf("%s: expected shallow copy for CheckRedirect wrapping, got caller pointer", tc.name)
			}
			if got.Timeout != customTimeout {
				t.Fatalf("%s: effective Timeout = %s, want %s", tc.name, got.Timeout, customTimeout)
			}
			if reflect.ValueOf(got.Transport).Pointer() != reflect.ValueOf(customTransport).Pointer() {
				t.Fatalf("%s: effective Transport did not preserve caller Transport", tc.name)
			}
		}

		if transportCalls.Load() != 4 {
			t.Fatalf("transportCalls = %d, want 4", transportCalls.Load())
		}
		if customClient.Timeout != customTimeout {
			t.Fatalf("caller HTTPClient.Timeout mutated to %s", customClient.Timeout)
		}
		if reflect.ValueOf(customClient.Transport).Pointer() != reflect.ValueOf(customTransport).Pointer() {
			t.Fatal("caller HTTPClient.Transport mutated")
		}
		if customClient.CheckRedirect == nil || reflect.ValueOf(customClient.CheckRedirect).Pointer() != reflect.ValueOf(customRedirect).Pointer() {
			t.Fatal("caller HTTPClient.CheckRedirect mutated")
		}
	})

	t.Run("wrapped non-Transport DefaultTransport is preserved with Timeout 0", func(t *testing.T) {
		origTransport := http.DefaultTransport
		wrapped := wrappedRoundTripper{
			inner: countRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"id":"resp_w","status":"completed","model":"gpt-5.4","output":[{"type":"message","content":[{"type":"output_text","text":"wrapped-ok"}]}]}`)),
					Request:    r,
				}, nil
			}),
		}
		http.DefaultTransport = wrapped
		t.Cleanup(func() {
			http.DefaultTransport = origTransport
		})

		p, err := New(Config{
			APIKey:       "sk-wrapped",
			DefaultModel: "gpt-5.4",
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		var gotClient *http.Client
		p.onRequestClient = func(c *http.Client) { gotClient = c }

		res, err := p.Chat(context.Background(), &chat.Request{
			Messages: []chat.Message{chat.User("wrapped")},
		})
		if err != nil || res == nil || res.Text != "wrapped-ok" {
			t.Fatalf("wrapped DefaultTransport Chat: res=%+v err=%v", res, err)
		}
		if gotClient == nil || gotClient.Timeout != 0 {
			t.Fatalf("gotClient = %+v, want Timeout==0", gotClient)
		}
		if _, ok := gotClient.Transport.(wrappedRoundTripper); !ok {
			t.Fatalf("effective Transport = %T, want wrappedRoundTripper preserved as-is", gotClient.Transport)
		}
	})

	t.Run("explicit context deadline cancels blocking and streaming without retry", func(t *testing.T) {
		for _, tc := range []struct {
			name       string
			streaming  bool
			afterStart bool
		}{
			{name: "blocking pre-header deadline", streaming: false, afterStart: false},
			{name: "blocking mid-body deadline", streaming: false, afterStart: true},
			{name: "streaming pre-header deadline", streaming: true, afterStart: false},
			{name: "streaming mid-stream deadline", streaming: true, afterStart: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				release := make(chan struct{})
				defer close(release)

				var attempts atomic.Int32
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					attempts.Add(1)
					if tc.afterStart {
						flusher, _ := w.(http.Flusher)
						if tc.streaming {
							w.Header().Set("Content-Type", "text/event-stream")
							w.WriteHeader(http.StatusOK)
							_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"part\"}\n\n")
						} else {
							w.Header().Set("Content-Type", "application/json")
							w.WriteHeader(http.StatusOK)
							_, _ = io.WriteString(w, `{"id":"resp_partial",`)
						}
						if flusher != nil {
							flusher.Flush()
						}
					}
					select {
					case <-r.Context().Done():
					case <-release:
					}
				}))
				t.Cleanup(srv.Close)
				t.Cleanup(srv.CloseClientConnections)

				// Leave MaxRetries nil (default 3 attempts) to verify context
				// deadline expiration never triggers retries.
				p, err := New(Config{
					APIKey:       "sk-deadline",
					BaseURL:      srv.URL + "/v1",
					DefaultModel: "gpt-5.4",
				})
				if err != nil {
					t.Fatalf("New: %v", err)
				}
				p.baseRetryDelay = time.Millisecond

				var gotClient *http.Client
				p.onRequestClient = func(c *http.Client) { gotClient = c }

				ctx, cancel := context.WithTimeout(context.Background(), 45*time.Millisecond)
				defer cancel()

				req := &chat.Request{Messages: []chat.Message{chat.User("hello deadline")}}
				if tc.streaming {
					req.Options.OnStream = func(chat.StreamEvent) error { return nil }
				}
				_, err = p.Chat(ctx, req)
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("expected context.DeadlineExceeded, got %v", err)
				}
				if attempts.Load() != 1 {
					t.Fatalf("attempts = %d, want 1 (must not retry expired context)", attempts.Load())
				}
				if gotClient == nil || gotClient.Timeout != 0 {
					t.Fatalf("gotClient = %+v, want Timeout==0 so ctx governs deadline", gotClient)
				}
			})
		}
	})
}
