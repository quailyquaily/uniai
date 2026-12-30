package openairesp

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

		var sdkErr *openai.Error
		if !errors.As(err, &sdkErr) || sdkErr.StatusCode != http.StatusBadRequest || sdkErr.Param != "top_k" {
			t.Fatalf("expected *openai.Error via errors.As, got %+v", sdkErr)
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

	t.Run("blocking 429 Retry-After", func(t *testing.T) {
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
		var sdkErr *openai.Error
		if !errors.As(err, &sdkErr) || sdkErr.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected *openai.Error on streaming 400, got %+v", sdkErr)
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

	t.Run("200 response.failed stays non-HTTPError", func(t *testing.T) {
		p := newRespErrorTestProvider(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"id":"resp_fail","object":"response","status":"failed","error":{"code":"server_error","message":"generation failed"}}`)
		})

		_, err := p.Chat(context.Background(), &chat.Request{
			Messages: []chat.Message{chat.User("hello")},
		})
		if err == nil || !strings.Contains(err.Error(), "generation failed") {
			t.Fatalf("expected failed response error, got %v", err)
		}
		var httpErr *chat.HTTPError
		if errors.As(err, &httpErr) {
			t.Fatalf("2xx response.failed must not match *chat.HTTPError: %+v", httpErr)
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

	t.Run("CountTokens 405 and 400 map to HTTPError", func(t *testing.T) {
		status := http.StatusMethodNotAllowed
		body := "method not allowed"
		p := newRespErrorTestProvider(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = io.WriteString(w, body)
		})

		_, err := p.CountTokens(context.Background(), &chat.Request{
			Messages: []chat.Message{chat.User("hello")},
		})
		if !errors.Is(err, chat.ErrTokenCountUnsupported) {
			t.Fatalf("expected ErrTokenCountUnsupported on 405, got %v", err)
		}
		var httpErr *chat.HTTPError
		if !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusMethodNotAllowed {
			t.Fatalf("expected *chat.HTTPError(405), got %+v (err=%v)", httpErr, err)
		}
		var sdkErr *openai.Error
		if !errors.As(err, &sdkErr) || sdkErr.StatusCode != http.StatusMethodNotAllowed {
			t.Fatalf("expected *openai.Error(405) preserved, got %+v", sdkErr)
		}

		status = http.StatusBadRequest
		body = `{"error":{"code":"invalid_value","param":"reasoning","message":"bad reasoning"}}`
		_, err = p.CountTokens(context.Background(), &chat.Request{
			Messages: []chat.Message{chat.User("hello")},
		})
		if errors.Is(err, chat.ErrTokenCountUnsupported) {
			t.Fatalf("400 must not match ErrTokenCountUnsupported: %v", err)
		}
		httpErr = nil
		if !errors.As(err, &httpErr) || httpErr.Provider != "openai_resp" || httpErr.StatusCode != http.StatusBadRequest || httpErr.Param != "reasoning" {
			t.Fatalf("expected *chat.HTTPError(400) on CountTokens, got %+v (err=%v)", httpErr, err)
		}
	})
}
