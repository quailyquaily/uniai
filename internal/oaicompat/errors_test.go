package oaicompat

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	openai "github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"github.com/quailyquaily/uniai/chat"
)

func executeSDKTestError(t *testing.T, handler http.HandlerFunc) error {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	client := openai.NewClient(
		option.WithAPIKey("sk-test-secret"),
		option.WithBaseURL(srv.URL+"/v1"),
		option.WithMaxRetries(0),
	)
	var out map[string]any
	err := client.Execute(context.Background(), http.MethodPost, "chat/completions", map[string]any{"model": "gpt-5.4"}, &out)
	if err == nil {
		t.Fatal("expected SDK error, got nil")
	}
	return err
}

func TestWrapHTTPError400JSONPreservesFieldsAndSDKCause(t *testing.T) {
	rawErr := executeSDKTestError(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":{"code":"unsupported_parameter","message":"Unsupported parameter: 'temperature'","param":"temperature","type":"invalid_request_error","hint":"remove temperature"}}`)
	})

	sentinel := errors.New("outer marker")
	joined := fmt.Errorf("%w: %w", sentinel, rawErr)
	mapped := WrapHTTPError("openai", joined)

	var httpErr *chat.HTTPError
	if !errors.As(mapped, &httpErr) {
		t.Fatalf("expected *chat.HTTPError, got %T (%v)", mapped, mapped)
	}
	if httpErr.Provider != "openai" ||
		httpErr.StatusCode != http.StatusBadRequest ||
		httpErr.Code != "unsupported_parameter" ||
		httpErr.Param != "temperature" ||
		httpErr.Type != "invalid_request_error" ||
		httpErr.Message != "Unsupported parameter: 'temperature'" {
		t.Fatalf("unexpected HTTPError fields: %+v", httpErr)
	}
	if !strings.Contains(string(httpErr.Body), `"hint":"remove temperature"`) {
		t.Fatalf("expected Body from RawJSON, got %q", string(httpErr.Body))
	}

	var sdkErr *openai.Error
	if !errors.As(mapped, &sdkErr) || sdkErr.StatusCode != http.StatusBadRequest || sdkErr.Param != "temperature" {
		t.Fatalf("expected *openai.Error to remain reachable via errors.As, got %+v", sdkErr)
	}
	if !errors.Is(mapped, sentinel) {
		t.Fatalf("expected errors.Is chain to preserve wrapped sentinel")
	}
}

func TestWrapHTTPError429PreservesRetryAfterHeaders(t *testing.T) {
	t.Run("Retry-After", func(t *testing.T) {
		rawErr := executeSDKTestError(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Retry-After", "7")
			w.Header().Set("Retry-After-Ms", "250")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":{"code":"rate_limit_exceeded","message":"Too many requests","type":"requests"}}`)
		})
		mapped := WrapHTTPError("openai", rawErr)
		var httpErr *chat.HTTPError
		if !errors.As(mapped, &httpErr) {
			t.Fatalf("expected *chat.HTTPError, got %v", mapped)
		}
		if httpErr.StatusCode != http.StatusTooManyRequests || httpErr.RetryAfter != "7" {
			t.Fatalf("StatusCode=%d RetryAfter=%q", httpErr.StatusCode, httpErr.RetryAfter)
		}
	})

	t.Run("Retry-After-Ms", func(t *testing.T) {
		rawErr := executeSDKTestError(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Retry-After-Ms", "250")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":{"message":"Slow down"}}`)
		})
		mapped := WrapHTTPError("openai_resp", rawErr)
		var httpErr *chat.HTTPError
		if !errors.As(mapped, &httpErr) {
			t.Fatalf("expected *chat.HTTPError, got %v", mapped)
		}
		if httpErr.RetryAfter != "250ms" {
			t.Fatalf("RetryAfter = %q, want %q", httpErr.RetryAfter, "250ms")
		}
	})
}

func TestWrapHTTPErrorNonJSONAndOversizedBodies(t *testing.T) {
	t.Run("non-JSON 400 preserves body and leaves SDK response dumpable", func(t *testing.T) {
		const rawBody = "<html>400 Bad Request: unrecognized field top_k; Authorization: Bearer sk-secret-token</html>"
		rawErr := executeSDKTestError(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, rawBody)
		})
		mapped := WrapHTTPError("openai", rawErr)
		var httpErr *chat.HTTPError
		if !errors.As(mapped, &httpErr) {
			t.Fatalf("expected *chat.HTTPError, got %v", mapped)
		}
		if httpErr.StatusCode != http.StatusBadRequest || httpErr.Code != "" || httpErr.Param != "" || httpErr.Message != "" {
			t.Fatalf("unexpected non-JSON fields: %+v", httpErr)
		}
		if string(httpErr.Body) != rawBody {
			t.Fatalf("Body = %q, want %q", string(httpErr.Body), rawBody)
		}
		if strings.Contains(mapped.Error(), "sk-secret-token") || strings.Contains(mapped.Error(), "Authorization") || strings.Contains(mapped.Error(), "<html>") {
			t.Fatalf("Error() leaked raw body/secret: %q", mapped.Error())
		}

		var sdkErr *openai.Error
		if !errors.As(mapped, &sdkErr) {
			t.Fatal("expected *openai.Error via errors.As")
		}
		if dump := string(sdkErr.DumpResponse(true)); !strings.Contains(dump, rawBody) {
			t.Fatalf("expected Response.Body to remain readable for DumpResponse, got %q", dump)
		}
	})

	t.Run("oversized JSON error truncated at 64 KiB", func(t *testing.T) {
		largePad := strings.Repeat("x", chat.MaxHTTPErrorBodyBytes+4096)
		rawErr := executeSDKTestError(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprintf(w, `{"error":{"code":"invalid_request","message":"bad","detail":%q}}`, largePad)
		})
		mapped := WrapHTTPError("openai", rawErr)
		var httpErr *chat.HTTPError
		if !errors.As(mapped, &httpErr) {
			t.Fatalf("expected *chat.HTTPError, got %v", mapped)
		}
		if len(httpErr.Body) != chat.MaxHTTPErrorBodyBytes {
			t.Fatalf("len(Body) = %d, want %d", len(httpErr.Body), chat.MaxHTTPErrorBodyBytes)
		}
	})

	t.Run("oversized non-JSON error truncated at 64 KiB", func(t *testing.T) {
		largeBody := strings.Repeat("B", chat.MaxHTTPErrorBodyBytes+8192)
		rawErr := executeSDKTestError(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, largeBody)
		})
		mapped := WrapHTTPError("openai", rawErr)
		var httpErr *chat.HTTPError
		if !errors.As(mapped, &httpErr) {
			t.Fatalf("expected *chat.HTTPError, got %v", mapped)
		}
		if httpErr.StatusCode != http.StatusBadGateway || len(httpErr.Body) != chat.MaxHTTPErrorBodyBytes {
			t.Fatalf("StatusCode=%d len(Body)=%d", httpErr.StatusCode, len(httpErr.Body))
		}
	})
}

func TestWrapHTTPErrorNilResponseDrainedBodyIdempotenceAndNonSDKErrors(t *testing.T) {
	if WrapHTTPError("openai", nil) != nil {
		t.Fatal("WrapHTTPError(nil) must return nil")
	}

	// Synthetic SDK error with nil Request and nil Response must not panic.
	synthetic := &openai.Error{
		StatusCode: http.StatusServiceUnavailable,
		Code:       "service_unavailable",
		Message:    "temporarily unavailable",
	}
	mapped := WrapHTTPError("openai", synthetic)
	var httpErr *chat.HTTPError
	if !errors.As(mapped, &httpErr) || httpErr.StatusCode != http.StatusServiceUnavailable || httpErr.Body != nil || httpErr.RetryAfter != "" {
		t.Fatalf("unexpected synthetic mapping: %+v", httpErr)
	}
	if got := mapped.Error(); got != "openai: HTTP 503 service_unavailable: temporarily unavailable" {
		t.Fatalf("Error() = %q", got)
	}

	// Idempotent double-map must return the exact same error without re-wrapping.
	remapped := WrapHTTPError("openai_resp", mapped)
	if remapped != mapped {
		t.Fatalf("WrapHTTPError is not idempotent: %v vs %v", remapped, mapped)
	}

	// Drained Response.Body with empty RawJSON yields nil Body without error or panic.
	drained := &openai.Error{
		Response: &http.Response{
			StatusCode: http.StatusInternalServerError,
			Body:       io.NopCloser(bytes.NewReader(nil)),
		},
	}
	drainedMapped := WrapHTTPError("openai", drained)
	var drainedHTTPErr *chat.HTTPError
	if !errors.As(drainedMapped, &drainedHTTPErr) || drainedHTTPErr.StatusCode != http.StatusInternalServerError || drainedHTTPErr.Body != nil {
		t.Fatalf("unexpected drained body mapping: %+v", drainedHTTPErr)
	}

	// Non-SDK errors remain untouched and do not match *chat.HTTPError.
	for _, nonSDK := range []error{
		context.Canceled,
		fmt.Errorf("wrapped cancel: %w", context.Canceled),
		context.DeadlineExceeded,
		errors.New("local validation error"),
	} {
		got := WrapHTTPError("openai", nonSDK)
		if got != nonSDK {
			t.Fatalf("non-SDK error changed: got %v, want %v", got, nonSDK)
		}
		var target *chat.HTTPError
		if errors.As(got, &target) {
			t.Fatalf("non-SDK error %v unexpectedly matched *chat.HTTPError", got)
		}
	}
}
