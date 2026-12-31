package oaicompat

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"strings"
	"testing"

	"github.com/quailyquaily/uniai/chat"
)

func executeNativeTestError(t *testing.T, handler http.HandlerFunc) error {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	headers := make(http.Header)
	headers.Set("Authorization", "Bearer sk-test-secret")
	client := &Client{
		BaseURL:    srv.URL + "/v1",
		Headers:    headers,
		HTTPClient: srv.Client(),
		MaxRetries: 0,
	}
	resp, err := client.PostJSON(context.Background(), map[string]any{"model": "gpt-5.4"})
	if err == nil {
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		t.Fatal("expected HTTP error, got nil")
	}
	return err
}

func TestWrapHTTPError400JSONPreservesFieldsAndCause(t *testing.T) {
	rawErr := executeNativeTestError(t, func(w http.ResponseWriter, _ *http.Request) {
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
		t.Fatalf("expected Body from unwrapped error JSON, got %q", string(httpErr.Body))
	}

	var apiErr *APIError
	if !errors.As(mapped, &apiErr) || apiErr.StatusCode != http.StatusBadRequest || apiErr.Param != "temperature" {
		t.Fatalf("expected *APIError to remain reachable via errors.As, got %+v", apiErr)
	}
	if !errors.Is(mapped, sentinel) {
		t.Fatalf("expected errors.Is chain to preserve wrapped sentinel")
	}
}

func TestWrapHTTPError429PreservesRetryAfterHeaders(t *testing.T) {
	t.Run("Retry-After", func(t *testing.T) {
		rawErr := executeNativeTestError(t, func(w http.ResponseWriter, _ *http.Request) {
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
		rawErr := executeNativeTestError(t, func(w http.ResponseWriter, _ *http.Request) {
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
	t.Run("non-JSON 400 preserves body without leaking in Error", func(t *testing.T) {
		const rawBody = "<html>400 Bad Request: unrecognized field top_k; Authorization: Bearer sk-secret-token</html>"
		rawErr := executeNativeTestError(t, func(w http.ResponseWriter, _ *http.Request) {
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
		if strings.Contains(rawErr.Error(), "sk-secret-token") || strings.Contains(rawErr.Error(), "<html>") {
			t.Fatalf("rawErr.Error() leaked raw body/secret: %q", rawErr.Error())
		}
	})

	t.Run("oversized JSON error truncated at 64 KiB while preserving structured fields", func(t *testing.T) {
		largePad := strings.Repeat("x", chat.MaxHTTPErrorBodyBytes+4096)
		rawErr := executeNativeTestError(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprintf(w, `{"error":{"code":"invalid_request","message":"bad","detail":%q}}`, largePad)
		})
		mapped := WrapHTTPError("openai", rawErr)
		var httpErr *chat.HTTPError
		if !errors.As(mapped, &httpErr) {
			t.Fatalf("expected *chat.HTTPError, got %v", mapped)
		}
		if httpErr.Code != "invalid_request" || httpErr.Message != "bad" {
			t.Fatalf("expected structured fields on oversized JSON error, got %+v", httpErr)
		}
		if len(httpErr.Body) != chat.MaxHTTPErrorBodyBytes {
			t.Fatalf("len(Body) = %d, want %d", len(httpErr.Body), chat.MaxHTTPErrorBodyBytes)
		}
	})

	t.Run("oversized non-JSON error truncated at 64 KiB", func(t *testing.T) {
		largeBody := strings.Repeat("B", chat.MaxHTTPErrorBodyBytes+8192)
		rawErr := executeNativeTestError(t, func(w http.ResponseWriter, _ *http.Request) {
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

type stubLegacySDKError struct {
	StatusCode int
	Code       string
	Message    string
	Param      string
	Type       string
	Response   *http.Response
	raw        string
}

func (e *stubLegacySDKError) Error() string { return e.Message }
func (e *stubLegacySDKError) RawJSON() string {
	return e.raw
}
func (e *stubLegacySDKError) DumpResponse(body bool) []byte {
	if e.Response == nil {
		return nil
	}
	out, _ := httputil.DumpResponse(e.Response, body)
	return out
}

func TestWrapHTTPErrorLegacySDKCompatibilityAndNonHTTPErrors(t *testing.T) {
	if WrapHTTPError("openai", nil) != nil {
		t.Fatal("WrapHTTPError(nil) must return nil")
	}

	// Synthetic APIError with nil Header and Body must not panic.
	synthetic := &APIError{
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

	// Legacy SDK error shape (used by providers/openai_resp) keeps non-draining peek.
	const htmlErr = "<html>502 Bad Gateway</html>"
	legacy := &stubLegacySDKError{
		Response: &http.Response{
			StatusCode: http.StatusBadGateway,
			Status:     "502 Bad Gateway",
			Proto:      "HTTP/1.1",
			ProtoMajor: 1,
			ProtoMinor: 1,
			Header:     http.Header{"Retry-After": {"3"}},
			Body:       io.NopCloser(strings.NewReader(htmlErr)),
		},
	}
	legacyMapped := WrapHTTPError("openai_resp", legacy)
	var legacyHTTPErr *chat.HTTPError
	if !errors.As(legacyMapped, &legacyHTTPErr) ||
		legacyHTTPErr.StatusCode != http.StatusBadGateway ||
		legacyHTTPErr.RetryAfter != "3" ||
		string(legacyHTTPErr.Body) != htmlErr {
		t.Fatalf("unexpected legacy SDK mapping: %+v", legacyHTTPErr)
	}
	if dump := string(legacy.DumpResponse(true)); !strings.Contains(dump, htmlErr) {
		t.Fatalf("expected Response.Body to remain readable for DumpResponse, got %q", dump)
	}

	// Drained Response.Body with empty RawJSON yields nil Body without error or panic.
	drained := &stubLegacySDKError{
		Response: &http.Response{
			StatusCode: http.StatusInternalServerError,
			Body:       io.NopCloser(bytes.NewReader(nil)),
		},
	}
	drainedMapped := WrapHTTPError("openai_resp", drained)
	var drainedHTTPErr *chat.HTTPError
	if !errors.As(drainedMapped, &drainedHTTPErr) || drainedHTTPErr.StatusCode != http.StatusInternalServerError || drainedHTTPErr.Body != nil {
		t.Fatalf("unexpected drained body mapping: %+v", drainedHTTPErr)
	}

	// Non-HTTP errors remain untouched and do not match *chat.HTTPError.
	for _, nonHTTP := range []error{
		context.Canceled,
		fmt.Errorf("wrapped cancel: %w", context.Canceled),
		context.DeadlineExceeded,
		errors.New("local validation error"),
	} {
		got := WrapHTTPError("openai", nonHTTP)
		if got != nonHTTP {
			t.Fatalf("non-HTTP error changed: got %v, want %v", got, nonHTTP)
		}
		var target *chat.HTTPError
		if errors.As(got, &target) {
			t.Fatalf("non-HTTP error %v unexpectedly matched *chat.HTTPError", got)
		}
	}
}
