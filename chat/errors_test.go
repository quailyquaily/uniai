package chat

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestHTTPErrorFormatAndZeroValueSafety(t *testing.T) {
	var nilErr *HTTPError
	if got := nilErr.Error(); got != "http error" {
		t.Fatalf("nil Error() = %q, want %q", got, "http error")
	}
	if nilErr.Unwrap() != nil {
		t.Fatalf("nil Unwrap() = %v, want nil", nilErr.Unwrap())
	}

	var zero HTTPError
	if got := zero.Error(); got != "http error" {
		t.Fatalf("zero Error() = %q, want %q", got, "http error")
	}
	if zero.Unwrap() != nil {
		t.Fatalf("zero Unwrap() = %v, want nil", zero.Unwrap())
	}

	tests := []struct {
		name string
		err  HTTPError
		want string
	}{
		{
			name: "full fields",
			err: HTTPError{
				Provider:   "openai",
				StatusCode: 400,
				Code:       "unsupported_parameter",
				Param:      "temperature",
				Type:       "invalid_request_error",
				Message:    "Unsupported parameter: 'temperature'",
				Body:       []byte(`{"error":{"secret":"Bearer sk-secret-123"}}`),
			},
			want: "openai: HTTP 400 unsupported_parameter: Unsupported parameter: 'temperature'",
		},
		{
			name: "message without code",
			err: HTTPError{
				Provider:   "openai",
				StatusCode: 429,
				Message:    "Rate limit reached",
				RetryAfter: "2",
			},
			want: "openai: HTTP 429 Rate limit reached",
		},
		{
			name: "code without message",
			err: HTTPError{
				Provider:   "openai_resp",
				StatusCode: 400,
				Code:       "invalid_value",
			},
			want: "openai_resp: HTTP 400 invalid_value",
		},
		{
			name: "non-json status only",
			err: HTTPError{
				Provider:   "openai",
				StatusCode: 502,
				Body:       []byte("<html>502 Bad Gateway Authorization: Bearer sk-live-secret</html>"),
			},
			want: "openai: HTTP 502",
		},
		{
			name: "status without provider",
			err: HTTPError{
				StatusCode: 500,
				Message:    "Internal failure",
			},
			want: "HTTP 500 Internal failure",
		},
		{
			name: "mid-stream status zero with code and message",
			err: HTTPError{
				Provider: "openai_resp",
				Code:     "server_error",
				Message:  "Overloaded",
			},
			want: "openai_resp: server_error: Overloaded",
		},
		{
			name: "mid-stream status zero provider only",
			err: HTTPError{
				Provider: "openai_resp",
			},
			want: "openai_resp: http error",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.err.Error()
			if got != tc.want {
				t.Fatalf("Error() = %q, want %q", got, tc.want)
			}
			for _, secret := range []string{"sk-secret-123", "sk-live-secret", "Authorization", "<html>"} {
				if strings.Contains(got, secret) {
					t.Fatalf("Error() leaked body/credential %q: %q", secret, got)
				}
			}
		})
	}
}

func TestHTTPErrorUnwrapChain(t *testing.T) {
	cause := fmt.Errorf("request failed: %w", context.DeadlineExceeded)
	httpErr := &HTTPError{
		Provider:   "openai",
		StatusCode: 504,
		Message:    "gateway timeout",
		Err:        cause,
	}
	wrapped := fmt.Errorf("chat call: %w", httpErr)

	var target *HTTPError
	if !errors.As(wrapped, &target) {
		t.Fatalf("errors.As(*HTTPError) failed on %v", wrapped)
	}
	if target.Provider != "openai" || target.StatusCode != 504 {
		t.Fatalf("unexpected HTTPError: %+v", target)
	}
	if !errors.Is(wrapped, cause) || !errors.Is(wrapped, context.DeadlineExceeded) {
		t.Fatalf("errors.Is failed through Unwrap chain: %v", wrapped)
	}
}
