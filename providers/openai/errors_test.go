package openai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	openai "github.com/openai/openai-go/v3"
	"github.com/quailyquaily/uniai/chat"
)

func newErrorTestProvider(t *testing.T, handler http.HandlerFunc) *Provider {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	zero := 0
	p, err := New(Config{
		APIKey:       "sk-openai-secret-key",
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

func TestChatHTTPErrorContractBlockingAndStreaming(t *testing.T) {
	t.Run("blocking 400 JSON", func(t *testing.T) {
		p := newErrorTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"code":"unsupported_parameter","message":"Unsupported parameter: 'temperature' is not supported.","param":"temperature","type":"invalid_request_error","auth_echo":"`+r.Header.Get("Authorization")+`"}}`)
		})

		_, err := p.Chat(context.Background(), &chat.Request{
			Messages: []chat.Message{chat.User("hello")},
		})
		if err == nil {
			t.Fatal("expected error")
		}

		var httpErr *chat.HTTPError
		if !errors.As(err, &httpErr) {
			t.Fatalf("expected *chat.HTTPError, got %T (%v)", err, err)
		}
		if httpErr.Provider != "openai" ||
			httpErr.StatusCode != http.StatusBadRequest ||
			httpErr.Code != "unsupported_parameter" ||
			httpErr.Param != "temperature" ||
			httpErr.Type != "invalid_request_error" ||
			!strings.Contains(httpErr.Message, "Unsupported parameter") {
			t.Fatalf("unexpected HTTPError: %+v", httpErr)
		}
		if !strings.Contains(string(httpErr.Body), `"param":"temperature"`) {
			t.Fatalf("expected parameter recovery body, got %q", string(httpErr.Body))
		}
		if strings.Contains(err.Error(), "sk-openai-secret-key") || strings.Contains(err.Error(), "Bearer") {
			t.Fatalf("Error() leaked credential from body: %q", err.Error())
		}

		var sdkErr *openai.Error
		if !errors.As(err, &sdkErr) || sdkErr.StatusCode != http.StatusBadRequest || sdkErr.Param != "temperature" {
			t.Fatalf("expected *openai.Error compatibility via errors.As, got %+v", sdkErr)
		}
	})

	t.Run("gateway echoing credential and oversized text in structured message", func(t *testing.T) {
		longTail := strings.Repeat("Z", 2048)
		p := newErrorTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":{"code":"auth_rejected_sk-code-secret99","message":"Upstream rejected `+r.Header.Get("Authorization")+` with api_key=gw_raw_secret_42 `+longTail+`","param":"api_key","type":"authentication_error"}}`)
		})

		_, err := p.Chat(context.Background(), &chat.Request{
			Messages: []chat.Message{chat.User("hello")},
		})
		if err == nil {
			t.Fatal("expected error")
		}
		rendered := err.Error()
		for _, forbidden := range []string{"sk-openai-secret-key", "sk-code-secret99", "gw_raw_secret_42", "Bearer", longTail} {
			if strings.Contains(rendered, forbidden) {
				t.Fatalf("Error() leaked %q: %q", forbidden, rendered)
			}
		}
		var httpErr *chat.HTTPError
		if !errors.As(err, &httpErr) {
			t.Fatalf("expected *chat.HTTPError, got %T", err)
		}
		if !strings.Contains(httpErr.Message, "sk-openai-secret-key") || !strings.Contains(httpErr.Message, longTail) || !strings.Contains(httpErr.Code, "sk-code-secret99") {
			t.Fatalf("structured fields must remain intact for recovery: Code=%q len(Message)=%d", httpErr.Code, len(httpErr.Message))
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
			_, _ = io.WriteString(w, `{"error":{"code":"gateway_header_rejected","message":`+string(msgBytes)+`,"param":"temperature","type":"authentication_error"}}`)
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
			if httpErr.Param != "temperature" || !strings.Contains(httpErr.Message, "opaque_gateway_key_123") || !strings.Contains(httpErr.Message, "opaque_x_api_key_456") {
				t.Fatalf("streaming=%t: structured fields not preserved: %+v", streaming, httpErr)
			}
		}
	})

	t.Run("blocking 429 Retry-After", func(t *testing.T) {
		p := newErrorTestProvider(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Retry-After", "4")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":{"code":"rate_limit_exceeded","message":"Rate limit exceeded","type":"requests"}}`)
		})

		_, err := p.Chat(context.Background(), &chat.Request{
			Messages: []chat.Message{chat.User("hello")},
		})
		var httpErr *chat.HTTPError
		if !errors.As(err, &httpErr) {
			t.Fatalf("expected *chat.HTTPError, got %v", err)
		}
		if httpErr.Provider != "openai" || httpErr.StatusCode != http.StatusTooManyRequests || httpErr.Code != "rate_limit_exceeded" || httpErr.RetryAfter != "4" {
			t.Fatalf("unexpected 429 HTTPError: %+v", httpErr)
		}
		var sdkErr *openai.Error
		if !errors.As(err, &sdkErr) || sdkErr.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("expected *openai.Error on 429, got %+v", sdkErr)
		}
	})

	t.Run("blocking non-JSON 500", func(t *testing.T) {
		const upstreamBody = "upstream bad gateway (Authorization: Bearer sk-openai-secret-key)"
		p := newErrorTestProvider(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, upstreamBody)
		})

		_, err := p.Chat(context.Background(), &chat.Request{
			Messages: []chat.Message{chat.User("hello")},
		})
		var httpErr *chat.HTTPError
		if !errors.As(err, &httpErr) {
			t.Fatalf("expected *chat.HTTPError, got %v", err)
		}
		if httpErr.Provider != "openai" || httpErr.StatusCode != http.StatusInternalServerError || httpErr.Code != "" || httpErr.Param != "" {
			t.Fatalf("unexpected non-JSON 500 HTTPError: %+v", httpErr)
		}
		if string(httpErr.Body) != upstreamBody {
			t.Fatalf("Body = %q, want %q", string(httpErr.Body), upstreamBody)
		}
		if strings.Contains(err.Error(), "sk-openai-secret-key") || strings.Contains(err.Error(), "upstream bad gateway") {
			t.Fatalf("Error() must not include raw Body or secret: %q", err.Error())
		}
	})

	t.Run("streaming 400 JSON", func(t *testing.T) {
		p := newErrorTestProvider(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"code":"invalid_value","message":"Invalid value for 'reasoning_effort'","param":"reasoning_effort","type":"invalid_request_error"}}`)
		})

		streamCalled := false
		_, err := p.Chat(context.Background(), &chat.Request{
			Messages: []chat.Message{chat.User("hello")},
			Options: chat.Options{
				OnStream: func(chat.StreamEvent) error {
					streamCalled = true
					return nil
				},
			},
		})
		if streamCalled {
			t.Fatal("OnStream must not be invoked on HTTP 400")
		}
		var httpErr *chat.HTTPError
		if !errors.As(err, &httpErr) {
			t.Fatalf("expected *chat.HTTPError, got %v", err)
		}
		if httpErr.Provider != "openai" ||
			httpErr.StatusCode != http.StatusBadRequest ||
			httpErr.Code != "invalid_value" ||
			httpErr.Param != "reasoning_effort" ||
			httpErr.Type != "invalid_request_error" {
			t.Fatalf("unexpected streaming HTTPError: %+v", httpErr)
		}
		var sdkErr *openai.Error
		if !errors.As(err, &sdkErr) || sdkErr.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected *openai.Error on streaming 400, got %+v", sdkErr)
		}
	})

	t.Run("context canceled is not HTTPError", func(t *testing.T) {
		p := newErrorTestProvider(t, func(w http.ResponseWriter, r *http.Request) {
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
}
